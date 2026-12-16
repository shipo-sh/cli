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

// dbUser is an extra Postgres account of a database: a role of its own (read-only or not) that a
// service receives as ${{db.users.NAME.URL}}, rotated and deleted on its own.
type dbUser struct {
	DatabaseID string     `json:"databaseId"`
	Name       string     `json:"name"`
	Readonly   bool       `json:"readonly"`
	Status     string     `json:"status"`
	Message    *string    `json:"message"`
	CreatedAt  time.Time  `json:"createdAt"`
	RotatedAt  *time.Time `json:"rotatedAt"`
	Reference  string     `json:"reference"`
}

const dbUserUsage = `usage:
  shipo db user list [DB]                    the database's extra accounts
  shipo db user add NAME [--readonly] [DB]   a Postgres account of its own (waits until ready; --detach not)
  shipo db user credentials NAME [DB]        its host, user, password and URL
  shipo db user rotate NAME [DB]             a new password (services get it on their next deploy)
  shipo db user rm NAME [DB] --yes           delete it (refused while a variable references it)
  DB: the project's Postgres when it has only one`

func dbUserCmd(args []string) error {
	if len(args) == 0 {
		return errors.New(dbUserUsage)
	}
	switch args[0] {
	case "list", "ls":
		return dbUserList(args[1:])
	case "add", "create":
		return dbUserAdd(args[1:])
	case "rm", "delete", "remove":
		return dbUserRemove(args[1:])
	case "rotate":
		return dbUserRotate(args[1:])
	case "credentials", "info":
		return dbUserCredentials(args[1:])
	}
	return errors.New(dbUserUsage)
}

// resolveDatabase finds the database a command names, or, when none is named, the project's only
// Postgres database.
func resolveDatabase(c *client, l link, name string) (database, error) {
	if name != "" {
		return findDatabase(c, l, name)
	}
	var dbs []database
	if err := c.do("GET", "/v1/projects/"+l.Project+"/databases", nil, &dbs); err != nil {
		return database{}, err
	}
	var pg []database
	for _, d := range dbs {
		if d.Engine == "postgres" && d.Status != "deleting" {
			pg = append(pg, d)
		}
	}
	switch len(pg) {
	case 1:
		return pg[0], nil
	case 0:
		return database{}, fmt.Errorf("project %s has no Postgres database: shipo db add postgres", l.Project)
	}
	names := make([]string, len(pg))
	for i, d := range pg {
		names[i] = d.Slug
	}
	return database{}, fmt.Errorf("project %s has several Postgres databases (%s): name one", l.Project, strings.Join(names, ", "))
}

// userArgs parses NAME [DB] and the flags of a db user subcommand.
func userArgs(fs *flag.FlagSet, args []string, usage string) (name, db string, err error) {
	fs.Parse(reorder(fs, args))
	if fs.NArg() < 1 || fs.NArg() > 2 {
		return "", "", errors.New(usage)
	}
	return fs.Arg(0), fs.Arg(1), nil
}

