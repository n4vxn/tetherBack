package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"tetherback/internal/adblock"
	"tetherback/internal/app"
	"tetherback/internal/config"
	"tetherback/internal/history"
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

	cfgStore := settings
	cfg := cfgStore.Get()
	mux := common.client()
	devices, err := ui.WaitDevice(ctx, mux, func(format string, a ...any) {
		if hostLog != nil {
			hostLog.Printf(format, a...)
		}
	})
	if err != nil {
		return nil
	}
	dev, err := huhPickDevice(devices, cfg.LastDevice)
	if err != nil {
		return err
	}
	fmt.Printf("Found %s (%s)\n", dev.Model(), dev.UDID)
	if hostLog != nil {
		hostLog.Printf("selected device: %s (%s)", dev.UDID, dev.Model())
	}
	if err := cfgStore.NoteDevice(dev.UDID, dev.Model()); err != nil {
		fmt.Fprintf(os.Stderr, "warning: %v\n", err)
	}

	if !daemonReachable(mux, dev) {
		if hostLog != nil {
			hostLog.Printf("daemon not reachable on port %d", common.httpPort)
		}
		fmt.Printf("TetherBack isn't installed on \"%s\" yet.\n", dev.Model())
		if !huhConfirm("Install TetherBack onto "+dev.Model()+" over USB?", true) {
			return nil
		}
		deb, name := installer.EmbeddedDeb()
		fmt.Println("Installing over USB (SSH)...")
		_, err := installer.Install(ctx, installer.Options{
			UDID:    dev.UDID,
			Tier:    "auto",
			Deb:     deb,
			DebName: name,
			Yes:     true,
			Logf: func(format string, a ...any) {
				fmt.Printf("  "+format+"\n", a...)
				if hostLog != nil {
					hostLog.Printf(format, a...)
				}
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
		fmt.Println("Install once in Safari on the device: http://tetherback.test/ca.mobileconfig")
	}

	if err := cfgStore.Update(func(c *config.Config) { c.TLSProxy = true }); err != nil {
		fmt.Fprintf(os.Stderr, "warning: %v\n", err)
	}
	hist, herr := history.Load()
	if herr != nil {
		fmt.Fprintf(os.Stderr, "warning: %v\n", herr)
	}

	a := app.New(app.Options{
		UDID:      dev.UDID,
		Mux:       mux,
		Port:      common.port,
		TLSProxy:  true,
		Rewrite:   cfg.Rewrite,
		MaxImage:  cfg.MaxImage,
		CA:        ca,
		Blocklist: adblock.Domains(),
		Blocking:  cfg.AdBlock,
		History:   hist,
		Logf: func(format string, a ...any) {
			if hostLog != nil {
				hostLog.Printf(format, a...)
			}
		},
	})
	runCtx, cancelRun := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := a.Run(runCtx); err != nil {
			// Dashboard errors are non-fatal; it shows the reconnecting state.
		}
	}()

	err = tui.Run(runCtx, tui.Options{
		App:      a,
		Mux:      mux,
		Device:   dev,
		CAURL:    "http://tetherback.test/ca.mobileconfig",
		Config:   cfgStore,
		History:  hist,
		HTTPPort: common.httpPort,
		Report: func(ctx context.Context, target usbmux.Device, password string, checks []string) (string, error) {
			return buildReportText(ctx, &common, deviceViewFrom(target), checks, password)
		},
		Logf: func(format string, a ...any) {
			if hostLog != nil {
				hostLog.Printf(format, a...)
			}
		},
	})
	cancelRun()
	a.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
	return err
}

func daemonReachable(mux *usbmux.Client, dev usbmux.Device) bool {
	conn, err := mux.Connect(dev.ID, uint16(common.httpPort))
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
	if hostLog != nil {
		hostLog.Printf("daemon: did not become reachable on port %d", common.httpPort)
	}
	return fmt.Errorf("tetherbackd did not become reachable on port %d", common.httpPort)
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

func huhPickDevice(devs []usbmux.Device, preferUDID string) (usbmux.Device, error) {
	if len(devs) == 1 {
		return devs[0], nil
	}
	selected := 0
	var opts []huh.Option[int]
	for i, d := range devs {
		if preferUDID != "" && strings.EqualFold(d.UDID, preferUDID) {
			selected = i
		}
		label := fmt.Sprintf("[%d] %-18s %s", i+1, d.Model(), d.UDID)
		if preferUDID != "" && strings.EqualFold(d.UDID, preferUDID) {
			label += "  (last used)"
		}
		opts = append(opts, huh.NewOption(label, i))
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
