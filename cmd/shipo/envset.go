package main

import (
	"fmt"
	"io"
	"os"
	"strings"
)

// envVar is a service's variable as GET /env?detail=true gives it. A build-only one reaches the
// build as a BuildKit secret (RUN --mount=type=secret,id=KEY), never the running service.
type envVar struct {
	Key       string `json:"key"`
	Value     string `json:"value"`
	BuildOnly bool   `json:"buildOnly"`
}

const envSetUsage = `usage: shipo env set KEY=VALUE… [--build-only | --runtime] [--from-file KEY=PATH]
  --build-only          given to the build only, as a secret: RUN --mount=type=secret,id=KEY,target=…
                        (e.g. NPMRC: RUN --mount=type=secret,id=NPMRC,target=/root/.npmrc npm ci)
  --runtime             (or --build-only=false) back to a variable of the running service
                        both apply to each KEY given; a KEY without =VALUE changes only that
  --from-file KEY=PATH  the value is the file's content (e.g. --from-file NPMRC=$HOME/.npmrc)`

// envSetPatch turns the arguments of shipo env set into the body of PATCH /env: a string per key,
// or {"value", "buildOnly"} when --build-only or --runtime is given (without value: the flag only).
func envSetPatch(args []string, readFile func(string) ([]byte, error)) (patch map[string]any, buildOnly *bool, err error) {
	values := map[string]*string{}
	var order []string
	add := func(k string, v *string) error {
		if !envKey.MatchString(k) {
			return fmt.Errorf("%q is not a variable name", k)
		}
		if _, seen := values[k]; !seen {
			order = append(order, k)
		}
		values[k] = v
		return nil
	}
	setFlag := func(b bool) {
		buildOnly = &b
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--build-only" || a == "--build-only=true":
			setFlag(true)
		case a == "--runtime" || a == "--build-only=false":
			setFlag(false)
		case a == "--from-file" || strings.HasPrefix(a, "--from-file="):
			spec, ok := strings.CutPrefix(a, "--from-file=")
			if !ok {
				if i+1 >= len(args) {
					return nil, nil, fmt.Errorf("--from-file takes KEY=PATH")
				}
				i++
				spec = args[i]
			}
			k, path, ok := strings.Cut(spec, "=")
			if !ok || path == "" {
				return nil, nil, fmt.Errorf("--from-file takes KEY=PATH, not %q", spec)
			}
			data, err := readFile(path)
			if err != nil {
				return nil, nil, err
			}
			v := string(data)
			if err := add(k, &v); err != nil {
				return nil, nil, err
			}
		case strings.HasPrefix(a, "-"):
			return nil, nil, fmt.Errorf("unknown option %s\n%s", a, envSetUsage)
		default:
			k, v, ok := strings.Cut(a, "=")
			var val *string
			if ok {
				val = &v
			}
			if err := add(k, val); err != nil {
				return nil, nil, err
			}
		}
	}
	if len(order) == 0 {
		return nil, nil, fmt.Errorf("%s", envSetUsage)
	}
	patch = map[string]any{}
	for _, k := range order {
		v := values[k]
		switch {
		case buildOnly != nil && v == nil:
			patch[k] = map[string]any{"buildOnly": *buildOnly}
		case buildOnly != nil:
			patch[k] = map[string]any{"value": *v, "buildOnly": *buildOnly}
		case v == nil:
			return nil, nil, fmt.Errorf("%q is not KEY=VALUE (a KEY alone goes with --build-only or --runtime)", k)
		default:
			patch[k] = *v
		}
	}
	return patch, buildOnly, nil
}

func printEnvVars(w io.Writer, vars []envVar) {
	for _, v := range vars {
		line := v.Key + "=" + v.Value
		if v.BuildOnly {
			line += "   (build only)"
		}
		fmt.Fprintln(w, line)
	}
}

// envSet runs shipo env set on a service's variables (detail: with the build-only flag) or on
// the project's shared ones.
func envSet(c *client, path string, shared bool, args []string) error {
	patch, buildOnly, err := envSetPatch(args, os.ReadFile)
	if err != nil {
		return err
	}
	if shared {
		if buildOnly != nil {
			return fmt.Errorf("--build-only and --runtime are per service: shared variables reach the running services")
		}
		var env map[string]string
		if err := c.do("PATCH", path, patch, &env); err != nil {
			return err
		}
		for _, k := range sortedKeys(env) {
			fmt.Printf("%s=%s\n", k, env[k])
		}
	} else {
		var vars []envVar
		if err := c.do("PATCH", path+"?detail=true", patch, &vars); err != nil {
			return err
		}
		printEnvVars(os.Stdout, vars)
	}
	fmt.Println("\napplied on the next deploy; to apply now: shipo redeploy")
	return nil
}
