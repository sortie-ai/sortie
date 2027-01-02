package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/hostaccess"
	"github.com/sortie-ai/sortie/internal/storage/sqlite"
	"github.com/sortie-ai/sortie/internal/waittest"
)

func stoppedRunAdmin(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = runAdmin(waittest.Context(t), args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func stoppedStore(t *testing.T, dbPath string, migrate bool) {
	t.Helper()
	ctx := waittest.Context(t)
	store, err := sqlite.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("sqlite.Open(%q) = %v, want nil", dbPath, err)
	}
	if migrate {
		if err := store.Migrate(ctx); err != nil {
			t.Fatalf("Migrate(%q) = %v, want nil", dbPath, err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close(%q) = %v, want nil", dbPath, err)
	}
}

func stoppedSQL(t *testing.T, dbPath, query string, dest ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open(%q) = %v, want nil", dbPath, err)
	}
	defer db.Close() //nolint:errcheck // the statement is committed by then

	if len(dest) == 0 {
		_, err = db.ExecContext(waittest.Context(t), query)
	} else {
		err = db.QueryRowContext(waittest.Context(t), query).Scan(dest...)
	}
	if err != nil {
		t.Fatalf("%q on %q = %v, want nil", query, dbPath, err)
	}
}

func stoppedFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%q) = %v, want nil", dir, err)
	}
	files := make(map[string]string, len(entries))
	for _, entry := range entries {
		var content []byte
		if !entry.IsDir() {
			if content, err = os.ReadFile(filepath.Join(dir, entry.Name())); err != nil {
				t.Fatalf("ReadFile(%q) = %v, want nil", entry.Name(), err)
			}
		}
		files[entry.Name()] = string(content)
	}
	return files
}

func assertSetupLinkRefused(t *testing.T, wfPath, dbPath string) {
	t.Helper()
	dir := hostaccess.DirFor(dbPath)
	if err := dir.WriteSetupFile("earlier"); err != nil {
		t.Fatalf("WriteSetupFile(%q) = %v, want nil", "earlier", err)
	}
	db := setupDB(t, dbPath)
	setupExec(t, db, "INSERT INTO single_use_tokens (token_hash, purpose, principal_id, expires_at, used_at) VALUES ('earlier', 'setup', '', '', '')")
	before := setupIdentityRecords(t, db)

	code, stdout, stderr := stoppedRunAdmin(t, "setup-link", wfPath)

	if code != 1 || stdout != "" || !strings.Contains(stderr, "Sortie serves no HTTP port") {
		t.Errorf("runAdmin(setup-link) = %d, stdout %q, stderr %q, want 1, nothing, and the refusal for a missing port", code, stdout, stderr)
	}
	if after := setupIdentityRecords(t, db); after != before {
		t.Errorf("tokens and audit trail after the refusal = %q, want %q", after, before)
	}
	if content, err := os.ReadFile(dir.SetupFilePath()); string(content) != "earlier\n" {
		t.Errorf("setup file after the refusal = %q, %v, want %q", content, err, "earlier\n")
	}
}

