package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// Private images: a service's login to the registry its ready-made image comes from.
//
//	shipo image login ghcr.io --username bot --password-stdin < token.txt
//	shipo up --image ghcr.io/org/app:1.4
//
// The token is read from stdin only (never an argument: it would stay in the shell's history and
// in the process list), checked with the registry by Shipo, stored sealed, never shown again.

const imageUsage = `usage:
  shipo image login REGISTRY --username USER --password-stdin [--service NAME]
                         the login a private image is read and pulled with (ghcr.io: a token with
                         read:packages), checked with the registry, stored encrypted, never shown
  shipo image [show] [--service NAME]   the service's registry login (registry and user)
  shipo image logout [--service NAME]   remove it (running instances go on; new ones cannot pull)`

type registryLogin struct {
	Registry  string `json:"registry"`
	Username  string `json:"username"`
	UpdatedAt string `json:"updatedAt"`
	Notice    string `json:"notice"`
}

func imageCmd(args []string, stdin io.Reader, w io.Writer) error {
	c, l, err := linked()
	if err != nil {
		return err
	}
	svcName, args, err := cutFlag(args, "service")
	if err != nil {
		return err
	}
	id, name := l.ServiceID, l.Service
	if svcName != "" {
		if id, err = serviceID(c, l, svcName); err != nil {
			return err
		}
		name = svcName
	}
	path := "/v1/services/" + id + "/registry-login"
	sub := "show"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "show", "list":
		var out registryLogin
		if err := c.do("GET", path, nil, &out); err != nil {
			if apiStatus(err) == 404 {
				fmt.Fprintf(w, "%s has no registry login: its image must be public (shipo image login REGISTRY to add one)\n", name)
				return nil
			}
			return err
		}
		fmt.Fprintf(w, "%s pulls from %s as %s (token set %s)\n", name, out.Registry, out.Username, strings.SplitN(out.UpdatedAt, "T", 2)[0])
		return nil
	case "login":
		user, args, err := cutFlag(args, "username")
		if err != nil {
			return err
		}
		stdinFlag := false
		var rest []string
		for _, a := range args {
			switch {
			case a == "--password-stdin":
				stdinFlag = true
			case strings.HasPrefix(a, "--password"), a == "-p":
				return errors.New("the password is read from stdin only (--password-stdin): an argument stays in the shell's history")
			default:
				rest = append(rest, a)
			}
		}
		if len(rest) != 1 || user == "" || !stdinFlag {
			return errors.New("usage: shipo image login REGISTRY --username USER --password-stdin (e.g. echo $TOKEN | shipo image login ghcr.io --username bot --password-stdin)")
		}
		password, err := readSecretLine(stdin)
		if err != nil {
			return err
		}
		var out registryLogin
		if err := c.do("PUT", path, map[string]string{"registry": rest[0], "username": user, "password": password}, &out); err != nil {
			return err
		}
		fmt.Fprintf(w, "✓ %s pulls from %s as %s (checked with the registry, stored encrypted)\n", name, out.Registry, out.Username)
		if out.Notice != "" {
			fmt.Fprintf(w, "  %s\n", out.Notice)
		}
		return nil
	case "logout", "rm":
		if err := c.do("DELETE", path, nil, nil); err != nil {
			return err
		}
		fmt.Fprintf(w, "✓ %s has no registry login any more (running instances go on; a new one of a private image cannot be pulled)\n", name)
		return nil
	}
	return errors.New(imageUsage)
}

// readSecretLine reads a token from stdin: its first line, without the line break.
func readSecretLine(r io.Reader) (string, error) {
	if f, ok := r.(*os.File); ok {
		if st, err := f.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
			fmt.Fprint(os.Stderr, "token: ")
		}
	}
	line, err := bufio.NewReader(io.LimitReader(r, 8192)).ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	line = strings.TrimRight(line, "\r\n")
	if strings.TrimSpace(line) == "" {
		return "", errors.New("no token on stdin (echo $TOKEN | shipo image login …)")
	}
	return line, nil
}
