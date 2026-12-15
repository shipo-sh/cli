package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"
)

type channel struct {
	ID            string     `json:"id"`
	Type          string     `json:"type"` // webhook, email, telegram
	URL           string     `json:"url"`
	Status        string     `json:"status"` // active, pending, broken
	Email         string     `json:"email"`
	Chat          string     `json:"chat"`
	Problem       string     `json:"problem"`
	Kinds         []string   `json:"kinds"`
	Secret        string     `json:"secret"`
	Link          string     `json:"link"`
	GroupLink     string     `json:"groupLink"`
	LinkExpiresAt *time.Time `json:"linkExpiresAt"`
}

type event struct {
	Kind      string    `json:"kind"`
	Subject   string    `json:"subject"`
	Message   string    `json:"message"`
	CreatedAt time.Time `json:"createdAt"`
}

// eventKinds: what a channel can be notified of; defaultEventKinds: when --events is left out.
var (
	eventKinds = []string{"deploy.live", "deploy.failed", "service.crashed", "cron.failed", "service.scaled", "approval.requested",
		"volume.full", "volume.grown", "service.down", "service.up", "service.errors", "service.slow", "alerts.paused"}
	defaultEventKinds = []string{"deploy.failed", "service.crashed", "cron.failed", "approval.requested", "volume.full",
		"service.down", "service.up", "service.errors", "alerts.paused"}
)

const notifyUsage = "usage: shipo notify add URL | --email ADDRESS | --telegram [--events service.down,deploy.failed]"

// parseKinds checks --events before the API is asked.
func parseKinds(s string) ([]string, error) {
	var kinds []string
	for _, k := range strings.Split(s, ",") {
		if k = strings.TrimSpace(k); k == "" {
			continue
		}
		if !slices.Contains(eventKinds, k) {
			return nil, fmt.Errorf("unknown event %q: %s", k, strings.Join(eventKinds, ", "))
		}
		kinds = append(kinds, k)
	}
	return kinds, nil
}

// recipient: where a channel's notifications go, in a few words.
func (ch channel) recipient() string {
	switch ch.Type {
	case "email":
		return ch.Email
	case "telegram":
		if ch.Chat != "" {
			return ch.Chat
		}
		return "(no chat linked yet)"
	}
	if u, err := url.Parse(ch.URL); err == nil && u.Host != "" {
		return u.Host
	}
	return ch.URL
}

func printChannels(w io.Writer, cs []channel) {
	if len(cs) == 0 {
		fmt.Fprintln(w, "no channel: shipo notify add https://hooks.slack.com/services/… | --email ops@example.com | --telegram")
		return
	}
	idw := 0
	for _, ch := range cs {
		idw = max(idw, len(ch.ID))
	}
	for _, ch := range cs {
		typ := ch.Type
		if typ == "" {
			typ = "webhook"
		}
		fmt.Fprintf(w, "%-*s  %-8s  %-7s  %s\n", idw, ch.ID, typ, ch.Status, ch.recipient())
		pad := strings.Repeat(" ", idw+2)
		if ch.Status == "broken" && ch.Problem != "" {
			fmt.Fprintf(w, "%s✗ %s (add it again, then rm this one)\n", pad, ch.Problem)
		}
		if ch.Status == "pending" && ch.Type == "email" {
			fmt.Fprintf(w, "%swaiting for the link of the confirmation e-mail\n", pad)
		}
		if ch.Status == "pending" && ch.Type == "telegram" {
			fmt.Fprintf(w, "%swaiting for someone to press Start (or add it again for a new link)\n", pad)
		}
		fmt.Fprintf(w, "%s%s\n", pad, strings.Join(ch.Kinds, ", "))
	}
}

func notifyCmd(args []string) error {
	c, l, err := linked()
	if err != nil {
		return err
	}
	base := "/v1/projects/" + l.Project + "/notifications"
	if len(args) == 0 || args[0] == "list" {
		var cs []channel
		if err := c.do("GET", base, nil, &cs); err != nil {
			return err
		}
		printChannels(os.Stdout, cs)
		return nil
	}
	switch args[0] {
	case "add":
		return notifyAdd(c, base, args[1:])
	case "test":
		if len(args) != 2 {
			return errors.New("usage: shipo notify test ID")
		}
		if err := c.do("POST", base+"/"+args[1]+"/test", nil, nil); err != nil {
			return err
		}
		fmt.Println("✓ test notification sent (within a few seconds)")
		return nil
	case "rm":
		if len(args) != 2 {
			return errors.New("usage: shipo notify rm ID")
		}
		if err := c.do("DELETE", base+"/"+args[1], nil, nil); err != nil {
			return err
		}
		fmt.Println("✓ removed")
		return nil
	}
	return errors.New("usage: shipo notify [list] | add URL | add --email ADDRESS | add --telegram [--events …] | test ID | rm ID")
}

