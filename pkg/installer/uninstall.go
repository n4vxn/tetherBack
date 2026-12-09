package installer

import (
	"context"
	"fmt"
	"strings"
)

// Uninstall removes the package over USB SSH. It is intentionally conservative:
// the package's prerm restores configd state before dpkg removes the files.
func Uninstall(ctx context.Context, opts Options) error {
	mux := usbmuxClient()
	dev, err := mux.Find(opts.UDID, false)
	if err != nil {
		return err
	}
	t, err := dialSSH(ctx, mux, dev.ID, opts)
	if err != nil {
		return fmt.Errorf("uninstall requires USB SSH: %w", err)
	}
	defer t.Close()
	out, err := t.run(ctx, "dpkg -r com.n4vxn.tetherback")
	if err != nil {
		return fmt.Errorf("dpkg -r failed: %s", strings.TrimSpace(out))
	}
	_, _ = t.run(ctx, "killall SpringBoard 2>/dev/null")
	return nil
}
