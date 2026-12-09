// Package hostlog writes capped host-side diagnostics and exposes the tail for
// bug reports.
package hostlog

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"tetherback/internal/config"
)

// MaxBytes is the soft cap for the host log.
const MaxBytes int64 = 256 << 10

// Logger is a concurrency-safe, size-capped append-only log.
type Logger struct {
	mu   sync.Mutex
	path string
	f    *os.File
}

// DefaultPath returns ~/.tetherback/tetherback.log, or TETHERBACK_LOG.
func DefaultPath() (string, error) {
	if p := os.Getenv("TETHERBACK_LOG"); p != "" {
		return p, nil
	}
	dir, err := config.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "tetherback.log"), nil
}

// OpenDefault opens the default host log.
func OpenDefault() (*Logger, error) {
	path, err := DefaultPath()
	if err != nil {
		return nil, err
	}
	return Open(path)
}

// Open opens path, creating the parent directory and file if needed.
func Open(path string) (*Logger, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	_ = f.Chmod(0o600)
	l := &Logger{path: path, f: f}
	return l, nil
}

// Path returns the log path.
func (l *Logger) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// Printf appends one timestamped line and trims the file after writes that
// cross the cap.
func (l *Logger) Printf(format string, args ...any) {
	if l == nil {
		return
	}
	msg := fmt.Sprintf(format, args...)
	msg = strings.TrimRight(msg, "\n")
	line := time.Now().Format("2006-01-02 15:04:05") + " " + msg + "\n"
	l.mu.Lock()
	if l.f != nil {
		_, _ = l.f.WriteString(line)
		l.trimLocked()
	}
	l.mu.Unlock()
}

func (l *Logger) trimLocked() {
	st, err := l.f.Stat()
	if err != nil || st.Size() <= MaxBytes {
		return
	}
	keep := MaxBytes / 2
	buf := make([]byte, keep)
	if _, err := l.f.ReadAt(buf, st.Size()-keep); err != nil {
		return
	}
	tmpf, err := os.CreateTemp(filepath.Dir(l.path), ".tetherback-log-*")
	if err != nil {
		return
	}
	tmp := tmpf.Name()
	defer func() { _ = os.Remove(tmp) }()
	_ = tmpf.Chmod(0o600)
	if _, err := tmpf.Write(buf); err != nil {
		tmpf.Close()
		return
	}
	if err := tmpf.Close(); err != nil {
		return
	}
	_ = l.f.Close()
	l.f = nil
	if err := os.Rename(tmp, l.path); err != nil {
		// Windows does not always replace an existing destination. If the
		// fallback also fails, keep the tail content so logging stays usable.
		_ = os.Remove(l.path)
		if retry := os.Rename(tmp, l.path); retry != nil {
			_ = os.WriteFile(l.path, buf, 0o600)
		}
	}
	l.f, _ = os.OpenFile(l.path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
}

// Tail returns the last n non-empty lines, oldest first.
func (l *Logger) Tail(n int) []string {
	if l == nil || n <= 0 {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	b, err := os.ReadFile(l.path)
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimRight(string(b), "\r\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// Close closes the log file.
func (l *Logger) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}
