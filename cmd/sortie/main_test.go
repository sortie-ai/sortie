package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/hostaccess"
	"github.com/sortie-ai/sortie/internal/orchestrator"
	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/storage/sqlite"
	"github.com/sortie-ai/sortie/internal/waittest"
)

// runUntilStarted runs run() and cancels it once startup has finished. It
// fails t when startup does not finish within waittest.HangGuard.
func runUntilStarted(t *testing.T, args []string, stdout, stderr io.Writer, started ...func()) int {
	t.Helper()
	ctx, cancel := context.WithCancel(waittest.Context(t))
	defer cancel()
	startupDone = func() {
		defer cancel()
		for _, f := range started {
			f()
		}
	}
	defer func() { startupDone = nil }()
	code := run(ctx, args, stdout, stderr)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("run() did not finish startup within %v", waittest.HangGuard)
	}
	return code
}

func runUntilLogged(t *testing.T, args []string, stdout io.Writer, stderr *lockedBuf, want string) int {
	t.Helper()
	ctx, cancel := context.WithCancel(waittest.Context(t))
	defer cancel()
	exit := make(chan int, 1)
	go func() { exit <- run(ctx, args, stdout, stderr) }()
	waitForLog(t, stderr, want, exit)
	cancel()
	return waittest.Receive(t, exit, "run() exit code")
}

func waitForLog[T any](t *testing.T, log fmt.Stringer, want string, exited <-chan T) {
	t.Helper()
	waittest.Until(t, func() error {
		got := log.String()
		if strings.Contains(got, want) {
			return nil
		}
		select {
		case v := <-exited:
			t.Fatalf("exited with %v before the log held %q; log:\n%s", v, want, got)
		default:
		}
		return fmt.Errorf("log does not hold %q; log:\n%s", want, got)
	})
}

// minimalWorkflow returns a minimal valid WORKFLOW.md content that
// includes tracker (file) and agent (mock) config needed for the
// full startup sequence.
func minimalWorkflow() []byte {
	return []byte(`---
polling:
  interval_ms: 30000
tracker:
  kind: file
  api_key: "unused"
  active_states:
    - To Do
    - In Progress
  terminal_states:
    - Done
agent:
  kind: mock
file:
  path: issues.json
price_table:
  fetch: false
---
Do {{ .issue.title }}.
`)
}

// writeWorkflowFile creates a WORKFLOW.md in dir and returns its absolute path.
func writeWorkflowFile(t *testing.T, dir string) string {
	t.Helper()
	p := filepath.Join(dir, "WORKFLOW.md")
	if err := os.WriteFile(p, minimalWorkflow(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func writeIssuesFixture(t *testing.T, dir string) {
	t.Helper()
	issues := []map[string]any{
		{
			"id": "10001", "identifier": "PROJ-1",
			"title": "Test issue", "state": "To Do",
			"priority": 1, "labels": []string{},
			"comments": []any{}, "blocked_by": []any{},
		},
	}
	data, err := json.Marshal(issues)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "issues.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// freePort returns a TCP port number that is currently unbound on the
// loopback interface. There is an inherent race between the close and
// the subsequent Listen call in the code under test; this is acceptable
// for unit tests where contention is negligible.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("freePort: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close() //nolint:errcheck // best-effort close
	return port
}

// setupRunDir creates a temp directory with WORKFLOW.md and issues.json
// fixture, sets CWD to that directory, and returns the workflow path.
func setupRunDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	writeIssuesFixture(t, dir)
	return writeWorkflowFile(t, dir)
}

func TestRunVersion(t *testing.T) {
	var stdout, stderr bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	code := run(ctx, []string{"--version"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	out := stdout.String()
	if !strings.Contains(out, "sortie "+Version) {
		t.Errorf("stdout = %q, want to contain %q", out, "sortie "+Version)
	}
	if !strings.Contains(out, "commit:") {
		t.Errorf("stdout = %q, want to contain %q", out, "commit:")
	}
	if !strings.Contains(out, runtime.Version()) {
		t.Errorf("stdout = %q, want to contain %q", out, runtime.Version())
	}
}

func TestRunDumpVersion(t *testing.T) {
	var stdout, stderr bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	code := run(ctx, []string{"-dumpversion"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	got := strings.TrimSpace(stdout.String())
	if got != Version {
		t.Errorf("stdout = %q, want %q", got, Version)
	}
}

func TestRunDumpVersionOverridesVersion(t *testing.T) {
	var stdout, stderr bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	code := run(ctx, []string{"--version", "-dumpversion"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	got := strings.TrimSpace(stdout.String())
	if got != Version {
		t.Errorf("-dumpversion should take precedence; stdout = %q, want %q", got, Version)
	}
}

func TestRunVersionIgnoresWorkflowPath(t *testing.T) {
	var stdout, stderr bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	code := run(ctx, []string{"--version", "/nonexistent/workflow.md"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
}

func TestRunUnknownFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"--unknown"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if stderr.Len() == 0 {
		t.Error("stderr should contain error message")
	}
	if !strings.Contains(stderr.String(), "sortie:") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "sortie:")
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want empty on error", stdout.String())
	}
}

func TestRunTooManyArgs(t *testing.T) {
	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"a", "b"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "too many arguments") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "too many arguments")
	}
}

func TestRunNonexistentPath(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(waittest.Context(t), []string{"/nonexistent/workflow.md"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "sortie:") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "sortie:")
	}
}

func TestRunMissingDefaultWorkflow(t *testing.T) {
	t.Chdir(t.TempDir())

	var stdout, stderr bytes.Buffer
	code := run(waittest.Context(t), []string{}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "sortie:") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "sortie:")
	}
}

func TestRunValidWorkflowWithTimeout(t *testing.T) {
	wfPath := setupRunDir(t)

	var stdout, stderr bytes.Buffer
	code := runUntilStarted(t, []string{wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
}

func TestRunAlreadyCancelledContext(t *testing.T) {
	// With a pre-cancelled context, the DB open fails immediately.
	// The startup sequence correctly returns exit code 1.
	wfPath := setupRunDir(t)

	var stdout, stderr bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	code := run(ctx, []string{wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr: %s", code, stderr.String())
	}
}

func TestRunPortFlagLogged(t *testing.T) {
	wfPath := setupRunDir(t)
	port := freePort(t)

	var stdout, stderr bytes.Buffer
	code := runUntilStarted(t, []string{"--port", strconv.Itoa(port), wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "server_addr=") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "server_addr=")
	}
	if !strings.Contains(stderr.String(), "http server listening") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "http server listening")
	}
}

func seedPasswordSession(t *testing.T, dbPath string, idHash [sha256.Size]byte, lastUsed time.Time) {
	t.Helper()
	ctx := waittest.Context(t)
	store, err := sqlite.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("sqlite.Open(%q) = %v, want nil", dbPath, err)
	}
	defer store.Close() //nolint:errcheck // the writes are committed by then

	const hash = "$argon2id$v=19$m=19456,t=2,p=1$c2FsdA$dGFn"
	setup := storage.SingleUseToken{Hash: sha256.Sum256([]byte("setup")), Purpose: storage.PurposeSetup}
	admin := storage.Principal{ID: "admin-1", Kind: storage.PrincipalUser, Name: "admin"}
	session := storage.AuthSession{
		IDHash: idHash, PrincipalID: admin.ID, Method: "password",
		CreatedAt: lastUsed, LastUsedAt: lastUsed, ExpiresAt: lastUsed.Add(7 * 24 * time.Hour),
	}
	if err := errors.Join(
		store.Migrate(ctx),
		store.ReplaceSingleUseToken(ctx, setup, lastUsed, storage.Attribution{}),
		store.ExchangeSetupToken(ctx, setup.Hash, admin, hash, lastUsed),
		store.CreateAuthSession(ctx, session, hash, [sha256.Size]byte{}),
	); err != nil {
		t.Fatalf("seeding %q = %v, want nil", dbPath, err)
	}
}

func TestRunSessionUse(t *testing.T) {
	wfPath := setupRunDir(t)
	dbPath := filepath.Join(filepath.Dir(wfPath), ".sortie.db")
	idHash := sha256.Sum256([]byte("seeded-session"))
	seeded := time.Now().Add(-11 * time.Hour).UTC().Truncate(time.Microsecond)
	seedPasswordSession(t, dbPath, idHash, seeded)
	port := strconv.Itoa(freePort(t))

	useSession := func() {
		ctx := waittest.Context(t)
		states, err := sqlite.OpenReadOnly(ctx, dbPath)
		if err != nil {
			t.Errorf("sqlite.OpenReadOnly(%q) = %v, want nil", dbPath, err)
			return
		}
		defer states.Close() //nolint:errcheck // read-only handle
		lastUsed := func() time.Time {
			session, found, err := states.GetAuthSession(ctx, idHash, time.Now())
			if err != nil || !found {
				t.Errorf("GetAuthSession() = found %v, %v, want the seeded session", found, err)
			}
			return session.LastUsedAt
		}
		get := func(path string, header http.Header) {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+port+path, http.NoBody)
			if err != nil {
				t.Errorf("NewRequestWithContext(%q) = %v, want nil", path, err)
				return
			}
			req.Header = header
			req.AddCookie(&http.Cookie{Name: "sortie_session_" + port, Value: "seeded-session"})
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Errorf("GET %s = %v, want nil", path, err)
				return
			}
			resp.Body.Close() //nolint:errcheck,gosec // closing is what ends the event stream
			if resp.StatusCode != http.StatusOK {
				t.Errorf("GET %s status = %d, want %d", path, resp.StatusCode, http.StatusOK)
			}
		}

		get("/api/v1/state", http.Header{"Sortie-Automatic": {"1"}})
		get("/api/v1/state", http.Header{"Sortie-Automatic": {""}})
		get("/api/v1/events", http.Header{})
		if got := lastUsed(); !got.Equal(seeded) {
			t.Errorf("LastUsedAt after the automatic requests = %v, want %v", got, seeded)
		}

		before := time.Now().UTC().Truncate(time.Microsecond)
		get("/api/v1/state", http.Header{})
		if got, after := lastUsed(), time.Now().UTC(); got.Before(before) || got.After(after) {
			t.Errorf("LastUsedAt after GET /api/v1/state = %v, want between %v and %v", got, before, after)
		}
	}

	var stdout, stderr bytes.Buffer
	if code := runUntilStarted(t, []string{"--port", port, wfPath}, &stdout, &stderr, useSession); code != 0 {
		t.Fatalf("run() = %d, want 0; stderr: %s", code, stderr.String())
	}
}

