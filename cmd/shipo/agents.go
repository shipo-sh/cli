package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type agentKey struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Agent       string     `json:"agent"`
	Project     *string    `json:"project"`
	BudgetCents *int64     `json:"budgetCents"`
	SpentCents  int64      `json:"spentCents"` // this month: what it added or enlarged, at the offer's rates
	ExpiresAt   *time.Time `json:"expiresAt"`
	RevokedAt   *time.Time `json:"revokedAt"`
	LastUsedAt  *time.Time `json:"lastUsedAt"`
	RequirePlan bool       `json:"requirePlan"`
}

type approval struct {
	ID        string     `json:"id"`
	Actor     string     `json:"actor"`
	Summary   string     `json:"summary"`
	Status    string     `json:"status"`
	DecidedBy *string    `json:"decidedBy"`
	Result    *string    `json:"result"`
	CreatedAt time.Time  `json:"createdAt"`
	DecidedAt *time.Time `json:"decidedAt"`
}

type entry struct {
	At         time.Time      `json:"at"`
	ActorKind  string         `json:"actorKind"`
	Actor      string         `json:"actor"`
	Action     string         `json:"action"`
	Target     *string        `json:"target"`
	Details    map[string]any `json:"details"`
	Outcome    string         `json:"outcome"`
	ApprovalID *string        `json:"approvalId"`
}

func keysCmd(args []string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	if len(args) == 0 || args[0] == "list" {
		var ks []agentKey
		if err := c.do("GET", "/v1/keys", nil, &ks); err != nil {
			return err
		}
		if len(ks) == 0 {
			fmt.Println("no agent key: shipo keys add laptop --agent claude-code --project PROJECT")
		}
		for _, k := range ks {
			scope := "every project"
			if k.Project != nil {
				scope = *k.Project
			}
			state := "never used"
			if k.LastUsedAt != nil {
				state = "used " + ago(*k.LastUsedAt)
			}
			switch {
			case k.RevokedAt != nil:
				state = "revoked"
			case k.ExpiresAt != nil && time.Now().After(*k.ExpiresAt):
				state = "expired"
			case k.ExpiresAt != nil:
				state += ", expires " + k.ExpiresAt.Local().Format("Jan 02")
			}
			budget := ""
			if k.BudgetCents != nil {
				budget = "  " + budgetText(k)
			}
			if k.RequirePlan {
				budget += "  plans only"
			}
			fmt.Printf("%s  %-14s %-12s %-16s%s  (%s)\n", k.ID, k.Name, k.Agent, scope, budget, state)
		}
		return nil
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("keys add", flag.ExitOnError)
		agent := fs.String("agent", "claude-code", "the agent: claude-code, cursor, codex…")
		project := fs.String("project", "", "limit the key to this project and its environments (or one environment)")
		budget := fs.Float64("budget", -1, "monthly budget in euros")
		days := fs.Int("days", 90, "valid for this many days (at most 365)")
		requirePlan := fs.Bool("require-plan", false, "the key changes nothing directly, only through plans a person approved")
		name, rest := firstArg(args[1:])
		fs.Parse(reorder(fs, rest))
		if name == "" {
			return errors.New("usage: shipo keys add NAME [--agent claude-code] [--project P] [--budget 50] [--days 90]")
		}
		if *project == "" {
			if _, l, err := linked(); err == nil {
				*project = l.Project
			}
		}
		in := map[string]any{"name": name, "agent": *agent, "expiresInDays": *days, "requirePlan": *requirePlan}
		if *project != "" {
			in["project"] = *project
		}
		if *budget >= 0 {
			in["budgetEur"] = *budget
		}
		var out struct {
			Key   agentKey `json:"key"`
			Token string   `json:"token"`
		}
		if err := c.do("POST", "/v1/keys", in, &out); err != nil {
			return err
		}
		scope := "every project"
		if out.Key.Project != nil {
			scope = "project " + *out.Key.Project
		}
		fmt.Printf("✓ key %s for %s, limited to %s, until %s\n", out.Key.Name, out.Key.Agent, scope, out.Key.ExpiresAt.Local().Format("Jan 02 2006"))
		fmt.Printf("  %s\n  shown once: give it to the agent as SHIPO_TOKEN. Deleting, domains and restores wait for your approval.\n", out.Token)
		return nil
	case "budget":
		if len(args) != 3 {
			return errors.New("usage: shipo keys budget NAME 20 (euros a month) | off")
		}
		b, err := budgetValue(args[2])
		if err != nil {
			return err
		}
		var k agentKey
		if err := c.do("PATCH", "/v1/keys/"+args[1], map[string]any{"budgetEur": b}, &k); err != nil {
			return err
		}
		if k.BudgetCents == nil {
			fmt.Printf("✓ %s has no budget: it may take the whole offer on its own\n", k.Name)
		} else {
			fmt.Printf("✓ %s: %s; beyond it, it proposes a plan and a person approves\n", k.Name, budgetText(k))
		}
		return nil
	case "require-plan", "plans-only":
		if len(args) != 3 || (args[2] != "on" && args[2] != "off") {
			return errors.New("usage: shipo keys require-plan NAME on|off")
		}
		var k agentKey
		if err := c.do("PATCH", "/v1/keys/"+args[1], map[string]bool{"requirePlan": args[2] == "on"}, &k); err != nil {
			return err
		}
		if k.RequirePlan {
			fmt.Printf("✓ %s changes nothing directly now: it proposes plans (shipo plans), a person approves them\n", k.Name)
		} else {
			fmt.Printf("✓ %s changes things directly again (deleting, domains and restores still wait for you)\n", k.Name)
		}
		return nil
	case "rm", "revoke":
		if len(args) != 2 {
			return errors.New("usage: shipo keys rm NAME|ID")
		}
		if err := c.do("DELETE", "/v1/keys/"+args[1], nil, nil); err != nil {
			return err
		}
		fmt.Println("✓ revoked: the key stops working now")
		return nil
	}
	return errors.New("usage: shipo keys [list] | add NAME [--agent …] [--project …] [--budget €] [--days N] [--require-plan] | budget NAME €|off | require-plan NAME on|off | rm NAME")
}

