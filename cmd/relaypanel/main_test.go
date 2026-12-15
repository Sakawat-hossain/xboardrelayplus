package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeRemote struct {
	calls []string
	fail  string
}

func (f *fakeRemote) install(s Server, p string) error {
	f.calls = append(f.calls, "install "+s.Name)
	return nil
}
func (f *fakeRemote) operate(s Server, r Route, port int, target, src, action string) error {
	call := s.Name + " " + action + " " + target
	f.calls = append(f.calls, call)
	if call == f.fail {
		return errors.New("offline")
	}
	return nil
}

func TestStandaloneRouteLifecycle(t *testing.T) {
	f := &fakeRemote{}
	m := manager{path: filepath.Join(t.TempDir(), "inventory.json"), ops: f}
	for i, name := range []string{"Shanghai", "HK"} {
		ip := []string{"192.0.2.10", "192.0.2.20"}[i]
		_, e := m.change(input{Action: "server", Name: name, IP: ip, Port: 22, Fingerprint: "SHA256:" + strings.Repeat("A", 43)})
		if e != nil {
			t.Fatal(e)
		}
	}
	x := input{Action: "route", Name: "customer", Entry: m.Servers[0].ID, Transit: m.Servers[1].ID, Destination: "198.51.100.30:443", Port: 24443, TransitPort: 25443}
	if _, e := m.change(x); e != nil {
		t.Fatal(e)
	}
	if _, e := m.change(x); e == nil {
		t.Fatal("duplicate port accepted")
	}
	id := m.Routes[0].ID
	f.fail = "Shanghai start 192.0.2.20:25443"
	if _, e := m.change(input{Action: "start", ID: id}); e == nil || m.Routes[0].State == "Running" {
		t.Fatal("partial rollout reported success")
	}
	f.fail = ""
	for _, a := range []string{"stop", "start", "test", "stop", "delete"} {
		if _, e := m.change(input{Action: a, ID: id}); e != nil {
			t.Fatal(e)
		}
	}
	if len(m.Routes) != 0 {
		t.Fatal("route not deleted")
	}
	expected := "HK test 198.51.100.30:443|HK start 198.51.100.30:443|Shanghai test 192.0.2.20:25443|Shanghai start 192.0.2.20:25443"
	if !strings.Contains(strings.Join(f.calls, "|"), expected) {
		t.Fatal(f.calls)
	}
	x.Transit = ""
	if _, e := m.change(x); e != nil {
		t.Fatal(e)
	}
	if _, e := m.change(input{Action: "start", ID: m.Routes[0].ID}); e != nil {
		t.Fatal(e)
	}
}
func TestPanelAccess(t *testing.T) {
	h := (&manager{}).handler("test-password")
	for i, code := range []int{401, 403, 200} {
		method := "GET"
		if i == 1 {
			method = "POST"
		}
		r := httptest.NewRequest(method, "/api", nil)
		if i > 0 {
			r.SetBasicAuth("admin", "test-password")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatal(i, w.Code)
		}
	}
}

type blockingRemote struct {
	started chan struct{}
	release chan struct{}
}

func (b *blockingRemote) install(Server, string) error { return nil }
func (b *blockingRemote) operate(s Server, r Route, port int, target, src, action string) error {
	if action == "test" {
		select {
		case <-b.started:
		default:
			close(b.started)
		}
		<-b.release
	}
	return nil
}

