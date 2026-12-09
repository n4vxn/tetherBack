package tui

import (
	"strings"
	"testing"

	"cablenet/internal/app"
)

func TestViewRendersTabsAndCards(t *testing.T) {
	a := app.New(app.Options{})
	m := New(Options{App: a, CAURL: "http://cablenet.test/ca.mobileconfig"})
	m.width, m.height = 100, 30
	m.viewport.Width, m.viewport.Height = 98, 20
	out := m.View()
	for _, want := range []string{"CABLENET", "Overview", "Doctor", "Traffic", "Tools", "Devices", "USB & PORTS"} {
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
