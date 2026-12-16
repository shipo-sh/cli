package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestPrintIncident(t *testing.T) {
	var r incidentReport
	json.Unmarshal([]byte(`{"status":"crashing","signals":["3 restarts"],
	 "suspect":{"id":"d_new","commitSha":"bbbbbbbbbb","commitMessage":"Cart","by":"claude-code (agent)","why":"the live version"},
	 "lastGood":{"id":"d_old"},
	 "diff":{"compareUrl":"https://github.com/a/b/compare/x...y","files":[{"path":"src/cart.ts","status":"modified","additions":3,"deletions":1}],"filesTotal":1},
	 "errors":{"total":4,"groups":[{"message":"TypeError: boom","count":4}]},
	 "culprit":{"frames":[{"file":"src/cart.ts","line":88,"function":"total","count":4}]},
	 "next":"Roll back."}`), &r)
	var b bytes.Buffer
	printIncident(&b, r)
	for _, want := range []string{"Status: crashing", "d_new bbbbbbb Cart", "by claude-code (agent)", "Last good: d_old", "compare/x...y", "modified  src/cart.ts (+3 -1)", "4× TypeError: boom", "src/cart.ts:88 in total (4×)", "Next: Roll back."} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q in:\n%s", want, b.String())
		}
	}
}
