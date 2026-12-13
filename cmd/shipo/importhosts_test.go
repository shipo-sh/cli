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

func TestCronLine(t *testing.T) {
	for in, want := range map[string][2]string{
		"*/5 * * * * rake jobs:run":      {"*/5 * * * *", "rake jobs:run"},
		"0 3 * * 1   bin/report --all  ": {"0 3 * * 1", "bin/report --all"},
		"@daily node cleanup.js":         {"@daily", "node cleanup.js"},
		"0 0\t* * * $ROOT/bin/job":       {"0 0 * * *", "$ROOT/bin/job"},
	} {
		sch, cmd, ok := cronLine(in)
		if !ok || sch != want[0] || cmd != want[1] {
			t.Errorf("%q: %q %q %v", in, sch, cmd, ok)
		}
	}
	if _, _, ok := cronLine("* * * *"); ok {
		t.Error("too short accepted")
	}
}

// TestImportHeroku runs shipo import heroku against a fake API and a fake heroku CLI.
func TestImportHeroku(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	os.MkdirAll(bin, 0o755)
	os.WriteFile(filepath.Join(bin, "heroku"), []byte("#!/bin/sh\necho '{\"DATABASE_URL\":\"postgres://h\",\"SECRET_KEY_BASE\":\"abc\",\"DYNO\":\"web.1\",\"PORT\":\"5000\"}'\n"), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	proj := filepath.Join(dir, "shop")
	os.MkdirAll(proj, 0o755)
	os.WriteFile(filepath.Join(proj, "Procfile"), []byte("web: bundle exec puma -C config/puma.rb\nworker: bundle exec sidekiq\nrelease: bin/rails db:migrate\n"), 0o644)

	bodies := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		key := r.Method + " " + r.URL.Path
		bodies[key] += string(b) + "\n"
		switch key {
		case "POST /v1/projects":
			w.WriteHeader(201)
			io.WriteString(w, `{"id":"p1","slug":"shop"}`)
		case "POST /v1/projects/shop/services":
			w.WriteHeader(201)
			if strings.Contains(string(b), `"worker"`) {
				io.WriteString(w, `{"id":"s2","slug":"worker"}`)
			} else {
				io.WriteString(w, `{"id":"s1","slug":"web"}`)
			}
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

	if err := importCmd([]string{"heroku"}); err != nil {
		t.Fatal(err)
	}
	web := bodies["PATCH /v1/services/s1"]
	if !strings.Contains(web, "puma") || !strings.Contains(web, "db:migrate") {
		t.Errorf("web settings: %s", web)
	}
	env := bodies["PATCH /v1/services/s1/env"]
	if !strings.Contains(env, "SECRET_KEY_BASE") || strings.Contains(env, "DYNO") || strings.Contains(env, `"PORT"`) {
		t.Errorf("web variables: %s", env)
	}
	worker := bodies["PATCH /v1/services/s2"]
	if !strings.Contains(worker, "sidekiq") || !strings.Contains(worker, `"imageFrom":"web"`) {
		t.Errorf("worker settings: %s", worker)
	}
	if wenv := bodies["PATCH /v1/services/s2/env"]; !strings.Contains(wenv, "${{web.SECRET_KEY_BASE}}") || strings.Contains(wenv, "abc") {
		t.Errorf("worker variables: %s", wenv)
	}
}

func TestRailwayPrivate(t *testing.T) {
	env := map[string]string{
		"DATABASE_URL":        "postgresql://u:p@postgres.railway.internal:5432/railway",
		"DATABASE_PUBLIC_URL": "postgresql://u:p@trolley.proxy.rlwy.net:41234/railway",
		"REDIS_URL":           "redis://default:p@redis.railway.internal:6379",
		"API_URL":             "https://example.com",
	}
	notes := railwayPrivate(env)
	if env["DATABASE_URL"] != env["DATABASE_PUBLIC_URL"] || len(notes) != 2 || !strings.Contains(notes[1], "REDIS_URL") {
		t.Fatalf("%v %v", env, notes)
	}
}
