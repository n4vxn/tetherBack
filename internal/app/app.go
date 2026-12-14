// Package app owns the long-lived USB session and proxy lifecycle. Both the
// scriptable `tetherback run` command and the interactive dashboard use it.
package app

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"sync"
	"time"

	"tetherback/internal/history"
	"tetherback/internal/mux"
	"tetherback/internal/proxy"
	"tetherback/pkg/dnsproxy"
	"tetherback/pkg/usbmux"
)

type Options struct {
	UDID      string
	Mux       *usbmux.Client
	Port      int
	TLSProxy  bool
	Rewrite   bool
	MaxImage  int
	CA        *proxy.CA
	Blocklist map[string]struct{}
	Blocking  bool
	History   *history.Store
	Logf      func(string, ...any)
}

type StatusView struct {
	Device     usbmux.Device
	Connected  bool
	Since      time.Time
	Streams    int64
	BytesUp    int64
	BytesDown  int64
	Blocked    int64
	TopBlocked []string
}

type App struct {
	opts  Options
	mux   *usbmux.Client
	proxy *proxy.Proxy
	dns   *dnsproxy.Server

	mu        sync.Mutex
	device    usbmux.Device
	connected bool
	stopping  bool
	since     time.Time
	session   *mux.Session
}

func New(opts Options) *App {
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	if opts.Port == 0 {
		opts.Port = 62080
	}
	p := proxy.New(proxy.Options{
		TLSProxy:    opts.TLSProxy,
		Rewrite:     opts.Rewrite,
		MaxImageDim: opts.MaxImage,
		Logf:        opts.Logf,
	}, opts.CA)
	if opts.Blocklist != nil {
		p.SetBlocklist(opts.Blocklist)
		p.SetBlocking(opts.Blocking)
	}
	muxClient := opts.Mux
	if muxClient == nil {
		muxClient = usbmux.New()
	}
	block := opts.Blocklist
	if !opts.Blocking {
		block = nil
	}
	dns := dnsproxy.New(dnsproxy.Options{
		Upstream: "1.1.1.1:53",
		Block:    block,
		Logf:     opts.Logf,
	})
	return &App{opts: opts, mux: muxClient, proxy: p, dns: dns}
}

func (a *App) Proxy() *proxy.Proxy { return a.proxy }

func (a *App) Status() (usbmux.Device, bool, time.Time, proxy.StatsSnapshot) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.device, a.connected, a.since, a.proxy.StatsSnapshot()
}

func (a *App) StatusView() StatusView {
	dev, connected, since, st := a.Status()
	return StatusView{
		Device: dev, Connected: connected, Since: since,
		Streams: st.Streams, BytesUp: st.BytesUp, BytesDown: st.BytesDown,
		Blocked: st.Blocked, TopBlocked: st.TopBlocked,
	}
}

func (a *App) SendControl(payload string) error {
	a.mu.Lock()
	s := a.session
	a.mu.Unlock()
	if s == nil {
		return fmt.Errorf("not connected")
	}
	return s.SendControl([]byte(payload))
}