func quickStartWorkflow(issuesPath, workspaceRoot string) []byte {
	return fmt.Appendf(nil, `---
tracker:
  kind: file
  project: DEMO
  active_states:
    - "To Do"
  handoff_state: "Done"

file:
  path: %s

agent:
  kind: mock
  max_turns: 2

polling:
  interval_ms: 500

workspace:
  root: %s
price_table:
  fetch: false
---

Fix the following issue.

**{{ .issue.identifier }}**: {{ .issue.title }}

{{ .issue.description }}
`, issuesPath, workspaceRoot)
}

// quickStartIssues returns issues.json content matching the
// https://docs.sortie-ai.com/getting-started/quick-start/ tutorial.
func quickStartIssues() []byte {
	return []byte(`[
  {
    "id": "1",
    "identifier": "DEMO-1",
    "title": "Add input validation to signup form",
    "description": "The signup form accepts empty email addresses. Add validation before submission.",
    "state": "To Do",
    "priority": 1
  },
  {
    "id": "2",
    "identifier": "DEMO-2",
    "title": "Fix off-by-one error in pagination",
    "description": "Page 2 repeats the last item from page 1. The offset calculation is wrong.",
    "state": "To Do",
    "priority": 2
  }
]`)
}

// TestQuickStartScenario is an integration test that exercises the exact
// workflow described in https://docs.sortie-ai.com/getting-started/quick-start/ end-to-end:
// two issues dispatched with mock agent, two turns each, handoff to "Done".
func TestQuickStartScenario(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	wsRoot := filepath.Join(dir, "workspaces")

	issuesPath := filepath.Join(dir, "issues.json")
	if err := os.WriteFile(issuesPath, quickStartIssues(), 0o644); err != nil {
		t.Fatal(err)
	}

	wfPath := filepath.Join(dir, "WORKFLOW.md")
	if err := os.WriteFile(wfPath, quickStartWorkflow(issuesPath, wsRoot), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout bytes.Buffer
	var stderr lockedBuf
	code := runUntilLogged(t, []string{wfPath}, &stdout, &stderr, `msg="tick completed" candidates=0`)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr:\n%s", code, stderr.String())
	}

	logs := stderr.String()

	checks := []struct {
		name   string
		substr string
	}{
		{"sortie started", `msg="sortie started"`},
		{"tick completed with 2 candidates", `msg="tick completed" candidates=2`},
		{"DEMO-1 session started", `msg="agent session started" issue_id=1 issue_identifier=DEMO-1`},
		{"DEMO-2 session started", `msg="agent session started" issue_id=2 issue_identifier=DEMO-2`},
		{"DEMO-1 turn 1 completed", `issue_identifier=DEMO-1 session_id=mock-session-001 turn_number=1`},
		{"DEMO-1 turn 2 completed", `issue_identifier=DEMO-1 session_id=mock-session-001 turn_number=2`},
		{"DEMO-2 turn 1 completed", `issue_identifier=DEMO-2 session_id=mock-session-001 turn_number=1`},
		{"DEMO-2 turn 2 completed", `issue_identifier=DEMO-2 session_id=mock-session-001 turn_number=2`},
		{"DEMO-1 worker exiting normally", `issue_identifier=DEMO-1 session_id=mock-session-001 exit_kind=normal`},
		{"DEMO-2 worker exiting normally", `issue_identifier=DEMO-2 session_id=mock-session-001 exit_kind=normal`},
		{"DEMO-1 handoff succeeded", `issue_identifier=DEMO-1 session_id=mock-session-001 handoff_state=Done`},
		{"DEMO-2 handoff succeeded", `issue_identifier=DEMO-2 session_id=mock-session-001 handoff_state=Done`},
		{"second tick finds zero candidates", `msg="tick completed" candidates=0`},
	}
	for _, c := range checks {
		if !strings.Contains(logs, c.substr) {
			t.Errorf("%s: expected log substring %q not found in output:\n%s", c.name, c.substr, logs)
		}
	}

	// .sortie.db must be created next to WORKFLOW.md.
	if _, err := os.Stat(filepath.Join(dir, ".sortie.db")); err != nil {
		t.Errorf("expected .sortie.db next to WORKFLOW.md: %v", err)
	}
}

// lockedBuf is a concurrency-safe bytes.Buffer for log capture in tests
// where background goroutines also write log output via slog.
type lockedBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (lb *lockedBuf) Write(p []byte) (int, error) {
	lb.mu.Lock()
	defer lb.mu.Unlock()
	return lb.buf.Write(p)
}

func (lb *lockedBuf) String() string {
	lb.mu.Lock()
	defer lb.mu.Unlock()
	return lb.buf.String()
}

func (e errWriter) Write(_ []byte) (int, error) { return 0, e.err }

func writeCustomWorkflowFile(t *testing.T, dir string, content []byte) string {
	t.Helper()
	p := filepath.Join(dir, "WORKFLOW.md")
	absPath, err := filepath.Abs(p)
	if err != nil {
		t.Fatalf("filepath.Abs(%q): %v", p, err)
	}
	if err := os.WriteFile(absPath, content, 0o644); err != nil {
		t.Fatal(err)
	}
	return absPath
}

// noTrackerKindWorkflow is a minimal workflow with active/terminal
// states set (to pass ValidateConfigForPromotion) but tracker.kind
// absent (to trigger the preflight check).
func noTrackerKindWorkflow() []byte {
	return []byte(`---
polling:
  interval_ms: 30000
tracker:
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: mock
---
Do {{ .issue.title }}.
`)
}

func TestRunSIGINTCleanShutdown(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SIGINT is not supported on Windows")
	}
	if os.Getenv("SORTIE_TEST_SIGINT_HELPER") == "1" {
		// This code runs as a subprocess when the parent test injects the
		// env var. signal.NotifyContext handles SIGINT by cancelling ctx,
		// which causes run() to shut down cleanly.
		dir := os.Getenv("SORTIE_TEST_SIGINT_DIR")
		wfPath := filepath.Join(dir, "WORKFLOW.md")
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		os.Exit(run(ctx, []string{wfPath}, os.Stdout, os.Stderr))
		return // unreachable, silences staticcheck
	}

	dir := t.TempDir()
	writeIssuesFixture(t, dir)
	writeWorkflowFile(t, dir)

	cmd := exec.Command(os.Args[0], "-test.run=TestRunSIGINTCleanShutdown", "-test.v")
	cmd.Env = append(os.Environ(),
		"SORTIE_TEST_SIGINT_HELPER=1",
		"SORTIE_TEST_SIGINT_DIR="+dir,
	)
	var subStderr lockedBuf
	cmd.Stdout = io.Discard
	cmd.Stderr = &subStderr

	if err := cmd.Start(); err != nil {
		t.Fatalf("cmd.Start: %v", err)
	}
	t.Cleanup(func() { cmd.Process.Kill() }) //nolint:errcheck // best-effort cleanup
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	waitForLog(t, &subStderr, "sortie started", done)

	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatalf("Signal(SIGINT): %v", err)
	}

	if waitErr := waittest.Receive(t, done, "subprocess exit after SIGINT"); waitErr != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](waitErr); ok {
			t.Errorf("subprocess exited with code %d after SIGINT, want 0; stderr:\n%s",
				exitErr.ExitCode(), subStderr.String())
		} else {
			t.Errorf("subprocess Wait: %v; stderr:\n%s", waitErr, subStderr.String())
		}
	}
}

// TestRunServerShutdownError covers the logger.Error("http server shutdown
// error", ...) branch that fires when srv.Shutdown returns an error because
// active connections are still open when the shutdown context expires.
//
// The test uses an incomplete HTTP request to hold a connection in the
// "active" state, preventing immediate shutdown, and a short
// serverShutdownTimeout override to make the context expire quickly.
func TestRunServerShutdownError(t *testing.T) {
	// No t.Parallel: mutates package-level serverShutdownTimeout.
	orig := serverShutdownTimeout
	serverShutdownTimeout = 50 * time.Millisecond
	t.Cleanup(func() { serverShutdownTimeout = orig })

	wfPath := setupRunDir(t)

	var stderr lockedBuf
	guard := waittest.Context(t)
	ctx, cancel := context.WithCancel(guard)
	defer cancel()

	port := strconv.Itoa(freePort(t))
	result := make(chan int, 1)
	go func() {
		result <- run(ctx, []string{"--port", port, wfPath}, io.Discard, &stderr)
	}()

	waitForLog(t, &stderr, "http server listening", result)
	_, after, _ := strings.Cut(stderr.String(), "addr=")
	// slog.TextHandler may quote string values (addr="host:port").
	addr := strings.Trim(strings.Fields(after)[0], `"`)

	// An incomplete request (no trailing \r\n\r\n) leaves the connection
	// waiting for the rest of its headers, so http.Server.Shutdown cannot
	// treat it as idle.
	var dialer net.Dialer
	connA, dialErr := dialer.DialContext(guard, "tcp", addr)
	if dialErr != nil {
		t.Fatalf("dial %s: %v", addr, dialErr)
	}
	defer connA.Close() //nolint:errcheck // best-effort cleanup
	//nolint:errcheck // test write; errors are unrecoverable here
	connA.Write([]byte("GET / HTTP/1.1\r\nHost: localhost\r\n"))

	// Serve tracks each accepted connection before it accepts the next, so
	// an answer to a second connection proves the first is already tracked.
	connB, dialErr := dialer.DialContext(guard, "tcp", addr)
	if dialErr != nil {
		t.Fatalf("dial %s: %v", addr, dialErr)
	}
	defer connB.Close() //nolint:errcheck // best-effort cleanup
	deadline, _ := guard.Deadline()
	if err := connB.SetDeadline(deadline); err != nil {
		t.Fatalf("SetDeadline: %v", err)
	}
	if _, err := io.WriteString(connB, "GET / HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatalf("write to %s: %v", addr, err)
	}
	if _, err := bufio.NewReader(connB).ReadString('\n'); err != nil {
		t.Fatalf("read status line from %s: %v; stderr:\n%s", addr, err, stderr.String())
	}

	cancel()

	// shutdown errors are logged but do not change the exit code.
	if code := waittest.Receive(t, result, "run() exit code"); code != 0 {
		t.Errorf("run() = %d, want 0 (shutdown error is non-fatal); stderr:\n%s",
			code, stderr.String())
	}

	if !strings.Contains(stderr.String(), "http server shutdown error") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "http server shutdown error")
	}
}

