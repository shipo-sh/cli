package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
)

// captured runs f and returns what it printed on stdout.
func captured(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	done := make(chan string)
	go func() {
		data, _ := io.ReadAll(r)
		done <- string(data)
	}()
	defer func() { os.Stdout = old }()
	f()
	w.Close()
	os.Stdout = old
	return <-done
}

// TestUpMissingVariables: a 422 MISSING_VARIABLES gives the names, hints and the command to
// copy, and shipo up fails.
func TestUpMissingVariables(t *testing.T) {
	fakeLinked(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/services/s1":
			io.WriteString(w, `{"id":"s1","slug":"web"}`)
		case r.Method == "POST" && r.URL.Path == "/v1/services/s1/deployments":
			w.WriteHeader(422)
			io.WriteString(w, `{"code":"MISSING_VARIABLES","error":"MISSING_VARIABLES: shipo.toml requires …","message":"…",
				"missing":[{"name":"DATABASE_URL"},{"name":"NEXT_PUBLIC_API_URL","hint":"the API's public address"}]}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	})
	os.WriteFile("index.html", []byte("<h1>hi</h1>"), 0o644)
	var err error
	captured(t, func() { err = up(nil) })
	var me missingError
	if !errors.As(err, &me) {
		t.Fatalf("got %v", err)
	}
	want := `shipo.toml requires 2 variables this service does not have: nothing was built, a running version is not affected
    DATABASE_URL
    NEXT_PUBLIC_API_URL   the API's public address
  set them:
    shipo env set DATABASE_URL=… NEXT_PUBLIC_API_URL=…
  the build reads NEXT_PUBLIC_API_URL: give it to builds, as a build argument too:
    shipo env public --build NEXT_PUBLIC_API_URL
  then shipo up again`
	if err.Error() != want {
		t.Errorf("got\n%s\nwant\n%s", err, want)
	}
}

// TestAsMissing: other errors stay as they are.
func TestAsMissing(t *testing.T) {
	for _, err := range []error{
		errors.New("boom"),
		httpError{status: 422, msg: "bad", code: "OTHER", body: `{"missing":[{"name":"A"}]}`},
		httpError{status: 422, msg: "bad", code: missingVariablesCode, body: `{}`},
	} {
		if got := asMissing(err); got != err {
			t.Errorf("%v became %v", err, got)
		}
	}
}

func TestStatusMissingVariables(t *testing.T) {
	fakeLinked(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/services/s1":
			io.WriteString(w, `{"id":"s1","slug":"web","kind":"worker","replicas":1,"cpuMillis":1000,"memoryMb":512,
				"missingVariables":[{"name":"STRIPE_KEY","hint":"sk_live_… from Stripe"}]}`)
		case "/v1/services/s1/deployments":
			io.WriteString(w, `[]`)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	})
	out := captured(t, func() {
		if err := status(); err != nil {
			t.Error(err)
		}
	})
	want := "⚠ missing variable: shipo.toml requires it, the next deployment fails until it is set\n" +
		"  STRIPE_KEY   sk_live_… from Stripe\nset it:\n  shipo env set STRIPE_KEY=…\n"
	if !strings.Contains(out, want) {
		t.Errorf("got\n%s", out)
	}
}

func TestServiceListMissingVariables(t *testing.T) {
	fakeLinked(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `[{"id":"s1","slug":"web","kind":"worker"},
			{"id":"s2","slug":"api","kind":"worker","missingVariables":[{"name":"A"},{"name":"B","hint":"b"}]}]`)
	})
	out := captured(t, func() {
		if err := serviceCmd(nil); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(out, "api              worker   worker (no address)   ⚠ missing A, B\n") ||
		!strings.Contains(out, "shipo env --service NAME set") || strings.Contains(out, "web              worker   worker (no address)   ⚠") {
		t.Errorf("got\n%s", out)
	}
}

// TestBuildLine: only ==> Warning: lines change, and only with color.
func TestBuildLine(t *testing.T) {
	color, plain := buildLine(true), buildLine(false)
	w := "==> Warning: ARG NEXT_PUBLIC_URL has no value: …"
	if got := color(w); got != "\x1b[33m"+w+"\x1b[0m" {
		t.Errorf("color: %q", got)
	}
	for _, l := range []string{"#5 RUN npm ci", "  ==> Warning: indented", "==> Building", "warning: npm"} {
		if color(l) != l {
			t.Errorf("changed %q", l)
		}
	}
	if plain(w) != w {
		t.Errorf("plain changed %q", w)
	}
}

// TestDeploymentMissingVariables: a deployment failed for missing variables says so, without the
// logs hint.
func TestDeploymentMissingVariables(t *testing.T) {
	c := fakeLinked(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"id":"d1","status":"failed","error":"MISSING_VARIABLES: shipo.toml requires X, which this service does not have."}`)
	})
	var err error
	captured(t, func() { err = waitDeployment(c, link{ServiceID: "s1"}, "d1") })
	if err == nil || err.Error() != "deployment d1 failed: shipo.toml requires X, which this service does not have." {
		t.Errorf("got %v", err)
	}
}

