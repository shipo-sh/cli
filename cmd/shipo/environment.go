package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"
)

type environment struct {
	ProjectID string `json:"projectId"`
	Name      string `json:"name"`
	Slug      string `json:"slug"`
	Deleting  bool   `json:"deleting"`
	Services  int    `json:"services"`
	Databases int    `json:"databases"`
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
			state := fmt.Sprintf("%d service%s, %d database%s", e.Services, plural(int32(e.Services)), e.Databases, plural(int32(e.Databases)))
			if e.Deleting {
				state = "being deleted"
			}
			fmt.Printf("%s%-14s %-24s %s\n", mark, e.Name, e.Slug, state)
		}
		return nil
	}
	switch args[0] {
	case "new", "add", "create":
		fs := flag.NewFlagSet("environment new", flag.ExitOnError)
		from := fs.String("from", "production", "the environment to copy")
		branch := fs.String("branch", "", "services following a repository follow this branch instead")
		name, rest := firstArg(args[1:])
		fs.Parse(rest)
		if name == "" {
			return errors.New("usage: shipo environment new NAME [--from ENV] [--branch BRANCH]")
		}
		var p project
		if err := c.do("POST", "/v1/projects/"+l.Project+"/environments",
			map[string]string{"name": name, "from": *from, "gitBranch": *branch}, &p); err != nil {
			return err
		}
		fmt.Printf("✓ environment %s (%s), copied from %s; its services are being deployed\n", name, p.Slug, *from)
		fmt.Printf("  shipo environment use %s   to work on it from this folder\n", name)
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
	return fmt.Errorf("unknown: shipo environment %s (list, new, use, rm)", strings.Join(args, " "))
}

// firstArg splits "NAME --flags…" so flags may follow the name.
func firstArg(args []string) (string, []string) {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		return args[0], args[1:]
	}
	return "", args
}
