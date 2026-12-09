package installer

import (
	"context"
	"encoding/binary"
	"fmt"
	"tetherback/pkg/usbmux"

	"howett.net/plist"
)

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
