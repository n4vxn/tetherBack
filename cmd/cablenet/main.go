// Command cablenet is the host half of CableNet: a pure-Go usbmuxd client and
// HTTP/SOCKS proxy that gives an iPod touch 1G (iPhone OS 3.1.3) internet over
// the 30-pin USB cable with Wi-Fi off.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"time"

	"cablenet/internal/mux"
	"cablenet/internal/proxy"
	"cablenet/internal/ui"
	"cablenet/pkg/usbmux"
)

const version = "1.0"

type commonFlags struct {
	device   string
	port     int
	httpPort int
	socks    int
	usbmux   string
	direct   string
	timeout  time.Duration
	verbose  bool
}

func main() {
	log.SetFlags(log.Ltime | log.Lmicroseconds)
	args := os.Args[1:]
	if len(args) == 0 {
		var err error
		if ui.TTY() {
			err = cmdInteractive()
		} else {
			err = cmdRun(nil)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "cablenet:", err)
			os.Exit(1)
		}
		return
	}
	cmd := args[0]
	args = args[1:]
	var err error
	switch cmd {
	case "run", "up":
		err = cmdRun(args)
	case "status":
		err = cmdStatus(args)
	case "devices", "list":
		err = cmdDevices(args)
	case "ca", "export-mobileconfig":
		err = cmdCA(args)
	case "push-url", "url":
		err = cmdPushURL(args)
	case "clipboard", "paste":
		err = cmdClipboard(args)
	case "dns":
		err = cmdDNS(args)
	case "doctor":
		err = cmdDoctor(args)
	case "install":
		err = cmdInstall(args)
	case "push-deb", "deb":
		err = cmdPushDeb(args)
	case "version", "-v", "--version":
		fmt.Println("cablenet", version)
	case "help", "-h", "--help":
		usage()
	default:
		usage()
		err = fmt.Errorf("unknown command %q", cmd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "cablenet:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `CableNet - USB networking for iPod touch 1G / iPhone OS 3.1.3

Usage:
  cablenet run        [--tls-proxy] [--device UDID] [--port 62080]
  cablenet status     [--device UDID]
  cablenet devices
  cablenet dns        [--listen 127.0.0.1:53] [--upstream 1.1.1.1:53]
  cablenet doctor     [--device UDID] [--probe-daemon]
  cablenet ca export  [--dir DIR]
  cablenet push-url   URL
  cablenet clipboard  [TEXT]
  cablenet install    [--tier auto|ssh|afc2|ramdisk] [--ssh-password PW]
  cablenet push-deb   FILE.deb [--push-only]
  cablenet version

Common flags:
  --device UDID     select a device (default: the only device, preferring iPod1,1)
  --port N          on-device cablenetd USB port (default 62080)
  --usbmux PATH     usbmuxd socket or host:port (default /var/run/usbmuxd)
  --direct HOST:PORT  bypass usbmuxd and dial cablenetd directly (testing/iproxy)
  --verbose         log each proxied request

install flags:
  --tier MODE       auto (default), ssh, afc2, or ramdisk
  --ssh-password PW root SSH password (otherwise keys, alpine, then prompt)
  --deb PATH        local .deb instead of the embedded payload
  --reboot --yes    allow AFC2 to request a device reboot
  --skip-preflight  skip lockdownd model/version validation

run flags:
  --tls-proxy       terminate modern TLS/HTTP2 and modernize web content
  --ca-dir DIR      local CA directory (default ~/.cablenet)
  --max-image N     downscale images larger than N pixels (default 1600, 0=off)
  --no-rewrite      with --tls-proxy, terminate TLS but do not rewrite content
  --no-reconnect    exit when the USB connection drops
`)
}

func addCommon(fs *flag.FlagSet) *commonFlags {
	c := &commonFlags{}
	fs.StringVar(&c.device, "device", "", "device UDID or usbmux device id")
	fs.StringVar(&c.device, "udid", "", "alias for --device")
	fs.IntVar(&c.port, "port", 62080, "on-device cablenetd USB port")
	fs.IntVar(&c.httpPort, "http-port", 8080, "on-device HTTP proxy port")
	fs.IntVar(&c.socks, "socks-port", 1080, "on-device SOCKS5 port")
	fs.StringVar(&c.usbmux, "usbmux", "", "usbmuxd socket or host:port")
	fs.StringVar(&c.direct, "direct", "", "dial cablenetd directly (host:port)")
	fs.DurationVar(&c.timeout, "timeout", 10*time.Second, "usbmux/connect timeout")
	fs.BoolVar(&c.verbose, "verbose", false, "verbose logging")
	return c
}

func (c *commonFlags) client() *usbmux.Client {
	cl := usbmux.New()
	if c.usbmux != "" {
		cl.Socket = c.usbmux
	}
	if c.timeout > 0 {
		cl.Timeout = c.timeout
	}
	return cl
}

func (c *commonFlags) connect() (net.Conn, usbmux.Device, error) {
	if c.direct != "" {
		d := net.Dialer{Timeout: c.timeout}
		conn, err := d.Dial("tcp", c.direct)
		return conn, usbmux.Device{}, err
	}
	cl := c.client()
	dev, err := cl.Find(c.device, false)
	if err != nil {
		return nil, usbmux.Device{}, err
	}
	conn, err := cl.Connect(dev.ID, uint16(c.port))
	if err != nil {
		return nil, dev, err
	}
	usbmux.Reset(conn)
	return conn, dev, nil
}

func (c *commonFlags) logger() *log.Logger {
	return log.New(os.Stderr, "cablenet: ", log.Ltime|log.Lmicroseconds)
}

func (c *commonFlags) proxyOptions(tlsProxy, rewrite bool, maxImage int) proxy.Options {
	lg := c.logger()
	return proxy.Options{
		TLSProxy:    tlsProxy,
		Rewrite:     rewrite,
		MaxImageDim: maxImage,
		Verbose:     c.verbose,
		Logf: func(format string, args ...any) {
			if c.verbose {
				lg.Printf(format, args...)
			}
		},
	}
}

func handshake(ctx context.Context, sess *mux.Session, lg *log.Logger) error {
	hctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := sess.Handshake(hctx); err != nil {
		return fmt.Errorf("handshake: %w", err)
	}
	lg.Printf("mux handshake complete")
	return nil
}