func TestAdminSetupLinkMadeWithSortieStopped(t *testing.T) {
	const chosen = "stopped-0123456789-abcdefghijklmnop"
	tests := []struct {
		name        string
		chosenToken string
		legacyStore bool
		wantRefusal bool
		wantStatus  int
	}{
		{name: "new store", wantRefusal: true},
		{name: "new store with the same SORTIE_SETUP_TOKEN", chosenToken: chosen, wantStatus: http.StatusNoContent},
		{name: "store with the legacy-trust marker", legacyStore: true, wantStatus: http.StatusNoContent},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wfPath := setupRunDir(t)
			dbPath := filepath.Join(filepath.Dir(wfPath), ".sortie.db")
			t.Setenv(setupTokenEnv, tt.chosenToken)
			stoppedStore(t, dbPath, true)
			if tt.legacyStore {
				stoppedSQL(t, dbPath, "UPDATE auth_state SET legacy_trust = 1")
			}
			if tt.wantRefusal {
				assertSetupLinkRefused(t, wfPath, dbPath)
				return
			}
			code, stdout, stderr := stoppedRunAdmin(t, "setup-link", wfPath)
			_, token, found := strings.Cut(strings.TrimSuffix(stdout, "\n"), "/ui/setup#")
			if code != 0 || !found {
				t.Fatalf("runAdmin(setup-link) = %d, stdout %q, want 0 and a setup link; stderr: %s", code, stdout, stderr)
			}
			port := strconv.Itoa(freePort(t))
			var status int
			exchange := func() {
				body := `{"token":"` + token + `","name":"ada","password":"correct horse battery staple"}`
				request, err := http.NewRequestWithContext(waittest.Context(t), http.MethodPost,
					"http://127.0.0.1:"+port+"/api/v1/auth/exchange", strings.NewReader(body))
				if err != nil {
					t.Errorf("NewRequestWithContext() = %v, want nil", err)
					return
				}
				request.Header.Set("Content-Type", "application/json")
				response, err := http.DefaultClient.Do(request)
				if err != nil {
					t.Errorf("POST exchange = %v, want nil", err)
					return
				}
				defer response.Body.Close() //nolint:errcheck // only the status is read
				status = response.StatusCode
			}

			var runStderr bytes.Buffer
			code = runUntilStarted(t, []string{"--port", port, wfPath}, io.Discard, &runStderr, exchange)

			if code != 0 {
				t.Fatalf("run() = %d, want 0; stderr: %s", code, runStderr.String())
			}
			if status != tt.wantStatus {
				t.Errorf("exchange of the link made before the start = %d, want %d", status, tt.wantStatus)
			}
		})
	}
}

func TestAdminTokenIssuedWithSortieStopped(t *testing.T) {
	const chosen = "stopped-0123456789-abcdefghijklmnop"
	wfPath := setupRunDir(t)
	t.Setenv(setupTokenEnv, chosen)
	stoppedStore(t, filepath.Join(filepath.Dir(wfPath), ".sortie.db"), true)
	admin := func(args ...string) string {
		t.Helper()
		code, stdout, stderr := stoppedRunAdmin(t, append(args, wfPath)...)
		if code != 0 {
			t.Fatalf("runAdmin(%q) = %d, want 0; stderr: %s", args, code, stderr)
		}
		return strings.TrimSpace(stdout)
	}
	admin("service-account", "create", "--role", "viewer", "prometheus")
	bearer := "Bearer " + admin("token", "create", "--name", "scrape", "prometheus")
	header, row, _ := strings.Cut(admin("token", "list", "prometheus"), "\n")
	cell := func(column string) string {
		value, _, _ := strings.Cut(row[strings.Index(header, column):], " ")
		return value
	}
	_, err := time.Parse(time.RFC3339, cell("CREATED"))
	if expires, used := cell("EXPIRES"), cell("LAST USED"); err != nil || expires != "never" || used != "never" {
		t.Errorf("token list row %q under header %q: CREATED parses with %v, EXPIRES = %q, LAST USED = %q, want nil, never, never", row, header, err, expires, used)
	}
	port := freePort(t)
	state := func(authorization string) int {
		t.Helper()
		request, err := http.NewRequestWithContext(waittest.Context(t), http.MethodGet,
			"http://127.0.0.1:"+strconv.Itoa(port)+"/api/v1/state", http.NoBody)
		if err != nil {
			t.Fatalf("NewRequestWithContext() = %v, want nil", err)
		}
		if authorization != "" {
			request.Header.Set("Authorization", authorization)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatalf("GET /api/v1/state = %v, want nil", err)
		}
		defer response.Body.Close() //nolint:errcheck // only the status is read
		return response.StatusCode
	}
	var got []int
	useToken := func() {
		body := `{"token":"` + chosen + `","name":"ada","password":"correct horse battery staple"}`
		got = []int{
			state(""), state(bearer),
			setupStatus(t, http.MethodPost, port, "/api/v1/auth/exchange", body),
			state(bearer), state(""),
		}
	}

	var runStderr bytes.Buffer
	code := runUntilStarted(t, []string{"--port", strconv.Itoa(port), wfPath}, io.Discard, &runStderr, useToken)

	if code != 0 {
		t.Fatalf("run() = %d, want 0; stderr: %s", code, runStderr.String())
	}
	want := []int{
		http.StatusUnauthorized, http.StatusOK,
		http.StatusNoContent,
		http.StatusOK, http.StatusUnauthorized,
	}
	if !slices.Equal(got, want) {
		t.Errorf("statuses of state without and with the token, the exchange, state with and without the token = %v, want %v", got, want)
	}
}

