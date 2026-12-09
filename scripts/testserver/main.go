// Command testserver is a local upstream used by scripts/e2e_local.sh. It is
// not part of the shipped TetherBack binaries.
package main

import (
	"bytes"
	"compress/gzip"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"flag"
	"fmt"
	"image/png"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
	xdraw "golang.org/x/image/draw"
	"image"
	"image/color"
)

const webpB64 = "UklGRkYAAABXRUJQVlA4IDoAAADQAQCdASoCAAIAAUAmJZgCdAEO+KkLAAD+68fy0Z8T/GL/+rQ3mHY2QAs0MmFD/4tD+3n/BrbSbQAA"

func main() {
	addr := flag.String("addr", "127.0.0.1:19443", "listen address")
	certPath := flag.String("cert", "", "certificate path (generated when empty)")
	keyPath := flag.String("key", "", "key path (generated when empty)")
	flag.Parse()
	cert, err := loadOrCreateCert(certPath, keyPath)
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, "<html><body><h1>TetherBack E2E OK</h1><p>proto=%s ae=%q</p></body></html>", r.Proto, r.Header.Get("Accept-Encoding"))
	})
	mux.HandleFunc("/br", func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		bw := brotli.NewWriter(&buf)
		bw.Write([]byte("<html><body><h1>brotli works</h1></body></html>"))
		bw.Close()
		w.Header().Set("Content-Encoding", "br")
		w.Header().Set("Content-Type", "text/html")
		w.Write(buf.Bytes())
	})
	mux.HandleFunc("/zstd", func(w http.ResponseWriter, r *http.Request) {
		enc, _ := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest))
		out := enc.EncodeAll([]byte("<html><body><h1>zstd works</h1></body></html>"), nil)
		enc.Close()
		w.Header().Set("Content-Encoding", "zstd")
		w.Header().Set("Content-Type", "text/html")
		w.Write(out)
	})
	mux.HandleFunc("/gzip", func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		gw := gzip.NewWriter(&buf)
		gw.Write([]byte("<html><body><h1>gzip works</h1></body></html>"))
		gw.Close()
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Type", "text/html")
		w.Write(buf.Bytes())
	})
	mux.HandleFunc("/webp", func(w http.ResponseWriter, r *http.Request) {
		b, _ := base64.StdEncoding.DecodeString(webpB64)
		w.Header().Set("Content-Type", "image/webp")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(b)
	})
	mux.HandleFunc("/png", func(w http.ResponseWriter, r *http.Request) {
		img := image.NewNRGBA(image.Rect(0, 0, 3000, 1500))
		xdraw.Draw(img, img.Bounds(), &image.Uniform{C: color.RGBA{20, 120, 220, 255}}, image.Point{}, xdraw.Src)
		w.Header().Set("Content-Type", "image/png")
		png.Encode(w, img)
	})
	srv := &http.Server{
		Addr:      *addr,
		Handler:   mux,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
	}
	log.Printf("listening on https://%s (http2 enabled)", *addr)
	log.Fatal(srv.ListenAndServeTLS("", ""))
}

func loadOrCreateCert(certPath, keyPath *string) (tls.Certificate, error) {
	if *certPath != "" && *keyPath != "" {
		return tls.LoadX509KeyPair(*certPath, *keyPath)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	kb, _ := x509.MarshalECPrivateKey(key)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb})
	if *certPath != "" {
		os.WriteFile(*certPath, certPEM, 0644)
	}
	if *keyPath != "" {
		os.WriteFile(*keyPath, keyPEM, 0600)
	}
	return tls.X509KeyPair(certPEM, keyPEM)
}
