package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestControlAndDrain(t *testing.T) {
	exit, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer exit.Close()
	go func() {
		c, e := exit.Accept()
		if e == nil {
			defer c.Close()
			io.Copy(c, c)
		}
	}()
	states := make(chan desired, 2)
	panel := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" {
			http.Error(w, "denied", 401)
			return
		}
		json.NewEncoder(w).Encode(<-states)
	}))
	defer panel.Close()
	a := agent{id: "entry", token: "test", bind: "127.0.0.1:0", target: exit.Addr().String(), sources: netip.MustParsePrefix("127.0.0.0/8"), panel: panel.URL, client: panel.Client()}
	on, off := true, false
	states <- desired{&on, 1}
	if e := a.poll(); e != nil {
		t.Fatal(e)
	}
	addr := a.listener.Addr().String()
	c, e := net.Dial("tcp", addr)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	echo := func() {
		t.Helper()
		if _, e := c.Write([]byte("ok")); e != nil {
			t.Fatal(e)
		}
		b := make([]byte, 2)
		if _, e := io.ReadFull(c, b); e != nil || string(b) != "ok" {
			t.Fatal("echo failed", e)
		}
	}
	echo()
	states <- desired{&off, 2}
	if e := a.poll(); e != nil {
		t.Fatal(e)
	}
	if c2, e := net.Dial("tcp", addr); e == nil {
		c2.Close()
		t.Fatal("drained listener accepted a new client")
	}
	echo()
}

func TestTwoHopTCPForwarding(t *testing.T) {
	exit, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer exit.Close()
	go func() {
		c, e := exit.Accept()
		if e == nil {
			defer c.Close()
			payload, _ := io.ReadAll(c)
			c.Write(payload)
		}
	}()
	start := func(target string) net.Listener {
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		a := &agent{target: target, sources: netip.MustParsePrefix("127.0.0.1/32")}
		go a.accept(l)
		return l
	}
	hk := start(exit.Addr().String())
	defer hk.Close()
	entry := start(hk.Addr().String())
	defer entry.Close()
	c, e := net.Dial("tcp4", entry.Addr().String())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, e = c.Write([]byte("two-hop")); e != nil {
		t.Fatal(e)
	}
	c.(*net.TCPConn).CloseWrite()
	got, e := io.ReadAll(c)
	if e != nil || string(got) != "two-hop" {
		t.Fatal(string(got), e)
	}
}

func TestProxyProtocolV2Forwarding(t *testing.T) {
	exit, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer exit.Close()
	hdrCh := make(chan []byte, 1)
	go func() {
		c, e := exit.Accept()
		if e != nil {
			return
		}
		defer c.Close()
		buf := make([]byte, 28)
		if _, err := io.ReadFull(c, buf); err != nil {
			return
		}
		hdrCh <- buf
		_, _ = io.Copy(c, c)
	}()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	a := &agent{target: exit.Addr().String(), sources: netip.MustParsePrefix("127.0.0.1/32"), maxConns: 16384, proxyProtocolV2: true}
	go a.accept(l)

	c, err := net.Dial("tcp4", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Write([]byte("ppv2-ok")); err != nil {
		t.Fatal(err)
	}
	c.(*net.TCPConn).CloseWrite()
	got, err := io.ReadAll(c)
	if err != nil || string(got) != "ppv2-ok" {
		t.Fatalf("unexpected payload %q err=%v", string(got), err)
	}
	hdr := <-hdrCh
	if len(hdr) != 28 || hdr[12] != 0x21 || hdr[13] != 0x11 {
		t.Fatalf("unexpected PROXY v2 header: %x", hdr)
	}
}

func TestProxyProtocolV2TwoHopPreservesOriginalIP(t *testing.T) {
	exit, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer exit.Close()

	gotIP := make(chan string, 1)
	go func() {
		c, e := exit.Accept()
		if e != nil {
			return
		}
		defer c.Close()
		src, _, br, err := readProxyProtocolV2(c, 3*time.Second)
		if err != nil {
			return
		}
		gotIP <- src.String()
		_, _ = io.Copy(c, br)
	}()

	startRelay := func(target, mode string) net.Listener {
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		a := &agent{target: target, sources: netip.MustParsePrefix("127.0.0.1/32"), proxyProtocol: mode}
		go a.accept(l)
		t.Cleanup(func() { _ = l.Close() })
		return l
	}

	transit := startRelay(exit.Addr().String(), proxyProtoBoth)
	entry := startRelay(transit.Addr().String(), proxyProtoBoth)

	c, err := net.Dial("tcp4", entry.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))

	spoofSrc := &net.TCPAddr{IP: net.ParseIP("203.0.113.99"), Port: 54321}
	spoofDst := &net.TCPAddr{IP: net.ParseIP("198.51.100.1"), Port: 443}
	if err := writeProxyProtocolV2(c, spoofSrc, spoofDst); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte("hop2-ok")); err != nil {
		t.Fatal(err)
	}
	_ = c.(*net.TCPConn).CloseWrite()

	echo, err := io.ReadAll(c)
	if err != nil || string(echo) != "hop2-ok" {
		t.Fatalf("2-hop echo failed: %q err=%v", string(echo), err)
	}
	select {
	case src := <-gotIP:
		if src != "203.0.113.99:54321" {
			t.Fatalf("expected preserved client 203.0.113.99:54321, got %s", src)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for exit PROXY v2 header")
	}
}

