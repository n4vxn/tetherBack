// Package usbmux implements a small, pure-Go client for the usbmuxd protocol.
//
// It speaks protocol version 2 (XML plist messages) to the local usbmuxd
// socket, which is the transport used by every modern iTunes / libimobiledevice
// installation. A legacy protocol-version-1 Connect fallback is included for
// older daemons.
//
// The package deliberately has no CGO dependency. On macOS and Linux the
// daemon is reached through /var/run/usbmuxd; on Windows the Apple Mobile Device
// Service listens on 127.0.0.1:27015.
package usbmux

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"howett.net/plist"
)

const (
	// Protocol version 1 is the modern plist protocol. Version 0 is the
	// legacy binary protocol. (libusbmuxd calls the plist protocol "1".)
	protoVersion = 1
	legacyProto  = 0
	msgPlist     = 8
	msgResult    = 1
	msgConnect   = 2

	maxPacket = 16 << 20
)

// Device is one USB-attached iOS device as reported by usbmuxd.
type Device struct {
	ID           uint32
	SerialNumber string
	UDID         string
	ProductID    uint32
	LocationID   uint32
	Connection   string
	Properties   map[string]any
}

// Product IDs for the models this project targets / has been tested with.
var knownProducts = map[uint32]string{
	4752: "iPhone 1G",
	4753: "iPod touch 1G",
	4754: "iPod touch 1G",
	4756: "iPhone 3G",
	4758: "iPod touch 2G",
	4760: "iPhone 3GS",
	4762: "iPod touch 3G",
}

// Model returns a human readable model name when the product ID is known.
func (d Device) Model() string {
	if s, ok := knownProducts[d.ProductID]; ok {
		return s
	}
	return "unknown"
}

// IsIPodTouch1G reports whether the device identifies as iPod1,1. The USB
// product ID is authoritative; the serial/UDID fallback covers daemons that
// omit ProductID.
func (d Device) IsIPodTouch1G() bool {
	if d.ProductID == 4753 || d.ProductID == 4754 {
		return true
	}
	return strings.Contains(strings.ToUpper(d.SerialNumber), "IPOD1,1") ||
		strings.Contains(strings.ToUpper(d.UDID), "IPOD1,1")
}

// Client talks to usbmuxd.
type Client struct {
	Socket  string
	Timeout time.Duration
}

// New returns a client using the platform default daemon endpoint, unless
// CABLENET_USBMUX or the USB_MUX_SOCKET environment variable is set.
func New() *Client {
	path := os.Getenv("CABLENET_USBMUX")
	if path == "" {
		path = os.Getenv("USB_MUX_SOCKET")
	}
	if path == "" {
		if runtime.GOOS == "windows" {
			path = "127.0.0.1:27015"
		} else {
			path = "/var/run/usbmuxd"
		}
	}
	return &Client{Socket: path, Timeout: 10 * time.Second}
}

func (c *Client) dialDaemon() (net.Conn, error) {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if strings.HasPrefix(c.Socket, "tcp://") {
		return net.DialTimeout("tcp", strings.TrimPrefix(c.Socket, "tcp://"), timeout)
	}
	if strings.Contains(c.Socket, ":") && !strings.HasPrefix(c.Socket, "/") {
		return net.DialTimeout("tcp", c.Socket, timeout)
	}
	return net.DialTimeout("unix", c.Socket, timeout)
}

type header struct {
	Length  uint32
	Version uint32
	Message uint32
	Tag     uint32
}

func readHeader(r io.Reader) (header, error) {
	var b [16]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return header{}, err
	}
	h := header{
		Length:  binary.LittleEndian.Uint32(b[0:4]),
		Version: binary.LittleEndian.Uint32(b[4:8]),
		Message: binary.LittleEndian.Uint32(b[8:12]),
		Tag:     binary.LittleEndian.Uint32(b[12:16]),
	}
	if h.Length < 16 || h.Length > maxPacket {
		return header{}, fmt.Errorf("usbmuxd: invalid packet length %d", h.Length)
	}
	return h, nil
}

