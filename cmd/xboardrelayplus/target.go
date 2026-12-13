package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const defaultDNSTTL = 30 * time.Second

var hostnamePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*\.?$`)

var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

type targetResolver struct {
	raw          string
	host         string
	port         string
	isLiteral    bool
	literal      netip.AddrPort
	dnsTTL       time.Duration
	allowPrivate bool

	mu        sync.RWMutex
	cachedIP  netip.Addr
	expiresAt time.Time
}

func isAlwaysBlockedIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() {
		return true
	}
	if ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return true
	}
	// Block 0.0.0.0/8 ("this host on this network").
	if ip.Is4() && ip.As4()[0] == 0 {
		return true
	}
	return false
}

func isAllowedResolvedIP(ip netip.Addr, allowPrivate bool) bool {
	ip = ip.Unmap()
	if isAlwaysBlockedIP(ip) {
		return false
	}
	if allowPrivate {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || cgnatPrefix.Contains(ip) {
		return false
	}
	return true
}

func newTargetResolver(raw string, dnsTTL time.Duration, allowPrivate bool) (*targetResolver, error) {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("invalid target %q: %w", raw, err)
	}
	portNum, err := strconv.Atoi(portStr)
	if err != nil || portNum < 1 || portNum > 65535 {
		return nil, fmt.Errorf("invalid target port in %q", raw)
	}
	if host == "" {
		return nil, fmt.Errorf("empty target host in %q", raw)
	}
	if dnsTTL <= 0 {
		dnsTTL = defaultDNSTTL
	}

	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if isAlwaysBlockedIP(ip) {
			return nil, fmt.Errorf("blocked target IP %s", ip)
		}
		return &targetResolver{
			raw:          raw,
			host:         ip.String(),
			port:         strconv.Itoa(portNum),
			isLiteral:    true,
			literal:      netip.AddrPortFrom(ip, uint16(portNum)),
			dnsTTL:       dnsTTL,
			allowPrivate: allowPrivate,
		}, nil
	}

	if len(host) > 253 || !hostnamePattern.MatchString(host) {
		return nil, fmt.Errorf("invalid target hostname %q", host)
	}

	return &targetResolver{
		raw:          raw,
		host:         host,
		port:         strconv.Itoa(portNum),
		dnsTTL:       dnsTTL,
		allowPrivate: allowPrivate,
	}, nil
}

func (tr *targetResolver) resolve(ctx context.Context) (string, error) {
	if tr == nil {
		return "", errors.New("missing upstream target")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if tr.isLiteral {
		return tr.literal.String(), nil
	}

	now := time.Now()
	tr.mu.RLock()
	if tr.cachedIP.IsValid() && now.Before(tr.expiresAt) {
		addr := net.JoinHostPort(tr.cachedIP.String(), tr.port)
		tr.mu.RUnlock()
		return addr, nil
	}
	lastGood := tr.cachedIP
	tr.mu.RUnlock()

	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	ips, err := net.DefaultResolver.LookupNetIP(lookupCtx, "ip", tr.host)
	if err != nil {
		if lastGood.IsValid() {
			return net.JoinHostPort(lastGood.String(), tr.port), nil
		}
		return "", fmt.Errorf("resolve target %q: %w", tr.host, err)
	}

	var chosen netip.Addr
	for _, candidate := range ips {
		ip := candidate.Unmap()
		if !isAllowedResolvedIP(ip, tr.allowPrivate) {
			continue
		}
		if !chosen.IsValid() || (ip.Is4() && !chosen.Is4()) {
			chosen = ip
		}
	}
	if !chosen.IsValid() {
		return "", fmt.Errorf("target %q resolved only to blocked or private addresses", tr.host)
	}

	tr.mu.Lock()
	tr.cachedIP = chosen
	tr.expiresAt = time.Now().Add(tr.dnsTTL)
	tr.mu.Unlock()

	return net.JoinHostPort(chosen.String(), tr.port), nil
}
