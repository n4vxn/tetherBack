// Package config stores user preferences between runs.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

// Config is the persisted set of user preferences.
type Config struct {
	AdBlock    bool   `json:"adblock"`
	TLSProxy   bool   `json:"tls_proxy"`
	Rewrite    bool   `json:"rewrite"`
	MaxImage   int    `json:"max_image"`
	LastDevice string `json:"last_device,omitempty"`
	LastModel  string `json:"last_model,omitempty"`
}

// Defaults returns the settings used when no config file exists.
func Defaults() Config {
	return Config{
		AdBlock:  true,
		Rewrite:  true,
		MaxImage: 1600,
	}
}

// Dir returns the TetherBack state directory.
func Dir() (string, error) {
	if d := os.Getenv("TETHERBACK_HOME"); d != "" {
		return d, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("config: home directory: %w", err)
	}
	return filepath.Join(home, ".tetherback"), nil
}

// Path returns the config file path.
func Path() (string, error) {
	if p := os.Getenv("TETHERBACK_CONFIG"); p != "" {
		return p, nil
	}
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

// Store serialises config access. A nil Store is safe to read from and to
// write through; writes are ignored. This keeps callers terse.
type Store struct {
	mu   sync.Mutex
	path string
	cfg  Config
}

// Load opens the default config file. A missing file is not an error. A
// malformed file is backed up and replaced with defaults; the returned error
// explains what happened.
func Load() (*Store, error) {
	path, err := Path()
	if err != nil {
		return &Store{cfg: Defaults()}, err
	}
	return Open(path)
}

// Open opens a specific config path.
func Open(path string) (*Store, error) {
	s := &Store{path: path, cfg: Defaults()}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s.cfg); err != nil {
		backup := path + ".bak"
		_ = os.WriteFile(backup, b, 0o600)
		s.cfg = Defaults()
		return s, fmt.Errorf("config: invalid %s (backed up to %s): %w", path, backup, err)
	}
	s.cfg.normalize()
	return s, nil
}

func (c *Config) normalize() {
	if c.MaxImage < 0 {
		c.MaxImage = 0
	}
}

// Get returns a copy of the current settings.
func (s *Store) Get() Config {
	if s == nil {
		return Defaults()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// Update applies fn and saves the result. The caller's function must not call
// back into the store.
func (s *Store) Update(fn func(*Config)) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.cfg)
	s.cfg.normalize()
	return s.saveLocked()
}

// SetAdBlock persists the ad/tracker blocking preference.
func (s *Store) SetAdBlock(on bool) error {
	return s.Update(func(c *Config) { c.AdBlock = on })
}

// NoteDevice remembers the last device that was used.
func (s *Store) NoteDevice(udid, model string) error {
	return s.Update(func(c *Config) {
		c.LastDevice = udid
		c.LastModel = model
	})
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("config: create %s: %w", dir, err)
	}
	b, err := json.MarshalIndent(s.cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("config: encode: %w", err)
	}
	b = append(b, '\n')
	tmp, err := os.CreateTemp(dir, ".config-*.json")
	if err != nil {
		return fmt.Errorf("config: temp file: %w", err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return fmt.Errorf("config: write: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("config: close: %w", err)
	}
	if err := os.Rename(name, s.path); err != nil {
		// Windows does not always replace an existing destination atomically.
		_ = os.Remove(s.path)
		if retry := os.Rename(name, s.path); retry != nil {
			return fmt.Errorf("config: rename: %w", retry)
		}
	}
	return nil
}
