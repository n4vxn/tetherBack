package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"tetherback/internal/mux"
	"time"

	"github.com/spf13/cobra"
)

func waitStreamEOF(st *mux.Stream) ([]byte, error) {
	var out strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := st.Read(buf)
		if n > 0 {
			out.Write(buf[:n])
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return []byte(out.String()), nil
			}
			return []byte(out.String()), err
		}
	}
}

func cmdPushDeb(cmd *cobra.Command, args []string) error {
	c := &common
	pushOnly, _ := cmd.Flags().GetBool("push-only")
	dest, _ := cmd.Flags().GetString("dest")
	if len(args) < 1 {
		return errors.New("push-deb: .deb file required")
	}
	path := args[0]
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if hostLog != nil {
		hostLog.Printf("push-deb: %s", path)
	}
	conn, _, err := c.connect()
	if err != nil {
		return err
	}
	defer conn.Close()
	sess := mux.NewSession(conn, mux.RoleHost, func(s *mux.Stream) { _ = s.Close() }, nil)
	defer sess.Close()
	if err := handshake(context.Background(), sess, c.logger()); err != nil {
		return err
	}
	name := filepath.Base(path)
	mode := mux.ModeDeb
	target := name
	if pushOnly {
		mode = mux.ModeFile
		target = dest
		if target == "" {
			target = "/var/root/Media/Cydia/AutoInstall/" + name
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	s, err := sess.OpenStream(ctx, mode, target)
	if err != nil {
		return err
	}
	if _, err := io.Copy(s, f); err != nil {
		_ = s.Close()
		return err
	}
	_ = s.CloseWrite()
	out, err := waitStreamEOF(s)
	if len(out) > 0 {
		fmt.Print(string(out))
	}
	_ = s.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	fmt.Printf("\ninstalled %s (%d bytes)\n", name, st.Size())
	if hostLog != nil {
		hostLog.Printf("push-deb complete: %s (%d bytes)", name, st.Size())
	}
	return nil
}
