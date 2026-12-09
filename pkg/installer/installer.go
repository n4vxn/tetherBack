package installer

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"cablenet/pkg/usbmux"
)

// Options configures a USB-only installation.
type Options struct {
	UDID           string
	Password       string
	Tier           string // auto, ssh, ramdisk, afc2
	Deb            []byte
	DebName        string
	Yes            bool
	Reboot         bool
	SkipPreflight  bool
	Logf           func(string, ...any)
	PromptPassword func() (string, error)
}

// Result reports how the package was installed.
type Result struct {
	Tier           string
	Mode           string
	RebootRequired bool
	Device         usbmux.Device
	Info           LockdownInfo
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
		opts.DebName = "cablenet.deb"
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
	if !opts.SkipPreflight {
		info, err := ReadLockdownInfo(mux, dev)
		if err != nil {
			opts.logf("warning: lockdownd pre-flight unavailable (%v); continuing over USB SSH", err)
		} else {
			res.Info = info
			if err := info.ValidateTarget(); err != nil {
				return res, err
			}
			opts.logf("target: %s %s (%s)", info.ProductType, info.ProductVersion, info.CPUArchitecture)
		}
	}

	switch strings.ToLower(opts.Tier) {
	case "", "auto", "ssh":
		sshRes, err := installViaSSH(ctx, mux, dev, opts)
		if err == nil {
			return sshRes, nil
		}
		if opts.Tier == "ssh" {
			return res, err
		}
		opts.logf("USB SSH unavailable: %v", err)
		afcRes, afcErr := installViaAFC2(ctx, mux, dev, opts)
		if afcErr == nil {
			return afcRes, nil
		}
		return res, fmt.Errorf("USB SSH failed (%v) and AFC2 install failed (%v)", err, afcErr)
	case "afc2":
		return installViaAFC2(ctx, mux, dev, opts)
	case "ramdisk":
		t, err := dialSSH(ctx, mux, dev.ID, opts)
		if err != nil {
			return res, err
		}
		defer t.Close()
		if err := installRamdisk(ctx, t, opts); err != nil {
			return res, err
		}
		res.Tier, res.Mode = "ssh", "ramdisk"
		return res, nil
	default:
		return res, fmt.Errorf("unsupported install tier %q", opts.Tier)
	}
}
