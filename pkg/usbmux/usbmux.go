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
type Client struct {
	Socket  string
	Timeout time.Duration
}

// New returns a client using the platform default daemon endpoint, unless
// TETHERBACK_USBMUX or the USB_MUX_SOCKET environment variable is set.
func New() *Client {
	path := os.Getenv("TETHERBACK_USBMUX")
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
