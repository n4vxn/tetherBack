package hostlog

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestTailAndCap(t *testing.T) {
	l, err := Open(filepath.Join(t.TempDir(), "host.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for i := 0; i < 20; i++ {
		l.Printf("line %d", i)
	}
	tail := l.Tail(3)
	if len(tail) != 3 || !strings.Contains(tail[2], "line 19") {
		t.Fatalf("tail = %v", tail)
	}
	big := strings.Repeat("x", 1024)
	for i := 0; i < 400; i++ {
		l.Printf("%s", big)
	}
	st, err := l.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if st > MaxBytes {
		t.Fatalf("log size = %d, cap = %d", st, MaxBytes)
	}
}

// Stat is a test helper for the capped file.
func (l *Logger) Stat() (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return 0, nil
	}
	st, err := l.f.Stat()
	if err != nil {
		return 0, err
	}
	return st.Size(), nil
}
