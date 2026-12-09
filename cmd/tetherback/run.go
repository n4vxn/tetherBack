package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"tetherback/internal/mux"
	"tetherback/internal/proxy"

	"github.com/spf13/cobra"
	"strings"
	"syscall"
	"time"
)

func cmdRun(cmd *cobra.Command, args []string) error {
	c := &common
	tlsProxy, _ := cmd.Flags().GetBool("tls-proxy")
	caDir, _ := cmd.Flags().GetString("ca-dir")
	maxImage, _ := cmd.Flags().GetInt("max-image")
	noRewrite, _ := cmd.Flags().GetBool("no-rewrite")
	noReconnect, _ := cmd.Flags().GetBool("no-reconnect")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	lg := c.logger()

	var ca *proxy.CA
	if tlsProxy {
		var err error
		ca, err = proxy.LoadOrCreateCA(caDir)
		if err != nil {
			return err
		}
		paths, err := ca.Export(ca.Dir())
		if err == nil {
			fmt.Printf("TetherBack CA: %s\n", paths["tetherback-ca.crt"])
			fmt.Printf("Install once on the device: %s\n", paths["tetherback.mobileconfig"])
			fmt.Printf("Or, with the tunnel running, open in device Safari: http://tetherback.test/ca.mobileconfig\n")
		}
	}
	p := proxy.New(c.proxyOptions(tlsProxy, !noRewrite, maxImage), ca)

	for {
		if ctx.Err() != nil {
			return nil
		}
		conn, dev, err := c.connect()
		if err != nil {
			if c.verbose {
				lg.Printf("waiting for device: %v", err)
			}
			if noReconnect {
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
			if noReconnect {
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
		if noReconnect {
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
