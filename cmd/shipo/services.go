package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"runtime"
	"strings"
)

func serviceCmd(args []string) error {
	c, l, err := linked()
	if err != nil {
		return err
	}
	var svcs []service
	if err := c.do("GET", "/v1/projects/"+l.Project+"/services", nil, &svcs); err != nil {
		return err
	}
	if len(args) == 0 || args[0] == "list" {
		missing := false
		for _, s := range svcs {
			mark := "  "
			if s.ID == l.ServiceID {
				mark = "→ "
			}
			line := fmt.Sprintf("%s%-16s %-8s %s", mark, s.Slug, s.Kind, s.where())
			if len(s.MissingVariables) > 0 {
				line += fmt.Sprintf("   %s missing %s", warnMark(), missingNames(s.MissingVariables))
				missing = true
			}
			fmt.Println(line)
		}
		if missing {
			fmt.Println("\na service missing variables fails its next deployment until they are set: shipo env --service NAME set KEY=…")
		}
		return nil
	}
	if (args[0] == "rm" || args[0] == "delete") && (len(args) != 3 || args[2] != "--yes") {
		return errors.New("usage: shipo service rm NAME --yes (deletes its instances, domains and previews)")
	}
	if (args[0] == "rm" || args[0] == "delete") && len(args) == 3 {
		for _, s := range svcs {
			if s.Slug != args[1] {
				continue
			}
			if err := c.do("DELETE", "/v1/services/"+s.ID, nil, nil); err != nil {
				return err
			}
			fmt.Printf("✓ %s is being deleted with its instances, domains and previews (databases and volumes stay in the project)\n", s.Slug)
			if s.ID == l.ServiceID {
				fmt.Println("  this folder was linked to it: shipo init to link it again")
			}
			return nil
		}
		return fmt.Errorf("no service %s in %s (shipo service list)", args[1], l.Project)
	}
	if len(args) >= 1 && (args[0] == "open" || args[0] == "public" || args[0] == "private" || args[0] == "internal") {
		var s *service
		for i := range svcs {
			if (len(args) == 2 && svcs[i].Slug == args[1]) || (len(args) == 1 && svcs[i].ID == l.ServiceID) {
				s = &svcs[i]
			}
		}
		if s == nil || len(args) > 2 {
			return fmt.Errorf("usage: shipo service %s [NAME] (shipo service list: the services of %s)", args[0], l.Project)
		}
		if s.Kind != "web" {
			return fmt.Errorf("%s is a %s: it has no address", s.Slug, s.Kind)
		}
		var after service
		switch args[0] {
		case "open":
			if s.Internal {
				return fmt.Errorf("%s is internal: it has no public address (inside the project: %s); shipo service public %s gives it one", s.Slug, s.InternalURL, s.Slug)
			}
			return openService(c, *s)
		case "public":
			if err := c.do("PATCH", "/v1/services/"+s.ID, map[string]bool{"private": false, "internal": false}, &after); err != nil {
				return err
			}
			fmt.Printf("✓ %s is public: anyone can open %s\n", s.Slug, after.URL)
		case "internal":
			if err := c.do("PATCH", "/v1/services/"+s.ID, map[string]bool{"internal": true}, &after); err != nil {
				return err
			}
			fmt.Printf("✓ %s is internal: no public address; the project's services call %s (${{%s.URL}}); it never sleeps\n", s.Slug, after.InternalURL, s.Slug)
		case "private":
			if err := c.do("PATCH", "/v1/services/"+s.ID, map[string]bool{"private": true, "internal": false}, nil); err != nil {
				return err
			}
			fmt.Printf("✓ %s is private: only your access links open it (shipo service open %s); earlier links no longer work\n", s.Slug, s.Slug)
		}
		return nil
	}
	return errors.New("usage: shipo service [list] | open|public|private|internal [NAME] | rm NAME --yes")
}

// openService opens the service in the browser; a private one through a fresh access link, which
// is never printed when the browser opens it (a link opens the app for whoever follows it).
func openService(c *client, s service) error {
	u := s.URL
	if s.PrivateSince != nil {
		var out struct{ URL string }
		if err := c.do("POST", "/v1/services/"+s.ID+"/access-link", nil, &out); err != nil {
			return err
		}
		u = out.URL
	}
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" || !stdoutTerminal() {
		fmt.Println(u)
		if s.PrivateSince != nil {
			fmt.Fprintln(os.Stderr, "  this link opens the private app for 24 h, on the browser that follows it: share it only with who should set it up")
		}
		return nil
	}
	openBrowser(u)
	fmt.Printf("✓ opening %s in your browser\n", s.URL)
	return nil
}

// serviceID finds a service of the folder's project by name (or id).
func serviceID(c *client, l link, name string) (string, error) {
	var svcs []service
	if err := c.do("GET", "/v1/projects/"+url.PathEscape(l.Project)+"/services", nil, &svcs); err != nil {
		return "", err
	}
	for _, s := range svcs {
		if s.Slug == name || s.ID == name {
			return s.ID, nil
		}
	}
	return "", fmt.Errorf("no service %q in %s (shipo service list)", name, l.Project)
}

// cutFlag takes --name VALUE (or --name=VALUE) out of args, wherever it is.
func cutFlag(args []string, name string) (string, []string, error) {
	var value string
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if v, ok := strings.CutPrefix(args[i], "--"+name+"="); ok {
			value = v
		} else if args[i] == "--"+name {
			if i+1 >= len(args) {
				return "", nil, fmt.Errorf("--%s takes a value", name)
			}
			value = args[i+1]
			i++
		} else {
			out = append(out, args[i])
		}
	}
	return value, out, nil
}