func TestGetAPINonBlockingDuringSlowSSHAndBusyConflict(t *testing.T) {
	blk := &blockingRemote{started: make(chan struct{}), release: make(chan struct{})}
	m := &manager{
		path: filepath.Join(t.TempDir(), "inventory.json"),
		ops:  blk,
		inventory: inventory{
			Servers: []Server{{ID: "s1", Name: "Entry", IP: "192.0.2.10", Port: 22}},
			Routes:  []Route{{ID: "route-1", Name: "r", Entry: "s1", Destination: "198.51.100.30:443", Port: 24443, State: "Stopped"}},
		},
	}
	h := m.handler("test-password")

	postDone := make(chan int, 1)
	go func() {
		req := httptest.NewRequest("POST", "/api", strings.NewReader(`{"Action":"start","ID":"route-1"}`))
		req.SetBasicAuth("admin", "test-password")
		req.Header.Set("X-Relay-Panel", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		postDone <- w.Code
	}()

	select {
	case <-blk.started:
	case <-time.After(2 * time.Second):
		t.Fatal("slow SSH operate never started")
	}

	// Concurrent GET /api must respond immediately without waiting for SSH lock.
	getDone := make(chan int, 1)
	go func() {
		req := httptest.NewRequest("GET", "/api", nil)
		req.SetBasicAuth("admin", "test-password")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		getDone <- w.Code
	}()
	select {
	case code := <-getDone:
		if code != http.StatusOK {
			t.Fatalf("expected GET /api 200 during slow SSH, got %d", code)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("GET /api blocked while slow SSH operation was running")
	}

	// Concurrent POST mutating the same route returns 409 Conflict.
	reqBusy := httptest.NewRequest("POST", "/api", strings.NewReader(`{"Action":"stop","ID":"route-1"}`))
	reqBusy.SetBasicAuth("admin", "test-password")
	reqBusy.Header.Set("X-Relay-Panel", "1")
	wBusy := httptest.NewRecorder()
	h.ServeHTTP(wBusy, reqBusy)
	if wBusy.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on busy route, got %d", wBusy.Code)
	}

	close(blk.release)
	if code := <-postDone; code != http.StatusOK {
		t.Fatalf("expected initial start POST to finish 200, got %d", code)
	}
}

func TestStoreFailureRollsBackInventory(t *testing.T) {
	// Point path inside a missing parent directory so atomic CreateTemp/Rename fails.
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")
	m := &manager{
		path: filepath.Join(missingDir, "inventory.json"),
		ops:  &fakeRemote{},
		inventory: inventory{
			Servers: []Server{{ID: "s1", Name: "Entry", IP: "192.0.2.10", Port: 22}},
		},
	}
	if _, err := m.change(input{
		Action:      "route",
		Name:        "rollback-test",
		Entry:       "s1",
		Destination: "198.51.100.30:443",
		Port:        24443,
	}); err == nil {
		t.Fatal("expected store failure when inventory directory is missing")
	}
	if len(m.Routes) != 0 {
		t.Fatalf("expected in-memory Routes rollback on store failure, got %+v", m.Routes)
	}
}

func TestBasicAuthRateLimitAndCSRFSecFetchSite(t *testing.T) {
	h := (&manager{}).handler("test-password")

	// Cross-site POST with Sec-Fetch-Site: cross-site is rejected with 403.
	csReq := httptest.NewRequest("POST", "/api", strings.NewReader(`{}`))
	csReq.SetBasicAuth("admin", "test-password")
	csReq.Header.Set("X-Relay-Panel", "1")
	csReq.Header.Set("Sec-Fetch-Site", "cross-site")
	csW := httptest.NewRecorder()
	h.ServeHTTP(csW, csReq)
	if csW.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site POST, got %d", csW.Code)
	}
	if csW.Header().Get("Content-Security-Policy") == "" || csW.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("expected CSP and Referrer-Policy headers")
	}

	// Exceeding auth failure threshold triggers 429 Too Many Requests.
	for i := 0; i < authMaxFailures; i++ {
		r := httptest.NewRequest("GET", "/api", nil)
		r.RemoteAddr = "198.51.100.55:12345"
		r.SetBasicAuth("admin", "wrong-password")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401, got %d", i, w.Code)
		}
	}
	blockedReq := httptest.NewRequest("GET", "/api", nil)
	blockedReq.RemoteAddr = "198.51.100.55:12345"
	blockedReq.SetBasicAuth("admin", "test-password")
	blockedW := httptest.NewRecorder()
	h.ServeHTTP(blockedW, blockedReq)
	if blockedW.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after %d failed auth attempts, got %d", authMaxFailures, blockedW.Code)
	}
}

