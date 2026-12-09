package proxy

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"io"
	"net"
	"strings"
	"testing"
)

func TestCAAndTLS10(t *testing.T) {
	ca, err := LoadOrCreateCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cert, err := ca.CertFor("example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(cert.Certificate) < 2 {
		t.Fatal("leaf does not include CA chain")
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if leaf.Subject.CommonName != "example.com" {
		t.Fatalf("CN = %q", leaf.Subject.CommonName)
	}
	if len(leaf.DNSNames) != 1 || leaf.DNSNames[0] != "example.com" {
		t.Fatalf("DNSNames = %v", leaf.DNSNames)
	}
	if leaf.SignatureAlgorithm != x509.SHA256WithRSA {
		t.Fatalf("signature algorithm = %v", leaf.SignatureAlgorithm)
	}

	cfg, err := ca.ServerTLSConfig("example.com")
	if err != nil {
		t.Fatal(err)
	}
	server, client := tlsPipe(t)
	srv := tls.Server(server, cfg)
	cli := tls.Client(client, &tls.Config{
		InsecureSkipVerify: true,
		MinVersion:         tls.VersionTLS10,
		MaxVersion:         tls.VersionTLS10,
		CipherSuites:       []uint16{tls.TLS_RSA_WITH_AES_128_CBC_SHA},
	})
	defer srv.Close()
	defer cli.Close()
	errs := make(chan error, 2)
	go func() { errs <- srv.Handshake() }()
	go func() { errs <- cli.Handshake() }()
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("handshake: %v", err)
		}
	}
	buf := make([]byte, 2)
	readErr := make(chan error, 1)
	go func() {
		_, err := io.ReadFull(srv, buf)
		readErr <- err
	}()
	if _, err := cli.Write([]byte("hi")); err != nil {
		t.Fatal(err)
	}
	if err := <-readErr; err != nil {
		t.Fatal(err)
	}
	if string(buf) != "hi" {
		t.Fatalf("got %q", buf)
	}

	mc := ca.MobileConfig()
	if !bytes.Contains(mc, []byte("com.apple.security.root")) {
		t.Fatal("mobileconfig missing root payload type")
	}
	der := ca.RootDER()
	if !bytes.Contains(mc, []byte(base64.StdEncoding.EncodeToString(der))) {
		t.Fatal("mobileconfig missing CA data")
	}
	if !strings.Contains(string(ca.RootPEM()), "BEGIN CERTIFICATE") {
		t.Fatal("bad root PEM")
	}
	block, _ := pem.Decode(ca.RootPEM())
	if block == nil {
		t.Fatal("bad root PEM decode")
	}
}

func TestCAReuse(t *testing.T) {
	dir := t.TempDir()
	a, err := LoadOrCreateCA(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := LoadOrCreateCA(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.RootDER(), b.RootDER()) {
		t.Fatal("CA was regenerated")
	}
}

func tlsPipe(t *testing.T) (server, client net.Conn) {
	t.Helper()
	return net.Pipe()
}