// TestRunReadOnlyWorkflowDir covers the sqlite.Open error path that
// fires when the database file cannot be created because the workflow
// directory has no write permission.
func TestRunReadOnlyWorkflowDir(t *testing.T) {
	// No t.Parallel: calls t.Chdir via setupRunDir, and mutates permissions.
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not enforce POSIX file permission bits")
	}
	if os.Getuid() == 0 {
		t.Skip("skipping: root bypasses filesystem permission checks")
	}

	workflowDir := t.TempDir()
	writeIssuesFixture(t, workflowDir)
	writeWorkflowFile(t, workflowDir)
	t.Chdir(workflowDir)

	// Make the directory read-only: traversable and readable, but no writes.
	// This prevents creating .sortie.db while still allowing the workflow
	// file and issues fixture to be read by the startup sequence.
	if err := os.Chmod(workflowDir, 0o555); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() {
		os.Chmod(workflowDir, 0o755) //nolint:errcheck // cleanup
	})

	var stdout, stderr bytes.Buffer
	wfPath := filepath.Join(workflowDir, "WORKFLOW.md")
	code := runUntilStarted(t, []string{wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1 (DB must not be created in read-only dir); stderr: %s",
			code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "failed to open database") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "failed to open database")
	}
}

func minimalWorkflowWithLogLevel(level string) []byte {
	return fmt.Appendf(nil, `---
polling:
  interval_ms: 30000
tracker:
  kind: file
  api_key: "unused"
  active_states:
    - To Do
    - In Progress
  terminal_states:
    - Done
agent:
  kind: mock
file:
  path: issues.json
logging:
  level: %s
price_table:
  fetch: false
---
Do {{ .issue.title }}.
`, level)
}

// writeWorkflowFileWithContent writes the given content as WORKFLOW.md
// in dir and returns its absolute path.
func writeWorkflowFileWithContent(t *testing.T, dir string, content []byte) string {
	t.Helper()
	p := filepath.Join(dir, "WORKFLOW.md")
	if err := os.WriteFile(p, content, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRunLogLevelDebug(t *testing.T) {
	wfPath := setupRunDir(t)

	var stdout, stderr bytes.Buffer
	code := runUntilStarted(t, []string{"--log-level", "debug", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "level=DEBUG") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "level=DEBUG")
	}
	if !strings.Contains(stderr.String(), "log_level=DEBUG") {
		t.Errorf("stderr = %q, want to contain %q (startup attr)", stderr.String(), "log_level=DEBUG")
	}
}

func TestRunLogLevelWarn(t *testing.T) {
	wfPath := setupRunDir(t)

	var stdout, stderr bytes.Buffer
	code := runUntilStarted(t, []string{"--log-level", "warn", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	// INFO-level startup line must be suppressed at warn level.
	if strings.Contains(stderr.String(), "level=INFO") {
		t.Errorf("stderr = %q, want no INFO lines at warn level", stderr.String())
	}
}

func TestRunLogLevelInvalid(t *testing.T) {
	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"--log-level", "bogus"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), `unknown log level "bogus"`) {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), `unknown log level "bogus"`)
	}
}

func TestRunLogLevelEmpty(t *testing.T) {
	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"--log-level", ""}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "unknown log level") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "unknown log level")
	}
}

func TestRunLogLevelFromExtension(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeIssuesFixture(t, dir)
	wfPath := writeWorkflowFileWithContent(t, dir, minimalWorkflowWithLogLevel("warn"))

	var stdout, stderr bytes.Buffer
	code := runUntilStarted(t, []string{wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	// INFO-level lines must be suppressed when extension sets warn.
	if strings.Contains(stderr.String(), "level=INFO") {
		t.Errorf("stderr = %q, want no INFO lines when logging.level=warn", stderr.String())
	}
}

func TestRunLogLevelFlagOverridesExtension(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeIssuesFixture(t, dir)
	// Extension requests error level; flag requests debug; flag must win.
	wfPath := writeWorkflowFileWithContent(t, dir, minimalWorkflowWithLogLevel("error"))

	var stdout, stderr bytes.Buffer
	code := runUntilStarted(t, []string{"--log-level", "debug", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "level=DEBUG") {
		t.Errorf("stderr = %q, want to contain %q (flag wins over extension)", stderr.String(), "level=DEBUG")
	}
}

func TestRunLogLevelExtensionInvalid(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeIssuesFixture(t, dir)
	wfPath := writeWorkflowFileWithContent(t, dir, minimalWorkflowWithLogLevel("bogus"))

	var stdout, stderr bytes.Buffer
	code := run(waittest.Context(t), []string{wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "unknown log level") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "unknown log level")
	}
}

func TestRunLogLevelDefault(t *testing.T) {
	wfPath := setupRunDir(t)

	var stdout, stderr bytes.Buffer
	// No --log-level flag and no extension; default is info.
	code := runUntilStarted(t, []string{wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "level=INFO") {
		t.Errorf("stderr = %q, want to contain INFO-level startup line", stderr.String())
	}
	// DEBUG-level lines must be absent at the default info level.
	if strings.Contains(stderr.String(), "level=DEBUG") {
		t.Errorf("stderr = %q, want no DEBUG lines at default info level", stderr.String())
	}
}

func TestRunLogLevelVersionIgnoredInvalid(t *testing.T) {
	var stdout, stderr bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// Version fast path must exit 0 even when --log-level is invalid.
	code := run(ctx, []string{"--version", "--log-level", "invalid"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (version fast path ignores invalid log level)", code)
	}
	if !strings.Contains(stdout.String(), "sortie "+Version) {
		t.Errorf("stdout = %q, want to contain %q", stdout.String(), "sortie "+Version)
	}
}

func TestRunLogLevelDumpVersionIgnoredInvalid(t *testing.T) {
	var stdout, stderr bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// -dumpversion fast path must exit 0 even when --log-level is invalid.
	code := run(ctx, []string{"-dumpversion", "--log-level", "invalid"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (-dumpversion fast path ignores invalid log level)", code)
	}
	got := strings.TrimSpace(stdout.String())
	if got != Version {
		t.Errorf("-dumpversion stdout = %q, want %q", got, Version)
	}
}

func TestRunExplicitPortServerAddr(t *testing.T) {
	// No t.Parallel: setupRunDir calls t.Chdir.
	wfPath := setupRunDir(t)
	port := freePort(t)

	var stdout, stderr bytes.Buffer
	code := runUntilStarted(t, []string{"--port", strconv.Itoa(port), wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	want := "server_addr=127.0.0.1:" + strconv.Itoa(port)
	if !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), want)
	}
}

func TestRunPortZeroDisablesServer(t *testing.T) {
	// No t.Parallel: setupRunDir calls t.Chdir.
	wfPath := setupRunDir(t)

	var stdout, stderr bytes.Buffer
	code := runUntilStarted(t, []string{"--port", "0", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	if strings.Contains(stderr.String(), "server_addr") {
		t.Errorf("stderr = %q, must not contain %q (server is disabled)", stderr.String(), "server_addr")
	}
}

func TestRunCustomHost(t *testing.T) {
	// No t.Parallel: setupRunDir calls t.Chdir.
	wfPath := setupRunDir(t)
	port := freePort(t)

	var stdout, stderr bytes.Buffer
	code := runUntilStarted(t, []string{"--host", "0.0.0.0", "--port", strconv.Itoa(port), wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	want := "server_addr=0.0.0.0:" + strconv.Itoa(port)
	if !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), want)
	}
}

func TestRunDefaultPortInUseImplicit(t *testing.T) {
	// No t.Parallel: binds port 7678; cannot run concurrently with other
	// tests that use the default HTTP server port.
	wfPath := setupRunDir(t)

	ln, err := net.Listen("tcp", "127.0.0.1:7678")
	if err != nil {
		t.Skipf("cannot pre-bind port 7678 (already in use); skipping implicit-port test: %v", err)
	}
	t.Cleanup(func() { ln.Close() }) //nolint:errcheck // best-effort cleanup

	var stdout, stderr bytes.Buffer
	code := runUntilStarted(t, []string{wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (graceful degradation on implicit default port); stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "http server listen failed; running without HTTP server") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "http server listen failed; running without HTTP server")
	}
}

func TestRunExplicitPortInUse(t *testing.T) {
	// No t.Parallel: setupRunDir calls t.Chdir.
	wfPath := setupRunDir(t)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	occupiedPort := ln.Addr().(*net.TCPAddr).Port
	t.Cleanup(func() { ln.Close() }) //nolint:errcheck // best-effort cleanup

	var stdout, stderr bytes.Buffer
	code := runUntilStarted(t, []string{"--port", strconv.Itoa(occupiedPort), wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "http server listen failed") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "http server listen failed")
	}
}

func TestRunInvalidHost(t *testing.T) {
	// No t.Parallel: setupRunDir calls t.Chdir.
	wfPath := setupRunDir(t)

	var stdout, stderr bytes.Buffer
	code := runUntilStarted(t, []string{"--host", "invalid", wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "not a valid IP address") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "not a valid IP address")
	}
}

func minimalWorkflowWithLogFormat(format string) []byte {
	return fmt.Appendf(nil, `---
polling:
  interval_ms: 30000
tracker:
  kind: file
  api_key: "unused"
  active_states:
    - To Do
    - In Progress
  terminal_states:
    - Done
agent:
  kind: mock
file:
  path: issues.json
logging:
  format: %s
price_table:
  fetch: false
---
Do {{ .issue.title }}.
`, format)
}

func TestRunLogFormatJSON(t *testing.T) {
	wfPath := setupRunDir(t)

	var stdout, stderr bytes.Buffer
	code := runUntilStarted(t, []string{"--log-format", "json", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}

	foundStarting := false
	for line := range strings.SplitSeq(stderr.String(), "\n") {
		if line == "" {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			t.Errorf("stderr line %q is not valid JSON: %v", line, err)
			continue
		}
		if obj["msg"] == "sortie starting" {
			foundStarting = true
			if obj["log_format"] != "json" {
				t.Errorf("sortie starting line: log_format = %v, want %q", obj["log_format"], "json")
			}
		}
	}
	if !foundStarting {
		t.Errorf("stderr does not contain a JSON line with msg=%q", "sortie starting")
	}
}

func TestRunLogFormatText(t *testing.T) {
	wfPath := setupRunDir(t)

	var stdout, stderr bytes.Buffer
	code := runUntilStarted(t, []string{"--log-format", "text", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "level=INFO") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "level=INFO")
	}
	for line := range strings.SplitSeq(stderr.String(), "\n") {
		if line != "" {
			if strings.HasPrefix(line, "{") {
				t.Errorf("first non-empty stderr line %q starts with '{', expected text format", line)
			}
			break
		}
	}
}

func TestRunLogFormatDefault(t *testing.T) {
	wfPath := setupRunDir(t)

	var stdout, stderr bytes.Buffer
	// No --log-format flag; default is text.
	code := runUntilStarted(t, []string{wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "level=INFO") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "level=INFO")
	}
	for line := range strings.SplitSeq(stderr.String(), "\n") {
		if line != "" {
			if strings.HasPrefix(line, "{") {
				t.Errorf("first non-empty stderr line %q starts with '{', want text format by default", line)
			}
			break
		}
	}
}

func TestRunLogFormatInvalid(t *testing.T) {
	var stdout, stderr bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	code := run(ctx, []string{"--log-format", "yaml"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), `unknown log format "yaml"`) {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), `unknown log format "yaml"`)
	}
}

