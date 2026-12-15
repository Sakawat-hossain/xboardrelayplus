package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
)

const (
	tlsModeNone   = "none"
	tlsModeClient = "client"
	tlsModeServer = "server"
)

type tlsConfigOptions struct {
	mode      string
	certFile  string
	keyFile   string
	sni       string
	caFile    string
	pinSHA256 string
}

func parseTLSMode(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", tlsModeNone:
		return tlsModeNone, nil
	case tlsModeClient, tlsModeServer:
		return strings.ToLower(strings.TrimSpace(raw)), nil
	default:
		return "", fmt.Errorf("invalid -tls-mode %q: want none, client, or server", raw)
	}
}

func normalizePinSHA256(pin string) ([]byte, error) {
	s := strings.TrimSpace(pin)
	if s == "" {
		return nil, nil
	}
	s = strings.TrimPrefix(strings.ToLower(s), "sha256:")
	s = strings.ReplaceAll(s, ":", "")
	raw, err := hex.DecodeString(s)
	if err != nil || len(raw) != sha256.Size {
		return nil, fmt.Errorf("invalid -tls-pin-sha256 (expected 64 hex chars)")
	}
	return raw, nil
}

func buildServerTLSConfig(opts tlsConfigOptions) (*tls.Config, error) {
	if opts.certFile == "" || opts.keyFile == "" {
		return nil, errors.New("-tls-cert and -tls-key are required when -tls-mode=server")
	}
	cert, err := tls.LoadX509KeyPair(opts.certFile, opts.keyFile)
	if err != nil {
		return nil, fmt.Errorf("load TLS keypair: %w", err)
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
	}, nil
}

func buildClientTLSConfig(opts tlsConfigOptions) (*tls.Config, error) {
	pinBytes, err := normalizePinSHA256(opts.pinSHA256)
	if err != nil {
		return nil, err
	}

	var roots *x509.CertPool
	if opts.caFile != "" {
		pemData, err := os.ReadFile(opts.caFile)
		if err != nil {
			return nil, fmt.Errorf("read -tls-ca: %w", err)
		}
		roots = x509.NewCertPool()
		if !roots.AppendCertsFromPEM(pemData) {
			return nil, errors.New("no valid PEM certificates in -tls-ca")
		}
	}

	cfg := &tls.Config{
		MinVersion: tls.VersionTLS13,
		ServerName: strings.TrimSpace(opts.sni),
		RootCAs:    roots,
	}

	if len(pinBytes) > 0 {
		// Pin mode relies on strict SHA-256 verification of the server leaf certificate,
		// enabling self-signed or private transit certificates without a public CA.
		if opts.caFile == "" {
			cfg.InsecureSkipVerify = true
		}
		cfg.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("tls pin check: server presented no certificate")
			}
			sum := sha256.Sum256(rawCerts[0])
			if subtle.ConstantTimeCompare(sum[:], pinBytes) != 1 {
				return errors.New("tls certificate SHA-256 pin mismatch")
			}
			return nil
		}
	}

	return cfg, nil
}

type tunedTLSListener struct {
	net.Listener
	tlsCfg *tls.Config
}

func (l *tunedTLSListener) Accept() (net.Conn, error) {
	raw, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	tuneTCPConn(raw)
	conn := tls.Server(raw, l.tlsCfg)
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err == nil {
		if err := conn.Handshake(); err != nil {
			_ = raw.Close()
			return nil, err
		}
		_ = conn.SetDeadline(time.Time{})
	}
	return conn, nil
}

func dialUpstreamConn(ctx context.Context, targetAddr string, clientTLSCfg *tls.Config) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	raw, err := dialer.DialContext(ctx, "tcp", targetAddr)
	if err != nil {
		return nil, err
	}
	tuneTCPConn(raw)
	if clientTLSCfg == nil {
		return raw, nil
	}

	tlsConn := tls.Client(raw, clientTLSCfg)
	hsCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := tlsConn.HandshakeContext(hsCtx); err != nil {
		_ = raw.Close()
		return nil, err
	}
	return tlsConn, nil
}
