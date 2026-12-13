package main

import (
	"strings"
	"testing"
)

func TestParseDotenv(t *testing.T) {
	in := `# comment
export A=1
B = two words  # trailing comment
C="line1\nline2 \"q\""
D='raw $HOME \n'
E="multi
line"
URL=https://x.example/?a=b#frag
EMPTY=
A=again
`
	env, order, err := parseDotenv(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"A": "again", "B": "two words", "C": "line1\nline2 \"q\"", "D": `raw $HOME \n`,
		"E": "multi\nline", "URL": "https://x.example/?a=b#frag", "EMPTY": "",
	}
	for k, v := range want {
		if env[k] != v {
			t.Errorf("%s = %q, want %q", k, env[k], v)
		}
	}
	if strings.Join(order, ",") != "A,B,C,D,E,URL,EMPTY" {
		t.Errorf("order %v", order)
	}
	for _, bad := range []string{"NOEQUALS\n", "1BAD=x\n", `K="open` + "\n", "K='open\n"} {
		if _, _, err := parseDotenv(strings.NewReader(bad)); err == nil {
			t.Errorf("%q: no error", bad)
		} else if strings.Contains(err.Error(), "open") && strings.Contains(bad, "=") && strings.Contains(err.Error(), bad) {
			t.Errorf("%q: error shows the value: %v", bad, err)
		}
	}
}

func TestPlatformVars(t *testing.T) {
	for k, want := range map[string]bool{"VERCEL_URL": true, "VERCEL_OIDC_TOKEN": true, "DYNO": true, "RAILWAY_ENVIRONMENT": true,
		"NEXT_PUBLIC_SUPABASE_URL": false, "DATABASE_URL": false, "FLYWAY_URL": false} {
		if isPlatformVar(k) != want {
			t.Errorf("%s: %v", k, !want)
		}
	}
}
