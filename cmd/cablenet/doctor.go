package main

import (
	"cablenet/internal/mux"
	"cablenet/pkg/installer"
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
)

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
