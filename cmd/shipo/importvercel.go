package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// importCmd moves a project from another host, in its folder.
func importCmd(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: shipo import vercel|heroku|railway|scalingo|clever [--project P] [--no-env]   (in the project's folder)")
	}
	if args[0] == "vercel" {
		return importVercel(args[1:])
	}
	return importHost(args[0], args[1:])
}

// vercelConfig is what shipo reads of vercel.json.
type vercelConfig struct {
	Crons []struct {
		Path     string `json:"path"`
		Schedule string `json:"schedule"`
	} `json:"crons"`
	other []string // the other keys, not moved over
}

func readVercelConfig(dir string) (vercelConfig, error) {
	var vc vercelConfig
	data, err := os.ReadFile(filepath.Join(dir, "vercel.json"))
	if os.IsNotExist(err) {
		return vc, nil
	}
	if err != nil {
		return vc, err
	}
	if err := json.Unmarshal(data, &vc); err != nil {
		return vc, fmt.Errorf("vercel.json: %w", err)
	}
	var keys map[string]json.RawMessage
	json.Unmarshal(data, &keys)
	for k := range keys {
		if k != "crons" && k != "$schema" {
			vc.other = append(vc.other, k)
		}
	}
	sort.Strings(vc.other)
	return vc, nil
}

// cronServiceName names the service of a Vercel cron path: /api/cron/examples → cron-examples.
func cronServiceName(path string) string {
	p := strings.Trim(path, "/")
	p, _, _ = strings.Cut(p, "?")
	p = strings.TrimPrefix(p, "api/")
	p = strings.TrimPrefix(p, "cron/")
	p = strings.TrimPrefix(p, "crons/")
	name := slugish(strings.ReplaceAll(p, "/", "-"))
	if name == "" || name == "cron" {
		return "cron"
	}
	if len(name) > 40 {
		name = strings.Trim(name[:40], "-")
	}
	return "cron-" + name
}

// importVercel, in a Vercel project's folder: a Shipo project with a web service for it, its
// production variables (through the user's own vercel CLI: values never shown), and a cron service
// per vercel.json cron, calling the app the way Vercel does (Bearer $CRON_SECRET). Nothing is
// deployed: the user checks, then runs shipo up.
func importVercel(args []string) error {
	fs := flag.NewFlagSet("import vercel", flag.ExitOnError)
	name := fs.String("project", "", "the Shipo project (default: the Vercel project's name)")
	envName := fs.String("env", "production", "which Vercel environment's variables")
	noEnv := fs.Bool("no-env", false, "do not import the variables")
	fs.Parse(reorder(fs, args))

	var vlink struct {
		ProjectName string `json:"projectName"`
	}
	if data, err := os.ReadFile(filepath.Join(".vercel", "project.json")); err == nil {
		json.Unmarshal(data, &vlink)
	} else if !*noEnv {
		return errors.New("this folder is not linked to Vercel (no .vercel/project.json): run vercel link first, or --no-env")
	}
	if *name == "" {
		*name = vlink.ProjectName
	}
	if *name == "" {
		wd, _ := os.Getwd()
		*name = baseName(wd)
	}
	vc, err := readVercelConfig(".")
	if err != nil {
		return err
	}

	// The variables first: if the vercel CLI fails, nothing was created.
	var env map[string]string
	var order []string
	if !*noEnv {
		if env, order, err = vercelEnvPull(*envName); err != nil {
			return err
		}
	}

	plan := importPlan{host: "Vercel", env: env, order: order}
	for _, cr := range vc.Crons {
		plan.httpCrons = append(plan.httpCrons, httpCron{path: cr.Path, schedule: cr.Schedule})
	}
	if len(vc.other) > 0 {
		plan.notes = append(plan.notes, "not moved from vercel.json: "+strings.Join(vc.other, ", ")+" (redirects and headers belong in the app, e.g. next.config)")
	}
	return applyImport(plan, *name, nameSet(fs, "project"))
}

// vercelEnvPull runs the user's own vercel CLI into a private temporary file, read then removed.
func vercelEnvPull(envName string) (map[string]string, []string, error) {
	bin, args := "vercel", []string{}
	if _, err := exec.LookPath("vercel"); err != nil {
		if _, err := exec.LookPath("npx"); err != nil {
			return nil, nil, errors.New("the vercel CLI is needed to read the variables (npm i -g vercel), or --no-env")
		}
		bin, args = "npx", []string{"--yes", "vercel"}
	}
	dir, err := os.MkdirTemp("", "shipo-import-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "env")
	cmd := exec.Command(bin, append(args, "env", "pull", file, "--environment="+envName, "--yes")...)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return nil, nil, fmt.Errorf("vercel env pull: %w (signed in? vercel login)", err)
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	return parseDotenv(f)
}

func nameSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) { set = set || f.Name == name })
	return set
}

// askSecrets asks, on a terminal only, for each value Vercel did not give back, without echoing
// it: Enter leaves one out. Elsewhere (an agent, CI) it asks nothing.
func askSecrets(keys []string) map[string]string {
	out := map[string]string{}
	if os.Getenv("SHIPO_NO_PROMPT") != "" {
		return out
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return out
	}
	defer tty.Close()
	stty := func(arg string) error {
		cmd := exec.Command("stty", arg)
		cmd.Stdin = tty
		return cmd.Run()
	}
	if stty("-echo") != nil {
		return out
	}
	defer stty("echo")
	fmt.Fprintln(tty, "  type each value (not shown), or Enter to set it later:")
	r := bufio.NewReader(tty)
	for _, k := range keys {
		fmt.Fprintf(tty, "  %s: ", k)
		line, err := r.ReadString('\n')
		fmt.Fprintln(tty)
		if err != nil {
			break
		}
		if v := strings.TrimRight(line, "\r\n"); v != "" {
			out[k] = v
		}
	}
	return out
}

// ensureProject creates the project, or takes it when it exists and is ours.
func ensureProject(c *client, name string) (project, error) {
	var p project
	err := c.do("POST", "/v1/projects", map[string]string{"name": name}, &p)
	if apiStatus(err) == 409 {
		if c.do("GET", "/v1/projects/"+slugish(name)+"/services", nil, nil) == nil {
			return project{Slug: slugish(name)}, nil
		}
		return p, fmt.Errorf("the project name %q is taken: --project OTHER", name)
	}
	return p, err
}

// ensureService creates the service, or takes the project's one of that name.
func ensureService(c *client, projectSlug string, body map[string]any) (service, error) {
	var svc service
	err := c.do("POST", "/v1/projects/"+projectSlug+"/services", body, &svc)
	if apiStatus(err) != 409 {
		return svc, err
	}
	var all []service
	if err := c.do("GET", "/v1/projects/"+projectSlug+"/services", nil, &all); err != nil {
		return svc, err
	}
	for _, s := range all {
		if s.Slug == slugish(body["name"].(string)) {
			return s, nil
		}
	}
	return svc, fmt.Errorf("the address of service %q is taken", body["name"])
}
