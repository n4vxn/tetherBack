package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"tetherback/internal/history"
)

func newHistoryCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "history",
		Aliases: []string{"sessions"},
		Short:   "Show recent tunnel sessions",
		Args:    cobra.NoArgs,
		RunE:    cmdHistory,
	}
	cmd.Flags().Bool("json", false, "print JSON")
	cmd.Flags().Int("limit", 20, "maximum entries to show (0 = all)")
	return cmd
}

func cmdHistory(cmd *cobra.Command, args []string) error {
	asJSON, _ := cmd.Flags().GetBool("json")
	limit, _ := cmd.Flags().GetInt("limit")
	store, err := history.Load()
	if err != nil {
		return err
	}
	entries := store.Entries()
	if limit > 0 && len(entries) > limit {
		entries = entries[:limit]
	}
	if asJSON {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(entries)
	}
	if len(entries) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), "no sessions recorded")
		return nil
	}
	w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "STARTED\tDEVICE\tDURATION\tDOWN\tUP\tBLOCKED\tENDED")
	for _, e := range entries {
		device := e.Device
		if device == "" {
			device = "unknown"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%d\t%s\n",
			e.Started.Local().Format("2006-01-02 15:04"),
			device,
			historyDuration(e.DurationValue()),
			historySize(e.BytesDown),
			historySize(e.BytesUp),
			e.Blocked,
			e.Ended.Local().Format("15:04"),
		)
	}
	return w.Flush()
}

func historyDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int64(d / time.Second)
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	if h > 0 {
		return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

func historySize(n int64) string {
	switch {
	case n < 1024:
		return strconv.FormatInt(n, 10) + " B"
	case n < 1024*1024:
		return fmt.Sprintf("%.0f KB", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	default:
		return fmt.Sprintf("%.2f GB", float64(n)/(1024*1024*1024))
	}
}
