package proxy

import (
	"crypto/tls"
	"io"
	"net"
	"testing"
	"time"
)

func TestLooksLikeHTTP(t *testing.T) {
	yes := []string{"GET / HTTP/1.1\r\n", "POST /x", "CONNECT x:443", "PRI * HTTP/2.0"}
	for _, s := range yes {
		if !looksLikeHTTP([]byte(s)) {
			t.Fatalf("expected HTTP: %q", s)
		}
	}
	no := []string{"", "NOOP\r\n", "* OK", "a1 LOGIN"}
	for _, s := range no {
		if looksLikeHTTP([]byte(s)) {
			t.Fatalf("did not expect HTTP: %q", s)
		}
	}
}

func TestRelayTLSKeepsNonHTTPStreams(t *testing.T) {
	ca, err := LoadOrCreateCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := ca.ServerTLSConfig("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = io.Copy(c, c)
	}()

	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	client, server := net.Pipe()
	defer client.Close()
	p := New(Options{}, nil)
	go func() {
		defer server.Close()
		p.relayTLS(server, "127.0.0.1", port)
	}()
	if _, err := client.Write([]byte("NOOP\r\n")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 6)
	if _, err := io.ReadFull(client, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "NOOP\r\n" {
		t.Fatalf("echo = %q", buf)
	}
}

func TestProbePlaintextTimeoutKeepsConnUsable(t *testing.T) {
	ca, err := LoadOrCreateCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := ca.ServerTLSConfig("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	clientRaw, serverRaw := net.Pipe()
	defer clientRaw.Close()
	defer serverRaw.Close()

	handshake := make(chan struct{})
	go func() {
		tc := tls.Client(clientRaw, &tls.Config{InsecureSkipVerify: true})
		if err := tc.Handshake(); err == nil {
			<-handshake
			_, _ = tc.Write([]byte("late"))
		}
	}()
	server := tls.Server(serverRaw, cfg)
	if err := server.Handshake(); err != nil {
		t.Fatal(err)
	}
	if head := probePlaintext(server); len(head) != 0 {
		t.Fatalf("unexpected probe bytes %q", head)
	}
	close(handshake)
	buf := make([]byte, 4)
	_ = server.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(server, buf); err != nil {
		t.Fatalf("read after probe timeout: %v", err)
	}
	if string(buf) != "late" {
		t.Fatalf("read = %q", buf)
	}
}
