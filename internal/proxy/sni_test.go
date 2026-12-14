package proxy

import (
	"bufio"
	"crypto/tls"
	"net"
	"testing"
	"time"
)

func TestClientHelloServerName(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		cfg := &tls.Config{ServerName: "legacy.example", InsecureSkipVerify: true}
		_ = tls.Client(client, cfg).Handshake()
	}()

	br := bufio.NewReaderSize(server, 32<<10)
	if got := clientHelloServerName(br); got != "legacy.example" {
		t.Fatalf("SNI = %q, want legacy.example", got)
	}
	server.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handshake goroutine did not stop")
	}
}
