package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed index.html
var page []byte

const (
	authMaxFailures = 10
	authWindow      = 5 * time.Minute
)

var errBusy = errors.New("operation already in progress for target")

type operator interface {
	install(Server, string) error
	operate(Server, Route, int, string, string, string) error
}

type manager struct {
	mu sync.RWMutex
	inventory
	path string
	ops  operator

	busyMu sync.Mutex
	busy   map[string]bool
}

type input struct {
	Action, ID, Name, IP, Fingerprint, Password, Entry, Transit, Destination string
	Port, TransitPort                                                        int
	UDP, ProxyProtocol                                                       bool
	TLSMode, TLSSNI, TLSPinSHA256, TLSCert, TLSKey                           string
}

type authFailureBucket struct {
	count   int
	resetAt time.Time
}

type authLimiter struct {
	mu      sync.Mutex
	entries map[string]*authFailureBucket
}

func newAuthLimiter() *authLimiter {
	return &authLimiter{entries: make(map[string]*authFailureBucket)}
}

func (l *authLimiter) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}

func (l *authLimiter) isBlocked(r *http.Request) bool {
	key := l.clientIP(r)
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.entries[key]
	if !ok {
		return false
	}
	if now.After(b.resetAt) {
		delete(l.entries, key)
		return false
	}
	return b.count >= authMaxFailures
}

func (l *authLimiter) recordFailure(r *http.Request) {
	key := l.clientIP(r)
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.entries[key]
	if !ok || now.After(b.resetAt) {
		l.entries[key] = &authFailureBucket{count: 1, resetAt: now.Add(authWindow)}
		return
	}
	b.count++
}

func (l *authLimiter) reset(r *http.Request) {
	key := l.clientIP(r)
	l.mu.Lock()
	delete(l.entries, key)
	l.mu.Unlock()
}

func uid() string { b := make([]byte, 12); _, _ = rand.Read(b); return hex.EncodeToString(b) }

func (m *manager) acquireBusy(keys ...string) (func(), bool) {
	m.busyMu.Lock()
	defer m.busyMu.Unlock()
	if m.busy == nil {
		m.busy = make(map[string]bool)
	}
	for _, k := range keys {
		if k != "" && m.busy[k] {
			return nil, false
		}
	}
	for _, k := range keys {
		if k != "" {
			m.busy[k] = true
		}
	}
	return func() {
		m.busyMu.Lock()
		for _, k := range keys {
			if k != "" {
				delete(m.busy, k)
			}
		}
		m.busyMu.Unlock()
	}, true
}

func (m *manager) snapshotInventoryLocked() inventory {
	servers := make([]Server, len(m.Servers))
	copy(servers, m.Servers)
	routes := make([]Route, len(m.Routes))
	copy(routes, m.Routes)
	return inventory{Servers: servers, Routes: routes}
}

// storeLocked persists m.inventory atomically; caller must hold m.mu (write lock).
func (m *manager) storeLocked() error {
	b, e := json.MarshalIndent(m.inventory, "", "  ")
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(m.path), ".inventory-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(f.Name(), m.path)
}

func (m *manager) serverLocked(id string) (Server, bool) {
	for _, s := range m.Servers {
		if s.ID == id {
			return s, true
		}
	}
	return Server{}, false
}

func portOK(p int) bool { return p >= 1024 && p <= 65535 }

func (m *manager) validateLocked(r Route) error {
	if _, ok := m.serverLocked(r.Entry); !ok {
		return errors.New("select an entry server")
	}
	if r.Transit != "" {
		if _, ok := m.serverLocked(r.Transit); !ok || r.Transit == r.Entry || !portOK(r.TransitPort) {
			return errors.New("choose a different transit server and valid transit port")
		}
	}
	if err := validTarget(r.Destination, false); err != nil || !portOK(r.Port) {
		return errors.New("enter a valid destination host:port and an entry port from 1024 to 65535")
	}
	dstHost, _, _ := net.SplitHostPort(strings.TrimSpace(r.Destination))
	for _, s := range m.Servers {
		if s.IP == dstHost {
			return errors.New("exit must be separate from managed relay servers")
		}
	}
	for _, q := range m.Routes {
		if q.ID == r.ID {
			continue
		}
		for host, p := range map[string]int{r.Entry: r.Port, r.Transit: r.TransitPort} {
			if host != "" && ((q.Entry == host && q.Port == p) || (q.Transit == host && q.TransitPort == p)) {
				return errors.New("listener port already reserved")
			}
		}
	}
	return validateRouteTLS(r)
}

