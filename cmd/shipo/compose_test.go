package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
)

const composePlanJSON = `{"dryRun":true,"project":"p1",
	"databases":[{"name":"db","slug":"db","engine":"postgres","image":"postgres:16"}],
	"services":[
		{"name":"web","slug":"web","image":"ghcr.io/acme/web:1.4","kind":"web","port":3000,"public":true,"address":"https://web-p1.shipo.app",
		 "volumes":[{"name":"uploads","mountPath":"/app/uploads","sizeGb":1}]},
		{"name":"api_v2","slug":"api-v2","image":"ghcr.io/acme/api","kind":"web","port":8000,"public":false,"address":"https://api-v2-p1.shipo.app"},
		{"name":"jobs","slug":"jobs","image":"ghcr.io/acme/jobs","kind":"worker","public":false}],
	"rewritten":[{"service":"web","variable":"DATABASE_URL","from":"postgres://app:••••@db:5432/app","to":"${{db.URL}}"}],
	"notes":["restart: ignored, Shipo restarts crashed services itself"],
	"warnings":["web: ports 443 ignored, only 3000 is served"],
	"rules":["image: → a Shipo service"],
	"next":"nothing was made: send the same file without dryRun to deploy it"}`

const composeMadeJSON = `{"project":"p1",
	"databases":[{"name":"db","slug":"db","id":"d1","engine":"postgres"}],
	"services":[
		{"name":"web","slug":"web","id":"s1","image":"ghcr.io/acme/web:1.4","deployment":"dep1","kind":"web","url":"https://web-p1.shipo.app","private":false,"internalUrl":"http://web:3000"},
		{"name":"api_v2","slug":"api-v2","id":"s2","image":"ghcr.io/acme/api","deployment":"dep2","kind":"web","url":"https://api-v2-p1.shipo.app","private":true,"internalUrl":"http://api-v2:8000"},
		{"name":"jobs","slug":"jobs","id":"s3","image":"ghcr.io/acme/jobs","deployment":"dep3","kind":"worker"}],
	"volumes":["uploads (web:/app/uploads)"],"rewritten":[],"notes":[],"warnings":[],
	"next":"the images start in a minute or two (databases first): shipo status, shipo logs SERVICE"}`

// fakeCompose answers the compose endpoint and records each request's dryRun.
func fakeCompose(t *testing.T, calls *[]bool) *client {
	return fakeLinked(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/projects/p1/compose" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			return
		}
		var in struct {
			Compose string
			DryRun  bool `json:"dryRun"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		if !strings.Contains(in.Compose, "services:") {
			t.Errorf("compose text not sent: %q", in.Compose)
		}
		*calls = append(*calls, in.DryRun)
		if in.DryRun {
			w.Write([]byte(composePlanJSON))
		} else {
			w.WriteHeader(201)
			w.Write([]byte(composeMadeJSON))
		}
	})
}

func writeCompose(t *testing.T) {
	os.WriteFile("compose.yaml", []byte("services:\n  web:\n    image: ghcr.io/acme/web:1.4\n"), 0o644)
}

func TestComposeDryRun(t *testing.T) {
	var calls []bool
	c := fakeCompose(t, &calls)
	writeCompose(t)
	var out bytes.Buffer
	if err := composeUp(&out, c, "p1", "compose.yaml", true, false, nil); err != nil {
		t.Fatal(err)
	}
	want := `Plan for project p1

databases (managed: Shipo's version, backups and credentials)
  db  postgres  instead of postgres:16

services
  web                 https://web-p1.shipo.app     ghcr.io/acme/web:1.4
  api_v2 (as api-v2)  private, http://api-v2:8000  ghcr.io/acme/api
  jobs                worker (no address)          ghcr.io/acme/jobs

volumes
  uploads  web:/app/uploads  1 GB

variables rewritten
  web  DATABASE_URL  postgres://app:••••@db:5432/app → ${{db.URL}}

notes
  · restart: ignored, Shipo restarts crashed services itself

warnings (read them before deploying)
  ⚠ web: ports 443 ignored, only 3000 is served

nothing was made: shipo up -f compose.yaml deploys it
`
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", out.String(), want)
	}
	if len(calls) != 1 || !calls[0] {
		t.Errorf("calls %v", calls)
	}
}

func TestComposeApply(t *testing.T) {
	var calls []bool
	c := fakeCompose(t, &calls)
	writeCompose(t)
	var out bytes.Buffer
	if err := composeUp(&out, c, "p1", "compose.yaml", false, true, nil); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || !calls[0] || calls[1] {
		t.Errorf("calls %v", calls)
	}
	for _, s := range []string{
		"✓ deployed into p1",
		"web     https://web-p1.shipo.app",
		"api-v2  private, https://api-v2-p1.shipo.app (shipo service open api-v2); inside: http://api-v2:8000",
		"jobs    worker (no address)",
		"db      postgres database",
		"volume uploads (web:/app/uploads)",
		"next: the images start",
	} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("missing %q in:\n%s", s, out.String())
		}
	}
}

func TestComposeConfirm(t *testing.T) {
	var calls []bool
	c := fakeCompose(t, &calls)
	writeCompose(t)
	var out bytes.Buffer
	// Nobody to ask, no --yes: the plan only.
	if err := composeUp(&out, c, "p1", "compose.yaml", false, false, nil); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Errorf("err %v", err)
	}
	// Asked, refused.
	if err := composeUp(&out, c, "p1", "compose.yaml", false, false, func(string) bool { return false }); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || !calls[0] || !calls[1] {
		t.Fatalf("calls %v", calls)
	}
	// Asked, accepted.
	if err := composeUp(&out, c, "p1", "compose.yaml", false, false, func(string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 4 || calls[3] {
		t.Errorf("calls %v", calls)
	}
}

func TestComposeError(t *testing.T) {
	c := fakeLinked(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		w.Write([]byte(`{"error":"web: build: is refused: deploy that folder with shipo up"}`))
	})
	writeCompose(t)
	var out bytes.Buffer
	err := composeUp(&out, c, "p1", "compose.yaml", false, true, nil)
	if err == nil || !strings.Contains(err.Error(), "build: is refused") {
		t.Errorf("err %v", err)
	}
}

func TestComposeHint(t *testing.T) {
	dir := t.TempDir()
	if composeHint(dir) != "" {
		t.Error("empty folder")
	}
	os.WriteFile(dir+"/docker-compose.yml", nil, 0o644)
	if f := composeHint(dir); f != "docker-compose.yml" {
		t.Errorf("got %q", f)
	}
	os.WriteFile(dir+"/package.json", nil, 0o644)
	if f := composeHint(dir); f != "" {
		t.Errorf("an app: got %q", f)
	}
}
