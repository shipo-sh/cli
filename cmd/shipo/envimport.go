package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
)

// envKey is a variable name the platform takes (as shipod validates it).
var envKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// parseDotenv reads a .env file: KEY=VALUE lines, "export " allowed, # comments, values bare,
// 'single quoted' (as is) or "double quoted" (\n, \t, \", \\ understood, may span lines).
// A bare value ends at " #". Errors name the line, never the value.
func parseDotenv(r io.Reader) (map[string]string, []string, error) {
	env := map[string]string{}
	var order []string
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !ok || !envKey.MatchString(k) {
			return nil, nil, fmt.Errorf("line %d: not KEY=VALUE", n)
		}
		v = strings.TrimLeft(v, " \t")
		switch {
		case strings.HasPrefix(v, `"`):
			body := v[1:]
			for !closedDouble(body) {
				if !sc.Scan() {
					return nil, nil, fmt.Errorf("line %d: %s: unclosed double quote", n, k)
				}
				n++
				body += "\n" + sc.Text()
			}
			v = unescapeDouble(body[:closingDouble(body)])
		case strings.HasPrefix(v, `'`):
			end := strings.Index(v[1:], `'`)
			if end < 0 {
				return nil, nil, fmt.Errorf("line %d: %s: unclosed single quote", n, k)
			}
			v = v[1 : 1+end]
		default:
			if i := strings.Index(v, " #"); i >= 0 {
				v = v[:i]
			}
			v = strings.TrimSpace(v)
		}
		if _, seen := env[k]; !seen {
			order = append(order, k)
		}
		env[k] = v
	}
	return env, order, sc.Err()
}

// closingDouble is the index of the unescaped closing quote of a double-quoted body, or -1.
func closingDouble(s string) int {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return i
		}
	}
	return -1
}

func closedDouble(s string) bool { return closingDouble(s) >= 0 }

func unescapeDouble(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			default:
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// placeholders finds variables whose value is surely not the real one: empty, or the same value
// (6 characters or more) for 3 variables or more. vercel env pull writes such a stand-in for the
// variables marked Sensitive, whose values Vercel never gives back.
func placeholders(env map[string]string, order []string) []string {
	byValue := map[string][]string{}
	var out []string
	for _, k := range order {
		v := env[k]
		if strings.TrimSpace(v) == "" {
			out = append(out, k)
		} else if len(v) >= 6 {
			byValue[v] = append(byValue[v], k)
		}
	}
	for _, keys := range byValue {
		if len(keys) >= 3 {
			out = append(out, keys...)
		}
	}
	sort.Strings(out)
	return out
}

// platformVars are the variables a host sets for itself: copied over, they would make the app
// believe it still runs there (Vercel's VERCEL_*, Heroku's DYNO, Railway's RAILWAY_*…).
var platformVars = []string{"VERCEL_", "NX_DAEMON", "TURBO_", "RAILWAY_", "RENDER_", "DYNO", "HEROKU_", "FLY_", "NETLIFY_",
	"SCALINGO_", "CC_"} // and PORT: Shipo gives each service its own

func isPlatformVar(k string) bool {
	if k == "PORT" {
		return true
	}
	for _, p := range platformVars {
		if strings.HasPrefix(k, p) || k == strings.TrimSuffix(p, "_") {
			return true
		}
	}
	return false
}

// envImport sends every variable of a .env file (or stdin with "-") in one change. It prints the
// names only: the values never reach the terminal, nor an agent's transcript.
func envImport(c *client, path string, args []string) error {
	keepAll, force := false, false
	file := ""
	for _, a := range args {
		switch {
		case a == "--all":
			keepAll = true
		case a == "--force":
			force = true
		case strings.HasPrefix(a, "-") && a != "-":
			return fmt.Errorf("unknown option %s (usage: shipo env import FILE|- [--all] [--force])", a)
		case file == "":
			file = a
		default:
			return errors.New("usage: shipo env import FILE|- [--all] [--force]")
		}
	}
	if file == "" {
		return errors.New("usage: shipo env import FILE|- [--all] [--force]   (e.g. a file made by: vercel env pull)")
	}
	var r io.Reader = os.Stdin
	if file != "-" {
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		defer f.Close()
		r = f
	}
	env, order, err := parseDotenv(r)
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	if bad := placeholders(env, order); len(bad) > 0 && !force {
		return fmt.Errorf("%s: nothing sent: these variables are empty or share one value, surely not their real one "+
			"(Vercel's \"Sensitive\" variables are never given back by vercel env pull):\n  %s\n"+
			"set them yourself (shipo env set KEY=…) and remove them from the file, or --force to send it as it is",
			file, strings.Join(bad, "\n  "))
	}
	names, skipped, err := sendEnv(c, path, env, order, keepAll)
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	printImported(names, skipped)
	fmt.Println("\napplied on the next deploy; to apply now: shipo redeploy")
	return nil
}

// sendEnv sets the variables in one change, the previous host's own left out (unless keepAll).
// It returns the names sent and the names left out, never a value.
func sendEnv(c *client, path string, env map[string]string, order []string, keepAll bool) (names, skipped []string, err error) {
	patch := map[string]*string{}
	for _, k := range order {
		if !keepAll && isPlatformVar(k) {
			skipped = append(skipped, k)
			continue
		}
		v := env[k]
		patch[k] = &v
	}
	if len(patch) == 0 {
		return nil, skipped, errors.New("no variable to import")
	}
	if err := c.do("PATCH", path, patch, nil); err != nil {
		return nil, skipped, err
	}
	for k := range patch {
		names = append(names, k)
	}
	sort.Strings(names)
	return names, skipped, nil
}

func printImported(names, skipped []string) {
	fmt.Printf("imported %d variables (values not shown):\n  %s\n", len(names), strings.Join(names, "\n  "))
	if len(skipped) > 0 {
		fmt.Printf("left out %d variables of the previous host: %s\n", len(skipped), strings.Join(skipped, ", "))
	}
}
