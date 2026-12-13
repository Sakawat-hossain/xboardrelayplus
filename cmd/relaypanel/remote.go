package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

const commandTimeout = 90 * time.Second

var (
	routeIDPattern  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	hostnamePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*\.?$`)
)

type Server struct {
	ID, Name, IP, Fingerprint string
	Port                      int
}
type Route struct {
	ID, Name, Entry, Transit, Destination, State string
	Port, TransitPort                            int
	UDP                                          bool `json:"udp,omitempty"`
	ProxyProtocol                                bool `json:"proxy_protocol,omitempty"`
}
type inventory struct {
	Servers []Server
	Routes  []Route
}
type remote struct {
	key ssh.Signer
	bin string
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

func validRouteID(id string) bool {
	return routeIDPattern.MatchString(id)
}

func validCIDR(cidr string) bool {
	_, err := netip.ParsePrefix(strings.TrimSpace(cidr))
	return err == nil
}

// validTarget validates host:port syntax for destinations (requiring a public/global IPv4
// or RFC-safe hostname unless allowLoopback is true for local health checks).
func validTarget(raw string, allowLoopback bool) error {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("invalid target %q: %w", raw, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("invalid target port in %q", raw)
	}
	if host == "" {
		return fmt.Errorf("empty target host in %q", raw)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if allowLoopback && ip.IsLoopback() {
			return nil
		}
		if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsLoopback() || (ip.Is4() && ip.As4()[0] == 0) {
			return fmt.Errorf("disallowed target IP %q", host)
		}
		return nil
	}
	if len(host) > 253 || !hostnamePattern.MatchString(host) {
		return fmt.Errorf("invalid target hostname %q", host)
	}
	return nil
}

func loadKey(dir string) (ssh.Signer, error) {
	path := filepath.Join(dir, "management.key")
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		_, key, e := ed25519.GenerateKey(rand.Reader)
		if e != nil {
			return nil, e
		}
		block, e := ssh.MarshalPrivateKey(key, "XboardRelayPlus")
		if e != nil {
			return nil, e
		}
		raw = pem.EncodeToMemory(block)
		f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return nil, e
		}
		_, e = f.Write(raw)
		closeErr := f.Close()
		if e != nil {
			return nil, e
		}
		if closeErr != nil {
			return nil, closeErr
		}
	} else if err != nil {
		return nil, err
	}
	return ssh.ParsePrivateKey(raw)
}

func (r remote) connect(s Server, password string) (*ssh.Client, error) {
	methods := []ssh.AuthMethod{ssh.PublicKeys(r.key)}
	if password != "" {
		methods = append(methods, ssh.Password(password))
	}
	cfg := &ssh.ClientConfig{User: "root", Auth: methods, HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
		if ssh.FingerprintSHA256(k) != s.Fingerprint {
			return fmt.Errorf("SSH host fingerprint mismatch (received %s)", ssh.FingerprintSHA256(k))
		}
		return nil
	}, HostKeyAlgorithms: []string{ssh.KeyAlgoED25519}, Timeout: 8 * time.Second}
	addr := net.JoinHostPort(s.IP, fmt.Sprint(s.Port))
	c, e := net.DialTimeout("tcp", addr, 8*time.Second)
	if e != nil {
		return nil, e
	}
	_ = c.SetDeadline(time.Now().Add(15 * time.Second))
	conn, ch, req, e := ssh.NewClientConn(c, addr, cfg)
	if e != nil {
		_ = c.Close()
		return nil, e
	}
	// Clear the handshake deadline so multi-step SSH commands use per-command timeouts.
	_ = c.SetDeadline(time.Time{})
	return ssh.NewClient(conn, ch, req), nil
}

func command(c *ssh.Client, cmd string, input io.Reader) (string, error) {
	session, e := c.NewSession()
	if e != nil {
		return "", e
	}
	defer session.Close()
	session.Stdin = input

	type result struct {
		out []byte
		err error
	}
	ch := make(chan result, 1)
	go func() {
		out, err := session.CombinedOutput(cmd)
		ch <- result{out: out, err: err}
	}()

	timer := time.NewTimer(commandTimeout)
	defer timer.Stop()

	select {
	case res := <-ch:
		if res.err != nil {
			return "", fmt.Errorf("remote operation: %w: %.300s", res.err, res.out)
		}
		return strings.TrimSpace(string(res.out)), nil
	case <-timer.C:
		_ = session.Signal(ssh.SIGKILL)
		_ = session.Close()
		return "", errors.New("remote operation timed out")
	}
}

func (r remote) install(s Server, password string) error {
	c, e := r.connect(s, password)
	if e != nil {
		return e
	}
	defer c.Close()
	arch, e := command(c, "test -d /run/systemd/system && uname -m", nil)
	if e != nil {
		return e
	}
	names := map[string]string{"x86_64": "amd64", "aarch64": "arm64"}
	name, ok := names[arch]
	if !ok {
		return fmt.Errorf("unsupported architecture %q", arch)
	}
	f, e := os.Open(filepath.Join(r.bin, "relay-linux-"+name))
	if e != nil {
		return e
	}
	defer f.Close()
	_, e = command(c, "set -eu; umask 077; t=$(mktemp /usr/local/bin/.relay.XXXXXX); trap 'rm -f \"$t\"' EXIT; cat > \"$t\"; chmod 0755 \"$t\"; mv -f \"$t\" /usr/local/bin/xboardrelayplus", f)
	if e != nil {
		return e
	}
	sysctlCmd := `set -eu
if [ -d /etc/sysctl.d ]; then
  cat > /etc/sysctl.d/99-xboardrelayplus.conf <<'EOF'
net.core.default_qdisc = fq
net.ipv4.tcp_congestion_control = bbr
net.core.rmem_max = 16777216
net.core.wmem_max = 16777216
net.ipv4.tcp_rmem = 4096 87380 16777216
net.ipv4.tcp_wmem = 4096 65536 16777216
EOF
  sysctl -p /etc/sysctl.d/99-xboardrelayplus.conf >/dev/null 2>&1 || sysctl --system >/dev/null 2>&1 || true
fi`
	if _, e = command(c, sysctlCmd, nil); e != nil {
		return e
	}
	pub := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(r.key.PublicKey())))
	_, e = command(c, "set -eu; umask 077; mkdir -p /root/.ssh; touch /root/.ssh/authorized_keys; read -r k; grep -Fqx -- \"$k\" /root/.ssh/authorized_keys || printf '%s\\n' \"$k\" >> /root/.ssh/authorized_keys", strings.NewReader("restrict "+pub+"\n"))
	if e != nil {
		return e
	}
	check, e := r.connect(s, "")
	if e != nil {
		return fmt.Errorf("verify panel SSH key: %w", e)
	}
	return check.Close()
}

func unitName(id string) string { return "xboardrelayplus-" + id + ".service" }

func buildUnitAndArgs(s Server, route Route, port int, target, source string) (unit, body, quotedArgs string, err error) {
	if !validRouteID(route.ID) {
		return "", "", "", fmt.Errorf("invalid route ID %q", route.ID)
	}
	if port < 1 || port > 65535 {
		return "", "", "", fmt.Errorf("invalid port %d", port)
	}
	if err := validTarget(target, true); err != nil {
		return "", "", "", err
	}
	if !validCIDR(source) {
		return "", "", "", fmt.Errorf("invalid source CIDR %q", source)
	}

	unit = unitName(route.ID)
	bind := net.JoinHostPort("0.0.0.0", fmt.Sprint(port))
	parts := []string{
		"-listen", shellQuote(bind),
		"-target", shellQuote(target),
		"-sources", shellQuote(source),
	}
	if route.UDP {
		parts = append(parts, "-udp")
	}
	if route.ProxyProtocol {
		ppMode := "send"
		if route.Transit != "" && s.ID == route.Transit {
			ppMode = "both"
		}
		parts = append(parts, "-proxy-protocol", shellQuote(ppMode))
	}
	quotedArgs = strings.Join(parts, " ")
	body = fmt.Sprintf(
		"[Unit]\nDescription=XboardRelayPlus relay (%s)\nAfter=network-online.target\n[Service]\nDynamicUser=yes\nNoNewPrivileges=yes\nProtectSystem=strict\nLimitNOFILE=1048576\nKillSignal=SIGTERM\nTimeoutStopSec=20\nExecStart=/usr/local/bin/xboardrelayplus -standalone %s\nRestart=on-failure\nRestartSec=3\n[Install]\nWantedBy=multi-user.target\n",
		route.ID, quotedArgs,
	)
	return unit, body, quotedArgs, nil
}

func (r remote) operate(s Server, route Route, port int, target, source, action string) error {
	unit, body, quotedArgs, err := buildUnitAndArgs(s, route, port, target, source)
	if err != nil {
		return err
	}
	c, e := r.connect(s, "")
	if e != nil {
		return e
	}
	defer c.Close()

	qUnit := shellQuote("/etc/systemd/system/" + unit)
	qUnitName := shellQuote(unit)
	switch action {
	case "test":
		_, e = command(c, "/usr/local/bin/xboardrelayplus -probe "+quotedArgs, nil)
	case "stop":
		_, e = command(c, fmt.Sprintf("set -eu; if test -f %s; then systemctl disable --now %s; rm -f %s; systemctl daemon-reload; fi", qUnit, qUnitName, qUnit), nil)
	case "start":
		_, e = command(c, fmt.Sprintf("set -eu; t=$(mktemp /etc/systemd/system/.relay.XXXXXX); trap 'rm -f \"$t\"' EXIT; cat > \"$t\"; chmod 0644 \"$t\"; mv -f \"$t\" %s; systemctl daemon-reload; systemctl enable --now %s; sleep 1; systemctl is-active --quiet %s", qUnit, qUnitName, qUnitName), bytes.NewBufferString(body))
	default:
		return fmt.Errorf("unknown operation")
	}
	return e
}

func validIP(s string) bool {
	ip, e := netip.ParseAddr(s)
	return e == nil && ip.Is4() && ip.IsGlobalUnicast() && !ip.IsLoopback()
}
