package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	defaultMaxConns     = 16384
	defaultDrainTimeout = 15 * time.Second
)

type agent struct {
	id, bind, target, panel, token string
	sources                        netip.Prefix
	maxConns                       int
	proxyProtocolV2                bool
	proxyProtocol                  string
	enableUDP                      bool
	udpTimeout                     time.Duration
	maxUDPSessions                 int
	drainTimeout                   time.Duration
	allowPrivate                   bool
	tlsOpts                        tlsConfigOptions
	serverTLSCfg                   *tls.Config
	clientTLSCfg                   *tls.Config

	resolver *targetResolver
	active   atomic.Int32
	stopping atomic.Bool

	mu       sync.Mutex
	listener net.Listener
	udp      *udpRelay

	revision int64
	client   *http.Client
}

type desired struct {
	Enabled  *bool
	Revision int64
}

func (a *agent) effectiveProxyProto() string {
	mode, err := parseProxyProtoMode(a.proxyProtocol, a.proxyProtocolV2)
	if err != nil {
		return proxyProtoNone
	}
	return mode
}

func (a *agent) ensureResolver() (*targetResolver, error) {
	if a.resolver != nil {
		return a.resolver, nil
	}
	r, err := newTargetResolver(a.target, defaultDNSTTL, a.allowPrivate)
	if err != nil {
		return nil, err
	}
	a.resolver = r
	return r, nil
}

func (a *agent) poll() error {
	body, err := json.Marshal(map[string]any{"id": a.id, "listener": a.bind, "connections": a.active.Load(), "applied_revision": a.revision})
	if err != nil {
		return err
	}
	req, err := http.NewRequest("POST", a.panel, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("heartbeat HTTP %d", resp.StatusCode)
	}
	var state desired
	if err = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&state); err != nil {
		return err
	}
	if state.Enabled == nil || state.Revision < 1 || state.Revision < a.revision {
		return fmt.Errorf("invalid desired state")
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if *state.Enabled && a.listener == nil {
		rawLn, err := net.Listen("tcp", a.bind)
		if err != nil {
			return err
		}
		l := net.Listener(rawLn)
		if a.serverTLSCfg != nil {
			l = &tunedTLSListener{Listener: rawLn, tlsCfg: a.serverTLSCfg}
		}
		if a.enableUDP && a.udp == nil {
			res, err := a.ensureResolver()
			if err != nil {
				_ = l.Close()
				return err
			}
			ur, err := startUDPRelay(a.bind, a.sources, res, a.udpTimeout, a.maxUDPSessions)
			if err != nil {
				_ = l.Close()
				return err
			}
			a.udp = ur
		}
		a.listener = l
		go a.accept(l)
	} else if !*state.Enabled {
		if a.listener != nil {
			_ = a.listener.Close()
			a.listener = nil
		}
		if a.udp != nil {
			a.udp.Close()
			a.udp = nil
		}
	}
	a.revision = state.Revision
	return nil
}

func tuneTCPConn(c net.Conn) {
	tc, ok := c.(*net.TCPConn)
	if !ok {
		return
	}
	_ = tc.SetNoDelay(true)
	_ = tc.SetKeepAliveConfig(net.KeepAliveConfig{
		Enable:   true,
		Idle:     30 * time.Second,
		Interval: 10 * time.Second,
		Count:    3,
	})
}

