package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// Never uploaded: VCS data, dependencies the build reinstalls, local secrets, Shipo's own link,
// and the usual homes of credentials (an agent may run shipo up from the wrong folder).
var alwaysIgnored = []string{".git", ".hg", ".svn", "node_modules", ".venv", "__pycache__", ".DS_Store", ".env", ".env.*",
	".shipo.json", ".envrc", ".ssh/", ".aws/", ".gnupg/", ".kube/", ".docker/", ".npmrc", ".pypirc", ".netrc",
	"id_rsa*", "id_dsa*", "id_ecdsa*", "id_ed25519*", "*.p12", "*.pfx", ".secrets/"}

// A file holding a private key is left out whatever its name (.pem, .key, anything up to 64 KB).
var privateKey = regexp.MustCompile(`-----BEGIN ([A-Z0-9 ]+ )?PRIVATE KEY-----`)

// maxSource is the server's limit on a source archive.
const maxSource = 50 << 20

type rule struct {
	base    string // the folder of the ignore file ("" for the root), slash separated
	re      *regexp.Regexp
	negate  bool
	dirOnly bool
}

type ignorer struct{ rules []rule }

// loadIgnore reads the root's ignore files (.gitignore, .shipoignore, .dockerignore). Folders' own .gitignore files
// are read as the walk enters them (ignorer.enter).
func loadIgnore(root, dockerfile string) ignorer {
	ig := ignorer{}
	for _, p := range alwaysIgnored {
		ig.add("", p)
	}
	ig.enter(root, "")
	ig.dockerignore(root, dockerfile)
	return ig
}

// dockerignore adds the root's .dockerignore, many projects' only list of what not to send. Its
// patterns are anchored at the root ("tmp" is ./tmp only, not a/tmp), unlike .gitignore's: each
// becomes "/pattern" unless it already spans folders ("**/x").
//
// With a Dockerfile named in shipo.toml or the service (docker/api.Dockerfile), Docker reads
// docker/api.Dockerfile.dockerignore when it exists, instead of the root's: so does the CLI.
func (ig *ignorer) dockerignore(root, dockerfile string) {
	dockerfile = strings.TrimPrefix(filepath.ToSlash(dockerfile), "./")
	keep := func() {
		// Docker always sends the Dockerfile, whatever .dockerignore says ("*" then "!src" lists).
		ig.add("", "!/Dockerfile")
		ig.add("", "!/shipo.toml") // Shipo reads it ([build], [deploy]), whatever Docker is told to skip
		if dockerfile != "" {
			ig.add("", "!/"+dockerfile)
			ig.add("", "!/"+dockerfile+".dockerignore")
		}
	}
	name := ".dockerignore"
	if dockerfile != "" {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(dockerfile)+".dockerignore")); err == nil {
			name = filepath.FromSlash(dockerfile) + ".dockerignore"
		}
	}
	f, err := os.Open(filepath.Join(root, name))
	if err != nil {
		keep()
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		neg := strings.HasPrefix(line, "!")
		line = strings.TrimPrefix(strings.TrimPrefix(line, "!"), "./")
		if line == "" || line == "*" && neg {
			continue
		}
		if !strings.HasPrefix(line, "/") && !strings.HasPrefix(line, "**/") {
			line = "/" + line
		}
		if neg {
			line = "!" + line
		}
		ig.add("", line)
	}
	keep()
}

// enter adds the ignore files of dir (rel: its path from the root, "" for the root).
func (ig *ignorer) enter(dir, rel string) {
	for _, name := range []string{".gitignore", ".shipoignore"} {
		if rel != "" && name == ".shipoignore" {
			continue
		}
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			ig.add(rel, sc.Text())
		}
		f.Close()
	}
}

