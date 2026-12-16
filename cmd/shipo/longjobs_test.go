package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseTimeoutAndScratch(t *testing.T) {
	for in, want := range map[string]int{"8h": 28800, "90m": 5400, "1h30m": 5400, "3600": 3600, "": 0, "0": 0} {
		if got, err := parseTimeout(in); err != nil || got != want {
			t.Errorf("timeout %q: %d, %v (want %d)", in, got, err, want)
		}
	}
	for _, in := range []string{"soon", "-1h", "1.5s"} {
		if _, err := parseTimeout(in); err == nil {
			t.Errorf("timeout %q accepted", in)
		}
	}
	for in, want := range map[string]int{"20GB": 20, "20G": 20, "20": 20, "20gb": 20, "0": 0, "": 0} {
		if got, err := parseScratch(in); err != nil || got != want {
			t.Errorf("scratch %q: %d, %v (want %d)", in, got, err, want)
		}
	}
	for _, in := range []string{"20MB", "big", "1.5GB", "-2"} {
		if _, err := parseScratch(in); err == nil {
			t.Errorf("scratch %q accepted", in)
		}
	}
	eight, twenty := int32(28800), int32(20)
	s := service{Kind: "cron", TimeoutSeconds: &eight, ScratchGB: &twenty}
	if got := s.timeout(); got != "timeout: 8h per run" {
		t.Errorf("timeout: %s", got)
	}
	if got := (service{Kind: "cron"}).timeout(); !strings.Contains(got, "1h per run (the default)") {
		t.Errorf("default timeout: %s", got)
	}
	if got := s.scratch(); !strings.HasPrefix(got, "scratch: 20 GB at /work") {
		t.Errorf("scratch: %s", got)
	}
	if got := shortDuration(5400 * time.Second); got != "1h30m" {
		t.Errorf("1h30m: %s", got)
	}
}

// TestSetTimeoutScratch: shipo set timeout=8h scratch=20GB sends seconds and GB in one PATCH.
func TestSetTimeoutScratch(t *testing.T) {
	var patch map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PATCH" && r.URL.Path == "/v1/services/s1" {
			json.NewDecoder(r.Body).Decode(&patch)
		}
		io.WriteString(w, `{"id":"s1","slug":"sync","kind":"cron","timeoutSeconds":28800,"scratchGb":20}`)
	}))
	defer srv.Close()
	linkedDir(t, srv.URL)
	if err := setCmd([]string{"timeout=8h", "scratch=20GB"}); err != nil {
		t.Fatal(err)
	}
	if patch["timeoutSeconds"] != float64(28800) || patch["scratchGb"] != float64(20) || len(patch) != 2 {
		t.Errorf("patch: %v", patch)
	}
	if err := setCmd([]string{"timeout=", "scratch=0"}); err != nil {
		t.Fatal(err)
	}
	if patch["timeoutSeconds"] != float64(0) || patch["scratchGb"] != float64(0) {
		t.Errorf("reset: %v", patch)
	}
}

func TestEgressIPs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/egress-ips" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `{"ipv4":["51.38.1.2","51.38.1.3"],"ipv6":["2001:41d0::1"],"source":"nodes","stable":"These are the cluster's machines."}`)
	}))
	defer srv.Close()
	t.Setenv("SHIPO_API", srv.URL)
	t.Setenv("SHIPO_TOKEN", "test")
	var out, errOut bytes.Buffer
	if err := egressCmd(nil, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if out.String() != "51.38.1.2\n51.38.1.3\n2001:41d0::1\n" {
		t.Errorf("stdout: %q", out.String())
	}
	if errOut.String() != "\nThese are the cluster's machines.\n" {
		t.Errorf("stderr: %q", errOut.String())
	}
}

// importServer answers the import status with each of states in turn (the last one repeated).
func importServer(t *testing.T, states ...string) *httptest.Server {
	var mu sync.Mutex
	i := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/v1/databases/d1/import" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, states[min(i, len(states)-1)])
		i++
	}))
	t.Cleanup(srv.Close)
	return srv
}

func fastPolls(t *testing.T) {
	p, b, l, f := pollEvery, bytesEvery, dbReadyLimit, pollFailLimit
	pollEvery, bytesEvery, dbReadyLimit, pollFailLimit = time.Millisecond, time.Hour, 50*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { pollEvery, bytesEvery, dbReadyLimit, pollFailLimit = p, b, l, f })
}

