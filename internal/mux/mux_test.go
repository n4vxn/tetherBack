package mux

import (
	"bytes"
	"context"
	"io"
	"net"
	"testing"
	"time"
)

func TestFrameRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	want := Frame{Type: TypeData, Stream: 42, Payload: []byte("hello")}
	if err := EncodeFrame(&buf, want); err != nil {
		t.Fatal(err)
	}
	got, err := ReadFrame(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if got.Type != want.Type || got.Stream != want.Stream || !bytes.Equal(got.Payload, want.Payload) {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func TestSessionEcho(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()

	opened := make(chan *Stream, 1)
	host := NewSession(a, RoleHost, func(st *Stream) {
		opened <- st
	}, nil)
	defer host.Close()
	device := NewSession(b, RoleDevice, nil, nil)
	defer device.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	errs := make(chan error, 2)
	go func() { errs <- host.Handshake(ctx) }()
	go func() { errs <- device.Handshake(ctx) }()
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}

	go func() {
		st, err := device.OpenStream(ctx, ModeHTTPProxy, "example.com:443")
		if err != nil {
			t.Errorf("open: %v", err)
			return
		}
		if _, err := st.Write([]byte("ping")); err != nil {
			t.Errorf("write: %v", err)
			return
		}
		if err := st.CloseWrite(); err != nil {
			t.Errorf("closewrite: %v", err)
		}
		got, err := io.ReadAll(st)
		if err != nil {
			t.Errorf("readall: %v", err)
			return
		}
		if string(got) != "pong" {
			t.Errorf("got %q", got)
		}
	}()

	select {
	case st := <-opened:
		if st.Mode() != ModeHTTPProxy || st.Target() != "example.com:443" {
			t.Errorf("mode=%d target=%q", st.Mode(), st.Target())
		}
		body, err := io.ReadAll(st)
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != "ping" {
			t.Fatalf("got %q", body)
		}
		if _, err := st.Write([]byte("pong")); err != nil {
			t.Fatal(err)
		}
		_ = st.CloseWrite()
		_ = st.Close()
	case <-time.After(5 * time.Second):
		t.Fatal("stream was not opened")
	}
}

func TestControl(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	got := make(chan string, 1)
	host := NewSession(a, RoleHost, nil, nil)
	defer host.Close()
	device := NewSession(b, RoleDevice, nil, func(p []byte) { got <- string(p) })
	defer device.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go host.Handshake(ctx)
	go device.Handshake(ctx)
	time.Sleep(50 * time.Millisecond)
	if err := host.SendControl([]byte("status\t")); err != nil {
		t.Fatal(err)
	}
	select {
	case v := <-got:
		if v != "status\t" {
			t.Fatalf("got %q", v)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("control not delivered")
	}
}
