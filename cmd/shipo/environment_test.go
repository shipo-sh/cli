package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestNewEnvironmentBody(t *testing.T) {
	b, err := newEnvironmentBody("try", "production", "", "anonymized", "24h")
	if err != nil || !reflect.DeepEqual(b, map[string]string{"name": "try", "from": "production", "gitBranch": "", "data": "anonymized", "expiresIn": "24h"}) {
		t.Errorf("got %v %v", b, err)
	}
	b, _ = newEnvironmentBody("staging", "production", "staging", "", "")
	if _, ok := b["data"]; ok {
		t.Errorf("no data: %v", b)
	}
	if _, err := newEnvironmentBody("x", "production", "", "some", ""); err == nil {
		t.Error("--data some accepted")
	}
}

func TestEnvironmentState(t *testing.T) {
	defer func(l *time.Location) { time.Local = l }(time.Local)
	time.Local = time.UTC
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	exp := now.Add(6*24*time.Hour + 23*time.Hour)
	e := environment{Services: 2, Databases: 1, Data: "anonymized", ExpiresAt: &exp}
	if got, want := e.state(now), "2 services, 1 database, anonymized data, deleted in 6d 23h (2026-12-23 09:00)"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
	soon := now.Add(90 * time.Minute)
	if got := expiresText(soon, now); !strings.HasPrefix(got, "deleted in 1h 30m") {
		t.Errorf("got %q", got)
	}
	if got := (environment{Services: 1, Data: "none"}).state(now); got != "1 service, 0 database" {
		t.Errorf("got %q", got)
	}
}

// TestEnvironmentNewWithData: --data and --expires reach the API, the expiry is printed.
func TestEnvironmentNewWithData(t *testing.T) {
	var got map[string]any
	fakeLinked(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/projects/p1/environments" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		data, _ := io.ReadAll(r.Body)
		json.Unmarshal(data, &got)
		w.WriteHeader(201)
		io.WriteString(w, `{"id":"p2","slug":"p1-try","data":"anonymized","expiresAt":"2026-12-17T10:00:00Z"}`)
	})
	if err := environmentCmd([]string{"new", "try", "--data", "anonymized", "--expires", "24h"}); err != nil {
		t.Fatal(err)
	}
	if got["data"] != "anonymized" || got["expiresIn"] != "24h" || got["name"] != "try" {
		t.Errorf("sent %v", got)
	}
}

func TestPrintAnonymization(t *testing.T) {
	var a anonymization
	body := `{"databases":[
		{"id":"d1","database":"main","columns":[
			{"schema":"public","table":"users","column":"email","type":"text","rule":"email","source":"detected"},
			{"schema":"billing","table":"accounts","column":"iban","type":"character varying","rule":"iban","source":"rule"}]},
		{"id":"d2","database":"events","columns":[],"error":"the database is not ready"}],
		"rules":[],"ruleNames":["email","name","keep"],"note":"Columns are found by their name and type."}`
	if err := json.Unmarshal([]byte(body), &a); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	printAnonymization(&out, a)
	want := `main
  COLUMN                 TYPE               RULE   FROM
  users.email            text               email  detected
  billing.accounts.iban  character varying  iban   rule

events
  ✗ the database is not ready

Columns are found by their name and type.
rules: email, name, keep
`
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", out.String(), want)
	}
}
