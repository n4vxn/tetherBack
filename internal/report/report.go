// Package report renders a privacy-sanitized Markdown bug report.
package report

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/atotto/clipboard"

	"tetherback/internal/config"
)

type LogSection struct {
	Name  string
	Lines []string
}

type Input struct {
	Version       string
	GOOS          string
	GOARCH        string
	USBMux        string
	HostLogPath   string
	Config        config.Config
	DeviceModel   string
	DeviceUDID    string
	DeviceID      string
	Connection    string
	DeviceProfile string
	Checks        []string
	HostLog       []string
	DeviceLogs    []LogSection
}

var (
	urlRE      = regexp.MustCompile(`(?i)\b(?:https?|wss?|file)://[^\s)]+`)
	homeRE     = regexp.MustCompile(`(?i)(?:/Users/|/home/|[A-Z]:[\\/]+Users[\\/]+)[^\\/\r\n]+`)
	udidRE     = regexp.MustCompile(`\b[0-9a-fA-F]{40}\b`)
	modernUDID = regexp.MustCompile(`\b[0-9A-Fa-f]{8}-[0-9A-Fa-f]{16}\b`)
	serialRE   = regexp.MustCompile(`\b[A-Z0-9]{11,13}\b`)
	ansiRE     = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)
	hostRE     = regexp.MustCompile(`(?i)\b(?:lookup|host|hostname|endpoint)\s+([a-z0-9.-]+\.[a-z]{2,})`)
)

// MaskUDID shortens device identifiers: 40-hex UDIDs, modern hyphenated
// UDIDs, and Apple serials.
func MaskUDID(s string) string {
	mask := func(v string) string {
		if len(v) < 12 {
			return v
		}
		return v[:6] + "…" + v[len(v)-4:]
	}
	s = udidRE.ReplaceAllStringFunc(s, mask)
	s = modernUDID.ReplaceAllStringFunc(s, mask)
	return serialRE.ReplaceAllStringFunc(s, func(v string) string {
		digits := false
		for _, r := range v {
			if r >= '0' && r <= '9' {
				digits = true
				break
			}
		}
		if !digits {
			return v
		}
		return mask(v)
	})
}

// Sanitize removes visited URLs, local usernames, ANSI styling, and long
// serial numbers. It is safe to apply to logs before publishing.
func Sanitize(text string) string {
	text = ansiRE.ReplaceAllString(text, "")
	text = urlRE.ReplaceAllString(text, "<redacted-url>")
	text = homeRE.ReplaceAllString(text, "~")
	text = hostRE.ReplaceAllString(text, "<redacted-host>")
	text = MaskUDID(text)
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if len(line) > 800 {
			lines[i] = line[:800] + "…"
		}
	}
	return strings.Join(lines, "\n")
}

func boolWord(v bool) string {
	if v {
		return "on"
	}
	return "off"
}

func codeBlock(b *strings.Builder, lines []string) {
	b.WriteString("~~~text\n")
	if len(lines) == 0 {
		b.WriteString("(none)\n")
	} else {
		for _, line := range lines {
			b.WriteString(Sanitize(line))
			b.WriteByte('\n')
		}
	}
	b.WriteString("~~~\n")
}

// Build renders the complete report. The caller should already have collected
// device logs; missing sections are rendered explicitly instead of failing.
func Build(in Input) string {
	var b strings.Builder
	b.WriteString("# TetherBack report\n\n")
	fmt.Fprintf(&b, "Generated: %s\n\n", time.Now().Format(time.RFC3339))

	b.WriteString("## Host and build\n\n")
	fmt.Fprintf(&b, "- Version: `%s`\n", Sanitize(in.Version))
	fmt.Fprintf(&b, "- Platform: `%s/%s`\n", in.GOOS, in.GOARCH)
	fmt.Fprintf(&b, "- usbmuxd: `%s`\n", Sanitize(in.USBMux))
	fmt.Fprintf(&b, "- Host log: `%s`\n", Sanitize(in.HostLogPath))
	fmt.Fprintf(&b, "- Settings: adblock=%s rewrite=%s tls_proxy=%s max_image=%d\n",
		boolWord(in.Config.AdBlock), boolWord(in.Config.Rewrite),
		boolWord(in.Config.TLSProxy), in.Config.MaxImage)
	if in.Config.LastDevice != "" {
		fmt.Fprintf(&b, "- Last device: %s\n", Sanitize(in.Config.LastModel+" ("+MaskUDID(in.Config.LastDevice)+")"))
	}
	b.WriteString("\n## Device\n\n")
	if in.DeviceModel == "" && in.DeviceUDID == "" {
		b.WriteString("No device profile collected.\n")
	} else {
		fmt.Fprintf(&b, "- Model: %s\n", Sanitize(in.DeviceModel))
		fmt.Fprintf(&b, "- UDID: %s\n", Sanitize(MaskUDID(in.DeviceUDID)))
		fmt.Fprintf(&b, "- usbmux ID: %s\n", Sanitize(in.DeviceID))
		fmt.Fprintf(&b, "- Connection: %s\n", Sanitize(in.Connection))
		if in.DeviceProfile != "" {
			b.WriteString("\n")
			b.WriteString(Sanitize(in.DeviceProfile))
			if !strings.HasSuffix(in.DeviceProfile, "\n") {
				b.WriteByte('\n')
			}
		}
	}
	b.WriteString("\n## Doctor checks\n\n")
	codeBlock(&b, in.Checks)

	b.WriteString("\n## Host log (last 40 lines)\n\n")
	codeBlock(&b, in.HostLog)
	for _, section := range in.DeviceLogs {
		fmt.Fprintf(&b, "\n## %s (last 40 lines)\n\n", section.Name)
		codeBlock(&b, section.Lines)
	}
	b.WriteString("\n---\n\n")
	b.WriteString("Privacy: visited URLs are redacted, local usernames are masked, and device UDIDs are truncated. Review the report before posting it publicly.\n")
	return b.String()
}

// Save writes the report under ~/.tetherback/report.md (or TETHERBACK_REPORT).
func Save(text string) (string, error) {
	path := os.Getenv("TETHERBACK_REPORT")
	if path == "" {
		dir, err := config.Dir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(dir, "report.md")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	tmpf, err := os.CreateTemp(filepath.Dir(path), ".report-*.md")
	if err != nil {
		return "", err
	}
	tmp := tmpf.Name()
	defer func() { _ = os.Remove(tmp) }()
	if err := tmpf.Chmod(0o600); err != nil {
		tmpf.Close()
		return "", err
	}
	if _, err := tmpf.WriteString(text); err != nil {
		tmpf.Close()
		return "", err
	}
	if err := tmpf.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		// Windows does not always replace an existing destination.
		_ = os.Remove(path)
		if retry := os.Rename(tmp, path); retry != nil {
			// Keep a usable report even if the rename is not atomic.
			if werr := os.WriteFile(path, []byte(text), 0o600); werr != nil {
				return "", retry
			}
		}
	}
	return path, nil
}

// Copy puts the report on the host clipboard when a clipboard utility exists.
func Copy(text string) error {
	return clipboard.WriteAll(text)
}
