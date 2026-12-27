package main

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type config struct {
	API   string `json:"api"`
	Token string `json:"token"`
	// Workspace chosen with shipo workspace use (empty: your own).
	Workspace string `json:"workspace,omitempty"`
}

// link is .shipo.json: which service this folder deploys to.
type link struct {
	Project   string `json:"project"`
	Service   string `json:"service"`
	ServiceID string `json:"serviceId"`
	// Environment is shown only; Project already names the environment's project (shop-staging).
	Environment string `json:"environment,omitempty"`
	// Workspace the project belongs to, when it is not your own (someone else's you are a member of).
	Workspace string `json:"workspace,omitempty"`
}

type project struct {
	ID   string `json:"id"`
	Slug string `json:"slug"`
}

type service struct {
	ID                  string     `json:"id"`
	Slug                string     `json:"slug"`
	URL                 string     `json:"url"`
	Replicas            int32      `json:"replicas"`
	CurrentDeploymentID *string    `json:"currentDeploymentId"`
	Kind                string     `json:"kind"`
	StartCommand        *string    `json:"startCommand"`
	HealthcheckPath     *string    `json:"healthcheckPath"`
	PreDeploy           *string    `json:"preDeploy"`
	AutoscaleMin        *int32     `json:"autoscaleMin"`
	AutoscaleMax        *int32     `json:"autoscaleMax"`
	AutoscaleCPU        int32      `json:"autoscaleCpu"`
	AutoscaleRPS        *int32     `json:"autoscaleRps"`
	SleepAfter          *int32     `json:"sleepAfter"`
	SleepingSince       *time.Time `json:"sleepingSince"`
	PrivateSince        *time.Time `json:"privateSince"`
	Internal            bool       `json:"internal"`    // web: no public address, only InternalURL in the project
	InternalURL         string     `json:"internalUrl"` // web: what the project's other services call (${{slug.URL}})
	Schedule            *string    `json:"schedule"`
	GitRepo             *string    `json:"gitRepo"`
	GitBranch           *string    `json:"gitBranch"`
	RootDir             string     `json:"rootDir"`
	CPUMillis           int32      `json:"cpuMillis"`
	MemoryMB            int32      `json:"memoryMb"`
	Dockerfile          *string    `json:"dockerfile"`     // relative to the source's root; nil: shipo.toml's [build], else ./Dockerfile
	BuildContext        *string    `json:"buildContext"`   // the folder the build sees; nil: shipo.toml's [build], else the root
	WatchPaths          []string   `json:"watchPaths"`     // more paths whose changes rebuild it (monorepo)
	TimeoutSeconds      *int32     `json:"timeoutSeconds"` // cron: how long a run may last; nil: the default hour
	ScratchGB           *int32     `json:"scratchGb"`      // a temporary disk at /work ($SHIPO_SCRATCH_DIR); nil: none
	// MissingVariables: what the shipo.toml of its latest build requires (required_variables)
	// that it does not have; its next deployment fails with MISSING_VARIABLES until they are set.
	MissingVariables []requiredVariable `json:"missingVariables"`
	// SizeWarning: its instances ask more memory than any machine has, so they can never start.
	SizeWarning string `json:"sizeWarning"`
}

// timeout says how long a cron run may last, or how long a new version may take to start.
func (s service) timeout() string {
	if s.Kind != "cron" {
		if s.TimeoutSeconds == nil || *s.TimeoutSeconds == 0 {
			return "timeout: 5m for a new version to start (the default)"
		}
		return "timeout: " + shortDuration(time.Duration(*s.TimeoutSeconds)*time.Second) + " for a new version to start"
	}
	if s.TimeoutSeconds == nil || *s.TimeoutSeconds == 0 {
		return "timeout: 1h per run (the default)"
	}
	return "timeout: " + shortDuration(time.Duration(*s.TimeoutSeconds)*time.Second) + " per run"
}

// scratch describes the temporary disk, if there is one.
func (s service) scratch() string {
	if s.ScratchGB == nil || *s.ScratchGB == 0 {
		return "scratch: none"
	}
	return fmt.Sprintf("scratch: %d GB at /work ($SHIPO_SCRATCH_DIR), emptied at each run or restart", *s.ScratchGB)
}

