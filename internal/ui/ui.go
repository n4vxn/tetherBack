// Package ui provides small, dependency-free terminal primitives. It
// deliberately avoids alternate-screen TUIs so terminal scrollback is kept.
package ui

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"

	"cablenet/pkg/usbmux"
)

func TTY() bool { return term.IsTerminal(int(os.Stdin.Fd())) }

// Renderer redraws a bounded block of lines in place.
type Renderer struct {
	mu    sync.Mutex
	drawn int
}

func (r *Renderer) Draw(lines []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.drawn > 0 {
		fmt.Printf("\033[%dA", r.drawn)
	}
	n := len(lines)
	if r.drawn > n {
		n = r.drawn
	}
	for i := 0; i < n; i++ {
		if i < len(lines) {
			fmt.Printf("\r\033[2K%s\n", lines[i])
		} else {
			fmt.Print("\r\033[2K\n")
		}
	}
	r.drawn = len(lines)
}

// Logf prints a line above the live block without corrupting it.
func (r *Renderer) Logf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.drawn > 0 {
		fmt.Printf("\033[%dA", r.drawn)
	}
	fmt.Printf("\r\033[2K"+format+"\n", args...)
}

func (r *Renderer) Finish() {
	r.mu.Lock()
	defer r.mu.Unlock()
	fmt.Print("\r\033[2K")
	r.drawn = 0
}

func (r *Renderer) Print(format string, args ...any) {
	r.Logf(format, args...)
}

func ClearLine() { fmt.Print("\r\033[2K") }

func Spinner(i int) string {
	frames := []string{"|", "/", "-", "\\"}
	return frames[i%len(frames)]
}

func Ask(prompt string, def bool) bool {
	fmt.Printf("%s [%s]: ", prompt, map[bool]string{true: "Y/n", false: "y/N"}[def])
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	line = strings.ToLower(strings.TrimSpace(line))
	if line == "" {
		return def
	}
	return strings.HasPrefix(line, "y")
}

func Password(prompt string) (string, error) {
	fmt.Print(prompt)
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	return string(b), err
}

// PickDevice asks with simple numbered rows when several USB devices exist.
func PickDevice(devs []usbmux.Device) (usbmux.Device, error) {
	if len(devs) == 1 {
		return devs[0], nil
	}
	fmt.Println("Multiple USB devices found:")
	for i, d := range devs {
		fmt.Printf("  [%d] %-18s %s\n", i+1, d.Model(), d.UDID)
	}
	for {
		fmt.Printf("Select [1-%d]: ", len(devs))
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		var n int
		if _, err := fmt.Sscanf(strings.TrimSpace(line), "%d", &n); err == nil && n >= 1 && n <= len(devs) {
			return devs[n-1], nil
		}
	}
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

// KeyReader switches stdin to raw mode for single-key dashboard hotkeys.
type KeyReader struct {
	state *term.State
	ch    chan byte
}

func StartKeys() (*KeyReader, error) {
	state, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		return nil, err
	}
	k := &KeyReader{state: state, ch: make(chan byte, 16)}
	go func() {
		buf := make([]byte, 1)
		for {
			if _, err := os.Stdin.Read(buf); err != nil {
				close(k.ch)
				return
			}
			k.ch <- buf[0]
		}
	}()
	return k, nil
}

func (k *KeyReader) Keys() <-chan byte { return k.ch }

func (k *KeyReader) Stop() {
	if k.state != nil {
		_ = term.Restore(int(os.Stdin.Fd()), k.state)
	}
}

// CopyLines is a helper for diagnostics output.
func CopyLines(w io.Writer, lines []string) {
	for _, line := range lines {
		fmt.Fprintln(w, line)
	}
}
