package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestResolveDatabase(t *testing.T) {
	dbs := `[{"id":"d1","slug":"main","engine":"postgres","status":"ready"},{"id":"d2","slug":"cache","engine":"redis","status":"ready"}]`
	c := fakeLinked(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, dbs)
	})
	_, l, _ := linked()
	d, err := resolveDatabase(c, l, "")
	if err != nil || d.ID != "d1" {
		t.Fatalf("only postgres: %v %v", d, err)
	}
	if d, err := resolveDatabase(c, l, "cache"); err != nil || d.ID != "d2" {
		t.Fatalf("named: %v %v", d, err)
	}
	dbs = `[{"id":"d1","slug":"main","engine":"postgres"},{"id":"d3","slug":"analytics","engine":"postgres"}]`
	if _, err := resolveDatabase(c, l, ""); err == nil || !strings.Contains(err.Error(), "main, analytics") {
		t.Fatalf("several: %v", err)
	}
	dbs = `[{"id":"d2","slug":"cache","engine":"redis"}]`
	if _, err := resolveDatabase(c, l, ""); err == nil || !strings.Contains(err.Error(), "no Postgres") {
		t.Fatalf("none: %v", err)
	}
}

// TestDBUserAdd: the name and --readonly are sent to the only Postgres, the reference is printed.
func TestDBUserAdd(t *testing.T) {
	var got map[string]any
	var path string
	fakeLinked(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/projects/p1/databases" {
			io.WriteString(w, `[{"id":"d1","slug":"main","engine":"postgres","status":"ready"}]`)
			return
		}
		path = r.Method + " " + r.URL.Path
		json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(202)
		io.WriteString(w, `{"databaseId":"d1","name":"reporting","readonly":true,"status":"creating","reference":"${{main.users.reporting.URL}}"}`)
	})
	if err := dbUserAdd([]string{"reporting", "--readonly", "--detach"}); err != nil {
		t.Fatal(err)
	}
	if path != "POST /v1/databases/d1/users" || got["name"] != "reporting" || got["readonly"] != true {
		t.Errorf("sent %s %v", path, got)
	}
	var out bytes.Buffer
	printUserReference(&out, "main", dbUser{Name: "reporting"})
	if !strings.Contains(out.String(), `shipo env set DATABASE_URL='${{main.users.reporting.URL}}'`) {
		t.Errorf("hint: %s", out.String())
	}
}

func TestWaitDBUser(t *testing.T) {
	var polls atomic.Int32
	c := fakeLinked(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/databases/d1/users" {
			t.Errorf("unexpected %s", r.URL.Path)
		}
		status, msg := "creating", `"waiting for the database"`
		if polls.Add(1) >= 3 {
			status, msg = "ready", "null"
		}
		io.WriteString(w, `[{"name":"other","status":"ready"},{"name":"reporting","status":"`+status+`","message":`+msg+`,"reference":"${{main.users.reporting.URL}}"}]`)
	})
	var out bytes.Buffer
	u, err := waitDBUser(c, &out, "d1", "reporting", time.Millisecond, 5*time.Second)
	if err != nil || u.Reference != "${{main.users.reporting.URL}}" {
		t.Fatalf("%v %v", u, err)
	}
	if strings.Count(out.String(), "waiting for the database") != 1 || !strings.Contains(out.String(), "✓ account reporting ready") {
		t.Errorf("got %q", out.String())
	}
}

// TestDBUserRemove: without --yes nor a terminal nothing is asked of the API; a 409 gives the server's words.
func TestDBUserRemove(t *testing.T) {
	var deletes int
	fakeLinked(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/projects/p1/databases" {
			io.WriteString(w, `[{"id":"d1","slug":"main","engine":"postgres","status":"ready"}]`)
			return
		}
		deletes++
		if r.Method != "DELETE" || r.URL.Path != "/v1/databases/d1/users/reporting" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(409)
		io.WriteString(w, `{"error":"account reporting is referenced by web.DATABASE_URL: change it first"}`)
	})
	defer func(f func(string) (bool, bool)) { confirm = f }(confirm)
	confirm = func(string) (bool, bool) { return false, false }
	if err := dbUserRemove([]string{"reporting", "main"}); err == nil || !strings.Contains(err.Error(), "--yes") || deletes != 0 {
		t.Fatalf("without --yes: %v (%d deletes)", err, deletes)
	}
	err := dbUserRemove([]string{"reporting", "main", "--yes"})
	if err == nil || !strings.Contains(err.Error(), "web.DATABASE_URL") {
		t.Fatalf("409: %v", err)
	}
}

func TestPrintDBUsers(t *testing.T) {
	msg := "waiting for the database"
	var out bytes.Buffer
	printDBUsers(&out, "main", []dbUser{
		{Name: "reporting", Readonly: true, Status: "ready", Reference: "${{main.users.reporting.URL}}"},
		{Name: "jobs", Status: "creating", Message: &msg, Reference: "${{main.users.jobs.URL}}"},
	})
	want := `  reporting  read-only   ready                                ${{main.users.reporting.URL}}
  jobs       read-write  creating (waiting for the database)  ${{main.users.jobs.URL}}
`
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", out.String(), want)
	}
	out.Reset()
	printDBUsers(&out, "main", nil)
	if !strings.Contains(out.String(), "no extra account") {
		t.Errorf("empty: %s", out.String())
	}
}