// shortDuration: 8h, 1h30m, 90s, without Go's trailing zero units (8h0m0s).
func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// sleep says when the service sleeps, and whether it does now.
func (s service) sleep() string {
	if s.SleepAfter == nil {
		return "sleep: never"
	}
	m := *s.SleepAfter
	d := fmt.Sprintf("%dm", m)
	if m%60 == 0 {
		d = fmt.Sprintf("%dh", m/60)
	} else if m > 60 {
		d = fmt.Sprintf("%dh%dm", m/60, m%60)
	}
	if s.SleepingSince != nil {
		return fmt.Sprintf("sleep: after %s without requests (asleep since %s: the next request wakes it)", d, s.SleepingSince.Local().Format("15:04"))
	}
	return fmt.Sprintf("sleep: after %s without requests", d)
}

// instances says how many run, and the autoscaling range if there is one.
func (s service) instances() string {
	n := fmt.Sprintf("%d instance%s", s.Replicas, plural(s.Replicas))
	if s.AutoscaleMax != nil {
		n += fmt.Sprintf(", autoscaled %d–%d at %d%% CPU", *s.AutoscaleMin, *s.AutoscaleMax, s.AutoscaleCPU)
		if s.AutoscaleRPS != nil {
			n += fmt.Sprintf(" or %d requests/s each", *s.AutoscaleRPS)
		}
	}
	return n
}

func (s service) size() string {
	mem := fmt.Sprintf("%d MB", s.MemoryMB)
	if s.MemoryMB%1024 == 0 {
		mem = fmt.Sprintf("%d GB", s.MemoryMB/1024)
	}
	return fmt.Sprintf("%g vCPU, %s", float64(s.CPUMillis)/1000, mem)
}

// where says where a service runs: its address, or what it is when it has none.
func (s service) where() string {
	switch s.Kind {
	case "worker":
		return "worker (no address)"
	case "cron":
		return "cron " + deref(s.Schedule) + " (UTC)"
	}
	if s.Internal {
		return "internal " + s.InternalURL + " (no public address: only the project's services reach it)"
	}
	if s.PrivateSince != nil {
		return s.URL + " (private)"
	}
	return s.URL
}

type deployment struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Status    string    `json:"status"`
	SourceOf  *string   `json:"sourceOf"`
	Error     *string   `json:"error"`
	CreatedAt time.Time `json:"createdAt"`
	CommitSHA *string   `json:"commitSha"`
	CommitMsg *string   `json:"commitMessage"`
	GitRef    *string   `json:"gitRef"`
	Image     *string   `json:"image"`
}

func configPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = os.Getenv("HOME")
	}
	return filepath.Join(dir, "shipo", "config.json")
}

func saveConfig(c config) error {
	p := configPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(p, data, 0o600)
}

// newClient uses SHIPO_TOKEN (and SHIPO_API) when set, without needing a login: CI and agents
// run with an agent key and never touch the person's saved token. Otherwise the saved login.
func newClient() (*client, error) {
	if t := os.Getenv("SHIPO_TOKEN"); t != "" {
		api := os.Getenv("SHIPO_API")
		if api == "" {
			var c config
			if data, err := os.ReadFile(configPath()); err == nil && json.Unmarshal(data, &c) == nil && c.API != "" {
				api = c.API
			} else {
				api = defaultAPI
			}
		}
		return withWorkspace(&client{api: strings.TrimSuffix(api, "/"), token: t}, "")
	}
	c, err := loadConfig()
	if err != nil {
		return nil, err
	}
	return withWorkspace(&client{api: c.API, token: c.Token}, c.Workspace)
}

// workspaceFlag is --workspace, taken out of the arguments by main.
var workspaceFlag string

// withWorkspace picks the workspace: --workspace, else SHIPO_WORKSPACE, else saved (from shipo
// workspace use). An e-mail is the owner of the workspace, looked up among yours.
func withWorkspace(c *client, saved string) (*client, error) {
	ws := cmp.Or(workspaceFlag, os.Getenv("SHIPO_WORKSPACE"))
	c.explicit = ws != ""
	ws = cmp.Or(ws, saved)
	if ws == "" || ws == "me" {
		return c, nil
	}
	id, err := c.resolveWorkspace(ws)
	if err != nil {
		return nil, err
	}
	c.workspace = id
	return c, nil
}

type workspace struct {
	ID    string   `json:"id"`
	Owner string   `json:"owner"`
	Role  roleName `json:"role"`
}

