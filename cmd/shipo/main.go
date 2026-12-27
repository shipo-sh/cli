// shipo is the Shipo command line.
//
//	shipo login --api URL --token TOKEN
//	shipo init PROJECT [--service NAME]     link this folder to a project and a service
//	shipo up                                 build and deploy this folder
//	shipo status | logs [-f] | env [set K=V…|unset K…] | redeploy | rollback [DEPLOYMENT] | scale N
package main

import (
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const usage = `shipo — deploy apps and databases on the European cloud made for agents

  shipo login                           sign in from the browser (or --token TOKEN, e.g. in CI)
  shipo version                         the version of this CLI (a newer one is announced after any command)
  shipo upgrade                         replace this CLI with the latest release (checksum verified)
  shipo token                           print your token (to sign in to the console)
  shipo init PROJECT [--service NAME]   link this folder to a project and a service
       [--worker | --cron "0 3 * * *"]   …that runs continuously without an address, or on a schedule (UTC)
       [--start "CMD"]                   …with its own start command (e.g. "node worker.js")
       [--image-from web]                …running web's image, each new version of it (a cron beside its app)
       [--cron "*/5 * * * *" --http URL] …a cron job that only calls a URL, with Bearer CRON_SECRET (the shared
                                         one, or the folder's service's); --http and --image-from keep the folder's link
       [--no-link]                       …and leave this folder linked where it is
  shipo import vercel|heroku|railway|scalingo|clever   in the app's folder, through that host's own CLI:
       [--project P] [--app APP]         project, web service, variables (names shown, values never),
                                         Procfile processes and cron jobs (on web's image); then shipo up
  shipo template list                   ready-made apps (n8n, Metabase, WordPress…)
  shipo template deploy n8n --project P deploy one, with its database and volume
  shipo up [--dry-run]                  build and deploy this folder (--dry-run: list what would be sent)
  shipo up -f compose.yaml --dry-run    the plan for a Docker Compose file: services, managed databases,
                                        volumes, variables rewritten, warnings; nothing made
  shipo up -f compose.yaml [--yes]      then deploy it (asks first; --yes for agents and CI) [--project P]
  shipo up --image n8nio/n8n:latest     deploy a ready-made image (set its port: shipo set port=5678)
  shipo image login ghcr.io --username U --password-stdin   a private image: the registry login it is
                                        read and pulled with (ghcr.io: a token with read:packages), checked,
                                        stored encrypted, never shown; then shipo up --image ghcr.io/org/app:tag
                                        (shipo image: show it; shipo image logout: remove it)
  shipo status                          the service and its latest deployments, and the variables its
                                        shipo.toml requires (required_variables) that it lacks; a cron
                                        service's recent runs: pending (no machine yet), running, succeeded,
                                        failed, how long, and why it waits or failed
  shipo service [list] | rm NAME        the project's services; rm deletes one (databases stay)
  shipo service open [NAME]             open a service in the browser (a private one with an access link)
  shipo service public|private [NAME]   who can open it: anyone, or only your access links
  shipo service internal [NAME]         no public address: only the project's services reach it (${{NAME.URL}});
                                        never sleeps; shipo service public NAME gives its address back
  shipo logs [-f] [--tail N]            the app's logs
  shipo logs --since 2h [--grep TEXT]   past logs (14 days), instances gone since included
  shipo logs --db NAME [--since 1d]     a database's logs
  shipo incident [--service S] [--json] what is wrong: the version at fault, the diff, the errors, the line
  shipo logs --build [DEPLOYMENT] [-f]  a build's logs (the latest deployment's), to read again
  shipo metrics [--since 6h] [--db NAME]  CPU, memory, network, requests, errors, latency
  shipo ssh [-- CMD…]                   a shell (or a command) in a running instance
  shipo project rm NAME --yes           delete a project: all of it stops (restorable for 7 days)
  shipo environment [list]              the project's environments (production, staging…)
  shipo environment new staging         a copy of production: services, settings, variables,
       [--from ENV] [--branch staging]   volumes and databases (empty), same versions deployed
       [--data anonymized|full]          …databases holding a copy of the data: anonymized (people's data
       [--expires 7d]                    replaced) or full; it deletes itself after --expires (default 7d)
  shipo environment anonymization       what an anonymized copy replaces, column by column
  shipo environment use staging         this folder now deploys to that environment
  shipo fork [TASK] [--pr 482]          a copy of production for one task: data anonymized, its own
       [--branch B] [--expires 7d]       addresses; it ends when the pull request is merged or closed
       [--data empty] [--use]            (or expires); --use links this folder to it
  shipo rehearse [--command C]          run the migration (default: pre_deploy) on a fresh anonymized copy
       [--deployment D] [--timeout 30]   of production first: duration, result, tables and columns changed,
                                        risks (data lost, long locks); production is not touched
  shipo environment rm staging --yes    delete an environment and everything in it
  shipo env                             list variables
  shipo env set KEY=VALUE…              set variables (applied on the next deploy or redeploy)
  shipo env set --build-only NPMRC="$(cat ~/.npmrc)"   given to the build only, as a secret, never to the app:
                                        RUN --mount=type=secret,id=NPMRC,target=/root/.npmrc npm ci
       [--from-file NPMRC=$HOME/.npmrc]  …the value read from a file
  shipo env set --runtime NPMRC         back to a variable of the running app (the list marks "(build only)")
  shipo env unset KEY…                  remove variables
  shipo env public KEY… [--build]       a Dockerfile build also gets it as a build argument (ARG KEY): for
                                        NEXT_PUBLIC_…, VITE_…, never a real secret (its value shows in the image
                                        and in the code sent to browsers); --build also gives it to builds
                                        (build+runtime); an agent's request waits for a person (--no-wait: don't)
  shipo env private KEY…                a BuildKit secret only again
  shipo env --service NAME …            another service's variables than this folder's
  shipo env import .env | -             set every variable of a .env file (or stdin), names shown, values never
                                        (left out: the previous host's own, VERCEL_*, RAILWAY_*…; --all keeps them)
  shipo env --shared [set|unset …]      the project's shared variables
                                        values may reference others: ${{shared.KEY}}, ${{mydb.PASSWORD}},
                                        ${{api.URL}} (internal address), ${{api.PUBLIC_URL}}, ${{api.KEY}}
  shipo redeploy                        restart the live version with the current variables
  shipo rollback [DEPLOYMENT]           go back to the previous (or given) deployment
  shipo scale N                         run N instances
  shipo scale 1..5 [--cpu 70] [--rps 50]  as many as the load needs (CPU %, requests/s per instance)
  shipo set sleep=30m | sleep=off       stop after that long without requests; the next request wakes it
  shipo set start="CMD" | schedule="…"  change the start command (empty: the image's) or the cron schedule
  shipo set image-from=web             run web's image and each new version of it (empty: build its own again)
  shipo set cpu=0.5 memory=1GB          size of each instance (default 1 vCPU, 512 MB)
  shipo set port=5678                   the port the app listens on (default 8080, given as $PORT)
  shipo set healthcheck=/health         live only once this path answers (empty: removed)
  shipo set predeploy="npm run migrate" run before each new version goes live (empty: removed)
  shipo set timeout=8h                  cron: how long a run may last, 1m to 12h (also seconds; 0: the default 1h)
  shipo set timeout=15m                 web, worker: how long a new version may take to start (first install,
                                        migrations), 1m to 30m (0: the default 5m)
  shipo set scratch=20GB                a temporary disk at /work ($SHIPO_SCRATCH_DIR) for downloads and unpacking,
                                        1 to 50 GB, emptied at each run or restart (0: none)
  shipo set dockerfile=docker/web.Dockerfile context=apps/web   the Dockerfile to build with and the
                                        folder the build sees, from the source's root (empty: removed)
  shipo set watch="packages/shared/**,package.json"   in a monorepo, more paths whose changes rebuild
                                        this service and give it a pull request preview, besides its
                                        own folder (globs from the repo's root; empty: removed)
                                        all of these can live in a shipo.toml next to the code:
                                        [deploy] start, pre_deploy, healthcheck, port, replicas,
                                        cpu, memory, schedule, timeout, scratch (applied by each build);
                                        [build] dockerfile = "docker/web.Dockerfile", context = "apps/web",
                                        watch = ["packages/shared/**"]
  shipo events [-n 50]                  what happened: deploys, crashes, failed cron runs, runs waiting for a machine
  shipo notify add URL [--events …]     send them to Slack, Discord or any webhook (list, test, rm)
  shipo notify add --email ADDRESS      … to an e-mail address (confirmed first unless a member's)
  shipo notify add --telegram           … to a Telegram chat or group (a link to open, then Start)
                                        --events: deploy.live, deploy.failed, service.crashed, cron.failed, cron.stuck,
                                        service.scaled, approval.requested, volume.full, volume.grown,
                                        service.down, service.up, service.errors, service.slow, alerts.paused
  shipo usage [--from 2026-12-01]       what the project used this month
  shipo run                             run a cron service now, outside its schedule (shipo status: its runs)
  shipo volume add /data [--size GB]    a disk kept across deploys (list, resize, set, detach, attach, wipe, rm, trash, restore)
  shipo bucket add files                an S3 bucket (ls, cp, rm, link, unlink, public, private, delete)
  shipo domain add www.example.tn       your own domain, with HTTPS (list, rm)
  shipo domain connect www.example.tn   the same; your DNS provider adds the records when it can (Cloudflare, IONOS…)
  shipo egress-ips                      the addresses Shipo's apps, cron jobs and imports come from, one per
                                        line: allow them in an outside firewall (a database to copy, an API)
  shipo git connect OWNER/REPO          deploy on every push, a preview per pull request
       [--branch main] [--dir apps/web]  (disconnect to stop)
  shipo db add postgres [--instances N] create a managed Postgres and give DATABASE_URL to this service
  shipo db add redis --cache            a Redis that evicts its least recently used keys when full (a cache)
  shipo db list | link | unlink | rm    manage the project's databases
  shipo db set NAME memory=2GB          a database's memory per instance, 256 MB to 8 GB (Postgres: connections
                                        and buffers follow; restarts replicas first, then switches over the
                                        primary; MySQL, Redis: restart on their disk, about 30 s)
  shipo db set NAME eviction=allkeys-lru|noeviction   Redis: a cache, or writes fail when full (the default)
  shipo db user add NAME [--readonly] [DB]   a Postgres account of its own, given to a service as
                                        ${{DB.users.NAME.URL}} (list, credentials, rotate, rm)

Teams (a workspace is an account: yours, or one you were invited to)
  shipo workspaces                      the workspaces you belong to, and your role
  shipo workspace use OWNER-EMAIL | me  where the next commands act (or --workspace X on any command)
  shipo members                         the members of the workspace, and pending invitations
  shipo members invite EMAIL [--admin]  invite someone (they get an e-mail with a link to join)
  shipo members role EMAIL admin|member change a role (admins invite, remove and delete projects)
  shipo members rm EMAIL                remove a member (or cancel their invitation)
  shipo invitations [accept ID]         invitations you received

Agents (Claude Code, Cursor, Codex…)
  shipo keys add laptop --agent claude-code   a key for an agent, limited to this project
       [--project P] [--budget 50] [--days 90]  (give it to the agent as SHIPO_TOKEN)
  shipo keys [list] | rm NAME           the keys (budget spent this month); rm revokes one at once
  shipo keys budget NAME 20|off         how much of the offer it may take alone each month (about 4 € per
                                        GB of memory on S); beyond it, it proposes a plan you approve
  shipo approvals [--all]               what agents asked for and wait on (deleting, domains, restores)
  shipo approvals approve|refuse ID     decide: approved, it runs now as the agent asked
  shipo plans [--all]                   plans agents propose: what they change, the risk, the cost
  shipo plans show|approve|refuse ID    read one, decide; shipo plans apply ID [--wait] applies it
  shipo keys require-plan NAME on|off   that key changes nothing except through approved plans
  shipo journal [-n 30] [--all]         who did what: you, an agent (which key) or Shipo itself
`

// version is set at release time (-ldflags "-X main.version=v0.1.0").
var version = "dev"

func main() {
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	// --workspace OWNER-EMAIL|ID, anywhere: the workspace this command acts in.
	all := os.Args[1:]
	for i := 0; i < len(all); i++ {
		if v, ok := strings.CutPrefix(all[i], "--workspace="); ok {
			workspaceFlag, all = v, append(all[:i:i], all[i+1:]...)
			i--
		} else if all[i] == "--workspace" && i+1 < len(all) {
			workspaceFlag, all = all[i+1], append(all[:i:i], all[i+2:]...)
			i--
		} else if all[i] == "--" {
			break
		}
	}
	if len(all) == 0 {
		fmt.Print(usage)
		os.Exit(2)
	}
	cmd, args := all[0], all[1:]
	// Help never does anything else (help.go): checked before any command runs.
	if cmd == "help" && len(args) > 0 {
		fmt.Print(commandHelp(args[0], args[1:]))
		return
	}
	if helpWanted(args) {
		fmt.Print(commandHelp(cmd, args))
		return
	}
	// A notice on stderr once the command is done, when a newer CLI is out (checked once a day).
	notice := func() {}
	if cmd != "upgrade" && cmd != "ssh" && cmd != "shell" {
		notice = startUpdateCheck()
	}
	var err error
	switch cmd {
	case "version", "--version", "-v":
		fmt.Println("shipo", version)
		notice()
		return
	case "import":
		err = importCmd(args)
	case "upgrade", "update":
		err = upgrade(args)
	case "login":
		err = login(args)
	case "init":
		err = initCmd(args)
	case "up", "deploy":
		err = up(args)
	case "status":
		err = status()
	case "logs":
		err = logs(args)
	case "incident", "why":
		err = incidentCmd(args, os.Stdout)
	case "env":
		err = envCmd(args)
	case "redeploy":
		err = redeploy()
	case "rollback":
		err = rollback(args)
	case "scale":
		err = scale(args)
	case "set":
		err = setCmd(args)
	case "run":
		err = runNow(args, os.Stdout)
	case "volume", "volumes":
		err = volumeCmd(args)
	case "bucket", "buckets":
		err = bucketCmd(args)
	case "git":
		err = gitCmd(args)
	case "workspaces":
		err = listWorkspaces()
	case "workspace":
		err = workspaceCmd(args)
	case "members", "member":
		err = membersCmd(args)
	case "invitations", "invitation":
		err = invitationsCmd(args)
	case "ssh", "shell":
		err = sshCmd(args)
	case "project", "projects":
		err = projectCmd(args)
	case "environment", "environments":
		err = environmentCmd(args)
	case "fork":
		err = forkCmd(args)
	case "rehearse":
		err = rehearseCmd(args)
	case "service", "services":
		err = serviceCmd(args)
	case "template", "templates":
		err = templateCmd(args)
	case "notify":
		err = notifyCmd(args)
	case "events":
		err = eventsCmd(args)
	case "metrics":
		err = metricsCmd(args)
	case "usage":
		err = usageCmd(args)
	case "domain", "domains":
		err = domainCmd(args)
	case "db":
		err = dbCmd(args)
	case "image", "images":
		err = imageCmd(args, os.Stdin, os.Stdout)
	case "egress-ips", "egress":
		err = egressCmd(args, os.Stdout, os.Stderr)
	case "token":
		// The token acts as the person (it approves, makes keys): printed only to a terminal, never
		// into an agent's transcript or a pipe.
		c, e := newClient()
		if e == nil && !stdoutTerminal() {
			e = errors.New("shipo token prints only to a terminal: run it yourself (an agent uses SHIPO_TOKEN with an agent key)")
		}
		if e == nil {
			fmt.Println(c.token)
		}
		err = e
	case "keys", "key":
		err = keysCmd(args)
	case "approvals", "approval":
		err = approvalsCmd(args)
	case "plans", "plan":
		err = plansCmd(args, os.Stdout)
	case "journal", "audit":
		err = journalCmd(args)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
	if err != nil {
		if code, ok := err.(exitStatus); ok {
			os.Exit(int(code)) // shipo ssh -- cmd: the remote command's own code
		}
		fmt.Fprintln(os.Stderr, "✗", err)
		notice()
		os.Exit(1)
	}
	notice()
}

func login(args []string) error {
	fs := flag.NewFlagSet("login", flag.ExitOnError)
	api := fs.String("api", defaultAPI, "API address")
	token := fs.String("token", "", "API token (SHIPO_TOKEN is used as is, never saved)")
	fs.Parse(args)
	if *token == "" {
		t, err := browserLogin(strings.TrimRight(*api, "/"))
		if err != nil {
			return err
		}
		*token = t
	}
	c := &client{api: strings.TrimRight(*api, "/"), token: *token}
	var me struct{ Email string }
	if err := c.do("GET", "/v1/me", nil, &me); err != nil {
		return err
	}
	if err := saveConfig(config{API: c.api, Token: c.token}); err != nil {
		return err
	}
	fmt.Printf("✓ logged in as %s on %s\n", me.Email, c.api)
	return nil
}

func initCmd(args []string) error {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	serviceName := fs.String("service", "", "service name (default: the folder name)")
	worker := fs.Bool("worker", false, "a worker: runs continuously, no address")
	cron := fs.String("cron", "", "a cron job with this schedule, in UTC")
	start := fs.String("start", "", "start command (default: the image's)")
	imageFrom := fs.String("image-from", "", "run this other service's image, and each new version of it (no build)")
	httpURL := fs.String("http", "", "a cron job that calls this URL (with Authorization: Bearer $CRON_SECRET when set)")
	noLink := fs.Bool("no-link", false, "create the service without linking this folder to it")
	fs.Parse(reorder(fs, args))
	if *worker && *cron != "" {
		return errors.New("--worker and --cron do not go together")
	}
	if *httpURL != "" && (*cron == "" || *imageFrom != "" || *start != "") {
		return errors.New(`--http goes with --cron, alone: shipo init P --service ping --cron "*/5 * * * *" --http URL`)
	}
	body := map[string]any{"kind": "web"}
	switch {
	case *worker:
		body["kind"] = "worker"
	case *cron != "":
		body["kind"], body["schedule"] = "cron", *cron
	}
	if *start != "" {
		body["startCommand"] = *start
	}
	if fs.NArg() != 1 {
		return errors.New("usage: shipo init PROJECT [--service NAME]")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if *serviceName == "" {
		wd, _ := os.Getwd()
		*serviceName = baseName(wd)
	}

	var p project
	err = c.do("POST", "/v1/projects", map[string]string{"name": fs.Arg(0)}, &p)
	if apiStatus(err) == 409 {
		// Reuse it if it is ours.
		err = c.do("GET", "/v1/projects/"+slugish(fs.Arg(0))+"/services", nil, nil)
		if err == nil {
			p = project{Slug: slugish(fs.Arg(0))}
		} else {
			return fmt.Errorf("the project name %q is taken", fs.Arg(0))
		}
	} else if err != nil {
		return err
	}

	var svc service
	body["name"] = *serviceName
	err = c.do("POST", "/v1/projects/"+p.Slug+"/services", body, &svc)
	if apiStatus(err) == 409 {
		var all []service
		if err := c.do("GET", "/v1/projects/"+p.Slug+"/services", nil, &all); err != nil {
			return err
		}
		for _, s := range all {
			if s.Slug == slugish(*serviceName) {
				svc = s
			}
		}
		if svc.ID == "" {
			return fmt.Errorf("the address of service %q is taken, choose another name with --service", *serviceName)
		}
	} else if err != nil {
		return err
	}
	// A service with no code of its own (--http, --image-from) leaves the folder linked where it was:
	// it is usually created from its app's folder.
	prev, hadLink := readLink()
	if *noLink || (hadLink && (*httpURL != "" || *imageFrom != "")) {
		if hadLink {
			fmt.Printf("  (this folder stays linked to %s)\n", prev.Service)
		}
	} else if err := saveLink(link{Project: p.Slug, Service: svc.Slug, ServiceID: svc.ID, Workspace: c.workspace}); err != nil {
		return err
	}
	switch {
	case *httpURL != "":
		if err := cronSecretRef(c, p.Slug, svc, prev, hadLink); err != nil {
			return err
		}
		if err := setupHTTPCron(c, svc, *httpURL); err != nil {
			return err
		}
		fmt.Printf("✓ %s/%s calls %s on its schedule (UTC)\n", p.Slug, svc.Slug, *httpURL)
	case *imageFrom != "":
		if err := c.do("PATCH", "/v1/services/"+svc.ID, map[string]string{"imageFrom": *imageFrom}, nil); err != nil {
			return err
		}
		fmt.Printf("✓ %s/%s runs the image of %s, and each new version of it: no shipo up here\n", p.Slug, svc.Slug, *imageFrom)
	default:
		fmt.Printf("✓ linked to %s/%s\n  %s\n  next: shipo up\n", p.Slug, svc.Slug, svc.where())
	}
	return nil
}

// cronSecretRef gives an HTTP cron job the app's CRON_SECRET, as a reference (the value never
// leaves Shipo): the project's shared one, or the one of the service this folder is linked to.
func cronSecretRef(c *client, projectSlug string, svc service, prev link, hadLink bool) error {
	ref := ""
	var vars map[string]string
	if c.do("GET", "/v1/projects/"+projectSlug+"/env", nil, &vars) == nil {
		if _, ok := vars["CRON_SECRET"]; ok {
			ref = "${{shared.CRON_SECRET}}"
		}
	}
	if ref == "" && hadLink && prev.Project == projectSlug && prev.ServiceID != svc.ID {
		vars = nil
		if c.do("GET", "/v1/services/"+prev.ServiceID+"/env", nil, &vars) == nil {
			if _, ok := vars["CRON_SECRET"]; ok {
				ref = "${{" + prev.Service + ".CRON_SECRET}}"
			}
		}
	}
	if ref == "" {
		fmt.Println("  no CRON_SECRET found (shared, or on this folder's service): the calls go without Authorization")
		return nil
	}
	fmt.Printf("  sends Authorization: Bearer %s\n", ref)
	return c.do("PATCH", "/v1/services/"+svc.ID+"/env", map[string]*string{"CRON_SECRET": &ref}, nil)
}

// httpCronImage is a small image with curl, pinned: what an HTTP cron job runs.
const httpCronImage = "curlimages/curl:8.17.0@sha256:935d9100e9ba842cdb060de42472c7ca90cfe9a7c96e4dacb55e79e560b3ff40"

// httpCronCommand calls $CRON_URL, with the secret when there is one, as Vercel's cron jobs do. A
// status other than 2xx/3xx fails the run (a "failed cron run" event).
const httpCronCommand = `set -- -fsS -o /dev/null -w 'HTTP %{http_code} in %{time_total}s\n' --max-time 3500
if [ -n "${CRON_SECRET:-}" ]; then set -- "$@" -H "Authorization: Bearer $CRON_SECRET"; fi
exec curl "$@" "$CRON_URL"`

// setupHTTPCron makes a cron service call a URL: the smallest size, CRON_URL, the curl image.
func setupHTTPCron(c *client, svc service, url string) error {
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "${{") {
		return fmt.Errorf("--http takes a URL (https://… or ${{web.URL}}/api/cron/…), not %q", url)
	}
	if err := c.do("PATCH", "/v1/services/"+svc.ID, map[string]any{"startCommand": httpCronCommand, "cpu": 0.1, "memoryMb": 128}, nil); err != nil {
		return err
	}
	if err := c.do("PATCH", "/v1/services/"+svc.ID+"/env", map[string]*string{"CRON_URL": &url}, nil); err != nil {
		return err
	}
	var d deployment
	return c.do("POST", "/v1/services/"+svc.ID+"/deployments", map[string]string{"image": httpCronImage}, &d)
}

func up(args []string) error {
	fs := flag.NewFlagSet("up", flag.ExitOnError)
	detach := fs.Bool("detach", false, "do not wait for the deployment")
	image := fs.String("image", "", "deploy this ready-made image instead of the folder (e.g. n8nio/n8n:latest)")
	dryRun := fs.Bool("dry-run", false, "list the files that would be sent, send nothing (with -f: show the compose plan, make nothing)")
	file := fs.String("f", "", "deploy this Docker Compose file's services and databases (compose.yaml), not the folder")
	project := fs.String("project", "", "with -f: the project (default: this folder's)")
	yes := fs.Bool("yes", false, "with -f: deploy without asking (agents, CI)")
	fs.Parse(reorder(fs, args))
	if *file != "" {
		c, p, err := composeProject(*project)
		if err != nil {
			return err
		}
		var ask func(string) bool
		if isTerminal() {
			ask = askYesNo
		}
		return composeUp(os.Stdout, c, p, *file, *dryRun, *yes, ask)
	}
	if *project != "" || *yes {
		return errors.New("--project and --yes go with -f FILE (a compose file); shipo up deploys this folder's linked service")
	}
	if *image == "" {
		if f := composeHint("."); f != "" {
			fmt.Printf("  no Dockerfile or app here, but a %s: to deploy its services, shipo up -f %s --dry-run, then shipo up -f %s\n", f, f, f)
		}
	}
	if *dryRun {
		p, err := pack(".")
		if err != nil {
			return err
		}
		names, err := packedNames(p.archive)
		if err != nil {
			return err
		}
		for _, n := range names {
			fmt.Println(n)
		}
		for _, k := range p.keys {
			fmt.Println("(left out, holds a private key)", k)
		}
		fmt.Printf("%d files, %s: nothing sent\n", p.files, humanBytes(len(p.archive)))
		return nil
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	if *image != "" {
		var d deployment
		if err := c.do("POST", "/v1/services/"+l.ServiceID+"/deployments", map[string]string{"image": *image}, &d); err != nil {
			return err
		}
		fmt.Printf("→ deployment %s of %s\n", d.ID, *image)
		if *detach {
			return nil
		}
		return waitDeployment(c, l, d.ID)
	}
	fmt.Print("→ packing… ")
	dockerfile := tomlDockerfile(".")
	var svc service
	if c.do("GET", "/v1/services/"+l.ServiceID, nil, &svc) == nil && svc.Dockerfile != nil && *svc.Dockerfile != "" {
		dockerfile = *svc.Dockerfile // the service's own setting wins over shipo.toml, as in the build
	}
	p, err := packFor(".", dockerfile)
	if err != nil {
		return err
	}
	archive := p.archive
	fmt.Printf("%d files, %s (shipo up --dry-run lists them)\n", p.files, humanBytes(len(archive)))
	for _, k := range p.keys {
		fmt.Printf("  left out %s: it holds a private key (give it as a variable: shipo env set)\n", k)
	}

	var d deployment
	if err := c.doRaw("POST", "/v1/services/"+l.ServiceID+"/deployments", "application/gzip", archive, &d); err != nil {
		return asMissing(err)
	}
	fmt.Printf("→ deployment %s\n", d.ID)
	if *detach {
		return nil
	}
	fmt.Println("→ building")
	followBuild(c, d.ID)
	return waitDeployment(c, l, d.ID)
}

// followBuild prints a build's logs as they come; a cut connection is taken up again where it
// stopped, as long as the build runs (the build itself never depends on it).
func followBuild(c *client, id string) {
	seen := 0
	for try := 0; ; try++ {
		n, err := c.streamFrom("/v1/deployments/"+id+"/logs?follow=1", buildPrefix, seen, buildLine(stdoutColor()))
		seen = max(seen, n)
		if err == nil {
			return
		}
		var d deployment
		if try >= 20 || c.do("GET", "/v1/deployments/"+id, nil, &d) != nil || (d.Status != "queued" && d.Status != "building") {
			fmt.Fprintln(os.Stderr, "  (build logs interrupted:", err, "; read them again: shipo logs --build", id+")")
			return
		}
		time.Sleep(2 * time.Second)
	}
}

// waitDeployment polls until the deployment is live or failed, then shows the outcome.
func waitDeployment(c *client, l link, id string) error {
	fmt.Print("→ rolling out ")
	deadline := time.Now().Add(45 * time.Minute) // a big build may take a while
	for time.Now().Before(deadline) {
		var d deployment
		if err := c.do("GET", "/v1/deployments/"+id, nil, &d); err != nil {
			return err
		}
		switch d.Status {
		case "live":
			var svc service
			if err := c.do("GET", "/v1/services/"+l.ServiceID, nil, &svc); err != nil {
				return err
			}
			fmt.Printf("\n✓ live: %s\n", svc.where())
			return nil
		case "failed", "superseded":
			fmt.Println()
			reason := ""
			if d.Error != nil {
				reason = *d.Error
			}
			if msg, ok := strings.CutPrefix(reason, missingVariablesCode+": "); ok {
				// The message names the variables and how to set them: no logs to read.
				return fmt.Errorf("deployment %s %s: %s", id, d.Status, msg)
			}
			return fmt.Errorf("deployment %s %s: %s\n  the previous version is still serving; logs: shipo logs", id, d.Status, reason)
		}
		fmt.Print(".")
		time.Sleep(2 * time.Second)
	}
	return errors.New("still not live after 45 minutes: see shipo status")
}

func status() error {
	c, l, err := linked()
	if err != nil {
		return err
	}
	var svc service
	if err := c.do("GET", "/v1/services/"+l.ServiceID, nil, &svc); err != nil {
		return err
	}
	var ds []deployment
	if err := c.do("GET", "/v1/services/"+l.ServiceID+"/deployments", nil, &ds); err != nil {
		return err
	}
	if svc.Kind == "cron" {
		fmt.Printf("%s/%s  %s\n", l.Project, svc.Slug, svc.where())
	} else {
		fmt.Printf("%s/%s  %s  (%s of %s)\n", l.Project, svc.Slug, svc.where(), svc.instances(), svc.size())
	}
	if svc.StartCommand != nil {
		fmt.Printf("start: %s\n", *svc.StartCommand)
	}
	if svc.PreDeploy != nil {
		fmt.Printf("pre-deploy: %s\n", *svc.PreDeploy)
	}
	if svc.HealthcheckPath != nil {
		fmt.Printf("health check: %s\n", *svc.HealthcheckPath)
	}
	if svc.SleepAfter != nil {
		fmt.Println(svc.sleep())
	}
	if svc.Kind == "cron" {
		fmt.Println(svc.timeout())
	}
	if svc.ScratchGB != nil {
		fmt.Println(svc.scratch())
	}
	if svc.GitRepo != nil {
		dir := ""
		if svc.RootDir != "" {
			dir = " (folder " + svc.RootDir + ")"
		}
		fmt.Printf("git: github.com/%s, branch %s%s: each push deploys\n", *svc.GitRepo, deref(svc.GitBranch), dir)
	}
	printMissing(svc.MissingVariables)
	if svc.SizeWarning != "" {
		fmt.Println("⚠ " + svc.SizeWarning)
	}
	if svc.Kind == "cron" {
		printCronRuns(os.Stdout, c, l.ServiceID, svc)
	}
	fmt.Println()
	if len(ds) == 0 {
		fmt.Println("no deployment yet: shipo up")
		return nil
	}
	for i, d := range ds {
		if i == 8 {
			break
		}
		marker := "  "
		if svc.CurrentDeploymentID != nil && *svc.CurrentDeploymentID == d.ID {
			marker = "▶ "
		}
		origin := d.Kind
		if d.CommitSHA != nil {
			origin = shortSHA(d.CommitSHA) + " " + truncate(deref(d.CommitMsg), 40)
		}
		line := fmt.Sprintf("%s%-18s %-10s %-8s %s", marker, d.ID, d.Status, ago(d.CreatedAt), origin)
		if d.Error != nil && d.Status == "failed" {
			line += "  " + truncate(*d.Error, 70)
		}
		fmt.Println(line)
	}
	return nil
}

func logs(args []string) error {
	fs := flag.NewFlagSet("logs", flag.ExitOnError)
	follow := fs.Bool("f", false, "follow")
	tail := fs.Int("tail", 100, "lines per instance (with --since: lines in all)")
	since := fs.String("since", "", "history: from this long ago (30m, 6h, 7d) or a time, instances gone since included")
	until := fs.String("until", "", "history: up to this long ago or this time")
	grep := fs.String("grep", "", "history: only lines containing this text")
	db := fs.String("db", "", "the logs of this database instead")
	build := fs.Bool("build", false, "a build's logs: the latest deployment's, or the one given (shipo logs --build DEPLOYMENT)")
	fs.Parse(reorder(fs, args))
	c, l, err := linked()
	if err != nil {
		return err
	}
	if *build {
		id := fs.Arg(0)
		if id == "" {
			var ds []deployment
			if err := c.do("GET", "/v1/services/"+l.ServiceID+"/deployments", nil, &ds); err != nil {
				return err
			}
			if len(ds) == 0 {
				return errors.New("no deployment yet")
			}
			id = ds[0].ID
		}
		fmt.Printf("build of %s:\n", id)
		if *follow {
			followBuild(c, id)
			return nil
		}
		return c.streamBuild("/v1/deployments/" + id + "/logs")
	}
	q := url.Values{"tail": {strconv.Itoa(*tail)}}
	if *follow {
		q.Set("follow", "1")
	}
	history := *since != "" || *until != "" || *grep != "" || *db != ""
	if history {
		if *since == "" {
			*since = "1h"
		}
		if *tail == 100 {
			q.Set("tail", "1000")
		}
		q.Set("since", *since)
		if *until != "" {
			q.Set("until", *until)
		}
		if *grep != "" {
			q.Set("grep", *grep)
		}
	}
	path := "/v1/services/" + l.ServiceID + "/logs"
	if *db != "" {
		d, err := findDatabase(c, l, *db)
		if err != nil {
			return err
		}
		path = "/v1/databases/" + d.ID + "/logs"
	}
	return c.stream(path+"?"+q.Encode(), "")
}

func envCmd(args []string) error {
	c, l, err := linked()
	if err != nil {
		return err
	}
	// --service NAME: another service of the project than the folder's.
	svcName, args, err := cutFlag(args, "service")
	if err != nil {
		return err
	}
	id := l.ServiceID
	if svcName != "" {
		if id, err = serviceID(c, l, svcName); err != nil {
			return err
		}
	}
	path := "/v1/services/" + id + "/env"
	// --shared: the project's shared variables, referenced by any service as ${{shared.KEY}}.
	shared := len(args) > 0 && args[0] == "--shared"
	if shared {
		if svcName != "" {
			return errors.New("--shared and --service: shared variables belong to the project")
		}
		path, args = "/v1/projects/"+l.Project+"/env", args[1:]
	}
	var env map[string]string
	switch {
	case len(args) == 0 || args[0] == "list":
		if !shared {
			var vars []envVar
			if err := c.do("GET", path+"?detail=true", nil, &vars); err != nil {
				return err
			}
			printEnvVars(os.Stdout, vars)
			return nil
		}
		if err := c.do("GET", path, nil, &env); err != nil {
			return err
		}
	case args[0] == "set" && len(args) > 1:
		return envSet(c, path, shared, args[1:])
	case args[0] == "import":
		return envImport(c, path, args[1:])
	case args[0] == "public" || args[0] == "private":
		return envVisibility(c, path, args[0] == "public", args[1:])
	case args[0] == "unset" && len(args) > 1:
		patch := map[string]*string{}
		for _, k := range args[1:] {
			patch[k] = nil
		}
		if !shared {
			var vars []envVar
			if err := c.do("PATCH", path+"?detail=true", patch, &vars); err != nil {
				return err
			}
			printEnvVars(os.Stdout, vars)
			fmt.Println("\napplied on the next deploy; to apply now: shipo redeploy")
			return nil
		}
		if err := c.do("PATCH", path, patch, &env); err != nil {
			return err
		}
		defer fmt.Println("\napplied on the next deploy; to apply now: shipo redeploy")
	default:
		return errors.New("usage: shipo env [--shared | --service NAME] [set KEY=VALUE… [--build-only|--runtime] [--from-file KEY=PATH]|unset KEY…|import FILE|-|public [--build] [--no-wait] KEY…|private KEY…]")
	}
	for _, k := range sortedKeys(env) {
		fmt.Printf("%s=%s\n", k, env[k])
	}
	return nil
}

func redeploy() error {
	c, l, err := linked()
	if err != nil {
		return err
	}
	var d deployment
	err = c.do("POST", "/v1/services/"+l.ServiceID+"/redeploy", nil, &d)
	if apiStatus(err) == 409 {
		// Nothing live yet (a first deployment failed, e.g. a variable was missing): a ready-made
		// image is deployed again, with the variables as they are now.
		var ds []deployment
		if c.do("GET", "/v1/services/"+l.ServiceID+"/deployments", nil, &ds) == nil && len(ds) > 0 && ds[0].Kind == "image" && ds[0].Image != nil {
			if err := c.do("POST", "/v1/services/"+l.ServiceID+"/deployments", map[string]string{"image": *ds[0].Image}, &d); err != nil {
				return err
			}
			fmt.Printf("→ deployment %s (%s again)\n", d.ID, *ds[0].Image)
			return waitDeployment(c, l, d.ID)
		}
	}
	if err != nil {
		return err
	}
	fmt.Printf("→ deployment %s (same image as %s)\n", d.ID, deref(d.SourceOf))
	return waitDeployment(c, l, d.ID)
}

func rollback(args []string) error {
	c, l, err := linked()
	if err != nil {
		return err
	}
	var body any
	if len(args) == 1 {
		body = map[string]string{"deploymentId": args[0]}
	}
	var d deployment
	if err := c.do("POST", "/v1/services/"+l.ServiceID+"/rollback", body, &d); err != nil {
		return err
	}
	fmt.Printf("→ rolling back to %s (deployment %s)\n", deref(d.SourceOf), d.ID)
	return waitDeployment(c, l, d.ID)
}

// scale sets a fixed number of instances (shipo scale 3) or a range the load decides in
// (shipo scale 1..5 [--cpu 70] [--rps 50]). It applies at once.
func scale(args []string) error {
	fs := flag.NewFlagSet("scale", flag.ExitOnError)
	cpu := fs.Int("cpu", 0, "autoscale: CPU target, percent of each instance (default 70)")
	rps := fs.Int("rps", 0, "autoscale: requests per second per instance (web)")
	fs.Parse(reorder(fs, args))
	if fs.NArg() != 1 {
		return errors.New("usage: shipo scale N | shipo scale MIN..MAX [--cpu 70] [--rps 50]")
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	var body any
	if lo, hi, ok := strings.Cut(fs.Arg(0), ".."); ok {
		mn, err1 := strconv.Atoi(lo)
		mx, err2 := strconv.Atoi(hi)
		if err1 != nil || err2 != nil {
			return fmt.Errorf("%q is not a range such as 1..5", fs.Arg(0))
		}
		a := map[string]any{"min": mn, "max": mx, "cpu": *cpu}
		if *rps > 0 {
			a["rps"] = *rps
		}
		body = map[string]any{"autoscale": a}
	} else {
		n, err := strconv.Atoi(fs.Arg(0))
		if err != nil {
			return fmt.Errorf("%q is not a number", fs.Arg(0))
		}
		body = map[string]int{"replicas": n}
	}
	var svc service
	if err := c.do("PATCH", "/v1/services/"+l.ServiceID, body, &svc); err != nil {
		return err
	}
	fmt.Printf("✓ %s\n", svc.instances())
	return nil
}

// watchPaths reads shipo set watch=a,b (commas or spaces; empty: none).
func watchPaths(v string) []string {
	out := []string{}
	for _, f := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' }) {
		out = append(out, f)
	}
	return out
}

func setCmd(args []string) error {
	if len(args) == 0 {
		return errors.New(`usage: shipo set start="CMD" | schedule="0 3 * * *"`)
	}
	body := map[string]string{}
	patch := map[string]any{}
	for _, kv := range args {
		k, v, ok := strings.Cut(kv, "=")
		switch {
		case !ok:
			return fmt.Errorf("%q is not KEY=VALUE", kv)
		case k == "start":
			body["startCommand"] = v
		case k == "schedule":
			body["schedule"] = v
		case k == "healthcheck":
			patch["healthcheckPath"] = v
		case k == "image-from" || k == "image_from":
			patch["imageFrom"] = v
		case k == "predeploy" || k == "pre_deploy":
			patch["preDeploy"] = v
		case k == "dockerfile":
			patch["dockerfile"] = v
		case k == "context" || k == "build-context" || k == "build_context":
			patch["buildContext"] = v
		case k == "watch":
			patch["watchPaths"] = watchPaths(v)
		case k == "port":
			n, err := strconv.Atoi(v)
			if err != nil {
				return fmt.Errorf("port is a number, e.g. port=5678")
			}
			patch["port"] = n
		case k == "cpu":
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return fmt.Errorf("cpu is a number of vCPU, e.g. cpu=0.5")
			}
			patch["cpu"] = f
		case k == "sleep":
			if v == "off" || v == "never" || v == "0" {
				patch["sleepAfter"] = 0
				break
			}
			d, err := time.ParseDuration(v)
			if err != nil || d < 5*time.Minute || d%time.Minute != 0 {
				return fmt.Errorf("sleep is a duration of at least 5m (e.g. sleep=30m, sleep=2h) or off")
			}
			patch["sleepAfter"] = int(d.Minutes())
		case k == "memory":
			mb, err := parseMemory(v)
			if err != nil {
				return err
			}
			patch["memoryMb"] = mb
		case k == "timeout":
			secs, err := parseTimeout(v)
			if err != nil {
				return err
			}
			patch["timeoutSeconds"] = secs
		case k == "scratch":
			gb, err := parseScratch(v)
			if err != nil {
				return err
			}
			patch["scratchGb"] = gb
		default:
			return fmt.Errorf("unknown setting %q: start, schedule, port, cpu, memory, healthcheck, predeploy, sleep, image-from, dockerfile, context, watch, timeout or scratch", k)
		}
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	for k, v := range body {
		patch[k] = v
	}
	var svc service
	if err := c.do("PATCH", "/v1/services/"+l.ServiceID, patch, &svc); err != nil {
		return err
	}
	fmt.Printf("✓ %s/%s  %s\n  size: %s per instance\n", l.Project, svc.Slug, svc.where(), svc.size())
	if svc.StartCommand != nil {
		fmt.Printf("  start: %s\n", *svc.StartCommand)
	} else {
		fmt.Println("  start: the image's own command")
	}
	if svc.Dockerfile != nil || svc.BuildContext != nil {
		fmt.Printf("  build: %s in %s\n", orDefault(svc.Dockerfile, "Dockerfile"), orDefault(svc.BuildContext, "the root"))
	}
	if _, set := patch["watchPaths"]; set || len(svc.WatchPaths) > 0 {
		if len(svc.WatchPaths) == 0 {
			fmt.Println("  watch: its own folder only")
		} else {
			fmt.Printf("  watch: its own folder and %s\n", strings.Join(svc.WatchPaths, ", "))
		}
	}
	_, setTimeout := patch["timeoutSeconds"]
	if svc.Kind == "cron" && (setTimeout || svc.TimeoutSeconds != nil) {
		fmt.Printf("  %s\n", svc.timeout())
	}
	if _, set := patch["scratchGb"]; set || svc.ScratchGB != nil {
		fmt.Printf("  %s\n", svc.scratch())
	}
	if svc.SizeWarning != "" {
		fmt.Printf("⚠ %s\n", svc.SizeWarning)
	}
	if _, only := patch["sleepAfter"]; only && len(patch) == 1 {
		fmt.Printf("  %s\n", svc.sleep())
		return nil
	}
	fmt.Println("applied on the next deploy; to apply now: shipo redeploy")
	return nil
}

func orDefault(s *string, def string) string {
	if s == nil || *s == "" {
		return def
	}
	return *s
}

func parseMemory(v string) (int, error) {
	u := strings.ToUpper(strings.TrimSpace(v))
	mult := 1
	switch {
	case strings.HasSuffix(u, "GB"), strings.HasSuffix(u, "G"):
		mult, u = 1024, strings.TrimRight(u, "GB")
	case strings.HasSuffix(u, "MB"), strings.HasSuffix(u, "M"):
		u = strings.TrimRight(u, "MB")
	}
	f, err := strconv.ParseFloat(u, 64)
	if err != nil || f <= 0 {
		return 0, fmt.Errorf("memory looks like 512MB or 1GB")
	}
	return int(f * float64(mult)), nil
}

// parseTimeout reads how long a cron run may last: a Go duration (8h, 90m, 1h30m) or a number of
// seconds; "" or 0 goes back to the default hour.
func parseTimeout(v string) (int, error) {
	v = strings.TrimSpace(v)
	if v == "" || v == "0" {
		return 0, nil
	}
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		return n, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 || d%time.Second != 0 {
		return 0, fmt.Errorf("timeout is a duration (timeout=8h, 90m) or a number of seconds: cron 1m to 12h, web or worker 1m to 30m; 0 for the default")
	}
	return int(d / time.Second), nil
}

// parseScratch reads the size of the scratch disk in GB: 20GB, 20G or 20; 0 removes it.
func parseScratch(v string) (int, error) {
	u := strings.ToUpper(strings.TrimSpace(v))
	u = strings.TrimSuffix(strings.TrimSuffix(u, "B"), "G")
	if u == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(u))
	if err != nil || n < 0 {
		return 0, fmt.Errorf("scratch is a size in GB: scratch=20GB (1 to 50), or 0 for none")
	}
	return n, nil
}

func usageCmd(args []string) error {
	fs := flag.NewFlagSet("usage", flag.ExitOnError)
	from := fs.String("from", "", "start date (default: the 1st of this month)")
	to := fs.String("to", "", "end date (default: now)")
	fs.Parse(args)
	c, l, err := linked()
	if err != nil {
		return err
	}
	q := "?from=" + *from + "&to=" + *to
	var out struct {
		From, To time.Time
		Items    []struct {
			Name                                     string
			Hours                                    int
			VCPUHours, MemoryGBHours, StorageGBHours float64
		}
	}
	if err := c.do("GET", "/v1/projects/"+l.Project+"/usage"+q, nil, &out); err != nil {
		return err
	}
	fmt.Printf("%s, %s → %s\n\n%-36s %6s %10s %12s %14s\n", l.Project, out.From.Format("2006-01-02"), out.To.Format("2006-01-02 15:04"),
		"", "hours", "vCPU·h", "RAM GB·h", "disk GB·h")
	for _, i := range out.Items {
		fmt.Printf("%-36s %6d %10.1f %12.1f %14.1f\n", truncate(i.Name, 36), i.Hours, i.VCPUHours, i.MemoryGBHours, i.StorageGBHours)
	}
	return nil
}