// add reads one line of an ignore file, with git's rules: "!" re-includes, a trailing "/" means a
// folder, a "/" elsewhere anchors to the file's folder, "**" spans folders.
func (ig *ignorer) add(base, line string) {
	line = strings.TrimRight(line, " \t\r")
	if line == "" || strings.HasPrefix(line, "#") {
		return
	}
	r := rule{base: base}
	if strings.HasPrefix(line, "!") {
		r.negate, line = true, line[1:]
	}
	line = strings.TrimPrefix(line, `\`)
	if strings.HasSuffix(line, "/") {
		r.dirOnly, line = true, strings.TrimSuffix(line, "/")
	}
	anchored := strings.Contains(line, "/")
	line = strings.TrimPrefix(line, "/")
	if line == "" {
		return
	}
	expr := globRegexp(line)
	if !anchored {
		expr = "(?:.*/)?" + expr
	}
	re, err := regexp.Compile("^" + expr + "$")
	if err != nil {
		return
	}
	r.re = re
	ig.rules = append(ig.rules, r)
}

// globRegexp turns a gitignore glob into a regular expression over a slash-separated path.
func globRegexp(g string) string {
	var b strings.Builder
	for i := 0; i < len(g); i++ {
		c := g[i]
		switch {
		case strings.HasPrefix(g[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(g[i:], "/**") && i+3 == len(g):
			b.WriteString("/.*")
			i += 2
		case strings.HasPrefix(g[i:], "**"):
			b.WriteString(".*")
			i++
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		case c == '[':
			if j := strings.IndexByte(g[i+1:], ']'); j >= 0 {
				class := g[i+1 : i+1+j]
				if strings.HasPrefix(class, "!") {
					class = "^" + class[1:]
				}
				b.WriteString("[" + strings.ReplaceAll(class, `\`, `\\`) + "]")
				i += j + 1
			} else {
				b.WriteString(`\[`)
			}
		case c == '\\' && i+1 < len(g):
			i++
			b.WriteString(regexp.QuoteMeta(string(g[i])))
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	return b.String()
}

// match says whether rel (slash separated, from the root) is ignored: the last rule that matches
// decides, as in git.
func (ig ignorer) match(rel string, isDir bool) bool {
	ignored := false
	for _, r := range ig.rules {
		if r.dirOnly && !isDir {
			continue
		}
		p := rel
		if r.base != "" {
			if !strings.HasPrefix(rel, r.base+"/") {
				continue
			}
			p = strings.TrimPrefix(rel, r.base+"/")
		}
		if r.re.MatchString(p) {
			ignored = !r.negate
		}
	}
	return ignored
}

// packed is what pack put in the archive and what it left out on its own.
type packed struct {
	archive []byte
	files   int
	keys    []string // files left out because they hold a private key
}

// pack makes a tar.gz of root, without ignored files, private keys and symlinks.
func pack(root string) (packed, error) { return packFor(root, tomlDockerfile(root)) }

// packFor packs root for a build with this Dockerfile ("": ./Dockerfile): its own .dockerignore counts.
func packFor(root, dockerfile string) (packed, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return packed{}, err
	}
	if home, err := os.UserHomeDir(); err == nil && abs == filepath.Clean(home) || abs == filepath.VolumeName(abs)+string(filepath.Separator) {
		return packed{}, fmt.Errorf("%s is your home folder or the disk's root: run shipo up in the app's folder", abs)
	}
	ig := loadIgnore(root, dockerfile)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	var out packed
	var read int64
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if ig.match(rel, d.IsDir()) {
			if d.IsDir() {
				if df := strings.TrimPrefix(filepath.ToSlash(dockerfile), "./"); df != "" && strings.HasPrefix(df, rel+"/") {
					return nil // an ignored folder holding the Dockerfile: walk in for it ("*" then "!api")
				}
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil // WalkDir does not follow them; they could point anywhere on this computer
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = rel
		hdr.Uid, hdr.Gid, hdr.Uname, hdr.Gname = 0, 0, "", ""
		if d.IsDir() {
			ig.enter(p, rel)
			hdr.Name += "/"
			return tw.WriteHeader(hdr)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if len(data) <= 64<<10 && privateKey.Match(data) {
			out.keys = append(out.keys, rel)
			return nil
		}
		if read += int64(len(data)); read > 4*maxSource {
			return errors.New("this folder holds more than 200 MB to send: add what the build does not need to .shipoignore")
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		out.files++
		_, err = tw.Write(data)
		return err
	})
	if err != nil {
		return packed{}, err
	}
	if err := tw.Close(); err != nil {
		return packed{}, err
	}
	if err := gz.Close(); err != nil {
		return packed{}, err
	}
	if buf.Len() > maxSource {
		return packed{}, fmt.Errorf("the archive is %s, over the 50 MB Shipo takes: add what the build does not need to .shipoignore", humanBytes(buf.Len()))
	}
	out.archive = buf.Bytes()
	return out, nil
}

// packedNames lists an archive's files (shipo up --dry-run).
func packedNames(archive []byte) ([]string, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	var names []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return names, nil
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeReg {
			names = append(names, path.Clean(h.Name))
		}
	}
}

// tomlDockerfile reads [build] dockerfile = "…" from root's shipo.toml ("" when absent).
func tomlDockerfile(root string) string {
	data, err := os.ReadFile(filepath.Join(root, "shipo.toml"))
	if err != nil {
		return ""
	}
	section := ""
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if i := strings.Index(line, "#"); i >= 0 && !strings.Contains(line[:i], "\"") {
			line = strings.TrimSpace(line[:i])
		}
		if strings.HasPrefix(line, "[") {
			section = strings.Trim(line, "[] ")
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if ok && section == "build" && strings.TrimSpace(k) == "dockerfile" {
			v = strings.TrimSpace(v)
			if i := strings.Index(v[min(1, len(v)):], `"`); strings.HasPrefix(v, `"`) && i >= 0 {
				return v[1 : i+1]
			}
			return strings.Trim(v, `"'`)
		}
	}
	return ""
}
