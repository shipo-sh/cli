package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const releasesURL = "https://github.com/shipo-sh/cli/releases"

// latestRelease asks GitHub for the latest release's tag, from the redirect of /releases/latest
// (no API call, so no API rate limit).
func latestRelease(ctx context.Context) (string, error) {
	hc := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, "HEAD", releasesURL+"/latest", nil)
	if err != nil {
		return "", err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	loc := resp.Header.Get("Location")
	i := strings.LastIndex(loc, "/tag/")
	if i < 0 {
		return "", fmt.Errorf("no latest release (%s)", resp.Status)
	}
	tag := loc[i+len("/tag/"):]
	if _, ok := semver(tag); !ok {
		return "", fmt.Errorf("unexpected release tag %q", tag)
	}
	return tag, nil
}

// semver reads "v1.2.3" (a suffix such as -rc1 is ignored).
func semver(v string) ([3]int, bool) {
	var out [3]int
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// newer reports whether release a is newer than b; false when either is not a version ("dev").
func newer(a, b string) bool {
	x, ok1 := semver(a)
	y, ok2 := semver(b)
	if !ok1 || !ok2 {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return false
}

// updateCheck is remembered between runs, so GitHub is asked at most once a day.
type updateCheck struct {
	CheckedAt time.Time `json:"checkedAt"`
	Latest    string    `json:"latest"`
}

func updateCheckPath() string { return filepath.Join(filepath.Dir(configPath()), "update-check.json") }

// startUpdateCheck refreshes the remembered latest release in the background when it is a day old,
// and returns a function that prints, on stderr, a notice when this CLI is out of date. The notice
// waits for that refresh at most 2 s, once a day; otherwise it uses what was remembered.
// SHIPO_NO_UPDATE_CHECK=1 turns it off; a development build never checks.
func startUpdateCheck() func() {
	if version == "dev" || os.Getenv("SHIPO_NO_UPDATE_CHECK") != "" {
		return func() {}
	}
	var uc updateCheck
	if data, err := os.ReadFile(updateCheckPath()); err == nil {
		_ = json.Unmarshal(data, &uc)
	}
	done := make(chan updateCheck, 1)
	wait := time.Duration(0)
	if time.Since(uc.CheckedAt) > 24*time.Hour {
		wait = 2 * time.Second // at most once a day
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			// A failure (offline) is remembered too: no new wait before tomorrow.
			fresh := updateCheck{CheckedAt: time.Now(), Latest: uc.Latest}
			if tag, err := latestRelease(ctx); err == nil {
				fresh.Latest = tag
			}
			if data, err := json.Marshal(fresh); err == nil {
				_ = os.MkdirAll(filepath.Dir(updateCheckPath()), 0o700)
				_ = os.WriteFile(updateCheckPath(), data, 0o600)
			}
			done <- fresh
		}()
	}
	return func() {
		select {
		case fresh := <-done:
			uc = fresh
		case <-time.After(wait):
		}
		if newer(uc.Latest, version) {
			fmt.Fprintf(os.Stderr, "\nA newer Shipo CLI is out: %s (this one is %s). Update: shipo upgrade\n", uc.Latest, version)
		}
	}
}

// upgrade replaces this binary with the latest release, checked against the release's
// checksums.txt like install.sh does.
func upgrade(args []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	tag := ""
	for _, a := range args {
		if strings.HasPrefix(a, "v") {
			tag = a
		} else {
			return errors.New("usage: shipo upgrade [vX.Y.Z]")
		}
	}
	if tag == "" {
		var err error
		if tag, err = latestRelease(ctx); err != nil {
			return err
		}
		if version != "dev" && !newer(tag, version) {
			fmt.Printf("shipo %s is the latest version\n", version)
			return nil
		}
	}
	name := "shipo_" + runtime.GOOS + "_" + runtime.GOARCH
	archive := name + ".tar.gz"
	if runtime.GOOS == "windows" {
		archive = name + ".zip"
	}
	base := releasesURL + "/download/" + tag + "/"
	fmt.Printf("Downloading %s (%s)…\n", archive, tag)
	sums, err := download(ctx, base+"checksums.txt")
	if err != nil {
		return err
	}
	want := ""
	for _, line := range strings.Split(string(sums), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[1] == archive {
			want = f[0]
		}
	}
	if want == "" {
		return fmt.Errorf("no build for %s/%s in %s (go install github.com/shipo-sh/cli/cmd/shipo@latest)", runtime.GOOS, runtime.GOARCH, tag)
	}
	data, err := download(ctx, base+archive)
	if err != nil {
		return err
	}
	if got := sha256.Sum256(data); hex.EncodeToString(got[:]) != want {
		return fmt.Errorf("checksum mismatch for %s: nothing was changed", archive)
	}
	bin, err := extractBinary(data, runtime.GOOS == "windows")
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	if err := replaceExecutable(exe, bin); err != nil {
		return fmt.Errorf("could not replace %s: %w (or run: curl -fsSL https://shipo.sh/install.sh | sh)", exe, err)
	}
	fmt.Printf("shipo %s → %s (%s)\n", version, tag, exe)
	return nil
}

func download(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("download %s: %s", url, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 200<<20))
}

// extractBinary takes the shipo (or shipo.exe) file out of a release archive.
func extractBinary(data []byte, isZip bool) ([]byte, error) {
	want := "shipo"
	if isZip {
		want = "shipo.exe"
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, err
		}
		for _, f := range zr.File {
			if filepath.Base(f.Name) == want {
				rc, err := f.Open()
				if err != nil {
					return nil, err
				}
				defer rc.Close()
				return io.ReadAll(io.LimitReader(rc, 200<<20))
			}
		}
		return nil, errors.New(want + " is not in the archive")
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil, errors.New(want + " is not in the archive")
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeReg && filepath.Base(h.Name) == want {
			return io.ReadAll(io.LimitReader(tr, 200<<20))
		}
	}
}

// replaceExecutable writes the new binary beside the old one, then renames it over: the old one
// keeps running, and a failure leaves it in place. Windows cannot replace a running program, but
// can rename it out of the way first.
func replaceExecutable(exe string, bin []byte) error {
	tmp := exe + ".new"
	if err := os.WriteFile(tmp, bin, 0o755); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		old := exe + ".old"
		_ = os.Remove(old)
		if err := os.Rename(exe, old); err != nil {
			os.Remove(tmp)
			return err
		}
	}
	if err := os.Rename(tmp, exe); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