// deploy invokes SSH operations with copied Server structs, safe to run with m.mu unlocked.
func (m *manager) deploy(entry Server, hk Server, hasTransit bool, r Route, action string) error {
	next := r.Destination
	if hasTransit {
		next = fmt.Sprintf("%s:%d", hk.IP, r.TransitPort)
		if action == "stop" {
			if e := m.ops.operate(entry, r, r.Port, next, "0.0.0.0/0", "stop"); e != nil {
				return e
			}
			return m.ops.operate(hk, r, r.TransitPort, r.Destination, entry.IP+"/32", "stop")
		}
		if e := m.ops.operate(hk, r, r.TransitPort, r.Destination, entry.IP+"/32", "test"); e != nil {
			return fmt.Errorf("transit to destination: %w", e)
		}
		if action == "start" {
			if e := m.ops.operate(hk, r, r.TransitPort, r.Destination, entry.IP+"/32", "start"); e != nil {
				return e
			}
		}
	}
	if action != "stop" {
		if e := m.ops.operate(entry, r, r.Port, next, "0.0.0.0/0", "test"); e != nil {
			return fmt.Errorf("entry to upstream: %w", e)
		}
	}
	if action == "test" {
		return m.ops.operate(entry, r, r.Port, fmt.Sprintf("127.0.0.1:%d", r.Port), "0.0.0.0/0", "test")
	}
	return m.ops.operate(entry, r, r.Port, next, "0.0.0.0/0", action)
}