// sendPlist sends a protocol-v2 plist message.
func sendPlist(conn net.Conn, tag uint32, payload map[string]any) error {
	data, err := plist.Marshal(payload, plist.XMLFormat)
	if err != nil {
		return fmt.Errorf("usbmuxd: encode plist: %w", err)
	}
	h := header{
		Length:  uint32(16 + len(data)),
		Version: protoVersion,
		Message: msgPlist,
		Tag:     tag,
	}
	buf := make([]byte, 16+len(data))
	binary.LittleEndian.PutUint32(buf[0:4], h.Length)
	binary.LittleEndian.PutUint32(buf[4:8], h.Version)
	binary.LittleEndian.PutUint32(buf[8:12], h.Message)
	binary.LittleEndian.PutUint32(buf[12:16], h.Tag)
	copy(buf[16:], data)
	_, err = conn.Write(buf)
	return err
}

func readPayload(r io.Reader, h header) ([]byte, error) {
	if h.Length == 16 {
		return nil, nil
	}
	buf := make([]byte, h.Length-16)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func decodePlist(data []byte) (map[string]any, error) {
	var out map[string]any
	if _, err := plist.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("usbmuxd: decode plist: %w", err)
	}
	return out, nil
}

func asUint(v any) uint64 {
	switch n := v.(type) {
	case uint64:
		return n
	case int64:
		return uint64(n)
	case uint32:
		return uint64(n)
	case int:
		return uint64(n)
	case float64:
		return uint64(n)
	case string:
		x, _ := strconv.ParseUint(n, 0, 64)
		return x
	default:
		return 0
	}
}

func asString(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case []byte:
		return string(s)
	default:
		return ""
	}
}

// ListDevices returns the currently attached devices.
func (c *Client) ListDevices() ([]Device, error) {
	conn, err := c.dialDaemon()
	if err != nil {
		return nil, fmt.Errorf("usbmuxd: connect %s: %w", c.Socket, err)
	}
	defer conn.Close()
	if c.Timeout > 0 {
		_ = conn.SetDeadline(time.Now().Add(c.Timeout))
	}

	req := map[string]any{
		"MessageType":         "ListDevices",
		"ClientVersionString": "cablenet 1.0",
		"ProgName":            "cablenet",
		"kLibUSBMuxVersion":   uint64(3),
	}
	if err := sendPlist(conn, 1, req); err != nil {
		return nil, err
	}
	h, err := readHeader(conn)
	if err != nil {
		return nil, err
	}
	payload, err := readPayload(conn, h)
	if err != nil {
		return nil, err
	}
	if h.Message != msgPlist {
		return nil, fmt.Errorf("usbmuxd: unexpected ListDevices reply message %d", h.Message)
	}
	dict, err := decodePlist(payload)
	if err != nil {
		return nil, err
	}
	if mt := asString(dict["MessageType"]); mt != "" && mt != "Result" && mt != "ListDevices" {
		if num, ok := dict["Number"]; ok && asUint(num) != 0 {
			return nil, fmt.Errorf("usbmuxd: ListDevices failed with code %d", asUint(num))
		}
	}
	list, _ := dict["DeviceList"].([]any)
	devices := make([]Device, 0, len(list))
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		devices = append(devices, deviceFromMap(m))
	}
	return devices, nil
}

func deviceFromMap(m map[string]any) Device {
	d := Device{ID: uint32(asUint(m["DeviceID"])), Properties: m}
	if props, ok := m["Properties"].(map[string]any); ok {
		d.Properties = props
		if d.ID == 0 {
			d.ID = uint32(asUint(props["DeviceID"]))
		}
		d.SerialNumber = asString(props["SerialNumber"])
		d.UDID = asString(props["UniqueDeviceID"])
		if d.UDID == "" {
			d.UDID = d.SerialNumber
		}
		d.ProductID = uint32(asUint(props["ProductID"]))
		d.LocationID = uint32(asUint(props["LocationID"]))
		d.Connection = asString(props["ConnectionType"])
	}
	if d.SerialNumber == "" {
		d.SerialNumber = asString(m["SerialNumber"])
	}
	if d.UDID == "" {
		d.UDID = d.SerialNumber
	}
	return d
}

