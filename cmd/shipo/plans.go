package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// A plan ("plan before acting"): an agent proposes changes, Shipo says what they would do, a
// person approves the whole once, then it is applied in order.

type planChange struct {
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Body   json.RawMessage `json:"body,omitempty"`
}

type planChangeImpact struct {
	Index         int      `json:"index"`
	Method        string   `json:"method"`
	Path          string   `json:"path"`
	Does          string   `json:"does"`
	Kind          string   `json:"kind"`
	Redeploys     []string `json:"redeploys"`
	Downtime      string   `json:"downtime"`
	DowntimeWhy   string   `json:"downtimeWhy"`
	Destructive   bool     `json:"destructive"`
	Irreversible  bool     `json:"irreversible"`
	Recovery      string   `json:"recovery"`
	NeedsApproval bool     `json:"needsApproval"`
	Errors        []string `json:"errors"`
}

type planImpactView struct {
	Changes            []planChangeImpact `json:"changes"`
	ServicesRedeployed []string           `json:"servicesRedeployed"`
	DataAtRisk         []string           `json:"dataAtRisk"`
	Cost               struct {
		Text string `json:"text"`
	} `json:"cost"`
	Risk            string   `json:"risk"`
	RiskReasons     []string `json:"riskReasons"`
	ApprovalReasons []string `json:"approvalReasons"`
	Errors          []string `json:"errors"`
}

type changePlan struct {
	ID            string         `json:"id"`
	Actor         string         `json:"actor"`
	Summary       string         `json:"summary"`
	Changes       []planChange   `json:"changes"`
	Impact        planImpactView `json:"impact"`
	NeedsApproval bool           `json:"needsApproval"`
	Valid         bool           `json:"valid"`
	Status        string         `json:"status"`
	DecidedBy     *string        `json:"decidedBy"`
	AppliedBy     *string        `json:"appliedBy"`
	Error         *string        `json:"error"`
	CreatedAt     time.Time      `json:"createdAt"`
	ExpiresAt     time.Time      `json:"expiresAt"`
	URL           string         `json:"url"`
	Next          string         `json:"next"`
}

const plansUsage = `usage:
  shipo plans [--all] [--project P]          plans of this project (--all: every status, not only those waiting)
  shipo plans show ID                        what it changes, the risk, the downtime, the cost
  shipo plans propose --summary "why" --file changes.json   ([{"method","path","body"}…], - for stdin)
  shipo plans approve|refuse ID              a person decides (in your own terminal)
  shipo plans apply ID [--wait]              apply it; --wait: an agent waits for the approval first
  shipo keys require-plan NAME on|off        that agent key changes nothing except through plans`

func plansCmd(args []string, stdout io.Writer) error {
	sub := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "list", "ls":
		return plansList(args, stdout)
	case "show", "get":
		if len(args) != 1 {
			return errors.New("usage: shipo plans show ID")
		}
		c, err := newClient()
		if err != nil {
			return err
		}
		var pl changePlan
		if err := c.do("GET", "/v1/plans/"+args[0], nil, &pl); err != nil {
			return err
		}
		printPlan(stdout, pl)
		return nil
	case "propose", "new":
		return plansPropose(args, stdout)
	case "approve", "refuse":
		if len(args) != 1 {
			return fmt.Errorf("usage: shipo plans %s ID", sub)
		}
		// A person's decision: not from a script or an agent (which could approve its own plan
		// with the person's login).
		if sub == "approve" && (!isTerminal() || os.Getenv("SHIPO_TOKEN") != "") {
			return errors.New("approve in your own terminal or in the console: an approval cannot come from a script or an agent")
		}
		c, err := newClient()
		if err != nil {
			return err
		}
		var pl changePlan
		if err := c.do("POST", "/v1/plans/"+args[0]+"/"+sub, nil, &pl); err != nil {
			return err
		}
		if sub == "approve" {
			fmt.Fprintf(stdout, "✓ approved: %s\n  %s\n", pl.Summary, pl.Next)
		} else {
			fmt.Fprintf(stdout, "✓ refused: %s\n", pl.Summary)
		}
		return nil
	case "apply":
		return plansApply(args, stdout)
	}
	return errors.New(plansUsage)
}

