package main

import (
	"errors"
	"fmt"
	"net/url"
	"time"
)

const domainUsage = `shipo domain add HOST      serve this service at your own domain (HTTPS included)
shipo domain list          its domains, their status and the DNS records to add
shipo domain rm HOST       stop serving it`

type domain struct {
	ID       string  `json:"id"`
	Hostname string  `json:"hostname"`
	Status   string  `json:"status"`
	Message  *string `json:"message"`
	DNS      []struct {
		Type, Name, Value, For string
	} `json:"dns"`
}

func domainCmd(args []string) error {
	if len(args) == 0 {
		return errors.New(domainUsage)
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	base := "/v1/services/" + l.ServiceID + "/domains"
	switch args[0] {
	case "add":
		if len(args) != 2 {
			return errors.New("usage: shipo domain add HOST")
		}
		var d domain
		if err := c.do("POST", base, map[string]string{"hostname": args[1]}, &d); err != nil {
			return err
		}
		fmt.Printf("✓ %s added. At your DNS provider, add ONE of:\n\n", d.Hostname)
		printDNS(d)
		fmt.Println("\n→ waiting for DNS and the certificate (Ctrl-C to stop waiting; it carries on)")
		return waitDomain(c, base, d.ID)
	case "list", "ls":
		var ds []domain
		if err := c.do("GET", base, nil, &ds); err != nil {
			return err
		}
		if len(ds) == 0 {
			fmt.Println("no domain: shipo domain add www.example.tn")
		}
		for _, d := range ds {
			fmt.Printf("%-36s %s\n", d.Hostname, statusText(d))
			if d.Status == "pending_dns" {
				printDNS(d)
			}
		}
		return nil
	case "rm", "remove":
		if len(args) != 2 {
			return errors.New("usage: shipo domain rm HOST")
		}
		if err := c.do("DELETE", base+"/"+url.PathEscape(args[1]), nil, nil); err != nil {
			return err
		}
		fmt.Printf("✓ %s removed\n", args[1])
		return nil
	}
	return errors.New(domainUsage)
}

func printDNS(d domain) {
	last := ""
	for _, r := range d.DNS {
		if r.For != last {
			fmt.Printf("  for %s:\n", r.For)
			last = r.For
		}
		fmt.Printf("    %-5s %-40s %s\n", r.Type, r.Name, r.Value)
	}
}

func statusText(d domain) string {
	s := map[string]string{"pending_dns": "⏳ waiting for DNS", "issuing": "⏳ issuing the certificate", "active": "✓ active (https://" + d.Hostname + ")"}[d.Status]
	if d.Message != nil && d.Status != "active" {
		s += ": " + *d.Message
	}
	return s
}

func waitDomain(c *client, base, id string) error {
	last := ""
	for deadline := time.Now().Add(30 * time.Minute); time.Now().Before(deadline); time.Sleep(10 * time.Second) {
		var ds []domain
		if err := c.do("GET", base, nil, &ds); err != nil {
			return err
		}
		for _, d := range ds {
			if d.ID != id {
				continue
			}
			if t := statusText(d); t != last && d.Status != "pending_dns" {
				fmt.Println("  " + t)
				last = t
			}
			if d.Status == "active" {
				return nil
			}
		}
	}
	return errors.New("not active after 30 minutes: shipo domain list")
}