func TestAdminTokenGenerate(t *testing.T) {
	t.Chdir(t.TempDir())

	code, stdout, stderr := stoppedRunAdmin(t, "token", "generate")

	if code != 0 || len(stdout) < 2 || strings.Index(stdout, "\n") != len(stdout)-1 {
		t.Errorf("runAdmin(token generate) = %d, stdout %q, want 0 and one line; stderr: %s", code, stdout, stderr)
	}
}

func TestAdminRefusesAStoreItCannotUse(t *testing.T) {
	tests := []struct {
		name    string
		advice  string
		prepare func(t *testing.T, dbPath string)
	}{
		{name: "no database", advice: "Start Sortie once", prepare: func(*testing.T, string) {}},
		{name: "empty file", advice: "Start this release of Sortie once", prepare: func(t *testing.T, dbPath string) {
			t.Helper()
			if err := os.WriteFile(dbPath, nil, 0o600); err != nil {
				t.Fatalf("WriteFile(%q) = %v, want nil", dbPath, err)
			}
		}},
		{name: "never migrated", advice: "Start this release of Sortie once", prepare: func(t *testing.T, dbPath string) {
			t.Helper()
			stoppedStore(t, dbPath, false)
		}},
		{name: "written by a newer release", advice: "Run this command with that release", prepare: func(t *testing.T, dbPath string) {
			t.Helper()
			stoppedStore(t, dbPath, true)
			stoppedSQL(t, dbPath, "INSERT INTO schema_migrations (version, applied_at) VALUES (100000, '2030-01-01T00:00:00Z')")
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wfPath := setupRunDir(t)
			dir := filepath.Dir(wfPath)
			dbPath := filepath.Join(dir, ".sortie.db")
			tt.prepare(t, dbPath)
			before := stoppedFiles(t, dir)
			named, storeExists := dbPath, false
			if file, err := sqlite.ResolveFile(dbPath, false); err == nil {
				named, storeExists = file, true
			}

			code, stdout, stderr := stoppedRunAdmin(t, "user", "create", "--role", "viewer", "ada", wfPath)

			if code != 1 || stdout != "" || !strings.Contains(stderr, named) || !strings.Contains(stderr, tt.advice) {
				t.Errorf("runAdmin(user create) = %d, stdout %q, stderr %q, want 1, nothing, and a refusal that names %q and says %q", code, stdout, stderr, named, tt.advice)
			}
			after := stoppedFiles(t, dir)
			// The schema is read only by the owner of the store, so the lock
			// directory stays behind. SQLite leaves its journal files when the
			// last connection to close was a read-only one.
			if storeExists {
				for _, left := range []string{".sortie", ".sortie.db-wal", ".sortie.db-shm"} {
					delete(after, left)
				}
			}
			if !maps.Equal(after, before) {
				t.Errorf("after the refusal: files %q, database changed %t; want files %q, database unchanged",
					slices.Sorted(maps.Keys(after)), after[".sortie.db"] != before[".sortie.db"], slices.Sorted(maps.Keys(before)))
			}
		})
	}
}

