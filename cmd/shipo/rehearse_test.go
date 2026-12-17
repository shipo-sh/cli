package main

import "testing"

func TestRehearseBody(t *testing.T) {
	b, err := rehearseBody("web", "npm run migrate", "", "", 0)
	if err != nil || b["service"] != "web" || b["command"] != "npm run migrate" || len(b) != 2 {
		t.Errorf("%v %v", b, err)
	}
	if _, err := rehearseBody("web", "", "d1", "img", 0); err == nil {
		t.Error("both --deployment and --image passed")
	}
	if _, err := rehearseBody("web", "", "", "", 500); err == nil {
		t.Error("a 500 min timeout passed")
	}
	if b, _ := rehearseBody("web", "", "d1", "", 45); b["deployment"] != "d1" || b["timeoutMinutes"] != 45 {
		t.Errorf("%v", b)
	}
}

func TestPrintRehearsal(t *testing.T) {
	if err := printRehearsal(rehearsal{Status: "passed", Done: true, Verdict: "passed in 4 s"}); err != nil {
		t.Error(err)
	}
	if err := printRehearsal(rehearsal{Status: "failed", Done: true}); err == nil {
		t.Error("a failed rehearsal returned no error")
	}
}
