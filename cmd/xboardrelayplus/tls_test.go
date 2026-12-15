package main

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func generateTestCertFiles(t *testing.T, dnsName string) (certPath, keyPath, pinHex string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: dnsName},
		DNSNames:     []string{dnsName},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(der)
	pinHex = hex.EncodeToString(sum[:])

	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	certPath = filepath.Join(dir, "cert.pem")
	keyPath = filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath, pinHex
}

func TestTLSTunnelPreservesClientIPWithProxyProtocolV2(t *testing.T) {
	certPath, keyPath, pinHex := generateTestCertFiles(t, "transit.example.test")

	// 1. Simulated final exit destination reading PROXY Protocol v2.
	destLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer destLn.Close()

	srcCh := make(chan string, 1)
	go func() {
		for {
			c, err := destLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				srcAddr, _, br, err := readProxyProtocolV2(conn, 2*time.Second)
				if err != nil {
					return
				}
				srcCh <- srcAddr.String()
				buf := make([]byte, 64)
				var n int
				if br != nil && br.Buffered() > 0 {
					n, _ = br.Read(buf)
				} else {
					n, _ = io.ReadAtLeast(conn, buf, 1)
				}
				_, _ = conn.Write([]byte("echo:" + string(buf[:n])))
			}(c)
		}
	}()
	_ = bufio.NewReader

	// 2. Transit/Exit relay: TLS 1.3 server + PROXY Protocol both (reads inside TLS, writes to destination).
	srvTLSCfg, err := buildServerTLSConfig(tlsConfigOptions{
		mode:     tlsModeServer,
		certFile: certPath,
		keyFile:  keyPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	transitRawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	transitLn := &tunedTLSListener{Listener: transitRawLn, tlsCfg: srvTLSCfg}
	transitRes, err := newTargetResolver(destLn.Addr().String(), time.Minute, true)
	if err != nil {
		t.Fatal(err)
	}
	transitAgent := &agent{
		sources:       netip.MustParsePrefix("127.0.0.0/8"),
		proxyProtocol: proxyProtoBoth,
		resolver:      transitRes,
		serverTLSCfg:  srvTLSCfg,
		listener:      transitLn,
	}
	defer transitAgent.shutdown()
	go transitAgent.accept(transitLn)

	// 3. Entry relay: plaintext TCP listener + TLS 1.3 client + PROXY Protocol send.
	cliTLSCfg, err := buildClientTLSConfig(tlsConfigOptions{
		mode:      tlsModeClient,
		sni:       "transit.example.test",
		pinSHA256: "sha256:" + strings.ToUpper(pinHex),
	})
	if err != nil {
		t.Fatal(err)
	}
	entryLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	entryRes, err := newTargetResolver(transitRawLn.Addr().String(), time.Minute, true)
	if err != nil {
		t.Fatal(err)
	}
	entryAgent := &agent{
		sources:       netip.MustParsePrefix("127.0.0.0/8"),
		proxyProtocol: proxyProtoSend,
		resolver:      entryRes,
		clientTLSCfg:  cliTLSCfg,
		listener:      entryLn,
	}
	defer entryAgent.shutdown()
	go entryAgent.accept(entryLn)

	client, err := net.DialTimeout("tcp", entryLn.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	clientAddr := client.LocalAddr().String()
	if _, err := client.Write([]byte("hello-tls-relay")); err != nil {
		t.Fatal(err)
	}

	reply, err := io.ReadAll(client)
	if err != nil {
		t.Fatal(err)
	}
	if string(reply) != "echo:hello-tls-relay" {
		t.Fatalf("reply = %q, want %q", string(reply), "echo:hello-tls-relay")
	}

	select {
	case gotSrc := <-srcCh:
		if gotSrc != clientAddr {
			t.Fatalf("destination saw source %q, want original client %q", gotSrc, clientAddr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for destination to receive client address")
	}
}

func TestTLSTunnelRejectsWrongSHA256Pin(t *testing.T) {
	certPath, keyPath, _ := generateTestCertFiles(t, "transit.example.test")
	srvTLSCfg, err := buildServerTLSConfig(tlsConfigOptions{
		mode:     tlsModeServer,
		certFile: certPath,
		keyFile:  keyPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tlsLn := &tunedTLSListener{Listener: rawLn, tlsCfg: srvTLSCfg}
	defer tlsLn.Close()

	go func() {
		c, err := tlsLn.Accept()
		if err == nil {
			_ = c.Close()
		}
	}()

	badCfg, err := buildClientTLSConfig(tlsConfigOptions{
		mode:      tlsModeClient,
		sni:       "transit.example.test",
		pinSHA256: strings.Repeat("0", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = dialUpstreamConn(t.Context(), rawLn.Addr().String(), badCfg)
	if err == nil {
		t.Fatal("expected wrong SHA-256 pin to fail TLS handshake")
	}
}
