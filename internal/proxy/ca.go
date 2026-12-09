// Package proxy implements TetherBack's host-side proxy: raw CONNECT/SOCKS5
// passthrough, or a TLS-terminating web modernizer that decompresses modern
// content encodings and transcodes modern image formats for old WebKit.
package proxy

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// CA is a local certificate authority used only by --tls-proxy. The private
// key never leaves the host.
type CA struct {
	dir     string
	root    *x509.Certificate
	rootKey *rsa.PrivateKey
	rootPEM []byte

	mu    sync.Mutex
	cache map[string]*tls.Certificate
}

// LoadOrCreateCA loads ca.pem/ca-key.pem from dir, generating a unique CA on
// first use. SHA-256 signatures are used; iPhone OS 3.1.3 Security.framework
// includes SHA-256 support. Set TETHERBACK_CA_SHA1=1 before the first run if a
// particular old client insists on SHA-1.
func LoadOrCreateCA(dir string) (*CA, error) {
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(home, ".tetherback")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	ca := &CA{dir: dir, cache: make(map[string]*tls.Certificate)}
	certPath := filepath.Join(dir, "ca.pem")
	keyPath := filepath.Join(dir, "ca-key.pem")
	// Preserve trust across the CableNet -> TetherBack rename when the new
	// CA directory has not been populated yet.
	if _, err := os.Stat(certPath); os.IsNotExist(err) {
		if home, herr := os.UserHomeDir(); herr == nil {
			legacyCert := filepath.Join(home, ".cablenet", "ca.pem")
			legacyKey := filepath.Join(home, ".cablenet", "ca-key.pem")
			if c, e1 := os.ReadFile(legacyCert); e1 == nil {
				if k, e2 := os.ReadFile(legacyKey); e2 == nil {
					_ = os.WriteFile(certPath, c, 0o644)
					_ = os.WriteFile(keyPath, k, 0o600)
				}
			}
		}
	}
	if certPEM, err := os.ReadFile(certPath); err == nil {
		keyPEM, err := os.ReadFile(keyPath)
		if err != nil {
			return nil, fmt.Errorf("TetherBack CA key missing at %s: %w", keyPath, err)
		}
		if err := ca.load(certPEM, keyPEM); err != nil {
			return nil, err
		}
		return ca, nil
	}
	if err := ca.generate(); err != nil {
		return nil, err
	}
	if err := os.WriteFile(certPath, ca.rootPEM, 0o644); err != nil {
		return nil, err
	}
	keyDER := x509.MarshalPKCS1PrivateKey(ca.rootKey)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		return nil, err
	}
	return ca, nil
}

func (ca *CA) load(certPEM, keyPEM []byte) error {
	cb, _ := pem.Decode(certPEM)
	if cb == nil {
		return fmt.Errorf("TetherBack CA: invalid certificate PEM")
	}
	cert, err := x509.ParseCertificate(cb.Bytes)
	if err != nil {
		return err
	}
	kb, _ := pem.Decode(keyPEM)
	if kb == nil {
		return fmt.Errorf("TetherBack CA: invalid key PEM")
	}
	var key *rsa.PrivateKey
	if k, err := x509.ParsePKCS1PrivateKey(kb.Bytes); err == nil {
		key = k
	} else if k8, err := x509.ParsePKCS8PrivateKey(kb.Bytes); err == nil {
		if rk, ok := k8.(*rsa.PrivateKey); ok {
			key = rk
		}
	}
	if key == nil {
		return fmt.Errorf("TetherBack CA: unsupported private key")
	}
	ca.root, ca.rootKey, ca.rootPEM = cert, key, certPEM
	return nil
}

