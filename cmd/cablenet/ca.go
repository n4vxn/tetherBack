package main

import (
	"cablenet/internal/proxy"
	"fmt"

	"github.com/spf13/cobra"
)

func cmdCA(cmd *cobra.Command, args []string) error {
	dir, _ := cmd.Flags().GetString("dir")
	caDir, _ := cmd.Flags().GetString("ca-dir")
	ca, err := proxy.LoadOrCreateCA(caDir)
	if err != nil {
		return err
	}
	paths, err := ca.Export(dir)
	if err != nil {
		return err
	}
	fmt.Println("CableNet CA exported:")
	for _, name := range []string{"cablenet-ca.crt", "cablenet-ca.pem", "cablenet.mobileconfig"} {
		fmt.Printf("  %s\n", paths[name])
	}
	fmt.Println("\nOn the iPod, open cablenet.mobileconfig in Safari and install the profile.")
	fmt.Println("For apt/Cydia HTTPS, copy cablenet-ca.crt to /etc/ssl/certs/ (the deb adds it to the bundle).")
	return nil
}
