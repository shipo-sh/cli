package main

import (
	"flag"
	"reflect"
	"strings"
	"testing"
)

func TestReorder(t *testing.T) {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.String("service", "", "")
	fs.Bool("worker", false, "")
	fs.String("start", "", "")
	got := reorder(fs, []string{"demo", "--service", "crasher", "--worker", "--start", "node -e x"})
	want := []string{"--service", "crasher", "--worker", "--start", "node -e x", "demo"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%q", got)
	}
	fs.Parse(got)
	if fs.Arg(0) != "demo" || fs.Lookup("start").Value.String() != "node -e x" {
		t.Fatalf("project %q start %q", fs.Arg(0), fs.Lookup("start").Value)
	}
}

func TestSleepText(t *testing.T) {
	for m, want := range map[int32]string{30: "after 30m ", 60: "after 1h ", 90: "after 1h30m ", 1440: "after 24h "} {
		if got := (service{SleepAfter: &m}).sleep(); !strings.Contains(got, want) {
			t.Errorf("%d: %q", m, got)
		}
	}
}
