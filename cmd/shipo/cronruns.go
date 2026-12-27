package main

import (
	"fmt"
	"io"
	"strings"
	"time"
)

// cronRun is one run of a cron service (GET /v1/services/{id}/runs).
type cronRun struct {
	ID              string     `json:"id"`
	Trigger         string     `json:"trigger"` // schedule, manual
	State           string     `json:"state"`   // pending (no machine yet), running, succeeded, failed
	CreatedAt       time.Time  `json:"createdAt"`
	StartedAt       *time.Time `json:"startedAt"`
	FinishedAt      *time.Time `json:"finishedAt"`
	DurationSeconds *int64     `json:"durationSeconds"`
	PendingSince    *time.Time `json:"pendingSince"`
	Reason          string     `json:"reason"`
	NeverFits       bool       `json:"neverFits"`
	// The most memory the run used (its pod, from the metrics) and what it may use.
	PeakMemoryBytes  *int64 `json:"peakMemoryBytes"`
	MemoryLimitBytes *int64 `json:"memoryLimitBytes"`
}

// runNow starts a run of the folder's cron service now: shipo run. It takes no argument (its
// help is answered before, in main).
func runNow(args []string, w io.Writer) error {
	if len(args) > 0 {
		return fmt.Errorf("shipo run takes no argument (got %q): it runs this folder's cron service now", args[0])
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	var out struct{ Job, ID, Warning string }
	if err := c.do("POST", "/v1/services/"+l.ServiceID+"/run", nil, &out); err != nil {
		return err
	}
	id := out.ID
	if id == "" {
		id = out.Job // a server from before the runs
	}
	fmt.Fprintf(w, "✓ started %s; its state: shipo status, its output: shipo logs\n", id)
	if out.Warning != "" {
		fmt.Fprintf(w, "⚠ %s\n", out.Warning)
	}
	return nil
}

// printCronRuns lists a cron service's recent runs under shipo status. Nothing when the server
// does not know runs yet.
func printCronRuns(w io.Writer, c *client, serviceID string, svc service) {
	var out struct{ Runs []cronRun }
	if err := c.do("GET", "/v1/services/"+serviceID+"/runs", nil, &out); err != nil {
		if apiStatus(err) != 404 {
			fmt.Fprintf(w, "runs: not read (%v)\n", err)
		}
		return
	}
	writeCronRuns(w, out.Runs, svc, time.Now())
}

func writeCronRuns(w io.Writer, runs []cronRun, svc service, now time.Time) {
	fmt.Fprintln(w)
	if len(runs) == 0 {
		fmt.Fprintf(w, "no run in the last day (schedule %q, UTC; now: shipo run)\n", deref(svc.Schedule))
		return
	}
	fmt.Fprintln(w, "recent runs:")
	for i, r := range runs {
		if i == 8 {
			fmt.Fprintf(w, "  … %d more\n", len(runs)-i)
			break
		}
		icon := map[string]string{"pending": "⏳", "running": "▶", "succeeded": "✓", "failed": "✗"}[r.State]
		if icon == "" {
			icon = "·"
		}
		took := "-"
		switch {
		case r.State == "pending" && r.PendingSince != nil:
			took = "waiting " + roundDur(now.Sub(*r.PendingSince))
		case r.DurationSeconds != nil:
			took = roundDur(time.Duration(*r.DurationSeconds) * time.Second)
		}
		line := fmt.Sprintf("  %s %-9s %-8s %-9s %-14s", icon, r.State, r.Trigger, agoAt(r.CreatedAt, now), took)
		if p := peakText(r); p != "" {
			line += "  " + p
		}
		if r.Reason != "" {
			line += "  " + r.Reason
		}
		fmt.Fprintln(w, strings.TrimRight(line, " "))
	}
}

// peakText: "peak 3.1 GB of 4 GB" (so far while it runs), "" when nothing was measured.
func peakText(r cronRun) string {
	if r.PeakMemoryBytes == nil {
		return ""
	}
	out := "peak " + bytesText(*r.PeakMemoryBytes)
	if r.MemoryLimitBytes != nil && *r.MemoryLimitBytes > 0 {
		out += " of " + bytesText(*r.MemoryLimitBytes)
	}
	return out
}

// bytesText: 3.1 GB, 4 GB, 380 MB.
func bytesText(b int64) string {
	if b >= 1<<30 {
		return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(b)/(1<<30)), ".0") + " GB"
	}
	return fmt.Sprintf("%d MB", b>>20)
}

// roundDur: 45s, 12m, 1h05m.
func roundDur(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

// agoAt is ago against a given now (tests).
func agoAt(t, now time.Time) string {
	d := now.Sub(t).Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return t.Format("2006-01-02")
}
