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
	"slices"
	"sort"
	"strings"
)

// importCmd moves a project from another host. Vercel only, for now.
func importCmd(args []string) error {
	if len(args) == 0 || args[0] != "vercel" {
		return errors.New("usage: shipo import vercel [--project NAME] [--env production|preview] [--no-env]   (in the project's folder)")
	}
	return importVercel(args[1:])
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

	// A folder already linked (shipo init): its project and service, no second one.
	var p project
	var web service
	c, l, err := linked()
	if err == nil && !nameSet(fs, "project") {
		p, web = project{Slug: l.Project}, service{ID: l.ServiceID, Slug: l.Service}
	} else {
		if c, err = newClient(); err != nil {
			return err
		}
		if p, err = ensureProject(c, *name); err != nil {
			return err
		}
		if web, err = ensureService(c, p.Slug, map[string]any{"name": "web", "kind": "web"}); err != nil {
			return err
		}
		if err := saveLink(link{Project: p.Slug, Service: web.Slug, ServiceID: web.ID, Workspace: c.workspace}); err != nil {
			return err
		}
	}
	fmt.Printf("✓ %s/%s, linked to this folder\n", p.Slug, web.Slug)
	// Vercel never gives back its Sensitive variables: their stand-ins are left out, to be set by hand.
	var missing []string
	if bad := placeholders(env, order); len(bad) > 0 {
		missing = bad
		kept := order[:0:0]
		for _, k := range order {
			if !slices.Contains(bad, k) {
				kept = append(kept, k)
			}
		}
		order = kept
	}
	if len(order) > 0 {
		names, skipped, err := sendEnv(c, "/v1/services/"+web.ID+"/env", env, order, false)
		if err != nil {
			return err
		}
		printImported(names, skipped)
	}
	webHas := map[string]bool{}
	for _, k := range order {
		webHas[k] = !isPlatformVar(k)
	}
	if len(missing) > 0 {
		fmt.Printf("\n%d variables are not given back by Vercel (Sensitive) or empty:\n", len(missing))
		typed := askSecrets(missing)
		if len(typed) > 0 {
			patch := map[string]*string{}
			for k, v := range typed {
				patch[k] = &v
				webHas[k] = true
			}
			if err := c.do("PATCH", "/v1/services/"+web.ID+"/env", patch, nil); err != nil {
				return err
			}
			fmt.Printf("✓ %d set (values not shown)\n", len(typed))
		}
		for _, k := range missing {
			if !webHas[k] {
				fmt.Printf("  still to set: shipo env set %s=…\n", k)
			}
		}
	}

	for _, cr := range vc.Crons {
		svcName := cronServiceName(cr.Path)
		svc, err := ensureService(c, p.Slug, map[string]any{"name": svcName, "kind": "cron", "schedule": cr.Schedule})
		if err != nil {
			return fmt.Errorf("cron %s: %w", cr.Path, err)
		}
		if err := c.do("PATCH", "/v1/services/"+svc.ID, map[string]string{"schedule": cr.Schedule}, nil); err != nil {
			return fmt.Errorf("cron %s: %w", cr.Path, err) // it existed: the schedule of vercel.json
		}
		if err := setupHTTPCron(c, svc, "${{"+web.Slug+".URL}}"+cr.Path); err != nil {
			return fmt.Errorf("cron %s: %w", cr.Path, err)
		}
		if webHas["CRON_SECRET"] { // a reference to a variable web lacks would fail the deployment
			ref := "${{" + web.Slug + ".CRON_SECRET}}"
			if err := c.do("PATCH", "/v1/services/"+svc.ID+"/env", map[string]*string{"CRON_SECRET": &ref}, nil); err != nil {
				return err
			}
		}
		fmt.Printf("✓ cron %s: %s calls %s (UTC, like Vercel)\n", svc.Slug, cr.Schedule, cr.Path)
	}
	if len(vc.Crons) > 0 {
		if !webHas["CRON_SECRET"] {
			fmt.Println("  web has no CRON_SECRET: the cron jobs call without Authorization. If the routes check one:")
			fmt.Println("  shipo env --shared set CRON_SECRET=…, then on web and on each cron job CRON_SECRET=${{shared.CRON_SECRET}}")
		}
	}
	if len(vc.other) > 0 {
		fmt.Printf("\nnot moved from vercel.json: %s (redirects and headers belong in the app, e.g. next.config)\n", strings.Join(vc.other, ", "))
	}
	fmt.Println("\nnext:")
	fmt.Println("  shipo up --dry-run      what would be sent")
	fmt.Println("  shipo up                build and deploy; the cron jobs call the new version")
	fmt.Println("  shipo domain add …      your domains, once it works on its Shipo address")
	return nil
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
