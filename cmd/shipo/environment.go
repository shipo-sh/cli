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

type environment struct {
	ProjectID string `json:"projectId"`
	Name      string `json:"name"`
	Slug      string `json:"slug"`
	Deleting  bool   `json:"deleting"`
	Services  int    `json:"services"`
	Databases int    `json:"databases"`
	// Data: what its databases started with: none (empty), anonymized or full (a copy).
	Data      string     `json:"data"`
	ExpiresAt *time.Time `json:"expiresAt"` // when it deletes itself
}

// state says what an environment holds, and when it goes away.
func (e environment) state(now time.Time) string {
	if e.Deleting {
		return "being deleted"
	}
	s := fmt.Sprintf("%d service%s, %d database%s", e.Services, plural(int32(e.Services)), e.Databases, plural(int32(e.Databases)))
	switch e.Data {
	case "anonymized":
		s += ", anonymized data"
	case "full":
		s += ", full copy of the data"
	}
	if e.ExpiresAt != nil {
		s += ", " + expiresText(*e.ExpiresAt, now)
	}
	return s
}

// expiresText: "deleted in 6d 23h (2026-12-23 10:00)".
func expiresText(t, now time.Time) string {
	d := t.Sub(now).Round(time.Minute)
	if d <= 0 {
		return "expired, being deleted"
	}
	var in string
	switch {
	case d >= 24*time.Hour:
		in = fmt.Sprintf("%dd %dh", int(d.Hours())/24, int(d.Hours())%24)
	case d >= time.Hour:
		in = fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		in = fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("deleted in %s (%s)", in, t.Local().Format("2006-01-02 15:04"))
}

func environmentCmd(args []string) error {
	c, l, err := linked()
	if err != nil {
		return err
	}
	current := l.Environment
	if current == "" {
		current = "production"
	}
	envs := func() ([]environment, error) {
		var out []environment
		return out, c.do("GET", "/v1/projects/"+l.Project+"/environments", nil, &out)
	}
	if len(args) == 0 || args[0] == "list" {
		list, err := envs()
		if err != nil {
			return err
		}
		for _, e := range list {
			mark := "  "
			if e.Name == current {
				mark = "→ "
			}
			fmt.Printf("%s%-14s %-24s %s\n", mark, e.Name, e.Slug, e.state(time.Now()))
		}
		return nil
	}
	switch args[0] {
	case "new", "add", "create":
		fs := flag.NewFlagSet("environment new", flag.ExitOnError)
		from := fs.String("from", "production", "the environment to copy")
		branch := fs.String("branch", "", "services following a repository follow this branch instead")
		data := fs.String("data", "", "none (empty databases, the default), anonymized (a copy, people's data replaced) or full (a raw copy)")
		expires := fs.String("expires", "", "it deletes itself after this long: 24h, 7d… (10m to 30d; default 7d with data, never without)")
		name, rest := firstArg(args[1:])
		fs.Parse(rest)
		if name == "" || fs.NArg() > 0 {
			return errors.New("usage: shipo environment new NAME [--from ENV] [--branch BRANCH] [--data none|anonymized|full] [--expires 7d]")
		}
		body, err := newEnvironmentBody(name, *from, *branch, *data, *expires)
		if err != nil {
			return err
		}
		var p struct {
			project
			Data      string     `json:"data"`
			ExpiresAt *time.Time `json:"expiresAt"`
		}
		if err := c.do("POST", "/v1/projects/"+l.Project+"/environments", body, &p); err != nil {
			return err
		}
		switch p.Data {
		case "anonymized":
			fmt.Printf("✓ environment %s (%s), copied from %s with its Postgres data anonymized; its services are being deployed\n", name, p.Slug, *from)
			fmt.Println("  what is replaced: shipo environment anonymization")
		case "full":
			fmt.Printf("✓ environment %s (%s), copied from %s with a full copy of its data; its services are being deployed\n", name, p.Slug, *from)
		default:
			fmt.Printf("✓ environment %s (%s), copied from %s; its services are being deployed\n", name, p.Slug, *from)
		}
		if p.ExpiresAt != nil {
			fmt.Printf("  %s\n", expiresText(*p.ExpiresAt, time.Now()))
		}
		fmt.Printf("  shipo environment use %s   to work on it from this folder\n", name)
		return nil
	case "anonymization", "anonymize":
		if len(args) != 1 {
			return errors.New("usage: shipo environment anonymization")
		}
		var a anonymization
		if err := c.do("GET", "/v1/projects/"+l.Project+"/anonymization", nil, &a); err != nil {
			return err
		}
		printAnonymization(os.Stdout, a)
		return nil
	case "use", "switch":
		if len(args) != 2 {
			return errors.New("usage: shipo environment use NAME")
		}
		list, err := envs()
		if err != nil {
			return err
		}
		for _, e := range list {
			if e.Name != args[1] {
				continue
			}
			var svcs []service
			if err := c.do("GET", "/v1/projects/"+e.Slug+"/services", nil, &svcs); err != nil {
				return err
			}
			for _, s := range svcs {
				if s.Slug == l.Service {
					l.Project, l.ServiceID, l.Environment = e.Slug, s.ID, e.Name
					if e.Name == "production" {
						l.Environment = ""
					}
					if err := saveLink(l); err != nil {
						return err
					}
					fmt.Printf("✓ this folder deploys to %s/%s (%s)\n", e.Slug, s.Slug, e.Name)
					return nil
				}
			}
			return fmt.Errorf("environment %s has no service %s", e.Name, l.Service)
		}
		return fmt.Errorf("no environment %s (shipo environment list)", args[1])
	case "rm", "delete":
		if len(args) != 3 || args[2] != "--yes" {
			return errors.New("usage: shipo environment rm NAME --yes (deletes its services, databases and volumes)")
		}
		if args[1] == current {
			return fmt.Errorf("this folder uses %s: shipo environment use production first", current)
		}
		if err := c.do("DELETE", "/v1/projects/"+l.Project+"/environments/"+args[1], nil, nil); err != nil {
			return err
		}
		fmt.Printf("✓ environment %s is being deleted with its services, databases and volumes\n", args[1])
		return nil
	}
	return fmt.Errorf("unknown: shipo environment %s (list, new, use, rm, anonymization)", strings.Join(args, " "))
}

// firstArg splits "NAME --flags…" so flags may follow the name.
func firstArg(args []string) (string, []string) {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		return args[0], args[1:]
	}
	return "", args
}

