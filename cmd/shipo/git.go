package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const gitUsage = `shipo git connect OWNER/REPO [--branch BRANCH] [--dir FOLDER]
    deploy this service on every push to BRANCH (default: the repository's default branch);
    each pull request into it gets a preview at its own address. --dir: the service's folder in a monorepo.
shipo git disconnect    stop deploying on push`

func gitCmd(args []string) error {
	if len(args) == 0 {
		return errors.New(gitUsage)
	}
	switch args[0] {
	case "connect":
		return gitConnect(args[1:])
	case "disconnect":
		c, l, err := linked()
		if err != nil {
			return err
		}
		if err := c.do("DELETE", "/v1/services/"+l.ServiceID+"/git", nil, nil); err != nil {
			return err
		}
		fmt.Println("✓ pushes no longer deploy this service")
		return nil
	}
	return errors.New(gitUsage)
}

func gitConnect(args []string) error {
	fs := flag.NewFlagSet("git connect", flag.ExitOnError)
	branch := fs.String("branch", "", "branch to deploy (default: the repository's default branch)")
	dir := fs.String("dir", "", "the service's folder, in a monorepo")
	fs.Parse(reorder(fs, args))
	if fs.NArg() != 1 {
		return errors.New(gitUsage)
	}
	repo := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(fs.Arg(0), "https://"), "github.com/"), ".git")
	c, l, err := linked()
	if err != nil {
		return err
	}
	var app struct {
		ClientID   string `json:"clientId"`
		InstallURL string `json:"installUrl"`
	}
	if err := c.do("GET", "/v1/github/app", nil, &app); err != nil {
		return err
	}
	token, err := deviceLogin(app.ClientID)
	if err != nil {
		return err
	}
	var out struct {
		Repo, Branch string
		RootDir      string `json:"rootDir"`
		Deployment   deployment
	}
	err = c.do("PUT", "/v1/services/"+l.ServiceID+"/git",
		map[string]string{"repo": repo, "branch": *branch, "rootDir": *dir, "githubToken": token}, &out)
	if apiStatus(err) == 412 {
		fmt.Printf("→ install the Shipo app on %s, then run this command again:\n  %s\n", repo, app.InstallURL)
		openBrowser(app.InstallURL)
	}
	if err != nil {
		return err
	}
	fmt.Printf("✓ %s/%s follows github.com/%s (branch %s)\n", l.Project, l.Service, out.Repo, out.Branch)
	fmt.Printf("→ deploying %s %s\n", shortSHA(out.Deployment.CommitSHA), deref(out.Deployment.CommitMsg))
	return waitDeployment(c, l, out.Deployment.ID)
}

// deviceLogin signs the user in to GitHub with a one-time code (OAuth device flow) and returns a
// token that Shipo's API uses once, to check the user may push to the repository.
func deviceLogin(clientID string) (string, error) {
	var code struct {
		DeviceCode      string `json:"device_code"`
		UserCode        string `json:"user_code"`
		VerificationURI string `json:"verification_uri"`
		Interval        int    `json:"interval"`
		ExpiresIn       int    `json:"expires_in"`
	}
	if err := githubForm("https://github.com/login/device/code", url.Values{"client_id": {clientID}}, &code); err != nil {
		return "", err
	}
	if code.UserCode == "" {
		return "", errors.New("GitHub refused the sign-in: is Device Flow enabled in the app's settings?")
	}
	fmt.Printf("→ GitHub sign-in: open %s and enter the code  %s\n", code.VerificationURI, code.UserCode)
	openBrowser(code.VerificationURI)
	interval := time.Duration(max(code.Interval, 5)) * time.Second
	deadline := time.Now().Add(time.Duration(code.ExpiresIn) * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(interval)
		var tok struct {
			AccessToken string `json:"access_token"`
			Error       string `json:"error"`
		}
		err := githubForm("https://github.com/login/oauth/access_token", url.Values{
			"client_id": {clientID}, "device_code": {code.DeviceCode},
			"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"},
		}, &tok)
		if err != nil {
			return "", err
		}
		switch tok.Error {
		case "":
			fmt.Println("✓ signed in to GitHub")
			return tok.AccessToken, nil
		case "authorization_pending":
		case "slow_down":
			interval += 5 * time.Second
		default:
			return "", fmt.Errorf("GitHub sign-in: %s", tok.Error)
		}
	}
	return "", errors.New("GitHub sign-in timed out")
}

func githubForm(endpoint string, form url.Values, out any) error {
	req, _ := http.NewRequest("POST", endpoint, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(out)
}

func openBrowser(u string) {
	switch runtime.GOOS {
	case "darwin":
		exec.Command("open", u).Start()
	case "linux":
		exec.Command("xdg-open", u).Start()
	}
}

// shortSHA is a commit's first 7 characters ("" when there is none).
func shortSHA(sha *string) string {
	if sha == nil {
		return ""
	}
	return (*sha)[:min(7, len(*sha))]
}
