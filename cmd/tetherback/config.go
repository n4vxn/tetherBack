package main

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"tetherback/internal/config"
)

func newConfigCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "config [show|set KEY VALUE]",
		Aliases: []string{"settings"},
		Short:   "Show or change saved TetherBack settings",
		Args:    cobra.ArbitraryArgs,
		RunE:    cmdConfig,
	}
}

func cmdConfig(cmd *cobra.Command, args []string) error {
	if len(args) == 0 || (len(args) == 1 && args[0] == "show") {
		return printConfig(cmd)
	}
	if len(args) != 3 || args[0] != "set" {
		return fmt.Errorf("usage: tetherback config [show] | config set KEY VALUE")
	}
	key := strings.ToLower(args[1])
	value := args[2]
	var err error
	switch key {
	case "adblock", "ad-block", "blocking":
		var on bool
		on, err = parseOnOff(value)
		if err == nil {
			err = settings.Update(func(c *config.Config) { c.AdBlock = on })
		}
	case "rewrite":
		var on bool
		on, err = parseOnOff(value)
		if err == nil {
			err = settings.Update(func(c *config.Config) { c.Rewrite = on })
		}
	case "tls-proxy", "tls":
		var on bool
		on, err = parseOnOff(value)
		if err == nil {
			err = settings.Update(func(c *config.Config) { c.TLSProxy = on })
		}
	case "max-image", "max_image":
		var n int
		n, err = strconv.Atoi(value)
		if err == nil && n < 0 {
			err = fmt.Errorf("max-image must be zero or positive")
		}
		if err == nil {
			err = settings.Update(func(c *config.Config) { c.MaxImage = n })
		}
	default:
		return fmt.Errorf("unknown setting %q (use adblock, rewrite, tls-proxy, max-image)", key)
	}
	if err != nil {
		return err
	}
	return printConfig(cmd)
}

func printConfig(cmd *cobra.Command) error {
	c := settings.Get()
	onOff := func(v bool) string {
		if v {
			return "on"
		}
		return "off"
	}
	image := "off"
	if c.MaxImage > 0 {
		image = strconv.Itoa(c.MaxImage) + " px"
	}
	fmt.Fprintf(cmd.OutOrStdout(), "adblock:    %s\n", onOff(c.AdBlock))
	fmt.Fprintf(cmd.OutOrStdout(), "tls-proxy:  %s\n", onOff(c.TLSProxy))
	fmt.Fprintf(cmd.OutOrStdout(), "rewrite:    %s\n", onOff(c.Rewrite))
	fmt.Fprintf(cmd.OutOrStdout(), "max-image:  %s\n", image)
	if c.LastDevice != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "last-device: %s (%s)\n", c.LastModel, c.LastDevice)
	}
	return nil
}

func parseOnOff(v string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "on", "true", "yes", "1":
		return true, nil
	case "off", "false", "no", "0":
		return false, nil
	}
	return false, fmt.Errorf("expected on or off, got %q", v)
}
