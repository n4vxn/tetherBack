package proxy

import (
	"crypto/tls"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Options controls the proxy behaviour.
type Options struct {
	TLSProxy    bool
	Rewrite     bool
	MaxImageDim int
	Verbose     bool
	// InsecureUpstream disables upstream certificate verification. It is
	// intended only for local integration tests.
	InsecureUpstream bool
	Logf             func(string, ...any)
}

// Proxy handles HTTP/CONNECT and SOCKS5 streams coming from the device.
type Proxy struct {
	opts      Options
	ca        *CA
	transport *http.Transport
	stats     Stats

	blockMu   sync.RWMutex
	blocklist map[string]struct{}
	blocking  atomic.Bool
}

// New creates a proxy. ca may be nil in raw mode; it is required for TLSProxy.
func New(opts Options, ca *CA) *Proxy {
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	if opts.TLSProxy && ca == nil {
		opts.TLSProxy = false
	}
	p := &Proxy{opts: opts, ca: ca, blocklist: map[string]struct{}{}}
	p.transport = &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 20 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   20 * time.Second,
		ExpectContinueTimeout: 2 * time.Second,
		DisableCompression:    true,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: opts.InsecureUpstream},
	}
	return p
}

// SetBlocklist replaces the tracker/ad hostname set.
func (p *Proxy) SetBlocklist(d map[string]struct{}) {
	p.blockMu.Lock()
	defer p.blockMu.Unlock()
	p.blocklist = d
}

// SetBlocking toggles hostname blocking.
func (p *Proxy) SetBlocking(on bool) { p.blocking.Store(on) }

// Blocking reports whether hostname blocking is enabled.
func (p *Proxy) Blocking() bool { return p.blocking.Load() }

// StatsSnapshot returns live proxy telemetry.
func (p *Proxy) StatsSnapshot() StatsSnapshot { return p.stats.Snapshot() }

func (p *Proxy) blocked(hostport string) bool {
	if !p.blocking.Load() {
		return false
	}
	h := hostOnly(hostport)
	p.blockMu.RLock()
	defer p.blockMu.RUnlock()
	if _, ok := p.blocklist[h]; ok {
		return true
	}
	for d := range p.blocklist {
		if strings.HasSuffix(h, "."+d) {
			return true
		}
	}
	return false
}

// SetLogger installs a logger after construction.
func (p *Proxy) SetLogger(f func(string, ...any)) {
	if f != nil {
		p.opts.Logf = f
	}
}
