package proxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"time"
)

func (p *Proxy) HandleSOCKS(c net.Conn) {
	p.stats.Streams.Add(1)
	defer p.stats.Streams.Add(-1)
	defer c.Close()
	c = &countingConn{Conn: c, up: &p.stats.BytesUp, down: &p.stats.BytesDown}
	br := bufio.NewReaderSize(c, 32<<10)
	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil || hdr[0] != 5 {
		return
	}
	nmethods := int(hdr[1])
	methods := make([]byte, nmethods)
	if _, err := io.ReadFull(br, methods); err != nil {
		return
	}
	ok := false
	for _, m := range methods {
		if m == 0 {
			ok = true
		}
	}
	if !ok {
		_, _ = c.Write([]byte{5, 0xff})
		return
	}
	if _, err := c.Write([]byte{5, 0}); err != nil {
		return
	}
	var req [4]byte
	if _, err := io.ReadFull(br, req[:]); err != nil || req[0] != 5 {
		return
	}
	if req[1] != 1 { // CONNECT only
		_, _ = c.Write([]byte{5, 7, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	host, err := readSOCKSHost(br, req[3])
	if err != nil {
		_, _ = c.Write([]byte{5, 8, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	var portBuf [2]byte
	if _, err := io.ReadFull(br, portBuf[:]); err != nil {
		return
	}
	port := binary.BigEndian.Uint16(portBuf[:])
	target := net.JoinHostPort(host, strconv.Itoa(int(port)))
	if p.blocked(target) {
		p.stats.recordBlocked(hostOnly(target))
		_, _ = c.Write([]byte{5, 2, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}

	if p.opts.TLSProxy {
		// Reply first, then decide between TLS interception and raw relay by
		// peeking at the first byte.
		if !writeSOCKSOK(c) {
			return
		}
		// Some protocols wait for a server banner. Do not block forever on the
		// first client byte; fall through to a raw relay when it does not come.
		_ = c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		first, err := br.Peek(1)
		_ = c.SetReadDeadline(time.Time{})
		if err == nil && first[0] == 0x16 { // TLS handshake record
			// Raw TCP clients connect by IP after resolving DNS. Use SNI for
			// the certificate and for the upstream handshake when present.
			tlsHost := host
			if sni := clientHelloServerName(br); sni != "" {
				tlsHost = sni
			}
			cfg, err := p.ca.ServerTLSConfig(tlsHost)
			if err != nil {
				p.opts.Logf("SOCKS CA config failed")
				return
			}
			tlsConn := tls.Server(&bufferedConn{Conn: c, r: br}, cfg)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err := tlsConn.HandshakeContext(ctx); err != nil {
				p.opts.Logf("SOCKS TLS handshake failed: %v", err)
				return
			}
			authority := target
			if tlsHost != host {
				authority = net.JoinHostPort(tlsHost, strconv.Itoa(int(port)))
			}
			head := probePlaintext(tlsConn)
			client := &prefixConn{Conn: tlsConn, prefix: head}
			if looksLikeHTTP(head) {
				p.serveTLS(client, authority)
			} else {
				p.relayTLS(client, tlsHost, uint16(port))
			}
			return
		}
		up, err := net.DialTimeout("tcp", target, 20*time.Second)
		if err != nil {
			p.opts.Logf("SOCKS upstream connect failed")
			return
		}
		defer up.Close()
		relay(&bufferedConn{Conn: c, r: br}, up)
		return
	}

	up, err := net.DialTimeout("tcp", target, 20*time.Second)
	if err != nil {
		p.opts.Logf("SOCKS upstream connect failed")
		_, _ = c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	defer up.Close()
	if !writeSOCKSOK(c) {
		return
	}
	relay(&bufferedConn{Conn: c, r: br}, up)
}

func readSOCKSHost(r io.Reader, atyp byte) (string, error) {
	switch atyp {
	case 1:
		var b [4]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return "", err
		}
		return net.IP(b[:]).String(), nil
	case 3:
		var l [1]byte
		if _, err := io.ReadFull(r, l[:]); err != nil {
			return "", err
		}
		b := make([]byte, int(l[0]))
		if _, err := io.ReadFull(r, b); err != nil {
			return "", err
		}
		return string(b), nil
	case 4:
		var b [16]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return "", err
		}
		return net.IP(b[:]).String(), nil
	default:
		return "", errors.New("unsupported address type")
	}
}

func writeSOCKSOK(c net.Conn) bool {
	_, err := c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
	return err == nil
}

// bufferedConn lets a SOCKS server keep bytes already read into bufio.Reader.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) { return b.r.Read(p) }

// relay copies bytes in both directions with half-close support.
