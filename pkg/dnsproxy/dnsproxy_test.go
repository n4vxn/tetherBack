package dnsproxy

import (
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func query(qtype dnsmessage.Type, name string) []byte {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: 1, RecursionDesired: true})
	_ = b.StartQuestions()
	_ = b.Question(dnsmessage.Question{Name: dnsmessage.MustNewName(name + "."), Type: qtype, Class: dnsmessage.ClassINET})
	msg, _ := b.Finish()
	return msg
}

func TestAAAAIsSuppressed(t *testing.T) {
	s := New(Options{})
	resp := s.handle(query(dnsmessage.TypeAAAA, "example.com"))
	if resp == nil {
		t.Fatal("no response")
	}
	var p dnsmessage.Parser
	h, err := p.Start(resp)
	if err != nil {
		t.Fatal(err)
	}
	if !h.Response {
		t.Fatal("not a response")
	}
	if _, err := p.AnswerHeader(); err == nil {
		t.Fatal("AAAA answer should be empty")
	}
}

func TestBlockedDomain(t *testing.T) {
	s := New(Options{Block: map[string]struct{}{"ads.example": {}}})
	resp := s.handle(query(dnsmessage.TypeA, "ads.example"))
	if resp == nil {
		t.Fatal("no response")
	}
	var p dnsmessage.Parser
	if _, err := p.Start(resp); err != nil {
		t.Fatal(err)
	}
	if _, err := p.AnswerHeader(); err == nil {
		t.Fatal("blocked domain returned an answer")
	}
}

func TestCacheRewritesTransactionID(t *testing.T) {
	s := New(Options{})
	q := query(dnsmessage.TypeA, "cached.example")
	var p dnsmessage.Parser
	h, err := p.Start(q)
	if err != nil {
		t.Fatal(err)
	}
	question, err := p.Question()
	if err != nil {
		t.Fatal(err)
	}
	cached := emptyResponse(h, question, dnsmessage.RCodeSuccess)
	if cached == nil || len(cached) < 2 {
		t.Fatal("failed to create cached response")
	}
	s.cache["cached.example"] = cacheEntry{msg: cached, expiry: time.Now().Add(time.Minute)}
	q2 := append([]byte(nil), q...)
	q2[0], q2[1] = 0x12, 0x34
	resp := s.handle(q2)
	if len(resp) < 2 || resp[0] != 0x12 || resp[1] != 0x34 {
		t.Fatalf("cached response ID = %x, want 1234", resp[:2])
	}
}

func TestBlockedParentDomain(t *testing.T) {
	s := New(Options{Block: map[string]struct{}{"doubleclick.net": {}}})
	resp := s.handle(query(dnsmessage.TypeA, "ads.doubleclick.net"))
	if resp == nil {
		t.Fatal("no response")
	}
	var p dnsmessage.Parser
	if _, err := p.Start(resp); err != nil {
		t.Fatal(err)
	}
	if _, err := p.AnswerHeader(); err == nil {
		t.Fatal("parent-domain block returned an answer")
	}
}
