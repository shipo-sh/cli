package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const bucketUsage = `shipo bucket add NAME [--public]          an S3 bucket in this project (link it: S3_* variables)
shipo bucket ls                           the project's buckets
shipo bucket ls BUCKET[/PREFIX]           its files, one folder at a time
shipo bucket cp LOCAL BUCKET[/KEY] [-r]   upload a file (or a folder with -r); KEY ending in / keeps the name
shipo bucket cp BUCKET/KEY LOCAL [-r]     download a file (or everything under a prefix with -r)
shipo bucket upload | download …          the same as cp, in that direction
shipo bucket rm BUCKET/KEY                delete a file
shipo bucket rm BUCKET/PREFIX/ -r --yes   delete everything under a prefix
shipo bucket public | private BUCKET      who can read its files (public: anyone with the URL)
shipo bucket link BUCKET [--prefix MEDIA_] [--service NAME]
                                          give a service the bucket's S3_* variables (MEDIA_S3_BUCKET…
                                          with --prefix: needed when a service has two buckets);
                                          default: this folder's service; applied on the next deploy
shipo bucket unlink BUCKET [--service NAME]
shipo bucket delete BUCKET --yes          delete the bucket and all its files
BUCKET is a bucket's name or id in this project.`

type bucket struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Bucket    string `json:"bucket"`
	Public    bool   `json:"public"`
	Status    string `json:"status"`
	Message   string `json:"message"`
	PublicURL string `json:"publicUrl"`
	SizeBytes *int64 `json:"sizeBytes"`
	Objects   *int64 `json:"objects"`
}

type bucketObject struct {
	Key          string    `json:"key"`
	SizeBytes    int64     `json:"sizeBytes"`
	LastModified time.Time `json:"lastModified"`
}

type bucketCLI struct {
	c       *client
	project string
	all     []bucket
}