func (ca *CA) generate() error {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	serial, err := randSerial()
	if err != nil {
		return err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "TetherBack Local Root CA " + shortID(serial), Organization: []string{"TetherBack"}},
		NotBefore:             now.Add(-24 * time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
		SignatureAlgorithm:    caSignatureAlgorithm(),
		SubjectKeyId:          keyID(&key.PublicKey),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return fmt.Errorf("create CA: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return err
	}
	ca.root, ca.rootKey = cert, key
	ca.rootPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return nil
}

func caSignatureAlgorithm() x509.SignatureAlgorithm {
	if os.Getenv("TETHERBACK_CA_SHA1") == "1" {
		return x509.SHA1WithRSA
	}
	return x509.SHA256WithRSA
}

func keyID(pub *rsa.PublicKey) []byte {
	sum := sha256.Sum256(pub.N.Bytes())
	return sum[:20]
}

func randSerial() (*big.Int, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	b[0] &= 0x7f
	return new(big.Int).SetBytes(b), nil
}

func shortID(n *big.Int) string {
	s := hex.EncodeToString(n.Bytes())
	if len(s) > 8 {
		s = s[:8]
	}
	return strings.ToUpper(s)
}

// RootPEM returns the CA certificate in PEM form.
func (ca *CA) RootPEM() []byte { return append([]byte(nil), ca.rootPEM...) }

// RootDER returns the CA certificate in DER form.
func (ca *CA) RootDER() []byte { return append([]byte(nil), ca.root.Raw...) }

// Dir returns the CA directory.
func (ca *CA) Dir() string { return ca.dir }

// Path returns a file inside the CA directory.
func (ca *CA) Path(name string) string { return filepath.Join(ca.dir, name) }

// CertFor returns a leaf certificate for host, signed by the local CA. The
// certificate is cached per host.
func (ca *CA) CertFor(host string) (*tls.Certificate, error) {
	host = strings.TrimSpace(strings.TrimSuffix(host, "."))
	if host == "" {
		return nil, fmt.Errorf("empty host")
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ca.mu.Lock()
	if c, ok := ca.cache[host]; ok {
		ca.mu.Unlock()
		return c, nil
	}
	ca.mu.Unlock()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	serial, err := randSerial()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:       serial,
		Subject:            pkix.Name{CommonName: host, Organization: []string{"TetherBack"}},
		NotBefore:          now.Add(-24 * time.Hour),
		NotAfter:           now.AddDate(2, 0, 0),
		KeyUsage:           x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:        []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		SignatureAlgorithm: caSignatureAlgorithm(),
		AuthorityKeyId:     ca.root.SubjectKeyId,
	}
	if ip := net.ParseIP(host); ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	} else {
		tmpl.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.root, &key.PublicKey, ca.rootKey)
	if err != nil {
		return nil, fmt.Errorf("sign certificate for %s: %w", host, err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	c := &tls.Certificate{
		Certificate: [][]byte{der, ca.root.Raw},
		PrivateKey:  key,
		Leaf:        leaf,
	}
	ca.mu.Lock()
	ca.cache[host] = c
	ca.mu.Unlock()
	return c, nil
}

// ServerTLSConfig returns a TLS config compatible with iOS 3.1.3 while
// presenting a per-host certificate from this CA.
func (ca *CA) ServerTLSConfig(host string) (*tls.Config, error) {
	cert, err := ca.CertFor(host)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		Certificates:             []tls.Certificate{*cert},
		MinVersion:               tls.VersionTLS10,
		SessionTicketsDisabled:   false,
		PreferServerCipherSuites: true,
		CipherSuites: []uint16{
			tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA,
			tls.TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA,
			tls.TLS_RSA_WITH_AES_128_CBC_SHA,
			tls.TLS_RSA_WITH_AES_256_CBC_SHA,
			tls.TLS_RSA_WITH_3DES_EDE_CBC_SHA,
		},
	}, nil
}

// MobileConfig returns an unsigned configuration profile containing the root
// CA. iOS 3.1.3 installs these from Safari / Settings.
func (ca *CA) MobileConfig() []byte {
	id := profileUUID(ca.root.Raw, "profile")
	caID := profileUUID(ca.root.Raw, "ca")
	der := base64.StdEncoding.EncodeToString(ca.root.Raw)
	// base64 in XML <data> is conventionally wrapped, but unwrapped is valid.
	profile := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	<array>
		<dict>
			<key>PayloadCertificateFileName</key>
			<string>tetherback-ca.crt</string>
			<key>PayloadContent</key>
			<data>%s</data>
			<key>PayloadDescription</key>
			<string>Trusts the TetherBack local certificate authority used to modernize HTTPS for this device.</string>
			<key>PayloadDisplayName</key>
			<string>TetherBack Local Root CA</string>
			<key>PayloadIdentifier</key>
			<string>com.n4vxn.tetherback.ca.%s</string>
			<key>PayloadType</key>
			<string>com.apple.security.root</string>
			<key>PayloadUUID</key>
			<string>%s</string>
			<key>PayloadVersion</key>
			<integer>1</integer>
		</dict>
	</array>
	<key>PayloadDescription</key>
	<string>Install this once on the device to let TetherBack serve modern HTTPS sites while Wi-Fi is off.</string>
	<key>PayloadDisplayName</key>
	<string>TetherBack</string>
	<key>PayloadIdentifier</key>
	<string>com.n4vxn.tetherback.profile.%s</string>
	<key>PayloadOrganization</key>
	<string>TetherBack</string>
	<key>PayloadRemovalDisallowed</key>
	<false/>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadUUID</key>
	<string>%s</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
</dict>
</plist>
`, der, caID, caID, id, id)
	return []byte(profile)
}

func profileUUID(data []byte, role string) string {
	h := sha256.New()
	h.Write([]byte("tetherback-profile-v1\x00"))
	h.Write([]byte(role))
	h.Write(data)
	sum := h.Sum(nil)
	sum[6] = (sum[6] & 0x0f) | 0x40
	sum[8] = (sum[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// Export writes ca.crt, ca.pem and tetherback.mobileconfig into dir.
func (ca *CA) Export(dir string) (map[string]string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	out := map[string]string{}
	files := map[string][]byte{
		"tetherback-ca.crt":       ca.rootPEM,
		"tetherback-ca.pem":       ca.rootPEM,
		"tetherback.mobileconfig": ca.MobileConfig(),
	}
	for name, data := range files {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			return nil, err
		}
		out[name] = p
	}
	return out, nil
}
