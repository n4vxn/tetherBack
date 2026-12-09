package proxy

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
)

func requireE2E(t *testing.T) {
	t.Helper()
	if os.Getenv("TETHERBACK_E2E") != "1" {
		t.Skip("requires TETHERBACK_E2E=1 (pipe-based integration test)")
	}
}

func newTestProxy(t *testing.T, tlsProxy bool) (*Proxy, []byte) {
	t.Helper()
	ca, err := LoadOrCreateCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := New(Options{TLSProxy: tlsProxy, Rewrite: true, MaxImageDim: 1600, InsecureUpstream: true}, ca)
	return p, ca.RootPEM()
}

func testUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, "proto=%s ae=%s", r.Proto, r.Header.Get("Accept-Encoding"))
	})
	mux.HandleFunc("/br", func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		bw := brotli.NewWriter(&buf)
		_, _ = bw.Write([]byte("brotli works"))
		_ = bw.Close()
		w.Header().Set("Content-Encoding", "br")
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write(buf.Bytes())
	})
	mux.HandleFunc("/zstd", func(w http.ResponseWriter, r *http.Request) {
		enc, _ := zstd.NewWriter(nil)
		out := enc.EncodeAll([]byte("zstd works"), nil)
		enc.Close()
		w.Header().Set("Content-Encoding", "zstd")
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write(out)
	})
	mux.HandleFunc("/gzip", func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		gw := gzip.NewWriter(&buf)
		_, _ = gw.Write([]byte("gzip works"))
		_ = gw.Close()
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write(buf.Bytes())
	})
	mux.HandleFunc("/webp", func(w http.ResponseWriter, r *http.Request) {
		b, _ := base64Decode(testWebP)
		w.Header().Set("Content-Type", "image/webp")
		_, _ = w.Write(b)
	})
	mux.HandleFunc("/csp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'none'")
		w.Header().Set("Strict-Transport-Security", "max-age=99999")
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>ok</html>"))
	})
	srv := httptest.NewUnstartedServer(mux)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

func connectThroughProxy(t *testing.T, p *Proxy, target string, pool *x509.CertPool) *tls.Conn {
	t.Helper()
	serverSide, clientSide := net.Pipe()
	go p.HandleHTTP(serverSide)
	fmt.Fprintf(clientSide, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	br := bufio.NewReader(clientSide)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("CONNECT status %d", resp.StatusCode)
	}
	cfg := &tls.Config{RootCAs: pool, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS10}
	tc := tls.Client(&bufferedConn{Conn: clientSide, r: br}, cfg)
	if err := tc.Handshake(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tc.Close() })
	return tc
}

func getThroughTLS(t *testing.T, tc *tls.Conn, path string) *http.Response {
	t.Helper()
	fmt.Fprintf(tc, "GET %s HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\n\r\n", path)
	br := bufio.NewReader(tc)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestHTTPProxyModernize(t *testing.T) {
	requireE2E(t)
	srv := testUpstream(t)
	p, caPEM := newTestProxy(t, true)
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("bad CA PEM")
	}
	tc := connectThroughProxy(t, p, srv.Listener.Addr().String(), pool)

	resp := getThroughTLS(t, tc, "/br")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.Header.Get("Content-Encoding") != "" {
		t.Fatalf("Content-Encoding leaked: %q", resp.Header.Get("Content-Encoding"))
	}
	if string(body) != "brotli works" {
		t.Fatalf("br body = %q", body)
	}
	if resp.Header.Get("X-TetherBack") == "" {
		t.Fatal("missing X-TetherBack marker")
	}

	resp = getThroughTLS(t, tc, "/zstd")
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "zstd works" {
		t.Fatalf("zstd body = %q", body)
	}

	resp = getThroughTLS(t, tc, "/gzip")
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "gzip works" {
		t.Fatalf("gzip body = %q", body)
	}

	resp = getThroughTLS(t, tc, "/csp")
	resp.Body.Close()
	if resp.Header.Get("Content-Security-Policy") != "" || resp.Header.Get("Strict-Transport-Security") != "" {
		t.Fatal("security headers were not stripped")
	}

	resp = getThroughTLS(t, tc, "/webp")
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "image/jpeg" && ct != "image/png" {
		t.Fatalf("webp content-type = %q", ct)
	}
	if ct := resp.Header.Get("Content-Type"); ct == "image/jpeg" {
		if _, err := jpeg.Decode(bytes.NewReader(body)); err != nil {
			t.Fatalf("transcoded JPEG does not decode: %v", err)
		}
	}
}

