package main

import (
	"cablenet/internal/mux"
	"cablenet/internal/urlutil"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

func cmdPushURL(cmd *cobra.Command, args []string) error {
	c := &common
	if len(args) < 1 {
		return errors.New("push-url: URL required")
	}
	url, err := urlutil.Normalize(args[0])
	if err != nil {
		return err
	}
	return sendControl(c, "openurl\t"+base64.StdEncoding.EncodeToString([]byte(url)))
}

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
