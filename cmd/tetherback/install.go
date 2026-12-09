package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"tetherback/pkg/installer"
	"time"

	"github.com/spf13/cobra"
)

func cmdInstall(cmd *cobra.Command, args []string) error {
	udid := common.selector()
	tier, _ := cmd.Flags().GetString("tier")
	password, _ := cmd.Flags().GetString("ssh-password")
	debPath, _ := cmd.Flags().GetString("deb")
	yes, _ := cmd.Flags().GetBool("yes")
	skipPreflight, _ := cmd.Flags().GetBool("skip-preflight")
	var deb []byte
	name := "com.n4vxn.tetherback_1.0_iphoneos-arm.deb"
	if debPath != "" {
		var err error
		deb, err = os.ReadFile(debPath)
		if err != nil {
			return err
		}
		name = filepath.Base(debPath)
	} else {
		deb, name = installer.EmbeddedDeb()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if hostLog != nil {
		hostLog.Printf("install: tier=%s", tier)
	}
	res, err := installer.Install(ctx, installer.Options{
		UDID:          udid,
		Password:      password,
		Tier:          tier,
		Deb:           deb,
		DebName:       name,
		Yes:           yes,
		SkipPreflight: skipPreflight,
		Logf: func(format string, a ...any) {
			fmt.Printf(format+"\n", a...)
			if hostLog != nil {
				hostLog.Printf(format, a...)
			}
		},
	})
	if err != nil {
		return err
	}
	if settings != nil && res.Device.UDID != "" {
		_ = settings.NoteDevice(res.Device.UDID, res.Device.Model())
	}
	fmt.Printf("installed via %s (%s) on %s\n", res.Tier, res.Mode, res.Device.UDID)
	if hostLog != nil {
		hostLog.Printf("installed via %s (%s) on %s", res.Tier, res.Mode, res.Device.UDID)
	}
	return nil
}
