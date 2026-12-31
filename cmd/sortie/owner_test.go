package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/hostaccess"
	"github.com/sortie-ai/sortie/internal/logging"
	"github.com/sortie-ai/sortie/internal/waittest"
	"github.com/sortie-ai/sortie/internal/workspacekit"
)

func ownerWaitNoTime(t *testing.T) {
	t.Helper()
	wait := storeLockWait
	t.Cleanup(func() { storeLockWait = wait })
	storeLockWait = 0
}

func ownerResolvedDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	return dir
}

func ownerRunDir(t *testing.T, dir string) (workflowPath, database string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("MkdirAll(%q): %v", dir, err)
	}
	t.Chdir(dir)
	writeIssuesFixture(t, dir)
	return writeWorkflowFile(t, dir), filepath.Join(dir, ".sortie.db")
}

func ownerSymlink(t *testing.T, target, link string) {
	t.Helper()
	err := os.Symlink(target, link)
	if err != nil && runtime.GOOS == "windows" {
		t.Skip("symlinks not supported:", err)
	}
	if err != nil {
		t.Fatalf("Symlink(%q, %q): %v", target, link, err)
	}
}

func ownerWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("MkdirAll(%q): %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile(%q): %v", path, err)
	}
}

func ownerStoreContent(t *testing.T, paths ...string) map[string]string {
	t.Helper()
	content := make(map[string]string, len(paths))
	for _, path := range paths {
		read, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile(%q): %v", path, err)
		}
		content[path] = string(read)
	}
	return content
}

func ownerTableCount(t *testing.T, database string) int {
	t.Helper()
	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatalf("sql.Open(%q): %v", database, err)
	}
	defer db.Close() //nolint:errcheck // nothing is written through it
	var tables int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_master").Scan(&tables); err != nil {
		t.Fatalf("counting the tables of %q: %v", database, err)
	}
	return tables
}

func ownerThisHost(t *testing.T) string {
	t.Helper()
	host, err := os.Hostname()
	if err != nil {
		t.Fatalf("Hostname: %v", err)
	}
	return host
}

func ownerRefusesSecondRun(t *testing.T) {
	t.Helper()
	ownerWaitNoTime(t)
	dir := ownerResolvedDir(t)
	first, database := ownerRunDir(t, dir)
	otherDir := ownerResolvedDir(t)
	second := filepath.Join(otherDir, "WORKFLOW.md")
	ownerWriteFile(t, second, strings.Replace(string(minimalWorkflow()), "---\n", "---\ndb_path: link.db\n", 1))
	setupFile := filepath.Join(dir, ".sortie", ".sortie.db.setup-token")
	want := strings.Join([]string{
		"Another project is using this database, so this one did not start.",
		"  Database: " + database,
		"  Used by:  file, " + first + ", process " + strconv.Itoa(os.Getpid()) + " on " + ownerThisHost(t),
		"  This one: file, " + second,
		"Give this project its own database: set db_path in the settings at the top of WORKFLOW.md, for example db_path: " +
			filepath.Join(dir, ".sortie-WORKFLOW.db") + ", and start it again.",
		"The new database starts empty, and earlier runs stay in the old one.",
		"",
	}, "\n")
	var firstLog lockedBuf

	code := runUntilStarted(t, []string{"--port", "0", first}, io.Discard, &firstLog, func() {
		ownerSymlink(t, database, filepath.Join(otherDir, "link.db"))
		ownerWriteFile(t, setupFile, "token of the running Sortie\n")
		before := ownerStoreContent(t, database, database+"-wal", setupFile)
		ctx, cancel := context.WithCancel(waittest.Context(t))
		defer cancel()
		// A second run that is not refused has to end too.
		startupDone = cancel
		var stderr lockedBuf

		refused := run(ctx, []string{"--port", "0", second}, io.Discard, &stderr)

		if refused != 1 || !strings.HasSuffix(stderr.String(), want) {
			t.Errorf("run(%q) on an owned store = %d with stderr:\n%s\nwant 1 ending in:\n%s", second, refused, stderr.String(), want)
		}
		after := ownerStoreContent(t, database, database+"-wal", setupFile)
		for path := range before {
			if after[path] != before[path] {
				t.Errorf("run(%q) on an owned store changed %s", second, path)
			}
		}
		var out, statsErr bytes.Buffer
		if stats := runStats(ctx, []string{first}, &out, &statsErr); stats != 0 {
			t.Errorf("runStats(%q) beside its run = %d, want 0; stderr: %s", first, stats, statsErr.String())
		}
	})

	if code != 0 {
		t.Fatalf("run(%q) = %d, want 0; stderr:\n%s", first, code, firstLog.String())
	}
}

