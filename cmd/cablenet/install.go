package main

import (
	"cablenet/pkg/installer"
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

func cmdInstall(args []string) error {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	udid := fs.String("udid", "", "device UDID")
	device := fs.String("device", "", "alias for --udid")
	tier := fs.String("tier", "auto", "install tier: auto, ssh, ramdisk")
	password := fs.String("ssh-password", "", "root SSH password (default: try keys, then alpine, then prompt)")
	debPath := fs.String("deb", "", "local .deb (default: embedded/build artifact)")
	yes := fs.Bool("yes", false, "non-interactive")
	reboot := fs.Bool("reboot", false, "allow reboot if a tier requires it")
	skipPreflight := fs.Bool("skip-preflight", false, "skip lockdownd compatibility check")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var deb []byte
	name := "com.n4vxn.cablenet_1.0_iphoneos-arm.deb"
	if *debPath != "" {
		var err error
		deb, err = os.ReadFile(*debPath)
		if err != nil {
			return err
		}
		name = filepath.Base(*debPath)
	} else {
		deb, name = installer.EmbeddedDeb()
	}
	if *udid == "" {
		*udid = *device
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	res, err := installer.Install(ctx, installer.Options{
		UDID:          *udid,
		Password:      *password,
		Tier:          *tier,
		Deb:           deb,
		DebName:       name,
		Yes:           *yes,
		Reboot:        *reboot,
		SkipPreflight: *skipPreflight,
		Logf: func(format string, a ...any) {
			fmt.Printf(format+"\n", a...)
		},
	})
	if err != nil {
		return err
	}
	fmt.Printf("installed via %s (%s) on %s\n", res.Tier, res.Mode, res.Device.UDID)
	return nil
}
