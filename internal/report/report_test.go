package report

import (
	"strings"
	"testing"

	"tetherback/internal/config"
)

func TestSanitize(t *testing.T) {
	in := "url https://example.com/private file:///Users/naveen/a user /Users/naveen/file " +
		"lookup ads.example.com win C:/Users/John Doe/file serial C39ABCDEFGHI " +
		"modern 00008101-001A2B3C4E5F6789 udid b68c763becbd390ec03484a6ded195d25e3f7c0c\x1b[31m"
	out := Sanitize(in)
	for _, bad := range []string{"https://", "file:///", "naveen", "ads.example.com", "John Doe", "C39ABCDEFGHI", "00008101-001A2B3C4E5F6789", "b68c763becbd390ec03484a6ded195d25e3f7c0c"} {
		if strings.Contains(out, bad) {
			t.Fatalf("sanitize left %q in %q", bad, out)
		}
	}
	for _, want := range []string{"<redacted-url>", "~", "C39ABC…FGHI", "000081…6789", "b68c76…7c0c"} {
		if !strings.Contains(out, want) {
			t.Fatalf("sanitized output missing %q: %q", want, out)
		}
	}
}

func TestBuild(t *testing.T) {
	out := Build(Input{
		Version: "1.0", GOOS: "darwin", GOARCH: "arm64",
		USBMux: "/var/run/usbmuxd", HostLogPath: "/Users/naveen/.tetherback/tetherback.log",
		Config: config.Defaults(), DeviceModel: "iPhone 4S",
		DeviceUDID: "b68c763becbd390ec03484a6ded195d25e3f7c0c",
		Checks:     []string{"[ ok ] usbmuxd"}, HostLog: []string{"connected https://secret.example"},
	})
	for _, want := range []string{"# TetherBack report", "## Host and build", "## Device", "## Doctor checks", "b68c76…7c0c", "~/.tetherback"} {
		if !strings.Contains(out, want) {
			t.Fatalf("report missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "secret.example") || strings.Contains(out, "naveen") {
		t.Fatalf("report leaked private data:\n%s", out)
	}
}
