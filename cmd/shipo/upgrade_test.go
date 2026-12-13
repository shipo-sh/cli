package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"v0.7.1", "v0.2.1", true}, {"v0.10.0", "v0.9.9", true}, {"v1.0.0", "v1.0.0", false},
		{"v0.2.1", "v0.7.1", false}, {"v0.8.0", "dev", false}, {"", "v0.1.0", false}, {"v0.8.0-rc1", "v0.7.9", true},
	} {
		if got := newer(c.a, c.b); got != c.want {
			t.Errorf("newer(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func TestExtractAndReplace(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range map[string]string{"shipo_linux_amd64/README.md": "readme", "shipo_linux_amd64/shipo": "new binary"} {
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
		tw.Write([]byte(body))
	}
	tw.Close()
	gz.Close()
	bin, err := extractBinary(buf.Bytes(), false)
	if err != nil || string(bin) != "new binary" {
		t.Fatalf("extract: %q %v", bin, err)
	}
	exe := filepath.Join(t.TempDir(), "shipo")
	os.WriteFile(exe, []byte("old"), 0o755)
	if err := replaceExecutable(exe, bin); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(exe); string(got) != "new binary" {
		t.Fatalf("replaced with %q", got)
	}
	if _, err := os.Stat(exe + ".new"); !os.IsNotExist(err) {
		t.Fatal("left .new behind")
	}
}