func TestSecondRunOnOwnedStore(t *testing.T) {
	ownerRefusesSecondRun(t)
}

func TestStoreThatCannotBeOwned(t *testing.T) {
	lockRefusals := func(lockFile, reason string) (start, command string) {
		start = "Sortie did not start, because it could not lock " + lockFile + ": " + reason + ".\n" +
			"Sortie needs a real directory there that its account can write to, on a disk that supports file locks.\n"
		command = "sortie admin: could not lock " + lockFile + ": " + reason + ", so nothing changed. " +
			"Run it as the account that runs Sortie. Both need a real directory there, on a disk that supports file locks.\n"
		return start, command
	}
	replaceOwnStore := func(t *testing.T, fail func() error) {
		own := ownStore
		t.Cleanup(func() { ownStore = own })
		ownStore = func(context.Context, string, *hostaccess.Holder, time.Duration, *slog.Logger) (*hostaccess.Ownership, error) {
			return nil, fail()
		}
	}

	tests := []struct {
		name    string
		reason  string
		arrange func(t *testing.T, dir string, interrupt func())
	}{
		{
			name:   "lock that always fails",
			reason: "permission denied",
			arrange: func(t *testing.T, _ string, _ func()) {
				replaceOwnStore(t, func() error {
					return fmt.Errorf("open lock file: %w",
						&fs.PathError{Op: "open", Path: "any", Err: errors.New("permission denied")})
				})
			},
		},
		{
			name:   "regular file at .sortie",
			reason: workspacekit.ErrNotDirectory.Error(),
			arrange: func(t *testing.T, dir string, _ func()) {
				ownerWriteFile(t, filepath.Join(dir, ".sortie"), "")
			},
		},
		{
			name: "interrupted wait",
			arrange: func(t *testing.T, _ string, interrupt func()) {
				replaceOwnStore(t, func() error {
					interrupt()
					return context.Canceled
				})
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ownerWaitNoTime(t)
			dir := ownerResolvedDir(t)
			workflowPath, database := ownerRunDir(t, dir)
			var interrupt context.CancelFunc
			tt.arrange(t, dir, func() { interrupt() })
			var wantStart, wantCommand string
			if tt.reason != "" {
				wantStart, wantCommand = lockRefusals(filepath.Join(dir, ".sortie", ".sortie.db.lock"), tt.reason)
			}

			ctx, cancel := context.WithCancel(waittest.Context(t))
			defer cancel()
			interrupt = cancel
			startupDone = cancel
			defer func() { startupDone = nil }()
			var startErr lockedBuf
			started := run(ctx, []string{"--port", "0", workflowPath}, io.Discard, &startErr)

			ctx, cancel = context.WithCancel(waittest.Context(t))
			defer cancel()
			interrupt = cancel
			var out, commandErr bytes.Buffer
			commanded := runAdmin(ctx, []string{"user", "list", workflowPath}, &out, &commandErr)

			log := startErr.String()
			silent := !strings.Contains(log, "did not start") && !strings.Contains(log, "level=ERROR")
			if started != 1 || !strings.HasSuffix(log, wantStart) || (wantStart == "" && !silent) {
				t.Errorf("run() = %d with stderr:\n%s\nwant 1 with the refusal %q", started, log, wantStart)
			}
			if commanded != 1 || commandErr.String() != wantCommand || out.Len() != 0 {
				t.Errorf("runAdmin(user list) = %d, stdout %q, stderr %q, want 1, no output, %q",
					commanded, out.String(), commandErr.String(), wantCommand)
			}
			if tables := ownerTableCount(t, database); tables != 0 {
				t.Errorf("database holds %d schema entries, want 0", tables)
			}
		})
	}
}

