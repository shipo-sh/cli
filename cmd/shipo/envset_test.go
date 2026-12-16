package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestEnvSetPatch(t *testing.T) {
	files := map[string]string{"/home/me/.npmrc": "//registry.npmjs.org/:_authToken=x\n"}
	read := func(p string) ([]byte, error) {
		if v, ok := files[p]; ok {
			return []byte(v), nil
		}
		return nil, errors.New("no file " + p)
	}
	for _, c := range []struct {
		args []string
		want map[string]any
		err  string
	}{
		{[]string{"A=1", "B=x=y"}, map[string]any{"A": "1", "B": "x=y"}, ""},
		{[]string{"--build-only", "NPMRC=abc", "TOKEN=t"}, map[string]any{
			"NPMRC": map[string]any{"value": "abc", "buildOnly": true},
			"TOKEN": map[string]any{"value": "t", "buildOnly": true}}, ""},
		{[]string{"NPMRC", "--runtime"}, map[string]any{"NPMRC": map[string]any{"buildOnly": false}}, ""},
		{[]string{"--build-only=false", "NPMRC"}, map[string]any{"NPMRC": map[string]any{"buildOnly": false}}, ""},
		{[]string{"--build-only", "--from-file", "NPMRC=/home/me/.npmrc"}, map[string]any{
			"NPMRC": map[string]any{"value": files["/home/me/.npmrc"], "buildOnly": true}}, ""},
		{[]string{"--from-file=CERT=/home/me/.npmrc"}, map[string]any{"CERT": files["/home/me/.npmrc"]}, ""},
		{[]string{"NPMRC"}, nil, "not KEY=VALUE"},
		{[]string{"--from-file", "X=/nope"}, nil, "no file"},
		{[]string{"--secret", "A=1"}, nil, "unknown option"},
		{[]string{"1A=x"}, nil, "not a variable name"},
		{[]string{"--build-only"}, nil, "usage"},
	} {
		got, _, err := envSetPatch(c.args, read)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%q: want error %q, got %v", c.args, c.err, err)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: got %v %v", c.args, got, err)
		}
	}
}

// TestEnvSetBuildOnly: the service's variables are patched and listed with ?detail=true.
func TestEnvSetBuildOnly(t *testing.T) {
	var got map[string]any
	var query []string
	fakeLinked(t, func(w http.ResponseWriter, r *http.Request) {
		query = append(query, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		if r.Method == "PATCH" {
			data, _ := io.ReadAll(r.Body)
			json.Unmarshal(data, &got)
		}
		io.WriteString(w, `[{"key":"NPMRC","value":"abc","buildOnly":true},{"key":"PORT","value":"8080","buildOnly":false}]`)
	})
	if err := envCmd([]string{"set", "--build-only", "NPMRC=abc"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, map[string]any{"NPMRC": map[string]any{"value": "abc", "buildOnly": true}}) {
		t.Errorf("sent %v", got)
	}
	if err := envCmd(nil); err != nil {
		t.Fatal(err)
	}
	if want := []string{"PATCH /v1/services/s1/env?detail=true", "GET /v1/services/s1/env?detail=true"}; !reflect.DeepEqual(query, want) {
		t.Errorf("asked %v", query)
	}
	if err := envCmd([]string{"--shared", "set", "--build-only", "X=1"}); err == nil || !strings.Contains(err.Error(), "per service") {
		t.Errorf("shared build-only: %v", err)
	}
}

func TestPrintEnvVars(t *testing.T) {
	var out bytes.Buffer
	printEnvVars(&out, []envVar{{Key: "NPMRC", Value: "••••", BuildOnly: true}, {Key: "PORT", Value: "8080"}})
	if want := "NPMRC=••••   (build only)\nPORT=8080\n"; out.String() != want {
		t.Errorf("got %q", out.String())
	}
}

// TestSetDockerfile: shipo set dockerfile=… context=… patches the service.
func TestSetDockerfile(t *testing.T) {
	var got map[string]any
	fakeLinked(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PATCH" || r.URL.Path != "/v1/services/s1" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		json.NewDecoder(r.Body).Decode(&got)
		io.WriteString(w, `{"id":"s1","slug":"web","dockerfile":"docker/web.Dockerfile","buildContext":"apps/web"}`)
	})
	if err := setCmd([]string{"dockerfile=docker/web.Dockerfile", "context=apps/web"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, map[string]any{"dockerfile": "docker/web.Dockerfile", "buildContext": "apps/web"}) {
		t.Errorf("sent %v", got)
	}
}
