package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"time"
)

type incidentDep struct {
	ID            string    `json:"id"`
	Status        string    `json:"status"`
	CreatedAt     time.Time `json:"createdAt"`
	CommitSha     string    `json:"commitSha"`
	CommitMessage string    `json:"commitMessage"`
	Source        string    `json:"source"`
	By            string    `json:"by"`
	Why           string    `json:"why"`
}

type incidentReport struct {
	Status      string       `json:"status"`
	Signals     []string     `json:"signals"`
	Suspect     *incidentDep `json:"suspect"`
	LastGood    *incidentDep `json:"lastGood"`
	SuspectNote string       `json:"suspectNote"`
	Diff        struct {
		CompareURL string `json:"compareUrl"`
		Files      []struct {
			Path      string `json:"path"`
			Status    string `json:"status"`
			Additions int    `json:"additions"`
			Deletions int    `json:"deletions"`
		} `json:"files"`
		FilesTotal int    `json:"filesTotal"`
		Note       string `json:"note"`
	} `json:"diff"`
	Errors struct {
		Total  int `json:"total"`
		Groups []struct {
			Message  string   `json:"message"`
			Count    int      `json:"count"`
			LastSeen string   `json:"lastSeen"`
			Stack    []string `json:"stack"`
		} `json:"groups"`
		Note string `json:"note"`
	} `json:"errors"`
	Culprit struct {
		Frames []struct {
			File     string `json:"file"`
			Line     int    `json:"line"`
			Function string `json:"function"`
			Count    int    `json:"count"`
		} `json:"frames"`
		Note string `json:"note"`
	} `json:"culprit"`
	Next string `json:"next"`
}

// incidentCmd: shipo incident [--service NAME] [--since 1h] [--json], what is wrong with a service
// in one call: the version at fault, the diff, the errors grouped and the line of code in cause.
func incidentCmd(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("incident", flag.ExitOnError)
	svcName := fs.String("service", "", "the service (default: this folder's)")
	since := fs.String("since", "", "look back this long (30m, 6h; 24h at most; default: since the live version)")
	asJSON := fs.Bool("json", false, "the whole report, as JSON (for an agent)")
	fs.Parse(reorder(fs, args))
	if fs.NArg() != 0 {
		return errors.New("usage: shipo incident [--service NAME] [--since 1h] [--json]")
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	id := l.ServiceID
	if *svcName != "" {
		var svcs []service
		if err := c.do("GET", "/v1/projects/"+url.PathEscape(l.Project)+"/services", nil, &svcs); err != nil {
			return err
		}
		id = ""
		for _, s := range svcs {
			if s.Slug == *svcName || s.ID == *svcName {
				id = s.ID
			}
		}
		if id == "" {
			return fmt.Errorf("no service %q in %s", *svcName, l.Project)
		}
	}
	path := "/v1/services/" + id + "/incident"
	if *since != "" {
		path += "?since=" + url.QueryEscape(*since)
	}
	var raw json.RawMessage
	if err := c.do("GET", path, nil, &raw); err != nil {
		return err
	}
	if *asJSON {
		_, err := fmt.Fprintln(stdout, string(raw))
		return err
	}
	var r incidentReport
	if err := json.Unmarshal(raw, &r); err != nil {
		return err
	}
	printIncident(stdout, r)
	return nil
}

func printIncident(w io.Writer, r incidentReport) {
	fmt.Fprintf(w, "Status: %s\n", r.Status)
	for _, s := range r.Signals {
		fmt.Fprintf(w, "  · %s\n", s)
	}
	dep := func(label string, d *incidentDep) {
		if d == nil {
			return
		}
		what := d.ID
		if d.CommitSha != "" {
			what += " " + short(d.CommitSha)
		}
		if d.CommitMessage != "" {
			what += " " + truncate(d.CommitMessage, 60)
		}
		fmt.Fprintf(w, "%s %s, %s", label, what, d.CreatedAt.Local().Format("Jan 02 15:04"))
		if d.By != "" {
			fmt.Fprintf(w, " by %s", d.By)
		}
		fmt.Fprintln(w)
		if d.Why != "" {
			fmt.Fprintf(w, "  %s\n", d.Why)
		}
	}
	fmt.Fprintln(w)
	dep("Suspect:  ", r.Suspect)
	if r.Suspect == nil && r.SuspectNote != "" {
		fmt.Fprintf(w, "Suspect:   none (%s)\n", r.SuspectNote)
	}
	dep("Last good:", r.LastGood)
	if r.Diff.CompareURL != "" {
		fmt.Fprintf(w, "\nDiff: %s\n", r.Diff.CompareURL)
		for _, f := range r.Diff.Files {
			fmt.Fprintf(w, "  %-9s %s (+%d -%d)\n", f.Status, f.Path, f.Additions, f.Deletions)
		}
		if r.Diff.FilesTotal > len(r.Diff.Files) {
			fmt.Fprintf(w, "  … %d files in all\n", r.Diff.FilesTotal)
		}
	} else if r.Diff.Note != "" {
		fmt.Fprintf(w, "\nDiff: %s\n", r.Diff.Note)
	}
	fmt.Fprintf(w, "\nErrors: %d line(s)", r.Errors.Total)
	if r.Errors.Note != "" {
		fmt.Fprintf(w, " (%s)", r.Errors.Note)
	}
	fmt.Fprintln(w)
	for _, g := range r.Errors.Groups {
		fmt.Fprintf(w, "  %4d× %s\n", g.Count, truncate(g.Message, 140))
	}
	if len(r.Culprit.Frames) > 0 {
		fmt.Fprintln(w, "\nIn the code:")
		for _, f := range r.Culprit.Frames {
			fn := ""
			if f.Function != "" {
				fn = " in " + f.Function
			}
			fmt.Fprintf(w, "  %s:%d%s (%d×)\n", f.File, f.Line, fn, f.Count)
		}
	}
	if r.Next != "" {
		fmt.Fprintf(w, "\nNext: %s\n", wrap(r.Next, 100))
	}
}

func short(sha string) string { return sha[:min(len(sha), 7)] }