func TestEnvPublic(t *testing.T) {
	var sent []map[string]any
	var paths []string
	fakeLinked(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			io.WriteString(w, `[{"id":"s1","slug":"web"},{"id":"s2","slug":"api"}]`)
			return
		}
		paths = append(paths, r.Method+" "+r.URL.Path)
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		sent = append(sent, body)
		io.WriteString(w, `{"variables":[{"key":"NEXT_PUBLIC_URL","value":"••••","scope":"runtime","visibility":"public"}],"warnings":[]}`)
	})
	out := captured(t, func() {
		if err := envCmd([]string{"public", "NEXT_PUBLIC_URL"}); err != nil {
			t.Error(err)
		}
		if err := envCmd([]string{"--service", "api", "public", "--build", "NEXT_PUBLIC_URL", "VITE_X"}); err != nil {
			t.Error(err)
		}
		if err := envCmd([]string{"--shared", "private", "K"}); err != nil {
			t.Error(err)
		}
	})
	want := []map[string]any{
		{"NEXT_PUBLIC_URL": map[string]any{"visibility": "public"}},
		{"NEXT_PUBLIC_URL": map[string]any{"visibility": "public", "scope": "build+runtime"}, "VITE_X": map[string]any{"visibility": "public", "scope": "build+runtime"}},
		{"K": map[string]any{"visibility": "secret"}},
	}
	if !reflect.DeepEqual(sent, want) {
		t.Errorf("sent %v", sent)
	}
	if want := []string{"PATCH /v1/services/s1/env", "PATCH /v1/services/s2/env", "PATCH /v1/projects/p1/env"}; !reflect.DeepEqual(paths, want) {
		t.Errorf("paths %v", paths)
	}
	for _, s := range []string{"NEXT_PUBLIC_URL=••••   (public)", "✓ NEXT_PUBLIC_URL is public", "NEXT_PUBLIC_URL is runtime only", "✓ K is secret"} {
		if !strings.Contains(out, s) {
			t.Errorf("no %q in\n%s", s, out)
		}
	}
	for _, args := range [][]string{{"public"}, {"public", "A=1"}, {"private", "--build", "A"}, {"--shared", "--service", "api", "public", "A"}} {
		if err := envCmd(args); err == nil {
			t.Errorf("%q: no error", args)
		}
	}
}

// TestEnvPublicHeld: an agent key's request is held; --no-wait prints the approval and returns.
func TestEnvPublicHeld(t *testing.T) {
	fakeLinked(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PATCH" {
			t.Errorf("unexpected %s %s (waited?)", r.Method, r.URL.Path)
		}
		w.WriteHeader(202)
		io.WriteString(w, `{"approval":{"id":"ap_1","summary":"make NEXT_PUBLIC_URL public","status":"pending"},"url":"https://console/approvals/ap_1"}`)
	})
	if err := envCmd([]string{"public", "--no-wait", "NEXT_PUBLIC_URL"}); err != nil {
		t.Fatal(err)
	}
}
