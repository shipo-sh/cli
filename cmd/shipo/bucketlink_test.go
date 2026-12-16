package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// TestBucketLink: --service and --prefix reach PUT /v1/services/{s}/buckets/{b}; unlink deletes it.
func TestBucketLink(t *testing.T) {
	var calls []string
	var body map[string]string
	fakeLinked(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/projects/p1/buckets":
			io.WriteString(w, `[{"id":"b1","name":"media","status":"ready"}]`)
		case "/v1/projects/p1/services":
			io.WriteString(w, `[{"id":"s1","slug":"web"},{"id":"s2","slug":"maintenance"}]`)
		default:
			calls = append(calls, r.Method+" "+r.URL.Path)
			if r.Method == "PUT" {
				json.NewDecoder(r.Body).Decode(&body)
				io.WriteString(w, `{}`)
				return
			}
			w.WriteHeader(204)
		}
	})
	if err := bucketCmd([]string{"link", "media", "--prefix", "MEDIA_", "--service", "maintenance"}); err != nil {
		t.Fatal(err)
	}
	if err := bucketCmd([]string{"link", "media"}); err != nil {
		t.Fatal(err)
	}
	if err := bucketCmd([]string{"unlink", "media", "--service", "maintenance"}); err != nil {
		t.Fatal(err)
	}
	want := "PUT /v1/services/s2/buckets/b1,PUT /v1/services/s1/buckets/b1,DELETE /v1/services/s2/buckets/b1"
	if got := strings.Join(calls, ","); got != want {
		t.Errorf("calls %s", got)
	}
	if err := bucketCmd([]string{"link", "media", "--service", "nope"}); err == nil || !strings.Contains(err.Error(), "web, maintenance") {
		t.Errorf("unknown service: %v", err)
	}
}
