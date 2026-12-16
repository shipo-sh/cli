package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestPrintPlan(t *testing.T) {
	pl := changePlan{ID: "pl1", Actor: "claude", Summary: "more memory, drop old", Status: "proposed", NeedsApproval: true, Valid: true, URL: "https://x/approve/plans/pl1"}
	pl.Impact.Risk = "high"
	pl.Impact.Changes = []planChangeImpact{
		{Index: 1, Method: "PATCH", Path: "/v1/services/s1", Does: "Change settings of p/web", Downtime: "none"},
		{Index: 2, Method: "DELETE", Path: "/v1/services/s2", Does: "Delete service p/old", Destructive: true, Downtime: "yes", NeedsApproval: true, Recovery: "volumes stay"},
	}
	var b bytes.Buffer
	printPlan(&b, pl)
	out := b.String()
	for _, want := range []string{"1. Change settings of p/web", "[destructive, downtime yes, needs a person]", "way back: volumes stay", "Risk: high", "shipo plans approve pl1", "then shipo plans apply pl1"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "1. Change settings of p/web\n     PATCH /v1/services/s1  [") {
		t.Errorf("a change without risk is marked:\n%s", out)
	}
}

func TestPlansProposeUsage(t *testing.T) {
	for _, args := range [][]string{{"--file", "x.json"}, {"--summary", "why"}, {"--summary", "why", "--file", "x", "--from-draft"}} {
		if err := plansPropose(args, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("%v: %v", args, err)
		}
	}
}
