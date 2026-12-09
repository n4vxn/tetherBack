package usbmux

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"time"
)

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
		"ClientVersionString": "tetherback 1.0",
		"ProgName":            "tetherback",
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

func encodeV1Connect(deviceID uint32, port uint16) []byte {
	var req [28]byte
	// The legacy usbmuxd header and DeviceID are host-order little-endian;
	// only the TCP PortNumber is network-order.
	binary.LittleEndian.PutUint32(req[0:4], 28)
	binary.LittleEndian.PutUint32(req[4:8], legacyProto)
	binary.LittleEndian.PutUint32(req[8:12], 2) // Connect
	binary.LittleEndian.PutUint32(req[12:16], 3)
	binary.LittleEndian.PutUint32(req[16:20], deviceID)
	binary.BigEndian.PutUint16(req[20:22], port)
	return req[:]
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
	if _, err := conn.Write(encodeV1Connect(deviceID, port)); err != nil {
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
