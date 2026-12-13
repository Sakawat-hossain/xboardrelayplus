package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"time"
)

const (
	proxyProtoNone   = "none"
	proxyProtoSend   = "send"
	proxyProtoAccept = "accept"
	proxyProtoBoth   = "both"

	maxProxyV2HeaderLen = 4096
)

var proxyV2Sig = [12]byte{0x0D, 0x0A, 0x0D, 0x0A, 0x00, 0x0D, 0x0A, 0x51, 0x55, 0x49, 0x54, 0x0A}

func parseProxyProtoMode(mode string, legacySend bool) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(mode))
	if trimmed == "" {
		if legacySend {
			return proxyProtoSend, nil
		}
		return proxyProtoNone, nil
	}
	switch trimmed {
	case proxyProtoNone, proxyProtoSend, proxyProtoAccept, proxyProtoBoth:
		return trimmed, nil
	default:
		return "", fmt.Errorf("invalid -proxy-protocol mode %q (want none|send|accept|both)", mode)
	}
}

func proxyProtoNeedsAccept(mode string) bool {
	return mode == proxyProtoAccept || mode == proxyProtoBoth
}

func proxyProtoNeedsSend(mode string) bool {
	return mode == proxyProtoSend || mode == proxyProtoBoth
}

func addrPortFromNetAddr(addr net.Addr) (netip.AddrPort, bool) {
	if addr == nil {
		return netip.AddrPort{}, false
	}
	if ta, ok := addr.(*net.TCPAddr); ok {
		ap := ta.AddrPort()
		return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()), true
	}
	if ua, ok := addr.(*net.UDPAddr); ok {
		ap := ua.AddrPort()
		return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()), true
	}
	ap, err := netip.ParseAddrPort(addr.String())
	if err != nil {
		return netip.AddrPort{}, false
	}
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()), true
}

func writeProxyProtocolV2(dst net.Conn, srcAddr, dstAddr net.Addr) error {
	srcAP, ok1 := addrPortFromNetAddr(srcAddr)
	dstAP, ok2 := addrPortFromNetAddr(dstAddr)
	if !ok1 || !ok2 {
		return errors.New("proxyproto: non-IP endpoint cannot be encoded")
	}
	srcIP := srcAP.Addr().Unmap()
	dstIP := dstAP.Addr().Unmap()
	if srcIP.Is4() && dstIP.Is4() {
		var hdr [28]byte
		copy(hdr[:12], proxyV2Sig[:])
		hdr[12] = 0x21
		hdr[13] = 0x11
		binary.BigEndian.PutUint16(hdr[14:16], 12)
		s4 := srcIP.As4()
		d4 := dstIP.As4()
		copy(hdr[16:20], s4[:])
		copy(hdr[20:24], d4[:])
		binary.BigEndian.PutUint16(hdr[24:26], srcAP.Port())
		binary.BigEndian.PutUint16(hdr[26:28], dstAP.Port())
		_, err := dst.Write(hdr[:])
		return err
	}
	var hdr [52]byte
	copy(hdr[:12], proxyV2Sig[:])
	hdr[12] = 0x21
	hdr[13] = 0x21
	binary.BigEndian.PutUint16(hdr[14:16], 36)
	s6 := srcIP.As16()
	d6 := dstIP.As16()
	copy(hdr[16:32], s6[:])
	copy(hdr[32:48], d6[:])
	binary.BigEndian.PutUint16(hdr[48:50], srcAP.Port())
	binary.BigEndian.PutUint16(hdr[50:52], dstAP.Port())
	_, err := dst.Write(hdr[:])
	return err
}

func readProxyProtocolV2(src net.Conn, timeout time.Duration) (srcAddr, dstAddr net.Addr, br *bufio.Reader, err error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	_ = src.SetReadDeadline(time.Now().Add(timeout))
	defer func() { _ = src.SetReadDeadline(time.Time{}) }()

	br = bufio.NewReaderSize(src, 256)
	var fixed [16]byte
	if _, err = io.ReadFull(br, fixed[:]); err != nil {
		return nil, nil, nil, fmt.Errorf("read proxyproto v2 header: %w", err)
	}
	if !bytes.Equal(fixed[:12], proxyV2Sig[:]) {
		return nil, nil, nil, errors.New("proxyproto v2 signature mismatch")
	}
	verCmd := fixed[12]
	if verCmd&0xF0 != 0x20 {
		return nil, nil, nil, fmt.Errorf("unsupported proxyproto version 0x%x", verCmd>>4)
	}
	cmd := verCmd & 0x0F
	if cmd != 0x00 && cmd != 0x01 {
		return nil, nil, nil, fmt.Errorf("unsupported proxyproto command 0x%x", cmd)
	}

	famProto := fixed[13]
	addrLen := int(binary.BigEndian.Uint16(fixed[14:16]))
	if addrLen > maxProxyV2HeaderLen {
		return nil, nil, nil, fmt.Errorf("proxyproto v2 header length %d exceeds limit", addrLen)
	}
	payload := make([]byte, addrLen)
	if addrLen > 0 {
		if _, err = io.ReadFull(br, payload); err != nil {
			return nil, nil, nil, fmt.Errorf("read proxyproto v2 payload: %w", err)
		}
	}

	// LOCAL (0x0) or AF_UNSPEC (0x00) preserves the physical connection addresses.
	if cmd == 0x00 || famProto == 0x00 {
		return src.RemoteAddr(), src.LocalAddr(), br, nil
	}

	proto := famProto & 0x0F
	if proto != 0x01 && proto != 0x02 {
		return nil, nil, nil, fmt.Errorf("unsupported proxyproto transport protocol 0x%x", proto)
	}

	switch famProto & 0xF0 {
	case 0x10: // AF_INET
		if len(payload) < 12 {
			return nil, nil, nil, fmt.Errorf("truncated IPv4 proxyproto payload (%d bytes)", len(payload))
		}
		var s4, d4 [4]byte
		copy(s4[:], payload[0:4])
		copy(d4[:], payload[4:8])
		sPort := binary.BigEndian.Uint16(payload[8:10])
		dPort := binary.BigEndian.Uint16(payload[10:12])
		srcIP := net.IP(s4[:])
		dstIP := net.IP(d4[:])
		return &net.TCPAddr{IP: srcIP, Port: int(sPort)}, &net.TCPAddr{IP: dstIP, Port: int(dPort)}, br, nil
	case 0x20: // AF_INET6
		if len(payload) < 36 {
			return nil, nil, nil, fmt.Errorf("truncated IPv6 proxyproto payload (%d bytes)", len(payload))
		}
		var s6, d6 [16]byte
		copy(s6[:], payload[0:16])
		copy(d6[:], payload[16:32])
		sPort := binary.BigEndian.Uint16(payload[32:34])
		dPort := binary.BigEndian.Uint16(payload[34:36])
		srcIP := netip.AddrFrom16(s6).Unmap().AsSlice()
		dstIP := netip.AddrFrom16(d6).Unmap().AsSlice()
		return &net.TCPAddr{IP: srcIP, Port: int(sPort)}, &net.TCPAddr{IP: dstIP, Port: int(dPort)}, br, nil
	default:
		return nil, nil, nil, fmt.Errorf("unsupported proxyproto address family 0x%x", famProto>>4)
	}
}
