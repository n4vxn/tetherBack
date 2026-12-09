package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaults(t *testing.T) {
	c := Defaults()
	if !c.AdBlock || !c.Rewrite || c.MaxImage != 1600 {
		t.Fatalf("unexpected defaults: %+v", c)
	}
}

func TestOpenMissingUsesDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Get(); got != Defaults() {
		t.Fatalf("got %+v, want %+v", got, Defaults())
	}
}

func TestUpdateRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "config.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetAdBlock(false); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(c *Config) {
		c.TLSProxy = true
		c.MaxImage = 800
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.NoteDevice("udid-1", "iPod touch 1G"); err != nil {
		t.Fatal(err)
	}

	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got := again.Get()
	if got.AdBlock || !got.TLSProxy || got.MaxImage != 800 {
		t.Fatalf("unexpected persisted config: %+v", got)
	}
	if got.LastDevice != "udid-1" || got.LastModel != "iPod touch 1G" {
		t.Fatalf("device not persisted: %+v", got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode = %o, want 600", info.Mode().Perm())
	}
}

func TestOpenCorruptBacksUp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err == nil {
		t.Fatal("expected an error for corrupt config")
	}
	if got := s.Get(); got != Defaults() {
		t.Fatalf("got %+v, want defaults", got)
	}
	if _, statErr := os.Stat(path + ".bak"); statErr != nil {
		t.Fatalf("backup missing: %v", statErr)
	}
}

func TestNilStoreIsSafe(t *testing.T) {
	var s *Store
	if got := s.Get(); got != Defaults() {
		t.Fatalf("nil store Get = %+v", got)
	}
	if err := s.SetAdBlock(false); err != nil {
		t.Fatal(err)
	}
}
