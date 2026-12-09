package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"cablenet/internal/adblock"
	"cablenet/internal/app"
	"cablenet/internal/proxy"
	"cablenet/internal/ui"
	"cablenet/pkg/installer"
	"cablenet/pkg/usbmux"
	"github.com/charmbracelet/huh"
)

func cmdInteractive() error {
	ctx, stop := signalContext()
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
		fmt.Printf("CableNet isn't installed on \"%s\" yet.\n", dev.Model())
		if !huhConfirm("Install CableNet onto "+dev.Model()+" over USB?", true) {
			return nil
		}
		deb, name := installer.EmbeddedDeb()
		fmt.Println("Installing over USB (SSH / AFC2 / ramdisk)...")
		_, err := installer.Install(ctx, installer.Options{
			UDID:    dev.UDID,
			Tier:    "auto",
			Deb:     deb,
			DebName: name,
			Yes:     true,
			Logf: func(format string, a ...any) {
				fmt.Printf("  "+format+"\n", a...)
			},
			PromptPassword: func() (string, error) { return huhPassword("iPod root SSH password") },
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
		fmt.Printf("TLS CA: %s\n", paths["cablenet-ca.crt"])
		fmt.Println("Install once on the iPod (Safari): http://cablenet.test/ca.mobileconfig")
	}

	renderer := &ui.Renderer{}
	a := app.New(app.Options{
		UDID:      dev.UDID,
		TLSProxy:  true,
		Rewrite:   true,
		MaxImage:  1600,
		CA:        ca,
		Blocklist: adblock.Domains(),
		Logf:      renderer.Logf,
	})
	go func() {
		if err := a.Run(ctx); err != nil {
			renderer.Logf("session: %v", err)
		}
	}()

	keys, err := ui.StartKeys()
	if err != nil {
		// No raw mode available: stay useful by running in the foreground.
		return fmt.Errorf("raw terminal mode unavailable")
	}
	defer keys.Stop()

	var (
		lastDown int64
		lastUp   int64
		lastTime = time.Now()
		showLog  bool
		quickLog string
	)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			a.Close()
			renderer.Finish()
			return nil
		case b, ok := <-keys.Keys():
			if !ok {
				a.Close()
				renderer.Finish()
				return nil
			}
			switch b {
			case 'q', 'Q', 3:
				a.Close()
				keys.Stop()
				renderer.Finish()
				fmt.Println("CableNet stopped.")
				return nil
			case 'b', 'B':
				on := !a.Proxy().Blocking()
				a.Proxy().SetBlocking(on)
				quickLog = fmt.Sprintf("ad/tracker blocking: %v", on)
			case 'l', 'L':
				showLog = !showLog
			case 'd', 'D':
				keys.Stop()
				renderer.Finish()
				quickDoctor(ctx, mux, dev)
				keys, _ = ui.StartKeys()
			case 'u', 'U':
				keys.Stop()
				renderer.Finish()
				if huhConfirm("Uninstall CableNet from "+dev.Model()+"?", false) {
					pw, _ := huhPassword("iPod root SSH password")
					if err := installer.Uninstall(ctx, installer.Options{UDID: dev.UDID, Password: pw}); err != nil {
						fmt.Println("uninstall:", err)
					} else {
						fmt.Println("CableNet uninstalled.")
					}
				}
				keys, _ = ui.StartKeys()
			}
		case <-ticker.C:
		}
		d, connected, since, st := a.Status()
		if d.UDID != "" {
			dev = d
		}
		now := time.Now()
		dt := now.Sub(lastTime).Seconds()
		if dt <= 0 {
			dt = 1
		}
		downRate := float64(st.BytesDown-lastDown) / dt
		upRate := float64(st.BytesUp-lastUp) / dt
		lastDown, lastUp, lastTime = st.BytesDown, st.BytesUp, now

		state := "● ONLINE"
		if !connected {
			state = "○ RECONNECTING"
		}
		lines := []string{
			fmt.Sprintf("CABLENET  %s  %s  Agent: v1.0", state, dev.Model()),
			fmt.Sprintf("USB: OK  Proxy :8080  SOCKS :1080  DNS :53  Streams: %d/256  Since: %s",
				st.Streams, since.Format("15:04:05")),
			fmt.Sprintf("Down: %s/s  Up: %s/s  Blocked: %d  [d]octor [b]lock-ads [l]og [q]uit",
				humanRate(downRate), humanRate(upRate), st.Blocked),
		}
		if showLog {
			line := "Blocked domains: (none)"
			if len(st.TopBlocked) > 0 {
				line = "Blocked: " + strings.Join(st.TopBlocked, ", ")
			}
			lines = append(lines, line)
		}
		if quickLog != "" {
			lines = append(lines, quickLog)
			quickLog = ""
		}
		renderer.Draw(lines)
	}
}

func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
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
	return fmt.Errorf("cablenetd did not become reachable on port 8080")
}

func humanRate(bps float64) string {
	if bps < 1024 {
		return fmt.Sprintf("%.0f B", bps)
	}
	if bps < 1024*1024 {
		return fmt.Sprintf("%.0f KB", bps/1024)
	}
	return fmt.Sprintf("%.1f MB", bps/(1024*1024))
}

func quickDoctor(ctx context.Context, mux *usbmux.Client, dev usbmux.Device) {
	fmt.Println("CableNet doctor")
	if conn, err := mux.Connect(dev.ID, 22); err != nil {
		fmt.Println("  [warn] USB SSH: port 22 unavailable")
	} else {
		conn.Close()
		fmt.Println("  [ ok ] USB SSH: port 22 reachable")
	}
	if info, err := installer.ReadLockdownInfo(mux, dev); err != nil {
		fmt.Println("  [warn] lockdownd:", err)
	} else {
		fmt.Printf("  [ ok ] target: %s %s %s\n", info.ProductType, info.ProductVersion, info.CPUArchitecture)
	}
	if conn, err := mux.Connect(dev.ID, 8080); err != nil {
		fmt.Println("  [fail] proxy: port 8080 unavailable")
	} else {
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		fmt.Fprintf(conn, "GET http://cablenet.test/ HTTP/1.1\r\nHost: cablenet.test\r\nConnection: close\r\n\r\n")
		body, _ := io.ReadAll(io.LimitReader(conn, 32<<10))
		conn.Close()
		if strings.Contains(string(body), "200 OK") {
			fmt.Println("  [ ok ] proxy: HTTP through 8080 works")
		} else {
			fmt.Println("  [fail] proxy: unexpected response")
		}
	}
	_ = ctx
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
