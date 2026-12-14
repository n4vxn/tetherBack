package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"tetherback/internal/adblock"
	"tetherback/internal/config"
	"tetherback/internal/history"
	"tetherback/internal/mux"
	"tetherback/internal/proxy"
	"tetherback/pkg/dnsproxy"
	"tetherback/pkg/usbmux"

	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
)

func cmdRun(cmd *cobra.Command, args []string) error {
	c := &common
	tlsProxy, _ := cmd.Flags().GetBool("tls-proxy")
	caDir, _ := cmd.Flags().GetString("ca-dir")
	maxImage, _ := cmd.Flags().GetInt("max-image")
	noRewrite, _ := cmd.Flags().GetBool("no-rewrite")
	noReconnect, _ := cmd.Flags().GetBool("no-reconnect")
	adblockOn, _ := cmd.Flags().GetBool("adblock")
	rewrite := !noRewrite

	cfg := settings.Get()
	if !cmd.Flags().Changed("tls-proxy") {
		tlsProxy = cfg.TLSProxy
	}
	if !cmd.Flags().Changed("no-rewrite") {
		rewrite = cfg.Rewrite
	}
	if !cmd.Flags().Changed("max-image") {
		maxImage = cfg.MaxImage
	}
	if !cmd.Flags().Changed("adblock") {
		adblockOn = cfg.AdBlock
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	lg := c.logger()
	if hostLog != nil {
		hostLog.Printf("run: tls_proxy=%v rewrite=%v max_image=%d adblock=%v", tlsProxy, rewrite, maxImage, adblockOn)
	}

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
			fmt.Printf("Local profile copy: %s\n", paths["tetherback.mobileconfig"])
		}
		fmt.Println("With the tunnel running, install the profile once in Safari on the device:")
		fmt.Println("  http://tetherback.test/ca.mobileconfig")
	}
	p := proxy.New(c.proxyOptions(tlsProxy, rewrite, maxImage), ca)
	var dnsBlock map[string]struct{}
	if adblockOn {
		dnsBlock = adblock.Domains()
		p.SetBlocklist(dnsBlock)
		p.SetBlocking(true)
	}
	dnsSrv := dnsproxy.New(dnsproxy.Options{
		Upstream: "1.1.1.1:53",
		Block:    dnsBlock,
		Logf: func(format string, args ...any) {
			if c.verbose {
				lg.Printf(format, args...)
			}
		},
	})
	if settings != nil {
		if err := settings.Update(func(c *config.Config) {
			c.TLSProxy = tlsProxy
			c.Rewrite = rewrite
			c.MaxImage = maxImage
			c.AdBlock = adblockOn
		}); err != nil {
			lg.Printf("settings: %v", err)
			if hostLog != nil {
				hostLog.Printf("settings: %v", err)
			}
		}
	}
	hist, herr := history.Load()
	if herr != nil {
		lg.Printf("history: %v", herr)
		if hostLog != nil {
			hostLog.Printf("history: %v", herr)
		}
	}

	selector := c.selectorWithConfig()
	var lastWaitLog time.Time
	for {
		if ctx.Err() != nil {
			return nil
		}
		conn, dev, err := c.connectSelector(selector)
		if err != nil && selector != "" && c.selector() == "" {
			// A remembered device is a preference, not a requirement.
			conn, dev, err = c.connectSelector("")
		}
		if err != nil {
			if hostLog != nil && (lastWaitLog.IsZero() || time.Since(lastWaitLog) > 30*time.Second) {
				hostLog.Printf("waiting for device: %v", err)
				lastWaitLog = time.Now()
			}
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
			// Pin reconnects to the UDID: numeric usbmux IDs change on replug.
			selector = dev.UDID
			fmt.Printf("connected: %s (%s, id=%d)\n", dev.UDID, dev.Model(), dev.ID)
			if hostLog != nil {
				hostLog.Printf("connected: %s (%s, id=%d)", dev.UDID, dev.Model(), dev.ID)
			}
		} else {
			fmt.Printf("connected: %s\n", conn.RemoteAddr())
			if hostLog != nil {
				hostLog.Printf("connected: %s", conn.RemoteAddr())
			}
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
			case mux.ModeDNS:
				handleDNSStream(dnsSrv, st)
			default:
				if c.verbose {
					lg.Printf("stream %d: unsupported mode %d", st.ID(), st.Mode())
				}
				_ = st.Close()
			}
		}, func(b []byte) {
			msg := strings.TrimSpace(string(b))
			lg.Printf("device: %s", msg)
			if hostLog != nil {
				hostLog.Printf("device: %s", msg)
			}
		})
		sess.SetLogger(lg.Printf)
		go sess.Keepalive(3*time.Second, 15*time.Second)
		if err := handshake(ctx, sess, lg); err != nil {
			lg.Printf("handshake failed: %v", err)
			if hostLog != nil {
				hostLog.Printf("handshake failed: %v", err)
			}
			sess.Close()
			if noReconnect {
				return err
			}
			if !sleepCtx(ctx, 2*time.Second) {
				return nil
			}
			continue
		}
		if ca != nil {
			if pem := ca.RootPEM(); len(pem) > 0 {
				_ = sess.SendControl([]byte("install-ca\t" + base64.StdEncoding.EncodeToString(pem)))
			}
		}
		if settings != nil && dev.UDID != "" {
			if err := settings.NoteDevice(dev.UDID, dev.Model()); err != nil {
				lg.Printf("settings: %v", err)
			}
		}
		started := time.Now()
		base := p.StatsSnapshot()
		select {
		case <-sess.Done():
			lg.Printf("USB connection closed: %v", sess.Err())
			if hostLog != nil {
				hostLog.Printf("USB connection closed: %v", sess.Err())
			}
			recordSession(hist, dev, started, base, p.StatsSnapshot(), "usb disconnected", lg)
		case <-ctx.Done():
			lg.Printf("shutting down")
			if hostLog != nil {
				hostLog.Printf("shutting down")
			}
			sess.Close()
			recordSession(hist, dev, started, base, p.StatsSnapshot(), "host shutdown", lg)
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

func handleDNSStream(srv *dnsproxy.Server, st *mux.Stream) {
	defer st.Close()
	query, err := io.ReadAll(io.LimitReader(st, 4096))
	if err != nil || len(query) < 12 {
		return
	}
	if resp := srv.Exchange(query); len(resp) > 0 {
		_, _ = st.Write(resp)
	}
}

func recordSession(hist *history.Store, dev usbmux.Device, started time.Time, base, end proxy.StatsSnapshot, reason string, lg *log.Logger) {
	if hist == nil {
		return
	}
	now := time.Now()
	entry := history.Entry{
		Started:   started,
		Ended:     now,
		Device:    dev.Model(),
		UDID:      dev.UDID,
		Duration:  int64(now.Sub(started).Round(time.Second) / time.Second),
		BytesUp:   delta(end.BytesUp, base.BytesUp),
		BytesDown: delta(end.BytesDown, base.BytesDown),
		Blocked:   delta(end.Blocked, base.Blocked),
		Reason:    reason,
	}
	if err := hist.Add(entry); err != nil {
		lg.Printf("history: %v", err)
		if hostLog != nil {
			hostLog.Printf("history: %v", err)
		}
	}
}

func delta(after, before int64) int64 {
	if after <= before {
		return 0
	}
	return after - before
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
