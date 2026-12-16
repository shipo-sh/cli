package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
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
  shipo db import NAME [--from web.DATABASE_URL]
                         copy the Postgres at that variable's URL into NAME, replacing its data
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
	case "import":
		return dbImportCmd(args[1:])
	case "user", "users":
		return dbUserCmd(args[1:])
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
	fs.Parse(reorder(fs, args))
	engine := fs.Arg(0)
	if fs.NArg() != 1 || (engine != "postgres" && engine != "mysql" && engine != "redis") {
		return errors.New("usage: shipo db add postgres|mysql|redis [--name NAME] [--instances N] [--storage GB] [--var VAR]")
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
		map[string]any{"name": *name, "engine": engine, "instances": *instances, "storageGb": *storage}, &d); err != nil {
		return err
	}
	fmt.Printf("→ creating %s (%s, %d instance%s, %d GB) ", d.Slug, engine, d.Instances, plural(d.Instances), d.StorageGB)
	if err := waitDatabase(c, d.ID); err != nil {
		return err
	}
	// The copy comes before the link: the app keeps its old database until the new one holds the data.
	if *copyFrom != "" {
		if err := dbImport(c, d.ID, d.Slug, *copyFrom); err != nil {
			return fmt.Errorf("%w\n  %s is created but not linked: the app still uses its old database. Again: shipo db import %s --from %s", err, d.Slug, d.Slug, *copyFrom)
		}
	}
	return linkAndRedeploy(c, l, d.ID, d.Slug, *envVar)
}

// dbImportCmd: shipo db import NAME --from web.DATABASE_URL
func dbImportCmd(args []string) error {
	fs := flag.NewFlagSet("db import", flag.ExitOnError)
	from := fs.String("from", "", "the service's variable holding the source's postgres:// URL (default: this folder's service's DATABASE_URL)")
	fs.Parse(reorder(fs, args))
	if fs.NArg() != 1 {
		return errors.New("usage: shipo db import NAME [--from SERVICE.VAR]   (copies that Postgres into NAME, replacing its data)")
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	if *from == "" {
		*from = l.Service + ".DATABASE_URL"
	}
	d, err := findDatabase(c, l, fs.Arg(0))
	if err != nil {
		return err
	}
	return dbImport(c, d.ID, d.Slug, *from)
}

// dbImport copies the Postgres whose URL a service's variable holds into a Shipo database, and
// waits for the end. The URL is read by Shipo: it never goes through this terminal.
func dbImport(c *client, dbID, dbSlug, from string) error {
	fmt.Printf("→ copying %s into %s (its data is replaced; writes to the old one from now on are not copied) ", from, dbSlug)
	if err := c.do("POST", "/v1/databases/"+dbID+"/import", map[string]string{"fromVariable": from}, nil); err != nil {
		fmt.Println()
		return err
	}
	for {
		time.Sleep(3 * time.Second)
		var st struct{ Status, Log string }
		if err := c.do("GET", "/v1/databases/"+dbID+"/import", nil, &st); err != nil {
			fmt.Println()
			return err
		}
		switch st.Status {
		case "succeeded":
			fmt.Println()
			for _, line := range strings.Split(strings.TrimSpace(st.Log), "\n") {
				fmt.Println("  │ " + line)
			}
			fmt.Printf("✓ %s holds the copy\n", dbSlug)
			return nil
		case "failed", "none":
			fmt.Println()
			for _, line := range strings.Split(strings.TrimSpace(st.Log), "\n") {
				fmt.Println("  │ " + line)
			}
			return errors.New("the copy failed: nothing was kept (it runs in one transaction)")
		}
		fmt.Print(".")
	}
}

func waitDatabase(c *client, id string) error {
	deadline := time.Now().Add(10 * time.Minute)
	for time.Now().Before(deadline) {
		var d database
		if err := c.do("GET", "/v1/databases/"+id, nil, &d); err != nil {
			return err
		}
		if d.Status == "ready" {
			fmt.Println("\n✓ database ready")
			return nil
		}
		fmt.Print(".")
		time.Sleep(3 * time.Second)
	}
	return errors.New("the database is still not ready after 10 minutes: see shipo db list")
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
	fs.Parse(reorder(fs, args))
	if fs.NArg() != 1 {
		return errors.New("usage: shipo db restore NAME [--to TIME | --backup BACKUP] [--name NEW]")
	}
	c, l, err := linked()
	if err != nil {
		return err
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
	if err := waitDatabase(c, d.ID); err != nil {
		return err
	}
	fmt.Printf("  %s is untouched. To switch this service to the restored data:\n  shipo db unlink %s && shipo db link %s\n", from.Slug, from.Slug, d.Slug)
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
