package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"time"

	"tetherback/internal/mux"
	"tetherback/internal/proxy"
	"tetherback/pkg/usbmux"
)

type commonFlags struct {
	device   string
	udid     string
	port     int
	httpPort int
	socks    int
	usbmux   string
	direct   string
	timeout  time.Duration
	verbose  bool
}

var common commonFlags

func (c *commonFlags) selector() string {
	if c.device != "" {
		return c.device
	}
	return c.udid
}

// selectorWithConfig prefers an explicit flag, then the last device used.
func (c *commonFlags) selectorWithConfig() string {
	if sel := c.selector(); sel != "" {
		return sel
	}
	if settings != nil {
		return settings.Get().LastDevice
	}
	return ""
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
	sel := c.selectorWithConfig()
	conn, dev, err := c.connectSelector(sel)
	if err != nil && sel != "" && c.selector() == "" {
		// A remembered device is a preference, not a requirement.
		return c.connectSelector("")
	}
	return conn, dev, err
}

func (c *commonFlags) connectSelector(selector string) (net.Conn, usbmux.Device, error) {
	if c.direct != "" {
		d := net.Dialer{Timeout: c.timeout}
		conn, err := d.Dial("tcp", c.direct)
		return conn, usbmux.Device{}, err
	}
	cl := c.client()
	dev, err := cl.Find(selector, false)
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
	return log.New(os.Stderr, "tetherback: ", log.Ltime|log.Lmicroseconds)
}

func (c *commonFlags) proxyOptions(tlsProxy, rewrite bool, maxImage int) proxy.Options {
	lg := c.logger()
	return proxy.Options{
		TLSProxy:    tlsProxy,
		Rewrite:     rewrite,
		MaxImageDim: maxImage,
		Verbose:     c.verbose,
		Logf: func(format string, args ...any) {
			if hostLog != nil {
				hostLog.Printf(format, args...)
			}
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