func TestRunLogFormatEmpty(t *testing.T) {
	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"--log-format", ""}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "unknown log format") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "unknown log format")
	}
}

func TestRunLogFormatCaseInsensitive(t *testing.T) {
	wfPath := setupRunDir(t)

	var stdout, stderr bytes.Buffer
	code := runUntilStarted(t, []string{"--log-format", "JSON", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	for line := range strings.SplitSeq(stderr.String(), "\n") {
		if line == "" {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			t.Errorf("stderr line %q is not valid JSON: %v", line, err)
		}
	}
}

func TestRunLogFormatFromExtension(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeIssuesFixture(t, dir)
	wfPath := writeWorkflowFileWithContent(t, dir, minimalWorkflowWithLogFormat("json"))

	var stdout, stderr bytes.Buffer
	code := runUntilStarted(t, []string{wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	for line := range strings.SplitSeq(stderr.String(), "\n") {
		if line == "" {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			t.Errorf("stderr line %q is not valid JSON: %v", line, err)
		}
	}
}

func TestRunLogFormatFlagOverridesExtension(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeIssuesFixture(t, dir)
	// Extension requests json; flag requests text; flag must win.
	wfPath := writeWorkflowFileWithContent(t, dir, minimalWorkflowWithLogFormat("json"))

	var stdout, stderr bytes.Buffer
	code := runUntilStarted(t, []string{"--log-format", "text", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "level=INFO") {
		t.Errorf("stderr = %q, want to contain %q (flag wins over extension)", stderr.String(), "level=INFO")
	}
	for line := range strings.SplitSeq(stderr.String(), "\n") {
		if line != "" {
			if strings.HasPrefix(line, "{") {
				t.Errorf("first non-empty stderr line %q starts with '{', want text format (flag wins)", line)
			}
			break
		}
	}
}

func TestRunLogFormatExtensionInvalid(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeIssuesFixture(t, dir)
	wfPath := writeWorkflowFileWithContent(t, dir, minimalWorkflowWithLogFormat("yaml"))

	var stdout, stderr bytes.Buffer
	code := run(waittest.Context(t), []string{wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "unknown log format") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "unknown log format")
	}
}

func TestRunLogFormatExtensionNonStringType(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeIssuesFixture(t, dir)

	// YAML integer 42 decodes as int; resolveLogFormat must reject it.
	content := []byte(`---
polling:
  interval_ms: 30000
tracker:
  kind: file
  api_key: "unused"
  active_states:
    - To Do
    - In Progress
  terminal_states:
    - Done
agent:
  kind: mock
file:
  path: issues.json
logging:
  format: 42
---
Do {{ .issue.title }}.
`)
	wfPath := writeWorkflowFileWithContent(t, dir, content)

	var stdout, stderr bytes.Buffer
	code := run(waittest.Context(t), []string{wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "invalid logging.format") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "invalid logging.format")
	}
}

func TestRunShortHelp(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"-h"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run([-h]) = %d, want 0", code)
	}
	if stdout.Len() == 0 {
		t.Fatal("run([-h]) stdout is empty, want help text")
	}
	if !strings.Contains(stdout.String(), "Turn issue tracker tickets") {
		t.Errorf("run([-h]) stdout = %q, want to contain %q", stdout.String(), "Turn issue tracker tickets")
	}
	if stderr.Len() != 0 {
		t.Errorf("run([-h]) stderr = %q, want empty", stderr.String())
	}
}

func TestRunShortVersion(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"-V"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run([-V]) = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "sortie ") {
		t.Errorf("run([-V]) stdout = %q, want to contain %q", stdout.String(), "sortie ")
	}
	if !strings.Contains(stdout.String(), "commit:") {
		t.Errorf("run([-V]) stdout = %q, want to contain %q", stdout.String(), "commit:")
	}
	if stderr.Len() != 0 {
		t.Errorf("run([-V]) stderr = %q, want empty", stderr.String())
	}
}

func TestRunLongHelp(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"--help"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run([--help]) = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "Turn issue tracker tickets") {
		t.Errorf("run([--help]) stdout = %q, want to contain %q", stdout.String(), "Turn issue tracker tickets")
	}
	if stderr.Len() != 0 {
		t.Errorf("run([--help]) stderr = %q, want empty", stderr.String())
	}
}

// autoMergeWorkflowUnknownProvider returns a WORKFLOW.md with an unknown SCM
// provider, which should cause startup to fail with exit code 1.
func autoMergeWorkflowUnknownProvider(issuesPath, workspaceRoot string) []byte {
	return fmt.Appendf(nil, `---
tracker:
  kind: file
  project: DEMO
  active_states:
    - "To Do"
  handoff_state: Done

file:
  path: %s

agent:
  kind: mock
  max_turns: 1

polling:
  interval_ms: 500

workspace:
  root: %s

reactions:
  auto_merge:
    provider: nonexistent-scm
price_table:
  fetch: false
---

Fix issue {{ .issue.identifier }}.
`, issuesPath, workspaceRoot)
}

// autoMergeWorkflowMismatchedProviders returns a WORKFLOW.md where
// review_comments and auto_merge use different SCM providers, which should
// cause startup to fail with exit code 1.
func autoMergeWorkflowMismatchedProviders(issuesPath, workspaceRoot string) []byte {
	return fmt.Appendf(nil, `---
tracker:
  kind: file
  project: DEMO
  active_states:
    - "To Do"
  handoff_state: Done

file:
  path: %s

agent:
  kind: mock
  max_turns: 1

polling:
  interval_ms: 500

workspace:
  root: %s

reactions:
  review_comments:
    provider: github
  auto_merge:
    provider: nonexistent-scm
price_table:
  fetch: false
---

Fix issue {{ .issue.identifier }}.
`, issuesPath, workspaceRoot)
}

// ciFailureOnlyWorkflow returns a WORKFLOW.md configuring only
// reactions.ci_failure with a valid provider and no other SCM-backed
// reaction, so a successful startup demonstrates that a CI-only
// deployment constructs an SCM adapter on its own.
func ciFailureOnlyWorkflow(issuesPath, workspaceRoot string) []byte {
	return fmt.Appendf(nil, `---
tracker:
  kind: file
  project: DEMO
  active_states:
    - "To Do"
  handoff_state: Done

file:
  path: %s

agent:
  kind: mock
  max_turns: 1

polling:
  interval_ms: 500

workspace:
  root: %s

github:
  api_key: "unused"
  project: "acme/widgets"

reactions:
  ci_failure:
    provider: github
    max_retries: 2
    escalation: label
price_table:
  fetch: false
---

Fix issue {{ .issue.identifier }}.
`, issuesPath, workspaceRoot)
}

// ciFailureWorkflowMismatchedProviders returns a WORKFLOW.md where
// reactions.ci_failure and reactions.review_comments name different SCM
// providers, which should cause startup to fail with exit code 1 and
// name reactions.ci_failure among the conflicting kinds.
func ciFailureWorkflowMismatchedProviders(issuesPath, workspaceRoot string) []byte {
	return fmt.Appendf(nil, `---
tracker:
  kind: file
  project: DEMO
  active_states:
    - "To Do"
  handoff_state: Done

file:
  path: %s

agent:
  kind: mock
  max_turns: 1

polling:
  interval_ms: 500

workspace:
  root: %s

github:
  api_key: "unused"
  project: "acme/widgets"

reactions:
  review_comments:
    provider: gitlab
  ci_failure:
    provider: github
    max_retries: 2
    escalation: label
price_table:
  fetch: false
---

Fix issue {{ .issue.identifier }}.
`, issuesPath, workspaceRoot)
}

// TestRunCIFailureOnly_ConstructsSCMAdapter verifies that a WORKFLOW.md
// configuring only reactions.ci_failure with a valid provider constructs
// an SCM adapter and starts normally, rather than skipping SCM
// construction because no other SCM-backed reaction is active.
// No t.Parallel: calls t.Chdir.
func TestRunCIFailureOnly_ConstructsSCMAdapter(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	wsRoot := filepath.Join(dir, "workspaces")

	issuesPath := filepath.Join(dir, "issues.json")
	if err := os.WriteFile(issuesPath, quickStartIssues(), 0o644); err != nil {
		t.Fatal(err)
	}
	wfPath := writeCustomWorkflowFile(t, dir, ciFailureOnlyWorkflow(issuesPath, wsRoot))

	var offlineStdout, offlineStderr bytes.Buffer
	if code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &offlineStdout, &offlineStderr); code != 0 {
		t.Fatalf("run(validate) = %d, want 0; stderr:\n%s", code, offlineStderr.String())
	}
	var out validateOutput
	if err := json.Unmarshal(offlineStdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", offlineStdout.String(), err)
	}
	for _, key := range forgeCheckKeys {
		if d := diagWithCheck(out.Errors, key); d != nil {
			t.Errorf("validateOutput.Errors contains forge diagnostic %q = %v, want none", key, d)
		}
	}

	var stdout bytes.Buffer
	var stderr lockedBuf
	code := runUntilStarted(t, []string{wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr:\n%s", code, stderr.String())
	}

	logs := stderr.String()
	if !strings.Contains(logs, "CI feedback enabled") {
		t.Errorf(`expected "CI feedback enabled" in log, got:\n%s`, logs)
	}
	if strings.Contains(logs, "unknown SCM adapter kind") || strings.Contains(logs, "failed to construct SCM adapter") {
		t.Errorf("SCM adapter construction failed for a CI-only deployment; stderr:\n%s", logs)
	}
}

