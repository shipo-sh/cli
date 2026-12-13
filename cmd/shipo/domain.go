package main

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const domainUsage = `shipo domain add HOST      serve this service at your own domain (HTTPS included)
shipo domain connect HOST  the same, and let your DNS provider add the records in one click when it can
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
		var dc domainConnect
		if c.do("GET", base+"/"+d.ID+"/connect", nil, &dc) == nil {
			printProvider(dc)
			if dc.ConnectURL != "" {
				fmt.Printf("  or in one click: shipo domain connect %s\n", d.Hostname)
			}
		}
		fmt.Println("\n→ waiting for DNS and the certificate (Ctrl-C to stop waiting; it carries on)")
		return waitDomain(c, base, d.ID)
	case "connect":
		if len(args) != 2 {
			return errors.New("usage: shipo domain connect HOST")
		}
		return connectDomain(c, base, args[1])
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

type domainConnect struct {
	Zone, Host, Provider, Why string
	DNSPage                   string `json:"dnsPage"`
	ConnectURL                string `json:"connectUrl"`
}

func printProvider(dc domainConnect) {
	if dc.Provider != "" {
		fmt.Printf("\n  your DNS is at %s", dc.Provider)
		if dc.DNSPage != "" {
			fmt.Printf(": %s", dc.DNSPage)
		}
		fmt.Println()
	}
}

// connectDomain adds the domain when needed, then opens the DNS provider's consent page (Domain
// Connect) or says what to add by hand, and waits for it to be served.
func connectDomain(c *client, base, host string) error {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	var ds []domain
	if err := c.do("GET", base, nil, &ds); err != nil {
		return err
	}
	var d *domain
	for i := range ds {
		if ds[i].Hostname == host {
			d = &ds[i]
		}
	}
	if d == nil {
		var nd domain
		if err := c.do("POST", base, map[string]string{"hostname": host}, &nd); err != nil {
			return err
		}
		d = &nd
		fmt.Printf("✓ %s added\n", host)
	}
	if d.Status == "active" {
		fmt.Printf("✓ already served: https://%s\n", host)
		return nil
	}
	var dc domainConnect
	if err := c.do("GET", base+"/"+d.ID+"/connect", nil, &dc); err != nil {
		return err
	}
	if dc.ConnectURL != "" {
		fmt.Printf("→ %s adds the records once you agree, on its site (opening it):\n  %s\n", dc.Provider, dc.ConnectURL)
		openBrowser(dc.ConnectURL)
	} else {
		fmt.Printf("  %s\n\nAdd ONE of:\n\n", dc.Why)
		printDNS(*d)
		printProvider(dc)
	}
	fmt.Println("\n→ waiting for DNS and the certificate (Ctrl-C to stop waiting; it carries on)")
	return waitDomain(c, base, d.ID)
}
