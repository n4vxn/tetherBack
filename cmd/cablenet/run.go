package main

import (
	"cablenet/internal/mux"
	"cablenet/internal/proxy"
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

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