// TestRunCIFailure_MismatchedProviders verifies that reactions.ci_failure
// active alongside another active SCM-backed reaction naming a different
// provider fails startup with exit code 1, and the emitted error names
// reactions.ci_failure among the conflicting kinds.
// No t.Parallel: calls t.Chdir.
func TestRunCIFailure_MismatchedProviders(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	wsRoot := filepath.Join(dir, "workspaces")

	issuesPath := filepath.Join(dir, "issues.json")
	if err := os.WriteFile(issuesPath, quickStartIssues(), 0o644); err != nil {
		t.Fatal(err)
	}
	wfPath := writeCustomWorkflowFile(t, dir, ciFailureWorkflowMismatchedProviders(issuesPath, wsRoot))

	var offlineStdout, offlineStderr bytes.Buffer
	if code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &offlineStdout, &offlineStderr); code != 1 {
		t.Fatalf("run(validate) = %d, want 1; stderr:\n%s", code, offlineStderr.String())
	}
	var out validateOutput
	if err := json.Unmarshal(offlineStdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", offlineStdout.String(), err)
	}
	if d := diagWithCheck(out.Errors, "reactions.scm_provider_conflict"); d == nil {
		t.Fatalf("validateOutput.Errors = %v, want a diagnostic with check %q", out.Errors, "reactions.scm_provider_conflict")
	}

	var stdout bytes.Buffer
	var stderr lockedBuf
	code := runUntilStarted(t, []string{wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1 (mismatched providers); stderr:\n%s", code, stderr.String())
	}

	logs := stderr.String()
	if !strings.Contains(logs, "must use the same provider") {
		t.Errorf("expected 'must use the same provider' in error log, got:\n%s", logs)
	}
	if !strings.Contains(logs, "ci_failure") {
		t.Errorf("expected the conflicting kinds to name ci_failure, got:\n%s", logs)
	}
}