func notifyAdd(c *client, base string, args []string) error {
	fs := flag.NewFlagSet("notify add", flag.ExitOnError)
	events := fs.String("events", "", "comma-separated, of: "+strings.Join(eventKinds, ", ")+
		"\n(default: "+strings.Join(defaultEventKinds, ", ")+")")
	email := fs.String("email", "", "send them to this address (a workspace member's is active at once, another one is confirmed first)")
	telegram := fs.Bool("telegram", false, "send them to a Telegram chat or group (a link to open, then Start)")
	u, rest := firstArg(args)
	fs.Parse(rest)
	if u == "" && fs.NArg() > 0 {
		u = fs.Arg(0)
	}
	n := 0
	for _, set := range []bool{u != "", *email != "", *telegram} {
		if set {
			n++
		}
	}
	if n != 1 {
		return errors.New(notifyUsage)
	}
	kinds, err := parseKinds(*events)
	if err != nil {
		return err
	}
	in := map[string]any{}
	if len(kinds) > 0 {
		in["kinds"] = kinds
	}
	switch {
	case *email != "":
		in["type"], in["email"] = "email", *email
	case *telegram:
		in["type"] = "telegram"
	default:
		in["url"] = u
	}
	var ch channel
	if err := c.do("POST", base, in, &ch); err != nil {
		return err
	}
	switch {
	case *telegram:
		printTelegramLinks(os.Stdout, ch)
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		return waitTelegram(ctx, os.Stdout, c, base, ch.ID, 3*time.Second, 2*time.Minute)
	case *email != "":
		if ch.Status == "pending" {
			fmt.Printf("✓ %s: a confirmation e-mail was sent to %s\n", ch.ID, ch.Email)
			fmt.Printf("  it is notified of %s once the link in it is opened (every environment)\n", strings.Join(ch.Kinds, ", "))
			return nil
		}
		fmt.Printf("✓ %s: %s notified of %s (every environment)\n", ch.ID, ch.Email, strings.Join(ch.Kinds, ", "))
	default:
		fmt.Printf("✓ %s notified of %s (every environment)\n", ch.ID, strings.Join(ch.Kinds, ", "))
		if ch.Secret != "" && !strings.Contains(u, "hooks.slack.com") && !strings.Contains(u, "/api/webhooks/") {
			fmt.Printf("  signing secret (X-Shipo-Signature = sha256 HMAC of \"<X-Shipo-Timestamp>.<body>\"):\n  %s\n", ch.Secret)
		}
	}
	fmt.Printf("  try it: shipo notify test %s\n", ch.ID)
	return nil
}

func printTelegramLinks(w io.Writer, ch channel) {
	fmt.Fprintf(w, "✓ %s: a Telegram channel, waiting to be linked to a chat\n\n", ch.ID)
	fmt.Fprintf(w, "  open this on the phone (or computer) where Telegram is, then press Start:\n    %s\n", ch.Link)
	if ch.GroupLink != "" {
		fmt.Fprintf(w, "  for a group: open this, pick the group and add the bot:\n    %s\n", ch.GroupLink)
	}
	if ch.LinkExpiresAt != nil {
		fmt.Fprintf(w, "  valid until %s\n", ch.LinkExpiresAt.Local().Format("15:04 (Jan 02)"))
	}
	fmt.Fprintf(w, "\n  notified of %s (every environment)\n", strings.Join(ch.Kinds, ", "))
}

// waitTelegram polls the channel list until the Telegram channel is linked to a chat.
func waitTelegram(ctx context.Context, w io.Writer, c *client, base, id string, every, limit time.Duration) error {
	fmt.Fprintln(w, "\nwaiting for Start… (Ctrl-C to stop waiting: the link keeps working)")
	deadline := time.After(limit)
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			fmt.Fprintf(w, "\nstopped waiting: %s stays pending until someone presses Start (shipo notify list)\n", id)
			return nil
		case <-deadline:
			fmt.Fprintf(w, "not linked yet: %s stays pending until someone presses Start (shipo notify list)\n", id)
			return nil
		case <-tick.C:
		}
		var cs []channel
		if err := c.do("GET", base, nil, &cs); err != nil {
			return err
		}
		i := slices.IndexFunc(cs, func(ch channel) bool { return ch.ID == id })
		if i < 0 {
			return fmt.Errorf("%s was removed", id)
		}
		switch ch := cs[i]; ch.Status {
		case "active":
			fmt.Fprintf(w, "✓ connected to %s\n  try it: shipo notify test %s\n", ch.recipient(), id)
			return nil
		case "broken":
			return fmt.Errorf("%s is broken: %s", id, ch.Problem)
		}
	}
}

var eventIcons = map[string]string{
	"deploy.live": "✓", "deploy.failed": "✗", "service.crashed": "💥", "cron.failed": "⏰", "service.scaled": "↕", "notify.test": "🔔",
	"service.down": "🔴", "service.up": "🟢", "service.errors": "⚠", "service.slow": "🐢", "alerts.paused": "⏸",
}

func eventsCmd(args []string) error {
	fs := flag.NewFlagSet("events", flag.ExitOnError)
	limit := fs.Int("n", 20, "how many")
	fs.Parse(args)
	c, l, err := linked()
	if err != nil {
		return err
	}
	var evs []event
	if err := c.do("GET", fmt.Sprintf("/v1/projects/%s/events?limit=%d", l.Project, *limit), nil, &evs); err != nil {
		return err
	}
	for i := len(evs) - 1; i >= 0; i-- {
		e := evs[i]
		lines := strings.Split(e.Message, "\n")
		fmt.Printf("%s  %s %-22s %s\n", e.CreatedAt.Local().Format("Jan 02 15:04"), eventIcons[e.Kind], e.Subject, lines[0])
		for _, more := range lines[1:] {
			fmt.Printf("%38s %s\n", "", more)
		}
	}
	return nil
}
