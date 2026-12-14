package proxy

import (
	"crypto/tls"
	"net"
	"strconv"
	"time"
)

// prefixConn replays bytes that were read while probing the protocol.
type prefixConn struct {
	net.Conn
	prefix []byte
}

func (c *prefixConn) Read(p []byte) (int, error) {
	if len(c.prefix) > 0 {
		n := copy(p, c.prefix)
		c.prefix = c.prefix[n:]
		return n, nil
	}
	return c.Conn.Read(p)
}

// probePlaintext reads enough decrypted bytes to tell HTTP from another
// protocol. TLS clients that wait for a server banner are treated as opaque
// and relayed instead of parsed as HTTP.
func probePlaintext(c *tls.Conn) []byte {
	buf := make([]byte, 8)
	n := 0
	deadline := time.Now().Add(400 * time.Millisecond)
	for n < len(buf) {
		_ = c.SetReadDeadline(deadline)
		m, err := c.Read(buf[n:])
		n += m
		if err != nil {
			break
		}
		for i := 0; i < n; i++ {
			if buf[i] == ' ' {
				_ = c.SetReadDeadline(time.Time{})
				return buf[:n]
			}
		}
	}
	_ = c.SetReadDeadline(time.Time{})
	return buf[:n]
}

func looksLikeHTTP(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	end := 0
	for end < len(b) && b[end] != ' ' {
		end++
	}
	if end == 0 || end > 8 {
		return false
	}
	switch string(b[:end]) {
	case "GET", "POST", "PUT", "HEAD", "DELETE", "OPTIONS", "CONNECT", "PATCH", "TRACE", "PRI":
		return true
	}
	return false
}

// relayTLS terminates the client's legacy TLS with our CA and re-encrypts the
// stream to the real server with modern TLS. This keeps non-HTTP protocols
// such as IMAPS and SMTPS working without an HTTP parser.
func (p *Proxy) relayTLS(client net.Conn, host string, port uint16) {
	authority := net.JoinHostPort(host, strconv.Itoa(int(port)))
	cfg := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	if net.ParseIP(host) != nil {
		// Without SNI or a getaddrinfo hint we cannot verify a DNS name.
		// The client still authenticates this proxy against our CA.
		cfg.InsecureSkipVerify = true
	}
	up, err := tls.DialWithDialer(&net.Dialer{Timeout: 20 * time.Second}, "tcp", authority, cfg)
	if err != nil {
		p.opts.Logf("SOCKS TLS upstream failed: %v", err)
		return
	}
	defer up.Close()
	relay(client, up)
}
