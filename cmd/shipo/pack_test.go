package main

import "testing"

func TestIgnore(t *testing.T) {
	ig := ignorer{patterns: append(append([]string{}, alwaysIgnored...), "/dist", "*.log", "build/", "docs/*.pdf")}
	cases := []struct {
		rel    string
		dir    bool
		ignore bool
	}{
		{"node_modules", true, true},
		{"packages/web/node_modules", true, true},
		{".env", false, true},
		{".env.local", false, true},
		{"dist", true, true},
		{"src/dist", true, false},
		{"app.log", false, true},
		{"build", true, true},
		{"build", false, false},
		{"docs/guide.pdf", false, true},
		{"src/index.js", false, false},
		{"package.json", false, false},
	}
	for _, c := range cases {
		if got := ig.match(c.rel, c.dir); got != c.ignore {
			t.Errorf("match(%q, dir=%v) = %v, want %v", c.rel, c.dir, got, c.ignore)
		}
	}
}
