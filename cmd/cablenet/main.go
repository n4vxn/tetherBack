// Command cablenet is the host half of CableNet: a pure-Go usbmuxd client and
// HTTP/SOCKS proxy that gives an iPod touch 1G (iPhone OS 3.1.3) internet over
// the 30-pin USB cable with Wi-Fi off.
package main

import (
	"fmt"
	"os"
)

func main() {
	if err := newRootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "cablenet:", err)
		os.Exit(1)
	}
}