func dbUserList(args []string) error {
	if len(args) > 1 {
		return errors.New("usage: shipo db user list [DB]")
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	name := ""
	if len(args) == 1 {
		name = args[0]
	}
	d, err := resolveDatabase(c, l, name)
	if err != nil {
		return err
	}
	var us []dbUser
	if err := c.do("GET", "/v1/databases/"+d.ID+"/users", nil, &us); err != nil {
		return err
	}
	printDBUsers(os.Stdout, d.Slug, us)
	return nil
}

func printDBUsers(w io.Writer, slug string, us []dbUser) {
	if len(us) == 0 {
		fmt.Fprintf(w, "%s has no extra account: shipo db user add NAME [--readonly] %s\n", slug, slug)
		return
	}
	var rows [][]string
	for _, u := range us {
		access := "read-write"
		if u.Readonly {
			access = "read-only"
		}
		status := u.Status
		if u.Message != nil && *u.Message != "" {
			status += " (" + *u.Message + ")"
		}
		rows = append(rows, []string{u.Name, access, status, u.Reference})
	}
	printRows(w, rows)
}

func dbUserAdd(args []string) error {
	fs := flag.NewFlagSet("db user add", flag.ExitOnError)
	readonly := fs.Bool("readonly", false, "it can read every table, write none")
	detach := fs.Bool("detach", false, "do not wait until it is ready")
	name, db, err := userArgs(fs, args, "usage: shipo db user add NAME [--readonly] [--detach] [DB]")
	if err != nil {
		return err
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	d, err := resolveDatabase(c, l, db)
	if err != nil {
		return err
	}
	var u dbUser
	if err := c.do("POST", "/v1/databases/"+d.ID+"/users", map[string]any{"name": name, "readonly": *readonly}, &u); err != nil {
		return err
	}
	access := "read-write"
	if u.Readonly {
		access = "read-only"
	}
	if *detach {
		fmt.Printf("→ account %s (%s) on %s is being created: shipo db user list %s\n", u.Name, access, d.Slug, d.Slug)
	} else {
		fmt.Printf("→ creating account %s (%s) on %s ", u.Name, access, d.Slug)
		if u, err = waitDBUser(c, os.Stdout, d.ID, u.Name, 3*time.Second, 10*time.Minute); err != nil {
			return err
		}
	}
	printUserReference(os.Stdout, d.Slug, u)
	return nil
}

func printUserReference(w io.Writer, slug string, u dbUser) {
	ref := u.Reference
	if ref == "" {
		ref = "${{" + slug + ".users." + u.Name + ".URL}}"
	}
	fmt.Fprintf(w, "  reference: %s\n  give it to a service: shipo env set DATABASE_URL='%s'\n", ref, ref)
}

// waitDBUser polls the database's accounts until name is ready.
func waitDBUser(c *client, w io.Writer, dbID, name string, every, timeout time.Duration) (dbUser, error) {
	deadline := time.Now().Add(timeout)
	lastMsg := ""
	for {
		var us []dbUser
		if err := c.do("GET", "/v1/databases/"+dbID+"/users", nil, &us); err != nil {
			fmt.Fprintln(w)
			return dbUser{}, err
		}
		found := false
		for _, u := range us {
			if u.Name != name {
				continue
			}
			found = true
			if u.Status == "ready" {
				fmt.Fprintf(w, "\n✓ account %s ready\n", name)
				return u, nil
			}
			if u.Message != nil && *u.Message != lastMsg {
				lastMsg = *u.Message
				fmt.Fprintf(w, "\n  %s ", lastMsg)
			}
		}
		if !found {
			fmt.Fprintln(w)
			return dbUser{}, fmt.Errorf("account %s is gone", name)
		}
		if time.Now().After(deadline) {
			fmt.Fprintln(w)
			return dbUser{}, fmt.Errorf("account %s is still not ready after %s: see shipo db user list", name, timeout)
		}
		fmt.Fprint(w, ".")
		time.Sleep(every)
	}
}

func dbUserRemove(args []string) error {
	fs := flag.NewFlagSet("db user rm", flag.ExitOnError)
	yes := fs.Bool("yes", false, "confirm: services connecting with it lose access")
	name, db, err := userArgs(fs, args, "usage: shipo db user rm NAME [DB] --yes")
	if err != nil {
		return err
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	d, err := resolveDatabase(c, l, db)
	if err != nil {
		return err
	}
	if !*yes {
		asked, ok := confirm(fmt.Sprintf("Delete account %s of %s? Whatever connects with it loses access. [y/N] ", name, d.Slug))
		if !asked {
			return fmt.Errorf("this deletes account %s of %s (what connects with it loses access): run again with --yes", name, d.Slug)
		}
		if !ok {
			fmt.Println("nothing was deleted")
			return nil
		}
	}
	if err := c.do("DELETE", "/v1/databases/"+d.ID+"/users/"+name, nil, nil); err != nil {
		return err
	}
	fmt.Printf("✓ account %s of %s is being deleted\n", name, d.Slug)
	return nil
}

// confirm asks on the terminal; asked is false when there is none (an agent, CI).
var confirm = func(q string) (asked, yes bool) {
	if !isTerminal() {
		return false, false
	}
	return true, askYesNo(q)
}

func dbUserRotate(args []string) error {
	fs := flag.NewFlagSet("db user rotate", flag.ExitOnError)
	detach := fs.Bool("detach", false, "do not wait until the new password is in place")
	name, db, err := userArgs(fs, args, "usage: shipo db user rotate NAME [--detach] [DB]")
	if err != nil {
		return err
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	d, err := resolveDatabase(c, l, db)
	if err != nil {
		return err
	}
	if err := c.do("POST", "/v1/databases/"+d.ID+"/users/"+name+"/rotate", nil, nil); err != nil {
		return err
	}
	if *detach {
		fmt.Printf("→ account %s of %s gets a new password: shipo db user list %s\n", name, d.Slug, d.Slug)
	} else {
		fmt.Printf("→ new password for %s of %s ", name, d.Slug)
		if _, err := waitDBUser(c, os.Stdout, d.ID, name, 3*time.Second, 10*time.Minute); err != nil {
			return err
		}
	}
	fmt.Println("  services referencing it get the new one on their next deploy: shipo redeploy")
	return nil
}

func dbUserCredentials(args []string) error {
	fs := flag.NewFlagSet("db user credentials", flag.ExitOnError)
	name, db, err := userArgs(fs, args, "usage: shipo db user credentials NAME [DB]")
	if err != nil {
		return err
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	d, err := resolveDatabase(c, l, db)
	if err != nil {
		return err
	}
	var cr map[string]string
	if err := c.do("GET", "/v1/databases/"+d.ID+"/users/"+name+"/credentials", nil, &cr); err != nil {
		return err
	}
	fmt.Printf("%s on %s\n  host      %s\n  port      %s\n  user      %s\n  password  %s\n  database  %s\n  url       %s\n  %s\n",
		name, d.Slug, cr["host"], cr["port"], cr["username"], cr["password"], cr["dbname"], cr["uri"], cr["note"])
	return nil
}