func TestRefusedStartText(t *testing.T) {
	work := ownerResolvedDir(t)
	database := filepath.Join(work, ".sortie.db")
	blogDatabase := filepath.Join(work, ".sortie-blog.db")
	shop := filepath.Join(work, "shop.md")
	blog := filepath.Join(work, "blog.md")
	triage := filepath.Join(work, "triage.md")
	nested := filepath.Join(work, "blog", "our blog.md")
	ownerWriteFile(t, shop, "")
	linkedShop := filepath.Join(work, "link", "shop.md")
	ownerWriteFile(t, filepath.Join(work, "link", "keep"), "")
	ownerSymlink(t, shop, linkedShop)

	t.Setenv("SORTIE_DB_PATH", database)
	fromEnvironment, err := config.NewServiceConfig(nil)
	if err != nil {
		t.Fatalf("NewServiceConfig: %v", err)
	}

	const (
		another       = "Another project is using this database, so this one did not start."
		same          = "This project is already running, so this second Sortie did not start."
		ownDatabase   = "Give this project its own database: "
		otherIssues   = "If this one is meant for other issues of the project, give it its own database: "
		selectsOthers = "If this one selects other issues of the project than the running one, give it its own database: "
		startsEmpty   = "The new database starts empty, and earlier runs stay in the old one."
		setUpOnce     = " Its dashboard and API have to be set up once, and Sortie says how when it starts. Programs that call the API without a credential are refused."
		otherPort     = "If both run on one machine, also give this one another port with --port. It is set to 7678 now."
		replace       = "To replace the running one, stop it, and start this one when it has ended. That can take about two minutes."
	)
	setDBPath := func(file, setting string) string {
		return "set db_path in the settings at the top of " + file + ", for example db_path: " + setting + ", and start it again."
	}
	setVariable := "set the environment variable SORTIE_DB_PATH for this one alone, for example to " +
		filepath.Join(work, ".sortie-shop.db") + ", and start it again."
	held := func(database, usedBy, thisOne string) []string {
		return []string{
			"  Database: " + database,
			"  Used by:  " + usedBy + ", process 4121 on ana-laptop",
			"  This one: " + thisOne,
		}
	}
	text := func(opening string, held []string, closing ...string) string {
		return strings.Join(append(append([]string{opening}, held...), closing...), "\n") + "\n"
	}
	shopRuns := &hostaccess.Holder{TrackerKind: "github", Project: "acme/shop", WorkflowPath: shop, PID: 4121, Host: "ana-laptop"}
	fileRuns := &hostaccess.Holder{TrackerKind: "file", WorkflowPath: shop, PID: 4121, Host: "ana-laptop"}

	tests := []struct {
		name         string
		kind         string
		project      string
		workflowPath string
		database     string
		running      *hostaccess.Holder
		port         int
		trustNetwork bool
		cfg          config.ServiceConfig
		want         string
	}{
		{
			name: "another project",
			kind: "github", project: "acme/blog", workflowPath: blog, database: database, running: shopRuns, port: 7678,
			want: text(another, held(database, "github acme/shop, "+shop, "github acme/blog, "+blog),
				ownDatabase+setDBPath("blog.md", ".sortie-blog.db"), startsEmpty+setUpOnce, otherPort),
		},
		{
			name: "same project in another letter case",
			kind: "github", project: "Acme/Shop", workflowPath: triage, database: database, running: shopRuns, port: 7678,
			want: text(same, held(database, "github acme/shop, "+shop, "github Acme/Shop, "+triage),
				otherIssues+setDBPath("triage.md", ".sortie-triage.db"), startsEmpty+setUpOnce, otherPort, replace),
		},
		{
			name: "path from SORTIE_DB_PATH",
			kind: "github", project: "acme/blog", workflowPath: blog, database: database, running: shopRuns, port: 7678,
			cfg: fromEnvironment,
			want: text(another, held(database, "github acme/shop, "+shop, "github acme/blog, "+blog),
				ownDatabase+"SORTIE_DB_PATH sets the path and overrides db_path, so start this one with SORTIE_DB_PATH set to another file, for example "+blogDatabase+".",
				startsEmpty+setUpOnce, otherPort),
		},
		{
			name: "no project named and one workflow file",
			kind: "file", workflowPath: shop, database: database, running: fileRuns, port: 7678,
			want: text(same, held(database, "file, "+shop, "file, "+shop),
				selectsOthers+setVariable, startsEmpty+setUpOnce, otherPort, replace),
		},
		{
			name: "same project through a link to the workflow file",
			kind: "github", project: "acme/shop", workflowPath: linkedShop, database: database, running: shopRuns, port: 7678,
			want: text(same, held(database, "github acme/shop, "+shop, "github acme/shop, "+linkedShop),
				selectsOthers+setVariable, startsEmpty+setUpOnce, otherPort, replace),
		},
		{
			name: "another project through a link to the workflow file",
			kind: "github", project: "acme/blog", workflowPath: linkedShop, database: database, running: shopRuns, port: 7678,
			cfg: fromEnvironment,
			want: text(another, held(database, "github acme/shop, "+shop, "github acme/blog, "+linkedShop),
				ownDatabase+setVariable, startsEmpty+setUpOnce, otherPort, replace),
		},
		{
			name: "example name taken by the database in use",
			kind: "github", project: "acme/blog", workflowPath: blog, database: blogDatabase, running: shopRuns, port: 7678,
			want: text(another, held(blogDatabase, "github acme/shop, "+shop, "github acme/blog, "+blog),
				ownDatabase+setDBPath("blog.md", ".sortie-blog-2.db"), startsEmpty+setUpOnce, otherPort),
		},
		{
			name: "workflow file outside the database directory",
			kind: "github", project: "acme/blog", workflowPath: nested, database: database, running: shopRuns, port: 7678,
			want: text(another, held(database, "github acme/shop, "+shop, "github acme/blog, "+nested),
				ownDatabase+setDBPath("our blog.md", filepath.Join(work, ".sortie-our_blog.db")), startsEmpty+setUpOnce, otherPort),
		},
		{
			name: "port 0",
			kind: "github", project: "acme/blog", workflowPath: blog, database: database, running: shopRuns,
			want: text(another, held(database, "github acme/shop, "+shop, "github acme/blog, "+blog),
				ownDatabase+setDBPath("blog.md", ".sortie-blog.db"), startsEmpty),
		},
		{
			name: "trusted network",
			kind: "github", project: "acme/blog", workflowPath: blog, database: database, running: shopRuns, port: 7678,
			trustNetwork: true,
			want: text(another, held(database, "github acme/shop, "+shop, "github acme/blog, "+blog),
				ownDatabase+setDBPath("blog.md", ".sortie-blog.db"), startsEmpty, otherPort),
		},
		{
			name: "no holder named",
			kind: "github", project: "acme/shop", workflowPath: shop, database: database, port: 7678,
			want: text("Another Sortie is using this database, so this one did not start. It is probably a sortie admin command.",
				[]string{"  Database: " + database}, "Start this one again when the other has finished or has been stopped."),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			br := bootResult{cfg: tt.cfg, path: tt.workflowPath, serverPort: tt.port, effectiveFormat: logging.FormatText}
			br.cfg.Tracker = config.TrackerConfig{Kind: tt.kind, Project: tt.project}
			br.serverAuth.TrustNetwork = tt.trustNetwork
			var stderr bytes.Buffer

			reportRefusedStart(t.Context(), &stderr, br, tt.database, &hostaccess.HeldError{Holder: tt.running})

			if got := stderr.String(); got != tt.want {
				t.Errorf("reportRefusedStart() wrote:\n%s\nwant:\n%s", got, tt.want)
			}
		})
	}
}

