package main

import (
	"encoding/json"
	"testing"
)

func TestRoleName(t *testing.T) {
	for in, want := range map[string]roleName{
		`"admin"`:                     "admin",
		`{"id":"r_1","name":"Owner"}`: "owner",
		`{"id":"member","name":""}`:   "member",
	} {
		var w workspace
		if err := json.Unmarshal([]byte(`{"id":"w1","role":`+in+`}`), &w); err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if w.Role != want {
			t.Errorf("%s: got %q, want %q", in, w.Role, want)
		}
	}
}
