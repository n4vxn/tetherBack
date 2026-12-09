package history

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAddAndOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		e := Entry{
			Started: start.Add(time.Duration(i) * time.Hour),
			Ended:   start.Add(time.Duration(i)*time.Hour + 2*time.Minute),
			Device:  "iPod touch 1G",
			UDID:    "udid",
			BytesUp: 10,
			Reason:  "usb disconnected",
		}
		if err := s.Add(e); err != nil {
			t.Fatal(err)
		}
	}
	entries := s.Entries()
	if len(entries) != 3 {
		t.Fatalf("len = %d", len(entries))
	}
	if !entries[0].Started.After(entries[1].Started) {
		t.Fatal("entries are not newest first")
	}
	if entries[0].Duration != 120 {
		t.Fatalf("duration = %d, want 120", entries[0].Duration)
	}

	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Entries()) != 3 {
		t.Fatalf("persisted len = %d", len(again.Entries()))
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
}

func TestTrim(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "history.json"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxEntries+10; i++ {
		if err := s.Add(Entry{Started: time.Now(), Ended: time.Now(), Duration: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(s.Entries()); got != MaxEntries {
		t.Fatalf("len = %d, want %d", got, MaxEntries)
	}
}

func TestNilStore(t *testing.T) {
	var s *Store
	if err := s.Add(Entry{}); err != nil {
		t.Fatal(err)
	}
	if got := s.Entries(); got != nil {
		t.Fatalf("got %+v", got)
	}
}
