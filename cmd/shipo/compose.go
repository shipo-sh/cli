package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// composeResult is the answer of POST /v1/projects/{project}/compose: the plan (dryRun) or what
// was made, in the same shape.
type composeResult struct {
	Project   string
	Databases []struct {
		Name, Slug, Engine, Image, ID string
	}
	Services []struct {
		Name, Slug, Image, Kind string
		Port                    int32
		Public, Private         bool
		Address, URL            string
		InternalURL             string `json:"internalUrl"`
		Deployment, ID          string
		Volumes                 []struct {
			Name      string
			MountPath string `json:"mountPath"`
			SizeGB    int32  `json:"sizeGb"`
		}
	}
	Volumes   []string
	Rewritten []struct {
		Service, Variable, From, To string
	}
	Notes, Warnings []string
	Next            string
}

// composeUp deploys a Docker Compose file into a project: a dry run first, the plan printed, then
// (unless dryRun) a confirmation and the real thing. ask is nil when nobody can answer (not a
// terminal): then --yes is needed.
func composeUp(w io.Writer, c *client, project, file string, dryRun, yes bool, ask func(string) bool) error {
	text, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	body := map[string]any{"compose": string(text), "dryRun": true}
	var plan composeResult
	if err := c.do("POST", "/v1/projects/"+project+"/compose", body, &plan); err != nil {
		return err
	}
	printComposePlan(w, plan)
	if dryRun {
		fmt.Fprintf(w, "\nnothing was made: shipo up -f %s deploys it\n", file)
		return nil
	}
	if !yes {
		if ask == nil {
			return errors.New("not a terminal, nobody to confirm: add --yes to deploy the plan above")
		}
		if !ask(fmt.Sprintf("\nDeploy this into %s? [y/N] ", plan.Project)) {
			fmt.Fprintln(w, "nothing was made")
			return nil
		}
	}
	body["dryRun"] = false
	var made composeResult
	if err := c.do("POST", "/v1/projects/"+project+"/compose", body, &made); err != nil {
		return err
	}
	printComposeMade(w, made)
	return nil
}

// askYesNo asks on the terminal; only y or yes says yes.
func askYesNo(q string) bool {
	fmt.Print(q)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	a := strings.ToLower(strings.TrimSpace(line))
	return a == "y" || a == "yes"
}

func printComposePlan(w io.Writer, p composeResult) {
	fmt.Fprintf(w, "Plan for project %s\n", p.Project)
	if len(p.Databases) > 0 {
		fmt.Fprintln(w, "\ndatabases (managed: Shipo's version, backups and credentials)")
		var rows [][]string
		for _, d := range p.Databases {
			rows = append(rows, []string{asSlug(d.Name, d.Slug), d.Engine, "instead of " + d.Image})
		}
		printRows(w, rows)
	}
	if len(p.Services) > 0 {
		fmt.Fprintln(w, "\nservices")
		var rows [][]string
		for _, s := range p.Services {
			where := "worker (no address)"
			if s.Kind == "web" {
				if s.Public {
					where = s.Address
				} else {
					where = fmt.Sprintf("private, http://%s:%d", s.Slug, s.Port)
				}
			}
			rows = append(rows, []string{asSlug(s.Name, s.Slug), where, s.Image})
		}
		printRows(w, rows)
	}
	var vols [][]string
	for _, s := range p.Services {
		for _, v := range s.Volumes {
			vols = append(vols, []string{v.Name, s.Slug + ":" + v.MountPath, fmt.Sprintf("%d GB", v.SizeGB)})
		}
	}
	if len(vols) > 0 {
		fmt.Fprintln(w, "\nvolumes")
		printRows(w, vols)
	}
	if len(p.Rewritten) > 0 {
		fmt.Fprintln(w, "\nvariables rewritten")
		var rows [][]string
		for _, r := range p.Rewritten {
			rows = append(rows, []string{r.Service, r.Variable, r.From + " → " + r.To})
		}
		printRows(w, rows)
	}
	if len(p.Notes) > 0 {
		fmt.Fprintln(w, "\nnotes")
		for _, n := range p.Notes {
			fmt.Fprintf(w, "  · %s\n", n)
		}
	}
	if len(p.Warnings) > 0 {
		fmt.Fprintf(w, "\nwarnings (read them before deploying)\n")
		for _, n := range p.Warnings {
			fmt.Fprintf(w, "  ⚠ %s\n", n)
		}
	}
}

