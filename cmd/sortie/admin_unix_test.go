//go:build unix

package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/hostaccess"
	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/storage/sqlite"
	"github.com/sortie-ai/sortie/internal/waittest"
)

const socketPassword = "correct horse battery staple"

type socketSortie struct {
	workflow string
	origin   string
	db       *sql.DB
	lastID   int64
	bearer   string
}

type socketEvent struct {
	action, actor, subject, detail string
}

func socketStartConfigured(t *testing.T) *socketSortie {
	t.Helper()
	// t.TempDir is too long for a socket path on macOS.
	dir, err := os.MkdirTemp("", "s")
	if err != nil {
		t.Fatalf("MkdirTemp() = %v, want nil", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Chdir(dir)
	t.Setenv(setupTokenEnv, "")
	if err := os.WriteFile(filepath.Join(dir, "issues.json"), []byte("[]"), 0o600); err != nil {
		t.Fatalf("WriteFile(issues.json) = %v, want nil", err)
	}
	s := &socketSortie{workflow: writeWorkflowFile(t, dir)}
	port := strconv.Itoa(freePort(t))
	s.origin = "http://127.0.0.1:" + port

	started := make(chan struct{})
	startupDone = func() { close(started) }
	t.Cleanup(func() { startupDone = nil })
	ctx, cancel := context.WithCancel(t.Context())
	exit := make(chan int, 1)
	var stdout, stderr lockedBuf
	go func() { exit <- run(ctx, []string{"--port", port, s.workflow}, &stdout, &stderr) }()
	t.Cleanup(func() {
		cancel()
		if code := waittest.Receive(t, exit, "run() exit code"); code != 0 {
			t.Errorf("run() = %d, want 0; log:\n%s", code, stderr.String())
		}
	})
	waittest.Until(t, func() error {
		select {
		case <-started:
			return nil
		case code := <-exit:
			exit <- code
			t.Fatalf("run() = %d before startup finished; log:\n%s", code, stderr.String())
		default:
		}
		return errors.New("startup has not finished")
	})
	previousWait := storeLockWait
	// With no wait for the store lock, a command that succeeds has gone
	// through the running process.
	storeLockWait = 0
	t.Cleanup(func() { storeLockWait = previousWait })

	file, err := sqlite.ResolveFile(filepath.Join(dir, ".sortie.db"), false)
	if err != nil {
		t.Fatalf("ResolveFile() = %v, want nil", err)
	}
	s.db, err = sql.Open("sqlite", fmt.Sprintf("%s?_pragma=busy_timeout(%d)", file, waittest.HangGuard.Milliseconds()))
	if err != nil {
		t.Fatalf("sql.Open(%q) = %v, want nil", file, err)
	}
	t.Cleanup(func() { _ = s.db.Close() })

	token, err := os.ReadFile(hostaccess.DirFor(file).SetupFilePath())
	if err != nil {
		t.Fatalf("reading the setup file = %v, want nil", err)
	}
	s.exchange(t, strings.TrimSpace(string(token)), "root-admin", http.StatusNoContent, "")
	return s
}

func (s *socketSortie) request(t *testing.T, method, path string, body map[string]string, wantStatus int, wantCode string, cookies ...*http.Cookie) []*http.Cookie {
	t.Helper()
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("Marshal() = %v, want nil", err)
		}
		payload = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(waittest.Context(t), method, s.origin+path, payload)
	if err != nil {
		t.Fatalf("NewRequest(%s %s) = %v, want nil", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	if s.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+s.bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s = %v, want nil", method, path, err)
	}
	defer resp.Body.Close() //nolint:errcheck // read below
	answer, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading %s %s = %v, want nil", method, path, err)
	}
	var envelope struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if wantCode != "" {
		if err := json.Unmarshal(answer, &envelope); err != nil {
			t.Fatalf("decoding %s %s = %v; body %q", method, path, err, answer)
		}
	}
	if resp.StatusCode != wantStatus || envelope.Error.Code != wantCode {
		t.Fatalf("%s %s = %d %q, want %d %q; body %q", method, path, resp.StatusCode, envelope.Error.Code, wantStatus, wantCode, answer)
	}
	return resp.Cookies()
}

func (s *socketSortie) exchange(t *testing.T, token, name string, wantStatus int, wantCode string) []*http.Cookie {
	t.Helper()
	body := map[string]string{"token": token, "password": socketPassword}
	if name != "" {
		body["name"] = name
	}
	return s.request(t, http.MethodPost, "/api/v1/auth/exchange", body, wantStatus, wantCode)
}

func (s *socketSortie) runCommand(t *testing.T, args ...string) string {
	t.Helper()
	args = append(args, s.workflow)
	var stdout, stderr bytes.Buffer
	if code := runAdmin(waittest.Context(t), args, &stdout, &stderr); code != 0 {
		t.Fatalf("runAdmin(%q) = %d, want 0; stderr: %s", args, code, stderr.String())
	}
	if want := "(a running Sortie uses it)"; !strings.Contains(stderr.String(), want) {
		t.Errorf("runAdmin(%q) stderr = %q, want to contain %q", args, stderr.String(), want)
	}
	return stdout.String()
}

func (s *socketSortie) newEvents(t *testing.T) []socketEvent {
	t.Helper()
	rows, err := s.db.QueryContext(waittest.Context(t),
		`SELECT e.id, e.action, COALESCE(a.name, e.actor, ''), COALESCE(p.name, ''), e.detail
		FROM audit_events e
		LEFT JOIN principals a ON a.id = e.actor
		LEFT JOIN principals p ON p.id = e.principal_id
		WHERE e.id > ? ORDER BY e.id`, s.lastID)
	if err != nil {
		t.Fatalf("reading audit_events = %v, want nil", err)
	}
	defer rows.Close() //nolint:errcheck // read-only query
	var events []socketEvent
	for rows.Next() {
		var e socketEvent
		if err := rows.Scan(&s.lastID, &e.action, &e.actor, &e.subject, &e.detail); err != nil {
			t.Fatalf("scanning audit_events = %v, want nil", err)
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("reading audit_events = %v, want nil", err)
	}
	return events
}

func (s *socketSortie) wantEvents(t *testing.T, step string, want ...socketEvent) {
	t.Helper()
	if got := s.newEvents(t); !slices.Equal(got, want) {
		t.Errorf("audit events of %s = %+v, want %+v", step, got, want)
	}
}

func TestAdminHostSocketUsers(t *testing.T) {
	s := socketStartConfigured(t)
	s.newEvents(t)

	created := s.runCommand(t, "user", "create", "--role", "viewer", "eve")
	if want := "eve has the role viewer.\n"; created != want {
		t.Errorf("user create stdout = %q, want %q", created, want)
	}
	s.wantEvents(t, "user create", socketEvent{action: storage.AuditPrincipalCreated, actor: storage.HostPrincipalID, subject: "eve", detail: "viewer"})

	link := s.runCommand(t, "user", "invite", "eve")
	path, token, found := strings.Cut(strings.TrimSuffix(link, "\n"), "#")
	if !found || !strings.HasPrefix(path, "/") {
		t.Fatalf("user invite stdout = %q, want a path with a token after #", link)
	}
	s.wantEvents(t, "user invite", socketEvent{action: storage.AuditSingleUseTokenIssued, actor: storage.HostPrincipalID, subject: "eve", detail: "invite"})

	session := s.exchange(t, token, "", http.StatusNoContent, "")
	s.request(t, http.MethodGet, "/api/v1/state", nil, http.StatusOK, "", session...)
	s.newEvents(t)

	s.bearer = strings.TrimSuffix(s.runCommand(t, "personal-token", "create", "--name", "ci", "eve"), "\n")
	s.request(t, http.MethodGet, "/api/v1/state", nil, http.StatusOK, "")
	_, row, _ := strings.Cut(s.runCommand(t, "personal-token", "list", "eve"), "\n")
	listed := strings.Fields(row)
	if len(listed) < 2 || listed[1] != "ci" {
		t.Fatalf("personal-token list row = %q, want the token named %q", row, "ci")
	}
	s.runCommand(t, "personal-token", "revoke", "eve", listed[0])
	s.request(t, http.MethodGet, "/api/v1/state", nil, http.StatusUnauthorized, "authentication_required")
	s.bearer = ""
	s.wantEvents(t, "personal-token create and revoke",
		socketEvent{action: storage.AuditAPITokenCreated, actor: storage.HostPrincipalID, subject: "eve"},
		socketEvent{action: storage.AuditAPITokenRevoked, actor: storage.HostPrincipalID, subject: "eve"})

	disabled := s.runCommand(t, "user", "disable", "eve")
	if want := "eve is disabled.\n"; disabled != want {
		t.Errorf("user disable stdout = %q, want %q", disabled, want)
	}
	s.wantEvents(t, "user disable", socketEvent{action: storage.AuditPrincipalDisabled, actor: storage.HostPrincipalID, subject: "eve"})
	s.request(t, http.MethodGet, "/api/v1/state", nil, http.StatusUnauthorized, "authentication_required", session...)
}

func TestAdminHostSocketRecovery(t *testing.T) {
	s := socketStartConfigured(t)
	result, err := s.db.ExecContext(waittest.Context(t),
		`UPDATE principals SET disabled_at = ? WHERE id IN (SELECT principal_id FROM role_bindings WHERE role = ?)`,
		time.Now().UTC().Format("2006-01-02T15:04:05.000000Z"), storage.RoleAdmin)
	if err != nil {
		t.Fatalf("disabling every administrator = %v, want nil", err)
	}
	if n, err := result.RowsAffected(); n != 1 || err != nil {
		t.Fatalf("disabled administrators = %d, %v, want 1, nil", n, err)
	}
	s.newEvents(t)

	link := s.runCommand(t, "setup-link")
	token, found := strings.CutPrefix(strings.TrimSuffix(link, "\n"), s.origin+"/ui/setup#")
	if !found {
		t.Fatalf("setup-link stdout = %q, want a link under %q", link, s.origin+"/ui/setup#")
	}
	s.wantEvents(t, "setup-link", socketEvent{action: storage.AuditSingleUseTokenIssued, actor: storage.HostPrincipalID, subject: "", detail: "setup"})

	s.exchange(t, token, "root-admin", http.StatusConflict, "user_name_taken")
	s.exchange(t, token, "new-admin", http.StatusNoContent, "")
	s.wantEvents(t, "exchange",
		socketEvent{action: storage.AuditSingleUseTokenExchanged, actor: "new-admin", subject: "new-admin", detail: "setup"},
		socketEvent{action: storage.AuditSignedIn, actor: "new-admin", subject: "new-admin"})

	session := s.request(t, http.MethodPost, "/api/v1/auth/sign-in",
		map[string]string{"name": "new-admin", "password": socketPassword}, http.StatusNoContent, "")
	s.request(t, http.MethodGet, "/api/v1/users", nil, http.StatusOK, "", session...)
}

func TestAdminAndStatsNameAnUnreadableDatabaseFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file of any mode")
	}
	workflow := setupRunDir(t)
	dbPath := filepath.Join(filepath.Dir(workflow), ".sortie.db")
	// An open writer in this process would share its -shm and hide the denial.
	stoppedStore(t, dbPath, true)
	file, err := sqlite.ResolveFile(dbPath, false)
	if err != nil {
		t.Fatalf("ResolveFile(%q) = %v, want nil", dbPath, err)
	}
	wantDenied := func(prefix, denied, effect string, args ...string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := run(waittest.Context(t), append(args, workflow), &stdout, &stderr)
		want := prefix + ": no permission to read " + denied + effect + ". Run this command as the account that runs Sortie, or as root."
		if code != 1 || !strings.Contains(stderr.String(), want) {
			t.Errorf("run(%q) = %d, stderr %q, want 1 and %q", args, code, stderr.String(), want)
		}
	}

	if err := os.Chmod(file, 0); err != nil {
		t.Fatalf("Chmod(%q) = %v, want nil", file, err)
	}
	wantDenied("sortie stats", file, "", "stats")
	wantDenied("sortie admin", file, ", so nothing changed", "admin", "user", "list")

	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatalf("Chmod(%q) = %v, want nil", file, err)
	}
	if err := os.WriteFile(file+"-shm", nil, 0); err != nil {
		t.Fatalf("WriteFile(%q) = %v, want nil", file+"-shm", err)
	}
	wantDenied("sortie stats", file+"-shm", "", "stats")

	if err := os.WriteFile(file, bytes.Repeat([]byte("plain text\n"), 50), 0o600); err != nil {
		t.Fatalf("WriteFile(%q) = %v, want nil", file, err)
	}
	for _, args := range [][]string{{"stats"}, {"admin", "user", "list"}} {
		var stdout, stderr bytes.Buffer
		code := run(waittest.Context(t), append(args, workflow), &stdout, &stderr)
		if code != 1 || !strings.Contains(stderr.String(), "file is not a database") {
			t.Errorf("run(%q) on a file that is no database = %d, stderr %q, want 1 and %q", args, code, stderr.String(), "file is not a database")
		}
	}
}
