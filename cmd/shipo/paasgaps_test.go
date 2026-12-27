package main

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"
)

// shipo db set NAME memory=2GB eviction=allkeys-lru: PATCH /v1/databases/{id}'s body, the bounds
// said before any request.
func TestDbSetPatchBody(t *testing.T) {
	got, err := dbSetPatch([]string{"memory=2GB", "eviction=allkeys-lru"})
	if err != nil || !reflect.DeepEqual(got, map[string]any{"memoryMb": 2048, "eviction": "allkeys-lru"}) {
		t.Errorf("%v %v", got, err)
	}
	if got, err := dbSetPatch([]string{"memory=512MB"}); err != nil || got["memoryMb"] != 512 {
		t.Errorf("%v %v", got, err)
	}
	for _, bad := range []string{"memory=128MB", "memory=16GB", "eviction=volatile-lru", "cpu=1", "memory"} {
		if _, err := dbSetPatch([]string{bad}); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if b := dbCreateBody("cache", "redis", 1, 1, true); b["cache"] != true {
		t.Errorf("--cache not sent: %v", b)
	}
	if b := dbCreateBody("db", "postgres", 1, 5, false); b["cache"] != nil {
		t.Errorf("cache sent without --cache: %v", b)
	}
	if memoryText(1536) != "1.5 GB" || memoryText(1024) != "1 GB" || memoryText(512) != "512 MB" {
		t.Error(memoryText(1536), memoryText(1024), memoryText(512))
	}
}

// shipo status: a cron run's peak memory against its limit.
func TestStatusCronRunPeak(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	peak, limit, secs := int64(3328599654), int64(4<<30), int64(600)
	var b bytes.Buffer
	sched := "0 3 * * *"
	writeCronRuns(&b, []cronRun{
		{ID: "s1-1", Trigger: "schedule", State: "succeeded", CreatedAt: now.Add(-time.Hour), DurationSeconds: &secs, PeakMemoryBytes: &peak, MemoryLimitBytes: &limit},
		{ID: "s1-0", Trigger: "schedule", State: "succeeded", CreatedAt: now.Add(-2 * time.Hour), DurationSeconds: &secs},
	}, service{Kind: "cron", Schedule: &sched}, now)
	out := b.String()
	if !strings.Contains(out, "10m00s          peak 3.1 GB of 4 GB") {
		t.Errorf("no peak:\n%s", out)
	}
	if strings.Count(out, "peak") != 1 {
		t.Errorf("a peak shown for a run without metrics:\n%s", out)
	}
	small := int64(380 << 20)
	if got := peakText(cronRun{PeakMemoryBytes: &small}); got != "peak 380 MB" {
		t.Errorf("%q", got)
	}
}

// shipo image login: the token from stdin only, sent to the service's registry-login; shown and
// removed by shipo image and shipo image logout.
func TestImageLoginCommands(t *testing.T) {
	h := newShipoHarness(t)
	out, code := h.run(t, "image", "login", "ghcr.io", "--username", "bot", "--password-stdin")
	if code != 0 || !strings.Contains(out, "pulls from") {
		t.Errorf("login: %d %s", code, out)
	}
	if got := h.take(); len(got) != 1 || got[0] != "PUT /v1/services/s1/registry-login" {
		t.Errorf("requests: %v", got)
	}
	out, code = h.run(t, "image", "login", "ghcr.io", "--username", "bot", "--password", "ghp_x")
	if code == 0 || !strings.Contains(out, "stdin only") {
		t.Errorf("a password argument: %d %s", code, out)
	}
	if got := h.take(); len(got) != 0 {
		t.Errorf("sent anyway: %v", got)
	}
	if _, code = h.run(t, "image", "logout"); code != 0 {
		t.Errorf("logout: %d", code)
	}
	if got := h.take(); len(got) != 1 || got[0] != "DELETE /v1/services/s1/registry-login" {
		t.Errorf("requests: %v", got)
	}
	if token, err := readSecretLine(strings.NewReader("ghp_abc\r\nrest")); err != nil || token != "ghp_abc" {
		t.Errorf("%q %v", token, err)
	}
	if _, err := readSecretLine(strings.NewReader("\n")); err == nil {
		t.Error("an empty token accepted")
	}
}
