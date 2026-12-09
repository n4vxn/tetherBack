// Command cablenet is the host half of CableNet: a pure-Go usbmuxd client and
// HTTP/SOCKS proxy that gives an iPod touch 1G (iPhone OS 3.1.3) internet over
// the 30-pin USB cable with Wi-Fi off.
package main

import (
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"cablenet/internal/mux"
	"cablenet/internal/proxy"
	"cablenet/pkg/dnsproxy"
	"cablenet/pkg/installer"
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
		args = []string{"run"}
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

func cmdRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	c := addCommon(fs)
	tlsProxy := fs.Bool("tls-proxy", false, "terminate modern TLS/HTTP2 and modernize content")
	caDir := fs.String("ca-dir", "", "local CA directory")
	maxImage := fs.Int("max-image", 1600, "max image dimension (0 disables)")
	noRewrite := fs.Bool("no-rewrite", false, "terminate TLS but do not rewrite content")
	noReconnect := fs.Bool("no-reconnect", false, "exit when USB connection drops")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	lg := c.logger()

	var ca *proxy.CA
	if *tlsProxy {
		var err error
		ca, err = proxy.LoadOrCreateCA(*caDir)
		if err != nil {
			return err
		}
		paths, err := ca.Export(ca.Dir())
		if err == nil {
			fmt.Printf("CableNet CA: %s\n", paths["cablenet-ca.crt"])
			fmt.Printf("Install once on the iPod: %s\n", paths["cablenet.mobileconfig"])
			fmt.Printf("Or, with the tunnel running, open in iPod Safari: http://cablenet.test/ca.mobileconfig\n")
		}
	}
	p := proxy.New(c.proxyOptions(*tlsProxy, !*noRewrite, *maxImage), ca)

	for {
		if ctx.Err() != nil {
			return nil
		}
		conn, dev, err := c.connect()
		if err != nil {
			if c.verbose {
				lg.Printf("waiting for device: %v", err)
			}
			if *noReconnect {
				return err
			}
			if !sleepCtx(ctx, 2*time.Second) {
				return nil
			}
			continue
		}
		if dev.UDID != "" {
			fmt.Printf("connected: %s (%s, id=%d)\n", dev.UDID, dev.Model(), dev.ID)
		} else {
			fmt.Printf("connected: %s\n", conn.RemoteAddr())
		}

		sess := mux.NewSession(conn, mux.RoleHost, func(st *mux.Stream) {
			switch st.Mode() {
			case mux.ModeHTTPProxy:
				if c.verbose {
					lg.Printf("stream %d: HTTP proxy", st.ID())
				}
				p.HandleHTTP(st)
			case mux.ModeSOCKS5:
				if c.verbose {
					lg.Printf("stream %d: SOCKS5", st.ID())
				}
				p.HandleSOCKS(st)
			default:
				if c.verbose {
					lg.Printf("stream %d: unsupported mode %d", st.ID(), st.Mode())
				}
				_ = st.Close()
			}
		}, func(b []byte) {
			lg.Printf("device: %s", strings.TrimSpace(string(b)))
		})
		sess.SetLogger(lg.Printf)
		go sess.Keepalive(3*time.Second, 15*time.Second)
		if err := handshake(ctx, sess, lg); err != nil {
			lg.Printf("handshake failed: %v", err)
			sess.Close()
			if *noReconnect {
				return err
			}
			if !sleepCtx(ctx, 2*time.Second) {
				return nil
			}
			continue
		}
		select {
		case <-sess.Done():
			lg.Printf("USB connection closed: %v", sess.Err())
		case <-ctx.Done():
			lg.Printf("shutting down")
			sess.Close()
			return nil
		}
		if *noReconnect {
			return nil
		}
		if !sleepCtx(ctx, time.Second) {
			return nil
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func cmdDevices(args []string) error {
	fs := flag.NewFlagSet("devices", flag.ContinueOnError)
	c := addCommon(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	devs, err := c.client().ListDevices()
	if err != nil {
		return err
	}
	if len(devs) == 0 {
		fmt.Println("no devices attached")
		return nil
	}
	for _, d := range devs {
		fmt.Printf("%d\t%s\t%s\t%s\n", d.ID, d.UDID, d.Model(), d.SerialNumber)
	}
	return nil
}

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	c := addCommon(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	conn, dev, err := c.connect()
	if err != nil {
		return err
	}
	defer conn.Close()
	events := make(chan string, 8)
	sess := mux.NewSession(conn, mux.RoleHost, func(st *mux.Stream) { _ = st.Close() }, func(b []byte) {
		events <- string(b)
	})
	defer sess.Close()
	if err := handshake(context.Background(), sess, c.logger()); err != nil {
		return err
	}
	_ = sess.SendControl([]byte("status\t"))
	if dev.UDID != "" {
		fmt.Println("device:", dev.DebugString())
	}
	select {
	case ev := <-events:
		fmt.Println("daemon:", strings.TrimSpace(ev))
	case <-time.After(2 * time.Second):
	}
	return nil
}

func cmdDoctor(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	c := addCommon(fs)
	probeDaemon := fs.Bool("probe-daemon", false, "open port 62080 (preempts a running cablenet session)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	failures := 0
	ok := func(name, detail string) { fmt.Printf("[ ok ] %-18s %s\n", name, detail) }
	warn := func(name, detail string) { fmt.Printf("[warn] %-18s %s\n", name, detail) }
	fail := func(name, detail string) { failures++; fmt.Printf("[fail] %-18s %s\n", name, detail) }

	cl := c.client()
	devs, err := cl.ListDevices()
	if err != nil {
		fail("usbmuxd", err.Error())
		return fmt.Errorf("doctor: usbmuxd unavailable")
	}
	ok("usbmuxd", fmt.Sprintf("%s (%d device(s))", cl.Socket, len(devs)))
	dev, err := cl.Find(c.device, false)
	if err != nil {
		fail("device", err.Error())
		return fmt.Errorf("doctor: no usable device")
	}
	if !dev.IsUSB() {
		fail("device", "connected over "+dev.Connection+", not USB")
	} else {
		ok("device", dev.DebugString())
	}
	info, err := installer.ReadLockdownInfo(cl, dev)
	if err != nil {
		warn("lockdown", "pre-flight unavailable ("+err.Error()+"); install will use SSH")
	} else {
		ok("lockdown", fmt.Sprintf("%s %s %s", info.ProductType, info.ProductVersion, info.CPUArchitecture))
		if err := info.ValidateTarget(); err != nil {
			fail("target", err.Error())
		}
	}

	// SSH on port 22.
	if conn, err := cl.Connect(dev.ID, 22); err != nil {
		warn("ssh", "port 22 unavailable ("+err.Error()+"); AFC2 may be used")
	} else {
		conn.Close()
		ok("ssh", "port 22 reachable")
	}

	// AFC2.
	done := make(chan error, 1)
	go func() {
		a, err := installer.OpenAFCSession(cl, dev.ID, dev.UDID)
		if err == nil {
			a.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			warn("afc2", err.Error())
		} else {
			ok("afc2", "com.apple.afc2 opened")
		}
	case <-time.After(10 * time.Second):
		warn("afc2", "timed out")
	}

	// Local proxy on the device (port 8080).
	if conn, err := cl.Connect(dev.ID, uint16(c.httpPort)); err != nil {
		fail("proxy", err.Error())
	} else {
		_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
		fmt.Fprintf(conn, "GET http://cablenet.test/ HTTP/1.1\r\nHost: cablenet.test\r\nConnection: close\r\n\r\n")
		body, _ := io.ReadAll(io.LimitReader(conn, 64<<10))
		conn.Close()
		if strings.Contains(string(body), "200 OK") && strings.Contains(strings.ToLower(string(body)), "cablenet") {
			ok("proxy", "HTTP through 127.0.0.1:8080 works")
		} else {
			fail("proxy", "unexpected response; is `cablenet run --tls-proxy` running?")
		}
	}

	if *probeDaemon {
		warn("daemon", "probing 62080 will preempt an active cablenet run")
		if conn, err := cl.Connect(dev.ID, uint16(c.port)); err != nil {
			fail("daemon", err.Error())
		} else {
			events := make(chan string, 4)
			sess := mux.NewSession(conn, mux.RoleHost, func(st *mux.Stream) { _ = st.Close() }, func(b []byte) { events <- string(b) })
			hctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := sess.Handshake(hctx); err != nil {
				fail("daemon", "handshake: "+err.Error())
			} else {
				_ = sess.SendControl([]byte("status\t"))
				select {
				case ev := <-events:
					ok("daemon", strings.TrimSpace(ev))
				case <-time.After(2 * time.Second):
					warn("daemon", "handshake ok, status timed out")
				}
			}
			cancel()
			sess.Close()
		}
	} else {
		warn("daemon", "port 62080 not probed (use --probe-daemon)")
	}

	if failures > 0 {
		return fmt.Errorf("doctor: %d check(s) failed", failures)
	}
	return nil
}

func cmdDNS(args []string) error {
	fs := flag.NewFlagSet("dns", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:53", "listen address")
	upstream := fs.String("upstream", "1.1.1.1:53", "upstream resolver")
	block := fs.String("block", "", "comma-separated domains to sinkhole")
	if err := fs.Parse(args); err != nil {
		return err
	}
	blocked := map[string]struct{}{}
	for _, d := range strings.Split(*block, ",") {
		d = strings.ToLower(strings.TrimSpace(d))
		if d != "" {
			blocked[d] = struct{}{}
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := dnsproxy.New(dnsproxy.Options{Listen: *listen, Upstream: *upstream, Block: blocked})
	fmt.Println(srv.Describe())
	return srv.Run(ctx)
}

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

func waitStreamEOF(st *mux.Stream) ([]byte, error) {
	var out strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := st.Read(buf)
		if n > 0 {
			out.Write(buf[:n])
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return []byte(out.String()), nil
			}
			return []byte(out.String()), err
		}
	}
}

func cmdPushURL(args []string) error {
	fs := flag.NewFlagSet("push-url", flag.ContinueOnError)
	c := addCommon(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("push-url: URL required")
	}
	url := fs.Arg(0)
	if !strings.Contains(url, "://") {
		url = "http://" + url
	}
	return sendControl(c, "openurl\t"+base64.StdEncoding.EncodeToString([]byte(url)))
}

func cmdClipboard(args []string) error {
	fs := flag.NewFlagSet("clipboard", flag.ContinueOnError)
	c := addCommon(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	text := strings.Join(fs.Args(), " ")
	if text == "" {
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		text = string(b)
	}
	return sendControl(c, "clipboard\t"+base64.StdEncoding.EncodeToString([]byte(text)))
}

func sendControl(c *commonFlags, payload string) error {
	conn, _, err := c.connect()
	if err != nil {
		return err
	}
	defer conn.Close()
	sess := mux.NewSession(conn, mux.RoleHost, func(st *mux.Stream) { _ = st.Close() }, nil)
	defer sess.Close()
	if err := handshake(context.Background(), sess, c.logger()); err != nil {
		return err
	}
	if err := sess.SendControl([]byte(payload)); err != nil {
		return err
	}
	time.Sleep(300 * time.Millisecond)
	fmt.Println("sent")
	return nil
}

func cmdInstall(args []string) error {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	udid := fs.String("udid", "", "device UDID")
	device := fs.String("device", "", "alias for --udid")
	tier := fs.String("tier", "auto", "install tier: auto, ssh, ramdisk")
	password := fs.String("ssh-password", "", "root SSH password (default: try keys, then alpine, then prompt)")
	debPath := fs.String("deb", "", "local .deb (default: embedded/build artifact)")
	yes := fs.Bool("yes", false, "non-interactive")
	reboot := fs.Bool("reboot", false, "allow reboot if a tier requires it")
	skipPreflight := fs.Bool("skip-preflight", false, "skip lockdownd compatibility check")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var deb []byte
	name := "com.n4vxn.cablenet_1.0_iphoneos-arm.deb"
	if *debPath != "" {
		var err error
		deb, err = os.ReadFile(*debPath)
		if err != nil {
			return err
		}
		name = filepath.Base(*debPath)
	} else {
		deb, name = installer.EmbeddedDeb()
	}
	if *udid == "" {
		*udid = *device
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	res, err := installer.Install(ctx, installer.Options{
		UDID:          *udid,
		Password:      *password,
		Tier:          *tier,
		Deb:           deb,
		DebName:       name,
		Yes:           *yes,
		Reboot:        *reboot,
		SkipPreflight: *skipPreflight,
		Logf: func(format string, a ...any) {
			fmt.Printf(format+"\n", a...)
		},
	})
	if err != nil {
		return err
	}
	fmt.Printf("installed via %s (%s) on %s\n", res.Tier, res.Mode, res.Device.UDID)
	return nil
}

func cmdPushDeb(args []string) error {
	fs := flag.NewFlagSet("push-deb", flag.ContinueOnError)
	c := addCommon(fs)
	pushOnly := fs.Bool("push-only", false, "copy to Cydia AutoInstall instead of running dpkg")
	dest := fs.String("dest", "", "destination path for --push-only")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("install: .deb file required")
	}
	path := fs.Arg(0)
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	conn, _, err := c.connect()
	if err != nil {
		return err
	}
	defer conn.Close()
	sess := mux.NewSession(conn, mux.RoleHost, func(s *mux.Stream) { _ = s.Close() }, nil)
	defer sess.Close()
	if err := handshake(context.Background(), sess, c.logger()); err != nil {
		return err
	}
	name := filepath.Base(path)
	mode := mux.ModeDeb
	target := name
	if *pushOnly {
		mode = mux.ModeFile
		target = *dest
		if target == "" {
			target = "/var/root/Media/Cydia/AutoInstall/" + name
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	s, err := sess.OpenStream(ctx, mode, target)
	if err != nil {
		return err
	}
	if _, err := io.Copy(s, f); err != nil {
		_ = s.Close()
		return err
	}
	_ = s.CloseWrite()
	out, err := waitStreamEOF(s)
	if len(out) > 0 {
		fmt.Print(string(out))
	}
	_ = s.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	fmt.Printf("\ninstalled %s (%d bytes)\n", name, st.Size())
	return nil
}
