package main

import (
	"cablenet/internal/proxy"
	"flag"
	"fmt"
)

func cmdCA(args []string) error {
	if len(args) > 0 && args[0] == "export" {
		args = args[1:]
	}
	fs := flag.NewFlagSet("ca export", flag.ContinueOnError)
	dir := fs.String("dir", "cablenet-ca", "output directory")
	caDir := fs.String("ca-dir", "", "local CA directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ca, err := proxy.LoadOrCreateCA(*caDir)
	if err != nil {
		return err
	}
	paths, err := ca.Export(*dir)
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
