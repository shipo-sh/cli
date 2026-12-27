package main

import (
	"reflect"
	"testing"
)

// shipo set watch=… sends watchPaths: commas or spaces between paths, empty for none (removed).
func TestSetWatchPaths(t *testing.T) {
	for in, want := range map[string][]string{
		"packages/shared/**,package.json":  {"packages/shared/**", "package.json"},
		"packages/shared/** package.json ": {"packages/shared/**", "package.json"},
		"":                                 {},
	} {
		if got := watchPaths(in); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %q", in, got)
		}
	}
}