func (m *manager) change(x input) (string, error) {
	switch x.Action {
	case "server":
		if strings.TrimSpace(x.Name) == "" || !validIP(x.IP) || x.Port < 1 || x.Port > 65535 || !regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`).MatchString(x.Fingerprint) {
			return "", errors.New("check the server name, IPv4 address, SSH port and ED25519 fingerprint")
		}
		release, ok := m.acquireBusy("server-ip:" + x.IP)
		if !ok {
			return "", errBusy
		}
		defer release()

		m.mu.RLock()
		for _, s := range m.Servers {
			if s.IP == x.IP {
				m.mu.RUnlock()
				return "", errors.New("this server already exists")
			}
		}
		m.mu.RUnlock()

		s := Server{uid(), x.Name, x.IP, x.Fingerprint, x.Port}
		if e := m.ops.install(s, x.Password); e != nil {
			return "", e
		}

		m.mu.Lock()
		defer m.mu.Unlock()
		for _, existing := range m.Servers {
			if existing.IP == x.IP {
				return "", errors.New("this server already exists")
			}
		}
		snap := m.snapshotInventoryLocked()
		m.Servers = append(m.Servers, s)
		if err := m.storeLocked(); err != nil {
			m.inventory = snap
			return "", err
		}
		return "", nil

	case "removeServer":
		release, ok := m.acquireBusy("server:" + x.ID)
		if !ok {
			return "", errBusy
		}
		defer release()

		m.mu.Lock()
		defer m.mu.Unlock()
		for _, r := range m.Routes {
			if r.Entry == x.ID || r.Transit == x.ID {
				return "", errors.New("remove the server’s routes first")
			}
		}
		snap := m.snapshotInventoryLocked()
		for i, s := range m.Servers {
			if s.ID == x.ID {
				m.Servers = append(m.Servers[:i], m.Servers[i+1:]...)
				break
			}
		}
		if err := m.storeLocked(); err != nil {
			m.inventory = snap
			return "", err
		}
		return "", nil

	case "route":
		if strings.TrimSpace(x.Name) == "" {
			return "", errors.New("name is required")
		}
		if x.ID != "" && !validRouteID(x.ID) {
			return "", errors.New("invalid route ID")
		}
		if x.ID != "" {
			release, ok := m.acquireBusy("route:" + x.ID)
			if !ok {
				return "", errBusy
			}
			defer release()
		}

		m.mu.Lock()
		defer m.mu.Unlock()
		r := Route{
			ID:            x.ID,
			Name:          x.Name,
			Entry:         x.Entry,
			Transit:       x.Transit,
			Destination:   x.Destination,
			State:         "Stopped",
			Port:          x.Port,
			TransitPort:   x.TransitPort,
			UDP:           x.UDP,
			ProxyProtocol: x.ProxyProtocol,
			TLSMode:       strings.TrimSpace(x.TLSMode),
			TLSSNI:        strings.TrimSpace(x.TLSSNI),
			TLSPinSHA256:  strings.TrimSpace(x.TLSPinSHA256),
			TLSCert:       strings.TrimSpace(x.TLSCert),
			TLSKey:        strings.TrimSpace(x.TLSKey),
		}
		if e := m.validateLocked(r); e != nil {
			return "", e
		}
		snap := m.snapshotInventoryLocked()
		if r.ID == "" {
			r.ID = uid()
			m.Routes = append(m.Routes, r)
		} else {
			found := false
			for i, q := range m.Routes {
				if q.ID == r.ID {
					if q.State != "Stopped" {
						return "", errors.New("stop the relay before editing")
					}
					m.Routes[i] = r
					found = true
					break
				}
			}
			if !found {
				return "", errors.New("route no longer exists")
			}
		}
		if err := m.storeLocked(); err != nil {
			m.inventory = snap
			return "", err
		}
		return "", nil

	case "delete":
		release, ok := m.acquireBusy("route:" + x.ID)
		if !ok {
			return "", errBusy
		}
		defer release()

		m.mu.Lock()
		defer m.mu.Unlock()
		for i, q := range m.Routes {
			if q.ID != x.ID {
				continue
			}
			if q.State != "Stopped" {
				return "", errors.New("stop the relay before deleting")
			}
			snap := m.snapshotInventoryLocked()
			m.Routes = append(m.Routes[:i], m.Routes[i+1:]...)
			if err := m.storeLocked(); err != nil {
				m.inventory = snap
				return "", err
			}
			return "", nil
		}
		return "", errors.New("unknown action or route")

	case "test", "start", "stop":
		release, ok := m.acquireBusy("route:" + x.ID)
		if !ok {
			return "", errBusy
		}
		defer release()

		m.mu.Lock()
		idx := -1
		var q Route
		for i, item := range m.Routes {
			if item.ID == x.ID {
				idx = i
				q = item
				break
			}
		}
		if idx < 0 {
			m.mu.Unlock()
			return "", errors.New("unknown action or route")
		}
		entry, ok := m.serverLocked(q.Entry)
		if !ok {
			m.mu.Unlock()
			return "", errors.New("entry server missing")
		}
		var hk Server
		hasTransit := q.Transit != ""
		if hasTransit {
			hk, ok = m.serverLocked(q.Transit)
			if !ok {
				m.mu.Unlock()
				return "", errors.New("transit server missing")
			}
		}

		if x.Action == "test" {
			m.mu.Unlock()
			if q.State != "Running" {
				return "", errors.New("start the route before testing its listeners")
			}
			return "TCP connections verified at the entry listener and each upstream hop.", m.deploy(entry, hk, hasTransit, q, "test")
		}

		snap := m.snapshotInventoryLocked()
		m.Routes[idx].State = "Needs reconciliation"
		if e := m.storeLocked(); e != nil {
			m.inventory = snap
			m.mu.Unlock()
			return "", e
		}
		m.mu.Unlock()

		// Execute slow SSH operations outside m.mu so concurrent reads/GETs remain non-blocking.
		if e := m.deploy(entry, hk, hasTransit, q, x.Action); e != nil {
			return "", e
		}

		m.mu.Lock()
		defer m.mu.Unlock()
		for i := range m.Routes {
			if m.Routes[i].ID == x.ID {
				snapAfter := m.snapshotInventoryLocked()
				if x.Action == "start" {
					m.Routes[i].State = "Running"
				} else {
					m.Routes[i].State = "Stopped"
				}
				if err := m.storeLocked(); err != nil {
					m.inventory = snapAfter
					return "", err
				}
				return "", nil
			}
		}
		return "", errors.New("route removed during operation")

	default:
		return "", errors.New("unknown action or route")
	}
}

func (m *manager) handler(password string) http.HandlerFunc {
	expected := sha256.Sum256([]byte(password))
	limiter := newAuthLimiter()
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")

		if r.URL.Path == "/healthz" && (r.Method == "GET" || r.Method == "HEAD") {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			if r.Method == "GET" {
				_, _ = w.Write([]byte("ok\n"))
			}
			return
		}

		if limiter.isBlocked(r) {
			w.Header().Set("Retry-After", "300")
			http.Error(w, "Too many authentication attempts", http.StatusTooManyRequests)
			return
		}

		user, p, ok := r.BasicAuth()
		hash := sha256.Sum256([]byte(p))
		if !ok || user != "admin" || subtle.ConstantTimeCompare(hash[:], expected[:]) != 1 {
			limiter.recordFailure(r)
			w.Header().Set("WWW-Authenticate", `Basic realm="XboardRelayPlus"`)
			http.Error(w, "Sign in as admin", http.StatusUnauthorized)
			return
		}
		limiter.reset(r)

		if r.URL.Path == "/" && r.Method == "GET" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(page)
			return
		}
		if r.URL.Path != "/api" {
			http.NotFound(w, r)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		msg := ""
		if r.Method == "POST" {
			if r.Header.Get("X-Relay-Panel") != "1" {
				http.Error(w, "invalid request", http.StatusForbidden)
				return
			}
			if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" && sfs != "none" {
				http.Error(w, "cross-site request rejected", http.StatusForbidden)
				return
			}
			var x input
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&x) != nil {
				http.Error(w, "invalid JSON", http.StatusBadRequest)
				return
			}
			var err error
			msg, err = m.change(x)
			if err != nil {
				code := http.StatusBadRequest
				if errors.Is(err, errBusy) {
					code = http.StatusConflict
				}
				w.WriteHeader(code)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
		} else if r.Method != "GET" {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		m.mu.RLock()
		snap := m.snapshotInventoryLocked()
		m.mu.RUnlock()

		_ = json.NewEncoder(w).Encode(struct {
			inventory
			Message string
		}{snap, msg})
	}
}

// validateListenAddr ensures the panel only binds to loopback unless the operator
// explicitly opts into non-loopback binding inside an isolated container bridge network.
func validateListenAddr(addr string, allowNonLoopback bool) error {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil {
		return errors.New("use a loopback listener with an HTTPS reverse proxy for remote access")
	}
	if !ap.Addr().IsLoopback() && !allowNonLoopback {
		return errors.New("use a loopback listener with an HTTPS reverse proxy for remote access")
	}
	return nil
}

func main() {
	dir := flag.String("data", "relay-data", "private state directory")
	bin := flag.String("bin", "bin", "Linux agent binary directory")
	addr := flag.String("listen", "127.0.0.1:8787", "loopback HTTP listener behind HTTPS proxy")
	allowNonLoopback := flag.Bool("allow-non-loopback", false, "allow binding non-loopback address (only inside isolated containers behind a host loopback port mapping)")
	flag.Parse()
	if e := validateListenAddr(*addr, *allowNonLoopback); e != nil {
		log.Fatal(e)
	}
	pass := os.Getenv("RELAY_ADMIN_PASSWORD")
	if len(pass) < 12 {
		log.Fatal("set RELAY_ADMIN_PASSWORD to at least 12 characters")
	}
	if e := os.MkdirAll(*dir, 0700); e != nil {
		log.Fatal(e)
	}
	// Acquire the listening socket before opening mutable state.
	l, e := net.Listen("tcp", *addr)
	if e != nil {
		log.Fatal(e)
	}
	defer l.Close()
	key, e := loadKey(*dir)
	if e != nil {
		log.Fatal(e)
	}
	m := manager{path: filepath.Join(*dir, "inventory.json"), ops: remote{key, *bin}}
	b, e := os.ReadFile(m.path)
	if e == nil {
		if e = json.Unmarshal(b, &m.inventory); e != nil {
			log.Fatal(e)
		}
	} else if !os.IsNotExist(e) {
		log.Fatal(e)
	}
	log.Print("XboardRelayPlus at http://", *addr)
	srv := http.Server{
		Handler:           m.handler(pass),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		<-sigCtx.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
