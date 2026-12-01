package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"
)

type channel struct {
	ID     string   `json:"id"`
	URL    string   `json:"url"`
	Kinds  []string `json:"kinds"`
	Secret string   `json:"secret"`
}

type event struct {
	Kind      string    `json:"kind"`
	Subject   string    `json:"subject"`
	Message   string    `json:"message"`
	CreatedAt time.Time `json:"createdAt"`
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
		if len(cs) == 0 {
			fmt.Println("no channel: shipo notify add https://hooks.slack.com/services/…")
		}
		for _, ch := range cs {
			fmt.Printf("%s  %s\n    %s\n", ch.ID, ch.URL, strings.Join(ch.Kinds, ", "))
		}
		return nil
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("notify add", flag.ExitOnError)
		events := fs.String("events", "", "comma-separated: deploy.live, deploy.failed, service.crashed, cron.failed, service.scaled (default: what fails)")
		u, rest := firstArg(args[1:])
		fs.Parse(rest)
		if u == "" {
			return errors.New("usage: shipo notify add URL [--events deploy.failed,service.crashed]")
		}
		in := map[string]any{"url": u}
		if *events != "" {
			in["kinds"] = strings.Split(*events, ",")
		}
		var ch channel
		if err := c.do("POST", base, in, &ch); err != nil {
			return err
		}
		fmt.Printf("✓ %s notified of %s (every environment)\n", ch.ID, strings.Join(ch.Kinds, ", "))
		if !strings.Contains(u, "hooks.slack.com") && !strings.Contains(u, "/api/webhooks/") {
			fmt.Printf("  signing secret (X-Shipo-Signature = sha256 HMAC of \"<X-Shipo-Timestamp>.<body>\"):\n  %s\n", ch.Secret)
		}
		fmt.Printf("  try it: shipo notify test %s\n", ch.ID)
		return nil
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
	return errors.New("usage: shipo notify [list] | add URL [--events …] | test ID | rm ID")
}

var eventIcons = map[string]string{
	"deploy.live": "✓", "deploy.failed": "✗", "service.crashed": "💥", "cron.failed": "⏰", "service.scaled": "↕", "notify.test": "🔔",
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
