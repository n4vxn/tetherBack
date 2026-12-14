package app

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"tetherback/internal/mux"
	"tetherback/pkg/dnsproxy"

	"golang.org/x/net/dns/dnsmessage"
)

func dnsQuery(name string) []byte {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: 7, RecursionDesired: true})
	_ = b.StartQuestions()
	_ = b.Question(dnsmessage.Question{
		Name: dnsmessage.MustNewName(name + "."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET,
	})
	msg, _ := b.Finish()
	return msg
}

func TestHandleDNSStream(t *testing.T) {
	upstream, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	go func() {
		buf := make([]byte, 512)
		n, from, err := upstream.ReadFrom(buf)
		if err != nil {
			return
		}
		var p dnsmessage.Parser
		h, err := p.Start(buf[:n])
		if err != nil {
			return
		}
		q, err := p.Question()
		if err != nil {
			return
		}
		b := dnsmessage.NewBuilder(nil, dnsmessage.Header{
			ID: h.ID, Response: true, RecursionDesired: h.RecursionDesired, RecursionAvailable: true,
		})
		_ = b.StartQuestions()
		_ = b.Question(q)
		_ = b.StartAnswers()
		_ = b.AResource(dnsmessage.ResourceHeader{
			Name: q.Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 30,
		}, dnsmessage.AResource{A: [4]byte{203, 0, 113, 9}})
		msg, err := b.Finish()
		if err == nil {
			_, _ = upstream.WriteTo(msg, from)
		}
	}()

	a := &App{dns: dnsproxy.New(dnsproxy.Options{Upstream: upstream.LocalAddr().String()})}
	hostConn, deviceConn := net.Pipe()
	host := mux.NewSession(hostConn, mux.RoleHost, func(st *mux.Stream) {
		a.handleDNS(st)
	}, nil)
	device := mux.NewSession(deviceConn, mux.RoleDevice, nil, nil)
	defer host.Close()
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

	st, err := device.OpenStream(ctx, mux.ModeDNS, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Write(dnsQuery("example.com")); err != nil {
		t.Fatal(err)
	}
	if err := st.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	resp, err := io.ReadAll(st)
	if err != nil {
		t.Fatal(err)
	}
	var p dnsmessage.Parser
	if _, err := p.Start(resp); err != nil {
		t.Fatal(err)
	}
	if err := p.SkipAllQuestions(); err != nil {
		t.Fatal(err)
	}
	if _, err := p.AnswerHeader(); err != nil {
		t.Fatalf("missing DNS answer: %v", err)
	}
	a1, err := p.AResource()
	if err != nil {
		t.Fatal(err)
	}
	if a1.A != [4]byte{203, 0, 113, 9} {
		t.Fatalf("answer = %v", a1.A)
	}
}
