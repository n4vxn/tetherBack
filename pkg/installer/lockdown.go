package installer

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"time"

	"howett.net/plist"

	"cablenet/pkg/usbmux"
)

// LockdownInfo is the subset of lockdownd values CableNet uses for pre-flight.
type LockdownInfo struct {
	UDID            string
	ProductType     string
	ProductVersion  string
	CPUArchitecture string
	BuildVersion    string
}

// lockdownConn speaks the lockdownd length-prefixed plist protocol.
type lockdownConn struct {
	conn net.Conn
}

func dialLockdown(c *usbmux.Client, deviceID uint32) (*lockdownConn, error) {
	conn, err := c.Connect(deviceID, 62078)
	if err != nil {
		return nil, err
	}
	if err := conn.SetDeadline(time.Now().Add(8 * time.Second)); err != nil {
		conn.Close()
		return nil, err
	}
	l := &lockdownConn{conn: conn}
	if err := l.queryType(); err != nil {
		conn.Close()
		return nil, err
	}
	return l, nil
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
		"Label":     "cablenet",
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
		"Label":   "cablenet",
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

func (l *lockdownConn) startSession(hostID, systemBUID string) error {
	if err := l.send(map[string]any{
		"Label":      "cablenet",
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
		return fmt.Errorf("lockdown: session requires SSL (unsupported for AFC2)")
	}
	return nil
}

func (l *lockdownConn) startService(name string) (uint16, bool, error) {
	if err := l.send(map[string]any{
		"Label":   "cablenet",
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
	l, err := dialLockdown(c, dev.ID)
	if err != nil {
		return LockdownInfo{}, fmt.Errorf("lockdown: %w", err)
	}
	defer l.Close()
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
	// Accept all 32-bit legacy iPod/iPhone/iPad models on iOS 3–6. The package
	// itself is a fat armv6+armv7 Mach-O; modern arm64/rootless devices are
	// rejected before upload.
	switch {
	case len(info.ProductVersion) > 0 && info.ProductVersion[0] >= '7':
		return fmt.Errorf("unsupported iOS %s on %s: CableNet targets iOS 3–6 (32-bit armv6/armv7)", info.ProductVersion, info.ProductType)
	case info.CPUArchitecture != "" && info.CPUArchitecture != "armv6" && info.CPUArchitecture != "armv7":
		return fmt.Errorf("unsupported CPU architecture %q on %s", info.CPUArchitecture, info.ProductType)
	}
	return nil
}
