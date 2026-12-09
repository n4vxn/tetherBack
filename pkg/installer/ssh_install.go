package installer

import (
	"cablenet/pkg/usbmux"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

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
