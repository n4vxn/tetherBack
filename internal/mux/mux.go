// Package mux implements the small stream multiplexer used between the Go host
// and the on-device cablenetd daemon over a single usbmuxd TCP stream.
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
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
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
type Session struct {
	conn net.Conn
	role Role

	writeMu sync.Mutex
	mu      sync.Mutex
	streams map[uint32]*Stream
	nextID  uint32

	onOpen    func(*Stream)
	onControl func([]byte)

	helloOnce sync.Once
	helloCh   chan error

	closed    chan struct{}
	closeOnce sync.Once
	err       error

	lastRecv atomic.Int64
	verbose  bool
	logf     func(string, ...any)
}

// NewSession wraps conn. The returned session starts reading immediately.
// onOpen is invoked (in a goroutine) for each remotely initiated stream.
// onControl is invoked for CONTROL frames.
func NewSession(conn net.Conn, role Role, onOpen func(*Stream), onControl func([]byte)) *Session {
	s := &Session{
		conn:      conn,
		role:      role,
		streams:   make(map[uint32]*Stream),
		onOpen:    onOpen,
		onControl: onControl,
		helloCh:   make(chan error, 1),
		closed:    make(chan struct{}),
		logf:      func(string, ...any) {},
	}
	if role == RoleHost {
		s.nextID = 2
	} else {
		s.nextID = 1
	}
	s.lastRecv.Store(time.Now().UnixNano())
	go s.readLoop()
	return s
}

// SetLogger installs a debug logger.
func (s *Session) SetLogger(f func(string, ...any)) {
	if f != nil {
		s.logf = f
	}
}

// Handshake performs the version exchange. The host speaks first.
func (s *Session) Handshake(ctx context.Context) error {
	if s.role == RoleHost {
		payload := append(Magic[:], byte(Version), 0)
		if err := s.writeFrame(Frame{Type: TypeHello, Payload: payload}); err != nil {
			return err
		}
	}
	select {
	case err := <-s.helloCh:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-s.closed:
		return s.Err()
	}
}

func (s *Session) handleHello(f Frame) {
	if len(f.Payload) < 4 || string(f.Payload[:4]) != string(Magic[:]) {
		s.helloOnce.Do(func() { s.helloCh <- errors.New("mux: bad hello magic") })
		s.fail(errors.New("mux: bad hello magic"))
		return
	}
	if s.role == RoleDevice {
		ack := append(Magic[:], byte(Version), 0)
		if err := s.writeFrame(Frame{Type: TypeHelloAck, Payload: ack}); err != nil {
			s.helloOnce.Do(func() { s.helloCh <- err })
			s.fail(err)
			return
		}
	}
	s.helloOnce.Do(func() { s.helloCh <- nil })
}

// Conn returns the underlying transport.
func (s *Session) Conn() net.Conn { return s.conn }

// Err returns the terminal error, if any.
func (s *Session) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err == nil {
		return io.EOF
	}
	return s.err
}

// Done is closed when the session ends.
func (s *Session) Done() <-chan struct{} { return s.closed }

func (s *Session) readLoop() {
	for {
		f, err := ReadFrame(s.conn)
		if err != nil {
			s.fail(err)
			return
		}
		s.lastRecv.Store(time.Now().UnixNano())
		switch f.Type {
		case TypeHello:
			s.handleHello(f)
		case TypeHelloAck:
			s.handleHello(f)
		case TypeOpen:
			s.handleOpen(f)
		case TypeOpenOK:
			s.deliverReady(f.Stream, nil)
		case TypeOpenErr:
			msg := "remote rejected stream"
			if len(f.Payload) > 0 {
				msg = string(f.Payload)
			}
			s.deliverReady(f.Stream, errors.New(msg))
			s.removeStream(f.Stream)
		case TypeData:
			if st := s.stream(f.Stream); st != nil {
				st.pushData(f.Payload)
			}
		case TypeFin:
			if st := s.stream(f.Stream); st != nil {
				st.pushEOF()
			}
		case TypeClose:
			if st := s.stream(f.Stream); st != nil {
				st.remoteClose()
			}
		case TypePing:
			_ = s.writeFrame(Frame{Type: TypePong})
		case TypePong:
			// lastRecv already updated
		case TypeControl:
			if s.onControl != nil {
				p := append([]byte(nil), f.Payload...)
				go s.onControl(p)
			}
		default:
			s.logf("mux: ignoring unknown frame type 0x%02x", f.Type)
		}
	}
}

