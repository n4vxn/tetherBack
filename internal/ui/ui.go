// Package ui provides the USB wait spinner and terminal checks used during
// guided setup. The dashboard itself lives in internal/tui.
package ui

import (
	"context"
	"fmt"
	"os"
	"time"

	"golang.org/x/term"

	"cablenet/pkg/usbmux"
)

func TTY() bool { return term.IsTerminal(int(os.Stdin.Fd())) }

func ClearLine() { fmt.Print("\r\033[2K") }

func Spinner(i int) string {
	frames := []string{"|", "/", "-", "\\"}
	return frames[i%len(frames)]
}

// WaitDevice polls usbmuxd until one or more USB devices appear.
func WaitDevice(ctx context.Context, mux *usbmux.Client) ([]usbmux.Device, error) {
	tick := time.NewTicker(800 * time.Millisecond)
	defer tick.Stop()
	i := 0
	for {
		devs, err := mux.ListDevices()
		if err != nil {
			fmt.Printf("\r\033[2K%s waiting for usbmuxd... %v", Spinner(i), err)
		} else {
			var usb []usbmux.Device
			for _, d := range devs {
				if d.IsUSB() {
					usb = append(usb, d)
				}
			}
			if len(usb) > 0 {
				fmt.Print("\r\033[2K")
				return usb, nil
			}
			fmt.Printf("\r\033[2K%s waiting for iPod/iPhone via USB...  (1) plug cable  (2) unlock  (3) tap Trust", Spinner(i))
		}
		i++
		select {
		case <-ctx.Done():
			ClearLine()
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}
