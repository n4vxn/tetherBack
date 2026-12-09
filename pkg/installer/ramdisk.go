package installer

import (
	"context"
	"os"
	"strings"
)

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
