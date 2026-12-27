package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"time"
)

type database struct {
	ID        string  `json:"id"`
	Slug      string  `json:"slug"`
	Engine    string  `json:"engine"`
	Instances int32   `json:"instances"`
	StorageGB int32   `json:"storageGb"`
	Status    string  `json:"status"`
	Message   *string `json:"message"`
	MemoryMB  int32   `json:"memoryMb"`
	Eviction  *string `json:"eviction"` // Redis: allkeys-lru for a cache; absent: noeviction
	Notice    string  `json:"notice"`   // PATCH: what the change does now
}

type dbLink struct {
	DatabaseID string `json:"databaseId"`
	Database   string `json:"database"`
	EnvVar     string `json:"envVar"`
	Status     string `json:"status"`
}

const dbUsage = `usage:
  shipo db add postgres [--name NAME] [--instances 1|2|3] [--storage GB] [--var DATABASE_URL]
  shipo db add mysql|redis [--name NAME] [--storage GB] [--var …]
                         MariaDB or Redis (Valkey): one instance on a disk copied on 2 servers
  shipo db add redis --cache
                         a Redis used as a cache: when full, its least recently used keys go
                         (without --cache, writes fail when full and nothing is lost)
  shipo db set NAME memory=2GB [eviction=allkeys-lru|noeviction]
                         its memory per instance (256 MB to 8 GB): Postgres' connections (a tenth
                         of the MB) and buffers follow, its replicas restart first, then the primary
                         after a switchover; MySQL and Redis restart on their disk (about 30 s);
                         Redis keeps 75 % of it for data
  shipo db info NAME     host, port, user, password and URL (for apps that want them apart)
  shipo db shell NAME    psql, mariadb or valkey-cli on the database, nothing to install
  shipo db connect NAME [PORT]   the database on a local port, for TablePlus, DBeaver, scripts…
                         create a database and give its URL to this service
  shipo db list          the project's databases and what this service receives
  shipo db link NAME [--var VAR]   give an existing database to this service
  shipo db unlink NAME
  shipo db rm NAME --yes delete a database and all its data (a last backup is kept 30 days)
  shipo db backups NAME  its backups, and for Postgres the window a restore can target
  shipo db backup NAME   take a full backup now
  shipo db restore NAME [--to 2026-12-01T10:30:00Z] [--name NEW]
                         Postgres: create a NEW database from NAME as it was at that time
  shipo db restore NAME [--backup BACKUP] [--name NEW]
                         MySQL, Redis: create a NEW database from one backup (default: the latest)
                         the original is never touched
  shipo db trash         deleted Postgres databases whose backups are still kept (30 days)
  shipo db restore --deleted NAME [--to TIME] [--name NEW]
                         a NEW database from a deleted one's backups (as it was when deleted, or at TIME)
  shipo db import NAME [--from web.DATABASE_URL]
                         copy the Postgres at that variable's URL into NAME, replacing its data
                         progress shown as it goes; hours for a big one: Ctrl-C stops following
                         only, the copy goes on (its source's firewall: allow shipo egress-ips)
  shipo db import NAME --status
                         follow a copy in progress (or see how the last one ended)
  shipo db add postgres --copy-from web.DATABASE_URL
                         a new database holding a copy of the old one, linked once the copy is done
  shipo db user list|add|credentials|rotate|rm …   Postgres accounts of their own (read-only or not),
                         given to a service as ${{DB.users.NAME.URL}}: shipo db user for details`

func dbCmd(args []string) error {
	if len(args) == 0 {
		return errors.New(dbUsage)
	}
	switch args[0] {
	case "add", "create":
		return dbAdd(args[1:])
	case "list", "ls":
		return dbList()
	case "link":
		return dbLinkCmd(args[1:])
	case "unlink":
		return dbUnlink(args[1:])
	case "rm", "delete":
		return dbRemove(args[1:])
	case "backups":
		return dbBackups(args[1:])
	case "info":
		return dbInfo(args[1:])
	case "shell", "psql":
		return dbShell(args[1:])
	case "connect":
		return dbConnect(args[1:])
	case "backup":
		return dbBackupNow(args[1:])
	case "restore":
		return dbRestore(args[1:])
	case "trash":
		return dbTrash(args[1:], os.Stdout)
	case "import":
		return dbImportCmd(args[1:])
	case "user", "users":
		return dbUserCmd(args[1:])
	case "set":
		return dbSet(args[1:], os.Stdout)
	}
	return errors.New(dbUsage)
}

