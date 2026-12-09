package proxy

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
)

func isTetherBackHost(hostport string) bool {
	h := hostport
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		h = host
	}
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	return h == "tetherback.local" || h == "tetherback.test" || h == "tetherback" || h == "tetherback.home"
}

// serveLocal serves the CA profile from http://tetherback.local/ so the device can
// install it without copying files to the device.
func (p *Proxy) serveLocal(c net.Conn, req *http.Request) {
	if p.ca == nil {
		writeSimple(c, http.StatusNotFound, "TetherBack CA unavailable in raw mode")
		return
	}
	path := req.URL.Path
	var body []byte
	ctype := "text/html; charset=utf-8"
	switch path {
	case "/ca.mobileconfig", "/profile", "/tetherback.mobileconfig":
		body = p.ca.MobileConfig()
		ctype = "application/x-apple-aspen-config"
	case "/ca.crt", "/tetherback-ca.crt":
		body = p.ca.RootPEM()
		ctype = "application/x-x509-ca-cert"
	default:
		body = []byte(`<!doctype html><html><body>
<h1>TetherBack</h1>
<p>Install the root CA once, then reload Safari pages.</p>
<p><a href="/ca.mobileconfig">Install TetherBack CA profile</a></p>
<p><a href="/ca.crt">Download CA certificate</a></p>
</body></html>`)
	}
	header := fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Type: %s\r\nContent-Length: %d\r\nConnection: close\r\nCache-Control: no-store\r\n\r\n", ctype, len(body))
	_, _ = io.WriteString(c, header)
	_, _ = c.Write(body)
}
