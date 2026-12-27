package main

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMain runs the real main when the test binary is started as shipo by runShipo.
func TestMain(m *testing.M) {
	if args := os.Getenv("SHIPO_TEST_RUN_MAIN"); args != "" {
		var list []string
		if err := json.Unmarshal([]byte(args), &list); err != nil {
			panic(err)
		}
		os.Args = append([]string{"shipo"}, list...)
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// shipoHarness: a folder linked to a service, a token, and an API that records every request.
type shipoHarness struct {
	dir, api string
	mu       sync.Mutex
	requests []string
}

func newShipoHarness(t *testing.T) *shipoHarness {
	h := &shipoHarness{dir: t.TempDir()}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.requests = append(h.requests, r.Method+" "+r.URL.Path)
		h.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/run"):
			w.WriteHeader(202)
			w.Write([]byte(`{"job":"s1-manual-abcde","id":"s1-manual-abcde"}`))
		default:
			w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	h.api = srv.URL
	if err := os.WriteFile(h.dir+"/.shipo.json", []byte(`{"project":"p1","service":"jobs","serviceId":"s1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return h
}

// run starts the test binary as shipo with args, in the linked folder; its output and exit code.
func (h *shipoHarness) run(t *testing.T, args ...string) (string, int) {
	t.Helper()
	b, _ := json.Marshal(args)
	// A command that waits (a stream, a browser, a prompt) is stopped: help never waits.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
	cmd.Dir = h.dir
	home := t.TempDir()
	cmd.Env = append(os.Environ(), "SHIPO_TEST_RUN_MAIN="+string(b), "SHIPO_API="+h.api, "SHIPO_TOKEN=shp_test",
		"SHIPO_NO_UPDATE_CHECK=1", "HOME="+home, "XDG_CONFIG_HOME="+home, "BROWSER=false", "SHIPO_NO_PROMPT=1")
	cmd.Stdin = strings.NewReader("y\nyes\n")
	out, err := cmd.CombinedOutput()
	code := 0
	if e, ok := err.(*exec.ExitError); ok {
		code = e.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return string(out), code
}

func (h *shipoHarness) take() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.requests
	h.requests = nil
	return r
}

// commandNames: every name main's switch dispatches on, read from main.go, so that a command added
// later is covered without touching this test.
func commandNames(t *testing.T) []string {
	f, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	ast.Inspect(f, func(n ast.Node) bool {
		fn, ok := n.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "main" {
			return true
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			sw, ok := n.(*ast.SwitchStmt)
			if !ok {
				return true
			}
			if id, isIdent := sw.Tag.(*ast.Ident); !isIdent || id.Name != "cmd" {
				return true
			}
			for _, st := range sw.Body.List {
				for _, e := range st.(*ast.CaseClause).List {
					if lit, ok := e.(*ast.BasicLit); ok {
						s, _ := strconv.Unquote(lit.Value)
						names = append(names, s)
					}
				}
			}
			return false
		})
		return false
	})
	if len(names) < 40 {
		t.Fatalf("only %d commands found in main.go's switch: %v", len(names), names)
	}
	return names
}

// Every command, and the subcommands that change something, answer -h, -help and --help with
// their help and do nothing else: no request, exit 0. (2026-12-27: shipo run --help started a run;
// before, shipo redeploy --help redeployed.)
func TestEveryCommandHelpDoesNothing(t *testing.T) {
	h := newShipoHarness(t)
	// The control: without --help, shipo run does reach the API (the harness would see a run).
	if out, code := h.run(t, "run"); code != 0 || !strings.Contains(out, "started s1-manual-abcde") {
		t.Fatalf("control run: %d %s", code, out)
	}
	if reqs := h.take(); len(reqs) != 1 || reqs[0] != "POST /v1/services/s1/run" {
		t.Fatalf("control run requests: %v", reqs)
	}
	var cases [][]string
	for _, name := range commandNames(t) {
		cases = append(cases, []string{name, "--help"}, []string{name, "-h"})
	}
	cases = append(cases,
		[]string{"redeploy", "-help"}, []string{"run", "--help", "now"},
		[]string{"env", "set", "A=1", "--help"}, []string{"env", "unset", "A", "-h"}, []string{"env", "import", ".env", "--help"},
		[]string{"env", "public", "NEXT_PUBLIC_X", "-h"}, []string{"db", "rm", "main", "-h"}, []string{"db", "user", "rotate", "u", "--help"},
		[]string{"project", "rm", "p", "--yes", "--help"}, []string{"service", "rm", "web", "--help"}, []string{"service", "private", "-h"},
		[]string{"volume", "wipe", "data", "-h"}, []string{"volume", "rm", "data", "--yes", "--help"}, []string{"domain", "add", "x.example", "--help"},
		[]string{"keys", "rm", "k", "--help"}, []string{"keys", "add", "laptop", "-h"}, []string{"approvals", "approve", "a1", "-h"},
		[]string{"plans", "apply", "p1", "--help"}, []string{"environment", "rm", "staging", "--yes", "-h"}, []string{"environment", "new", "staging", "--help"},
		[]string{"bucket", "delete", "b", "--help"}, []string{"notify", "rm", "n", "-h"}, []string{"notify", "test", "--help"},
		[]string{"members", "rm", "x@example.com", "--help"}, []string{"members", "invite", "x@example.com", "-h"},
		[]string{"scale", "3", "--help"}, []string{"rollback", "d1", "-h"}, []string{"set", "memory=8GB", "--help"},
		[]string{"up", "--yes", "-h"}, []string{"up", "-f", "compose.yaml", "--yes", "--help"}, []string{"login", "--token", "x", "--help"},
		[]string{"init", "p", "--cron", "0 3 * * *", "-h"}, []string{"git", "connect", "o/r", "--help"}, []string{"fork", "task", "--use", "-h"},
		[]string{"rehearse", "--help"}, []string{"workspace", "use", "me", "-h"}, []string{"upgrade", "--help"}, []string{"token", "-h"},
		[]string{"help", "run"},
	)
	for _, args := range cases {
		out, code := h.run(t, args...)
		if reqs := h.take(); len(reqs) > 0 {
			t.Errorf("shipo %s made requests: %v", strings.Join(args, " "), reqs)
		}
		if code != 0 || !strings.Contains(out, "shipo ") || strings.Contains(out, "✓") || strings.Contains(out, "✗") {
			t.Errorf("shipo %s: exit %d\n%s", strings.Join(args, " "), code, out)
		}
	}
	// The help is the command's own, not the whole usage.
	out, _ := h.run(t, "run", "--help")
	if !strings.Contains(out, "shipo run ") || strings.Contains(out, "shipo login") {
		t.Errorf("run's help:\n%s", out)
	}
	out, _ = h.run(t, "env", "set", "--help")
	if !strings.Contains(out, "--build-only") || strings.Contains(out, "shipo redeploy") {
		t.Errorf("env set's help:\n%s", out)
	}
	if out, _ := h.run(t, "redeploy", "--help"); !strings.Contains(out, "shipo redeploy ") {
		t.Errorf("redeploy's help:\n%s", out)
	}
	// After "--", -h belongs to the remote command (shipo ssh -- ls -h).
	if helpWanted([]string{"--", "ls", "-h"}) || !helpWanted([]string{"rm", "web", "--help"}) {
		t.Error("helpWanted")
	}
}

// shipo run refuses arguments instead of running anyway.
func TestRunRefusesArguments(t *testing.T) {
	h := newShipoHarness(t)
	out, code := h.run(t, "run", "nightly")
	if code == 0 || !strings.Contains(out, "shipo run takes no argument") || len(h.take()) != 0 {
		t.Errorf("exit %d, %s", code, out)
	}
}