func (a *App) Run(ctx context.Context) error {
	var lastWaitLog time.Time
	var lastConnectLog time.Time
	for {
		if ctx.Err() != nil {
			return nil
		}
		dev, err := a.mux.Find(a.opts.UDID, false)
		if err != nil {
			if lastWaitLog.IsZero() || time.Since(lastWaitLog) > 30*time.Second {
				a.opts.Logf("waiting for device: %v", err)
				lastWaitLog = time.Now()
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(2 * time.Second):
				continue
			}
		}
		conn, err := a.mux.Connect(dev.ID, uint16(a.opts.Port))
		if err != nil {
			if lastConnectLog.IsZero() || time.Since(lastConnectLog) > 30*time.Second {
				a.opts.Logf("connect failed: %v", err)
				lastConnectLog = time.Now()
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(2 * time.Second):
				continue
			}
		}
		usbmux.Reset(conn)
		sess := mux.NewSession(conn, mux.RoleHost, func(st *mux.Stream) {
			switch st.Mode() {
			case mux.ModeHTTPProxy:
				a.proxy.HandleHTTP(st)
			case mux.ModeSOCKS5:
				a.proxy.HandleSOCKS(st)
			case mux.ModeDNS:
				a.handleDNS(st)
			default:
				_ = st.Close()
			}
		}, func(b []byte) {
			a.opts.Logf("device: %s", string(b))
		})
		sess.SetLogger(a.opts.Logf)
		hctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err = sess.Handshake(hctx)
		cancel()
		if err != nil {
			a.opts.Logf("handshake failed: %v", err)
			sess.Close()
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(2 * time.Second):
				continue
			}
		}
		if a.opts.CA != nil {
			if pem := a.opts.CA.RootPEM(); len(pem) > 0 {
				_ = sess.SendControl([]byte("install-ca	" + base64.StdEncoding.EncodeToString(pem)))
			}
		}
		started := time.Now()
		base := a.proxy.StatsSnapshot()
		a.mu.Lock()
		a.device, a.connected, a.since, a.session, a.stopping = dev, true, started, sess, false
		a.mu.Unlock()
		a.opts.Logf("connected: %s (%s)", dev.UDID, dev.Model())
		go sess.Keepalive(3*time.Second, 15*time.Second)
		select {
		case <-ctx.Done():
			a.opts.Logf("host shutdown")
			sess.Close()
			a.finishSession(dev, started, base, "host shutdown")
			a.clear()
			return nil
		case <-sess.Done():
			reason := "usb disconnected"
			if a.isStopping() {
				reason = "host exit"
				a.opts.Logf("host exit")
			} else {
				a.opts.Logf("USB connection closed: %v", sess.Err())
			}
			a.finishSession(dev, started, base, reason)
			a.clear()
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Second):
		}
	}
}

// handleDNS answers one DNS query forwarded by the device daemon.
func (a *App) handleDNS(st *mux.Stream) {
	defer st.Close()
	query, err := io.ReadAll(io.LimitReader(st, 4096))
	if err != nil || len(query) < 12 {
		return
	}
	resp := a.dns.Exchange(query)
	if len(resp) == 0 {
		return
	}
	_, _ = st.Write(resp)
}

func (a *App) clear() {
	a.mu.Lock()
	a.connected = false
	a.session = nil
	a.mu.Unlock()
}

func (a *App) isStopping() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stopping
}

// finishSession appends a persisted history entry for the session that just
// ended. Byte and block counts are deltas from the connection baseline because
// proxy counters live for the whole host process.
func (a *App) finishSession(dev usbmux.Device, started time.Time, base proxy.StatsSnapshot, reason string) {
	if a.opts.History == nil {
		return
	}
	now := time.Now()
	end := a.proxy.StatsSnapshot()
	entry := history.Entry{
		Started:   started,
		Ended:     now,
		Device:    dev.Model(),
		UDID:      dev.UDID,
		Duration:  int64(now.Sub(started).Round(time.Second) / time.Second),
		BytesUp:   positiveDelta(end.BytesUp, base.BytesUp),
		BytesDown: positiveDelta(end.BytesDown, base.BytesDown),
		Blocked:   positiveDelta(end.Blocked, base.Blocked),
		Reason:    reason,
	}
	if err := a.opts.History.Add(entry); err != nil {
		a.opts.Logf("history: %v", err)
	}
}

func positiveDelta(after, before int64) int64 {
	if after <= before {
		return 0
	}
	return after - before
}

func (a *App) Close() {
	a.mu.Lock()
	s := a.session
	a.session = nil
	a.connected = false
	a.stopping = true
	a.mu.Unlock()
	if s != nil {
		s.Close()
	}
}

func (a *App) String() string {
	dev, ok, _, _ := a.Status()
	if !ok {
		return "disconnected"
	}
	return fmt.Sprintf("%s (%s)", dev.Model(), dev.UDID)
}
