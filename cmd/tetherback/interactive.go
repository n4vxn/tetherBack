package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"tetherback/internal/adblock"
	"tetherback/internal/app"
	"tetherback/internal/proxy"
	"tetherback/internal/tui"
	"tetherback/internal/ui"
	"tetherback/pkg/installer"
	"tetherback/pkg/usbmux"

	"github.com/charmbracelet/huh"
)

func cmdInteractive() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	mux := usbmux.New()
	devices, err := ui.WaitDevice(ctx, mux)
	if err != nil {
		return nil
	}
	dev, err := huhPickDevice(devices)
	if err != nil {
		return err
	}
	fmt.Printf("Found %s (%s)\n", dev.Model(), dev.UDID)

	if !daemonReachable(mux, dev) {
		fmt.Printf("TetherBack isn't installed on \"%s\" yet.\n", dev.Model())
		if !huhConfirm("Install TetherBack onto "+dev.Model()+" over USB?", true) {
			return nil
		}
		deb, name := installer.EmbeddedDeb()
		fmt.Println("Installing over USB (SSH / AFC2)...")
		_, err := installer.Install(ctx, installer.Options{
			UDID:    dev.UDID,
			Tier:    "auto",
			Deb:     deb,
			DebName: name,
			Yes:     true,
			Logf: func(format string, a ...any) {
				fmt.Printf("  "+format+"\n", a...)
			},
			PromptPassword: func() (string, error) { return huhPassword("device root SSH password") },
		})
		if err != nil {
			return fmt.Errorf("install failed: %w", err)
		}
		if err := waitDaemon(ctx, mux, dev, 60*time.Second); err != nil {
			return err
		}
	}

	ca, err := proxy.LoadOrCreateCA("")
	if err != nil {
		return err
	}
	if paths, err := ca.Export(ca.Dir()); err == nil {
		fmt.Printf("TLS CA: %s\n", paths["tetherback-ca.crt"])
		fmt.Println("Install once on the device (Safari): http://tetherback.test/ca.mobileconfig")
	}

	a := app.New(app.Options{
		UDID:      dev.UDID,
		TLSProxy:  true,
		Rewrite:   true,
		MaxImage:  1600,
		CA:        ca,
		Blocklist: adblock.Domains(),
	})
	go func() {
		if err := a.Run(ctx); err != nil {
			// Dashboard errors are non-fatal; it will show reconnecting state.
		}
	}()

	return tui.Run(ctx, tui.Options{
		App:    a,
		Mux:    mux,
		Device: dev,
		CAURL:  "http://tetherback.test/ca.mobileconfig",
	})
}

func daemonReachable(mux *usbmux.Client, dev usbmux.Device) bool {
	conn, err := mux.Connect(dev.ID, 8080)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func waitDaemon(ctx context.Context, mux *usbmux.Client, dev usbmux.Device, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if daemonReachable(mux, dev) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return fmt.Errorf("tetherbackd did not become reachable on port 8080")
}

func huhConfirm(title string, def bool) bool {
	v := def
	_ = huh.NewForm(huh.NewGroup(
		huh.NewConfirm().
			Title(title).
			Affirmative("Yes").
			Negative("No").
			Value(&v).
			Inline(true),
	)).Run()
	return v
}

func huhPassword(title string) (string, error) {
	var value string
	err := huh.NewForm(huh.NewGroup(
		huh.NewInput().
			Title(title).
			Password(true).
			Value(&value).
			Inline(true),
	)).Run()
	return value, err
}

func huhPickDevice(devs []usbmux.Device) (usbmux.Device, error) {
	if len(devs) == 1 {
		return devs[0], nil
	}
	selected := 0
	var opts []huh.Option[int]
	for i, d := range devs {
		opts = append(opts, huh.NewOption(fmt.Sprintf("[%d] %-18s %s", i+1, d.Model(), d.UDID), i))
	}
	err := huh.NewForm(huh.NewGroup(
		huh.NewSelect[int]().
			Title("Select USB device").
			Options(opts...).
			Value(&selected).
			Inline(true),
	)).Run()
	if err != nil {
		return usbmux.Device{}, err
	}
	if selected < 0 || selected >= len(devs) {
		return usbmux.Device{}, fmt.Errorf("invalid device selection")
	}
	return devs[selected], nil
}
