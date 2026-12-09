package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"tetherback/internal/adblock"
	"tetherback/pkg/dnsproxy"

	"github.com/spf13/cobra"
)

func cmdDNS(cmd *cobra.Command, args []string) error {
	listen, _ := cmd.Flags().GetString("listen")
	upstream, _ := cmd.Flags().GetString("upstream")
	block, _ := cmd.Flags().GetString("block")
	useAdblock, _ := cmd.Flags().GetBool("adblock")
	blocked := map[string]struct{}{}
	if useAdblock {
		blocked = adblock.Domains()
	}
	for _, d := range strings.Split(block, ",") {
		d = strings.ToLower(strings.TrimSpace(d))
		if d != "" {
			blocked[d] = struct{}{}
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := dnsproxy.New(dnsproxy.Options{Listen: listen, Upstream: upstream, Block: blocked})
	fmt.Println(srv.Describe())
	return srv.Run(ctx)
}