func (s *Session) handleOpen(f Frame) {
	if len(f.Payload) < 1 {
		_ = s.writeFrame(Frame{Type: TypeOpenErr, Stream: f.Stream, Payload: []byte("empty open")})
		return
	}
	mode := f.Payload[0]
	target := string(f.Payload[1:])
	st := s.newStream(f.Stream)
	if st == nil {
		_ = s.writeFrame(Frame{Type: TypeOpenErr, Stream: f.Stream, Payload: []byte("duplicate stream")})
		return
	}
	st.mode = mode
	st.target = target
	if err := s.writeFrame(Frame{Type: TypeOpenOK, Stream: f.Stream}); err != nil {
		s.fail(err)
		return
	}
	if s.onOpen != nil {
		go s.onOpen(st)
	} else {
		st.Close()
	}
}

// Mode returns the mode byte of a remotely opened stream.
func (st *Stream) Mode() byte { return st.mode }

// Target returns the target string supplied by the opener.
func (st *Stream) Target() string { return st.target }

func (s *Session) newStream(id uint32) *Stream {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.streams[id]; exists {
		return nil
	}
	st := &Stream{
		id:      id,
		sess:    s,
		inCh:    make(chan []byte, defaultQueue),
		done:    make(chan struct{}),
		eof:     make(chan struct{}),
		ready:   make(chan error, 1),
		opened:  time.Now(),
		onClose: func() {},
	}
	s.streams[id] = st
	return st
}

func (s *Session) stream(id uint32) *Stream {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streams[id]
}

func (s *Session) removeStream(id uint32) {
	s.mu.Lock()
	st := s.streams[id]
	delete(s.streams, id)
	s.mu.Unlock()
	if st != nil {
		st.closeLocal()
	}
}

func (s *Session) deliverReady(id uint32, err error) {
	st := s.stream(id)
	if st == nil {
		return
	}
	select {
	case st.ready <- err:
	default:
	}
}

func (s *Session) writeFrame(f Frame) error {
	if f.Type == TypeData && len(f.Payload) > MaxData {
		return fmt.Errorf("mux: data frame too large: %d", len(f.Payload))
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	select {
	case <-s.closed:
		return io.ErrClosedPipe
	default:
	}
	_ = s.conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	return EncodeFrame(s.conn, f)
}

// OpenStream opens a stream to the peer. The device uses this to hand a local
// proxy connection to the host; the host uses it for .deb installs.
func (s *Session) OpenStream(ctx context.Context, mode byte, target string) (*Stream, error) {
	select {
	case <-s.closed:
		return nil, s.Err()
	default:
	}
	s.mu.Lock()
	id := s.nextID
	s.nextID += 2
	s.mu.Unlock()
	st := s.newStream(id)
	if st == nil {
		return nil, fmt.Errorf("mux: stream id collision")
	}
	st.mode = mode
	st.target = target
	payload := append([]byte{mode}, []byte(target)...)
	if err := s.writeFrame(Frame{Type: TypeOpen, Stream: id, Payload: payload}); err != nil {
		s.removeStream(id)
		return nil, err
	}
	select {
	case err := <-st.ready:
		if err != nil {
			s.removeStream(id)
			return nil, err
		}
		return st, nil
	case <-ctx.Done():
		s.removeStream(id)
		return nil, ctx.Err()
	case <-s.closed:
		s.removeStream(id)
		return nil, s.Err()
	}
}

// SendControl sends a CONTROL frame to the peer.
func (s *Session) SendControl(payload []byte) error {
	return s.writeFrame(Frame{Type: TypeControl, Payload: payload})
}

// Close tears down the session.
func (s *Session) Close() {
	s.fail(io.EOF)
}

func (s *Session) fail(err error) {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.err = err
		streams := make([]*Stream, 0, len(s.streams))
		for _, st := range s.streams {
			streams = append(streams, st)
		}
		s.streams = make(map[uint32]*Stream)
		s.mu.Unlock()
		close(s.closed)
		s.helloOnce.Do(func() { s.helloCh <- err })
		for _, st := range streams {
			select {
			case st.ready <- err:
			default:
			}
			st.closeLocal()
		}
		_ = s.conn.Close()
	})
}

