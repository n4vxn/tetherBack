package installer

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"tetherback/pkg/usbmux"
)

// Options configures a USB-only installation.
type Options struct {
	UDID           string
	Password       string
	Tier           string // auto, ssh
	Deb            []byte
	DebName        string
	Yes            bool
	SkipPreflight  bool
	Logf           func(string, ...any)
	PromptPassword func() (string, error)
}

// Result reports how the package was installed.
type Result struct {
	Tier   string
	Mode   string
	Device usbmux.Device
	Info   TargetInfo
}

func (o *Options) logf(format string, args ...any) {
	if o.Logf != nil {
		o.Logf(format, args...)
	}
}

// Install bootstraps the embedded .deb over USB only.
func usbmuxClient() *usbmux.Client { return usbmux.New() }

func Install(ctx context.Context, opts Options) (Result, error) {
	if len(opts.Deb) == 0 {
		return Result{}, errors.New("no .deb payload")
	}
	if opts.DebName == "" {
		opts.DebName = "tetherback.deb"
	}
	mux := usbmux.New()
	dev, err := mux.Find(opts.UDID, false)
	if err != nil {
		return Result{}, err
	}
	if !dev.IsUSB() {
		return Result{}, fmt.Errorf("device %s is connected over %s, not USB", dev.UDID, dev.Connection)
	}
	res := Result{Device: dev}
	switch strings.ToLower(opts.Tier) {
	case "", "auto", "ssh":
		return installViaSSH(ctx, mux, dev, opts)
	case "afc2":
		return res, errors.New("AFC2 install is not supported: iOS 3-6 lockdownd requires legacy TLS renegotiation, which the Go host cannot perform; use USB SSH")
	default:
		return res, fmt.Errorf("unsupported install tier %q", opts.Tier)
	}
}
