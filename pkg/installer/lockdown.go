package installer

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"time"

	"howett.net/plist"

	"tetherback/pkg/usbmux"
)

// LockdownInfo is the subset of lockdownd values TetherBack uses for pre-flight.
type LockdownInfo struct {
	UDID            string
	ProductType     string
	ProductVersion  string
	CPUArchitecture string
	BuildVersion    string
}

// lockdownConn speaks the lockdownd length-prefixed plist protocol.
type lockdownConn struct {
	conn      net.Conn
	pair      map[string]any
	tlsConfig *tls.Config
}

func dialLockdown(c *usbmux.Client, deviceID uint32, record []byte) (*lockdownConn, error) {
	conn, err := c.Connect(deviceID, 62078)
	if err != nil {
		return nil, err
	}
	if err := conn.SetDeadline(time.Now().Add(8 * time.Second)); err != nil {
		conn.Close()
		return nil, err
	}
	var pair map[string]any
	if len(record) > 0 {
		_, _ = plist.Unmarshal(record, &pair)
	}
	l := &lockdownConn{conn: conn, pair: pair}
	if pair != nil {
		if cfg, err := pairTLSConfig(pair); err == nil {
			l.tlsConfig = cfg
		}
	}
	if err := l.queryType(); err != nil {
		conn.Close()
		return nil, err
	}
	return l, nil
}

func pairTLSConfig(pair map[string]any) (*tls.Config, error) {
	certPEM, _ := pair["HostCertificate"].([]byte)
	keyPEM, _ := pair["HostPrivateKey"].([]byte)
	rootPEM, _ := pair["RootCertificate"].([]byte)
	if len(certPEM) == 0 || len(keyPEM) == 0 {
		return nil, fmt.Errorf("pair record missing host certificate/key")
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	if len(rootPEM) > 0 {
		if blk, _ := pem.Decode(rootPEM); blk != nil {
			cert.Certificate = append(cert.Certificate, blk.Bytes)
		}
	}
	pool := x509.NewCertPool()
	if len(rootPEM) > 0 {
		pool.AppendCertsFromPEM(rootPEM)
	} else {
		pool.AppendCertsFromPEM(certPEM)
	}
	return &tls.Config{
		Certificates:       []tls.Certificate{cert},
		RootCAs:            pool,
		InsecureSkipVerify: true, // cable-local lockdownd cert has no DNS name
		MinVersion:         tls.VersionTLS10,
		MaxVersion:         tls.VersionTLS10,
		CipherSuites: []uint16{
			tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA,
			tls.TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA,
			tls.TLS_RSA_WITH_AES_128_CBC_SHA,
			tls.TLS_RSA_WITH_AES_256_CBC_SHA,
			tls.TLS_RSA_WITH_3DES_EDE_CBC_SHA,
			tls.TLS_RSA_WITH_RC4_128_SHA,
			tls.TLS_ECDHE_RSA_WITH_RC4_128_SHA,
		},
	}, nil
}

func (l *lockdownConn) send(v any) error {
	data, err := plist.Marshal(v, plist.XMLFormat)
	if err != nil {
		return err
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(data)))
	if _, err := l.conn.Write(hdr[:]); err != nil {
		return err
	}
	_, err = l.conn.Write(data)
	return err
}