// resolveWorkspace turns an owner's e-mail (or an id) into a workspace id you belong to.
func (c *client) resolveWorkspace(ws string) (string, error) {
	var out struct{ Workspaces []workspace }
	bare := *c
	bare.workspace = ""
	if err := bare.do("GET", "/v1/workspaces", nil, &out); err != nil {
		return "", err
	}
	for _, w := range out.Workspaces {
		if w.ID == ws || strings.EqualFold(w.Owner, ws) {
			return w.ID, nil
		}
	}
	return "", fmt.Errorf("no workspace %q among yours: shipo workspaces lists them", ws)
}

// setAuth adds the token, and the workspace when one is chosen.
func (c *client) setAuth(h http.Header) {
	h.Set("Authorization", "Bearer "+c.token)
	if c.workspace != "" {
		h.Set("Shipo-Workspace", c.workspace)
	}
}

// loadConfig reads the saved login (shipo login).
func loadConfig() (config, error) {
	var c config
	data, err := os.ReadFile(configPath())
	if err != nil {
		return c, errors.New("not logged in: shipo login (or set SHIPO_TOKEN to an agent key)")
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, fmt.Errorf("%s: %w", configPath(), err)
	}
	return c, nil
}

const defaultAPI = "https://api.shipo.sh"

// readLink reads this folder's .shipo.json, if there is one.
func readLink() (link, bool) {
	var l link
	data, err := os.ReadFile(".shipo.json")
	return l, err == nil && json.Unmarshal(data, &l) == nil && l.ServiceID != ""
}

func saveLink(l link) error {
	data, _ := json.MarshalIndent(l, "", "  ")
	return os.WriteFile(".shipo.json", append(data, '\n'), 0o644)
}

func linked() (*client, link, error) {
	c, err := newClient()
	if err != nil {
		return nil, link{}, err
	}
	data, err := os.ReadFile(".shipo.json")
	if err != nil {
		return nil, link{}, errors.New("this folder is not linked: shipo init PROJECT")
	}
	var l link
	if err := json.Unmarshal(data, &l); err != nil {
		return nil, link{}, fmt.Errorf(".shipo.json: %w", err)
	}
	if !c.explicit {
		c.workspace = l.Workspace // the linked project's workspace (empty: your own)
	}
	return c, l, nil
}

type client struct {
	api, token string
	workspace  string // sent as Shipo-Workspace; empty: your own (or an agent key's)
	explicit   bool   // chosen by --workspace or SHIPO_WORKSPACE: wins over the folder's link
	noWait     bool   // a request held for a person's approval returns heldError, not waited for
}

type httpError struct {
	status int
	msg    string
	code   string // the API's stable code, when it gives one (MISSING_VARIABLES)
	body   string // the error's JSON, for the codes that carry more (missing); a string keeps httpError comparable
}

func (e httpError) Error() string { return e.msg }

func apiStatus(err error) int {
	var he httpError
	if errors.As(err, &he) {
		return he.status
	}
	return 0
}

func (c *client) do(method, path string, in, out any) error {
	var body []byte
	if in != nil {
		body, _ = json.Marshal(in)
	}
	return c.doRaw(method, path, "application/json", body, out)
}

