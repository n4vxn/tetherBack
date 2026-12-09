// Package dnsproxy is a small DNS forwarder for legacy devices. It suppresses
// AAAA answers, caches A records, and can sinkhole known tracker domains.
package dnsproxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

type Options struct {
	Listen   string
	Upstream string
	Block    map[string]struct{}
	TTL      time.Duration
	Logf     func(string, ...any)
}

type cacheEntry struct {
	msg    []byte
	expiry time.Time
}

type Server struct {
	opts  Options
	mu    sync.Mutex
	cache map[string]cacheEntry
}

func New(opts Options) *Server {
	if opts.Listen == "" {
		opts.Listen = "127.0.0.1:53"
	}
	if opts.Upstream == "" {
		opts.Upstream = "1.1.1.1:53"
	}
	if opts.TTL <= 0 {
		opts.TTL = 5 * time.Minute
	}
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	return &Server{opts: opts, cache: map[string]cacheEntry{}}
}

func (s *Server) Run(ctx context.Context) error {
	addr, err := net.ResolveUDPAddr("udp", s.opts.Listen)
	if err != nil {
		return err
	}
	conn, err := net.ListenUDP("udp", addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	go func() {
		<-ctx.Done()
		conn.Close()
	}()
	buf := make([]byte, 4096)
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			continue
		}
		q := append([]byte(nil), buf[:n]...)
		go func() {
			if resp := s.handle(q); resp != nil {
				_, _ = conn.WriteToUDP(resp, from)
			}
		}()
	}
}

func (s *Server) handle(query []byte) []byte {
	var p dnsmessage.Parser
	h, err := p.Start(query)
	if err != nil {
		return nil
	}
	question, err := p.Question()
	if err != nil {
		return nil
	}
	name := strings.ToLower(strings.TrimSuffix(question.Name.String(), "."))
	if _, blocked := s.opts.Block[name]; blocked {
		return emptyResponse(h, question, dnsmessage.RCodeSuccess)
	}
	if question.Type == dnsmessage.TypeAAAA {
		return emptyResponse(h, question, dnsmessage.RCodeSuccess)
	}
	if question.Type != dnsmessage.TypeA {
		return s.forward(query)
	}
	key := name
	s.mu.Lock()
	if e, ok := s.cache[key]; ok && time.Now().Before(e.expiry) {
		s.mu.Unlock()
		return append([]byte(nil), e.msg...)
	}
	s.mu.Unlock()
	resp := s.forward(query)
	if resp != nil {
		s.mu.Lock()
		s.cache[key] = cacheEntry{msg: append([]byte(nil), resp...), expiry: time.Now().Add(s.opts.TTL)}
		s.mu.Unlock()
	}
	return resp
}

func emptyResponse(h dnsmessage.Header, q dnsmessage.Question, rcode dnsmessage.RCode) []byte {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{
		ID:                 h.ID,
		Response:           true,
		Authoritative:      false,
		RecursionDesired:   h.RecursionDesired,
		RecursionAvailable: true,
		RCode:              rcode,
	})
	if err := b.StartQuestions(); err != nil {
		return nil
	}
	if err := b.Question(q); err != nil {
		return nil
	}
	msg, err := b.Finish()
	if err != nil {
		return nil
	}
	return msg
}

func (s *Server) forward(query []byte) []byte {
	conn, err := net.DialTimeout("udp", s.opts.Upstream, 3*time.Second)
	if err != nil {
		s.opts.Logf("dns upstream dial: %v", err)
		return nil
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
	if _, err := conn.Write(query); err != nil {
		return nil
	}
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	if err != nil {
		return nil
	}
	return append([]byte(nil), buf[:n]...)
}

// Describe is useful for diagnostics.
func (s *Server) Describe() string {
	return fmt.Sprintf("dns %s -> %s (AAAA suppressed)", s.opts.Listen, s.opts.Upstream)
}
