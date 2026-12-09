// Package urlutil normalizes user-provided URLs for device actions.
package urlutil

import (
	"fmt"
	"net/url"
	"strings"
)

// Normalize accepts a bare host/path and adds https:// when no scheme is
// present. It rejects empty, whitespace-only, and host-less values.
func Normalize(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("empty URL")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("invalid URL: %w", err)
	}
	if u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid URL: missing scheme or host")
	}
	return u.String(), nil
}
