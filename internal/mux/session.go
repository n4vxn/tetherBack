package mux

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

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