func TestHTTPProxyUpstreamHTTP2(t *testing.T) {
	requireE2E(t)
	srv := testUpstream(t)
	p, caPEM := newTestProxy(t, true)
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	tc := connectThroughProxy(t, p, srv.Listener.Addr().String(), pool)
	resp := getThroughTLS(t, tc, "/")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "proto=HTTP/2.0") {
		t.Fatalf("upstream did not negotiate HTTP/2: %q", body)
	}
	if !strings.Contains(string(body), "br") || !strings.Contains(string(body), "zstd") {
		t.Fatalf("Accept-Encoding was not modernized: %q", body)
	}
}

func TestHTTPProxyRawPassthrough(t *testing.T) {
	requireE2E(t)
	srv := testUpstream(t)
	p, _ := newTestProxy(t, false)
	serverSide, clientSide := net.Pipe()
	go p.HandleHTTP(serverSide)
	fmt.Fprintf(clientSide, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", srv.Listener.Addr().String(), srv.Listener.Addr().String())
	br := bufio.NewReader(clientSide)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("CONNECT: %v %v", err, resp)
	}
	tc := tls.Client(&bufferedConn{Conn: clientSide, r: br}, &tls.Config{InsecureSkipVerify: true})
	if err := tc.Handshake(); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(tc, "GET /br HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\n\r\n")
	r2, err := http.ReadResponse(bufio.NewReader(tc), nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(r2.Body)
	r2.Body.Close()
	if r2.Header.Get("Content-Encoding") != "br" {
		t.Fatalf("raw mode modified the response: %q", r2.Header.Get("Content-Encoding"))
	}
	if string(body) == "brotli works" {
		t.Fatal("raw mode unexpectedly decompressed")
	}
}

func TestSOCKS5MITM(t *testing.T) {
	requireE2E(t)
	srv := testUpstream(t)
	p, caPEM := newTestProxy(t, true)
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)

	serverSide, clientSide := net.Pipe()
	go p.HandleSOCKS(serverSide)
	if _, err := clientSide.Write([]byte{5, 1, 0}); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(clientSide, reply); err != nil || reply[0] != 5 || reply[1] != 0 {
		t.Fatalf("greeting reply %v %v", reply, err)
	}
	addr := srv.Listener.Addr().(*net.TCPAddr)
	req := []byte{5, 1, 0, 1, 127, 0, 0, 1, 0, 0}
	binary.BigEndian.PutUint16(req[8:], uint16(addr.Port))
	if _, err := clientSide.Write(req); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(clientSide, reply); err != nil || reply[1] != 0 {
		t.Fatalf("connect reply %v %v", reply, err)
	}
	tc := tls.Client(clientSide, &tls.Config{RootCAs: pool, ServerName: "127.0.0.1"})
	if err := tc.Handshake(); err != nil {
		t.Fatal(err)
	}
	resp := getThroughTLS(t, tc, "/br")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "brotli works" {
		t.Fatalf("socks body = %q", body)
	}
}

const testWebP = "UklGRkYAAABXRUJQVlA4IDoAAADQAQCdASoCAAIAAUAmJZgCdAEO+KkLAAD+68fy0Z8T/GL/+rQ3mHY2QAs0MmFD/4tD+3n/BrbSbQAA"

func base64Decode(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(s)
}

func TestRuntimeSettings(t *testing.T) {
	p := New(Options{Rewrite: true, MaxImageDim: 1600}, nil)
	if !p.Rewrite() || p.MaxImageDim() != 1600 {
		t.Fatalf("initial settings: rewrite=%v max=%d", p.Rewrite(), p.MaxImageDim())
	}
	p.SetRewrite(false)
	p.SetMaxImageDim(800)
	if p.Rewrite() || p.MaxImageDim() != 800 {
		t.Fatalf("updated settings: rewrite=%v max=%d", p.Rewrite(), p.MaxImageDim())
	}
	p.SetMaxImageDim(-1)
	if p.MaxImageDim() != 0 {
		t.Fatalf("negative max = %d, want 0", p.MaxImageDim())
	}
	p.SetBlocking(true)
	if !p.Blocking() {
		t.Fatal("blocking not enabled")
	}
}
