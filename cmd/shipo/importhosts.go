package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
)

// importPlan is what a host's project becomes on Shipo: a web service with the variables, a
// service per other process and per cron job (each running web's image: no build of their own),
// and HTTP cron jobs (Vercel's).
type importPlan struct {
	host      string // shown: "Vercel", "Heroku"…
	env       map[string]string
	order     []string
	webStart  string // the web process's command ("": the image's)
	release   string // run before each version goes live (Heroku's release phase)
	workers   []process
	crons     []cronJob
	httpCrons []httpCron
	notes     []string // what was not moved, said at the end
}

type process struct{ name, command string }

type cronJob struct{ name, schedule, command string }

type httpCron struct{ path, schedule string }

// procfile reads a Procfile: web, release and the other processes.
func procfile(dir string) (web, release string, others []process, err error) {
	f, err := os.Open(dir + "/Procfile")
	if os.IsNotExist(err) {
		return "", "", nil, nil
	}
	if err != nil {
		return "", "", nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, cmd, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		name, cmd = strings.TrimSpace(name), strings.TrimSpace(cmd)
		switch name {
		case "web":
			web = cmd
		case "release":
			release = cmd
		default:
			others = append(others, process{name, cmd})
		}
	}
	return web, release, others, sc.Err()
}

// cronLine reads "*/5 * * * * command" (a crontab line).
func cronLine(line string) (schedule, command string, ok bool) {
	f := strings.Fields(line)
	if len(f) > 0 && strings.HasPrefix(f[0], "@") {
		return f[0], strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), f[0])), len(f) > 1
	}
	if len(f) < 6 {
		return "", "", false
	}
	rest := strings.TrimSpace(line)
	for range 5 {
		rest = strings.TrimSpace(rest[strings.IndexAny(rest, " \t"):])
	}
	return strings.Join(f[:5], " "), rest, true
}

// runCLI runs a host's own CLI (the user is signed in to it) and returns its output. Its
// messages go to the terminal; its output is never printed.
func runCLI(hint string, name string, args ...string) ([]byte, error) {
	if _, err := exec.LookPath(name); err != nil {
		return nil, fmt.Errorf("the %s CLI is needed to read the variables (%s), or --no-env", name, hint)
	}
	cmd := exec.Command(name, args...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w (signed in?)", name, strings.Join(args, " "), err)
	}
	return out, nil
}

func jsonEnv(out []byte) (map[string]string, []string, error) {
	var raw map[string]any
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, nil, fmt.Errorf("unexpected output: %w", err)
	}
	env := map[string]string{}
	var order []string
	for k, v := range raw {
		if v == nil {
			continue
		}
		env[k] = fmt.Sprint(v)
		order = append(order, k)
	}
	sort.Strings(order)
	return env, order, nil
}

// planHeroku: heroku config, the Procfile. Heroku Scheduler's jobs cannot be read: said at the end.
func planHeroku(app string, noEnv bool) (importPlan, error) {
	p := importPlan{host: "Heroku"}
	var err error
	if p.webStart, p.release, p.workers, err = procfile("."); err != nil {
		return p, err
	}
	if !noEnv {
		args := []string{"config", "--json"}
		if app != "" {
			args = append(args, "--app", app)
		}
		out, err := runCLI("https://devcenter.heroku.com/articles/heroku-cli", "heroku", args...)
		if err != nil {
			return p, err
		}
		if p.env, p.order, err = jsonEnv(out); err != nil {
			return p, err
		}
	}
	p.notes = append(p.notes, "Heroku Scheduler jobs (not readable from its CLI): add each with shipo init P --service NAME --cron \"…\" --image-from web --start \"CMD\"")
	return p, nil
}