func bucketCmd(args []string) error {
	if len(args) == 0 {
		return errors.New(bucketUsage)
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	b := &bucketCLI{c: c, project: l.Project}
	switch args[0] {
	case "add", "create":
		fs := flag.NewFlagSet("bucket add", flag.ExitOnError)
		public := fs.Bool("public", false, "anyone can read its files")
		fs.Parse(reorder(fs, args[1:]))
		if fs.NArg() != 1 {
			return errors.New("usage: shipo bucket add NAME [--public]")
		}
		return b.add(fs.Arg(0), *public)
	case "ls", "list":
		if len(args) == 1 {
			return b.list()
		}
		return b.ls(args[1])
	case "cp", "upload", "download":
		fs := flag.NewFlagSet("bucket "+args[0], flag.ExitOnError)
		rec := fs.Bool("r", false, "a folder (upload) or a prefix (download)")
		fs.Parse(reorder(fs, args[1:]))
		if fs.NArg() < 1 || fs.NArg() > 2 {
			return errors.New("usage: shipo bucket cp LOCAL BUCKET[/KEY] | shipo bucket cp BUCKET/KEY [LOCAL]")
		}
		src, dst := fs.Arg(0), fs.Arg(1)
		up := args[0] == "upload"
		if args[0] == "cp" {
			if up, err = b.isUpload(src, dst); err != nil {
				return err
			}
		}
		if up {
			if dst == "" {
				return errors.New("usage: shipo bucket upload LOCAL BUCKET[/KEY]")
			}
			return b.upload(src, dst, *rec)
		}
		return b.download(src, dst, *rec)
	case "rm":
		fs := flag.NewFlagSet("bucket rm", flag.ExitOnError)
		rec := fs.Bool("r", false, "everything under a prefix")
		yes := fs.Bool("yes", false, "confirm")
		fs.Parse(reorder(fs, args[1:]))
		if fs.NArg() != 1 {
			return errors.New("usage: shipo bucket rm BUCKET/KEY | shipo bucket rm BUCKET/PREFIX/ -r --yes")
		}
		return b.rm(fs.Arg(0), *rec, *yes)
	case "public", "private":
		if len(args) != 2 {
			return fmt.Errorf("usage: shipo bucket %s BUCKET", args[0])
		}
		bk, err := b.find(args[1])
		if err != nil {
			return err
		}
		if err := c.do("PATCH", "/v1/buckets/"+bk.ID, map[string]bool{"public": args[0] == "public"}, &bk); err != nil {
			return err
		}
		if bk.Public {
			fmt.Printf("✓ %s is public: anyone can read %s/KEY\n", bk.Name, bk.PublicURL)
		} else {
			fmt.Printf("✓ %s is private: only its key (S3_* variables) and you can read it\n", bk.Name)
		}
		return nil
	case "link", "unlink":
		fs := flag.NewFlagSet("bucket "+args[0], flag.ExitOnError)
		prefix := fs.String("prefix", "", "before each variable: MEDIA_ gives MEDIA_S3_BUCKET…")
		svcName := fs.String("service", "", "the service (default: this folder's)")
		fs.Parse(reorder(fs, args[1:]))
		if fs.NArg() != 1 || (args[0] == "unlink" && *prefix != "") {
			return fmt.Errorf("usage: shipo bucket %s BUCKET [--prefix MEDIA_] [--service NAME]", args[0])
		}
		return b.link(args[0] == "link", fs.Arg(0), *prefix, *svcName, l.ServiceID)
	case "delete":
		fs := flag.NewFlagSet("bucket delete", flag.ExitOnError)
		yes := fs.Bool("yes", false, "confirm")
		fs.Parse(reorder(fs, args[1:]))
		if fs.NArg() != 1 || !*yes {
			return errors.New("usage: shipo bucket delete BUCKET --yes (it deletes all its files)")
		}
		bk, err := b.find(fs.Arg(0))
		if err != nil {
			return err
		}
		if err := c.do("DELETE", "/v1/buckets/"+bk.ID, nil, nil); err != nil {
			return err
		}
		fmt.Printf("✓ %s is being deleted with its files; linked services are redeployed without it\n", bk.Name)
		return nil
	}
	return errors.New(bucketUsage)
}

func (b *bucketCLI) buckets() ([]bucket, error) {
	if b.all == nil {
		if err := b.c.do("GET", "/v1/projects/"+url.PathEscape(b.project)+"/buckets", nil, &b.all); err != nil {
			return nil, err
		}
	}
	return b.all, nil
}

func (b *bucketCLI) find(ref string) (bucket, error) {
	all, err := b.buckets()
	if err != nil {
		return bucket{}, err
	}
	for _, bk := range all {
		if bk.ID == ref || bk.Name == ref || bk.Bucket == ref {
			return bk, nil
		}
	}
	return bucket{}, fmt.Errorf("no bucket %q in %s: shipo bucket ls", ref, b.project)
}

// remote splits BUCKET/KEY into the bucket and the key ("" for the whole bucket).
func (b *bucketCLI) remote(ref string) (bucket, string, error) {
	name, key, _ := strings.Cut(strings.TrimPrefix(ref, "/"), "/")
	bk, err := b.find(name)
	return bk, key, err
}

// isUpload tells cp's direction: the side whose first segment names a bucket of the project.
func (b *bucketCLI) isUpload(src, dst string) (bool, error) {
	is := func(ref string) bool {
		if ref == "" {
			return false
		}
		_, _, err := b.remote(ref)
		return err == nil
	}
	switch {
	case dst != "" && is(dst) && !is(src):
		return true, nil
	case is(src) && (dst == "" || !is(dst)):
		return false, nil
	case is(src) && is(dst):
		return false, errors.New("both sides name a bucket: say which way with shipo bucket upload or download")
	}
	return false, errors.New("neither side names a bucket of this project: shipo bucket ls")
}

func (b *bucketCLI) add(name string, public bool) error {
	var bk bucket
	if err := b.c.do("POST", "/v1/projects/"+url.PathEscape(b.project)+"/buckets", map[string]any{"name": name, "public": public}, &bk); err != nil {
		return err
	}
	for i := 0; bk.Status != "ready" && i < 60; i++ {
		if bk.Status == "failed" {
			return fmt.Errorf("the bucket could not be created: %s", bk.Message)
		}
		time.Sleep(2 * time.Second)
		if err := b.c.do("GET", "/v1/buckets/"+bk.ID, nil, &bk); err != nil {
			return err
		}
	}
	who := "private"
	if bk.Public {
		who = "public"
	}
	fmt.Printf("✓ bucket %s (%s)\n", bk.Name, who)
	fmt.Println("  give it to a service (its S3_* variables): shipo bucket link " + bk.Name + " [--service NAME] [--prefix MEDIA_]")
	fmt.Println("  add files: shipo bucket cp ./file " + bk.Name + "/")
	return nil
}

func (b *bucketCLI) list() error {
	all, err := b.buckets()
	if err != nil {
		return err
	}
	if len(all) == 0 {
		fmt.Println("no bucket: shipo bucket add files")
	}
	links := b.links()
	for _, bk := range all {
		who := "private"
		if bk.Public {
			who = "public"
		}
		size := ""
		if bk.SizeBytes != nil && bk.Objects != nil {
			size = fmt.Sprintf("  %s in %d files", humanBytes(int(*bk.SizeBytes)), *bk.Objects)
		}
		state := ""
		if bk.Status != "ready" {
			state = "  (" + bk.Status + ")"
		}
		linked := "  not linked: shipo bucket link " + bk.Name
		if ls := links[bk.ID]; len(ls) > 0 {
			linked = "  → " + strings.Join(ls, ", ")
		}
		fmt.Printf("%-20s %-8s%s%s%s\n", bk.Name, who, size, state, linked)
	}
	return nil
}

func (b *bucketCLI) ls(ref string) error {
	bk, prefix, err := b.remote(ref)
	if err != nil {
		return err
	}
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	var out struct {
		Objects   []bucketObject `json:"objects"`
		Folders   []string       `json:"folders"`
		Truncated bool           `json:"truncated"`
	}
	if err := b.c.do("GET", "/v1/buckets/"+bk.ID+"/objects?limit=1000&prefix="+url.QueryEscape(prefix), nil, &out); err != nil {
		return err
	}
	for _, f := range out.Folders {
		fmt.Printf("%-10s %-12s %s\n", "folder", "", strings.TrimPrefix(f, prefix))
	}
	for _, o := range out.Objects {
		fmt.Printf("%-10s %-12s %s\n", humanBytes(int(o.SizeBytes)), ago(o.LastModified), strings.TrimPrefix(o.Key, prefix))
	}
	if len(out.Folders)+len(out.Objects) == 0 {
		fmt.Println("empty")
	}
	if out.Truncated {
		fmt.Println("… (1000 shown)")
	}
	return nil
}

// upload sends one file, or with rec every file of a folder, under key.
func (b *bucketCLI) upload(local, ref string, rec bool) error {
	bk, key, err := b.remote(ref)
	if err != nil {
		return err
	}
	st, err := os.Stat(local)
	if err != nil {
		return err
	}
	if st.IsDir() {
		if !rec {
			return fmt.Errorf("%s is a folder: add -r", local)
		}
		if key != "" && !strings.HasSuffix(key, "/") {
			key += "/"
		}
		n := 0
		err := filepath.WalkDir(local, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !d.Type().IsRegular() {
				return err
			}
			rel, _ := filepath.Rel(local, p)
			if err := b.put(bk, key+filepath.ToSlash(rel), p); err != nil {
				return err
			}
			n++
			return nil
		})
		if err == nil {
			fmt.Printf("✓ %d files sent to %s/%s\n", n, bk.Name, key)
		}
		return err
	}
	if key == "" || strings.HasSuffix(key, "/") {
		key += filepath.Base(local)
	}
	if err := b.put(bk, key, local); err != nil {
		return err
	}
	fmt.Printf("✓ %s → %s/%s (%s)\n", local, bk.Name, key, humanBytes(int(st.Size())))
	return nil
}