func (c *client) doRaw(method, path, contentType string, body []byte, out any) error {
	req, err := http.NewRequest(method, c.api+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	c.setAuth(req.Header)
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := (&http.Client{Timeout: 5 * time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		var e struct{ Error, Code string }
		json.Unmarshal(data, &e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return httpError{status: resp.StatusCode, msg: e.Error, code: e.Code, body: string(data)}
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode == 202 {
		var held struct {
			Approval *approval `json:"approval"`
			URL      string    `json:"url"`
		}
		if json.Unmarshal(data, &held) == nil && held.Approval != nil && held.Approval.ID != "" {
			if c.noWait {
				printHeld(*held.Approval, held.URL)
				return heldError{*held.Approval}
			}
			if data, err = c.waitApproval(*held.Approval, held.URL); err != nil {
				return err
			}
		}
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

// waitApproval waits while a person decides on a request this agent key made, and returns what
// the request answered once approved.
func (c *client) waitApproval(a approval, link string) ([]byte, error) {
	printHeld(a, link)
	fmt.Fprintln(os.Stderr, "   waiting…")
	deadline := time.Now().Add(24 * time.Hour)
	for time.Now().Before(deadline) {
		if err := c.do("GET", "/v1/approvals/"+a.ID+"?wait=60", nil, &a); err != nil {
			return nil, err
		}
		switch a.Status {
		case "pending":
			continue
		case "executed":
			fmt.Fprintf(os.Stderr, "✓ approved by %s\n", deref(a.DecidedBy))
			return []byte(deref(a.Result)), nil
		case "failed":
			return nil, fmt.Errorf("approved by %s, but it failed: %s", deref(a.DecidedBy), deref(a.Result))
		case "refused":
			return nil, fmt.Errorf("refused by %s", deref(a.DecidedBy))
		default:
			return nil, fmt.Errorf("the approval %s is %s", a.ID, a.Status)
		}
	}
	return nil, errors.New("no decision after 24 hours")
}

// printHeld says what waits for a person's approval, and where they decide.
func printHeld(a approval, link string) {
	fmt.Fprintf(os.Stderr, "✋ %s needs a person's approval (%s).\n", a.Summary, a.ID)
	if link != "" {
		fmt.Fprintf(os.Stderr, "   They decide at %s\n", link)
	}
	fmt.Fprintf(os.Stderr, "   or with: shipo approvals approve %s   (or refuse)\n", a.ID)
}

// heldError: a request held for a person's approval, not waited for (client.noWait).
type heldError struct{ approval approval }

func (e heldError) Error() string {
	return "waiting for a person's approval (" + e.approval.ID + "): it runs as soon as they approve"
}

// stream prints a streamed text response line by line.
func (c *client) stream(path, prefix string) error {
	_, err := c.streamFrom(path, prefix, 0, nil)
	return err
}

// buildPrefix starts each line of a build's logs.
const buildPrefix = "  │ "

// streamBuild prints a build's logs, its warnings standing out (buildLine).
func (c *client) streamBuild(path string) error {
	_, err := c.streamFrom(path, buildPrefix, 0, buildLine(stdoutColor()))
	return err
}

// streamFrom prints the stream's lines after the first skip ones (a reconnection, the beginning
// already shown), each through format when given, and returns how many lines it read in all.
func (c *client) streamFrom(path, prefix string, skip int, format func(string) string) (int, error) {
	req, err := http.NewRequest("GET", c.api+path, nil)
	if err != nil {
		return 0, err
	}
	c.setAuth(req.Header)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return 0, httpError{status: resp.StatusCode, msg: resp.Status}
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	n := 0
	for sc.Scan() {
		if n++; n > skip {
			line := sc.Text()
			if format != nil {
				line = format(line)
			}
			fmt.Println(prefix + line)
		}
	}
	return n, sc.Err()
}

// ---- small helpers ----

// reorder moves flags before positional arguments, so "init demo --service web" works with package flag.
// reorder moves flags before positional arguments, so they may come in any order
// (shipo init PROJECT --service web). Boolean flags take no value.
func reorder(fs *flag.FlagSet, args []string) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		if strings.HasPrefix(args[i], "-") {
			flags = append(flags, args[i])
			name := strings.TrimLeft(args[i], "-")
			if f := fs.Lookup(name); f != nil {
				if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
					continue
				}
			}
			if !strings.Contains(args[i], "=") && i+1 < len(args) {
				flags = append(flags, args[i+1])
				i++
			}
		} else {
			pos = append(pos, args[i])
		}
	}
	return append(flags, pos...)
}

// slugish mirrors the server's slug rule closely enough to find what it created.
func slugish(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
	}
	out := strings.TrimLeft(b.String(), "-0123456789")
	if len(out) > 30 {
		out = out[:30]
	}
	return strings.TrimRight(out, "-")
}

func baseName(p string) string { return filepath.Base(p) }

func humanBytes(n int) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func ago(t time.Time) string {
	d := time.Since(t).Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return t.Format("2006-01-02")
}

func plural(n int32) string {
	if n > 1 {
		return "s"
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// download writes a GET response to w (a file of a volume, say); errors carry the API's message.
func (c *client) download(path string, w io.Writer) (int64, error) {
	req, err := http.NewRequest("GET", c.api+path, nil)
	if err != nil {
		return 0, err
	}
	c.setAuth(req.Header)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var e struct{ Error string }
		json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return 0, httpError{status: resp.StatusCode, msg: e.Error}
	}
	n, err := io.Copy(w, resp.Body)
	if err == nil && resp.ContentLength >= 0 && n != resp.ContentLength {
		err = fmt.Errorf("the download stopped after %d of %d bytes", n, resp.ContentLength)
	}
	return n, err
}