func TestShellQuoteRouteIDAndSystemdUnitGeneration(t *testing.T) {
	if got := shellQuote("a'b;rm -rf /"); got != `'a'"'"'b;rm -rf /'` {
		t.Fatalf("unexpected shellQuote: %q", got)
	}
	if validRouteID("bad;id") || !validRouteID("route_1-ok") {
		t.Fatal("validRouteID validation failed")
	}

	sEntry := Server{ID: "entry1", Name: "Entry", IP: "192.0.2.10", Port: 22}
	sTransit := Server{ID: "transit1", Name: "Transit", IP: "192.0.2.20", Port: 22}
	r := Route{
		ID:            "r1",
		Name:          "dual",
		Entry:         "entry1",
		Transit:       "transit1",
		Destination:   "edge.example.com:443",
		Port:          24443,
		TransitPort:   25443,
		UDP:           true,
		ProxyProtocol: true,
	}
	_, entryBody, entryArgs, err := buildUnitAndArgs(sEntry, r, r.Port, "192.0.2.20:25443", "0.0.0.0/0")
	if err != nil {
		t.Fatalf("entry buildUnitAndArgs failed: %v", err)
	}
	if !strings.Contains(entryBody, "LimitNOFILE=1048576") ||
		!strings.Contains(entryBody, "TimeoutStopSec=20") ||
		!strings.Contains(entryBody, "KillSignal=SIGTERM") ||
		!strings.Contains(entryArgs, "-udp") ||
		!strings.Contains(entryArgs, "-proxy-protocol 'send'") {
		t.Fatalf("entry unit/args missing expected hardening or flags:\n%s\n%s", entryBody, entryArgs)
	}

	_, transitBody, transitArgs, err := buildUnitAndArgs(sTransit, r, r.TransitPort, r.Destination, "192.0.2.10/32")
	if err != nil {
		t.Fatalf("transit buildUnitAndArgs failed: %v", err)
	}
	if !strings.Contains(transitArgs, "-proxy-protocol 'both'") || !strings.Contains(transitBody, "'edge.example.com:443'") {
		t.Fatalf("transit unit/args missing -proxy-protocol both or target:\n%s\n%s", transitBody, transitArgs)
	}

	rTLS := r
	rTLS.TLSMode = "tunnel"
	rTLS.TLSSNI = "transit.example.com"
	rTLS.TLSPinSHA256 = strings.Repeat("ab", 32)
	rTLS.TLSCert = "/etc/xboardrelayplus/cert.pem"
	rTLS.TLSKey = "/etc/xboardrelayplus/key.pem"

	_, _, tlsEntryArgs, err := buildUnitAndArgs(sEntry, rTLS, rTLS.Port, "192.0.2.20:25443", "0.0.0.0/0")
	if err != nil {
		t.Fatalf("tls entry buildUnitAndArgs failed: %v", err)
	}
	if !strings.Contains(tlsEntryArgs, "-tls-mode 'client'") || !strings.Contains(tlsEntryArgs, "-tls-pin-sha256") {
		t.Fatalf("expected -tls-mode client and -tls-pin-sha256 in %q", tlsEntryArgs)
	}
	_, _, tlsTransitArgs, err := buildUnitAndArgs(sTransit, rTLS, rTLS.TransitPort, rTLS.Destination, "192.0.2.10/32")
	if err != nil {
		t.Fatalf("tls transit buildUnitAndArgs failed: %v", err)
	}
	if !strings.Contains(tlsTransitArgs, "-tls-mode 'server'") || !strings.Contains(tlsTransitArgs, "-tls-cert '/etc/xboardrelayplus/cert.pem'") {
		t.Fatalf("expected -tls-mode server and -tls-cert in %q", tlsTransitArgs)
	}
	_ = os.RemoveAll
}

func TestValidateListenAddr(t *testing.T) {
	if err := validateListenAddr("127.0.0.1:8787", false); err != nil {
		t.Fatalf("expected 127.0.0.1:8787 allowed: %v", err)
	}
	if err := validateListenAddr("[::1]:8787", false); err != nil {
		t.Fatalf("expected [::1]:8787 allowed: %v", err)
	}
	if err := validateListenAddr("0.0.0.0:8787", false); err == nil {
		t.Fatal("expected 0.0.0.0:8787 rejected without -allow-non-loopback")
	}
	if err := validateListenAddr("0.0.0.0:8787", true); err != nil {
		t.Fatalf("expected 0.0.0.0:8787 allowed with -allow-non-loopback: %v", err)
	}
	for _, allow := range []bool{false, true} {
		if err := validateListenAddr("bad-addr", allow); err == nil {
			t.Fatalf("expected invalid address rejected (allow=%v)", allow)
		}
	}
}

func TestHealthzBypassesAuthAndRateLimit(t *testing.T) {
	h := (&manager{}).handler("test-password")

	for i := 0; i < authMaxFailures+2; i++ {
		req := httptest.NewRequest("GET", "/healthz", nil)
		req.RemoteAddr = "127.0.0.1:54321"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "ok" {
			t.Fatalf("GET /healthz attempt %d: code=%d body=%q", i, w.Code, w.Body.String())
		}
	}

	headReq := httptest.NewRequest("HEAD", "/healthz", nil)
	headReq.RemoteAddr = "127.0.0.1:54321"
	headW := httptest.NewRecorder()
	h.ServeHTTP(headW, headReq)
	if headW.Code != http.StatusOK || headW.Body.Len() != 0 {
		t.Fatalf("HEAD /healthz: code=%d bodyLen=%d", headW.Code, headW.Body.Len())
	}

	rootReq := httptest.NewRequest("GET", "/", nil)
	rootReq.RemoteAddr = "127.0.0.1:54321"
	rootW := httptest.NewRecorder()
	h.ServeHTTP(rootW, rootReq)
	if rootW.Code != http.StatusUnauthorized {
		t.Fatalf("expected GET / without auth to return 401 (not 429), got %d", rootW.Code)
	}
}
