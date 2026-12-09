package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Options controls the proxy behaviour.
type Options struct {
	TLSProxy    bool
	Rewrite     bool
	MaxImageDim int
	Verbose     bool
	// InsecureUpstream disables upstream certificate verification. It is
	// intended only for local integration tests.
	InsecureUpstream bool
	Logf             func(string, ...any)
}

// Proxy handles HTTP/CONNECT and SOCKS5 streams coming from the device.
type Proxy struct {
	opts      Options
	ca        *CA
	transport *http.Transport
}

// New creates a proxy. ca may be nil in raw mode; it is required for TLSProxy.
func New(opts Options, ca *CA) *Proxy {
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	if opts.TLSProxy && ca == nil {
		opts.TLSProxy = false
	}
	p := &Proxy{opts: opts, ca: ca}
	p.transport = &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 20 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   20 * time.Second,
		ExpectContinueTimeout: 2 * time.Second,
		DisableCompression:    true,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: opts.InsecureUpstream},
	}
	return p
}

// SetLogger installs a logger after construction.
func (p *Proxy) SetLogger(f func(string, ...any)) {
	if f != nil {
		p.opts.Logf = f
	}
}

// HandleHTTP serves one HTTP-proxy connection (absolute-form and CONNECT).
func (p *Proxy) HandleHTTP(c net.Conn) {
	defer c.Close()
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
			p.opts.Logf("http %s: %v", req.Host, err)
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

	if !p.opts.TLSProxy {
		up, err := net.DialTimeout("tcp", target, 20*time.Second)
		if err != nil {
			writeSimple(c, http.StatusBadGateway, "CableNet: upstream connect failed")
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
			return
		}
		defer up.Close()
		relay(&bufferedConn{Conn: c, r: br}, up)
		return
	}

	// TLS modernizer: the iPod sees a TLS 1.0 endpoint with a locally trusted
	// certificate; the host speaks TLS 1.2/1.3 and HTTP/2 upstream.
	cfg, err := p.ca.ServerTLSConfig(host)
	if err != nil {
		return
	}
	tlsConn := tls.Server(&bufferedConn{Conn: c, r: br}, cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		p.opts.Logf("tls handshake %s: %v", host, err)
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
			p.opts.Logf("https %s: %v", defaultHost, err)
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
	stripHopHeaders(outReq.Header)
	outReq.Header.Del("Proxy-Connection")
	outReq.Header.Del("Proxy-Authorization")

	if p.ca != nil && isCableNetHost(outReq.URL.Host) {
		p.serveLocal(c, req)
		return nil
	}

	if p.opts.TLSProxy && p.opts.Rewrite {
		// Ask for every modern encoding we can decode. This saves USB
		// bandwidth; the response is always delivered to the iPod as identity.
		outReq.Header.Set("Accept-Encoding", "gzip, deflate, br, zstd")
		outReq.Header.Del("Upgrade-Insecure-Requests")
	}

	resp, err := p.transport.RoundTrip(outReq)
	if err != nil {
		p.opts.Logf("upstream %s: %v", outReq.URL, err)
		writeSimple(c, http.StatusBadGateway, "CableNet: upstream request failed: "+err.Error())
		return nil
	}
	defer resp.Body.Close()

	if p.opts.TLSProxy && p.opts.Rewrite {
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

func isCableNetHost(hostport string) bool {
	h := hostport
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		h = host
	}
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	return h == "cablenet.local" || h == "cablenet.test" || h == "cablenet" || h == "cablenet.home"
}

// serveLocal serves the CA profile from http://cablenet.local/ so the iPod can
// install it without copying files over AFC.
func (p *Proxy) serveLocal(c net.Conn, req *http.Request) {
	if p.ca == nil {
		writeSimple(c, http.StatusNotFound, "CableNet CA unavailable in raw mode")
		return
	}
	path := req.URL.Path
	var body []byte
	ctype := "text/html; charset=utf-8"
	switch path {
	case "/ca.mobileconfig", "/profile", "/cablenet.mobileconfig":
		body = p.ca.MobileConfig()
		ctype = "application/x-apple-aspen-config"
	case "/ca.crt", "/cablenet-ca.crt":
		body = p.ca.RootPEM()
		ctype = "application/x-x509-ca-cert"
	default:
		body = []byte(`<!doctype html><html><body>
<h1>CableNet</h1>
<p>Install the root CA once, then reload Safari pages.</p>
<p><a href="/ca.mobileconfig">Install CableNet CA profile</a></p>
<p><a href="/ca.crt">Download CA certificate</a></p>
</body></html>`)
	}
	header := fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Type: %s\r\nContent-Length: %d\r\nConnection: close\r\nCache-Control: no-store\r\n\r\n", ctype, len(body))
	_, _ = io.WriteString(c, header)
	_, _ = c.Write(body)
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
func (p *Proxy) HandleSOCKS(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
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

	if p.opts.TLSProxy {
		// Reply first, then decide between TLS interception and raw relay by
		// peeking at the first byte.
		if !writeSOCKSOK(c) {
			return
		}
		first, err := br.Peek(1)
		if err != nil {
			return
		}
		if first[0] == 0x16 { // TLS handshake record
			cfg, err := p.ca.ServerTLSConfig(host)
			if err != nil {
				return
			}
			tlsConn := tls.Server(&bufferedConn{Conn: c, r: br}, cfg)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err := tlsConn.HandshakeContext(ctx); err != nil {
				return
			}
			p.serveTLS(tlsConn, target)
			return
		}
		up, err := net.DialTimeout("tcp", target, 20*time.Second)
		if err != nil {
			return
		}
		defer up.Close()
		relay(&bufferedConn{Conn: c, r: br}, up)
		return
	}

	up, err := net.DialTimeout("tcp", target, 20*time.Second)
	if err != nil {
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
func relay(a, b net.Conn) {
	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		closeWrite(dst)
		done <- struct{}{}
	}
	go cp(a, b)
	go cp(b, a)
	<-done
	<-done
}

func closeWrite(c net.Conn) {
	type closeWriter interface{ CloseWrite() error }
	if cw, ok := c.(closeWriter); ok {
		_ = cw.CloseWrite()
		return
	}
	_ = c.Close()
}

// modernize rewrites a response for old WebKit.
func (p *Proxy) modernize(resp *http.Response, method string) {
	h := resp.Header
	for _, k := range []string{
		"Content-Security-Policy", "Content-Security-Policy-Report-Only",
		"Strict-Transport-Security", "Cross-Origin-Opener-Policy",
		"Cross-Origin-Embedder-Policy", "Cross-Origin-Resource-Policy",
		"Permissions-Policy", "Report-To", "NEL", "Alt-Svc",
	} {
		h.Del(k)
	}
	if method == http.MethodHead || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotModified {
		h.Set("X-CableNet", "tls-proxy")
		return
	}
	body, err := readAllLimited(resp.Body, 64<<20)
	if err != nil {
		p.opts.Logf("read body %s: %v", resp.Request.URL, err)
		return
	}
	encoding := h.Get("Content-Encoding")
	if encoding != "" && !strings.EqualFold(encoding, "identity") {
		decoded, err := decodeContent(body, encoding)
		if err != nil {
			p.opts.Logf("decode %s (%s): %v", resp.Request.URL, encoding, err)
			// Pass the original bytes through; some clients may still handle it.
		} else {
			body = decoded
			h.Del("Content-Encoding")
			h.Del("Content-Length")
		}
	}
	ctype := strings.ToLower(h.Get("Content-Type"))
	if i := strings.IndexByte(ctype, ';'); i >= 0 {
		ctype = strings.TrimSpace(ctype[:i])
	}
	if ctype == "" && len(body) > 0 {
		ctype = http.DetectContentType(body)
	}
	if isModernImage(ctype) || looksLikeModernImage(body) {
		if newBody, newType, ok := p.transcodeImage(body); ok {
			body = newBody
			ctype = newType
			h.Set("Content-Type", newType)
		}
	}
	h.Set("X-CableNet", "tls-proxy")
	h.Del("Content-Length")
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	resp.TransferEncoding = nil
	h.Set("Content-Length", strconv.Itoa(len(body)))
}

func readAllLimited(r io.Reader, max int64) ([]byte, error) {
	lr := &io.LimitedReader{R: r, N: max + 1}
	b, err := io.ReadAll(lr)
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("response exceeds %d bytes", max)
	}
	return b, nil
}