func (a *agent) accept(l net.Listener) {
	maxConns := int32(a.maxConns)
	if maxConns <= 0 {
		maxConns = defaultMaxConns
	}
	backoff := 5 * time.Millisecond
	for {
		c, e := l.Accept()
		if e != nil {
			if a.stopping.Load() || errors.Is(e, net.ErrClosed) {
				return
			}
			log.Printf("accept error (retrying in %s): %v", backoff, e)
			time.Sleep(backoff)
			if backoff < time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = 5 * time.Millisecond

		tcpAddr, ok := c.RemoteAddr().(*net.TCPAddr)
		if !ok {
			_ = c.Close()
			continue
		}
		if a.sources.IsValid() && !a.sources.Contains(tcpAddr.AddrPort().Addr().Unmap()) {
			_ = c.Close()
			continue
		}
		if a.active.Add(1) > maxConns {
			a.active.Add(-1)
			_ = c.Close()
			continue
		}
		go a.handleConn(c)
	}
}

func (a *agent) handleConn(c net.Conn) {
	defer a.active.Add(-1)
	defer c.Close()

	tuneTCPConn(c)

	ppMode := a.effectiveProxyProto()
	srcAddr := c.RemoteAddr()
	dstAddr := c.LocalAddr()
	var br *bufio.Reader

	if proxyProtoNeedsAccept(ppMode) {
		var err error
		srcAddr, dstAddr, br, err = readProxyProtocolV2(c, 5*time.Second)
		if err != nil {
			return
		}
	}

	res, err := a.ensureResolver()
	if err != nil {
		return
	}
	targetAddr, err := res.resolve(context.Background())
	if err != nil {
		return
	}

	upstream, err := dialUpstreamConn(context.Background(), targetAddr, a.clientTLSCfg)
	if err != nil {
		return
	}
	defer upstream.Close()

	if proxyProtoNeedsSend(ppMode) {
		_ = upstream.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if err := writeProxyProtocolV2(upstream, srcAddr, dstAddr); err != nil {
			return
		}
		_ = upstream.SetWriteDeadline(time.Time{})
	}

	// Drain any application payload bytes buffered by readProxyProtocolV2 before
	// handing bare TCPConns to io.Copy (preserving Linux splice(2) zero-copy).
	if br != nil && br.Buffered() > 0 {
		if _, err := io.CopyN(upstream, br, int64(br.Buffered())); err != nil {
			return
		}
	}

	done := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		_ = dst.SetReadDeadline(time.Now().Add(30 * time.Second))
		done <- struct{}{}
	}
	go pipe(upstream, c)
	go pipe(c, upstream)
	<-done
	<-done
}

func (a *agent) shutdown() {
	a.stopping.Store(true)

	a.mu.Lock()
	l := a.listener
	a.listener = nil
	u := a.udp
	a.udp = nil
	a.mu.Unlock()

	if l != nil {
		_ = l.Close()
	}

	timeout := a.drainTimeout
	if timeout <= 0 {
		timeout = defaultDrainTimeout
	}
	deadline := time.Now().Add(timeout)

	if u != nil {
		remaining := time.Until(deadline)
		if remaining < 0 {
			remaining = 0
		}
		u.DrainAndClose(remaining)
	}

	for a.active.Load() > 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
}

