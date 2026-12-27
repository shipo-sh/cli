package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPrintSnapshotBackups(t *testing.T) {
	defer func(l *time.Location) { time.Local = l }(time.Local)
	time.Local = time.UTC
	var st backupStatus
	body := `{"enabled":true,"method":"snapshot","backups":[
		{"name":"bk4","phase":"running","startedAt":"2026-12-13T09:12:00Z","kind":"manual"},
		{"name":"bk3","phase":"completed","startedAt":"2026-12-12T03:00:00Z","stoppedAt":"2026-12-12T03:00:40Z","kind":"daily","sizeBytes":2684354560,"expiresAt":"2027-01-11T03:00:00Z"},
		{"name":"bk2","phase":"failed","startedAt":"2026-12-11T03:00:00Z","kind":"daily","error":"snapshot: no space"}],
		"lastSuccessfulBackup":"2026-12-12T03:00:00Z"}`
	if err := json.Unmarshal([]byte(body), &st); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	printBackups(&out, "shop", st)
	want := `disk backups, each restored whole: shipo db restore shop --backup BACKUP (default: the latest)

bk4                  manual  running    2026-12-13 09:12             kept until deleted
bk3                  daily   completed  2026-12-12 03:00     2.5 GB  kept until 2027-01-11
bk2                  daily   failed     2026-12-11 03:00             snapshot: no space
`
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", out.String(), want)
	}

	out.Reset()
	printBackups(&out, "shop", backupStatus{Enabled: true, Method: "snapshot"})
	if !strings.Contains(out.String(), "no backup yet") || strings.Contains(out.String(), "restore point") {
		t.Errorf("empty: %s", out.String())
	}

	out.Reset()
	printBackups(&out, "main", backupStatus{Enabled: true, Method: "wal"})
	if !strings.HasPrefix(out.String(), "no restore point yet") {
		t.Errorf("postgres: %s", out.String())
	}
}

func TestCheckRestoreFlags(t *testing.T) {
	pg, my, rd := database{Slug: "main", Engine: "postgres"}, database{Slug: "shop", Engine: "mysql"}, database{Slug: "cache", Engine: "redis"}
	for _, c := range []struct {
		d          database
		to, backup string
		ok         bool
	}{
		{pg, "", "", true}, {pg, "2026-12-01T10:30:00Z", "", true}, {pg, "", "bk1", false},
		{my, "", "", true}, {my, "", "bk1", true}, {my, "2026-12-01T10:30:00Z", "", false},
		{rd, "2026-12-01T10:30:00Z", "bk1", false}, {rd, "", "bk1", true},
	} {
		if err := checkRestoreFlags(c.d, c.to, c.backup); (err == nil) != c.ok {
			t.Errorf("%s to=%q backup=%q: %v", c.d.Engine, c.to, c.backup, err)
		}
	}
}

// TestRestoreRefusedLocally: --to on a MySQL database stops before the API is asked to restore.
func TestRestoreRefusedLocally(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.URL.Path == "/v1/projects/p1/databases" {
			io.WriteString(w, `[{"id":"d1","slug":"shop","engine":"mysql","status":"ready"}]`)
			return
		}
		io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	t.Setenv("SHIPO_API", srv.URL)
	t.Setenv("SHIPO_TOKEN", "test")
	dir := t.TempDir()
	os.WriteFile(dir+"/.shipo.json", []byte(`{"project":"p1","service":"web","serviceId":"s1"}`), 0o644)
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	os.Chdir(dir)

	err := dbRestore([]string{"shop", "--to", "2026-12-01T10:30:00Z"})
	if err == nil || !strings.Contains(err.Error(), "use --backup") {
		t.Fatalf("got %v", err)
	}
	for _, c := range calls {
		if strings.HasPrefix(c, "POST") {
			t.Errorf("the API was asked: %v", calls)
		}
	}
}

// TestRestoreDeletedDatabaseCLI: shipo db trash lists the deleted databases, shipo db restore
// --deleted NAME asks the project's route (never the database routes) and follows the new one.
func TestRestoreDeletedDatabaseCLI(t *testing.T) {
	var calls []string
	var sent map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/projects/p1/databases/trash":
			io.WriteString(w, `[{"id":"b1","slug":"main","engine":"postgres","storageGb":2,"deletedAt":"2026-12-20T10:00:00Z","restoreUntil":"2027-01-19T10:00:00Z"}]`)
		case r.Method == "POST" && r.URL.Path == "/v1/projects/p1/databases/trash/main/restore":
			json.NewDecoder(r.Body).Decode(&sent)
			w.WriteHeader(201)
			io.WriteString(w, `{"id":"b2","slug":"main-back","engine":"postgres","status":"creating"}`)
		case r.Method == "GET" && r.URL.Path == "/v1/databases/b2":
			io.WriteString(w, `{"id":"b2","slug":"main-back","engine":"postgres","status":"ready"}`)
		default:
			w.WriteHeader(404)
			io.WriteString(w, `{"error":"not found"}`)
		}
	}))
	defer srv.Close()
	t.Setenv("SHIPO_API", srv.URL)
	t.Setenv("SHIPO_TOKEN", "test")
	dir := t.TempDir()
	os.WriteFile(dir+"/.shipo.json", []byte(`{"project":"p1","service":"web","serviceId":"s1"}`), 0o644)
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	os.Chdir(dir)

	var out bytes.Buffer
	if err := dbTrash(nil, &out); err != nil || !strings.Contains(out.String(), "main") || !strings.Contains(out.String(), "restore --deleted") {
		t.Fatalf("trash: %v %s", err, out.String())
	}
	out.Reset()
	printDeletedDatabases(&out, nil)
	if !strings.Contains(out.String(), "no deleted database") {
		t.Errorf("empty: %s", out.String())
	}
	if err := dbRestore([]string{"--deleted", "main", "--backup", "bk1"}); err == nil || !strings.Contains(err.Error(), "point in time") {
		t.Errorf("--backup: %v", err)
	}
	if err := dbRestore([]string{"--deleted", "main", "--to", "2026-12-20T09:00:00Z", "--name", "main-back"}); err != nil {
		t.Fatalf("restore: %v (%v)", err, calls)
	}
	if sent["name"] != "main-back" || sent["targetTime"] != "2026-12-20T09:00:00Z" {
		t.Errorf("sent %v", sent)
	}
	for _, c := range calls {
		if strings.HasPrefix(c, "POST /v1/databases/") {
			t.Errorf("a database route was asked: %v", calls)
		}
	}
}
