package installer

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"howett.net/plist"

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

func installViaSSH(ctx context.Context, mux *usbmux.Client, dev usbmux.Device, opts Options) (Result, error) {
	res := Result{Device: dev}
	var target *sshTarget
	var err error
	if opts.Password != "" {
		target, err = dialSSH(ctx, mux, dev.ID, opts)
	} else {
		// Keys/agent first.
		target, err = dialSSH(ctx, mux, dev.ID, opts)
		if err != nil {
			// Try the default jailbreak password once.
			pwOpts := opts
			pwOpts.Password = "alpine"
			target, err = dialSSH(ctx, mux, dev.ID, pwOpts)
		}
		if err != nil {
			// Finally prompt, but only when a terminal is available.
			pw, perr := promptPassword(opts)
			if perr != nil {
				return res, fmt.Errorf("%w: %v", ErrAuth, perr)
			}
			pwOpts := opts
			pwOpts.Password = pw
			target, err = dialSSH(ctx, mux, dev.ID, pwOpts)
		}
	}
	if err != nil {
		return res, err
	}
	defer target.Close()

	hasDPKG, _ := target.run(ctx, "command -v dpkg")
	if strings.TrimSpace(hasDPKG) != "" {
		if err := installLive(ctx, target, opts); err != nil {
			return res, err
		}
		res.Tier, res.Mode = "ssh", "live"
		return res, nil
	}
	hasMnt, _ := target.run(ctx, "test -d /mnt1/System/Library && echo yes")
	if strings.TrimSpace(hasMnt) == "yes" {
		if err := installRamdisk(ctx, target, opts); err != nil {
			return res, err
		}
		res.Tier, res.Mode = "ssh", "ramdisk"
		return res, nil
	}
	return res, errors.New("USB SSH works but the device has neither dpkg nor /mnt1; boot an SSH Ramdisk or install OpenSSH/dpkg")
}

func installLive(ctx context.Context, t *sshTarget, opts Options) error {
	freeKB, err := rootFreeKB(ctx, t)
	if err != nil {
		opts.logf("warning: could not read free space: %v", err)
	} else if need := int64(len(opts.Deb)/1024) + 2048; freeKB < need {
		return fmt.Errorf("/ is too full: %d KB free, need at least %d KB", freeKB, need)
	}
	remote := "/tmp/" + opts.DebName
	defer func() {
		_, _ = t.run(ctx, "rm -f "+shellQuote(remote))
	}()
	opts.logf("uploading %s to %s", opts.DebName, remote)
	if err := t.upload(ctx, remote, opts.Deb, 0644); err != nil {
		return err
	}
	opts.logf("running dpkg -i")
	out, err := t.run(ctx, "dpkg -i "+shellQuote(remote))
	if err != nil {
		return fmt.Errorf("dpkg failed: %s", strings.TrimSpace(out))
	}
	// The postinst loads the daemon; run it again for upgrades where an older
	// launchd job may already exist.
	_, _ = t.run(ctx, "launchctl unload -w /Library/LaunchDaemons/com.n4vxn.cablenetd.plist 2>/dev/null")
	_, _ = t.run(ctx, "launchctl load -w /Library/LaunchDaemons/com.n4vxn.cablenetd.plist 2>/dev/null")
	return nil
}

func rootFreeKB(ctx context.Context, t *sshTarget) (int64, error) {
	out, err := t.run(ctx, "df -k /")
	if err != nil {
		return 0, err
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 2 {
		return 0, fmt.Errorf("unexpected df output")
	}
	fields := strings.Fields(lines[len(lines)-1])
	if len(fields) < 4 {
		return 0, fmt.Errorf("unexpected df fields")
	}
	return strconv.ParseInt(fields[3], 10, 64)
}

func installRamdisk(ctx context.Context, t *sshTarget, opts Options) error {
	_, _ = t.run(ctx, "mount -uw /mnt1 2>/dev/null || mount -o rw,remount /mnt1 2>/dev/null")
	entries, err := walkDebData(opts.Deb)
	if err != nil {
		return err
	}
	base := "/mnt1/"
	for _, e := range entries {
		dst := base + e.Name
		parent := dst[:strings.LastIndex(dst, "/")]
		if parent != "" {
			if err := t.mkdirAll(ctx, parent); err != nil {
				return err
			}
		}
		switch e.Typeflag {
		case 0x35: // tar.TypeDir
			if err := t.mkdirAll(ctx, dst); err != nil {
				return err
			}
		case 0x32: // tar.TypeSymlink
			if _, err := t.runOK(ctx, "ln -sf "+shellQuote(e.Linkname)+" "+shellQuote(dst)); err != nil {
				return err
			}
		case 0x30, 0x00: // regular
			if err := t.upload(ctx, dst, e.Data, 0); err != nil {
				return err
			}
		}
		if e.Typeflag == 0x30 || e.Typeflag == 0x00 || e.Typeflag == 0x35 {
			if e.Mode != 0 {
				_ = t.chmod(ctx, dst, fileMode(e.Mode))
			}
			_ = t.chown(ctx, dst, "root:wheel")
		}
	}
	// postinst does not run in ramdisk mode; set the security-sensitive modes.
	_ = t.chmod(ctx, "/mnt1/usr/bin/cablenetd", 0755)
	_ = t.chmod(ctx, "/mnt1/Library/LaunchDaemons/com.n4vxn.cablenetd.plist", 0644)
	_ = t.chmod(ctx, "/mnt1/Library/MobileSubstrate/DynamicLibraries/CableNet.dylib", 0755)
	_ = t.chmod(ctx, "/mnt1/Library/MobileSubstrate/DynamicLibraries/CableNet.plist", 0644)
	return nil
}

func fileMode(mode int64) os.FileMode {
	return os.FileMode(mode & 0o7777)
}

func installViaAFC2(ctx context.Context, mux *usbmux.Client, dev usbmux.Device, opts Options) (Result, error) {
	res := Result{Device: dev, Tier: "afc2", Mode: "autoinstall", RebootRequired: true}
	afc, err := OpenAFCSession(mux, dev.ID, dev.UDID)
	if err != nil {
		return res, fmt.Errorf("afc2: %w", err)
	}
	defer afc.Close()
	dir := "/var/root/Media/Cydia/AutoInstall"
	if err := afc.MkdirAll(dir); err != nil {
		return res, fmt.Errorf("afc2: mkdir %s: %w", dir, err)
	}
	dest := dir + "/" + opts.DebName
	opts.logf("uploading %s over AFC2 to %s", opts.DebName, dest)
	if err := afc.WriteFile(dest, opts.Deb); err != nil {
		return res, fmt.Errorf("afc2: write %s: %w", dest, err)
	}
	opts.logf("package written to %s over AFC2", dest)
	if opts.Reboot && opts.Yes {
		if err := triggerRestart(mux, dev.ID, dev.UDID); err != nil {
			opts.logf("reboot trigger failed: %v", err)
		}
	}
	return res, nil
}

func triggerRestart(mux *usbmux.Client, devID uint32, udid string) error {
	conn, err := startService(mux, devID, udid, "com.apple.mobile.diagnostics_relay")
	if err != nil {
		return err
	}
	defer conn.Close()
	data, err := plist.Marshal(map[string]any{
		"Request":           "Restart",
		"WaitForDisconnect": true,
	}, plist.XMLFormat)
	if err != nil {
		return err
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(data)))
	if _, err := conn.Write(hdr[:]); err != nil {
		return err
	}
	_, err = conn.Write(data)
	return err
}