func TestRefusedStartRecord(t *testing.T) {
	t.Parallel()

	dir := ownerResolvedDir(t)
	database := filepath.Join(dir, ".sortie.db")
	shop, blog := filepath.Join(dir, "shop.md"), filepath.Join(dir, "blog.md")
	var records, stderr bytes.Buffer
	br := bootResult{path: blog, effectiveFormat: logging.FormatJSON, logger: slog.New(slog.NewJSONHandler(&records, nil))}
	br.cfg.Tracker = config.TrackerConfig{Kind: "github", Project: "acme/blog"}
	running := &hostaccess.Holder{TrackerKind: "github", Project: "acme/shop", WorkflowPath: shop, PID: 4121, Host: "ana-laptop"}

	reportRefusedStart(t.Context(), &stderr, br, database, &hostaccess.HeldError{Holder: running})

	var got map[string]any
	if err := json.Unmarshal(records.Bytes(), &got); err != nil {
		t.Fatalf("Unmarshal(%q) as one record: %v", records.String(), err)
	}
	delete(got, "time")
	want := map[string]any{
		"level": "ERROR",
		"msg": "Another project is using this database, so this one did not start. " +
			"Give this project its own database: set db_path in the settings at the top of blog.md, for example db_path: .sortie-blog.db, and start it again. " +
			"The new database starts empty, and earlier runs stay in the old one.",
		"db_path":              database,
		"holder_project":       "github acme/shop",
		"holder_workflow_path": shop,
		"holder_pid":           float64(4121),
		"holder_host":          "ana-laptop",
		"project":              "github acme/blog",
		"workflow_path":        blog,
	}
	if !maps.Equal(got, want) || stderr.Len() != 0 {
		t.Errorf("reportRefusedStart() logged %v with plain text %q, want %v and no plain text", got, stderr.String(), want)
	}
}

