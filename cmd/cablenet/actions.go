package main

import (
	"cablenet/internal/mux"
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

func cmdPushURL(args []string) error {
	fs := flag.NewFlagSet("push-url", flag.ContinueOnError)
	c := addCommon(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("push-url: URL required")
	}
	url := fs.Arg(0)
	if !strings.Contains(url, "://") {
		url = "http://" + url
	}
	return sendControl(c, "openurl\t"+base64.StdEncoding.EncodeToString([]byte(url)))
}

func cmdClipboard(args []string) error {
	fs := flag.NewFlagSet("clipboard", flag.ContinueOnError)
	c := addCommon(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	text := strings.Join(fs.Args(), " ")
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
