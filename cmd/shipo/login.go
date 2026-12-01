package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"time"
)

// browserLogin signs in through the console: it opens a session, shows its code and the page to
// approve it on, then waits for the token (10 minutes at most).
func browserLogin(api string) (string, error) {
	host, _ := os.Hostname()
	device := fmt.Sprintf("shipo CLI on %s (%s)", host, runtime.GOOS)
	var s struct {
		Code     string `json:"code"`
		Secret   string `json:"secret"`
		URL      string `json:"url"`
		Interval int    `json:"interval"`
	}
	if err := post(api+"/v1/cli/sessions", map[string]string{"device": device}, &s); err != nil {
		return "", fmt.Errorf("cannot start the login: %w", err)
	}
	fmt.Printf("Your code: %s\n", s.Code)
	fmt.Printf("Approve it in the console: %s\n", s.URL)
	openBrowser(s.URL)
	fmt.Print("Waiting for your approval…")
	every := time.Duration(max(s.Interval, 1)) * time.Second
	for deadline := time.Now().Add(10 * time.Minute); time.Now().Before(deadline); time.Sleep(every) {
		var out struct {
			Token  string `json:"token"`
			Status string `json:"status"`
			Error  string `json:"error"`
		}
		code, err := postStatus(api+"/v1/cli/sessions/"+s.Code+"/token", map[string]string{"secret": s.Secret}, &out)
		switch {
		case err != nil:
			continue // the network blinked: try again
		case code == 200 && out.Token != "":
			fmt.Println(" ✓")
			return out.Token, nil
		case code == 202:
			continue
		default:
			fmt.Println()
			if out.Error == "" {
				out.Error = http.StatusText(code)
			}
			return "", errors.New(out.Error)
		}
	}
	fmt.Println()
	return "", errors.New("no approval in 10 minutes: run shipo login again")
}

func post(url string, in, out any) error {
	code, err := postStatus(url, in, out)
	if err == nil && code >= 300 {
		err = fmt.Errorf("%s", http.StatusText(code))
	}
	return err
}

func postStatus(url string, in, out any) (int, error) {
	b, _ := json.Marshal(in)
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Post(url, "application/json", bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	return resp.StatusCode, json.NewDecoder(resp.Body).Decode(out)
}