func approvalsCmd(args []string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	if len(args) == 0 || args[0] == "list" || args[0] == "--all" {
		path := "/v1/approvals?pending=1"
		if len(args) > 0 && (args[0] == "--all" || (len(args) > 1 && args[1] == "--all")) {
			path = "/v1/approvals"
		}
		var as []approval
		if err := c.do("GET", path, nil, &as); err != nil {
			return err
		}
		if len(as) == 0 {
			fmt.Println("nothing waiting for your approval")
		}
		for _, a := range as {
			fmt.Printf("%s  %-9s %s  %s asks: %s\n", a.ID, a.Status, a.CreatedAt.Local().Format("Jan 02 15:04"), a.Actor, a.Summary)
		}
		return nil
	}
	if (args[0] == "approve" || args[0] == "refuse") && len(args) == 2 {
		// An approval is a person's decision: not from a script or an agent (which could approve
		// its own held request with the person's login).
		if args[0] == "approve" && (!isTerminal() || os.Getenv("SHIPO_TOKEN") != "") {
			return errors.New("approve in your own terminal or in the console: an approval cannot come from a script or an agent")
		}
		var a approval
		if err := c.do("POST", "/v1/approvals/"+args[1]+"/"+args[0], nil, &a); err != nil {
			return err
		}
		switch a.Status {
		case "executed":
			fmt.Printf("✓ approved: %s — done\n", a.Summary)
		case "failed":
			fmt.Printf("✗ approved, but it failed: %s\n", strings.TrimSpace(deref(a.Result)))
			os.Exit(1)
		default:
			fmt.Printf("✓ %s: %s\n", a.Status, a.Summary)
		}
		return nil
	}
	return errors.New("usage: shipo approvals [list|--all] | approve ID | refuse ID")
}

var actorIcons = map[string]string{"user": "👤", "agent": "🤖", "shipo": "⚙"}

func journalCmd(args []string) error {
	fs := flag.NewFlagSet("journal", flag.ExitOnError)
	limit := fs.Int("n", 30, "how many")
	all := fs.Bool("all", false, "every project")
	fs.Parse(args)
	c, err := newClient()
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/v1/journal?limit=%d", *limit)
	if !*all {
		if _, l, err := linked(); err == nil {
			path += "&project=" + l.Project
		}
	}
	var es []entry
	if err := c.do("GET", path, nil, &es); err != nil {
		return err
	}
	for i := len(es) - 1; i >= 0; i-- {
		e := es[i]
		line := fmt.Sprintf("%s  %s %-24s %-22s %s", e.At.Local().Format("Jan 02 15:04"), actorIcons[e.ActorKind], truncate(e.Actor, 24), e.Action, deref(e.Target))
		if e.Outcome != "done" {
			line += "  [" + e.Outcome + "]"
		}
		if d := describe(e.Details); d != "" {
			line += "  " + d
		}
		fmt.Println(line)
	}
	return nil
}

func describe(d map[string]any) string {
	var parts []string
	for _, k := range []string{"set", "unset", "from", "to", "domain", "volume", "environment", "backup", "backups", "why", "reason"} {
		if v, ok := d[k]; ok {
			parts = append(parts, fmt.Sprintf("%s=%v", k, v))
		}
	}
	return strings.Join(parts, " ")
}

// budgetText: "4.00 € of 20 € spent this month".
func budgetText(k agentKey) string {
	if k.BudgetCents == nil {
		return "no budget"
	}
	return fmt.Sprintf("%.2f € of %.0f € spent this month", float64(k.SpentCents)/100, float64(*k.BudgetCents)/100)
}

// budgetValue reads shipo keys budget's amount: euros a month, or off (nil: no budget).
func budgetValue(v string) (*float64, error) {
	if v == "off" || v == "none" {
		return nil, nil
	}
	f, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(v), "€"), 64)
	if err != nil || f < 0 {
		return nil, fmt.Errorf("the budget is euros a month (20, 7.5) or off, not %q", v)
	}
	return &f, nil
}
