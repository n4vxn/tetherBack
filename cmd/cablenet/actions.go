package main

import (
	"cablenet/internal/mux"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

func cmdClipboard(cmd *cobra.Command, args []string) error {
	c := &common
	text := strings.Join(args, " ")
	if text == "" {
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		text = string(b)
	}
	return sendControl(c, "clipboard\t"+base64.StdEncoding.EncodeToString([]byte(text)))
}

func cmdFixSafari(cmd *cobra.Command, args []string) error {
	return sendControl(&common, "restartsafari\t")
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