// planRailway: railway variables, railway.json (start, pre-deploy, cron schedule).
func planRailway(noEnv bool) (importPlan, error) {
	p := importPlan{host: "Railway"}
	if data, err := os.ReadFile("railway.json"); err == nil {
		var rc struct {
			Deploy struct {
				StartCommand     string `json:"startCommand"`
				PreDeployCommand any    `json:"preDeployCommand"`
				CronSchedule     string `json:"cronSchedule"`
			} `json:"deploy"`
		}
		if err := json.Unmarshal(data, &rc); err != nil {
			return p, fmt.Errorf("railway.json: %w", err)
		}
		p.webStart = rc.Deploy.StartCommand
		switch v := rc.Deploy.PreDeployCommand.(type) {
		case string:
			p.release = v
		case []any:
			var cmds []string
			for _, c := range v {
				cmds = append(cmds, fmt.Sprint(c))
			}
			p.release = strings.Join(cmds, " && ")
		}
		if rc.Deploy.CronSchedule != "" {
			p.notes = append(p.notes, "this Railway service runs on a schedule ("+rc.Deploy.CronSchedule+"): shipo init P --service NAME --cron \""+rc.Deploy.CronSchedule+"\" in a folder of its own")
		}
	} else if _, err := os.Stat("railway.toml"); err == nil {
		p.notes = append(p.notes, "railway.toml is not read: set start and pre-deploy with shipo set start=… predeploy=…")
	}
	if !noEnv {
		out, err := runCLI("npm i -g @railway/cli, then railway link", "railway", "variables", "--json")
		if err != nil {
			return p, err
		}
		var err2 error
		if p.env, p.order, err2 = jsonEnv(out); err2 != nil {
			return p, err2
		}
	}
	p.notes = append(p.notes, railwayPrivate(p.env)...)
	p.notes = append(p.notes, "a Railway project's other services are imported from their own folders, one by one")
	return p, nil
}

// railwayPrivate: Railway's DATABASE_URL (REDIS_URL…) is on its private network (*.railway.internal),
// out of reach from anywhere else. Its public twin (DATABASE_PUBLIC_URL) takes its place, so the
// app keeps working, and the data can be copied from it.
func railwayPrivate(env map[string]string) []string {
	var notes []string
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !strings.Contains(env[k], ".railway.internal") {
			continue
		}
		public := strings.TrimSuffix(k, "_URL") + "_PUBLIC_URL"
		if pv, ok := env[public]; ok && pv != "" && !strings.Contains(pv, ".railway.internal") {
			env[k] = pv
			notes = append(notes, k+" was on Railway's private network: it takes "+public+"'s value (Railway's public address)")
		} else {
			notes = append(notes, k+" points at Railway's private network, out of reach from Shipo: give it a public address (Railway: the service's Networking, TCP proxy)")
		}
	}
	return notes
}

// planScalingo: scalingo env, the Procfile, cron.json.
func planScalingo(app string, noEnv bool) (importPlan, error) {
	p := importPlan{host: "Scalingo"}
	var err error
	if p.webStart, p.release, p.workers, err = procfile("."); err != nil {
		return p, err
	}
	if p.release == "" {
		if hook, ok := p.findWorker("postdeploy"); ok {
			p.release = hook // run once per deployment, like a pre-deploy here
		}
	}
	if data, err := os.ReadFile("cron.json"); err == nil {
		var cj struct {
			Jobs []struct {
				Command string `json:"command"`
			} `json:"jobs"`
		}
		if err := json.Unmarshal(data, &cj); err != nil {
			return p, fmt.Errorf("cron.json: %w", err)
		}
		for i, j := range cj.Jobs {
			if sch, cmd, ok := cronLine(j.Command); ok {
				p.crons = append(p.crons, cronJob{fmt.Sprintf("cron-%d", i+1), sch, cmd})
			}
		}
	}
	if !noEnv {
		args := []string{"env"}
		if app != "" {
			args = []string{"--app", app, "env"}
		}
		out, err := runCLI("https://doc.scalingo.com/tools/cli/start", "scalingo", args...)
		if err != nil {
			return p, err
		}
		if p.env, p.order, err = parseDotenv(strings.NewReader(string(out))); err != nil {
			return p, err
		}
	}
	return p, nil
}