// IsUSB reports whether the device is connected over the USB transport.
// usbmuxd may also report Wi-Fi sync devices; CableNet only wants USB.
func (d Device) IsUSB() bool {
	c := strings.ToLower(strings.TrimSpace(d.Connection))
	return c == "" || c == "usb"
}

// EncodePortNumber converts a TCP port to the htons-style integer that
// usbmuxd expects inside the PortNumber plist value.
func EncodePortNumber(port uint16) uint64 {
	return uint64((port << 8) | (port >> 8))
}

// Find selects a device by numeric ID, UDID, or serial number. An empty
// selector selects the only attached device, or an iPod touch 1G when one is
// present. any permits selecting the first device when several are attached.
func (c *Client) Find(selector string, any bool) (Device, error) {
	devices, err := c.ListDevices()
	if err != nil {
		return Device{}, err
	}
	if len(devices) == 0 {
		return Device{}, errors.New("usbmuxd: no iOS devices attached")
	}
	selector = strings.TrimSpace(selector)
	if selector != "" {
		if n, err := strconv.ParseUint(selector, 0, 32); err == nil && n != 0 {
			for _, d := range devices {
				if uint64(d.ID) == n {
					return d, nil
				}
			}
		}
		for _, d := range devices {
			if strings.EqualFold(d.UDID, selector) || strings.EqualFold(d.SerialNumber, selector) ||
				strings.Contains(strings.ToUpper(d.UDID), strings.ToUpper(selector)) {
				return d, nil
			}
		}
		return Device{}, fmt.Errorf("usbmuxd: no attached device matches %q", selector)
	}
	usb := devices[:0]
	for _, d := range devices {
		if d.IsUSB() {
			usb = append(usb, d)
		}
	}
	if len(usb) > 0 {
		devices = usb
	}
	if len(devices) == 1 {
		return devices[0], nil
	}
	for _, d := range devices {
		if d.IsIPodTouch1G() {
			return d, nil
		}
	}
	if any {
		return devices[0], nil
	}
	var names []string
	for _, d := range devices {
		names = append(names, fmt.Sprintf("%s (%s, id=%d)", d.UDID, d.Model(), d.ID))
	}
	return Device{}, fmt.Errorf("usbmuxd: several devices attached; choose one with --device: %s", strings.Join(names, ", "))
}

// Connect asks usbmuxd to open a TCP connection to port on the device's
// loopback interface. The returned connection is the raw byte stream.
func (c *Client) Connect(deviceID uint32, port uint16) (net.Conn, error) {
	conn, err := c.v2Connect(deviceID, port)
	if err == nil {
		return conn, nil
	}
	// A few very old daemons only implement protocol v1. Retry there, but only
	// report the v2 error if the fallback also fails.
	v1conn, v1err := c.v1Connect(deviceID, port)
	if v1err == nil {
		return v1conn, nil
	}
	return nil, fmt.Errorf("usbmuxd: connect device %d port %d: v2: %v; v1: %v", deviceID, port, err, v1err)
}

