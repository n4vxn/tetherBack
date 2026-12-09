package tui

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tetherback/internal/app"
	"tetherback/internal/config"
	"tetherback/internal/history"
)

func TestViewRendersTabsAndCards(t *testing.T) {
	a := app.New(app.Options{})
	m := New(Options{App: a, CAURL: "http://tetherback.test/ca.mobileconfig"})
	m.width, m.height = 100, 30
	m.viewport.Width, m.viewport.Height = 98, 20
	out := m.View()
	for _, want := range []string{"TETHERBACK", "Main", "Doctor", "Traffic", "Devices", "History", "USB & PORTS"} {
		if !strings.Contains(out, want) {
			t.Fatalf("view missing %q:\n%s", want, out)
		}
	}
}

func TestRateFormatting(t *testing.T) {
	if got := rate(512); got != "512 B" {
		t.Fatalf("rate(512) = %q", got)
	}
	if got := rate(2048); got != "2 KB" {
		t.Fatalf("rate(2048) = %q", got)
	}
}

func TestAdBlockTogglePersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	store, err := config.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	a := app.New(app.Options{
		Blocklist: map[string]struct{}{"ads.example": {}},
		Blocking:  true,
	})
	m := New(Options{App: a, Config: store, HTTPPort: 8080})
	if items := m.mainItems(); len(items) == 0 || !strings.Contains(items[0].label, "ON") {
		t.Fatalf("unexpected initial item: %+v", items)
	}
	m.mainItems()[0].act(&m)
	if a.Proxy().Blocking() {
		t.Fatal("proxy blocking still enabled")
	}
	if store.Get().AdBlock {
		t.Fatal("adblock preference not persisted")
	}
}

func TestImageCycling(t *testing.T) {
	if got := nextImageDim(1600); got != 1024 {
		t.Fatalf("nextImageDim(1600) = %d", got)
	}
	if got := nextImageDim(0); got != 1600 {
		t.Fatalf("nextImageDim(0) = %d", got)
	}
	if imageLabel(0) != "OFF" || imageLabel(800) != "800 px" {
		t.Fatal("unexpected image labels")
	}
}

func TestHistoryView(t *testing.T) {
	s, err := history.Open(filepath.Join(t.TempDir(), "history.json"))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 9, 12, 0, 0, 0, time.Local)
	if err := s.Add(history.Entry{
		Started: start, Ended: start.Add(90 * time.Second), Device: "iPod touch 1G",
		BytesDown: 2048, BytesUp: 512, Blocked: 3,
	}); err != nil {
		t.Fatal(err)
	}
	m := New(Options{App: app.New(app.Options{}), History: s, HTTPPort: 8080})
	m.tab = 4
	m.history = s.Entries()
	m.refreshViewport()
	out := m.viewport.View()
	for _, want := range []string{"STARTED", "iPod touch 1G", "01:30", "2 KB", "512 B"} {
		if !strings.Contains(out, want) {
			t.Fatalf("history view missing %q:\n%s", want, out)
		}
	}
}

func TestFormatHelpers(t *testing.T) {
	if got := formatDuration(3661 * time.Second); got != "01:01:01" {
		t.Fatalf("formatDuration = %q", got)
	}
	if got := formatSize(3 * 1024 * 1024); got != "3.0 MB" {
		t.Fatalf("formatSize = %q", got)
	}
}