// planClever: clever env (CC_RUN_COMMAND is the start command), clevercloud/cron.json.
func planClever(app string, noEnv bool) (importPlan, error) {
	p := importPlan{host: "Clever Cloud"}
	if data, err := os.ReadFile("clevercloud/cron.json"); err == nil {
		var lines []string
		if err := json.Unmarshal(data, &lines); err != nil {
			return p, fmt.Errorf("clevercloud/cron.json: %w", err)
		}
		for i, l := range lines {
			if sch, cmd, ok := cronLine(l); ok {
				cmd = strings.ReplaceAll(strings.ReplaceAll(cmd, "$ROOT/", "./"), "$ROOT", ".")
				p.crons = append(p.crons, cronJob{fmt.Sprintf("cron-%d", i+1), sch, cmd})
			}
		}
	}
	if !noEnv {
		args := []string{"env"}
		if app != "" {
			args = append(args, "--app", app)
		}
		out, err := runCLI("npm i -g clever-tools, then clever link", "clever", args...)
		if err != nil {
			return p, err
		}
		if p.env, p.order, err = parseDotenv(strings.NewReader(string(out))); err != nil {
			return p, err
		}
		p.webStart = p.env["CC_RUN_COMMAND"]
		if hook := p.env["CC_PRE_RUN_HOOK"]; hook != "" {
			p.notes = append(p.notes, "CC_PRE_RUN_HOOK is not moved (it ran at each start): a migration belongs in shipo set predeploy=…")
		}
	}
	return p, nil
}

func (p *importPlan) findWorker(name string) (string, bool) {
	for i, w := range p.workers {
		if w.name == name {
			p.workers = slices.Delete(p.workers, i, i+1)
			return w.command, true
		}
	}
	return "", false
}

// importHost is shipo import heroku|railway|scalingo|clever.
func importHost(host string, args []string) error {
	fs := flag.NewFlagSet("import "+host, flag.ExitOnError)
	name := fs.String("project", "", "the Shipo project (default: this folder's name)")
	app := fs.String("app", "", "the app on "+host+" (default: the one its CLI finds for this folder)")
	noEnv := fs.Bool("no-env", false, "do not import the variables")
	fs.Parse(reorder(fs, args))
	var plan importPlan
	var err error
	switch host {
	case "heroku":
		plan, err = planHeroku(*app, *noEnv)
	case "railway":
		plan, err = planRailway(*noEnv)
	case "scalingo":
		plan, err = planScalingo(*app, *noEnv)
	case "clever", "clever-cloud", "clevercloud":
		plan, err = planClever(*app, *noEnv)
	default:
		return errors.New("usage: shipo import vercel|heroku|railway|scalingo|clever [--project P] [--app APP] [--no-env]")
	}
	if err != nil {
		return err
	}
	if *name == "" {
		if *app != "" {
			*name = *app
		} else {
			wd, _ := os.Getwd()
			*name = baseName(wd)
		}
	}
	return applyImport(plan, *name, nameSet(fs, "project"))
}

