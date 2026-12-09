package main

import (
	"context"
	"fmt"
	"runtime"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"tetherback/internal/hostlog"
	"tetherback/internal/report"
	"tetherback/pkg/installer"
	"tetherback/pkg/usbmux"
)

type deviceView struct {
	Model      string
	UDID       string
	ID         string
	Connection string
}

func deviceViewFrom(d usbmux.Device) deviceView {
	return deviceView{
		Model:      d.Model(),
		UDID:       d.UDID,
		ID:         strconv.FormatUint(uint64(d.ID), 10),
		Connection: d.Connection,
	}
}

// buildReportText collects the report inputs and returns the Markdown report.
// It never prints or stores an SSH password.
func buildReportText(parent context.Context, c *commonFlags, dev deviceView, checks []string, sshPassword string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()

	cfg := settings.Get()
	hostPath := ""
	var hostLines []string
	if hostLog != nil {
		hostPath = hostLog.Path()
		hostLines = hostLog.Tail(40)
	} else if p, err := hostlog.DefaultPath(); err == nil {
		hostPath = p
	}

	profile := ""
	var deviceLogs []report.LogSection
	if dev.UDID != "" {
		dr, err := installer.CollectDeviceReport(ctx, c.client(), dev.UDID, sshPassword)
		if err != nil {
			profile = "Device profile/logs not collected: " + err.Error()
		} else {
			profile = fmt.Sprintf(
				"Model: %s\niOS: %s\nCPU: %s\nBuild: %s\ntetherbackd: %s\n\nscutil --proxy:\n%s",
				valueOr(dr.Target.ProductType, "unknown"),
				valueOr(dr.Target.ProductVersion, "unknown"),
				valueOr(dr.Target.CPUArchitecture, "unknown"),
				valueOr(dr.Target.BuildVersion, "unknown"),
				valueOr(dr.DaemonStatus, "not listed"),
				valueOr(dr.Proxy, "unavailable"),
			)
			deviceLogs = append(deviceLogs,
				report.LogSection{Name: "tetherbackd.log", Lines: dr.TetherbackdLog},
				report.LogSection{Name: "tweak.log", Lines: dr.TweakLog},
			)
		}
	} else {
		profile = "No USB device was selected."
	}

	text := report.Build(report.Input{
		Version:       version,
		GOOS:          runtime.GOOS,
		GOARCH:        runtime.GOARCH,
		USBMux:        c.client().Socket,
		HostLogPath:   hostPath,
		Config:        cfg,
		DeviceModel:   dev.Model,
		DeviceUDID:    dev.UDID,
		DeviceID:      dev.ID,
		Connection:    dev.Connection,
		DeviceProfile: profile,
		Checks:        checks,
		HostLog:       hostLines,
		DeviceLogs:    deviceLogs,
	})
	return text, nil
}

// emitDoctorReport prints and optionally saves/copies a report.
func emitDoctorReport(cmd *cobra.Command, c *commonFlags, dev deviceView, checks []string, sshPassword string, printReport, save, copyReport bool) error {
	text, err := buildReportText(context.Background(), c, dev, checks, sshPassword)
	if err != nil {
		return err
	}
	if printReport {
		fmt.Fprintln(cmd.OutOrStdout(), text)
	}
	var result error
	if save {
		if path, err := report.Save(text); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "report save failed: %v\n", err)
			result = err
		} else {
			fmt.Fprintf(cmd.ErrOrStderr(), "report saved: %s\n", path)
		}
	}
	if copyReport {
		if err := report.Copy(text); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "report clipboard copy failed: %v\n", err)
			if result == nil {
				result = err
			}
		} else {
			fmt.Fprintln(cmd.ErrOrStderr(), "report copied to clipboard")
		}
	}
	if hostLog != nil {
		hostLog.Printf("doctor report generated")
	}
	return result
}

func valueOr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
