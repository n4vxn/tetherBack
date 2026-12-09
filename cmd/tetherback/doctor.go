package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"tetherback/internal/mux"
	"time"

	"github.com/spf13/cobra"
)

func cmdDoctor(cmd *cobra.Command, args []string) error {
	c := &common
	probeDaemon, _ := cmd.Flags().GetBool("probe-daemon")
	reportFlag, _ := cmd.Flags().GetBool("report")
	saveFlag, _ := cmd.Flags().GetBool("save")
	copyFlag, _ := cmd.Flags().GetBool("copy")
	sshPassword, _ := cmd.Flags().GetString("ssh-password")
	reportMode := reportFlag || saveFlag || copyFlag

	failures := 0
	var lines []string
	ok := func(name, detail string) {
		lines = append(lines, fmt.Sprintf("[ ok ] %-18s %s", name, detail))
		if !reportMode {
			fmt.Println(lines[len(lines)-1])
		}
	}
	warn := func(name, detail string) {
		lines = append(lines, fmt.Sprintf("[warn] %-18s %s", name, detail))
		if !reportMode {
			fmt.Println(lines[len(lines)-1])
		}
	}
	fail := func(name, detail string) {
		failures++
		lines = append(lines, fmt.Sprintf("[fail] %-18s %s", name, detail))
		if !reportMode {
			fmt.Println(lines[len(lines)-1])
		}
	}
	emit := func(dev deviceView) error {
		return emitDoctorReport(cmd, c, dev, lines, sshPassword, reportFlag, saveFlag, copyFlag)
	}

	cl := c.client()
	devs, err := cl.ListDevices()
	if err != nil {
		fail("usbmuxd", err.Error())
		if reportMode {
			return emit(deviceView{})
		}
		return fmt.Errorf("doctor: usbmuxd unavailable")
	}
	ok("usbmuxd", fmt.Sprintf("%s (%d device(s))", cl.Socket, len(devs)))
	sel := c.selectorWithConfig()
	dev, err := cl.Find(sel, false)
	if err != nil && sel != "" && c.selector() == "" {
		dev, err = cl.Find("", false)
	}
	if err != nil {
		fail("device", err.Error())
		if reportMode {
			return emit(deviceView{})
		}
		return fmt.Errorf("doctor: no usable device")
	}
	view := deviceViewFrom(dev)
	if !dev.IsUSB() {
		fail("device", "connected over "+dev.Connection+", not USB")
	} else {
		ok("device", dev.DebugString())
	}
	// SSH on port 22 is the installation transport.
	if conn, err := cl.Connect(dev.ID, 22); err != nil {
		fail("ssh", "port 22 unavailable ("+err.Error()+"); install requires USB SSH")
	} else {
		conn.Close()
		ok("ssh", "port 22 reachable")
	}

	// Local proxy on the device (port 8080).
	if conn, err := cl.Connect(dev.ID, uint16(c.httpPort)); err != nil {
		fail("proxy", err.Error())
	} else {
		_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
		fmt.Fprintf(conn, "GET http://tetherback.test/ HTTP/1.1\r\nHost: tetherback.test\r\nConnection: close\r\n\r\n")
		body, _ := io.ReadAll(io.LimitReader(conn, 64<<10))
		conn.Close()
		if strings.Contains(string(body), "200 OK") && strings.Contains(strings.ToLower(string(body)), "tetherback") {
			ok("proxy", "HTTP through 127.0.0.1:8080 works")
		} else {
			fail("proxy", "unexpected response; is `tetherback run --tls-proxy` running?")
		}
	}

	if probeDaemon {
		warn("daemon", "probing 62080 will preempt an active tetherback run")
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

	if reportMode {
		if err := emit(view); err != nil {
			return err
		}
		if failures > 0 {
			return fmt.Errorf("doctor: %d check(s) failed", failures)
		}
		return nil
	}
	if failures > 0 {
		return fmt.Errorf("doctor: %d check(s) failed", failures)
	}
	return nil
}