func main() {
	var a agent
	var cidr string
	var dnsTTL time.Duration

	local := flag.Bool("standalone", false, "serve a locally configured relay")
	probe := flag.Bool("probe", false, "check the configured upstream TCP endpoint")
	flag.StringVar(&a.id, "id", "", "registered agent ID")
	flag.StringVar(&a.panel, "panel", "", "HTTPS panel origin")
	flag.StringVar(&a.bind, "listen", "", "local IP:port")
	flag.StringVar(&a.target, "target", "", "approved upstream IP:port or host:port")
	flag.StringVar(&cidr, "sources", "", "allowed client CIDR")
	flag.IntVar(&a.maxConns, "max-conns", defaultMaxConns, "maximum concurrent connections")
	flag.BoolVar(&a.proxyProtocolV2, "proxy-protocol-v2", false, "prepend HAProxy PROXY protocol v2 header to upstream (alias for -proxy-protocol send)")
	flag.StringVar(&a.proxyProtocol, "proxy-protocol", "", "PROXY protocol v2 mode: none, send, accept, or both")
	flag.DurationVar(&dnsTTL, "dns-ttl", defaultDNSTTL, "DNS cache TTL when target uses a hostname")
	flag.BoolVar(&a.allowPrivate, "allow-private-target", false, "allow hostname targets resolving to private or loopback IPs")
	flag.BoolVar(&a.enableUDP, "udp", false, "also forward UDP traffic alongside TCP")
	flag.DurationVar(&a.udpTimeout, "udp-timeout", defaultUDPTimeout, "idle timeout for UDP NAT sessions")
	flag.IntVar(&a.maxUDPSessions, "max-udp-sessions", defaultMaxUDPSessions, "maximum concurrent UDP sessions")
	flag.DurationVar(&a.drainTimeout, "drain-timeout", defaultDrainTimeout, "graceful drain wait before exit on SIGINT/SIGTERM")
	flag.StringVar(&a.tlsOpts.mode, "tls-mode", "none", "inter-relay TLS 1.3 tunnel mode: none, client, or server")
	flag.StringVar(&a.tlsOpts.certFile, "tls-cert", "", "server certificate PEM path when -tls-mode=server")
	flag.StringVar(&a.tlsOpts.keyFile, "tls-key", "", "server private key PEM path when -tls-mode=server")
	flag.StringVar(&a.tlsOpts.sni, "tls-sni", "", "TLS ServerName/SNI when -tls-mode=client")
	flag.StringVar(&a.tlsOpts.caFile, "tls-ca", "", "custom CA PEM path when -tls-mode=client")
	flag.StringVar(&a.tlsOpts.pinSHA256, "tls-pin-sha256", "", "pinned server certificate SHA-256 hex digest when -tls-mode=client")
	flag.Parse()

	tlsMode, err := parseTLSMode(a.tlsOpts.mode)
	if err != nil {
		log.Fatal(err)
	}
	a.tlsOpts.mode = tlsMode
	switch tlsMode {
	case tlsModeServer:
		a.serverTLSCfg, err = buildServerTLSConfig(a.tlsOpts)
		if err != nil {
			log.Fatal(err)
		}
	case tlsModeClient:
		a.clientTLSCfg, err = buildClientTLSConfig(a.tlsOpts)
		if err != nil {
			log.Fatal(err)
		}
	}

	mode, err := parseProxyProtoMode(a.proxyProtocol, a.proxyProtocolV2)
	if err != nil {
		log.Fatal(err)
	}
	a.proxyProtocol = mode

	a.sources, err = netip.ParsePrefix(cidr)
	if err != nil {
		log.Fatal("invalid source CIDR")
	}

	if ap, err := netip.ParseAddrPort(a.bind); err != nil || ap.Port() == 0 {
		log.Fatal("expected literal IP:port for -listen")
	}

	a.resolver, err = newTargetResolver(a.target, dnsTTL, a.allowPrivate)
	if err != nil {
		log.Fatal(err)
	}

	if *probe {
		addr, err := a.resolver.resolve(context.Background())
		if err != nil {
			log.Fatal(err)
		}
		c, err := net.DialTimeout("tcp", addr, 5*time.Second)
		if err != nil {
			log.Fatal(err)
		}
		c.Close()
		return
	}

	sigCtx, stopSig := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSig()

	if *local {
		rawLn, err := net.Listen("tcp", a.bind)
		if err != nil {
			log.Fatal(err)
		}
		l := net.Listener(rawLn)
		if a.serverTLSCfg != nil {
			l = &tunedTLSListener{Listener: rawLn, tlsCfg: a.serverTLSCfg}
		}
		a.mu.Lock()
		a.listener = l
		if a.enableUDP {
			ur, err := startUDPRelay(a.bind, a.sources, a.resolver, a.udpTimeout, a.maxUDPSessions)
			if err != nil {
				a.mu.Unlock()
				_ = l.Close()
				log.Fatal(err)
			}
			a.udp = ur
		}
		a.mu.Unlock()

		acceptDone := make(chan struct{})
		go func() {
			defer close(acceptDone)
			a.accept(l)
		}()

		select {
		case <-sigCtx.Done():
			a.shutdown()
			<-acceptDone
		case <-acceptDone:
		}
		return
	}

	u, err := url.Parse(a.panel)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		log.Fatal("invalid HTTPS origin")
	}
	a.panel = u.Scheme + "://" + u.Host + "/api/v2/relay/heartbeat"
	a.token = os.Getenv("RELAY_TOKEN")
	if a.id == "" || a.token == "" {
		log.Fatal("agent ID and RELAY_TOKEN required")
	}
	a.client = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		if err := a.poll(); err != nil {
			log.Printf("control: %v", err)
		}
		select {
		case <-sigCtx.Done():
			a.shutdown()
			return
		case <-ticker.C:
		}
	}
}