func dbAdd(args []string) error {
	fs := flag.NewFlagSet("db add", flag.ExitOnError)
	name := fs.String("name", "", "database name (default: the engine)")
	instances := fs.Int("instances", 1, "1, or 2-3 for automatic failover")
	storage := fs.Int("storage", 1, "disk size in GB")
	envVar := fs.String("var", "", "variable that receives the connection string (default DATABASE_URL, REDIS_URL for redis)")
	copyFrom := fs.String("copy-from", "", "copy another Postgres into it first, from a service's variable (e.g. web.DATABASE_URL)")
	cache := fs.Bool("cache", false, "redis: a cache (its least recently used keys go when full)")
	fs.Parse(reorder(fs, args))
	engine := fs.Arg(0)
	if fs.NArg() != 1 || (engine != "postgres" && engine != "mysql" && engine != "redis") {
		return errors.New("usage: shipo db add postgres|mysql|redis [--name NAME] [--instances N] [--storage GB] [--var VAR] [--cache]")
	}
	if *cache && engine != "redis" {
		return errors.New("--cache is for redis only")
	}
	if *envVar == "" {
		*envVar = "DATABASE_URL"
		if engine == "redis" {
			*envVar = "REDIS_URL"
		}
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	var d database
	if err := c.do("POST", "/v1/projects/"+l.Project+"/databases",
		dbCreateBody(*name, engine, *instances, *storage, *cache), &d); err != nil {
		return err
	}
	fmt.Printf("→ creating %s (%s, %d instance%s, %d GB) ", d.Slug, engine, d.Instances, plural(d.Instances), d.StorageGB)
	// What to run by hand if this command stops before the end (a slow start, Ctrl-C during the copy).
	linkCmd := fmt.Sprintf("shipo db link %s --var %s", d.Slug, *envVar)
	resume := linkCmd
	if *copyFrom != "" {
		resume = fmt.Sprintf("shipo db import %s --from %s && %s", d.Slug, *copyFrom, linkCmd)
	}
	if err := waitDatabase(c, d.ID, resume); err != nil {
		return err
	}
	// The copy comes before the link: the app keeps its old database until the new one holds the data.
	if *copyFrom != "" {
		if err := dbImport(c, d.ID, d.Slug, *copyFrom, linkCmd); err != nil {
			var stopped exitStatus
			if errors.As(err, &stopped) {
				return err
			}
			return fmt.Errorf("%w\n  %s is created but not linked: the app still uses its old database. Again: %s", err, d.Slug, resume)
		}
	}
	return linkAndRedeploy(c, l, d.ID, d.Slug, *envVar)
}

// dbImportCmd: shipo db import NAME --from web.DATABASE_URL, or --status to follow one in progress.
func dbImportCmd(args []string) error {
	fs := flag.NewFlagSet("db import", flag.ExitOnError)
	from := fs.String("from", "", "the service's variable holding the source's postgres:// URL (default: this folder's service's DATABASE_URL)")
	status := fs.Bool("status", false, "only follow the copy in progress (or show how the last one ended), start nothing")
	fs.Parse(reorder(fs, args))
	if fs.NArg() != 1 {
		return errors.New("usage: shipo db import NAME [--from SERVICE.VAR]   (copies that Postgres into NAME, replacing its data)\n       shipo db import NAME --status          (follows a copy in progress)")
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	d, err := findDatabase(c, l, fs.Arg(0))
	if err != nil {
		return err
	}
	if *status {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		return followImport(ctx, os.Stdout, c, d.ID, d.Slug, "", false)
	}
	if *from == "" {
		*from = l.Service + ".DATABASE_URL"
	}
	return dbImport(c, d.ID, d.Slug, *from, "")
}

// importStatus is GET /v1/databases/{id}/import.
type importStatus struct {
	Status     string          `json:"status"` // none, running, succeeded, failed
	Log        string          `json:"log"`
	Progress   *importProgress `json:"progress"`
	StartedAt  *time.Time      `json:"startedAt"`
	FinishedAt *time.Time      `json:"finishedAt"`
	Message    string          `json:"message"` // the progress in words, or the error
}

type importProgress struct {
	Phase       string `json:"phase"` // connecting, copying, finishing, done
	Tables      int    `json:"tables"`
	TablesTotal int    `json:"tablesTotal"`
	Table       string `json:"table"`
	Bytes       int64  `json:"bytes"`
	BytesTotal  int64  `json:"bytesTotal"`
}

// text: the server's message, or one made from the progress.
func (st importStatus) text() string {
	if st.Message != "" || st.Progress == nil {
		return st.Message
	}
	p := st.Progress
	var s string
	switch {
	case p.Phase == "connecting":
		return "connecting to the source"
	case p.Phase == "finishing":
		s = "all tables sent, building indexes and constraints"
	case p.Tables > 0:
		s = fmt.Sprintf("copying table %d/%d %s", p.Tables, p.TablesTotal, p.Table)
	default:
		s = p.Phase
	}
	if p.Bytes > 0 {
		s += fmt.Sprintf(" — %s of ~%s", humanBytes(int(p.Bytes)), humanBytes(int(p.BytesTotal)))
	}
	return s
}

// step: what changes from one table or phase to the next (and not with each byte written).
func (st importStatus) step() string {
	if p := st.Progress; p != nil {
		return fmt.Sprintf("%s %d %s", p.Phase, p.Tables, p.Table)
	}
	return st.Message
}

var (
	pollEvery     = 3 * time.Second  // between two looks at a database or an import
	bytesEvery    = 30 * time.Second // a line for bytes written alone, at most this often
	dbReadyLimit  = 30 * time.Minute // a big disk can take a while to be found a place
	pollFailLimit = 2 * time.Minute  // the API unreachable this long in a row: give up following
)

// dbImport copies the Postgres whose URL a service's variable holds into a Shipo database, and
// follows the copy to its end. The URL is read by Shipo: it never goes through this terminal.
// then: what to run once it is done, if this command is stopped before (Ctrl-C).
func dbImport(c *client, dbID, dbSlug, from, then string) error {
	fmt.Printf("→ copying %s into %s (its data is replaced; writes to the old one from now on are not copied)\n", from, dbSlug)
	if err := c.do("POST", "/v1/databases/"+dbID+"/import", map[string]string{"fromVariable": from}, nil); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return followImport(ctx, os.Stdout, c, dbID, dbSlug, then, true)
}

// followImport prints the copy's progress when it changes, then its log at the end. It may last
// hours: each look is a short request, and a few failed ones in a row are waited out. Ctrl-C (ctx
// done) stops following only: the copy goes on in the server. started: the copy was just asked for
// (a "none" then means it could not start).
func followImport(ctx context.Context, w io.Writer, c *client, dbID, dbSlug, then string, started bool) error {
	var lastText, lastStep string
	var lastPrint, failingSince time.Time
	for first := true; ; first = false {
		if !first || started {
			select {
			case <-ctx.Done():
				fmt.Fprintf(w, "\n  stopped following: the copy goes on in Shipo. Follow it again: shipo db import %s --status\n  (or its output: shipo logs --db %s)\n", dbSlug, dbSlug)
				if then != "" {
					fmt.Fprintf(w, "  once it is done: %s\n", then)
				}
				return exitStatus(130)
			case <-time.After(pollEvery):
			}
		}
		var st importStatus
		if err := c.do("GET", "/v1/databases/"+dbID+"/import", nil, &st); err != nil {
			if !retryable(err) {
				return err
			}
			if failingSince.IsZero() {
				failingSince = time.Now()
				fmt.Fprintf(w, "  (cannot reach Shipo: %v; trying again)\n", err)
			} else if time.Since(failingSince) > pollFailLimit {
				return fmt.Errorf("%w: the copy goes on in Shipo, follow it with shipo db import %s --status", err, dbSlug)
			}
			continue
		}
		failingSince = time.Time{}
		switch st.Status {
		case "succeeded":
			printLog(w, st.Log)
			took := ""
			if st.StartedAt != nil && st.FinishedAt != nil {
				took = " (in " + shortDuration(st.FinishedAt.Sub(*st.StartedAt).Round(time.Second)) + ")"
			}
			fmt.Fprintf(w, "✓ %s holds the copy%s\n", dbSlug, took)
			return nil
		case "failed":
			printLog(w, st.Log)
			if st.Message != "" {
				return errors.New(st.Message)
			}
			return errors.New("the copy failed: nothing was kept (it runs in one transaction)")
		case "none", "":
			if started {
				printLog(w, st.Log)
				return errors.New("the copy failed: nothing was kept (it runs in one transaction)")
			}
			return fmt.Errorf("no copy into %s yet: shipo db import %s --from SERVICE.VAR", dbSlug, dbSlug)
		}
		text := st.text()
		if text == "" || text == lastText {
			continue
		}
		if step := st.step(); step != lastStep || time.Since(lastPrint) >= bytesEvery {
			fmt.Fprintf(w, "  %s\n", text)
			lastText, lastStep, lastPrint = text, step, time.Now()
		}
	}
}

func printLog(w io.Writer, log string) {
	if log = strings.TrimSpace(log); log == "" {
		return
	}
	for _, line := range strings.Split(log, "\n") {
		fmt.Fprintln(w, "  │ "+line)
	}
}

// retryable: an error worth trying again (the network, the API restarting), not a refusal.
func retryable(err error) bool {
	var he httpError
	if errors.As(err, &he) {
		return he.status >= 500 || he.status == 429
	}
	return true
}

// waitDatabase waits until a new database is ready, printing why it waits when the server says
// (no room on a disk, no server free). resume: what to run by hand once it is, if it takes too long.
func waitDatabase(c *client, id, resume string) error {
	return waitDatabaseTo(os.Stdout, c, id, resume)
}

func waitDatabaseTo(w io.Writer, c *client, id, resume string) error {
	start := time.Now()
	var last string
	var failingSince time.Time
	for {
		var d database
		if err := c.do("GET", "/v1/databases/"+id, nil, &d); err != nil {
			if !retryable(err) {
				fmt.Fprintln(w)
				return err
			}
			if failingSince.IsZero() {
				failingSince = time.Now()
			} else if time.Since(failingSince) > pollFailLimit {
				fmt.Fprintln(w)
				return err
			}
		} else {
			failingSince = time.Time{}
			if d.Status == "ready" {
				fmt.Fprintln(w, "\n✓ database ready")
				return nil
			}
			if d.Message != nil && *d.Message != "" && *d.Message != last {
				last = *d.Message
				fmt.Fprintf(w, "\n  %s ", last)
			}
		}
		if time.Since(start) >= dbReadyLimit {
			fmt.Fprintln(w)
			why := ""
			if last != "" {
				why = " (" + last + ")"
			}
			msg := fmt.Sprintf("the database is still not ready after %s%s; it keeps starting on its own: shipo db list shows it", shortDuration(dbReadyLimit), why)
			if resume != "" {
				msg += "\n  once it is ready: " + resume
			}
			return errors.New(msg)
		}
		fmt.Fprint(w, ".")
		time.Sleep(pollEvery)
	}
}

// linkAndRedeploy links the database to the linked service and, if something is live, redeploys it.
func linkAndRedeploy(c *client, l link, dbID, dbSlug, envVar string) error {
	if err := c.do("PUT", "/v1/services/"+l.ServiceID+"/databases/"+dbID, map[string]string{"envVar": envVar}, nil); err != nil {
		return err
	}
	fmt.Printf("✓ %s receives %s as %s\n", l.Service, dbSlug, envVar)
	var svc service
	if err := c.do("GET", "/v1/services/"+l.ServiceID, nil, &svc); err != nil {
		return err
	}
	if svc.CurrentDeploymentID == nil {
		fmt.Println("  it applies on the first deploy: shipo up")
		return nil
	}
	return redeploy()
}

func dbList() error {
	c, l, err := linked()
	if err != nil {
		return err
	}
	var dbs []database
	if err := c.do("GET", "/v1/projects/"+l.Project+"/databases", nil, &dbs); err != nil {
		return err
	}
	var links []dbLink
	if err := c.do("GET", "/v1/services/"+l.ServiceID+"/databases", nil, &links); err != nil {
		return err
	}
	if len(dbs) == 0 {
		fmt.Println("no database yet: shipo db add postgres")
		return nil
	}
	for _, d := range dbs {
		line := fmt.Sprintf("%-16s %-9s %d instance%s  %2d GB  %s", d.Slug, d.Engine, d.Instances, plural(d.Instances), d.StorageGB, d.Status)
		if d.MemoryMB > 0 {
			line += "  " + memoryText(d.MemoryMB) + " memory"
		}
		if d.Eviction != nil && *d.Eviction == "allkeys-lru" {
			line += " (cache)"
		}
		if d.Message != nil && d.Status != "ready" {
			line += " (" + *d.Message + ")"
		}
		for _, k := range links {
			if k.DatabaseID == d.ID {
				line += "  → " + l.Service + " as " + k.EnvVar
			}
		}
		fmt.Println(line)
	}
	return nil
}

// dbCreateBody is POST /v1/projects/{p}/databases' body.
func dbCreateBody(name, engine string, instances, storage int, cache bool) map[string]any {
	body := map[string]any{"name": name, "engine": engine, "instances": instances, "storageGb": storage}
	if cache {
		body["cache"] = true
	}
	return body
}

// dbSet changes a database's size or Redis' eviction policy: shipo db set NAME memory=2GB.
func dbSet(args []string, w io.Writer) error {
	if len(args) < 2 {
		return errors.New("usage: shipo db set NAME memory=2GB [eviction=allkeys-lru|noeviction]")
	}
	patch, err := dbSetPatch(args[1:])
	if err != nil {
		return err
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	d, err := findDatabase(c, l, args[0])
	if err != nil {
		return err
	}
	var out database
	if err := c.do("PATCH", "/v1/databases/"+d.ID, patch, &out); err != nil {
		return err
	}
	fmt.Fprintf(w, "✓ %s: %s\n", d.Slug, out.Notice)
	return nil
}

// dbSetPatch reads shipo db set's KEY=VALUE pairs into PATCH /v1/databases/{id}'s body.
func dbSetPatch(pairs []string) (map[string]any, error) {
	patch := map[string]any{}
	for _, kv := range pairs {
		k, v, ok := strings.Cut(kv, "=")
		switch {
		case !ok:
			return nil, fmt.Errorf("%q is not KEY=VALUE (memory=2GB, eviction=allkeys-lru)", kv)
		case k == "memory":
			mb, err := parseMemory(v)
			if err != nil {
				return nil, err
			}
			if mb < 256 || mb > 8192 {
				return nil, errors.New("a database's memory is between 256MB and 8GB")
			}
			patch["memoryMb"] = mb
		case k == "eviction":
			if v != "allkeys-lru" && v != "noeviction" {
				return nil, errors.New("eviction is allkeys-lru (a cache) or noeviction (writes fail when full)")
			}
			patch["eviction"] = v
		default:
			return nil, fmt.Errorf("unknown setting %q: memory=, eviction=", k)
		}
	}
	return patch, nil
}

// memoryText: 512 MB, 1 GB, 1.5 GB.
func memoryText(mb int32) string {
	if mb >= 1024 {
		return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(mb)/1024), ".0") + " GB"
	}
	return fmt.Sprintf("%d MB", mb)
}

func findDatabase(c *client, l link, name string) (database, error) {
	var dbs []database
	if err := c.do("GET", "/v1/projects/"+l.Project+"/databases", nil, &dbs); err != nil {
		return database{}, err
	}
	for _, d := range dbs {
		if d.Slug == slugish(name) || d.ID == name {
			return d, nil
		}
	}
	return database{}, fmt.Errorf("no database %q in project %s", name, l.Project)
}

func dbLinkCmd(args []string) error {
	fs := flag.NewFlagSet("db link", flag.ExitOnError)
	envVar := fs.String("var", "DATABASE_URL", "variable that receives the connection string")
	fs.Parse(reorder(fs, args))
	if fs.NArg() != 1 {
		return errors.New("usage: shipo db link NAME [--var VAR]")
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	d, err := findDatabase(c, l, fs.Arg(0))
	if err != nil {
		return err
	}
	return linkAndRedeploy(c, l, d.ID, d.Slug, *envVar)
}

func dbUnlink(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: shipo db unlink NAME")
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	d, err := findDatabase(c, l, args[0])
	if err != nil {
		return err
	}
	if err := c.do("DELETE", "/v1/services/"+l.ServiceID+"/databases/"+d.ID, nil, nil); err != nil {
		return err
	}
	fmt.Printf("✓ %s no longer receives %s (on the next deploy; now: shipo redeploy)\n", l.Service, d.Slug)
	return nil
}

func dbRemove(args []string) error {
	fs := flag.NewFlagSet("db rm", flag.ExitOnError)
	yes := fs.Bool("yes", false, "confirm: all data is deleted")
	fs.Parse(reorder(fs, args))
	if fs.NArg() != 1 {
		return errors.New("usage: shipo db rm NAME --yes")
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	d, err := findDatabase(c, l, fs.Arg(0))
	if err != nil {
		return err
	}
	if !*yes {
		return fmt.Errorf("this deletes %s and all its data (a last backup is taken first and kept 30 days): run again with --yes", d.Slug)
	}
	if err := c.do("DELETE", "/v1/databases/"+d.ID, nil, nil); err != nil {
		return err
	}
	fmt.Printf("✓ %s is being deleted; services that used it lose the variable on their next deploy\n", d.Slug)
	return nil
}

type backupStatus struct {
	Enabled bool `json:"enabled"`
	// Method: "snapshot" for MySQL and Redis (disk backups, restored one by one); otherwise
	// Postgres's continuous archiving, restorable to any time in the window.
	Method  string `json:"method"`
	Backups []struct {
		Name      string     `json:"name"`
		Phase     string     `json:"phase"`
		StartedAt *time.Time `json:"startedAt"`
		StoppedAt *time.Time `json:"stoppedAt"`
		Error     string     `json:"error"`
		Kind      string     `json:"kind"` // snapshot only: daily or manual
		SizeBytes *int64     `json:"sizeBytes"`
		ExpiresAt *time.Time `json:"expiresAt"`
	} `json:"backups"`
	FirstRecoverabilityPoint *time.Time `json:"firstRecoverabilityPoint"`
	LastSuccessfulBackup     *time.Time `json:"lastSuccessfulBackup"`
}

func dbBackups(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: shipo db backups NAME")
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	d, err := findDatabase(c, l, args[0])
	if err != nil {
		return err
	}
	var st backupStatus
	if err := c.do("GET", "/v1/databases/"+d.ID+"/backups", nil, &st); err != nil {
		return err
	}
	printBackups(os.Stdout, d.Slug, st)
	return nil
}

func printBackups(w io.Writer, slug string, st backupStatus) {
	if !st.Enabled {
		fmt.Fprintln(w, "backups are not configured on this platform")
		return
	}
	if st.Method == "snapshot" {
		printSnapshots(w, slug, st)
		return
	}
	if st.FirstRecoverabilityPoint != nil {
		fmt.Fprintf(w, "restorable from %s to now (continuous WAL archiving)\n\n", st.FirstRecoverabilityPoint.Local().Format("2006-01-02 15:04:05"))
	} else {
		fmt.Fprint(w, "no restore point yet: the first backup is still running\n\n")
	}
	for _, b := range st.Backups {
		when := "-"
		if b.StoppedAt != nil {
			when = b.StoppedAt.Local().Format("2006-01-02 15:04:05")
		} else if b.StartedAt != nil {
			when = "started " + b.StartedAt.Local().Format("15:04:05")
		}
		line := fmt.Sprintf("%-34s %-12s %s", b.Name, b.Phase, when)
		if b.Error != "" {
			line += "  " + truncate(b.Error, 80)
		}
		fmt.Fprintln(w, line)
	}
}

// printSnapshots lists the disk backups of a MySQL or Redis database: each one is restored whole,
// there is no point in time between them.
func printSnapshots(w io.Writer, slug string, st backupStatus) {
	if len(st.Backups) == 0 {
		fmt.Fprintf(w, "no backup yet: one is taken every day, or now with shipo db backup %s\n", slug)
		return
	}
	fmt.Fprintf(w, "disk backups, each restored whole: shipo db restore %s --backup BACKUP (default: the latest)\n\n", slug)
	for _, b := range st.Backups {
		taken, size, kept := "-", "", "kept until deleted"
		if b.StartedAt != nil {
			taken = b.StartedAt.Local().Format("2006-01-02 15:04")
		}
		if b.SizeBytes != nil {
			size = humanBytes(int(*b.SizeBytes))
		}
		if b.ExpiresAt != nil {
			kept = "kept until " + b.ExpiresAt.Local().Format("2006-01-02")
		}
		if b.Error != "" {
			kept = truncate(b.Error, 80)
		}
		fmt.Fprintf(w, "%-20s %-7s %-10s %s  %9s  %s\n", b.Name, b.Kind, b.Phase, taken, size, kept)
	}
}

func dbBackupNow(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: shipo db backup NAME")
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	d, err := findDatabase(c, l, args[0])
	if err != nil {
		return err
	}
	var out struct{ Backup string }
	if err := c.do("POST", "/v1/databases/"+d.ID+"/backups", nil, &out); err != nil {
		return err
	}
	fmt.Printf("✓ backup %s started: shipo db backups %s\n", out.Backup, d.Slug)
	return nil
}

func dbRestore(args []string) error {
	fs := flag.NewFlagSet("db restore", flag.ExitOnError)
	to := fs.String("to", "", "Postgres: point in time, RFC 3339 (default: as late as the backups reach)")
	backup := fs.String("backup", "", "MySQL, Redis: the backup to restore, from shipo db backups NAME (default: the latest)")
	name := fs.String("name", "", "name of the new database")
	deleted := fs.Bool("deleted", false, "NAME is a deleted Postgres database (shipo db trash lists them)")
	fs.Parse(reorder(fs, args))
	if fs.NArg() != 1 {
		return errors.New("usage: shipo db restore NAME [--to TIME | --backup BACKUP] [--name NEW]\n       shipo db restore --deleted NAME [--to TIME] [--name NEW]")
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	if *deleted {
		return dbRestoreDeleted(c, l, fs.Arg(0), *to, *backup, *name)
	}
	from, err := findDatabase(c, l, fs.Arg(0))
	if err != nil {
		return err
	}
	if err := checkRestoreFlags(from, *to, *backup); err != nil {
		return err
	}
	body := map[string]any{"name": *name}
	if *backup != "" {
		body["backup"] = *backup
	}
	if *to != "" {
		t, err := time.Parse(time.RFC3339, *to)
		if err != nil {
			return fmt.Errorf("--to must look like 2026-12-01T10:30:00Z or 2026-12-01T11:30:00+01:00")
		}
		body["targetTime"] = t
	}
	var d database
	if err := c.do("POST", "/v1/databases/"+from.ID+"/restore", body, &d); err != nil {
		return err
	}
	what := from.Slug
	if *backup != "" {
		what = "backup " + *backup + " of " + from.Slug
	}
	fmt.Printf("→ restoring %s into a new database %s ", what, d.Slug)
	if err := waitDatabase(c, d.ID, fmt.Sprintf("shipo db unlink %s && shipo db link %s", from.Slug, d.Slug)); err != nil {
		return err
	}
	fmt.Printf("  %s is untouched. To switch this service to the restored data:\n  shipo db unlink %s && shipo db link %s\n", from.Slug, from.Slug, d.Slug)
	return nil
}

// deletedDatabase is a deleted database whose backups are kept (GET …/databases/trash).
type deletedDatabase struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Slug         string    `json:"slug"`
	Engine       string    `json:"engine"`
	StorageGB    int32     `json:"storageGb"`
	DeletedAt    time.Time `json:"deletedAt"`
	RestoreUntil time.Time `json:"restoreUntil"`
}

// dbTrash lists the project's deleted databases that can still be restored.
func dbTrash(args []string, w io.Writer) error {
	if len(args) != 0 {
		return errors.New("usage: shipo db trash")
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	var ds []deletedDatabase
	if err := c.do("GET", "/v1/projects/"+url.PathEscape(l.Project)+"/databases/trash", nil, &ds); err != nil {
		return err
	}
	printDeletedDatabases(w, ds)
	return nil
}

func printDeletedDatabases(w io.Writer, ds []deletedDatabase) {
	if len(ds) == 0 {
		fmt.Fprintln(w, "no deleted database can be restored (their backups are kept 30 days, none once the project's trash is emptied)")
		return
	}
	for _, d := range ds {
		fmt.Fprintf(w, "%-20s %-9s %3d GB  deleted %s, restorable until %s\n", d.Slug, d.Engine, d.StorageGB,
			d.DeletedAt.Local().Format("Jan 2 15:04"), d.RestoreUntil.Local().Format("Jan 2 15:04"))
	}
	fmt.Fprintln(w, "\nshipo db restore --deleted NAME [--to TIME] [--name NEW]: a new database from its backups")
}

// dbRestoreDeleted makes a new database from a deleted one's backups (Postgres).
func dbRestoreDeleted(c *client, l link, ref, to, backup, name string) error {
	if backup != "" {
		return errors.New("a deleted database is restored to a point in time: use --to TIME (or nothing for its last moment)")
	}
	body := map[string]any{"name": name}
	if to != "" {
		t, err := time.Parse(time.RFC3339, to)
		if err != nil {
			return fmt.Errorf("--to must look like 2026-12-01T10:30:00Z or 2026-12-01T11:30:00+01:00")
		}
		body["targetTime"] = t
	}
	var d database
	if err := c.do("POST", "/v1/projects/"+url.PathEscape(l.Project)+"/databases/trash/"+url.PathEscape(ref)+"/restore", body, &d); err != nil {
		return err
	}
	fmt.Printf("→ restoring the deleted database %s into a new database %s ", ref, d.Slug)
	if err := waitDatabase(c, d.ID, "shipo db link "+d.Slug); err != nil {
		return err
	}
	fmt.Printf("  To give it to this service: shipo db link %s\n", d.Slug)
	return nil
}

// checkRestoreFlags refuses, before asking the API, what the engine cannot do: Postgres restores a
// point in time, MySQL and Redis one disk backup.
func checkRestoreFlags(d database, to, backup string) error {
	if d.Engine == "postgres" {
		if backup != "" {
			return fmt.Errorf("Postgres restores a point in time, not a backup: use --to TIME (or nothing for the latest), see shipo db backups %s", d.Slug)
		}
		return nil
	}
	if to != "" {
		return fmt.Errorf("MySQL and Redis restore a backup, not a point in time: use --backup, see shipo db backups %s", d.Slug)
	}
	return nil
}

func dbInfo(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: shipo db info NAME")
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	d, err := findDatabase(c, l, args[0])
	if err != nil {
		return err
	}
	var cr map[string]string
	if err := c.do("GET", "/v1/databases/"+d.ID+"/credentials", nil, &cr); err != nil {
		return err
	}
	fmt.Printf("%s (%s)\n  host      %s\n  port      %s\n  user      %s\n  password  %s\n  database  %s\n  url       %s\n  %s\n",
		d.Slug, d.Engine, cr["host"], cr["port"], cr["username"], cr["password"], cr["dbname"], cr["uri"], cr["note"])
	return nil
}