// applyImport creates (or takes) the project and its services, and sets the variables: the web
// service's own, the others' as references to them (one place to change a value).
func applyImport(plan importPlan, name string, nameGiven bool) error {
	var p project
	var web service
	c, l, err := linked()
	if err == nil && !nameGiven {
		p, web = project{Slug: l.Project}, service{ID: l.ServiceID, Slug: l.Service}
	} else {
		if c, err = newClient(); err != nil {
			return err
		}
		if p, err = ensureProject(c, name); err != nil {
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

	settings := map[string]any{}
	if plan.webStart != "" {
		settings["startCommand"] = plan.webStart
	}
	if plan.release != "" {
		settings["preDeploy"] = plan.release
	}
	if len(settings) > 0 {
		if err := c.do("PATCH", "/v1/services/"+web.ID, settings, nil); err != nil {
			return err
		}
		if plan.webStart != "" {
			fmt.Printf("✓ web starts with: %s\n", plan.webStart)
		}
		if plan.release != "" {
			fmt.Printf("✓ before each version goes live: %s\n", plan.release)
		}
	}

	// The host's stand-ins (Vercel's Sensitive variables) are left out, then asked for.
	env, order := plan.env, plan.order
	missing := placeholders(env, order)
	order = slices.DeleteFunc(slices.Clone(order), func(k string) bool { return slices.Contains(missing, k) })
	webHas := map[string]bool{}
	if len(order) > 0 {
		names, skipped, err := sendEnv(c, "/v1/services/"+web.ID+"/env", env, order, false)
		if err != nil {
			return err
		}
		printImported(names, skipped)
		for _, k := range names {
			webHas[k] = true
		}
	}
	if len(missing) > 0 {
		fmt.Printf("\n%d variables are empty or a stand-in (%s does not give their value back):\n", len(missing), plan.host)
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
	if webHas["DATABASE_URL"] && plan.host != "Vercel" {
		plan.notes = append(plan.notes, "DATABASE_URL still points at the "+plan.host+" database: the app works with it. Once deployed, move the data "+
			"(at a quiet time: what is written meanwhile is not copied): shipo db add postgres --copy-from "+web.Slug+".DATABASE_URL")
	}

	// Each other process and cron job runs web's image, with web's variables by reference.
	refs := map[string]*string{}
	for k := range webHas {
		v := "${{" + web.Slug + "." + k + "}}"
		refs[k] = &v
	}
	sibling := func(body map[string]any, start, what string) error {
		svc, err := ensureService(c, p.Slug, body)
		if err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		if err := c.do("PATCH", "/v1/services/"+svc.ID, map[string]any{"startCommand": start}, nil); err != nil {
			return err
		}
		if len(refs) > 0 {
			if err := c.do("PATCH", "/v1/services/"+svc.ID+"/env", refs, nil); err != nil {
				return err
			}
		}
		if err := c.do("PATCH", "/v1/services/"+svc.ID, map[string]any{"imageFrom": web.Slug}, nil); err != nil {
			return err
		}
		fmt.Printf("✓ %s %s: %s (web's image, each new version of it)\n", what, svc.Slug, start)
		return nil
	}
	for _, w := range plan.workers {
		if err := sibling(map[string]any{"name": w.name, "kind": "worker"}, w.command, "worker"); err != nil {
			return err
		}
	}
	for _, cj := range plan.crons {
		if err := sibling(map[string]any{"name": cj.name, "kind": "cron", "schedule": cj.schedule}, cj.command, "cron "+cj.schedule); err != nil {
			return err
		}
	}

	for _, cr := range plan.httpCrons {
		svc, err := ensureService(c, p.Slug, map[string]any{"name": cronServiceName(cr.path), "kind": "cron", "schedule": cr.schedule})
		if err != nil {
			return fmt.Errorf("cron %s: %w", cr.path, err)
		}
		if err := c.do("PATCH", "/v1/services/"+svc.ID, map[string]string{"schedule": cr.schedule}, nil); err != nil {
			return err
		}
		if webHas["CRON_SECRET"] { // set before its first run; a reference to a missing variable would fail it
			ref := "${{" + web.Slug + ".CRON_SECRET}}"
			if err := c.do("PATCH", "/v1/services/"+svc.ID+"/env", map[string]*string{"CRON_SECRET": &ref}, nil); err != nil {
				return err
			}
		}
		if err := setupHTTPCron(c, svc, "${{"+web.Slug+".URL}}"+cr.path); err != nil {
			return fmt.Errorf("cron %s: %w", cr.path, err)
		}
		fmt.Printf("✓ cron %s: %s calls %s (UTC, like %s)\n", svc.Slug, cr.schedule, cr.path, plan.host)
	}
	if len(plan.httpCrons) > 0 && !webHas["CRON_SECRET"] {
		fmt.Println("  web has no CRON_SECRET: the cron jobs call without Authorization. If the routes check one:")
		fmt.Println("  shipo env --shared set CRON_SECRET=…, then on web and on each cron job CRON_SECRET=${{shared.CRON_SECRET}}")
	}

	if len(plan.notes) > 0 {
		fmt.Println("\nto know:")
		for _, n := range plan.notes {
			fmt.Println("  - " + n)
		}
	}
	fmt.Println("\nnext:")
	fmt.Println("  shipo up --dry-run      what would be sent")
	fmt.Println("  shipo up                build and deploy (the other services take web's new version)")
	fmt.Println("  shipo domain add …      your domains, once it works on its Shipo address")
	return nil
}