// TestRunAutoMerge_UnknownProvider verifies that an unknown SCM provider in
// reactions.auto_merge causes startup to fail with exit code 1.
// No t.Parallel: calls t.Chdir.
func TestRunAutoMerge_UnknownProvider(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	wsRoot := filepath.Join(dir, "workspaces")

	issuesPath := filepath.Join(dir, "issues.json")
	if err := os.WriteFile(issuesPath, quickStartIssues(), 0o644); err != nil {
		t.Fatal(err)
	}
	wfPath := writeCustomWorkflowFile(t, dir, autoMergeWorkflowUnknownProvider(issuesPath, wsRoot))

	var stdout bytes.Buffer
	var stderr lockedBuf
	// run() rejects the unknown SCM provider only after opening and
	// migrating the database, so the timeout must outlast a slow DB open
	// on a contended Windows runner. The startup error returns in
	// milliseconds once reached, so the wider budget is a hang-guard
	// only and never slows the happy path.
	code := runUntilStarted(t, []string{wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1 (unknown SCM provider); stderr:\n%s", code, stderr.String())
	}

	logs := stderr.String()
	if !strings.Contains(logs, "nonexistent-scm") {
		t.Errorf("expected provider name %q in error log, got:\n%s", "nonexistent-scm", logs)
	}
}

// TestRunAutoMerge_MismatchedProviders verifies that mismatched providers for
// review_comments and auto_merge causes startup to fail with exit code 1.
// No t.Parallel: calls t.Chdir.
func TestRunAutoMerge_MismatchedProviders(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	wsRoot := filepath.Join(dir, "workspaces")

	issuesPath := filepath.Join(dir, "issues.json")
	if err := os.WriteFile(issuesPath, quickStartIssues(), 0o644); err != nil {
		t.Fatal(err)
	}
	wfPath := writeCustomWorkflowFile(t, dir, autoMergeWorkflowMismatchedProviders(issuesPath, wsRoot))

	var stdout bytes.Buffer
	var stderr lockedBuf
	// run() rejects the mismatched providers only after opening and
	// migrating the database, so the timeout must outlast a slow DB open
	// on a contended Windows runner. The startup error returns in
	// milliseconds once reached, so the wider budget is a hang-guard
	// only and never slows the happy path.
	code := runUntilStarted(t, []string{wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1 (mismatched providers); stderr:\n%s", code, stderr.String())
	}

	logs := stderr.String()
	if !strings.Contains(logs, "must use the same provider") {
		t.Errorf("expected 'must use the same provider' in error log, got:\n%s", logs)
	}
}

// labelFixOnlyWorkflowUnknownProvider returns a WORKFLOW.md with a
// fix-only reactions.label_commands block (review_label disabled,
// fix_label set) that names an unregistered SCM provider.
func labelFixOnlyWorkflowUnknownProvider(issuesPath, workspaceRoot string) []byte {
	return fmt.Appendf(nil, `---
tracker:
  kind: file
  project: DEMO
  active_states:
    - "To Do"
  handoff_state: Done

file:
  path: %s

agent:
  kind: mock
  max_turns: 1

polling:
  interval_ms: 500

workspace:
  root: %s

reactions:
  label_commands:
    provider: nonexistent-scm
    review_label: ""
    fix_label: "sortie:fix"
price_table:
  fetch: false
---

Fix issue {{ .issue.identifier }}.
`, issuesPath, workspaceRoot)
}

// labelFixOnlyWorkflowMismatchedProviders returns a WORKFLOW.md where
// review_comments and a fix-only label_commands block (review_label
// disabled, fix_label set) use different SCM providers.
func labelFixOnlyWorkflowMismatchedProviders(issuesPath, workspaceRoot string) []byte {
	return fmt.Appendf(nil, `---
tracker:
  kind: file
  project: DEMO
  active_states:
    - "To Do"
  handoff_state: Done

file:
  path: %s

agent:
  kind: mock
  max_turns: 1

polling:
  interval_ms: 500

workspace:
  root: %s

reactions:
  review_comments:
    provider: github
  label_commands:
    provider: nonexistent-scm
    review_label: ""
    fix_label: "sortie:fix"
price_table:
  fetch: false
---

Fix issue {{ .issue.identifier }}.
`, issuesPath, workspaceRoot)
}

// TestLabelFixOnly_ConstructsSCMAdapter verifies that a fix-only
// label_commands configuration (empty review_label, non-empty fix_label)
// alone drives labelFixActive and the SCM-adapter construction attempt,
// proven by an unregistered provider failing at the same "unknown SCM
// adapter kind" gate a review- or auto_merge-driven configuration hits.
// No t.Parallel: calls t.Chdir.
func TestLabelFixOnly_ConstructsSCMAdapter(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	wsRoot := filepath.Join(dir, "workspaces")

	issuesPath := filepath.Join(dir, "issues.json")
	if err := os.WriteFile(issuesPath, quickStartIssues(), 0o644); err != nil {
		t.Fatal(err)
	}
	wfPath := writeCustomWorkflowFile(t, dir, labelFixOnlyWorkflowUnknownProvider(issuesPath, wsRoot))

	var stdout bytes.Buffer
	var stderr lockedBuf
	// run() rejects the unknown SCM provider only after opening and
	// migrating the database, so the timeout must outlast a slow DB open
	// on a contended Windows runner (see TestRunAutoMerge_UnknownProvider).
	code := runUntilStarted(t, []string{wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1 (unknown SCM adapter for fix-only label_commands); stderr:\n%s", code, stderr.String())
	}

	logs := stderr.String()
	if !strings.Contains(logs, "nonexistent-scm") {
		t.Errorf("expected provider name %q in error log, got:\n%s", "nonexistent-scm", logs)
	}
}

// TestLabelFixOnly_JoinsProviderConflictCheck verifies that a fix-only
// label_commands configuration also participates in the
// single-provider conflict check alongside another active SCM reaction.
// No t.Parallel: calls t.Chdir.
func TestLabelFixOnly_JoinsProviderConflictCheck(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	wsRoot := filepath.Join(dir, "workspaces")

	issuesPath := filepath.Join(dir, "issues.json")
	if err := os.WriteFile(issuesPath, quickStartIssues(), 0o644); err != nil {
		t.Fatal(err)
	}
	wfPath := writeCustomWorkflowFile(t, dir, labelFixOnlyWorkflowMismatchedProviders(issuesPath, wsRoot))

	var stdout bytes.Buffer
	var stderr lockedBuf
	code := runUntilStarted(t, []string{wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1 (mismatched providers); stderr:\n%s", code, stderr.String())
	}

	logs := stderr.String()
	if !strings.Contains(logs, "must use the same provider") {
		t.Errorf("expected 'must use the same provider' in error log, got:\n%s", logs)
	}
}

// labelCommandsBothLabelsEmptyRunWorkflow returns a WORKFLOW.md with a
// reactions.label_commands block naming a provider while both command
// labels are written as explicit empty strings, the one shape
// buildLabelCommandsConfig rejects at parse time.
func labelCommandsBothLabelsEmptyRunWorkflow(issuesPath, workspaceRoot string) []byte {
	return fmt.Appendf(nil, `---
tracker:
  kind: file
  project: DEMO
  active_states:
    - "To Do"
  handoff_state: Done

file:
  path: %s

agent:
  kind: mock
  max_turns: 1

polling:
  interval_ms: 500

workspace:
  root: %s

reactions:
  label_commands:
    provider: github
    review_label: ""
    fix_label: ""
---

Fix issue {{ .issue.identifier }}.
`, issuesPath, workspaceRoot)
}

// TestRunLabelCommandsBothLabelsEmpty_ConfigRejected verifies that a
// reactions.label_commands block naming a provider with both command
// labels written as explicit empty strings is refused by config parsing
// before run() reaches the SCM construction gate, and that no per-kind
// enablement record or gate diagnostic appears on stderr.
// No t.Parallel: calls t.Chdir.
func TestRunLabelCommandsBothLabelsEmpty_ConfigRejected(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	wsRoot := filepath.Join(dir, "workspaces")

	issuesPath := filepath.Join(dir, "issues.json")
	if err := os.WriteFile(issuesPath, quickStartIssues(), 0o644); err != nil {
		t.Fatal(err)
	}
	wfPath := writeCustomWorkflowFile(t, dir, labelCommandsBothLabelsEmptyRunWorkflow(issuesPath, wsRoot))

	var stdout bytes.Buffer
	var stderr lockedBuf
	code := runUntilStarted(t, []string{wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1 (label_commands both labels empty); stderr:\n%s", code, stderr.String())
	}

	logs := stderr.String()
	const wantErr = "config: reactions.label_commands: an active provider requires at least one non-empty command label"
	if !strings.Contains(logs, wantErr) {
		t.Errorf("expected %q in stderr, got:\n%s", wantErr, logs)
	}
	if strings.Contains(logs, "unknown SCM adapter kind") {
		t.Errorf("run reached the SCM construction gate despite the config-layer rejection; stderr:\n%s", logs)
	}
	for _, record := range []string{
		"review comment routing enabled",
		"auto_merge reaction enabled",
		"bot review routing enabled",
		"merge conflict reaction enabled",
		"label review reaction enabled",
		"label fix reaction enabled",
		"merge completion reaction enabled",
	} {
		if strings.Contains(logs, record) {
			t.Errorf("run logged %q despite the config-layer rejection; stderr:\n%s", record, logs)
		}
	}
}

// fiveKindsWiringWorkflow returns a WORKFLOW.md activating
// reactions.review_comments, reactions.bot_review,
// reactions.merge_conflicts, reactions.merge_completion, and a
// review-only reactions.label_commands block (fix_label disabled), all
// on the registered "github" provider, with no reactions.auto_merge
// block, so none of the case's five reactions reaches an outbound scope
// preflight.
func fiveKindsWiringWorkflow(issuesPath, workspaceRoot string) []byte {
	return fmt.Appendf(nil, `---
tracker:
  kind: file
  project: DEMO
  active_states:
    - "To Do"
  handoff_state: Handoff
  terminal_states:
    - "Done"
    - "Rejected"

file:
  path: %s

agent:
  kind: mock
  max_turns: 1

polling:
  interval_ms: 500

workspace:
  root: %s

github:
  api_key: "unused"
  project: "acme/widgets"

reactions:
  review_comments:
    provider: github
  bot_review:
    provider: github
  merge_conflicts:
    provider: github
  merge_completion:
    provider: github
    target_state: Done
  label_commands:
    provider: github
    review_label: "sortie:review"
    fix_label: ""
price_table:
  fetch: false
---

Fix issue {{ .issue.identifier }}.
`, issuesPath, workspaceRoot)
}

// TestRunFiveKindsWiring_AllEnablementRecordsLogged verifies that
// review_comments, bot_review, merge_conflicts, merge_completion, and a
// review-only label_commands block, all naming the same registered
// provider, each construct their reaction config and log their
// enablement record, and that startup exits 0. auto_merge and the
// label-fix command are excluded: their startup preflights reach the
// forge over HTTP and no in-repo fixture serves that call.
// No t.Parallel: calls t.Chdir.
func TestRunFiveKindsWiring_AllEnablementRecordsLogged(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	wsRoot := filepath.Join(dir, "workspaces")

	issuesPath := filepath.Join(dir, "issues.json")
	if err := os.WriteFile(issuesPath, quickStartIssues(), 0o644); err != nil {
		t.Fatal(err)
	}
	wfPath := writeCustomWorkflowFile(t, dir, fiveKindsWiringWorkflow(issuesPath, wsRoot))

	var stdout bytes.Buffer
	var stderr lockedBuf
	code := runUntilStarted(t, []string{wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr:\n%s", code, stderr.String())
	}

	logs := stderr.String()
	for _, record := range []string{
		"review comment routing enabled",
		"bot review routing enabled",
		"merge conflict reaction enabled",
		"merge completion reaction enabled",
		"label review reaction enabled",
	} {
		if !strings.Contains(logs, record) {
			t.Errorf("expected %q in log, got:\n%s", record, logs)
		}
	}
}

// TestHandleSignals pins what a repeated interrupt does: the first
// signal reports shutdown and closes nothing, the second closes the
// abandon channel, and a third neither panics nor closes it again.
// Without the third-signal case a later refactor could reintroduce a
// double close, which panics in the goroutine and takes the process down
// during the very shutdown the operator asked to hurry.
func TestHandleSignals(t *testing.T) {
	sink := &lockedBuf{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(sink, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	sigCh := make(chan os.Signal, 3)
	abandon := make(chan struct{})
	done := make(chan struct{})
	go func() {
		handleSignals(sigCh, abandon)
		close(done)
	}()

	sigCh <- syscall.SIGINT
	waitForLog(t, sink, "initiating shutdown", done)
	select {
	case <-abandon:
		t.Fatal("handleSignals() closed the abandon channel on the first signal, want it left open")
	default:
	}

	sigCh <- syscall.SIGINT
	waitForLog(t, sink, "abandoning in-flight shutdown work", done)
	waittest.Receive(t, abandon, "abandon channel closing after the second signal")

	sigCh <- syscall.SIGTERM
	close(sigCh)
	waittest.Receive(t, done, "handleSignals() return after sigCh closed")

	if got := strings.Count(sink.String(), "abandoning in-flight shutdown work"); got != 1 {
		t.Errorf("handleSignals() logged the abandon warning %d times, want 1", got)
	}
}

func TestOnceExitCode(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		res  orchestrator.OnceResult
		want int
	}{
		"settled":                          {orchestrator.OnceResult{Issues: 1}, 0},
		"interrupted":                      {orchestrator.OnceResult{Interrupted: true}, 2},
		"poll failed":                      {orchestrator.OnceResult{PollFailed: true}, 1},
		"interrupted outranks poll failed": {orchestrator.OnceResult{Interrupted: true, PollFailed: true}, 2},
		"work did not succeed":             {orchestrator.OnceResult{Issues: 1, NotSucceeded: []string{"PROJ-1"}}, 2},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := onceExitCode(tt.res); got != tt.want {
				t.Errorf("onceExitCode(%+v) = %d, want %d", tt.res, got, tt.want)
			}
		})
	}
}

func appendRunOutcomeHook(path string) string {
	if runtime.GOOS == "windows" {
		// exec escapes an embedded quote as \", which cmd.exe keeps literally,
		// so a quoted redirection target becomes an invalid file name.
		return `echo %SORTIE_RUN_OUTCOME%>> ` + path
	}
	return `echo "$SORTIE_RUN_OUTCOME" >> "` + path + `"`
}

func TestRunOnce(t *testing.T) {
	tests := []struct {
		name        string
		agent       string
		wantCode    int
		wantOutcome string
	}{
		{name: "succeeding session", agent: "agent:\n  kind: mock", wantCode: 0, wantOutcome: "succeeded"},
		{name: "failing session", agent: "agent:\n  kind: mock\n  max_sessions: 1\n  max_retry_backoff_ms: 50\nmock:\n  turn_outcomes: [failed]", wantCode: 2, wantOutcome: "failed"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeIssuesFixture(t, dir)
			workflow := fmt.Sprintf(`---
tracker:
  kind: file
  active_states: [To Do]
  handoff_state: In Review
file:
  path: %[1]s/issues.json
%[2]s
workspace:
  root: %[1]s/workspaces
hooks:
  after_run: '%[3]s'
price_table:
  fetch: false
---
Do {{ .issue.title }}.
`, dir, tt.agent, appendRunOutcomeHook(filepath.Join(dir, "outcomes.txt")))
			wfPath := writeCustomWorkflowFile(t, dir, []byte(workflow))
			var stderr lockedBuf

			resultPath := filepath.Join(dir, "result.json")
			code := run(waittest.Context(t), []string{"--once", "--once-result", resultPath, "--port", "0", wfPath}, io.Discard, &stderr)

			recorded, _ := os.ReadFile(filepath.Join(dir, "outcomes.txt"))
			if got := strings.TrimSpace(string(recorded)); code != tt.wantCode || got != tt.wantOutcome {
				t.Errorf("run(--once) = %d with after_run outcome %q, want %d and %q; stderr:\n%s", code, got, tt.wantCode, tt.wantOutcome, stderr.String())
			}
			raw, err := os.ReadFile(resultPath)
			if err != nil {
				t.Fatalf("run(--once) result file: %v; stderr:\n%s", err, stderr.String())
			}
			var result map[string][]map[string]string
			if err := json.Unmarshal(raw, &result); err != nil {
				t.Fatalf("decoding result file %s: %v", raw, err)
			}
			want := map[string]string{"identifier": "PROJ-1", "outcome": tt.wantOutcome}
			if !slices.ContainsFunc(result["issues"], func(entry map[string]string) bool { return maps.Equal(entry, want) }) {
				t.Errorf("run(--once) result file = %s, want an issues entry %v", raw, want)
			}
		})
	}
}

func setupTerminal(t *testing.T) {
	t.Helper()
	original := isTerminal
	isTerminal = func(io.Writer) bool { return true }
	t.Cleanup(func() { isTerminal = original })
}

func setupFileOf(t *testing.T, dbPath string) string {
	t.Helper()
	file, err := sqlite.ResolveFile(dbPath, false)
	if err != nil {
		t.Fatalf("ResolveFile(%q): %v", dbPath, err)
	}
	return hostaccess.DirFor(file).SetupFilePath()
}

func setupReadToken(t *testing.T, dbPath string) string {
	t.Helper()
	content, err := os.ReadFile(setupFileOf(t, dbPath))
	if err != nil {
		t.Fatalf("read the setup file: %v", err)
	}
	token, ok := strings.CutSuffix(string(content), "\n")
	if !ok || token == "" {
		t.Fatalf("setup file = %q, want a token and a newline", content)
	}
	return token
}

func setupDB(t *testing.T, dbPath string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("sql.Open(%q): %v", dbPath, err)
	}
	t.Cleanup(func() { db.Close() }) //nolint:errcheck // test teardown
	return db
}

func setupExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(waittest.Context(t), query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func setupString(t *testing.T, db *sql.DB, query string) string {
	t.Helper()
	var got string
	if err := db.QueryRowContext(waittest.Context(t), query).Scan(&got); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return got
}

func setupIdentityRecords(t *testing.T, db *sql.DB) string {
	t.Helper()
	return setupString(t, db, `SELECT
		COALESCE((SELECT group_concat(token_hash || ' ' || purpose || ' ' || expires_at || ' ' || used_at, ';')
			FROM (SELECT * FROM single_use_tokens ORDER BY token_hash)), '')
		|| ' | ' ||
		COALESCE((SELECT group_concat(id || ' ' || action, ';') FROM (SELECT * FROM audit_events ORDER BY id)), '')`)
}

func setupMarkerStore(t *testing.T, dbPath string) {
	t.Helper()
	store, err := sqlite.Open(waittest.Context(t), dbPath)
	if err != nil {
		t.Fatalf("sqlite.Open(%q): %v", dbPath, err)
	}
	defer store.Close() //nolint:errcheck // test setup
	if err := store.Migrate(waittest.Context(t)); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	setupExec(t, setupDB(t, dbPath), `UPDATE auth_state SET legacy_trust = 1`)
}

func setupServe(t *testing.T, wfPath string, port int, stderr *lockedBuf, ready string) {
	t.Helper()
	ctx, cancel := context.WithCancel(waittest.Context(t))
	done := make(chan struct{})
	var code int
	go func() {
		defer close(done)
		code = run(ctx, []string{"--port", strconv.Itoa(port), wfPath}, io.Discard, stderr)
	}()
	t.Cleanup(func() {
		cancel()
		waittest.Receive(t, done, "run() return")
		if code != 0 {
			t.Errorf("run(%q) = %d, want 0; stderr:\n%s", wfPath, code, stderr.String())
		}
	})
	waitForLog(t, stderr, ready, done)
}

func setupStatus(t *testing.T, method string, port int, path, body string) int {
	t.Helper()
	url := "http://127.0.0.1:" + strconv.Itoa(port) + path
	request, err := http.NewRequestWithContext(waittest.Context(t), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest(%s %s): %v", method, url, err)
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	response.Body.Close() //nolint:errcheck // only the status is read
	return response.StatusCode
}

func TestRunSetupKeepsTheTokenSecret(t *testing.T) {
	const setupRecord = "no administrator exists; put the token from the setup file"

	t.Run("standard error is no terminal", func(t *testing.T) {
		wfPath := setupRunDir(t)
		dbPath := filepath.Join(filepath.Dir(wfPath), ".sortie.db")
		t.Setenv(setupTokenEnv, "")

		var stdout, stderr lockedBuf
		code := runUntilStarted(t, []string{"--log-level", "debug", "--port", strconv.Itoa(freePort(t)), wfPath}, &stdout, &stderr)

		if code != 0 {
			t.Fatalf("run() = %d, want 0; stderr:\n%s", code, stderr.String())
		}
		token := setupReadToken(t, dbPath)
		if !strings.Contains(stderr.String(), setupRecord) {
			t.Fatalf("stderr = %s, want the record %q", stderr.String(), setupRecord)
		}
		if strings.Contains(stderr.String(), token) || strings.Contains(stdout.String(), token) {
			t.Errorf("run() output holds the setup token %q; stdout:\n%s\nstderr:\n%s", token, stdout.String(), stderr.String())
		}
		if runtime.GOOS == "windows" {
			return
		}
		setupFile := setupFileOf(t, dbPath)
		for path, want := range map[string]os.FileMode{filepath.Dir(setupFile): 0o700, setupFile: 0o600} {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatalf("Stat(%q): %v", path, err)
			}
			if got := info.Mode().Perm(); got != want {
				t.Errorf("mode of %q = %o, want %o", path, got, want)
			}
		}
		if got := filepath.Base(filepath.Dir(setupFile)); got != ".sortie" {
			t.Errorf("directory of the setup file = %q, want %q", got, ".sortie")
		}
	})

	t.Run("standard error is a terminal", func(t *testing.T) {
		wfPath := setupRunDir(t)
		dbPath := filepath.Join(filepath.Dir(wfPath), ".sortie.db")
		t.Setenv(setupTokenEnv, "")
		setupTerminal(t)
		port := strconv.Itoa(freePort(t))

		var stdout, stderr lockedBuf
		code := runUntilStarted(t, []string{"--log-level", "debug", "--port", port, wfPath}, &stdout, &stderr)

		if code != 0 {
			t.Fatalf("run() = %d, want 0; stderr:\n%s", code, stderr.String())
		}
		token := setupReadToken(t, dbPath)
		printed := "\nNo administrator exists. Create one with this link. It works once, and the next start replaces it.\n" +
			"http://127.0.0.1:" + port + "/ui/setup#" + token + "\n"
		if !strings.Contains(stderr.String(), printed) {
			t.Errorf("stderr = %s, want it to hold %q", stderr.String(), printed)
		}
		if got := strings.Count(stderr.String()+stdout.String(), token); got != 1 {
			t.Errorf("run() output holds the setup token %d times, want 1; stderr:\n%s", got, stderr.String())
		}
	})
}

func TestIsTerminalDeniesWhatIsNoTerminal(t *testing.T) {
	t.Parallel()

	read, write, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe(): %v", err)
	}
	t.Cleanup(func() {
		read.Close()  //nolint:errcheck // test teardown
		write.Close() //nolint:errcheck // test teardown
	})
	regular, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatalf("os.Create: %v", err)
	}
	t.Cleanup(func() { regular.Close() }) //nolint:errcheck // test teardown
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open %s: %v", os.DevNull, err)
	}
	t.Cleanup(func() { null.Close() }) //nolint:errcheck // test teardown

	for name, file := range map[string]*os.File{"pipe": write, "regular file": regular, os.DevNull: null} {
		if isTerminal(file) {
			t.Errorf("isTerminal(%s) = true, want false", name)
		}
	}
}

func TestRunSetupChosenToken(t *testing.T) {
	shortestAccepted := "Aa0-._+/=" + strings.Repeat("k", 23)

	t.Run("accepted", func(t *testing.T) {
		wfPath := setupRunDir(t)
		dbPath := filepath.Join(filepath.Dir(wfPath), ".sortie.db")
		t.Setenv(setupTokenEnv, shortestAccepted)
		setupTerminal(t)
		port := strconv.Itoa(freePort(t))

		var stderr lockedBuf
		code := runUntilStarted(t, []string{"--port", port, wfPath}, io.Discard, &stderr, func() {
			if value, present := os.LookupEnv(setupTokenEnv); present {
				t.Errorf("%s = %q once the start is done, want it unset", setupTokenEnv, value)
			}
		})

		if code != 0 {
			t.Fatalf("run() = %d, want 0; stderr:\n%s", code, stderr.String())
		}
		if got := setupReadToken(t, dbPath); got != shortestAccepted {
			t.Errorf("token in the setup file = %q, want %q", got, shortestAccepted)
		}
		printed := " It works once.\nhttp://127.0.0.1:" + port + "/ui/setup#" + shortestAccepted + "\n"
		if !strings.Contains(stderr.String(), printed) {
			t.Errorf("stderr = %s, want it to hold %q", stderr.String(), printed)
		}
	})

	t.Run("one character too short", func(t *testing.T) {
		wfPath := setupRunDir(t)
		short := shortestAccepted[:31]
		t.Setenv(setupTokenEnv, short)

		var stdout, stderr lockedBuf
		code := runUntilStarted(t, []string{"--port", strconv.Itoa(freePort(t)), wfPath}, &stdout, &stderr)

		if code != 1 {
			t.Errorf("run() = %d, want 1; stderr:\n%s", code, stderr.String())
		}
		if strings.Contains(stdout.String()+stderr.String(), short) {
			t.Errorf("run() output holds the refused value %q; stderr:\n%s", short, stderr.String())
		}
	})
}

func TestRunSetupOnTwoStoresInOneDirectory(t *testing.T) {
	wfPath := setupRunDir(t)
	dir := filepath.Dir(wfPath)
	t.Setenv(setupTokenEnv, "")
	coordinators := []struct {
		db     string
		port   int
		stderr lockedBuf
	}{{db: "first.db"}, {db: "second.db"}}

	for i := range coordinators {
		c := &coordinators[i]
		workflow := bytes.Replace(minimalWorkflow(), []byte("---\n"), []byte("---\ndb_path: "+c.db+"\n"), 1)
		path := filepath.Join(dir, c.db+".md")
		if err := os.WriteFile(path, workflow, 0o644); err != nil {
			t.Fatalf("WriteFile(%q): %v", path, err)
		}
		c.port = freePort(t)
		setupServe(t, path, c.port, &c.stderr, "no administrator exists")
	}

	for i := range coordinators {
		c := &coordinators[i]
		token := setupReadToken(t, filepath.Join(dir, c.db))
		body := fmt.Sprintf(`{"token":%q,"name":"root","password":"correct horse battery staple"}`, token)

		got := setupStatus(t, http.MethodPost, c.port, "/api/v1/auth/exchange", body)

		if got != http.StatusNoContent {
			t.Errorf("exchange at the port of %s = %d, want %d", c.db, got, http.StatusNoContent)
		}
	}
}

func TestRunServesWithoutCredential(t *testing.T) {
	tests := []struct {
		name          string
		workflowKeys  string
		marker        bool
		wantSetupFile bool
	}{
		{name: "store with the legacy-trust marker", marker: true},
		{name: "new store with trust_network", workflowKeys: "server:\n  trust_network: true\n", wantSetupFile: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wfPath := setupRunDir(t)
			dbPath := filepath.Join(filepath.Dir(wfPath), ".sortie.db")
			t.Setenv(setupTokenEnv, "")
			workflow := bytes.Replace(minimalWorkflow(), []byte("---\n"), []byte("---\n"+tt.workflowKeys), 1)
			if err := os.WriteFile(wfPath, workflow, 0o644); err != nil {
				t.Fatalf("WriteFile(%q): %v", wfPath, err)
			}
			if tt.marker {
				setupMarkerStore(t, dbPath)
			}
			port := freePort(t)
			var stderr lockedBuf
			setupServe(t, wfPath, port, &stderr, "http server listening")

			got := setupStatus(t, http.MethodGet, port, "/api/v1/state", "")

			if got != http.StatusOK {
				t.Errorf("GET /api/v1/state without a credential = %d, want %d", got, http.StatusOK)
			}
			_, err := os.Stat(setupFileOf(t, dbPath))
			if written := err == nil; written != tt.wantSetupFile {
				t.Errorf("setup file written = %t (stat: %v), want %t", written, err, tt.wantSetupFile)
			}
		})
	}
}

