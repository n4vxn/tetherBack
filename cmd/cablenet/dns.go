package main

import (
	"cablenet/pkg/dnsproxy"
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
)

func cmdDNS(args []string) error {
	fs := flag.NewFlagSet("dns", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:53", "listen address")
	upstream := fs.String("upstream", "1.1.1.1:53", "upstream resolver")
	block := fs.String("block", "", "comma-separated domains to sinkhole")
	if err := fs.Parse(args); err != nil {
		return err
	}
	blocked := map[string]struct{}{}
	for _, d := range strings.Split(*block, ",") {
		d = strings.ToLower(strings.TrimSpace(d))
		if d != "" {
			blocked[d] = struct{}{}
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := dnsproxy.New(dnsproxy.Options{Listen: *listen, Upstream: *upstream, Block: blocked})
	fmt.Println(srv.Describe())
	return srv.Run(ctx)
}
