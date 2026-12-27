package main

import (
	"strings"
)

// Help on every command, before it does anything: `shipo run --help` started a run (2026-12-27),
// `shipo redeploy --help` redeployed. main answers -h, -help and --help anywhere among a command's
// arguments (before a "--": `shipo ssh -- ls -h` passes it on) with the command's help, and nothing
// else runs: no request, no browser, no prompt.

// helpWanted says whether the arguments ask for help.
func helpWanted(args []string) bool {
	for _, a := range args {
		switch a {
		case "--":
			return false
		case "-h", "-help", "--help":
			return true
		}
	}
	return false
}

// aliases: the other names of a command, to the one the usage lists.
var aliases = map[string]string{
	"deploy": "up", "why": "incident", "update": "upgrade", "shell": "ssh", "volumes": "volume", "buckets": "bucket",
	"member": "members", "invitation": "invitations", "projects": "project", "environments": "environment",
	"services": "service", "templates": "template", "domains": "domain", "egress": "egress-ips", "key": "keys",
	"approval": "approvals", "plan": "plans", "audit": "journal", "images": "image", "--version": "version", "-v": "version",
}

// commandHelp is a command's help: its lines of the usage (with their continuation lines), then its
// own usage when it has one. An unknown command gets the whole usage.
func commandHelp(cmd string, args []string) string {
	if a, ok := aliases[cmd]; ok {
		cmd = a
	}
	var out []string
	in := false
	for _, line := range strings.Split(usage, "\n") {
		trimmed := strings.TrimSpace(line)
		f := strings.Fields(trimmed)
		switch {
		case len(f) >= 2 && strings.HasPrefix(line, "  shipo "):
			in = f[1] == cmd || strings.HasPrefix(f[1], cmd+"|") // "shipo service [list] | rm NAME"
			if in {
				out = append(out, line)
			}
		case in && strings.HasPrefix(line, "     ") && trimmed != "":
			out = append(out, line)
		default:
			in = false
		}
	}
	if len(out) == 0 {
		return usage
	}
	text := strings.Join(out, "\n") + "\n"
	sub := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
	}
	if own := ownUsage(cmd, sub); own != "" {
		text += "\n" + strings.TrimRight(own, "\n") + "\n"
	}
	return text
}

// ownUsage: the longer usage some commands keep themselves.
func ownUsage(cmd, sub string) string {
	switch cmd {
	case "plans":
		return plansUsage
	case "git":
		return gitUsage
	case "bucket":
		return bucketUsage
	case "domain":
		return domainUsage
	case "volume":
		return volumeUsage
	case "db":
		if sub == "user" || sub == "users" {
			return dbUserUsage
		}
		return dbUsage
	case "env":
		switch sub {
		case "set":
			return envSetUsage
		case "public", "private":
			return envVisibilityUsage
		}
	}
	return ""
}