func printComposeMade(w io.Writer, m composeResult) {
	fmt.Fprintf(w, "\n✓ deployed into %s\n", m.Project)
	var rows [][]string
	for _, s := range m.Services {
		where := "worker (no address)"
		if s.Kind == "web" {
			where = s.URL
			if s.Private {
				where = fmt.Sprintf("private, %s (shipo service open %s); inside: %s", s.URL, s.Slug, s.InternalURL)
			}
		}
		rows = append(rows, []string{s.Slug, where})
	}
	for _, d := range m.Databases {
		rows = append(rows, []string{d.Slug, d.Engine + " database"})
	}
	for _, v := range m.Volumes {
		rows = append(rows, []string{"", "volume " + v})
	}
	printRows(w, rows)
	for _, n := range m.Warnings {
		fmt.Fprintf(w, "  ⚠ %s\n", n)
	}
	if m.Next != "" {
		fmt.Fprintf(w, "  next: %s\n", m.Next)
	}
}

// asSlug is the compose name, with the Shipo name when it differs.
func asSlug(name, slug string) string {
	if slug == "" || slug == name {
		return name
	}
	return name + " (as " + slug + ")"
}

// printRows prints indented columns, each as wide as its widest cell (the last one free).
func printRows(w io.Writer, rows [][]string) {
	var width []int
	for _, r := range rows {
		for i, cell := range r[:len(r)-1] {
			if i >= len(width) {
				width = append(width, 0)
			}
			width[i] = max(width[i], len([]rune(cell)))
		}
	}
	for _, r := range rows {
		var b strings.Builder
		b.WriteString("  ")
		for i, cell := range r {
			if i < len(r)-1 {
				b.WriteString(cell + strings.Repeat(" ", width[i]-len([]rune(cell))+2))
			} else {
				b.WriteString(cell)
			}
		}
		fmt.Fprintln(w, strings.TrimRight(b.String(), " "))
	}
}

// composeProject is --project, else the linked folder's project.
func composeProject(flagProject string) (*client, string, error) {
	if flagProject != "" {
		c, err := newClient()
		return c, flagProject, err
	}
	c, l, err := linked()
	if err != nil {
		if _, statErr := os.Stat(".shipo.json"); statErr != nil {
			return nil, "", errors.New("this folder is not linked to a project: --project NAME (shipo projects lists them),\n  or create and link one: shipo init PROJECT")
		}
		return nil, "", err
	}
	if l.Project == "" {
		return nil, "", errors.New(".shipo.json names no project: --project NAME, or shipo init PROJECT")
	}
	return c, l.Project, nil
}

// composeFiles are the names Docker Compose looks for, in its order.
var composeFiles = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

// appMarkers are files that say the folder is an app the build recognises.
var appMarkers = []string{
	"Dockerfile", "package.json", "go.mod", "requirements.txt", "pyproject.toml", "Pipfile", "Gemfile",
	"composer.json", "pom.xml", "build.gradle", "build.gradle.kts", "Cargo.toml", "mix.exs", "deno.json",
	"index.html", "Procfile", "Containerfile",
}

// composeHint names the folder's compose file when nothing else here looks like an app.
func composeHint(dir string) string {
	for _, m := range appMarkers {
		if _, err := os.Stat(filepath.Join(dir, m)); err == nil {
			return ""
		}
	}
	for _, g := range []string{"*.csproj", "*.sln"} {
		if m, _ := filepath.Glob(filepath.Join(dir, g)); len(m) > 0 {
			return ""
		}
	}
	for _, f := range composeFiles {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			return f
		}
	}
	return ""
}
