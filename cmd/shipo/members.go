package main

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Teams: a workspace is an account (its id is the owner's); members are admins or members.

type member struct {
	ID    string    `json:"id"`
	Email string    `json:"email"`
	Role  roleName    `json:"role"`
	Since time.Time `json:"since"`
}

type invitation struct {
	ID        string    `json:"id"`
	Workspace string    `json:"workspace"`
	Owner     string    `json:"owner"`
	Email     string    `json:"email"`
	Role      roleName    `json:"role"`
	InvitedBy *string   `json:"invitedBy"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func listWorkspaces() error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var out struct {
		Current    string
		Workspaces []workspace
	}
	if err := c.do("GET", "/v1/workspaces", nil, &out); err != nil {
		return err
	}
	for _, w := range out.Workspaces {
		mark := "  "
		if w.ID == out.Current {
			mark = "▸ "
		}
		fmt.Printf("%s%-36s %s\n", mark, w.Owner, w.Role)
	}
	if len(out.Workspaces) > 1 {
		fmt.Println("\n  shipo workspace use OWNER-EMAIL to switch (me: your own), or --workspace on one command")
	}
	return nil
}

// workspaceCmd: shipo workspace use OWNER-EMAIL|ID|me — saved for the next commands.
func workspaceCmd(args []string) error {
	if len(args) != 2 || args[0] != "use" {
		return errors.New("usage: shipo workspace use OWNER-EMAIL | me")
	}
	if workspaceFlag != "" {
		return errors.New("--workspace and workspace use together: choose one")
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	c := &client{api: cfg.API, token: cfg.Token}
	if args[1] == "me" {
		cfg.Workspace = ""
	} else if cfg.Workspace, err = c.resolveWorkspace(args[1]); err != nil {
		return err
	}
	if err := saveConfig(cfg); err != nil {
		return err
	}
	if cfg.Workspace == "" {
		fmt.Println("✓ commands now act in your own workspace")
	} else {
		fmt.Printf("✓ commands now act in %s's workspace (folders linked with shipo init keep their own)\n", args[1])
	}
	return nil
}

func membersCmd(args []string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "list", "ls":
		var ms []member
		if err := c.do("GET", "/v1/members", nil, &ms); err != nil {
			return err
		}
		for _, m := range ms {
			fmt.Printf("  %-36s %-7s since %s\n", m.Email, m.Role, m.Since.Format("2006-01-02"))
		}
		var invs []invitation
		if err := c.do("GET", "/v1/invitations", nil, &invs); err == nil && len(invs) > 0 {
			fmt.Println("\ninvited (not joined yet):")
			for _, i := range invs {
				fmt.Printf("  %-36s %-7s until %s\n", i.Email, i.Role, i.ExpiresAt.Format("2006-01-02"))
			}
		}
		return nil
	case "invite", "add":
		role := "member"
		var email string
		for _, a := range args {
			switch {
			case a == "--admin":
				role = "admin"
			case strings.HasPrefix(a, "--role="):
				role = strings.TrimPrefix(a, "--role=")
			default:
				email = a
			}
		}
		if email == "" {
			return errors.New("usage: shipo members invite EMAIL [--admin]")
		}
		var inv invitation
		if err := c.do("POST", "/v1/invitations", map[string]string{"email": email, "role": role}, &inv); err != nil {
			return err
		}
		fmt.Printf("✓ %s invited as %s until %s\n  they get an e-mail with a link to join; signed in with that address, shipo invitations accept also works\n",
			inv.Email, inv.Role, inv.ExpiresAt.Format("2006-01-02"))
		return nil
	case "role":
		if len(args) != 2 || (args[1] != "admin" && args[1] != "member") {
			return errors.New("usage: shipo members role EMAIL admin|member")
		}
		m, err := c.findMember(args[0])
		if err != nil {
			return err
		}
		if err := c.do("PATCH", "/v1/members/"+m.ID, map[string]string{"role": args[1]}, nil); err != nil {
			return err
		}
		fmt.Printf("✓ %s is now %s\n", m.Email, args[1])
		return nil
	case "rm", "remove":
		if len(args) != 1 {
			return errors.New("usage: shipo members rm EMAIL")
		}
		m, err := c.findMember(args[0])
		if err == nil {
			if err := c.do("DELETE", "/v1/members/"+m.ID, nil, nil); err != nil {
				return err
			}
			fmt.Printf("✓ %s removed (their agent keys in this workspace are revoked)\n", m.Email)
			return nil
		}
		// Not a member: maybe an invitation not yet accepted.
		var invs []invitation
		if c.do("GET", "/v1/invitations", nil, &invs) == nil {
			for _, i := range invs {
				if strings.EqualFold(i.Email, args[0]) {
					if err := c.do("DELETE", "/v1/invitations/"+i.ID, nil, nil); err != nil {
						return err
					}
					fmt.Printf("✓ invitation of %s cancelled\n", i.Email)
					return nil
				}
			}
		}
		return err
	}
	return fmt.Errorf("unknown: shipo members %s (list, invite, role, rm)", sub)
}

func (c *client) findMember(email string) (member, error) {
	var ms []member
	if err := c.do("GET", "/v1/members", nil, &ms); err != nil {
		return member{}, err
	}
	for _, m := range ms {
		if strings.EqualFold(m.Email, email) || m.ID == email {
			if m.Role == "owner" {
				return member{}, errors.New(m.Email + " owns this workspace: their role cannot change")
			}
			return m, nil
		}
	}
	return member{}, fmt.Errorf("%s is not a member of this workspace (shipo members lists them)", email)
}

// invitationsCmd: the invitations you received; accept or decline one (by id or the owner's e-mail).
func invitationsCmd(args []string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var invs []invitation
	if err := c.do("GET", "/v1/invitations/received", nil, &invs); err != nil {
		return err
	}
	if len(args) == 0 || args[0] == "list" {
		if len(invs) == 0 {
			fmt.Println("no invitation")
			return nil
		}
		for _, i := range invs {
			fmt.Printf("  %-14s %s's workspace, as %s (until %s)\n", i.ID, i.Owner, i.Role, i.ExpiresAt.Format("2006-01-02"))
		}
		fmt.Println("\n  shipo invitations accept ID\n  to decline: the link in the invitation e-mail, or let it expire")
		return nil
	}
	action := args[0]
	if action != "accept" && action != "decline" {
		return errors.New("usage: shipo invitations [accept|decline ID]")
	}
	var pick *invitation
	for i := range invs {
		if len(args) == 1 && len(invs) == 1 || len(args) > 1 && (invs[i].ID == args[1] || strings.EqualFold(invs[i].Owner, args[1])) {
			pick = &invs[i]
		}
	}
	if pick == nil {
		return errors.New("which invitation? shipo invitations lists them")
	}
	if err := c.do("POST", "/v1/invitations/"+pick.ID+"/"+action, nil, nil); err != nil {
		return err
	}
	if action == "accept" {
		fmt.Printf("✓ you joined %s's workspace as %s\n  shipo workspace use %s to work there (or --workspace %s)\n",
			pick.Owner, pick.Role, pick.Owner, pick.Owner)
	} else {
		fmt.Printf("✓ invitation from %s declined\n", pick.Owner)
	}
	return nil
}
