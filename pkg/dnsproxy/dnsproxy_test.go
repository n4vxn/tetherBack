package dnsproxy

import (
	"testing"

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
