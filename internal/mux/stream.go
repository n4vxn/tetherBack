package mux

import (
	"io"
	"net"
	"sync"
	"time"
)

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
			// A remote T_CLOSE can arrive in the same read-loop pass as the
			// final DATA frame. Deliver anything already queued before EOF.
			select {
			case b := <-st.inCh:
				if b == nil {
					return 0, io.EOF
				}
				st.mu.Lock()
				st.buf = b
				st.mu.Unlock()
				continue
			default:
				return 0, io.EOF
			}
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
