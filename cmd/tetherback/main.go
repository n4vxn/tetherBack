// Command tetherback is the host half of TetherBack: a pure-Go usbmuxd client and
// HTTP/SOCKS proxy that gives a legacy 32-bit iOS 3.1-9.3.6 device internet over
// the 30-pin USB cable with Wi-Fi off.
package main

import (
	"fmt"
	"os"
)

func main() {
	if err := newRootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "tetherback:", err)
		os.Exit(1)
	}
}
