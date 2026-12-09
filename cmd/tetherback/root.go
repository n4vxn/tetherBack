package main

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"tetherback/internal/config"
	"tetherback/internal/hostlog"
	"tetherback/internal/ui"
)

const version = "1.0"

// settings and hostLog are loaded once per command by the persistent pre-run hook.
var (
	settings *config.Store
	hostLog  *hostlog.Logger
)

func newRootCmd() *cobra.Command {
	common = commonFlags{port: 62080, httpPort: 8080, socks: 1080, timeout: 10 * time.Second}
	root := &cobra.Command{
		Use:           "tetherback",
		Short:         "USB reverse tethering and web modernizer for legacy iOS",
		Long:          "TetherBack gives a jailbroken 32-bit iOS 3.1 to 9.3.6 device internet over USB, with TLS modernization, compression, and image transcoding.",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			store, err := config.Load()
			settings = store
			if err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %v\n", err)
			}
			var logErr error
			hostLog, logErr = hostlog.OpenDefault()
			if logErr != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: host log unavailable: %v\n", logErr)
			}
			if hostLog != nil {
				hostLog.Printf("command: %s", cmd.CommandPath())
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if ui.TTY() {
				return cmdInteractive()
			}
			return cmdRun(cmd, nil)
		},
	}
	p := root.PersistentFlags()
	p.StringVar(&common.device, "device", "", "device UDID or usbmux device id")
	p.StringVar(&common.udid, "udid", "", "alias for --device")
	p.IntVar(&common.port, "port", 62080, "on-device tetherbackd USB port")
	p.IntVar(&common.httpPort, "http-port", 8080, "on-device HTTP proxy port")
	p.IntVar(&common.socks, "socks-port", 1080, "on-device SOCKS5 port")
	p.StringVar(&common.usbmux, "usbmux", "", "usbmuxd socket or host:port")
	p.StringVar(&common.direct, "direct", "", "dial tetherbackd directly (host:port)")
	p.DurationVar(&common.timeout, "timeout", 10*time.Second, "usbmux/connect timeout")
	p.BoolVar(&common.verbose, "verbose", false, "verbose logging")

	root.AddCommand(
		newRunCmd(),
		newStatusCmd(),
		newDevicesCmd(),
		newInstallCmd(),
		newDoctorCmd(),
		newDNSCmd(),
		newCACmd(),
		newConfigCmd(),
		newHistoryCmd(),
		newClipboardCmd(),
		newPushDebCmd(),
		newVersionCmd(),
	)
	return root
}

func newRunCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "run",
		Aliases: []string{"up"},
		Short:   "Start the USB tunnel and proxy",
		Args:    cobra.NoArgs,
		RunE:    cmdRun,
	}
	f := cmd.Flags()
	f.Bool("tls-proxy", false, "terminate modern TLS/HTTP2 and modernize content")
	f.String("ca-dir", "", "local CA directory")
	f.Int("max-image", 1600, "max image dimension (0 disables)")
	f.Bool("no-rewrite", false, "terminate TLS but do not rewrite content")
	f.Bool("no-reconnect", false, "exit when the USB connection drops")
	f.Bool("adblock", true, "block known ad/tracker hostnames")
	return cmd
}

func newStatusCmd() *cobra.Command {
	return &cobra.Command{Use: "status", Short: "Show device and daemon status", Args: cobra.NoArgs, RunE: cmdStatus}
}

func newDevicesCmd() *cobra.Command {
	return &cobra.Command{Use: "devices", Aliases: []string{"list"}, Short: "List attached devices", Args: cobra.NoArgs, RunE: cmdDevices}
}

func newInstallCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "install", Short: "Install TetherBack over USB", Args: cobra.NoArgs, RunE: cmdInstall}
	f := cmd.Flags()
	f.String("tier", "auto", "install tier: auto, ssh")
	f.String("ssh-password", "", "root SSH password")
	f.String("deb", "", "local .deb (default: embedded)")
	f.Bool("yes", false, "non-interactive")
	f.Bool("skip-preflight", false, "skip SSH target compatibility check")
	return cmd
}

func newDoctorCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "doctor", Short: "Run USB/proxy diagnostics", Args: cobra.NoArgs, RunE: cmdDoctor}
	cmd.Flags().Bool("probe-daemon", false, "open port 62080 (preempts a running session)")
	cmd.Flags().Bool("report", false, "print a sanitized Markdown bug report")
	cmd.Flags().Bool("save", false, "write the report to ~/.tetherback/report.md")
	cmd.Flags().Bool("copy", false, "copy the report to the host clipboard")
	cmd.Flags().String("ssh-password", "", "device root SSH password for report logs")
	return cmd
}

func newDNSCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "dns", Short: "Run the AAAA-suppressing DNS forwarder", Args: cobra.NoArgs, RunE: cmdDNS}
	f := cmd.Flags()
	f.String("listen", "127.0.0.1:53", "listen address")
	f.String("upstream", "1.1.1.1:53", "upstream resolver")
	f.String("block", "", "comma-separated domains to sinkhole")
	f.Bool("adblock", false, "use the bundled tracker/ad hostname list")
	return cmd
}

func newCACmd() *cobra.Command {
	ca := &cobra.Command{Use: "ca", Short: "Manage the local TLS CA"}
	exp := &cobra.Command{Use: "export", Args: cobra.NoArgs, RunE: cmdCA}
	exp.Flags().String("dir", "tetherback-ca", "output directory")
	exp.Flags().String("ca-dir", "", "local CA directory")
	ca.AddCommand(exp)
	return ca
}

func newClipboardCmd() *cobra.Command {
	return &cobra.Command{Use: "clipboard [TEXT]", Aliases: []string{"paste"}, Short: "Set the device clipboard", Args: cobra.ArbitraryArgs, RunE: cmdClipboard}
}

func newPushDebCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "push-deb FILE.deb", Aliases: []string{"deb"}, Short: "Push a deb to a running daemon", Args: cobra.ExactArgs(1), RunE: cmdPushDeb}
	cmd.Flags().Bool("push-only", false, "copy to Cydia AutoInstall instead of running dpkg")
	cmd.Flags().String("dest", "", "destination path for --push-only")
	return cmd
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{Use: "version", Short: "Print version", Args: cobra.NoArgs, Run: func(cmd *cobra.Command, args []string) {
		fmt.Println("tetherback", version)
	}}
}