func TestRunSetupLinkBesideAStartWithoutAPort(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no host socket")
	}
	// The path of a host socket is limited to about 100 bytes, which
	// t.TempDir exceeds.
	dir, err := os.MkdirTemp("", "s")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) }) //nolint:errcheck // test teardown
	t.Chdir(dir)
	writeIssuesFixture(t, dir)
	wfPath := writeWorkflowFile(t, dir)
	dbPath := filepath.Join(dir, ".sortie.db")
	t.Setenv(setupTokenEnv, "")

	var earlier lockedBuf
	if code := runUntilStarted(t, []string{"--port", strconv.Itoa(freePort(t)), wfPath}, io.Discard, &earlier); code != 0 {
		t.Fatalf("earlier run() = %d, want 0; stderr:\n%s", code, earlier.String())
	}
	setupFile := setupFileOf(t, dbPath)
	if _, err := os.Stat(setupFile); err != nil {
		t.Fatalf("setup file of the earlier start: %v", err)
	}

	// A failure to listen means that another process holds the port, which
	// takes it just as well.
	if taken, err := net.Listen("tcp", "127.0.0.1:7678"); err == nil {
		t.Cleanup(func() { taken.Close() }) //nolint:errcheck // test teardown
	}

	const baseURL = "https://sortie.example.com"
	spent := strings.Repeat("s", 32)
	unspent := strings.Repeat("u", 32)
	setupLink := func(chosen string) (code int, stdout, stderr string) {
		t.Setenv(setupTokenEnv, chosen)
		var out, errOut bytes.Buffer
		code = runAdmin(waittest.Context(t), []string{"setup-link", "--base-url", baseURL, wfPath}, &out, &errOut)
		return code, out.String(), errOut.String()
	}

	var beside lockedBuf
	code := runUntilStarted(t, []string{wfPath}, io.Discard, &beside, func() {
		if _, err := os.Stat(setupFile); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("Stat(%q) = %v after a start without a port, want not exist", setupFile, err)
		}
		db := setupDB(t, dbPath)
		spentHash := sha256.Sum256([]byte(spent))
		setupExec(t, db, `INSERT INTO single_use_tokens (token_hash, purpose, principal_id, expires_at, used_at)
			VALUES (?, 'setup', '', '', '2026-01-01T00:00:00.000000Z')`, fmt.Sprintf("%x", spentHash))
		before := setupIdentityRecords(t, db)

		for name, chosen := range map[string]string{"no value": "", "spent value": spent} {
			code, stdout, stderr := setupLink(chosen)
			if code != 1 || stdout != "" || !strings.Contains(stderr, "Sortie serves no HTTP port") {
				t.Errorf("setup-link on a new store with %s = %d, stdout %q, stderr %q, want 1 and the refusal for a missing port", name, code, stdout, stderr)
			}
		}
		if after := setupIdentityRecords(t, db); after != before {
			t.Errorf("tokens and audit trail after refused commands = %q, want %q", after, before)
		}

		code, stdout, stderr := setupLink(unspent)
		if want := baseURL + "/ui/setup#" + unspent + "\n"; code != 0 || stdout != want {
			t.Errorf("setup-link with an unspent value = %d, stdout %q, stderr %q, want 0 and %q", code, stdout, stderr, want)
		}

		setupExec(t, db, `UPDATE auth_state SET legacy_trust = 1`)
		// The stored form drops what is finer than a microsecond.
		requested := time.Now().Truncate(time.Microsecond)
		code, stdout, stderr = setupLink("")
		if code != 0 || !strings.HasPrefix(stdout, baseURL+"/ui/setup#") {
			t.Fatalf("setup-link on a store with the marker = %d, stdout %q, stderr %q, want 0 and a link", code, stdout, stderr)
		}
		storedTime := func(query string) time.Time {
			at, err := time.Parse(time.RFC3339Nano, setupString(t, db, query))
			if err != nil {
				t.Fatalf("parse the time of %q: %v", query, err)
			}
			return at
		}
		expires := storedTime(`SELECT expires_at FROM single_use_tokens WHERE used_at = ''`)
		recorded := storedTime(`SELECT at FROM audit_events ORDER BY id DESC LIMIT 1`)
		if earliest, latest := requested.Add(24*time.Hour), recorded.Add(24*time.Hour); expires.Before(earliest) || expires.After(latest) {
			t.Errorf("expiry of the setup token on a store with the marker = %v, want between %v and %v", expires, earliest, latest)
		}
	})

	if code != 0 {
		t.Fatalf("run() = %d, want 0; stderr:\n%s", code, beside.String())
	}
}

