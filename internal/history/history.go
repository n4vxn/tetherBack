// Package history persists one summary per tunnel session.
package history

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// MaxEntries is how many sessions are kept on disk.
const MaxEntries = 100

// Entry describes one connected tunnel session.
type Entry struct {
	Started   time.Time `json:"started"`
	Ended     time.Time `json:"ended"`
	Device    string    `json:"device"`
	UDID      string    `json:"udid"`
	Duration  int64     `json:"duration_seconds"`
	BytesUp   int64     `json:"bytes_up"`
	BytesDown int64     `json:"bytes_down"`
	Blocked   int64     `json:"blocked"`
	Reason    string    `json:"reason,omitempty"`
}

// DurationValue returns the session duration as a time.Duration.
func (e Entry) DurationValue() time.Duration {
	if e.Duration > 0 {
		return time.Duration(e.Duration) * time.Second
	}
	if !e.Ended.IsZero() && !e.Started.IsZero() {
		return e.Ended.Sub(e.Started)
	}
	return 0
}

// Path returns the history file path.
func Path() (string, error) {
	if p := os.Getenv("TETHERBACK_HISTORY"); p != "" {
		return p, nil
	}
	if d := os.Getenv("TETHERBACK_HOME"); d != "" {
		return filepath.Join(d, "history.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("history: home directory: %w", err)
	}
	return filepath.Join(home, ".tetherback", "history.json"), nil
}

// Store is a concurrency-safe session log. A nil Store is safe to use; writes
// are ignored.
type Store struct {
	mu      sync.Mutex
	path    string
	entries []Entry
}

// Load opens the default history file.
func Load() (*Store, error) {
	path, err := Path()
	if err != nil {
		return &Store{}, err
	}
	return Open(path)
}

// Open opens a specific history path. A missing file is not an error.
func Open(path string) (*Store, error) {
	s := &Store{path: path}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s.entries); err != nil {
		backup := path + ".bak"
		_ = os.WriteFile(backup, b, 0o600)
		s.entries = nil
		return s, fmt.Errorf("history: invalid %s (backed up to %s): %w", path, backup, err)
	}
	s.trimLocked()
	return s, nil
}

// Add appends a session and saves the file.
func (s *Store) Add(e Entry) error {
	if s == nil {
		return nil
	}
	if e.Duration == 0 {
		e.Duration = int64(e.DurationValue().Round(time.Second) / time.Second)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append(s.entries, e)
	s.trimLocked()
	return s.saveLocked()
}

// Entries returns the sessions newest first.
func (s *Store) Entries() []Entry {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Entry, len(s.entries))
	for i := range s.entries {
		out[i] = s.entries[len(s.entries)-1-i]
	}
	return out
}

func (s *Store) trimLocked() {
	if len(s.entries) > MaxEntries {
		s.entries = s.entries[len(s.entries)-MaxEntries:]
	}
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("history: create %s: %w", dir, err)
	}
	b, err := json.MarshalIndent(s.entries, "", "  ")
	if err != nil {
		return fmt.Errorf("history: encode: %w", err)
	}
	b = append(b, '\n')
	tmp, err := os.CreateTemp(dir, ".history-*.json")
	if err != nil {
		return fmt.Errorf("history: temp file: %w", err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return fmt.Errorf("history: write: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("history: close: %w", err)
	}
	if err := os.Rename(name, s.path); err != nil {
		// Windows does not always replace an existing destination atomically.
		_ = os.Remove(s.path)
		if retry := os.Rename(name, s.path); retry != nil {
			return fmt.Errorf("history: rename: %w", retry)
		}
	}
	return nil
}