func TestCommandRefusalHolder(t *testing.T) {
	t.Parallel()

	dir := ownerResolvedDir(t)
	withoutSetupFile := filepath.Join(dir, "bare", ".sortie.db")
	withSetupFile := filepath.Join(dir, ".sortie.db")
	ownerWriteFile(t, filepath.Join(dir, ".sortie", ".sortie.db.setup-token"), "token\n")
	const (
		opening = "sortie admin: another Sortie is using this database and does not answer commands, so nothing changed.\n"
		closing = "If it is just starting or stopping, try again. If not, stop it, run this command, and start it again."
	)

	tests := []struct {
		name     string
		database string
		holder   *hostaccess.Holder
		want     string
	}{
		{
			name:     "holder named and no setup file",
			database: withoutSetupFile,
			holder:   &hostaccess.Holder{TrackerKind: "github", Project: "acme/shop", WorkflowPath: "WORKFLOW.md", PID: 4121, Host: "ana-laptop"},
			want: opening + "  Database: " + withoutSetupFile + "\n" +
				"  Used by:  github acme/shop, WORKFLOW.md, process 4121 on ana-laptop\n" + closing,
		},
		{
			name:     "setup file and no holder named",
			database: withSetupFile,
			want:     opening + "  Database: " + withSetupFile + "\n" + closing,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := commandRefusal(tt.database, true, &hostaccess.HeldError{Holder: tt.holder})

			if got != tt.want {
				t.Errorf("commandRefusal(%q, setup-link) =\n%s\nwant:\n%s", tt.database, got, tt.want)
			}
		})
	}
}

func TestCommandBesideRunWithoutHostSocket(t *testing.T) {
	ownerWaitNoTime(t)
	dir := filepath.Join(ownerResolvedDir(t), strings.Repeat("d", 100))
	workflowPath, database := ownerRunDir(t, dir)
	general := "sortie admin: another Sortie is using this database and does not answer commands, so nothing changed.\n" +
		"  Database: " + database + "\n" +
		"  Used by:  file, " + workflowPath + ", process " + strconv.Itoa(os.Getpid()) + " on " + ownerThisHost(t) + "\n"
	setupFile := filepath.Join(dir, ".sortie", ".sortie.db.setup-token")
	commands := []struct {
		args []string
		want string
	}{
		{
			args: []string{"setup-link", workflowPath},
			want: general + "You do not need this command, because the setup token is in " + setupFile +
				". Open /ui/setup# at the address of that Sortie, and put the token after the #. " +
				"Its log gives the whole address as setup_page, unless the log level is warn or error.\n",
		},
		{
			args: []string{"user", "list", workflowPath},
			want: general + "If it is just starting or stopping, try again. If not, stop it, run this command, and start it again.\n",
		},
	}
	var log lockedBuf

	code := runUntilStarted(t, []string{"--port", strconv.Itoa(freePort(t)), workflowPath}, io.Discard, &log, func() {
		for _, command := range commands {
			var out, stderr bytes.Buffer

			got := runAdmin(waittest.Context(t), command.args, &out, &stderr)

			if got != 1 || stderr.String() != command.want || out.Len() != 0 {
				t.Errorf("runAdmin(%q) = %d, stdout %q, stderr:\n%s\nwant 1, no output, stderr:\n%s",
					command.args, got, out.String(), stderr.String(), command.want)
			}
		}
	})

	if code != 0 {
		t.Fatalf("run(%q) = %d, want 0; stderr:\n%s", workflowPath, code, log.String())
	}
}
