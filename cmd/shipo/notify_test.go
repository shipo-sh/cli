package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseKinds(t *testing.T) {
	k, err := parseKinds("service.down, service.slow,alerts.paused")
	if err != nil || strings.Join(k, ",") != "service.down,service.slow,alerts.paused" {
		t.Errorf("got %v %v", k, err)
	}
	if k, err := parseKinds(""); err != nil || k != nil {
		t.Errorf("empty: %v %v", k, err)
	}
	if _, err := parseKinds("service.dwn"); err == nil || !strings.Contains(err.Error(), "service.down") {
		t.Errorf("unknown: %v", err)
	}
}

func TestPrintChannels(t *testing.T) {
	var cs []channel
	body := `[
		{"id":"ch_1","type":"webhook","url":"https://hooks.slack.com/services/T0/B0/x","status":"active","kinds":["deploy.failed","service.down"]},
		{"id":"ch_2","type":"email","url":"mailto:ops@example.com","status":"pending","email":"ops@example.com","kinds":["service.down"]},
		{"id":"ch_3","type":"telegram","url":"telegram","status":"active","chat":"Ops team","kinds":["service.up"]},
		{"id":"ch_4","type":"telegram","url":"telegram","status":"broken","chat":"Hamdi","problem":"the bot was blocked","kinds":["service.errors"]}]`
	if err := json.Unmarshal([]byte(body), &cs); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	printChannels(&out, cs)
	want := `ch_1  webhook   active   hooks.slack.com
      deploy.failed, service.down
ch_2  email     pending  ops@example.com
      waiting for the link of the confirmation e-mail
      service.down
ch_3  telegram  active   Ops team
      service.up
ch_4  telegram  broken   Hamdi
      ✗ the bot was blocked (add it again, then rm this one)
      service.errors
`
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", out.String(), want)
	}
}

func fakeLinked(t *testing.T, h http.HandlerFunc) *client {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	t.Setenv("SHIPO_API", srv.URL)
	t.Setenv("SHIPO_TOKEN", "test")
	dir := t.TempDir()
	os.WriteFile(dir+"/.shipo.json", []byte(`{"project":"p1","service":"web","serviceId":"s1"}`), 0o644)
	wd, _ := os.Getwd()
	t.Cleanup(func() { os.Chdir(wd) })
	os.Chdir(dir)
	c, _, err := linked()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestWaitTelegram(t *testing.T) {
	var polls atomic.Int32
	c := fakeLinked(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/projects/p1/notifications" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		status, chat := "pending", ""
		if polls.Add(1) >= 2 {
			status, chat = "active", "Ops team"
		}
		json.NewEncoder(w).Encode([]channel{{ID: "ch_9", Type: "telegram", Status: status, Chat: chat}})
	})
	var out bytes.Buffer
	if err := waitTelegram(context.Background(), &out, c, "/v1/projects/p1/notifications", "ch_9", 10*time.Millisecond, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "✓ connected to Ops team") {
		t.Errorf("got %s", out.String())
	}

	// Ctrl-C: the channel stays pending, and the command says so.
	ctx, cancel := context.WithCancel(context.Background())
	polls.Store(-100)
	go func() { time.Sleep(30 * time.Millisecond); cancel() }()
	out.Reset()
	if err := waitTelegram(ctx, &out, c, "/v1/projects/p1/notifications", "ch_9", 10*time.Millisecond, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "stays pending") {
		t.Errorf("interrupted: %s", out.String())
	}
}

// TestNotifyAddEmail: --email sends the type and the address, and a pending answer says an e-mail was sent.
func TestNotifyAddEmail(t *testing.T) {
	var got map[string]any
	c := fakeLinked(t, func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		json.Unmarshal(data, &got)
		w.WriteHeader(201)
		io.WriteString(w, `{"id":"ch_5","type":"email","status":"pending","email":"ops@example.com","kinds":["service.down"]}`)
	})
	if err := notifyAdd(c, "/v1/projects/p1/notifications", []string{"--email", "ops@example.com", "--events", "service.down"}); err != nil {
		t.Fatal(err)
	}
	if got["type"] != "email" || got["email"] != "ops@example.com" || got["url"] != nil {
		t.Errorf("sent %v", got)
	}
	if err := notifyAdd(c, "/v1/projects/p1/notifications", []string{"--events", "nope", "--telegram"}); err == nil || !strings.Contains(err.Error(), "unknown event") {
		t.Errorf("bad kind: %v", err)
	}
	if err := notifyAdd(c, "/v1/projects/p1/notifications", []string{"https://x.example", "--telegram"}); err == nil {
		t.Error("URL and --telegram together were accepted")
	}
}
