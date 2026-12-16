package main

import (
	"errors"
	"fmt"
	"io"
	"strings"
)

type egressIPs struct {
	IPv4   []string `json:"ipv4"`
	IPv6   []string `json:"ipv6"`
	Source string   `json:"source"`
	Stable string   `json:"stable"`
}

// egressCmd: shipo egress-ips, the addresses Shipo's apps, cron jobs, builds and database imports
// reach the Internet from, to let them through a firewall (a database copied with --copy-from, an
// API that filters callers). One per line on stdout, so a script can read them; the note on stderr.
func egressCmd(args []string, stdout, stderr io.Writer) error {
	if len(args) != 0 {
		return errors.New("usage: shipo egress-ips   (the addresses to allow in a firewall, one per line)")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var v egressIPs
	if err := c.do("GET", "/v1/egress-ips", nil, &v); err != nil {
		return err
	}
	printEgress(stdout, stderr, v)
	return nil
}

func printEgress(stdout, stderr io.Writer, v egressIPs) {
	for _, ip := range v.IPv4 {
		fmt.Fprintln(stdout, ip)
	}
	for _, ip := range v.IPv6 {
		fmt.Fprintln(stdout, ip)
	}
	if v.Stable != "" {
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, wrap(v.Stable, 100))
	}
}

// wrap breaks text into lines of at most width characters, at spaces.
func wrap(text string, width int) string {
	var out, line []rune
	for _, word := range strings.Fields(text) {
		w := []rune(word)
		if len(line) > 0 && len(line)+1+len(w) > width {
			out = append(append(out, line...), '\n')
			line = line[:0]
		}
		if len(line) > 0 {
			line = append(line, ' ')
		}
		line = append(line, w...)
	}
	return string(append(out, line...))
}