func TestAdminAuthOffWithSortieStopped(t *testing.T) {
	wfPath := setupRunDir(t)
	dbPath := filepath.Join(filepath.Dir(wfPath), ".sortie.db")
	t.Setenv(setupTokenEnv, "")
	seedPasswordSession(t, dbPath, sha256.Sum256([]byte("stopped")), time.Now().UTC())
	state := func() (mode string, events int) {
		stoppedSQL(t, dbPath, "SELECT mode, (SELECT COUNT(*) FROM audit_events) FROM auth_state", &mode, &events)
		return mode, events
	}
	mode, before := state()
	if mode != "on" {
		t.Fatalf("mode after the first administrator = %q, want %q", mode, "on")
	}

	code, stdout, stderr := stoppedRunAdmin(t, "setup-link", wfPath)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "An administrator exists.") {
		t.Errorf("runAdmin(setup-link) = %d, stdout %q, stderr %q, want 1 and the setup_complete message", code, stdout, stderr)
	}

	code, stdout, stderr = stoppedRunAdmin(t, "auth", "off", wfPath)

	wantCode, wantStdout, wantMode, wantEvents := 1, "", "on", before
	if runtime.GOOS == "windows" {
		wantCode, wantStdout, wantMode, wantEvents = 0, "Authentication is off.\n", "off", before+1
	}
	if code != wantCode || stdout != wantStdout {
		t.Errorf("runAdmin(auth off) on %s = %d, stdout %q, want %d, %q; stderr: %s", runtime.GOOS, code, stdout, wantCode, wantStdout, stderr)
	}
	if mode, events := state(); mode != wantMode || events != wantEvents {
		t.Errorf("after auth off on %s: mode %q with %d events, want %q with %d", runtime.GOOS, mode, events, wantMode, wantEvents)
	}
}

func TestAdminMissingEnvFile(t *testing.T) {
	wfPath := setupRunDir(t)
	dbPath := filepath.Join(filepath.Dir(wfPath), ".sortie.db")
	stoppedStore(t, dbPath, true)
	database, err := sqlite.ResolveFile(dbPath, false)
	if err != nil {
		t.Fatalf("ResolveFile(%q) = %v, want nil", dbPath, err)
	}
	missing := filepath.Join(filepath.Dir(wfPath), "missing.env")
	refusal := func(value string) string {
		return "sortie admin: env file " + strconv.Quote(value) + " does not exist, so nothing changed. Correct --env-file, or leave it out.\n"
	}
	tests := []struct {
		name, envFile, wantStdout, wantStderr string
		flags                                 []string
		wantCode                              int
	}{
		{name: "--env-file names no file", flags: []string{"--env-file", missing}, wantCode: 1, wantStderr: refusal(missing)},
		{name: "--env-file is empty", flags: []string{"--env-file", ""}, wantCode: 1, wantStderr: refusal("")},
		{name: "SORTIE_ENV_FILE names no file", envFile: missing, wantStdout: "NAME  ROLE  STATE\n",
			wantStderr: "warning: SORTIE_ENV_FILE: env file " + strconv.Quote(missing) + " does not exist; no values are read from it\n" +
				"Database: " + database + " (no Sortie is running on it)\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SORTIE_ENV_FILE", tt.envFile)
			t.Cleanup(func() { config.SetDotEnvPath("") })
			args := slices.Concat([]string{"user", "list"}, tt.flags, []string{wfPath})

			code, stdout, stderr := stoppedRunAdmin(t, args...)

			if code != tt.wantCode || stdout != tt.wantStdout || stderr != tt.wantStderr {
				t.Errorf("runAdmin(%q) = %d, stdout %q, stderr %q, want %d, %q, %q", args, code, stdout, stderr, tt.wantCode, tt.wantStdout, tt.wantStderr)
			}
		})
	}
}

type fullDisk struct{}

func (fullDisk) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }

func TestAdminReportsLostOutput(t *testing.T) {
	wfPath := setupRunDir(t)
	// Without an unused value, setup-link is refused before it writes anything.
	t.Setenv(setupTokenEnv, "lost-output-0123456789-abcdefghij")
	stoppedStore(t, filepath.Join(filepath.Dir(wfPath), ".sortie.db"), true)
	if code, _, stderr := stoppedRunAdmin(t, "service-account", "create", "--role", "viewer", "ci", wfPath); code != 0 {
		t.Fatalf("service-account create = %d, want 0; stderr: %s", code, stderr)
	}

	for _, args := range [][]string{
		{"token", "create", "--name", "deploy", "ci", wfPath},
		{"setup-link", "--base-url", "http://localhost:7678", wfPath},
	} {
		var stderr bytes.Buffer
		if code := runAdmin(waittest.Context(t), args, fullDisk{}, &stderr); code != 1 || !strings.Contains(stderr.String(), "could not be written") {
			t.Errorf("runAdmin(%q) with a full disk = %d, want 1 and the failed write; stderr: %s", args, code, &stderr)
		}
	}
}
