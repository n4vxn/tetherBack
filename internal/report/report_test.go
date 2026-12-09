package report

import (
	"strings"
	"testing"

	"tetherback/internal/config"
)

func TestSanitize(t *testing.T) {
	in := "url https://example.com/private user /Users/naveen/file udid b68c763becbd390ec03484a6ded195d25e3f7c0c\x1b[31m"
	out := Sanitize(in)
	for _, bad := range []string{"https://", "naveen", "b68c763becbd390ec03484a6ded195d25e3f7c0c"} {
		if strings.Contains(out, bad) {
			t.Fatalf("sanitize left %q in %q", bad, out)
		}
	}
	if !strings.Contains(out, "b68c76…7c0c") || !strings.Contains(out, "<redacted-url>") {
		t.Fatalf("unexpected sanitized output: %q", out)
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
