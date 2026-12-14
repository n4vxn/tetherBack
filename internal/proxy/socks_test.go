package proxy

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"io"
	"net"
	"strconv"
	"testing"
	"time"
)

func TestSOCKSRelaysNonHTTPOverTLS(t *testing.T) {
	p, rootPEM := newTestProxy(t, true)
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(rootPEM) {
		t.Fatal("bad root PEM")
	}

	cfg, err := p.ca.ServerTLSConfig("127.0.0.1")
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

	proxySide, clientSide := net.Pipe()
	defer clientSide.Close()
	go p.HandleSOCKS(proxySide)

	if _, err := clientSide.Write([]byte{5, 1, 0}); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(clientSide, reply); err != nil || reply[0] != 5 || reply[1] != 0 {
		t.Fatalf("greeting reply %v: %v", reply, err)
	}
	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	req := []byte{5, 1, 0, 1, 127, 0, 0, 1, 0, 0}
	binary.BigEndian.PutUint16(req[8:], port)
	if _, err := clientSide.Write(req); err != nil {
		t.Fatal(err)
	}
	connectReply := make([]byte, 10)
	if _, err := io.ReadFull(clientSide, connectReply); err != nil || connectReply[1] != 0 {
		t.Fatalf("connect reply %v: %v", connectReply, err)
	}

	tlsClient := tls.Client(clientSide, &tls.Config{
		ServerName: "127.0.0.1",
		RootCAs:    pool,
		MinVersion: tls.VersionTLS10,
	})
	if err := tlsClient.Handshake(); err != nil {
		t.Fatalf("device TLS handshake: %v", err)
	}
	if _, err := tlsClient.Write([]byte("NOOP " + strconv.Itoa(int(port)) + "\r\n")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(tlsClient, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "NOOP" {
		t.Fatalf("echo = %q", buf)
	}
}

func TestSOCKSServerSpeaksFirst(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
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
		_, _ = c.Write([]byte("220 hello\r\n"))
		_, _ = io.Copy(c, c)
	}()

	p, _ := newTestProxy(t, true)
	proxySide, clientSide := net.Pipe()
	defer clientSide.Close()
	_ = clientSide.SetReadDeadline(time.Now().Add(3 * time.Second))
	go p.HandleSOCKS(proxySide)

	if _, err := clientSide.Write([]byte{5, 1, 0}); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(clientSide, reply); err != nil {
		t.Fatal(err)
	}
	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	req := []byte{5, 1, 0, 1, 127, 0, 0, 1, 0, 0}
	binary.BigEndian.PutUint16(req[8:], port)
	if _, err := clientSide.Write(req); err != nil {
		t.Fatal(err)
	}
	connectReply := make([]byte, 10)
	if _, err := io.ReadFull(clientSide, connectReply); err != nil || connectReply[1] != 0 {
		t.Fatalf("connect reply %v: %v", connectReply, err)
	}
	banner := make([]byte, 11)
	if _, err := io.ReadFull(clientSide, banner); err != nil {
		t.Fatal(err)
	}
	if string(banner) != "220 hello\r\n" {
		t.Fatalf("banner = %q", banner)
	}
}
