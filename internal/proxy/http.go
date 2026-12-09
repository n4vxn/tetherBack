package proxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (p *Proxy) HandleHTTP(c net.Conn) {
	p.stats.Streams.Add(1)
	defer p.stats.Streams.Add(-1)
	defer c.Close()
	c = &countingConn{Conn: c, up: &p.stats.BytesUp, down: &p.stats.BytesDown}
	br := bufio.NewReaderSize(c, 32<<10)
	for {
		req, err := http.ReadRequest(br)
		if err != nil {
			return
		}
		if req.Method == http.MethodConnect {
			p.handleConnect(c, br, req)
			return
		}
		if err := p.handleRequest(c, req, "http", req.Host, false); err != nil {
			p.opts.Logf("http request failed")
			return
		}
		if req.Close {
			return
		}
	}
}

func (p *Proxy) handleConnect(c net.Conn, br *bufio.Reader, req *http.Request) {
	target := req.Host
	if target == "" {
		target = req.URL.Host
	}
	host, port, err := splitHostPort(target, "443")
	if err != nil {
		writeSimple(c, http.StatusBadRequest, "bad CONNECT target")
		return
	}
	target = net.JoinHostPort(host, port)

	if p.blocked(target) {
		p.stats.recordBlocked(hostOnly(target))
		writeSimple(c, http.StatusForbidden, "TetherBack: blocked")
		return
	}
	if !p.opts.TLSProxy {
		up, err := net.DialTimeout("tcp", target, 20*time.Second)
		if err != nil {
			writeSimple(c, http.StatusBadGateway, "TetherBack: upstream connect failed")
			return
		}
		defer up.Close()
		_, _ = io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
		relay(&bufferedConn{Conn: c, r: br}, up)
		return
	}

	_, _ = io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
	first, err := br.Peek(1)
	if err != nil {
		return
	}
	if first[0] != 0x16 {
		// CONNECT is also used for plain TCP by some clients. Pass it through.
		up, err := net.DialTimeout("tcp", target, 20*time.Second)
		if err != nil {
			p.opts.Logf("CONNECT upstream connect failed")
			return
		}
		defer up.Close()
		relay(&bufferedConn{Conn: c, r: br}, up)
		return
	}

	// TLS modernizer: the device sees a TLS 1.0 endpoint with a locally trusted
	// certificate; the host speaks TLS 1.2/1.3 and HTTP/2 upstream.
	cfg, err := p.ca.ServerTLSConfig(host)
	if err != nil {
		p.opts.Logf("TLS server config failed: %v", err)
		return
	}
	tlsConn := tls.Server(&bufferedConn{Conn: c, r: br}, cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		p.opts.Logf("TLS handshake failed: %v", err)
		return
	}
	p.serveTLS(tlsConn, target)
}

func (p *Proxy) serveTLS(c net.Conn, authority string) {
	defer c.Close()
	host, port, err := splitHostPort(authority, "443")
	if err != nil {
		host, port = authority, "443"
	}
	defaultHost := net.JoinHostPort(host, port)
	br := bufio.NewReaderSize(c, 32<<10)
	for {
		req, err := http.ReadRequest(br)
		if err != nil {
			return
		}
		if err := p.handleRequest(c, req, "https", defaultHost, true); err != nil {
			p.opts.Logf("https request failed")
			return
		}
		if req.Close {
			return
		}
	}
}

func (p *Proxy) handleRequest(c net.Conn, req *http.Request, scheme, defaultHost string, tlsSide bool) error {
	outReq := req.Clone(context.Background())
	outReq.RequestURI = ""
	outReq.URL.Scheme = scheme
	if req.URL.IsAbs() {
		outReq.URL = req.URL
		if outReq.URL.Scheme == "" {
			outReq.URL.Scheme = scheme
		}
	} else {
		outReq.URL.Scheme = scheme
		outReq.URL.Host = req.Host
		if outReq.URL.Host == "" {
			outReq.URL.Host = defaultHost
		} else if _, _, e := net.SplitHostPort(outReq.URL.Host); e != nil {
			// CONNECT may carry a non-default port while the HTTP Host header
			// omits it. Preserve the tunnel's authority.
			if h, p, e2 := net.SplitHostPort(defaultHost); e2 == nil && h == outReq.URL.Host {
				outReq.URL.Host = net.JoinHostPort(h, p)
			}
		}
	}
	if outReq.URL.Host == "" {
		writeSimple(c, http.StatusBadRequest, "missing Host")
		return errors.New("missing host")
	}
	outReq.Host = outReq.URL.Host
	if outReq.URL.Scheme == "" {
		outReq.URL.Scheme = scheme
	}
	if p.blocked(outReq.URL.Host) {
		p.stats.recordBlocked(hostOnly(outReq.URL.Host))
		writeSimple(c, http.StatusForbidden, "TetherBack: blocked")
		return nil
	}
	stripHopHeaders(outReq.Header)
	outReq.Header.Del("Proxy-Connection")
	outReq.Header.Del("Proxy-Authorization")

	if p.ca != nil && isTetherBackHost(outReq.URL.Host) {
		p.serveLocal(c, req)
		return nil
	}

	if p.opts.TLSProxy && p.Rewrite() {
		// Ask for every modern encoding we can decode. This saves USB
		// bandwidth; the response is always delivered to the device as identity.
		outReq.Header.Set("Accept-Encoding", "gzip, deflate, br, zstd")
		outReq.Header.Del("Upgrade-Insecure-Requests")
	}

	resp, err := p.transport.RoundTrip(outReq)
	if err != nil {
		p.opts.Logf("upstream request failed")
		writeSimple(c, http.StatusBadGateway, "TetherBack: upstream request failed: "+err.Error())
		return nil
	}
	defer resp.Body.Close()

	if p.opts.TLSProxy && p.Rewrite() {
		p.modernize(resp, req.Method)
	}
	stripHopHeaders(resp.Header)
	resp.Header.Del("Alt-Svc")
	resp.Header.Del("Transfer-Encoding")
	resp.Header.Del("Trailer")
	if resp.ContentLength >= 0 {
		resp.Header.Set("Content-Length", strconv.FormatInt(resp.ContentLength, 10))
	}
	resp.Close = req.Close
	if err := resp.Write(c); err != nil {
		return err
	}
	_ = tlsSide
	return nil
}

func splitHostPort(hostport, defPort string) (string, string, error) {
	if hostport == "" {
		return "", "", errors.New("empty host")
	}
	host, port, err := net.SplitHostPort(hostport)
	if err == nil {
		return host, port, nil
	}
	// net.SplitHostPort rejects bare IPv6 and bare host names.
	if strings.Count(hostport, ":") > 1 {
		return strings.Trim(hostport, "[]"), defPort, nil
	}
	return hostport, defPort, nil
}

func stripHopHeaders(h http.Header) {
	for _, k := range []string{
		"Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
		"Te", "Trailer", "Transfer-Encoding", "Upgrade",
	} {
		h.Del(k)
	}
}

func writeSimple(c net.Conn, code int, msg string) {
	body := msg + "\n"
	_, _ = fmt.Fprintf(c, "HTTP/1.1 %d %s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		code, http.StatusText(code), len(body), body)
}

// HandleSOCKS serves one SOCKS5 connection.
