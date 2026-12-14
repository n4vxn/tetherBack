// Package mux implements the small stream multiplexer used between the Go host
// and the on-device tetherbackd daemon over a single usbmuxd TCP stream.
//
// The wire format is deliberately simple so the device side can be a few
// hundred lines of portable C:
//
//	offset  size  field
//	0       1     type
//	1       1     flags
//	2       2     reserved (zero)
//	4       4     stream id (big endian)
//	8       4     payload length (big endian)
//	12      N     payload
//
// Every frame has a 12-byte header. DATA payloads are at most MaxData bytes.
package mux

import (
	"encoding/binary"
	"fmt"
	"io"
)

// Frame types.
const (
	TypeHello    byte = 0x01
	TypeHelloAck byte = 0x02
	TypeOpen     byte = 0x10
	TypeOpenOK   byte = 0x11
	TypeOpenErr  byte = 0x12
	TypeData     byte = 0x20
	TypeFin      byte = 0x21
	TypeClose    byte = 0x22
	TypePing     byte = 0x30
	TypePong     byte = 0x31
	TypeControl  byte = 0x40
)

// Stream modes carried by OPEN frames.
const (
	ModeHTTPProxy byte = 0x01 // local HTTP proxy (including CONNECT)
	ModeSOCKS5    byte = 0x02 // local SOCKS5 proxy
	ModeDeb       byte = 0x03 // host -> device .deb install job
	ModeFile      byte = 0x04 // host -> device file push
	ModeDNS       byte = 0x05 // device -> host DNS query
)

// Magic identifies protocol version 1.
var Magic = [4]byte{'C', 'B', 'N', '1'}

const (
	Version      = 1
	headerSize   = 12
	MaxData      = 32 << 10
	MaxPayload   = 4 << 20
	defaultQueue = 64
)

// Role selects stream-id parity and handshake direction.
type Role int

const (
	RoleHost Role = iota
	RoleDevice
)

// Frame is one mux frame.
type Frame struct {
	Type    byte
	Flags   byte
	Stream  uint32
	Payload []byte
}

// EncodeFrame writes a single frame to w.
func EncodeFrame(w io.Writer, f Frame) error {
	if len(f.Payload) > MaxPayload {
		return fmt.Errorf("mux: payload too large: %d", len(f.Payload))
	}
	var h [headerSize]byte
	h[0] = f.Type
	h[1] = f.Flags
	binary.BigEndian.PutUint32(h[4:8], f.Stream)
	binary.BigEndian.PutUint32(h[8:12], uint32(len(f.Payload)))
	if _, err := w.Write(h[:]); err != nil {
		return err
	}
	if len(f.Payload) > 0 {
		_, err := w.Write(f.Payload)
		return err
	}
	return nil
}

// ReadFrame reads one frame from r.
func ReadFrame(r io.Reader) (Frame, error) {
	var h [headerSize]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return Frame{}, err
	}
	n := binary.BigEndian.Uint32(h[8:12])
	if n > MaxPayload {
		return Frame{}, fmt.Errorf("mux: frame payload too large: %d", n)
	}
	f := Frame{
		Type:   h[0],
		Flags:  h[1],
		Stream: binary.BigEndian.Uint32(h[4:8]),
	}
	if n > 0 {
		f.Payload = make([]byte, n)
		if _, err := io.ReadFull(r, f.Payload); err != nil {
			return Frame{}, err
		}
	}
	return f, nil
}

// Session multiplexes streams over one connection.
