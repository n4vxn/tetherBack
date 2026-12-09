package installer

import (
	"context"
	"fmt"
	"strings"

	"tetherback/pkg/usbmux"
)

// DeviceReport is the read-only diagnostic bundle collected over USB SSH.
type DeviceReport struct {
	Target         TargetInfo
	DaemonStatus   string
	Proxy          string
	TetherbackdLog []string
	TweakLog       []string
}

// CollectDeviceReport reads the target profile and the tail of the device logs
// over USB SSH. The caller should apply a deadline to ctx.
func CollectDeviceReport(ctx context.Context, mux *usbmux.Client, udid, password string) (DeviceReport, error) {
	if mux == nil {
		mux = usbmux.New()
	}
	dev, err := mux.Find(udid, false)
	if err != nil {
		return DeviceReport{}, err
	}
	opts := Options{Password: password}
	if opts.Password == "" {
		// The jailbreak default is the common case. Try it before spending the
		// SSH timeout on an empty key-only attempt.
		opts.Password = "alpine"
	}
	target, err := dialSSH(ctx, mux, dev.ID, opts)
	if err != nil && password == "" {
		opts.Password = ""
		target, err = dialSSH(ctx, mux, dev.ID, opts)
	}
	if err != nil {
		return DeviceReport{}, fmt.Errorf("USB SSH unavailable: %w", err)
	}
	defer target.Close()

	info, _ := readTargetInfo(ctx, target)
	out := DeviceReport{
		Target:       info,
		DaemonStatus: strings.TrimSpace(mustRun(ctx, target, "launchctl list | grep -i tetherback")),
		Proxy:        strings.TrimSpace(mustRun(ctx, target, "scutil --proxy")),
	}
	out.TetherbackdLog = lastLines(mustRun(ctx, target, "cat /var/mobile/Media/TetherBack/tetherbackd.log"), 40)
	out.TweakLog = lastLines(mustRun(ctx, target, "cat /var/mobile/Media/TetherBack/tweak.log"), 40)
	return out, nil
}

func lastLines(s string, n int) []string {
	s = strings.TrimRight(s, "\r\n")
	if s == "" {
		return nil
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}