func (l *lockdownConn) recv() (map[string]any, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(l.conn, hdr[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 || n > 4<<20 {
		return nil, fmt.Errorf("lockdown: invalid packet length %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(l.conn, buf); err != nil {
		return nil, err
	}
	var out map[string]any
	if _, err := plist.Unmarshal(buf, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (l *lockdownConn) queryType() error {
	if err := l.send(map[string]any{
		"Label":     "tetherback",
		"Request":   "QueryType",
		"QueryType": "com.apple.mobile.lockdown",
	}); err != nil {
		return err
	}
	resp, err := l.recv()
	if err != nil {
		return err
	}
	if e := stringValue(resp["Error"]); e != "" {
		return fmt.Errorf("lockdown: %s", e)
	}
	return nil
}

func (l *lockdownConn) getValue(key string) (any, error) {
	if err := l.send(map[string]any{
		"Label":   "tetherback",
		"Request": "GetValue",
		"Key":     key,
	}); err != nil {
		return nil, err
	}
	resp, err := l.recv()
	if err != nil {
		return nil, err
	}
	if e := stringValue(resp["Error"]); e != "" {
		return nil, fmt.Errorf("lockdown: %s", e)
	}
	return resp["Value"], nil
}

func (l *lockdownConn) validatePair() error {
	if l.pair == nil {
		return nil
	}
	pr := map[string]any{}
	for _, k := range []string{"DeviceCertificate", "HostCertificate", "RootCertificate", "HostID", "SystemBUID"} {
		if v, ok := l.pair[k]; ok {
			pr[k] = v
		}
	}
	if err := l.send(map[string]any{
		"Label":           "tetherback",
		"Request":         "ValidatePair",
		"PairRecord":      pr,
		"ProtocolVersion": "2",
	}); err != nil {
		return err
	}
	resp, err := l.recv()
	if err != nil {
		return err
	}
	if e := stringValue(resp["Error"]); e != "" {
		return fmt.Errorf("lockdown: ValidatePair: %s", e)
	}
	return nil
}

func (l *lockdownConn) startSession(hostID, systemBUID string) error {
	if err := l.send(map[string]any{
		"Label":      "tetherback",
		"Request":    "StartSession",
		"HostID":     hostID,
		"SystemBUID": systemBUID,
	}); err != nil {
		return err
	}
	resp, err := l.recv()
	if err != nil {
		return err
	}
	if e := stringValue(resp["Error"]); e != "" {
		return fmt.Errorf("lockdown: StartSession: %s", e)
	}
	if b, ok := resp["EnableSessionSSL"].(bool); ok && b {
		return l.upgradeTLS()
	}
	return nil
}

func (l *lockdownConn) upgradeTLS() error {
	if l.tlsConfig == nil {
		return fmt.Errorf("lockdown: session needs SSL but no pair record certificate is available")
	}
	tc := tls.Client(l.conn, l.tlsConfig)
	_ = tc.SetDeadline(time.Now().Add(10 * time.Second))
	if err := tc.Handshake(); err != nil {
		return fmt.Errorf("lockdown: TLS handshake: %w", err)
	}
	_ = tc.SetDeadline(time.Time{})
	l.conn = tc
	return nil
}

func (l *lockdownConn) startService(name string) (uint16, bool, error) {
	if err := l.send(map[string]any{
		"Label":   "tetherback",
		"Request": "StartService",
		"Service": name,
	}); err != nil {
		return 0, false, err
	}
	resp, err := l.recv()
	if err != nil {
		return 0, false, err
	}
	if e := stringValue(resp["Error"]); e != "" {
		return 0, false, fmt.Errorf("lockdown: StartService(%s): %s", name, e)
	}
	port := uint16(uintValue(resp["Port"]))
	ssl, _ := resp["EnableServiceSSL"].(bool)
	if port == 0 {
		return 0, ssl, fmt.Errorf("lockdown: StartService(%s) returned no port", name)
	}
	return port, ssl, nil
}

func uintValue(v any) uint64 {
	switch n := v.(type) {
	case uint64:
		return n
	case int64:
		return uint64(n)
	case int:
		return uint64(n)
	case float64:
		return uint64(n)
	default:
		return 0
	}
}

func (l *lockdownConn) Close() error { return l.conn.Close() }

func stringValue(v any) string {
	s, _ := v.(string)
	return s
}

// ReadLockdownInfo queries ProductType/ProductVersion/CPUArchitecture from the
// device. It does not require a pairing session for these values on iOS 3–6.
func ReadLockdownInfo(c *usbmux.Client, dev usbmux.Device) (LockdownInfo, error) {
	record, err := c.PairRecord(dev.UDID)
	if err != nil {
		return LockdownInfo{}, fmt.Errorf("lockdown: pair record: %w", err)
	}
	hostID, systemBUID, err := pairRecordIDs(record)
	if err != nil {
		return LockdownInfo{}, err
	}
	l, err := dialLockdown(c, dev.ID, record)
	if err != nil {
		return LockdownInfo{}, fmt.Errorf("lockdown: %w", err)
	}
	defer l.Close()
	if err := l.startSession(hostID, systemBUID); err != nil {
		return LockdownInfo{}, err
	}
	info := LockdownInfo{UDID: dev.UDID}
	get := func(key string) string {
		v, err := l.getValue(key)
		if err != nil {
			return ""
		}
		return stringValue(v)
	}
	info.ProductType = get("ProductType")
	info.ProductVersion = get("ProductVersion")
	info.CPUArchitecture = get("CPUArchitecture")
	info.BuildVersion = get("BuildVersion")
	if info.ProductType == "" {
		return info, fmt.Errorf("lockdown: device is locked, untrusted, or did not return ProductType")
	}
	return info, nil
}

// ValidateTarget rejects devices that cannot run the armv6/armv7 package.
func (info LockdownInfo) ValidateTarget() error {
	if info.ProductType == "" {
		return fmt.Errorf("unable to determine device model")
	}
	// Accept all 32-bit legacy 32-bit iOS models on iOS 3–6. The package
	// itself is a fat armv6+armv7 Mach-O; modern arm64/rootless devices are
	// rejected before upload.
	switch {
	case len(info.ProductVersion) > 0 && info.ProductVersion[0] >= '7':
		return fmt.Errorf("unsupported iOS %s on %s: TetherBack targets iOS 3–6 (32-bit armv6/armv7)", info.ProductVersion, info.ProductType)
	case info.CPUArchitecture != "" && info.CPUArchitecture != "armv6" && info.CPUArchitecture != "armv7":
		return fmt.Errorf("unsupported CPU architecture %q on %s", info.CPUArchitecture, info.ProductType)
	}
	return nil
}