func plansClient(project string) (*client, string, error) {
	if project != "" {
		c, err := newClient()
		return c, project, err
	}
	c, l, err := linked()
	if err != nil {
		return nil, "", errors.New("this folder is not linked: use --project P (or shipo init)")
	}
	return c, l.Project, nil
}

func plansList(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("plans", flag.ExitOnError)
	all := fs.Bool("all", false, "every status")
	project := fs.String("project", "", "the project (default: this folder's)")
	fs.Parse(args)
	c, p, err := plansClient(*project)
	if err != nil {
		return err
	}
	var pls []changePlan
	if err := c.do("GET", "/v1/projects/"+p+"/plans", nil, &pls); err != nil {
		return err
	}
	shown := 0
	for _, pl := range pls {
		if !*all && pl.Status != "proposed" && pl.Status != "approved" {
			continue
		}
		shown++
		fmt.Fprintf(stdout, "%s  %-9s %s  risk %-6s %d change(s)  %s: %s\n", pl.ID, pl.Status, pl.CreatedAt.Local().Format("Jan 02 15:04"),
			orDash(pl.Impact.Risk), len(pl.Changes), truncate(pl.Actor, 24), truncate(pl.Summary, 70))
	}
	if shown == 0 {
		if *all {
			fmt.Fprintln(stdout, "no plan in this project")
		} else {
			fmt.Fprintln(stdout, "no plan waiting (shipo plans --all for the others)")
		}
	}
	return nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func printPlan(w io.Writer, pl changePlan) {
	fmt.Fprintf(w, "Plan %s  %s, proposed by %s on %s\n", pl.ID, pl.Status, pl.Actor, pl.CreatedAt.Local().Format("Jan 02 15:04"))
	fmt.Fprintf(w, "  %s\n\n", pl.Summary)
	im := pl.Impact
	for _, c := range im.Changes {
		marks := []string{}
		if c.Destructive {
			marks = append(marks, "destructive")
		}
		if c.Irreversible {
			marks = append(marks, "irreversible")
		}
		if c.Downtime != "" && c.Downtime != "none" {
			d := "downtime " + c.Downtime
			if c.DowntimeWhy != "" {
				d += " (" + c.DowntimeWhy + ")"
			}
			marks = append(marks, d)
		}
		if c.NeedsApproval {
			marks = append(marks, "needs a person")
		}
		fmt.Fprintf(w, "  %d. %s\n     %s %s", c.Index, c.Does, c.Method, c.Path)
		if len(marks) > 0 {
			fmt.Fprintf(w, "  [%s]", strings.Join(marks, ", "))
		}
		fmt.Fprintln(w)
		if c.Recovery != "" {
			fmt.Fprintf(w, "     way back: %s\n", c.Recovery)
		}
		for _, e := range c.Errors {
			fmt.Fprintf(w, "     ✗ %s\n", e)
		}
	}
	fmt.Fprintln(w)
	if im.Risk != "" {
		fmt.Fprintf(w, "Risk: %s", im.Risk)
		if len(im.RiskReasons) > 0 {
			fmt.Fprintf(w, " (%s)", strings.Join(im.RiskReasons, "; "))
		}
		fmt.Fprintln(w)
	}
	if len(im.ServicesRedeployed) > 0 {
		fmt.Fprintf(w, "Redeployed: %s\n", strings.Join(im.ServicesRedeployed, ", "))
	}
	if len(im.DataAtRisk) > 0 {
		fmt.Fprintf(w, "Data at risk: %s\n", strings.Join(im.DataAtRisk, ", "))
	}
	if im.Cost.Text != "" {
		fmt.Fprintf(w, "Cost: %s\n", im.Cost.Text)
	}
	for _, e := range im.Errors {
		fmt.Fprintf(w, "✗ %s\n", e)
	}
	if pl.NeedsApproval && len(im.ApprovalReasons) > 0 {
		fmt.Fprintf(w, "A person approves it: %s\n", strings.Join(im.ApprovalReasons, "; "))
	}
	if pl.DecidedBy != nil {
		fmt.Fprintf(w, "Decided by %s\n", *pl.DecidedBy)
	}
	if pl.Error != nil && *pl.Error != "" {
		fmt.Fprintf(w, "✗ %s\n", *pl.Error)
	}
	switch {
	case pl.Status == "proposed" && pl.NeedsApproval && pl.Valid:
		fmt.Fprintf(w, "Next: a person approves it (shipo plans approve %s, or at %s), then shipo plans apply %s\n", pl.ID, pl.URL, pl.ID)
	case (pl.Status == "proposed" || pl.Status == "approved") && pl.Valid:
		fmt.Fprintf(w, "Next: shipo plans apply %s (before %s)\n", pl.ID, pl.ExpiresAt.Local().Format("Jan 02 15:04"))
	case pl.Next != "":
		fmt.Fprintf(w, "Next: %s\n", pl.Next)
	}
}

func plansPropose(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("plans propose", flag.ExitOnError)
	summary := fs.String("summary", "", "why these changes, in a sentence or two (shown to the person who approves)")
	file := fs.String("file", "", `the changes: a JSON array of {"method","path","body"} (- for stdin)`)
	fromDraft := fs.Bool("from-draft", false, "the project's draft as the changes")
	project := fs.String("project", "", "the project (default: this folder's)")
	fs.Parse(reorder(fs, args))
	if strings.TrimSpace(*summary) == "" || (*file == "") == !*fromDraft {
		return errors.New(`usage: shipo plans propose --summary "why" --file changes.json | --from-draft`)
	}
	c, p, err := plansClient(*project)
	if err != nil {
		return err
	}
	in := map[string]any{"summary": *summary}
	if *fromDraft {
		in["fromDraft"] = true
	} else {
		var data []byte
		if *file == "-" {
			data, err = io.ReadAll(os.Stdin)
		} else {
			data, err = os.ReadFile(*file)
		}
		if err != nil {
			return err
		}
		var changes []planChange
		if err := json.Unmarshal(data, &changes); err != nil {
			return fmt.Errorf(`%s: a JSON array of {"method","path","body"}: %w`, *file, err)
		}
		in["changes"] = changes
	}
	var pl changePlan
	if err := c.do("POST", "/v1/projects/"+p+"/plans", in, &pl); err != nil {
		return err
	}
	printPlan(stdout, pl)
	return nil
}

func plansApply(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("plans apply", flag.ExitOnError)
	wait := fs.Bool("wait", false, "wait (up to 24 h) for a person to approve it, then apply")
	id, rest := firstArg(args)
	fs.Parse(reorder(fs, rest))
	if id == "" {
		return errors.New("usage: shipo plans apply ID [--wait]")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if *wait {
		var pl changePlan
		deadline, told := time.Now().Add(24*time.Hour), false
		for {
			if err := c.do("GET", "/v1/plans/"+id+"?wait=60", nil, &pl); err != nil {
				return err
			}
			if pl.Status != "proposed" || !pl.NeedsApproval || !pl.Valid || os.Getenv("SHIPO_TOKEN") == "" {
				break
			}
			if !told {
				fmt.Fprintf(os.Stderr, "✋ waiting for a person to approve it: shipo plans approve %s or %s\n", id, pl.URL)
				told = true
			}
			if time.Now().After(deadline) {
				return errors.New("no decision after 24 hours")
			}
		}
		if pl.Status == "refused" {
			return fmt.Errorf("refused by %s", deref(pl.DecidedBy))
		}
	}
	var out struct {
		Applied    int      `json:"applied"`
		Redeployed []string `json:"redeployed"`
		Results    []struct {
			Index  int    `json:"index"`
			Method string `json:"method"`
			Path   string `json:"path"`
			Status int    `json:"status"`
		} `json:"results"`
	}
	if err := c.do("POST", "/v1/plans/"+id+"/apply", nil, &out); err != nil {
		if apiStatus(err) == 409 && strings.Contains(err.Error(), "approval") && !*wait {
			return fmt.Errorf("%w\n  (shipo plans apply %s --wait waits for it)", err, id)
		}
		return err
	}
	for _, r := range out.Results {
		fmt.Fprintf(stdout, "  %d. %s %s → %d\n", r.Index, r.Method, r.Path, r.Status)
	}
	fmt.Fprintf(stdout, "✓ applied: %d change(s)", out.Applied)
	if len(out.Redeployed) > 0 {
		fmt.Fprintf(stdout, ", redeploying %s", strings.Join(out.Redeployed, ", "))
	}
	fmt.Fprintln(stdout)
	return nil
}