func (c *Client) v2Connect(deviceID uint32, port uint16) (net.Conn, error) {
	conn, err := c.dialDaemon()
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = conn.Close()
		}
	}()
	if c.Timeout > 0 {
		_ = conn.SetDeadline(time.Now().Add(c.Timeout))
	}
	// usbmuxd's plist protocol expects the port byte-swapped (htons).
	req := map[string]any{
		"MessageType":         "Connect",
		"ClientVersionString": "cablenet 1.0",
		"ProgName":            "cablenet",
		"kLibUSBMuxVersion":   uint64(3),
		"DeviceID":            uint64(deviceID),
		"PortNumber":          EncodePortNumber(port),
	}
	if err := sendPlist(conn, 2, req); err != nil {
		return nil, err
	}
	h, err := readHeader(conn)
	if err != nil {
		return nil, err
	}
	payload, err := readPayload(conn, h)
	if err != nil {
		return nil, err
	}
	switch h.Message {
	case msgPlist:
		dict, err := decodePlist(payload)
		if err != nil {
			return nil, err
		}
		if mt := asString(dict["MessageType"]); mt != "" && mt != "Result" {
			return nil, fmt.Errorf("usbmuxd: unexpected Connect reply %q", mt)
		}
		if num, ok := dict["Number"]; ok && asUint(num) != 0 {
			return nil, fmt.Errorf("usbmuxd: Connect failed with result %d", asUint(num))
		}
	case msgResult:
		if len(payload) < 4 {
			return nil, errors.New("usbmuxd: short Connect result")
		}
		if n := binary.BigEndian.Uint32(payload); n != 0 {
			return nil, fmt.Errorf("usbmuxd: Connect failed with result %d", n)
		}
	default:
		return nil, fmt.Errorf("usbmuxd: unexpected Connect reply message %d", h.Message)
	}
	_ = conn.SetDeadline(time.Time{})
	ok = true
	return conn, nil
}

func (c *Client) v1Connect(deviceID uint32, port uint16) (net.Conn, error) {
	conn, err := c.dialDaemon()
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = conn.Close()
		}
	}()
	if c.Timeout > 0 {
		_ = conn.SetDeadline(time.Now().Add(c.Timeout))
	}
	var req [28]byte
	binary.BigEndian.PutUint32(req[0:4], 28)
	binary.BigEndian.PutUint32(req[4:8], 1)  // protocol v1
	binary.BigEndian.PutUint32(req[8:12], 2) // Connect
	binary.BigEndian.PutUint32(req[12:16], 3)
	binary.BigEndian.PutUint32(req[16:20], deviceID)
	binary.BigEndian.PutUint16(req[20:22], port)
	if _, err := conn.Write(req[:]); err != nil {
		return nil, err
	}
	h, err := readHeader(conn)
	if err != nil {
		return nil, err
	}
	if h.Message != msgResult {
		return nil, fmt.Errorf("usbmuxd: unexpected v1 reply message %d", h.Message)
	}
	payload, err := readPayload(conn, h)
	if err != nil {
		return nil, err
	}
	if len(payload) < 4 {
		return nil, errors.New("usbmuxd: short v1 result")
	}
	if n := binary.LittleEndian.Uint32(payload); n != 0 {
		return nil, fmt.Errorf("usbmuxd: legacy Connect failed with result %d", n)
	}
	_ = conn.SetDeadline(time.Time{})
	ok = true
	return conn, nil
}

// Reset clears any deadline left on conn and enables TCP keepalive where the
// transport is TCP.
func Reset(conn net.Conn) {
	_ = conn.SetDeadline(time.Time{})
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetKeepAlive(true)
		_ = tcp.SetKeepAlivePeriod(5 * time.Second)
		_ = tcp.SetNoDelay(true)
	}
}

// DebugString is used by the status command.
func (d Device) DebugString() string {
	return fmt.Sprintf("id=%d udid=%s serial=%s model=%s product=0x%04x location=0x%08x conn=%s",
		d.ID, d.UDID, d.SerialNumber, d.Model(), d.ProductID, d.LocationID, d.Connection)
}

// HexID is a convenience for logs.
func (d Device) HexID() string {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], d.ID)
	return hex.EncodeToString(b[:])
}

// EncodePlistForTest exposes the framing to tests without duplicating it.
func EncodePlistForTest(tag uint32, payload map[string]any) ([]byte, error) {
	data, err := plist.Marshal(payload, plist.XMLFormat)
	if err != nil {
		return nil, err
	}
	var h [16]byte
	binary.LittleEndian.PutUint32(h[0:4], uint32(16+len(data)))
	binary.LittleEndian.PutUint32(h[4:8], protoVersion)
	binary.LittleEndian.PutUint32(h[8:12], msgPlist)
	binary.LittleEndian.PutUint32(h[12:16], tag)
	return append(h[:], data...), nil
}
