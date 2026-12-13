package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultUDPTimeout     = 60 * time.Second
	defaultMaxUDPSessions = 4096
)

type udpSession struct {
	upstream   *net.UDPConn
	lastActive atomic.Int64
}

type udpRelay struct {
	pc          net.PacketConn
	sources     netip.Prefix
	target      *targetResolver
	timeout     time.Duration
	maxSessions int

	draining atomic.Bool

	mu       sync.Mutex
	sessions map[netip.AddrPort]*udpSession

	stopCh   chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
}

func startUDPRelay(bind string, sources netip.Prefix, target *targetResolver, timeout time.Duration, maxSessions int) (*udpRelay, error) {
	if timeout <= 0 {
		timeout = defaultUDPTimeout
	}
	if maxSessions <= 0 {
		maxSessions = defaultMaxUDPSessions
	}
	pc, err := net.ListenPacket("udp", bind)
	if err != nil {
		return nil, err
	}
	r := &udpRelay{
		pc:          pc,
		sources:     sources,
		target:      target,
		timeout:     timeout,
		maxSessions: maxSessions,
		sessions:    make(map[netip.AddrPort]*udpSession),
		stopCh:      make(chan struct{}),
	}
	r.wg.Add(2)
	go r.readLoop()
	go r.reaperLoop()
	return r, nil
}

func (r *udpRelay) Addr() net.Addr {
	if r == nil || r.pc == nil {
		return nil
	}
	return r.pc.LocalAddr()
}

func (r *udpRelay) activeCount() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	n := len(r.sessions)
	r.mu.Unlock()
	return n
}

func (r *udpRelay) readLoop() {
	defer r.wg.Done()
	buf := make([]byte, 64*1024)
	for {
		n, addr, err := r.pc.ReadFrom(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			select {
			case <-r.stopCh:
				return
			default:
				time.Sleep(5 * time.Millisecond)
				continue
			}
		}
		ua, ok := addr.(*net.UDPAddr)
		if !ok {
			continue
		}
		ap := ua.AddrPort()
		clientKey := netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
		if r.sources.IsValid() && !r.sources.Contains(clientKey.Addr()) {
			continue
		}
		sess := r.getOrCreateSession(clientKey, ua)
		if sess == nil {
			continue
		}
		sess.lastActive.Store(time.Now().UnixNano())
		_, _ = sess.upstream.Write(buf[:n])
	}
}

func (r *udpRelay) getOrCreateSession(clientKey netip.AddrPort, clientAddr *net.UDPAddr) *udpSession {
	r.mu.Lock()
	sess := r.sessions[clientKey]
	if sess != nil {
		r.mu.Unlock()
		return sess
	}
	if r.draining.Load() || len(r.sessions) >= r.maxSessions {
		r.mu.Unlock()
		return nil
	}
	r.mu.Unlock()

	targetAddr, err := r.target.resolve(context.Background())
	if err != nil {
		return nil
	}
	raddr, err := net.ResolveUDPAddr("udp", targetAddr)
	if err != nil {
		return nil
	}
	upstream, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		return nil
	}

	sess = &udpSession{upstream: upstream}
	sess.lastActive.Store(time.Now().UnixNano())

	r.mu.Lock()
	select {
	case <-r.stopCh:
		r.mu.Unlock()
		_ = upstream.Close()
		return nil
	default:
	}
	if existing := r.sessions[clientKey]; existing != nil {
		r.mu.Unlock()
		_ = upstream.Close()
		return existing
	}
	if len(r.sessions) >= r.maxSessions {
		r.mu.Unlock()
		_ = upstream.Close()
		return nil
	}
	r.sessions[clientKey] = sess
	r.mu.Unlock()

	r.wg.Add(1)
	go r.pumpUpstream(clientKey, clientAddr, sess)
	return sess
}

func (r *udpRelay) pumpUpstream(clientKey netip.AddrPort, clientAddr *net.UDPAddr, sess *udpSession) {
	defer r.wg.Done()
	defer r.removeSession(clientKey, sess)

	buf := make([]byte, 64*1024)
	for {
		_ = sess.upstream.SetReadDeadline(time.Now().Add(r.timeout))
		n, err := sess.upstream.Read(buf)
		if err != nil {
			return
		}
		sess.lastActive.Store(time.Now().UnixNano())
		_, _ = r.pc.WriteTo(buf[:n], clientAddr)
	}
}

func (r *udpRelay) removeSession(clientKey netip.AddrPort, sess *udpSession) {
	r.mu.Lock()
	cur := r.sessions[clientKey]
	if cur == sess {
		delete(r.sessions, clientKey)
	}
	r.mu.Unlock()
	_ = sess.upstream.Close()
}

func (r *udpRelay) reaperLoop() {
	defer r.wg.Done()
	interval := r.timeout / 2
	if interval > 5*time.Second {
		interval = 5 * time.Second
	}
	if interval < 25*time.Millisecond {
		interval = 25 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-r.stopCh:
			return
		case <-ticker.C:
			cutoff := time.Now().Add(-r.timeout).UnixNano()
			var expired []*udpSession
			r.mu.Lock()
			for k, s := range r.sessions {
				if s.lastActive.Load() < cutoff {
					expired = append(expired, s)
					delete(r.sessions, k)
				}
			}
			r.mu.Unlock()
			for _, s := range expired {
				_ = s.upstream.Close()
			}
		}
	}
}

func (r *udpRelay) DrainAndClose(drainTimeout time.Duration) {
	if r == nil {
		return
	}
	r.draining.Store(true)
	if drainTimeout > 0 {
		deadline := time.Now().Add(drainTimeout)
		for time.Now().Before(deadline) {
			if r.activeCount() == 0 {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	r.Close()
}

func (r *udpRelay) Close() {
	if r == nil {
		return
	}
	r.stopOnce.Do(func() {
		r.draining.Store(true)
		close(r.stopCh)
		_ = r.pc.Close()
		r.mu.Lock()
		for k, s := range r.sessions {
			_ = s.upstream.Close()
			delete(r.sessions, k)
		}
		r.mu.Unlock()
	})
	r.wg.Wait()
}
