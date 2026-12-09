package main

import (
	"context"
	"fmt"
	"strings"
	"tetherback/internal/mux"
	"time"

	"github.com/spf13/cobra"
)

func cmdDevices(cmd *cobra.Command, args []string) error {
	c := &common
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

func cmdStatus(cmd *cobra.Command, args []string) error {
	c := &common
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
