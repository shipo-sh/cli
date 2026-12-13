package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCronServiceName(t *testing.T) {
	for in, want := range map[string]string{
		"/api/cron/examples": "cron-examples", "/api/cron": "cron", "/api/crons/daily-digest": "cron-daily-digest",
		"/api/jobs/sync?full=1": "cron-jobs-sync", "/api/cron/Weekly_Report": "cron-weekly-report",
	} {
		if got := cronServiceName(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

func TestReadVercelConfig(t *testing.T) {
	dir := t.TempDir()
	if vc, err := readVercelConfig(dir); err != nil || len(vc.Crons) != 0 {
		t.Fatalf("no file: %+v %v", vc, err)
	}
	os.WriteFile(filepath.Join(dir, "vercel.json"), []byte(`{"$schema":"x","crons":[{"path":"/api/cron/a","schedule":"0 5 * * *"}],"redirects":[],"functions":{}}`), 0o644)
	vc, err := readVercelConfig(dir)
	if err != nil || len(vc.Crons) != 1 || vc.Crons[0].Schedule != "0 5 * * *" || strings.Join(vc.other, ",") != "functions,redirects" {
		t.Fatalf("%+v %v", vc, err)
	}
}

// TestImportVercel runs the whole import against a fake API and a fake vercel CLI.
func TestImportVercel(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	os.MkdirAll(bin, 0o755)
	// The fake vercel writes what "vercel env pull FILE" writes.
	os.WriteFile(filepath.Join(bin, "vercel"), []byte("#!/bin/sh\nprintf 'DATABASE_URL=\"postgres://x\"\\nCRON_SECRET=\"s3cret\"\\nVERCEL_URL=\"x.vercel.app\"\\nA=\"hidden-by-vercel\"\\nB=\"hidden-by-vercel\"\\nC=\"hidden-by-vercel\"\\n' > \"$3\"\n"), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	proj := filepath.Join(dir, "app")
	os.MkdirAll(filepath.Join(proj, ".vercel"), 0o755)
	os.WriteFile(filepath.Join(proj, ".vercel", "project.json"), []byte(`{"projectName":"ideajury"}`), 0o644)
	os.WriteFile(filepath.Join(proj, "vercel.json"), []byte(`{"crons":[{"path":"/api/cron/examples","schedule":"0 */6 * * *"}]}`), 0o644)

	var calls []string
	bodies := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		key := r.Method + " " + r.URL.Path
		calls = append(calls, key)
		bodies[key] += string(b)
		switch {
		case key == "POST /v1/projects":
			w.WriteHeader(201)
			io.WriteString(w, `{"id":"p1","slug":"ideajury"}`)
		case key == "POST /v1/projects/ideajury/services":
			w.WriteHeader(201)
			if strings.Contains(string(b), `"cron"`) {
				io.WriteString(w, `{"id":"s2","slug":"cron-examples"}`)
			} else {
				io.WriteString(w, `{"id":"s1","slug":"web"}`)
			}
		case key == "POST /v1/services/s2/deployments":
			w.WriteHeader(201)
			io.WriteString(w, `{"id":"d1"}`)
		default:
			io.WriteString(w, `{}`)
		}
	}))
	defer srv.Close()
	t.Setenv("SHIPO_API", srv.URL)
	t.Setenv("SHIPO_TOKEN", "test")
	t.Setenv("SHIPO_NO_PROMPT", "1")
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	os.Chdir(proj)

	if err := importVercel(nil); err != nil {
		t.Fatal(err)
	}
	env := bodies["PATCH /v1/services/s1/env"]
	if !strings.Contains(env, "DATABASE_URL") || !strings.Contains(env, "CRON_SECRET") || strings.Contains(env, "VERCEL_URL") {
		t.Errorf("web variables: %s", env)
	}
	if strings.Contains(env, "hidden-by-vercel") {
		t.Errorf("stand-ins sent: %s", env)
	}
	cronEnv := bodies["PATCH /v1/services/s2/env"]
	if !strings.Contains(cronEnv, `${{web.URL}}/api/cron/examples`) || !strings.Contains(cronEnv, `${{web.CRON_SECRET}}`) || strings.Contains(cronEnv, "s3cret") {
		t.Errorf("cron variables: %s", cronEnv)
	}
	if !strings.Contains(bodies["POST /v1/services/s2/deployments"], "curlimages/curl") {
		t.Errorf("cron image: %v", calls)
	}
	if data, _ := os.ReadFile(".shipo.json"); !strings.Contains(string(data), `"s1"`) {
		t.Errorf("link: %s", data)
	}
}

func TestPlaceholders(t *testing.T) {
	env := map[string]string{"A": "same-value", "B": "same-value", "C": "same-value", "D": "", "E": "true", "F": "true", "G": "true", "H": "real"}
	got := placeholders(env, []string{"A", "B", "C", "D", "E", "F", "G", "H"})
	if strings.Join(got, ",") != "A,B,C,D" {
		t.Fatalf("%v", got)
	}
}

// TestInitHTTPKeepsLink: a cron job made from the app's folder leaves the folder on the app, and
// takes the app's CRON_SECRET by reference.
func TestInitHTTPKeepsLink(t *testing.T) {
	bodies := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		key := r.Method + " " + r.URL.Path
		bodies[key] += string(b)
		switch key {
		case "POST /v1/projects":
			w.WriteHeader(409)
		case "POST /v1/projects/ideajury/services":
			w.WriteHeader(201)
			io.WriteString(w, `{"id":"s2","slug":"ping"}`)
		case "GET /v1/projects/ideajury/env":
			io.WriteString(w, `{}`)
		case "GET /v1/services/s1/env":
			io.WriteString(w, `{"CRON_SECRET":"x"}`)
		default:
			io.WriteString(w, `{}`)
		}
	}))
	defer srv.Close()
	t.Setenv("SHIPO_API", srv.URL)
	t.Setenv("SHIPO_TOKEN", "test")
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	os.Chdir(t.TempDir())
	os.WriteFile(".shipo.json", []byte(`{"project":"ideajury","service":"web","serviceId":"s1"}`), 0o644)
	if err := initCmd([]string{"ideajury", "--service", "ping", "--cron", "*/5 * * * *", "--http", "${{web.URL}}/api/cron/x"}); err != nil {
		t.Fatal(err)
	}
	if l, _ := readLink(); l.ServiceID != "s1" {
		t.Errorf("relinked to %+v", l)
	}
	if env := bodies["PATCH /v1/services/s2/env"]; !strings.Contains(env, "${{web.CRON_SECRET}}") || !strings.Contains(env, "CRON_URL") {
		t.Errorf("cron variables: %s", env)
	}
}