// Keepalive sends PING frames and closes the session if the peer has been
// silent for too long. Run it in a goroutine; it returns when the session ends.
func (s *Session) Keepalive(interval, timeout time.Duration) {
	if interval <= 0 {
		interval = 10 * time.Second
	}
	if timeout <= 0 {
		timeout = 35 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-s.closed:
			return
		case <-t.C:
			last := time.Unix(0, s.lastRecv.Load())
			if time.Since(last) > timeout {
				s.fail(errors.New("mux: peer keepalive timeout"))
				return
			}
			if err := s.writeFrame(Frame{Type: TypePing}); err != nil {
				s.fail(err)
				return
			}
		}
	}
}

// Stream is one multiplexed byte stream. It implements io.ReadWriteCloser and
// supports half-close through CloseWrite.
type Stream struct {
	id     uint32
	sess   *Session
	mode   byte
	target string
	opened time.Time

	mu      sync.Mutex
	buf     []byte
	inCh    chan []byte
	done    chan struct{}
	eof     chan struct{}
	ready   chan error
	eofOnce sync.Once
	doneOne sync.Once
	closeMe sync.Once
	onClose func()
}

// ID returns the stream identifier.
func (st *Stream) ID() uint32 { return st.id }

// Read reads from the stream. It returns io.EOF when the peer half-closes.
func (st *Stream) Read(p []byte) (int, error) {
	for {
		st.mu.Lock()
		if len(st.buf) > 0 {
			n := copy(p, st.buf)
			st.buf = st.buf[n:]
			st.mu.Unlock()
			return n, nil
		}
		st.mu.Unlock()
		select {
		case b := <-st.inCh:
			if b == nil {
				return 0, io.EOF
			}
			st.mu.Lock()
			st.buf = b
			st.mu.Unlock()
			continue
		case <-st.done:
			return 0, io.EOF
		}
	}
}

// Write sends data to the peer in bounded DATA frames.
func (st *Stream) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		n := len(p)
		if n > MaxData {
			n = MaxData
		}
		if err := st.sess.writeFrame(Frame{Type: TypeData, Stream: st.id, Payload: p[:n]}); err != nil {
			return written, err
		}
		written += n
		p = p[n:]
	}
	return written, nil
}

// CloseWrite half-closes the stream, allowing the peer to finish its reply.
func (st *Stream) CloseWrite() error {
	return st.sess.writeFrame(Frame{Type: TypeFin, Stream: st.id})
}

// Close closes both directions and notifies the peer.
func (st *Stream) Close() error {
	var err error
	st.closeMe.Do(func() {
		err = st.sess.writeFrame(Frame{Type: TypeClose, Stream: st.id})
		st.closeLocal()
		st.sess.mu.Lock()
		delete(st.sess.streams, st.id)
		st.sess.mu.Unlock()
	})
	return err
}

func (st *Stream) closeLocal() {
	st.doneOne.Do(func() { close(st.done) })
}

func (st *Stream) pushData(b []byte) {
	if len(b) == 0 {
		return
	}
	cp := append([]byte(nil), b...)
	select {
	case st.inCh <- cp:
	case <-st.done:
	}
}

func (st *Stream) pushEOF() {
	st.eofOnce.Do(func() {
		select {
		case st.inCh <- nil:
		case <-st.done:
		}
	})
}

func (st *Stream) remoteClose() {
	st.closeLocal()
	st.sess.mu.Lock()
	delete(st.sess.streams, st.id)
	st.sess.mu.Unlock()
}

// LocalAddr/RemoteAddr expose the underlying transport addresses, which is
// useful for logging.
func (st *Stream) LocalAddr() net.Addr  { return st.sess.conn.LocalAddr() }
func (st *Stream) RemoteAddr() net.Addr { return st.sess.conn.RemoteAddr() }

// Deadlines are accepted for net.Conn compatibility. The mux itself relies on
// framing and keepalives rather than connection-wide socket deadlines.
func (st *Stream) SetDeadline(time.Time) error      { return nil }
func (st *Stream) SetReadDeadline(time.Time) error  { return nil }
func (st *Stream) SetWriteDeadline(time.Time) error { return nil }
