package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"
)

// forkAnswer is POST /v1/projects/{p}/fork's answer: a copy of production for one task.
type forkAnswer struct {
	Name     string `json:"name"`
	Project  string `json:"project"`
	Services []struct {
		Name     string `json:"name"`
		Slug     string `json:"slug"`
		Kind     string `json:"kind"`
		Address  string `json:"address"`
		Internal string `json:"internal"`
		Deploys  string `json:"deploys"`
	} `json:"services"`
	Databases []struct {
		Slug   string `json:"slug"`
		Engine string `json:"engine"`
		Data   string `json:"data"`
		Note   string `json:"note"`
	} `json:"databases"`
	Ends string   `json:"ends"`
	Next []string `json:"next"`
}

// forkBody turns the command line into the request (only what was given).
func forkBody(task string, pr int, repo, branch, data, expires string) (map[string]any, error) {
	b := map[string]any{}
	if task != "" {
		b["task"] = task
	}
	if pr < 0 {
		return nil, errors.New("--pr is a pull request number")
	}
	if pr > 0 {
		b["pr"] = pr
	}
	for k, v := range map[string]string{"repo": repo, "branch": branch, "expires": expires} {
		if v != "" {
			b[k] = v
		}
	}
	switch data {
	case "", "anonymized", "anonymised", "anon":
		b["data"] = "anonymized"
	case "empty", "none":
		b["data"] = "empty"
	case "full":
		b["data"] = "full"
	default:
		return nil, fmt.Errorf("--data is anonymized (the default), empty or full, not %q", data)
	}
	return b, nil
}

// shipo fork [TASK] [--pr N] [--repo O/R] [--branch B] [--data anonymized|empty] [--expires 7d] [--use]
func forkCmd(args []string) error {
	c, l, err := linked()
	if err != nil {
		return err
	}
	task, rest := firstArg(args)
	fs := flag.NewFlagSet("fork", flag.ExitOnError)
	pr := fs.Int("pr", 0, "the pull request the task is for: the copy ends when it is merged or closed")
	repo := fs.String("repo", "", "OWNER/REPO, when the project follows several repositories")
	branch := fs.String("branch", "", "the branch whose pushes deploy to the copy")
	data := fs.String("data", "anonymized", "anonymized (people's data replaced), empty, or full (people only)")
	expires := fs.String("expires", "", "how long it lives at most (default 7d)")
	use := fs.Bool("use", false, "link this folder to the copy: shipo up then deploys there")
	if err := fs.Parse(rest); err != nil {
		return err
	}
	if task == "" && fs.NArg() > 0 {
		task = fs.Arg(0)
	}
	body, err := forkBody(task, *pr, *repo, *branch, *data, *expires)
	if err != nil {
		return err
	}
	var out forkAnswer
	if err := c.do("POST", "/v1/projects/"+l.Project+"/fork", body, &out); err != nil {
		return err
	}
	fmt.Printf("✓ %s: a copy of production (project %s)\n", out.Name, out.Project)
	for _, s := range out.Services {
		where := s.Address
		if where == "" {
			where = s.Internal
		}
		fmt.Printf("  %-14s %s", s.Slug, where)
		if s.Deploys != "" {
			fmt.Printf("  (%s)", s.Deploys)
		}
		fmt.Println()
	}
	for _, d := range out.Databases {
		fmt.Printf("  db %-11s %s, %s", d.Slug, d.Engine, d.Data)
		if d.Note != "" {
			fmt.Printf(": %s", d.Note)
		}
		fmt.Println()
	}
	if out.Ends != "" {
		fmt.Println("  ends " + strings.TrimPrefix(out.Ends, "ends "))
	}
	if *use {
		if err := environmentCmd([]string{"use", out.Name}); err != nil {
			return err
		}
	} else {
		for _, n := range out.Next {
			fmt.Println("  next: " + n)
		}
	}
	return nil
}