// newEnvironmentBody checks shipo environment new's options and gives the request's body.
func newEnvironmentBody(name, from, branch, data, expires string) (map[string]string, error) {
	body := map[string]string{"name": name, "from": from, "gitBranch": branch}
	switch data {
	case "", "none":
	case "anonymized", "anonymised", "anon":
		data = "anonymized"
	case "full":
	default:
		return nil, fmt.Errorf("--data is none, anonymized or full, not %q", data)
	}
	if data != "" {
		body["data"] = data
	}
	if expires != "" {
		body["expiresIn"] = expires
	}
	return body, nil
}

// anonymization is what an anonymized environment's copies change, read on production's databases.
type anonymization struct {
	Databases []struct {
		ID       string `json:"id"`
		Database string `json:"database"`
		Columns  []struct {
			Schema string `json:"schema"`
			Table  string `json:"table"`
			Column string `json:"column"`
			Type   string `json:"type"`
			Rule   string `json:"rule"`
			Source string `json:"source"`
			Note   string `json:"note"`
		} `json:"columns"`
		Error string `json:"error"`
	} `json:"databases"`
	RuleNames []string `json:"ruleNames"`
	Note      string   `json:"note"`
}

func printAnonymization(w io.Writer, a anonymization) {
	if len(a.Databases) == 0 {
		fmt.Fprintln(w, "no Postgres database in production: nothing to anonymize")
	}
	for i, d := range a.Databases {
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintln(w, d.Database)
		switch {
		case d.Error != "":
			fmt.Fprintf(w, "  ✗ %s\n", d.Error)
			continue
		case len(d.Columns) == 0:
			fmt.Fprintln(w, "  no column found to replace")
			continue
		}
		rows := [][]string{{"COLUMN", "TYPE", "RULE", "FROM"}}
		for _, c := range d.Columns {
			col := c.Table + "." + c.Column
			if c.Schema != "" && c.Schema != "public" {
				col = c.Schema + "." + col
			}
			rule := c.Rule
			if c.Note != "" {
				rule += " (" + c.Note + ")"
			}
			rows = append(rows, []string{col, c.Type, rule, c.Source})
		}
		printRows(w, rows)
	}
	if a.Note != "" {
		fmt.Fprintf(w, "\n%s\n", a.Note)
	}
	if len(a.RuleNames) > 0 {
		fmt.Fprintf(w, "rules: %s\n", strings.Join(a.RuleNames, ", "))
	}
}