func TestFollowImportProgress(t *testing.T) {
	fastPolls(t)
	srv := importServer(t,
		`{"status":"running","log":"","message":"connecting to the source","progress":{"phase":"connecting"}}`,
		`{"status":"running","message":"copying table 12 of 40 (public.vehicles), 3.2 GB of about 18 GB written","progress":{"phase":"copying","tables":12,"tablesTotal":40,"table":"public.vehicles","bytes":3435973837,"bytesTotal":19327352832}}`,
		// Only the bytes moved: no new line before bytesEvery.
		`{"status":"running","message":"copying table 12 of 40 (public.vehicles), 3.3 GB of about 18 GB written","progress":{"phase":"copying","tables":12,"tablesTotal":40,"table":"public.vehicles","bytes":3543348019,"bytesTotal":19327352832}}`,
		`{"status":"running","progress":{"phase":"copying","tables":13,"tablesTotal":40,"table":"public.parts","bytes":4294967296,"bytesTotal":19327352832}}`,
		`{"status":"succeeded","log":"copied: 40 tables, 18 GB","startedAt":"2026-12-16T08:00:00Z","finishedAt":"2026-12-16T10:14:05Z"}`,
	)
	c := &client{api: srv.URL, token: "t"}
	var out bytes.Buffer
	if err := followImport(context.Background(), &out, c, "d1", "main", "", true); err != nil {
		t.Fatal(err)
	}
	want := `  connecting to the source
  copying table 12 of 40 (public.vehicles), 3.2 GB of about 18 GB written
  copying table 13/40 public.parts — 4.0 GB of ~18.0 GB
  │ copied: 40 tables, 18 GB
✓ main holds the copy (in 2h14m5s)
`
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", out.String(), want)
	}
}

func TestFollowImportFailedAndNone(t *testing.T) {
	fastPolls(t)
	srv := importServer(t, `{"status":"failed","log":"pg_dump: error: connection refused","message":"the copy failed, nothing was kept: connection refused. If the source has a firewall, let Shipo's outgoing addresses in"}`)
	c := &client{api: srv.URL, token: "t"}
	var out bytes.Buffer
	err := followImport(context.Background(), &out, c, "d1", "main", "", false)
	if err == nil || !strings.Contains(err.Error(), "firewall") || !strings.Contains(out.String(), "│ pg_dump: error") {
		t.Errorf("failed: %v\n%s", err, out.String())
	}

	srv = importServer(t, `{"status":"none"}`)
	c = &client{api: srv.URL, token: "t"}
	err = followImport(context.Background(), &out, c, "d1", "main", "", false)
	if err == nil || !strings.Contains(err.Error(), "no copy into main yet") {
		t.Errorf("none: %v", err)
	}
}

// TestFollowImportInterrupted: Ctrl-C stops following and says how to pick it up again.
func TestFollowImportInterrupted(t *testing.T) {
	fastPolls(t)
	srv := importServer(t, `{"status":"running","message":"copying table 1 of 40 (a)","progress":{"phase":"copying","tables":1,"tablesTotal":40,"table":"a"}}`)
	c := &client{api: srv.URL, token: "t"}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	var out bytes.Buffer
	err := followImport(ctx, &out, c, "d1", "main", "shipo db link main --var DATABASE_URL", true)
	var code exitStatus
	if !errors.As(err, &code) || code != 130 {
		t.Fatalf("got %v", err)
	}
	for _, want := range []string{"the copy goes on in Shipo", "shipo db import main --status", "shipo logs --db main", "once it is done: shipo db link main --var DATABASE_URL"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
}

// TestWaitDatabaseMessages: the reason it waits is printed once per change; giving up names the
// commands to run once it is ready.
func TestWaitDatabaseMessages(t *testing.T) {
	fastPolls(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"id":"d1","slug":"main","status":"creating","message":"waiting for disk: no room on any node"}`)
	}))
	defer srv.Close()
	c := &client{api: srv.URL, token: "t"}
	var out bytes.Buffer
	err := waitDatabaseTo(&out, c, "d1", "shipo db import main --from web.DATABASE_URL && shipo db link main --var DATABASE_URL")
	if err == nil || !strings.Contains(err.Error(), "(waiting for disk: no room on any node)") ||
		!strings.Contains(err.Error(), "once it is ready: shipo db import main --from web.DATABASE_URL && shipo db link main --var DATABASE_URL") {
		t.Fatalf("got %v", err)
	}
	if strings.Count(out.String(), "waiting for disk") != 1 {
		t.Errorf("message printed more than once:\n%s", out.String())
	}

	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"id":"d1","slug":"main","status":"ready"}`)
	}))
	defer srv2.Close()
	out.Reset()
	if err := waitDatabaseTo(&out, &client{api: srv2.URL, token: "t"}, "d1", ""); err != nil || !strings.Contains(out.String(), "✓ database ready") {
		t.Errorf("ready: %v %q", err, out.String())
	}
}

// linkedDir runs the test in a folder linked to project p1, service web (s1), against api.
func linkedDir(t *testing.T, api string) {
	t.Setenv("SHIPO_API", api)
	t.Setenv("SHIPO_TOKEN", "test")
	dir := t.TempDir()
	os.WriteFile(dir+"/.shipo.json", []byte(`{"project":"p1","service":"web","serviceId":"s1"}`), 0o644)
	t.Chdir(dir)
}
