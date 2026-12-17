package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"time"
)

// rehearsal is GET /v1/rehearsals/{id}: a migration run on a fresh anonymized copy of production.
type rehearsal struct {
	ID             string   `json:"id"`
	Status         string   `json:"status"`
	Done           bool     `json:"done"`
	Verdict        string   `json:"verdict"`
	Command        string   `json:"command"`
	CopySeconds    *float64 `json:"copySeconds"`
	CommandSeconds *float64 `json:"commandSeconds"`
	ExitCode       *int     `json:"exitCode"`
	Changes        []string `json:"changes"`
	Risks          []struct {
		Kind string `json:"kind"`
		Text string `json:"text"`
	} `json:"risks"`
	Logs string `json:"logs"`
	Next string `json:"next"`
}

// rehearseBody turns the command line into the request (only what was given).
func rehearseBody(service, command, deployment, image string, timeout int) (map[string]any, error) {
	if deployment != "" && image != "" {
		return nil, errors.New("give --deployment or --image, not both")
	}
	if timeout < 0 || timeout > 120 {
		return nil, errors.New("--timeout is 1 to 120 minutes")
	}
	b := map[string]any{}
	for k, v := range map[string]string{"service": service, "command": command, "deployment": deployment, "image": image} {
		if v != "" {
			b[k] = v
		}
	}
	if timeout > 0 {
		b["timeoutMinutes"] = timeout
	}
	return b, nil
}

// shipo rehearse [--command C] [--deployment D | --image I] [--timeout 30] [--no-wait]
func rehearseCmd(args []string) error {
	c, l, err := linked()
	if err != nil {
		return err
	}
	if len(args) > 0 && (args[0] == "show" || args[0] == "get") {
		if len(args) != 2 {
			return errors.New("usage: shipo rehearse show ID")
		}
		var r rehearsal
		if err := c.do("GET", "/v1/rehearsals/"+args[1], nil, &r); err != nil {
			return err
		}
		return printRehearsal(r)
	}
	fs := flag.NewFlagSet("rehearse", flag.ExitOnError)
	command := fs.String("command", "", "the migration (default: the service's pre_deploy)")
	deployment := fs.String("deployment", "", "run this build (e.g. a fork's or a preview's) instead of the live one")
	image := fs.String("image", "", "run this image instead of the live one")
	timeout := fs.Int("timeout", 0, "minutes the command may take (default 30, at most 120)")
	noWait := fs.Bool("no-wait", false, "start it and print its id (shipo rehearse show ID later)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	body, err := rehearseBody(l.Service, *command, *deployment, *image, *timeout)
	if err != nil {
		return err
	}
	var r rehearsal
	if err := c.do("POST", "/v1/projects/"+l.Project+"/rehearse", body, &r); err != nil {
		return err
	}
	fmt.Printf("→ rehearsal %s: a fresh anonymized copy of production, then %s\n", r.ID, orText(r.Command, "the pre_deploy command"))
	if *noWait {
		fmt.Println("  shipo rehearse show " + r.ID)
		return nil
	}
	last := ""
	for !r.Done {
		if r.Status != last {
			fmt.Println("  " + r.Status + "…")
			last = r.Status
		}
		time.Sleep(5 * time.Second)
		if err := c.do("GET", "/v1/rehearsals/"+r.ID, nil, &r); err != nil {
			return err
		}
	}
	return printRehearsal(r)
}

func orText(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// printRehearsal prints the verdict, the changes and the risks; an error when it did not pass.
func printRehearsal(r rehearsal) error {
	mark := "✓"
	if r.Status != "passed" {
		mark = "✗"
	}
	if !r.Done {
		mark = "…"
	}
	fmt.Printf("%s %s\n", mark, orText(r.Verdict, r.Status))
	for _, ch := range r.Changes {
		fmt.Println("  · " + ch)
	}
	for _, k := range r.Risks {
		fmt.Printf("  ! %s: %s\n", k.Kind, k.Text)
	}
	if r.Done && r.Status != "passed" && r.Logs != "" {
		fmt.Fprintln(os.Stderr, "--- last lines of the command ---")
		fmt.Fprintln(os.Stderr, r.Logs)
	}
	if r.Next != "" {
		fmt.Println("  next: " + r.Next)
	}
	if r.Done && r.Status != "passed" {
		return errors.New("the rehearsal did not pass: nothing on production was changed")
	}
	return nil
}
