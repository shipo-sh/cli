package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
)

// shipo template list | shipo template deploy n8n [--project P] [--name N]
func templateCmd(args []string) error {
	if len(args) == 0 || args[0] == "list" || args[0] == "ls" {
		c, err := newClient()
		if err != nil {
			return err
		}
		var ts []struct {
			ID, Description string
			Service         struct{ Image string }
			Databases       []struct{ Engine string }
		}
		if err := c.do("GET", "/v1/templates", nil, &ts); err != nil {
			return err
		}
		for _, t := range ts {
			var dbs []string
			for _, d := range t.Databases {
				dbs = append(dbs, d.Engine)
			}
			extra := ""
			if len(dbs) > 0 {
				extra = " (+ " + strings.Join(dbs, ", ") + ")"
			}
			fmt.Printf("%-13s %s%s\n", t.ID, t.Description, extra)
		}
		fmt.Println("\nshipo template deploy <name> --project <project>")
		return nil
	}
	if args[0] != "deploy" || len(args) < 2 {
		return errors.New("usage: shipo template list | shipo template deploy NAME [--project P] [--name SERVICE]")
	}
	fs := flag.NewFlagSet("template deploy", flag.ExitOnError)
	project := fs.String("project", "", "the project (default: this folder's)")
	name := fs.String("name", "", "the service's name (default: the template's)")
	fs.Parse(reorder(fs, args[2:]))
	c, err := newClient()
	if err != nil {
		return err
	}
	if *project == "" {
		if _, l, err := linked(); err == nil {
			*project = l.Project
		}
	}
	if *project == "" {
		return errors.New("which project? --project NAME (shipo projects lists them)")
	}
	var out struct {
		URL        string
		FirstSteps string
		Private    bool
		AccessURL  string
		Deployment string
		Service    struct{ Slug string }
		Databases  map[string]string
	}
	if err := c.do("POST", "/v1/projects/"+*project+"/apps", map[string]string{"template": args[1], "name": *name}, &out); err != nil {
		return err
	}
	fmt.Printf("✓ %s/%s from the %s template", *project, out.Service.Slug, args[1])
	for _, d := range out.Databases {
		fmt.Printf(", database %s", d)
	}
	fmt.Printf("\n  %s (ready in a minute or two: the image and the database start)\n  next: %s\n", out.URL, out.FirstSteps)
	if out.Private {
		fmt.Printf("  it is private until you make it public: open it with shipo service open %s (from a folder linked to %s), set it up,\n  then shipo service public %s\n", out.Service.Slug, *project, out.Service.Slug)
		if out.AccessURL != "" && !stdoutTerminal() {
			fmt.Println(out.AccessURL) // for a script or an agent: the link opens the app for 24 h
		}
	}
	fmt.Fprintln(os.Stderr, "  follow it: shipo logs -f, in a folder linked to it (shipo init "+*project+" --service "+out.Service.Slug+")")
	return nil
}