func (b *bucketCLI) put(bk bucket, key, local string) error {
	f, err := os.Open(local)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	var signed struct {
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
	}
	ctype := mimeType(local)
	if err := b.c.do("POST", "/v1/buckets/"+bk.ID+"/objects/upload-url", map[string]any{"key": key, "contentType": ctype, "size": st.Size()}, &signed); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	req, err := http.NewRequest("PUT", signed.URL, f)
	if err != nil {
		return err
	}
	req.ContentLength = st.Size()
	for k, v := range signed.Headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("%s: object storage answered %s %s", key, resp.Status, strings.TrimSpace(string(msg)))
	}
	return nil
}

// download fetches one file, or with rec everything under a prefix into a folder.
func (b *bucketCLI) download(ref, local string, rec bool) error {
	bk, key, err := b.remote(ref)
	if err != nil {
		return err
	}
	if !rec {
		if key == "" || strings.HasSuffix(key, "/") {
			return errors.New("name a file (BUCKET/KEY), or add -r for everything under a prefix")
		}
		if local == "" {
			local = path.Base(key)
		} else if st, err := os.Stat(local); err == nil && st.IsDir() {
			local = filepath.Join(local, path.Base(key))
		}
		n, err := b.get(bk, key, local)
		if err == nil {
			fmt.Printf("✓ %s/%s → %s (%s)\n", bk.Name, key, local, humanBytes(int(n)))
		}
		return err
	}
	if key != "" && !strings.HasSuffix(key, "/") {
		key += "/"
	}
	if local == "" {
		local = "."
	}
	count := 0
	var walk func(prefix string) error
	walk = func(prefix string) error {
		var out struct {
			Objects   []bucketObject `json:"objects"`
			Folders   []string       `json:"folders"`
			Truncated bool           `json:"truncated"`
		}
		if err := b.c.do("GET", "/v1/buckets/"+bk.ID+"/objects?limit=1000&prefix="+url.QueryEscape(prefix), nil, &out); err != nil {
			return err
		}
		if out.Truncated {
			return fmt.Errorf("%s holds more than 1000 entries in one folder: download it in parts", prefix)
		}
		for _, o := range out.Objects {
			rel := strings.TrimPrefix(o.Key, key)
			// Object names are anyone's (an app's visitors upload them): only a plain path under
			// local, never "..", a drive or a backslash, and never over an existing file.
			if rel == "" || strings.ContainsAny(rel, `\:`) || !filepath.IsLocal(filepath.FromSlash(rel)) {
				fmt.Fprintf(os.Stderr, "  skipped %q: not a plain path\n", o.Key)
				continue
			}
			dst := filepath.Join(local, filepath.FromSlash(rel))
			if _, err := os.Lstat(dst); err == nil {
				fmt.Fprintf(os.Stderr, "  kept %s: it exists here (remove it to download it again)\n", dst)
				continue
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return err
			}
			if _, err := b.get(bk, o.Key, dst); err != nil {
				return err
			}
			count++
		}
		for _, f := range out.Folders {
			if err := walk(f); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(key); err != nil {
		return err
	}
	fmt.Printf("✓ %d files from %s/%s → %s\n", count, bk.Name, key, local)
	return nil
}

func (b *bucketCLI) get(bk bucket, key, local string) (int64, error) {
	var signed struct {
		URL string `json:"url"`
	}
	if err := b.c.do("GET", "/v1/buckets/"+bk.ID+"/objects/download-url?key="+url.QueryEscape(key), nil, &signed); err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	resp, err := http.Get(signed.URL)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return 0, fmt.Errorf("%s: object storage answered %s", key, resp.Status)
	}
	tmp := local + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(f, resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && resp.ContentLength >= 0 && n != resp.ContentLength {
		err = fmt.Errorf("%s: the download stopped after %d of %d bytes", key, n, resp.ContentLength)
	}
	if err != nil {
		os.Remove(tmp)
		return 0, err
	}
	return n, os.Rename(tmp, local)
}

func (b *bucketCLI) rm(ref string, rec, yes bool) error {
	bk, key, err := b.remote(ref)
	if err != nil {
		return err
	}
	if !rec {
		if key == "" || strings.HasSuffix(key, "/") {
			return errors.New("name a file (BUCKET/KEY), or a prefix with -r --yes")
		}
		if err := b.c.do("DELETE", "/v1/buckets/"+bk.ID+"/objects?key="+url.QueryEscape(key), nil, nil); err != nil {
			return err
		}
		fmt.Printf("✓ %s/%s deleted\n", bk.Name, key)
		return nil
	}
	if key == "" {
		return errors.New("name a prefix (BUCKET/photos/); to empty the whole bucket, delete it: shipo bucket delete")
	}
	if !strings.HasSuffix(key, "/") {
		key += "/" // www means the folder www/, never www2/ too
	}
	if !yes {
		return fmt.Errorf("this deletes every file under %s/%s: add --yes", bk.Name, key)
	}
	total := 0
	for {
		var out struct {
			Deleted   int  `json:"deleted"`
			Truncated bool `json:"truncated"`
		}
		if err := b.c.do("DELETE", "/v1/buckets/"+bk.ID+"/objects?prefix="+url.QueryEscape(key), nil, &out); err != nil {
			return err
		}
		total += out.Deleted
		if !out.Truncated {
			break
		}
	}
	fmt.Printf("✓ %d files deleted under %s/%s\n", total, bk.Name, key)
	return nil
}

// mimeType guesses a file's type from its name (the bucket serves it with this type).
func mimeType(name string) string {
	if t := mime.TypeByExtension(filepath.Ext(name)); t != "" {
		return t
	}
	return "application/octet-stream"
}

// link gives a service a bucket's variables (or takes them back); they apply on its next deploy.
func (b *bucketCLI) link(on bool, ref, prefix, svcName, folderService string) error {
	bk, err := b.find(ref)
	if err != nil {
		return err
	}
	var svcs []service
	if err := b.c.do("GET", "/v1/projects/"+url.PathEscape(b.project)+"/services", nil, &svcs); err != nil {
		return err
	}
	var svc *service
	for i := range svcs {
		if (svcName != "" && (svcs[i].Slug == svcName || svcs[i].ID == svcName)) || (svcName == "" && svcs[i].ID == folderService) {
			svc = &svcs[i]
		}
	}
	if svc == nil {
		names := make([]string, len(svcs))
		for i, s := range svcs {
			names[i] = s.Slug
		}
		if svcName == "" {
			return fmt.Errorf("which service? --service NAME (%s)", strings.Join(names, ", "))
		}
		return fmt.Errorf("no service %s in %s (%s)", svcName, b.project, strings.Join(names, ", "))
	}
	path := "/v1/services/" + svc.ID + "/buckets/" + bk.ID
	if !on {
		if err := b.c.do("DELETE", path, nil, nil); err != nil {
			return err
		}
		fmt.Printf("✓ %s no longer gets %s's variables, from its next deploy: shipo redeploy\n", svc.Slug, bk.Name)
		return nil
	}
	if err := b.c.do("PUT", path, map[string]string{"prefix": prefix}, nil); err != nil {
		return err
	}
	fmt.Printf("✓ %s gets %s's variables: %sS3_ENDPOINT, %sS3_REGION, %sS3_BUCKET, %sS3_ACCESS_KEY_ID, %sS3_SECRET_ACCESS_KEY\n",
		svc.Slug, bk.Name, prefix, prefix, prefix, prefix, prefix)
	fmt.Println("  from its next deploy: shipo redeploy")
	return nil
}

type bucketLink struct {
	Bucket    string `json:"bucket"`
	BucketID  string `json:"bucketId"`
	ServiceID string `json:"serviceId"`
	Prefix    string `json:"prefix"`
}

// links: for each bucket id, the services it is linked to ("api", "worker (MEDIA_)").
func (b *bucketCLI) links() map[string][]string {
	var svcs []service
	if b.c.do("GET", "/v1/projects/"+url.PathEscape(b.project)+"/services", nil, &svcs) != nil {
		return nil
	}
	out := map[string][]string{}
	for _, s := range svcs {
		var ls []bucketLink
		if b.c.do("GET", "/v1/services/"+s.ID+"/buckets", nil, &ls) != nil {
			continue
		}
		for _, l := range ls {
			name := s.Slug
			if l.Prefix != "" {
				name += " (" + l.Prefix + ")"
			}
			out[l.BucketID] = append(out[l.BucketID], name)
		}
	}
	return out
}
