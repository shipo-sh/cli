package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestIgnore(t *testing.T) {
	ig := ignorer{}
	for _, p := range append(append([]string{}, alwaysIgnored...), "/dist", "*.log", "build/", "docs/*.pdf",
		"**/service-account.json", "secrets/**", "!keep.log", "logs/") {
		ig.add("", p)
	}
	ig.add("packages/web", "local.json")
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
		{"keep.log", false, false}, // re-included by "!keep.log"
		{"build", true, true},
		{"build", false, false},
		{"docs/guide.pdf", false, true},
		{"docs/a/guide.pdf", false, false},
		{"service-account.json", false, true},
		{"a/b/service-account.json", false, true},
		{"secrets/x/y.txt", false, true},
		{"packages/web/local.json", false, true}, // a folder's own .gitignore
		{"local.json", false, false},
		{"id_ed25519", false, true},
		{".ssh", true, true},
		{"src/index.js", false, false},
		{"package.json", false, false},
	}
	for _, c := range cases {
		if got := ig.match(c.rel, c.dir); got != c.ignore {
			t.Errorf("match(%q, dir=%v) = %v, want %v", c.rel, c.dir, got, c.ignore)
		}
	}
}

// pack leaves out private keys whatever their name, follows folders' .gitignore files and refuses
// the home folder.
func TestPack(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(dir, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("index.js", "console.log(1)")
	write("certs/server.pem", "-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----\n")
	write("certs/ca.pem", "-----BEGIN CERTIFICATE-----\nabc\n-----END CERTIFICATE-----\n")
	write("web/.gitignore", "cache/\n")
	write("web/cache/x.bin", "x")
	write("web/app.js", "x")
	os.Symlink("/etc/hosts", filepath.Join(dir, "hosts"))
	p, err := pack(dir)
	if err != nil {
		t.Fatal(err)
	}
	names, _ := packedNames(p.archive)
	for _, want := range []string{"index.js", "certs/ca.pem", "web/app.js", "web/.gitignore"} {
		if !slices.Contains(names, want) {
			t.Errorf("%s missing from %v", want, names)
		}
	}
	for _, not := range []string{"certs/server.pem", "web/cache/x.bin", "hosts"} {
		if slices.Contains(names, not) {
			t.Errorf("%s was packed", not)
		}
	}
	if !slices.Equal(p.keys, []string{"certs/server.pem"}) {
		t.Errorf("keys left out: %v", p.keys)
	}
	if home, err := os.UserHomeDir(); err == nil {
		if _, err := pack(home); err == nil {
			t.Error("packed the home folder")
		}
	}
}

func TestDockerignore(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".dockerignore", "# comment\nvideo\n./marketing/\n**/*.mp4\ntmp\n!tmp/keep.txt\nDockerfile\n")
	ig := loadIgnore(dir, "")
	cases := []struct {
		rel    string
		dir    bool
		ignore bool
	}{
		{"video", true, true},
		{"src/video", true, false}, // anchored at the root, unlike .gitignore
		{"marketing", true, true},
		{"a/b/clip.mp4", false, true},
		{"tmp", true, true},
		{"Dockerfile", false, false}, // Docker sends it whatever .dockerignore says
		{"src/app.ts", false, false},
	}
	for _, c := range cases {
		if got := ig.match(c.rel, c.dir); got != c.ignore {
			t.Errorf("%s: ignored=%v, want %v", c.rel, got, c.ignore)
		}
	}
}

// A named Dockerfile's own .dockerignore wins over the root's, as in Docker; the Dockerfile is always sent.
func TestPackNamedDockerfileIgnore(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644)
	}
	write(".dockerignore", "web\n")
	write("docker/api.Dockerfile", "FROM scratch\n")
	write("docker/api.Dockerfile.dockerignore", "*\n!api\n")
	write("shipo.toml", "[build]\ndockerfile = \"docker/api.Dockerfile\" # the api\n")
	write("api/main.go", "package main\n")
	write("web/index.html", "hi\n")
	if got := tomlDockerfile(dir); got != "docker/api.Dockerfile" {
		t.Fatalf("toml: %q", got)
	}
	p, err := pack(dir)
	if err != nil {
		t.Fatal(err)
	}
	names, _ := packedNames(p.archive)
	got := strings.Join(names, ",")
	for _, want := range []string{"api/main.go", "docker/api.Dockerfile"} {
		if !strings.Contains(got, want) {
			t.Errorf("%s missing from %s", want, got)
		}
	}
	if strings.Contains(got, "web/index.html") || !strings.Contains(got, "shipo.toml") {
		t.Errorf("web sent or shipo.toml left out: %s", got)
	}
	// Without its own ignore file, the root's applies.
	os.Remove(filepath.Join(dir, "docker/api.Dockerfile.dockerignore"))
	p, _ = pack(dir)
	names, _ = packedNames(p.archive)
	got = strings.Join(names, ",")
	if strings.Contains(got, "web/index.html") || !strings.Contains(got, "api/main.go") {
		t.Errorf("root .dockerignore: %s", got)
	}
}
