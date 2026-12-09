package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
)

// streamConn is the connection after the switch to a raw stream; it keeps the bytes the HTTP
// reader may already have buffered.
type streamConn struct {
	net.Conn
	r *bufio.Reader
}

func (s streamConn) Read(p []byte) (int, error) { return s.r.Read(p) }

// dialStream opens an API endpoint as a raw byte stream (Upgrade: shipo-stream).
func (c *client) dialStream(path string) (net.Conn, error) {
	u, err := url.Parse(c.api)
	if err != nil {
		return nil, err
	}
	host := u.Host
	var conn net.Conn
	if u.Scheme == "https" {
		if u.Port() == "" {
			host += ":443"
		}
		conn, err = tls.Dial("tcp", host, &tls.Config{ServerName: u.Hostname()})
	} else {
		if u.Port() == "" {
			host += ":80"
		}
		conn, err = net.Dial("tcp", host)
	}
	if err != nil {
		return nil, err
	}
	h := http.Header{}
	c.setAuth(h)
	h.Set("Upgrade", "shipo-stream")
	h.Set("Connection", "Upgrade")
	h.Set("User-Agent", "shipo-cli")
	fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\n", path, u.Host)
	h.Write(conn)
	io.WriteString(conn, "\r\n")
	r := bufio.NewReader(conn)
	resp, err := http.ReadResponse(r, nil)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		defer conn.Close()
		var e struct{ Error string }
		json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return nil, errors.New(e.Error)
	}
	return streamConn{conn, r}, nil
}

// interactive runs a terminal session: the local terminal is put in raw mode for its duration.
func interactive(c *client, path string) error {
	rows, cols := terminalSize()
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	nonce := randomNonce()
	conn, err := c.dialStream(fmt.Sprintf("%s%srows=%d&cols=%d&status=%s", path, sep, rows, cols, nonce))
	if err != nil {
		return err
	}
	defer conn.Close()
	if restore := rawTerminal(); restore != nil {
		defer restore()
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGTERM, syscall.SIGHUP)
		go func() { <-sig; restore(); os.Exit(1) }()
	}
	go io.Copy(conn, os.Stdin)
	out := &exitFilter{w: os.Stdout, marker: []byte("\x00\x00shipo-exit:" + nonce + ":")}
	io.Copy(out, conn)
	out.flush()
	if out.code != 0 {
		return exitStatus(out.code)
	}
	return nil
}

// exitStatus: the remote command failed with this code; shipo exits with it, saying nothing more.
type exitStatus int

func (e exitStatus) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

func randomNonce() string {
	b := make([]byte, 12)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// exitFilter passes the session's output through, except the trailer the API ends it with
// (marker, then the exit code and a newline), which it reads into code. An older API sends none:
// code stays 0. Bytes that might start the marker wait for the next ones (only after two NULs).
type exitFilter struct {
	w       io.Writer
	marker  []byte
	pending []byte
	tail    []byte // after the marker: the code, until its newline
	found   bool
	code    int
}

func (f *exitFilter) Write(p []byte) (int, error) {
	if f.found {
		f.tail = append(f.tail, p...)
		f.parse()
		return len(p), nil
	}
	f.pending = append(f.pending, p...)
	if i := bytes.Index(f.pending, f.marker); i >= 0 {
		if _, err := f.w.Write(f.pending[:i]); err != nil {
			return 0, err
		}
		f.found, f.tail, f.pending = true, append([]byte(nil), f.pending[i+len(f.marker):]...), nil
		f.parse()
		return len(p), nil
	}
	keep := 0 // the longest end of pending that could begin the marker
	for k := min(len(f.marker)-1, len(f.pending)); k > 0; k-- {
		if bytes.HasPrefix(f.marker, f.pending[len(f.pending)-k:]) {
			keep = k
			break
		}
	}
	if _, err := f.w.Write(f.pending[:len(f.pending)-keep]); err != nil {
		return 0, err
	}
	f.pending = append([]byte(nil), f.pending[len(f.pending)-keep:]...)
	return len(p), nil
}

func (f *exitFilter) parse() {
	if i := bytes.IndexByte(f.tail, '\n'); i >= 0 {
		f.code, _ = strconv.Atoi(string(f.tail[:i]))
	}
}

// flush writes what was held back when the stream ended without the trailer.
func (f *exitFilter) flush() {
	if !f.found && len(f.pending) > 0 {
		f.w.Write(f.pending)
		f.pending = nil
	}
}

func stdoutTerminal() bool {
	fi, err := os.Stdout.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func isTerminal() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func terminalSize() (int, int) {
	if !isTerminal() {
		return 0, 0
	}
	cmd := exec.Command("stty", "size")
	cmd.Stdin = os.Stdin
	out, err := cmd.Output()
	if err != nil {
		return 0, 0
	}
	f := strings.Fields(string(out))
	if len(f) != 2 {
		return 0, 0
	}
	r, _ := strconv.Atoi(f[0])
	cl, _ := strconv.Atoi(f[1])
	return r, cl
}

func rawTerminal() func() {
	if !isTerminal() {
		return nil
	}
	save := exec.Command("stty", "-g")
	save.Stdin = os.Stdin
	state, err := save.Output()
	if err != nil {
		return nil
	}
	raw := exec.Command("stty", "raw", "-echo")
	raw.Stdin = os.Stdin
	if raw.Run() != nil {
		return nil
	}
	return func() {
		r := exec.Command("stty", strings.TrimSpace(string(state)))
		r.Stdin = os.Stdin
		r.Run()
	}
}

func sshCmd(args []string) error {
	c, l, err := linked()
	if err != nil {
		return err
	}
	path := "/v1/services/" + l.ServiceID + "/ssh"
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) > 0 {
		path += "?cmd=" + url.QueryEscape(strings.Join(args, " "))
	}
	return interactive(c, path)
}

func dbShell(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: shipo db shell NAME")
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	d, err := findDatabase(c, l, args[0])
	if err != nil {
		return err
	}
	return interactive(c, "/v1/databases/"+d.ID+"/shell")
}

// dbConnect forwards a local port to the database, for desktop tools and local scripts.
func dbConnect(args []string) error {
	if len(args) < 1 {
		return errors.New("usage: shipo db connect NAME [PORT]")
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	d, err := findDatabase(c, l, args[0])
	if err != nil {
		return err
	}
	var cr map[string]string
	if err := c.do("GET", "/v1/databases/"+d.ID+"/credentials", nil, &cr); err != nil {
		return err
	}
	port := cr["port"]
	if len(args) > 1 {
		port = args[1]
	}
	ln, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		return fmt.Errorf("local port %s is busy: shipo db connect %s OTHER_PORT", port, args[0])
	}
	localURL := ""
	if u, err := url.Parse(cr["uri"]); err == nil {
		u.Host = "127.0.0.1:" + port
		localURL = u.String()
	}
	fmt.Printf("✓ %s (%s) is on 127.0.0.1:%s until you press Ctrl-C\n  %s\n", d.Slug, d.Engine, port, localURL)
	for {
		local, err := ln.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer local.Close()
			remote, err := c.dialStream("/v1/databases/" + d.ID + "/tunnel")
			if err != nil {
				fmt.Fprintln(os.Stderr, "✗", err)
				return
			}
			defer remote.Close()
			done := make(chan struct{}, 2)
			go func() { io.Copy(remote, local); done <- struct{}{} }()
			go func() { io.Copy(local, remote); done <- struct{}{} }()
			<-done
		}()
	}
}
