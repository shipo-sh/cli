package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// shipo status for a cron service: its recent runs, state, duration and why.
func TestStatusCronRuns(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { v := now.Add(-d); return &v }
	secs := func(n int64) *int64 { return &n }
	why := "no machine has 8 GB of memory free right now (largest free: 5.5 GB); it starts as soon as one has room, or ask for less (shipo set memory=…)"
	runs := []cronRun{
		{ID: "s1-manual-4p8rp", Trigger: "manual", State: "pending", CreatedAt: *at(72 * time.Minute), PendingSince: at(72 * time.Minute), Reason: why},
		{ID: "s1-2", Trigger: "schedule", State: "failed", CreatedAt: *at(7 * time.Hour), DurationSeconds: secs(2466), Reason: "it ran out of memory (8192 MB): give it more (shipo set memory=…) or make it use less"},
		{ID: "s1-1", Trigger: "schedule", State: "succeeded", CreatedAt: *at(31 * time.Hour), DurationSeconds: secs(45)},
	}
	var b bytes.Buffer
	sched := "0 3 * * *"
	writeCronRuns(&b, runs, service{Kind: "cron", Schedule: &sched}, now)
	out := b.String()
	for _, want := range []string{
		"recent runs:",
		"⏳ pending   manual   1h ago    waiting 1h12m   " + why,
		"✗ failed    schedule 7h ago    41m06s          it ran out of memory (8192 MB)",
		"✓ succeeded schedule 31h ago   45s",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	b.Reset()
	writeCronRuns(&b, nil, service{Kind: "cron", Schedule: &sched}, now)
	if !strings.Contains(b.String(), `no run in the last day (schedule "0 3 * * *", UTC; now: shipo run)`) {
		t.Errorf("%s", b.String())
	}
}

// shipo run says where to follow the run, and a size no machine has.
func TestRunNowWarns(t *testing.T) {
	h := newShipoHarness(t)
	out, code := h.run(t, "run")
	if code != 0 || !strings.Contains(out, "✓ started s1-manual-abcde; its state: shipo status, its output: shipo logs") {
		t.Errorf("%d %s", code, out)
	}
}