func TestRunServesHTTPS(t *testing.T) {
	wfPath := setupRunDir(t)
	t.Setenv(setupTokenEnv, "")
	wfDir := filepath.Join(filepath.Dir(wfPath), "conf")
	wfPath = filepath.Join(wfDir, "WORKFLOW.md")

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() = %v, want nil", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-100 * 24 * time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, certErr := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	keyDER, keyErr := x509.MarshalPKCS8PrivateKey(key)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	workflow := bytes.Replace(minimalWorkflow(), []byte("---\n"),
		[]byte("---\nserver:\n  trust_network: true\n  tls:\n    cert_file: cert.pem\n    key_file: key.pem\n"), 1)
	if err := errors.Join(certErr, keyErr,
		os.Mkdir(wfDir, 0o700),
		os.WriteFile(wfPath, workflow, 0o600),
		os.WriteFile(filepath.Join(wfDir, "cert.pem"), certPEM, 0o600),
		os.WriteFile(filepath.Join(wfDir, "key.pem"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600),
	); err != nil {
		t.Fatalf("writing the workflow and its certificate = %v, want nil", err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(certPEM)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, DisableKeepAlives: true}}
	port := strconv.Itoa(freePort(t))

	readState := func() {
		url := "https://127.0.0.1:" + port + "/api/v1/state"
		req, err := http.NewRequestWithContext(waittest.Context(t), http.MethodGet, url, http.NoBody)
		if err != nil {
			t.Errorf("NewRequestWithContext(%q) = %v, want nil", url, err)
			return
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Errorf("GET %s = %v, want nil", url, err)
			return
		}
		defer resp.Body.Close() //nolint:errcheck // test teardown
		var state struct {
			Attention []struct {
				Kind string `json:"kind"`
			} `json:"attention"`
		}
		err = json.NewDecoder(resp.Body).Decode(&state)
		if err != nil || len(state.Attention) != 1 || state.Attention[0].Kind != orchestrator.AttentionKindCertificate {
			t.Errorf("GET %s = %d, attention %+v, %v, want one %q item", url, resp.StatusCode, state.Attention, err, orchestrator.AttentionKindCertificate)
		}
	}

	var stderr lockedBuf
	if code := runUntilStarted(t, []string{"--port", port, wfPath}, io.Discard, &stderr, readState); code != 0 {
		t.Fatalf("run() = %d, want 0; stderr:\n%s", code, stderr.String())
	}
	if want := "setup_page=https://127.0.0.1:" + port; !strings.Contains(stderr.String(), want) {
		t.Errorf("run() stderr does not contain %q:\n%s", want, stderr.String())
	}
}

func TestRunStartState(t *testing.T) {
	tests := []struct {
		name         string
		workflowKeys string
		wantMetrics  int
		wantCode     string
		wantAttr     string
	}{
		{name: "metrics decided by the start state", wantMetrics: http.StatusServiceUnavailable, wantCode: "authentication_unavailable"},
		{name: "metrics served by the opt-out", workflowKeys: "server:\n  metrics_anonymous: true\n", wantMetrics: http.StatusOK, wantAttr: "true"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wfPath := setupRunDir(t)
			dbPath := filepath.Join(filepath.Dir(wfPath), ".sortie.db")
			t.Setenv(setupTokenEnv, "")
			workflow := bytes.Replace(minimalWorkflow(), []byte("---\n"), []byte("---\n"+tt.workflowKeys), 1)
			if err := os.WriteFile(wfPath, workflow, 0o644); err != nil {
				t.Fatalf("WriteFile(%q) = %v, want nil", wfPath, err)
			}
			setupMarkerStore(t, dbPath)
			store, err := sqlite.Open(waittest.Context(t), dbPath)
			if err != nil {
				t.Fatalf("sqlite.Open(%q) = %v, want nil", dbPath, err)
			}
			token := strings.Repeat("s", 32)
			setup := storage.SingleUseToken{Hash: sha256.Sum256([]byte(token)), Purpose: storage.PurposeSetup, ExpiresAt: time.Now().Add(time.Hour)}
			if err := errors.Join(store.ReplaceSingleUseToken(waittest.Context(t), setup, time.Now(), storage.Attribution{}), store.Close()); err != nil {
				t.Fatalf("seeding the setup token = %v, want nil", err)
			}
			port := strconv.Itoa(freePort(t))

			expect := func(method, path, body string, wantStatus int, wantCode string) {
				req, err := http.NewRequestWithContext(waittest.Context(t), method, "http://127.0.0.1:"+port+path, strings.NewReader(body))
				if err != nil {
					t.Fatalf("NewRequest(%s %s) = %v, want nil", method, path, err)
				}
				req.Header.Set("Content-Type", "application/json")
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatalf("%s %s = %v, want nil", method, path, err)
				}
				defer resp.Body.Close() //nolint:errcheck // test teardown
				var answer struct {
					Error struct {
						Code string `json:"code"`
					} `json:"error"`
				}
				if resp.StatusCode != http.StatusOK {
					err = json.NewDecoder(resp.Body).Decode(&answer)
				}
				if err != nil || resp.StatusCode != wantStatus || answer.Error.Code != wantCode {
					t.Errorf("%s %s = %d %q, %v, want %d %q", method, path, resp.StatusCode, answer.Error.Code, err, wantStatus, wantCode)
				}
			}
			useWithoutState := func() {
				setupExec(t, setupDB(t, dbPath), `DROP TABLE auth_state`)
				expect(http.MethodGet, "/metrics", "", http.StatusOK, "")
				expect(http.MethodGet, "/api/v1/state", "", http.StatusOK, "")
				expect(http.MethodPost, "/api/v1/auth/exchange", `{"token":"`+token+`","name":"root","password":"correct horse battery staple"}`,
					http.StatusServiceUnavailable, "authentication_unavailable")
				expect(http.MethodGet, "/metrics", "", tt.wantMetrics, tt.wantCode)
				expect(http.MethodGet, "/api/v1/state", "", http.StatusServiceUnavailable, "authentication_unavailable")
			}

			var stderr lockedBuf
			if code := runUntilStarted(t, []string{"--port", port, wfPath}, io.Discard, &stderr, useWithoutState); code != 0 {
				t.Fatalf("run() = %d, want 0; stderr:\n%s", code, stderr.String())
			}

			_, record, listening := strings.Cut(stderr.String(), `msg="http server listening"`)
			record, _, _ = strings.Cut(record, "\n")
			if _, got, _ := strings.Cut(record, "metrics_anonymous="); !listening || got != tt.wantAttr {
				t.Errorf("metrics_anonymous of the start record = %q (record found %t), want %q; stderr:\n%s", got, listening, tt.wantAttr, stderr.String())
			}
		})
	}
}