func TestProxyProtocolAcceptRejectsRawConnection(t *testing.T) {
	exit, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer exit.Close()

	var accepted atomic.Bool
	go func() {
		c, e := exit.Accept()
		if e == nil {
			accepted.Store(true)
			_ = c.Close()
		}
	}()

	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	a := &agent{target: exit.Addr().String(), sources: netip.MustParsePrefix("127.0.0.1/32"), proxyProtocol: proxyProtoAccept}
	go a.accept(l)

	c, err := net.Dial("tcp4", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(time.Second))
	_, _ = c.Write([]byte("NOT-PROXY-V2-DATA\r\n"))
	buf := make([]byte, 16)
	_, err = c.Read(buf)
	if err == nil {
		t.Fatal("expected raw connection without PROXY v2 header to close")
	}
	if accepted.Load() {
		t.Fatal("expected relay not to dial upstream when PROXY v2 header is invalid")
	}
}

type flakyAcceptListener struct {
	net.Listener
	failOnce atomic.Bool
}

func (f *flakyAcceptListener) Accept() (net.Conn, error) {
	if f.failOnce.CompareAndSwap(true, false) {
		return nil, errors.New("too many open files")
	}
	return f.Listener.Accept()
}

func TestAcceptSurvivesTransientEMFILEError(t *testing.T) {
	exit, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer exit.Close()
	go func() {
		for {
			c, e := exit.Accept()
			if e != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	rawLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer rawLn.Close()
	flaky := &flakyAcceptListener{Listener: rawLn}
	flaky.failOnce.Store(true)

	a := &agent{target: exit.Addr().String(), sources: netip.MustParsePrefix("127.0.0.1/32")}
	go a.accept(flaky)

	c, err := net.Dial("tcp4", rawLn.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Write([]byte("survived")); err != nil {
		t.Fatal(err)
	}
	_ = c.(*net.TCPConn).CloseWrite()
	got, err := io.ReadAll(c)
	if err != nil || string(got) != "survived" {
		t.Fatalf("expected relay to survive transient accept error, got %q err=%v", string(got), err)
	}
}

func TestGracefulShutdownDrainsActiveConnection(t *testing.T) {
	exit, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer exit.Close()
	go func() {
		c, e := exit.Accept()
		if e == nil {
			defer c.Close()
			_, _ = io.Copy(c, c)
		}
	}()

	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a := &agent{
		target:       exit.Addr().String(),
		sources:      netip.MustParsePrefix("127.0.0.1/32"),
		listener:     l,
		drainTimeout: 2 * time.Second,
	}
	go a.accept(l)

	c, err := net.Dial("tcp4", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Write([]byte("a")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1)
	if _, err := io.ReadFull(c, buf); err != nil {
		t.Fatal(err)
	}

	shutDone := make(chan struct{})
	go func() {
		a.shutdown()
		close(shutDone)
	}()

	// Listener closes promptly while in-flight stream continues working.
	time.Sleep(50 * time.Millisecond)
	if c2, err := net.Dial("tcp4", l.Addr().String()); err == nil {
		_ = c2.Close()
		t.Fatal("expected listener closed during shutdown")
	}

	if _, err := c.Write([]byte("b")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(c, buf); err != nil || buf[0] != 'b' {
		t.Fatalf("active connection did not finish during drain: %v", err)
	}
	_ = c.Close()

	select {
	case <-shutDone:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown did not finish after active connection closed")
	}
}

func TestUDPForwardingSourceFilterAndTimeout(t *testing.T) {
	echoPC, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoPC.Close()
	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, e := echoPC.ReadFrom(buf)
			if e != nil {
				return
			}
			_, _ = echoPC.WriteTo(buf[:n], addr)
		}
	}()

	res, err := newTargetResolver(echoPC.LocalAddr().String(), time.Minute, true)
	if err != nil {
		t.Fatal(err)
	}
	relay, err := startUDPRelay("127.0.0.1:0", netip.MustParsePrefix("127.0.0.1/32"), res, 150*time.Millisecond, 16)
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()

	cli, err := net.Dial("udp4", relay.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	_ = cli.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := cli.Write([]byte("udp-ping")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 16)
	n, err := cli.Read(got)
	if err != nil || string(got[:n]) != "udp-ping" {
		t.Fatalf("UDP relay echo failed: %q err=%v", string(got[:n]), err)
	}

	// Wait past idle timeout to confirm session reaper cleans up.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if relay.activeCount() == 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if relay.activeCount() != 0 {
		t.Fatalf("expected UDP session reaper to clear idle sessions, got %d", relay.activeCount())
	}

	// Verify unauthorized source CIDR drops packets and creates 0 sessions.
	blockedRelay, err := startUDPRelay("127.0.0.1:0", netip.MustParsePrefix("198.51.100.0/24"), res, time.Second, 16)
	if err != nil {
		t.Fatal(err)
	}
	defer blockedRelay.Close()
	c2, err := net.Dial("udp4", blockedRelay.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	_, _ = c2.Write([]byte("denied"))
	_ = c2.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if n, err := c2.Read(got); err == nil && n > 0 {
		t.Fatalf("expected unauthorized source UDP packet to be dropped, got %q", string(got[:n]))
	}
	if blockedRelay.activeCount() != 0 {
		t.Fatalf("expected 0 UDP sessions for disallowed source, got %d", blockedRelay.activeCount())
	}
}

func TestTargetResolverAndSSRFChecks(t *testing.T) {
	for _, blocked := range []string{"0.0.0.0:443", "0.1.2.3:443", "169.254.169.254:80", "224.0.0.1:443"} {
		if _, err := newTargetResolver(blocked, time.Second, false); err == nil {
			t.Fatalf("expected SSRF block for literal %s", blocked)
		}
	}
	if _, err := newTargetResolver("bad host;rm:443", time.Second, false); err == nil {
		t.Fatal("expected shell metacharacter hostname to be rejected")
	}

	// Hostname resolving to localhost must be blocked unless allowPrivate=true.
	strictRes, err := newTargetResolver("localhost:443", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := strictRes.resolve(context.Background()); err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("expected localhost resolution to be blocked when allowPrivate=false, got err=%v", err)
	}

	privRes, err := newTargetResolver("localhost:443", time.Second, true)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := privRes.resolve(context.Background())
	if err != nil || !strings.HasSuffix(resolved, ":443") {
		t.Fatalf("expected localhost resolution with allowPrivate=true, got %q err=%v", resolved, err)
	}
	// Keep binary import used in case compiler optimizes check.
	var _ = binary.BigEndian
}
