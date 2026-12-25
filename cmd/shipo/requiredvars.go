package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

// requiredVariable is one of shipo.toml's required_variables that a service lacks: its name and,
// when the file gives one, what it holds. Never a value: there is none.
type requiredVariable struct {
	Name string `json:"name"`
	Hint string `json:"hint,omitempty"`
}

// missingVariablesCode: the API's code for a deployment refused for missing variables (422 on
// shipo up; a failed deployment's error starts with it and ": ").
const missingVariablesCode = "MISSING_VARIABLES"

// frontPrefixes: the names front-end frameworks inline while building (the platform's list).
var frontPrefixes = []string{"NEXT_PUBLIC_", "NUXT_PUBLIC_", "VITE_", "PUBLIC_", "REACT_APP_", "EXPO_PUBLIC_", "GATSBY_",
	"VUE_APP_", "STORYBOOK_", "SANITY_STUDIO_", "REDWOOD_ENV_"}

// frontEnd says the build reads the variable (a front-end framework inlines it).
func frontEnd(name string) bool {
	if name == "PUBLIC_URL" {
		return false
	}
	for _, p := range frontPrefixes {
		if strings.HasPrefix(name, p) && len(name) > len(p) {
			return true
		}
	}
	return false
}

// missingLines lists the missing variables with their hints, then the commands that set them
// (setCmd: "shipo env set", or with --service for another service than the folder's). Each line
// starts with indent.
func missingLines(missing []requiredVariable, setCmd, indent string) string {
	var b strings.Builder
	width := 0
	for _, m := range missing {
		width = max(width, len(m.Name))
	}
	names := make([]string, len(missing))
	var front []string
	for i, m := range missing {
		names[i] = m.Name + "=…"
		if frontEnd(m.Name) {
			front = append(front, m.Name)
		}
		if m.Hint == "" {
			fmt.Fprintf(&b, "%s  %s\n", indent, m.Name)
		} else {
			fmt.Fprintf(&b, "%s  %-*s   %s\n", indent, width, m.Name, m.Hint)
		}
	}
	fmt.Fprintf(&b, "%sset %s:\n%s  %s %s\n", indent, itThem(len(missing)), indent, setCmd, strings.Join(names, " "))
	if len(front) > 0 {
		pub := strings.Replace(setCmd, " set", " public --build", 1)
		fmt.Fprintf(&b, "%sthe build reads %s: give %s to builds, as a build argument too:\n%s  %s %s\n",
			indent, strings.Join(front, ", "), itThem(len(front)), indent, pub, strings.Join(front, " "))
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func itThem(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

// missingError: shipo up refused because the service lacks variables its shipo.toml requires.
type missingError struct{ missing []requiredVariable }

func (e missingError) Error() string {
	n := len(e.missing)
	return fmt.Sprintf("shipo.toml requires %d variable%s this service does not have: nothing was built, a running version is not affected\n%s\n  then shipo up again",
		n, plural(int32(n)), missingLines(e.missing, "shipo env set", "  "))
}

// asMissing turns the API's 422 MISSING_VARIABLES into a missingError (else err unchanged).
func asMissing(err error) error {
	var he httpError
	if !errors.As(err, &he) || he.code != missingVariablesCode {
		return err
	}
	var body struct {
		Missing []requiredVariable `json:"missing"`
	}
	if json.Unmarshal([]byte(he.body), &body) != nil || len(body.Missing) == 0 {
		return err
	}
	return missingError{body.Missing}
}

// printMissing shows a service's missing variables (shipo status).
func printMissing(missing []requiredVariable) {
	if len(missing) == 0 {
		return
	}
	n := len(missing)
	until := "they are"
	if n == 1 {
		until = "it is"
	}
	fmt.Printf("%s missing variable%s: shipo.toml requires %s, the next deployment fails until %s set\n%s\n",
		warnMark(), plural(int32(n)), itThem(n), until, missingLines(missing, "shipo env set", ""))
}

// missingNames: "A, B" for a listing.
func missingNames(missing []requiredVariable) string {
	names := make([]string, len(missing))
	for i, m := range missing {
		names[i] = m.Name
	}
	return strings.Join(names, ", ")
}

// stdoutColor: colors only on a terminal, and never with NO_COLOR or TERM=dumb.
func stdoutColor() bool {
	return stdoutTerminal() && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
}

const (
	yellow = "\x1b[33m"
	reset  = "\x1b[0m"
)

// warnMark is ⚠, yellow on a terminal.
func warnMark() string {
	if stdoutColor() {
		return yellow + "⚠" + reset
	}
	return "⚠"
}

// buildLine makes a build log's warnings (==> Warning: …) stand out: yellow when color; every
// other line, and every line without color, as it is.
func buildLine(color bool) func(string) string {
	return func(line string) string {
		if color && strings.HasPrefix(line, "==> Warning:") {
			return yellow + line + reset
		}
		return line
	}
}
