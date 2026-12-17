package main

import (
	"strings"
	"testing"
)

func TestWhereInternal(t *testing.T) {
	s := service{Kind: "web", URL: "https://api-p.shipo.dev", Internal: true, InternalURL: "http://api:8080"}
	if w := s.where(); !strings.HasPrefix(w, "internal http://api:8080") || strings.Contains(w, "shipo.dev") {
		t.Errorf("where: %q", w)
	}
	if w := (service{Kind: "web", URL: "https://a.shipo.dev"}).where(); w != "https://a.shipo.dev" {
		t.Errorf("public: %q", w)
	}
	five := int32(900)
	if got := (service{Kind: "web", TimeoutSeconds: &five}).timeout(); got != "timeout: 15m for a new version to start" {
		t.Errorf("timeout: %q", got)
	}
}
