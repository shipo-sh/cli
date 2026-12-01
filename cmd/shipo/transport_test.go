package main

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"testing"
)

type fakeRT struct {
	calls  int
	bodies []string
	fail   int  // fail this many times
	wrote  bool // the failure comes after the request was sent
}

func (f *fakeRT) RoundTrip(r *http.Request) (*http.Response, error) {
	f.calls++
	b, _ := io.ReadAll(r.Body)
	f.bodies = append(f.bodies, string(b))
	if f.calls <= f.fail {
		if f.wrote {
			httptrace.ContextClientTrace(r.Context()).WroteHeaders()
		}
		return nil, errors.New("net/http: TLS handshake timeout")
	}
	return &http.Response{StatusCode: 201, Body: io.NopCloser(bytes.NewReader(nil))}, nil
}

func TestRetryUnsent(t *testing.T) {
	f := &fakeRT{fail: 2}
	req, _ := http.NewRequest("POST", "https://api.example/v1/x", bytes.NewReader([]byte(`{"a":1}`)))
	resp, err := retryTransport{f}.RoundTrip(req)
	if err != nil || resp.StatusCode != 201 || f.calls != 3 {
		t.Fatalf("err=%v calls=%d", err, f.calls)
	}
	for _, b := range f.bodies {
		if b != `{"a":1}` {
			t.Fatalf("body resent as %q", b)
		}
	}
}

func TestNoRetryOnceSent(t *testing.T) {
	f := &fakeRT{fail: 1, wrote: true}
	req, _ := http.NewRequest("POST", "https://api.example/v1/x", bytes.NewReader([]byte(`x`)))
	if _, err := (retryTransport{f}).RoundTrip(req); err == nil || f.calls != 1 {
		t.Fatalf("a sent POST was retried: calls=%d", f.calls)
	}
}
