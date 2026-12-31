package main

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"unicode"

	"github.com/sortie-ai/sortie/internal/auth"
	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/logging"
)

func TestResolveWorkflowPath(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		args    []string
		wantEnd string
		wantErr bool
	}{
		{
			name:    "no args defaults to WORKFLOW.md",
			args:    []string{},
			wantEnd: "WORKFLOW.md",
		},
		{
			name:    "single arg returns absolute",
			args:    []string{"my-file.md"},
			wantEnd: filepath.Join(cwd, "my-file.md"),
		},
		{
			name:    "absolute arg returned as-is",
			args:    []string{filepath.Join(os.TempDir(), "wf.md")},
			wantEnd: filepath.Join(os.TempDir(), "wf.md"),
		},
		{
			name:    "two args returns error",
			args:    []string{"a", "b"},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveWorkflowPath(tt.args)
			if tt.wantErr {
				if err == nil {
					t.Error("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !filepath.IsAbs(got) {
				t.Errorf("path %q is not absolute", got)
			}
			if tt.wantEnd != "" && !strings.HasSuffix(got, filepath.Base(tt.wantEnd)) {
				t.Errorf("path = %q, want to end with %q", got, filepath.Base(tt.wantEnd))
			}
			if len(tt.args) == 1 && filepath.IsAbs(tt.args[0]) {
				if got != tt.wantEnd {
					t.Errorf("path = %q, want %q", got, tt.wantEnd)
				}
			}
		})
	}
}

func TestRunDatabaseCreatedNextToWorkflow(t *testing.T) {
	// The database must be created adjacent to WORKFLOW.md, not in the
	// process working directory. Set CWD to a separate temp directory
	// so the two locations differ.
	workflowDir := t.TempDir()
	cwdDir := t.TempDir()
	t.Chdir(cwdDir)

	writeIssuesFixture(t, workflowDir)
	wfPath := writeWorkflowFile(t, workflowDir)

	var stdout, stderr bytes.Buffer
	code := runUntilStarted(t, []string{wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}

	// .sortie.db must exist next to WORKFLOW.md.
	dbNextToWorkflow := filepath.Join(workflowDir, ".sortie.db")
	if _, err := os.Stat(dbNextToWorkflow); err != nil {
		t.Errorf("expected database at %s, got error: %v", dbNextToWorkflow, err)
	}

	// .sortie.db must NOT exist in the process CWD.
	dbInCwd := filepath.Join(cwdDir, ".sortie.db")
	if _, err := os.Stat(dbInCwd); err == nil {
		t.Errorf("database should not exist in CWD at %s", dbInCwd)
	}
}

func TestRunPreflightFailureSkipsDBCreation(t *testing.T) {
	// When preflight validation fails (here: missing tracker.kind),
	// the database file must not be created. This exercises the
	// startup ordering: preflight runs before DB open.
	workflowDir := t.TempDir()

	// Write a workflow that loads and starts but fails preflight
	// because tracker.kind is absent.
	content := []byte(`---
polling:
  interval_ms: 30000
agent:
  kind: mock
---
Do {{ .issue.title }}.
`)
	wfPath := filepath.Join(workflowDir, "WORKFLOW.md")
	if err := os.WriteFile(wfPath, content, 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := runUntilStarted(t, []string{wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1 (preflight should fail); stderr: %s", code, stderr.String())
	}

	// .sortie.db must NOT exist; DB open should not have run.
	dbPath := filepath.Join(workflowDir, ".sortie.db")
	if _, err := os.Stat(dbPath); err == nil {
		t.Errorf("database file should not exist at %s when preflight fails", dbPath)
	}
}

func TestResolveDBPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test uses POSIX path conventions")
	}
	t.Parallel()

	tests := []struct {
		name        string
		cfgPath     string
		workflowDir string
		want        string
	}{
		{
			name:        "empty falls back to default",
			cfgPath:     "",
			workflowDir: "/project",
			want:        "/project/.sortie.db",
		},
		{
			name:        "absolute path used as-is",
			cfgPath:     "/data/custom.db",
			workflowDir: "/project",
			want:        "/data/custom.db",
		},
		{
			name:        "relative path joined with workflowDir",
			cfgPath:     "subdir/my.db",
			workflowDir: "/project",
			want:        "/project/subdir/my.db",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := resolveDBPath(tt.cfgPath, tt.workflowDir)
			if got != tt.want {
				t.Errorf("resolveDBPath(%q, %q) = %q, want %q", tt.cfgPath, tt.workflowDir, got, tt.want)
			}
		})
	}
}

// writeWorkflowFileWithDBPath creates a WORKFLOW.md in dir with a
// custom db_path field and returns its absolute path.

// writeWorkflowFileWithDBPath creates a WORKFLOW.md in dir with a
// custom db_path field and returns its absolute path.
func writeWorkflowFileWithDBPath(t *testing.T, dir, dbPath string) string {
	t.Helper()
	content := fmt.Sprintf(`---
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
db_path: "%s"
file:
  path: issues.json
price_table:
  fetch: false
---
Do {{ .issue.title }}.
`, dbPath)
	p := filepath.Join(dir, "WORKFLOW.md")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRunDatabaseCustomPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("YAML double-quoted strings interpret backslash path separators as escape sequences")
	}
	workflowDir := t.TempDir()
	dbDir := t.TempDir()

	writeIssuesFixture(t, workflowDir)
	dbFile := filepath.Join(dbDir, "custom.db")
	wfPath := writeWorkflowFileWithDBPath(t, workflowDir, dbFile)

	var stdout, stderr bytes.Buffer
	code := runUntilStarted(t, []string{wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}

	// custom.db must exist at the configured absolute path.
	if _, err := os.Stat(dbFile); err != nil {
		t.Errorf("expected database at %s, got error: %v", dbFile, err)
	}

	// .sortie.db must NOT exist next to WORKFLOW.md.
	defaultDB := filepath.Join(workflowDir, ".sortie.db")
	if _, err := os.Stat(defaultDB); err == nil {
		t.Errorf("default database should not exist at %s", defaultDB)
	}
}

func TestRunDatabaseRelativePath(t *testing.T) {
	workflowDir := t.TempDir()
	cwdDir := t.TempDir()
	t.Chdir(cwdDir)

	writeIssuesFixture(t, workflowDir)

	subdir := filepath.Join(workflowDir, "data")
	if err := os.Mkdir(subdir, 0o755); err != nil {
		t.Fatal(err)
	}

	wfPath := writeWorkflowFileWithDBPath(t, workflowDir, "data/my.db")

	var stdout, stderr bytes.Buffer
	code := runUntilStarted(t, []string{wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}

	// data/my.db must exist inside the workflow directory.
	relDB := filepath.Join(workflowDir, "data", "my.db")
	if _, err := os.Stat(relDB); err != nil {
		t.Errorf("expected database at %s, got error: %v", relDB, err)
	}

	// data/ must NOT exist in CWD; confirms resolution against workflow dir.
	cwdData := filepath.Join(cwdDir, "data")
	if _, err := os.Stat(cwdData); err == nil {
		t.Errorf("data/ should not exist in CWD at %s", cwdData)
	}

	// .sortie.db must NOT exist next to WORKFLOW.md.
	defaultDB := filepath.Join(workflowDir, ".sortie.db")
	if _, err := os.Stat(defaultDB); err == nil {
		t.Errorf("default database should not exist at %s", defaultDB)
	}
}

// toSnakeCase converts a PascalCase field name to snake_case, handling
// acronyms like "MS", "API", "ID" correctly: APIKey -> api_key,
// TurnTimeoutMS -> turn_timeout_ms, MaxConcurrentByState -> max_concurrent_by_state.

// toSnakeCase converts a PascalCase field name to snake_case, handling
// acronyms like "MS", "API", "ID" correctly: APIKey -> api_key,
// TurnTimeoutMS -> turn_timeout_ms, MaxConcurrentByState -> max_concurrent_by_state.
func toSnakeCase(s string) string {
	var b strings.Builder
	runes := []rune(s)
	for i, r := range runes {
		if unicode.IsUpper(r) {
			if i > 0 {
				prev := runes[i-1]
				if unicode.IsLower(prev) {
					b.WriteRune('_')
				} else if unicode.IsUpper(prev) && i+1 < len(runes) && unicode.IsLower(runes[i+1]) {
					b.WriteRune('_')
				}
			}
			b.WriteRune(unicode.ToLower(r))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func TestTrackerConfigMapCompleteness(t *testing.T) {
	t.Parallel()

	m := trackerConfigMap(config.TrackerConfig{})
	rt := reflect.TypeFor[config.TrackerConfig]()

	for _, field := range reflect.VisibleFields(rt) {
		if !field.IsExported() {
			continue
		}
		key := toSnakeCase(field.Name)
		if _, ok := m[key]; !ok {
			t.Errorf("trackerConfigMap missing key %q for field %s", key, field.Name)
		}
	}
}

func TestMergeTrackerCredentials(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		dst  map[string]any
		tc   config.TrackerConfig
		want map[string]any
	}{
		{
			name: "sets all three keys when dst is empty",
			dst:  map[string]any{},
			tc:   config.TrackerConfig{APIKey: "tok", Project: "PROJ", Endpoint: "https://api.example.com"},
			want: map[string]any{
				"api_key":  "tok",
				"project":  "PROJ",
				"endpoint": "https://api.example.com",
			},
		},
		{
			name: "skips keys already present in dst",
			dst: map[string]any{
				"api_key":  "existing",
				"project":  "existing",
				"endpoint": "existing",
			},
			tc: config.TrackerConfig{APIKey: "new", Project: "new", Endpoint: "new"},
			want: map[string]any{
				"api_key":  "existing",
				"project":  "existing",
				"endpoint": "existing",
			},
		},
		{
			name: "skips empty tracker fields",
			dst:  map[string]any{},
			tc:   config.TrackerConfig{APIKey: "", Project: "", Endpoint: ""},
			want: map[string]any{},
		},
		{
			name: "sets only api_key and project when endpoint empty",
			dst:  map[string]any{},
			tc:   config.TrackerConfig{APIKey: "tok", Project: "PROJ", Endpoint: ""},
			want: map[string]any{
				"api_key": "tok",
				"project": "PROJ",
			},
		},
		{
			name: "partial dst: sets only absent keys",
			dst:  map[string]any{"api_key": "kept"},
			tc:   config.TrackerConfig{APIKey: "ignored", Project: "PROJ", Endpoint: "https://api.example.com"},
			want: map[string]any{
				"api_key":  "kept",
				"project":  "PROJ",
				"endpoint": "https://api.example.com",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mergeTrackerCredentials(tt.dst, tt.tc)

			for k, wantVal := range tt.want {
				if got, ok := tt.dst[k]; !ok {
					t.Errorf("dst[%q] missing, want %q", k, wantVal)
				} else if got != wantVal {
					t.Errorf("dst[%q] = %q, want %q", k, got, wantVal)
				}
			}
			for k := range tt.dst {
				if _, ok := tt.want[k]; !ok {
					t.Errorf("dst has unexpected key %q", k)
				}
			}
		})
	}
}

func TestMergeTrackerCredentialsExtensionsWin(t *testing.T) {
	t.Parallel()

	// Extensions key wins over tracker key.
	dst := map[string]any{}
	var cfg config.ServiceConfig
	cfg.SetExtensionSection("github", map[string]any{"api_key": "ext-tok"})
	config.MergeAdapterExtensions(dst, cfg, "github")
	mergeTrackerCredentials(dst, config.TrackerConfig{APIKey: "tracker-tok", Project: "PROJ"})

	if got := dst["api_key"]; got != "ext-tok" {
		t.Errorf("api_key = %q, want %q (extensions value must win)", got, "ext-tok")
	}
	if got := dst["project"]; got != "PROJ" {
		t.Errorf("project = %q, want %q (tracker value fills absent key)", got, "PROJ")
	}
}

func TestKindMatchGuardWiring(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		trackerKind string
		ciKind      string
		tc          config.TrackerConfig
		extensions  map[string]any
		wantKeys    map[string]any
		absentKeys  []string
	}{
		{
			name:        "kinds match with no extensions",
			trackerKind: "github",
			ciKind:      "github",
			tc:          config.TrackerConfig{APIKey: "gh-tok", Project: "sortie-ai/sortie"},
			extensions:  map[string]any{},
			wantKeys: map[string]any{
				"api_key": "gh-tok",
				"project": "sortie-ai/sortie",
			},
		},
		{
			name:        "kinds match with extensions override",
			trackerKind: "github",
			ciKind:      "github",
			tc:          config.TrackerConfig{APIKey: "tok1", Project: "sortie-ai/sortie"},
			extensions:  map[string]any{"github": map[string]any{"api_key": "tok2"}},
			wantKeys: map[string]any{
				"api_key": "tok2",
			},
		},
		{
			name:        "kinds differ",
			trackerKind: "jira",
			ciKind:      "github",
			tc:          config.TrackerConfig{APIKey: "jira-tok"},
			extensions:  map[string]any{},
			absentKeys:  []string{"api_key"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var cfg config.ServiceConfig
			for name, section := range tt.extensions {
				sectionMap, _ := section.(map[string]any)
				cfg.SetExtensionSection(name, sectionMap)
			}

			adapterCfgMap := make(map[string]any)
			config.MergeAdapterExtensions(adapterCfgMap, cfg, tt.ciKind)
			if tt.ciKind == tt.trackerKind {
				mergeTrackerCredentials(adapterCfgMap, tt.tc)
			}

			for k, wantVal := range tt.wantKeys {
				if got, ok := adapterCfgMap[k]; !ok {
					t.Errorf("adapterCfgMap[%q] missing, want %q", k, wantVal)
				} else if got != wantVal {
					t.Errorf("adapterCfgMap[%q] = %q, want %q", k, got, wantVal)
				}
			}
			for _, k := range tt.absentKeys {
				if _, ok := adapterCfgMap[k]; ok {
					t.Errorf("adapterCfgMap[%q] present, want absent", k)
				}
			}
		})
	}
}

// quickStartWorkflow returns WORKFLOW.md content matching the
// https://docs.sortie-ai.com/getting-started/quick-start/ tutorial,
// with workspace.root overridden to use the provided temp directory
// for test isolation.

func TestResolveServerPort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		portFlag    int
		portFlagSet bool
		extensions  map[string]any
		wantPort    int
		wantEnabled bool
		wantErr     bool
	}{
		{
			name:        "flag set overrides everything",
			portFlag:    9090,
			portFlagSet: true,
			extensions:  map[string]any{"server": map[string]any{"port": 8080}},
			wantPort:    9090,
			wantEnabled: true,
		},
		{
			name:        "flag set with zero port",
			portFlag:    0,
			portFlagSet: true,
			extensions:  nil,
			wantPort:    0,
			wantEnabled: false,
		},
		{
			name:        "extensions int port",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"port": 8080}},
			wantPort:    8080,
			wantEnabled: true,
		},
		{
			name:        "extensions float64 port (JSON decode)",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"port": float64(8080)}},
			wantPort:    8080,
			wantEnabled: true,
		},
		{
			name:        "no server in extensions",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  map[string]any{},
			wantPort:    7678,
			wantEnabled: true,
		},
		{
			name:        "nil extensions",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  nil,
			wantPort:    7678,
			wantEnabled: true,
		},
		{
			name:        "server extension without port key",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"other": "value"}},
			wantPort:    7678,
			wantEnabled: true,
		},
		{
			name:        "server extension port is string (unsupported type)",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"port": "8080"}},
			wantPort:    0,
			wantEnabled: false,
			wantErr:     true,
		},
		{
			name:        "server extension is not a map",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  map[string]any{"server": "not-a-map"},
			wantPort:    7678,
			wantEnabled: true,
		},

		{
			name:        "flag negative port rejected",
			portFlag:    -1,
			portFlagSet: true,
			wantPort:    0,
			wantEnabled: false,
			wantErr:     true,
		},
		{
			name:        "flag port above 65535 rejected",
			portFlag:    70000,
			portFlagSet: true,
			wantPort:    0,
			wantEnabled: false,
			wantErr:     true,
		},
		{
			name:        "flag port exactly 65535 accepted",
			portFlag:    65535,
			portFlagSet: true,
			wantPort:    65535,
			wantEnabled: true,
		},
		{
			name:        "flag port 1 accepted",
			portFlag:    1,
			portFlagSet: true,
			wantPort:    1,
			wantEnabled: true,
		},
		{
			name:        "extensions fractional float64 rejected",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"port": float64(8080.9)}},
			wantPort:    0,
			wantEnabled: false,
			wantErr:     true,
		},
		{
			name:        "extensions float64 above 65535 rejected",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"port": float64(99999)}},
			wantPort:    0,
			wantEnabled: false,
			wantErr:     true,
		},
		{
			name:        "extensions negative int rejected",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"port": -1}},
			wantPort:    0,
			wantEnabled: false,
			wantErr:     true,
		},
		{
			name:        "extensions int above 65535 rejected",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"port": 70000}},
			wantPort:    0,
			wantEnabled: false,
			wantErr:     true,
		},
		{
			name:        "extensions int exactly 65535 accepted",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"port": 65535}},
			wantPort:    65535,
			wantEnabled: true,
		},
		{
			name:        "extensions float64 exactly 65535 accepted",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"port": float64(65535)}},
			wantPort:    65535,
			wantEnabled: true,
		},
		{
			name:        "no flags no extension returns default",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  nil,
			wantPort:    7678,
			wantEnabled: true,
		},
		{
			name:        "extension port 0 disables server",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"port": 0}},
			wantPort:    0,
			wantEnabled: false,
		},
		{
			name:        "flag port 0 disables regardless of extension",
			portFlag:    0,
			portFlagSet: true,
			extensions:  map[string]any{"server": map[string]any{"port": 8080}},
			wantPort:    0,
			wantEnabled: false,
		},
		{
			name:        "extension overrides default when no flag",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"port": 9090}},
			wantPort:    9090,
			wantEnabled: true,
		},
		{
			name:        "flag overrides extension",
			portFlag:    9090,
			portFlagSet: true,
			extensions:  map[string]any{"server": map[string]any{"port": 8080}},
			wantPort:    9090,
			wantEnabled: true,
		},
		{
			name:        "extension float64 port 0 disables",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"port": float64(0)}},
			wantPort:    0,
			wantEnabled: false,
		},
		{
			name:        "extension port is string type returns error",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"port": "8080"}},
			wantPort:    0,
			wantEnabled: false,
			wantErr:     true,
		},
		{
			name:        "extensions uint64 port out of range rejected",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"port": uint64(9223372036854775808)}},
			wantPort:    0,
			wantEnabled: false,
			wantErr:     true,
		},
		{
			name:        "extensions float64 port far out of range rejected",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"port": float64(1e20)}},
			wantPort:    0,
			wantEnabled: false,
			wantErr:     true,
		},
		{
			name:        "extensions uint64 port in range accepted",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"port": uint64(8080)}},
			wantPort:    8080,
			wantEnabled: true,
		},
		{
			name:        "extensions int64 port in range accepted",
			portFlag:    7678,
			portFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"port": int64(8080)}},
			wantPort:    8080,
			wantEnabled: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			serverSection, _ := tt.extensions["server"].(map[string]any)
			gotPort, gotEnabled, gotErr := resolveServerPort(tt.portFlag, tt.portFlagSet, serverSection)
			if gotPort != tt.wantPort {
				t.Errorf("resolveServerPort() port = %d, want %d", gotPort, tt.wantPort)
			}
			if gotEnabled != tt.wantEnabled {
				t.Errorf("resolveServerPort() enabled = %v, want %v", gotEnabled, tt.wantEnabled)
			}
			if (gotErr != nil) != tt.wantErr {
				t.Errorf("resolveServerPort() err = %v, wantErr %v", gotErr, tt.wantErr)
			}
		})
	}
}

func TestHasServerPortExtension(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		extensions map[string]any
		want       bool
	}{
		{
			name:       "nil extensions",
			extensions: nil,
			want:       false,
		},
		{
			name:       "no server key",
			extensions: map[string]any{"other": "value"},
			want:       false,
		},
		{
			name:       "server extension is not a map",
			extensions: map[string]any{"server": "not-a-map"},
			want:       false,
		},
		{
			name:       "server map without port key",
			extensions: map[string]any{"server": map[string]any{"host": "0.0.0.0"}},
			want:       false,
		},
		{
			name:       "server map with port key matching the default value still counts as explicit",
			extensions: map[string]any{"server": map[string]any{"port": defaultServerPort}},
			want:       true,
		},
		{
			name:       "server map with port key present",
			extensions: map[string]any{"server": map[string]any{"port": 9090}},
			want:       true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			serverSection, _ := tt.extensions["server"].(map[string]any)
			got := hasServerPortExtension(serverSection)

			if got != tt.want {
				t.Errorf("hasServerPortExtension(%v) = %v, want %v", serverSection, got, tt.want)
			}
		})
	}
}

func TestResolveServerHost(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		hostFlag    string
		hostFlagSet bool
		extensions  map[string]any
		wantHost    string
		wantErr     bool
	}{
		{
			name:        "default when no flag and no extension",
			hostFlag:    "127.0.0.1",
			hostFlagSet: false,
			extensions:  nil,
			wantHost:    "127.0.0.1",
		},
		{
			name:        "flag overrides default",
			hostFlag:    "0.0.0.0",
			hostFlagSet: true,
			extensions:  nil,
			wantHost:    "0.0.0.0",
		},
		{
			name:        "extension overrides default",
			hostFlag:    "127.0.0.1",
			hostFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"host": "0.0.0.0"}},
			wantHost:    "0.0.0.0",
		},
		{
			name:        "flag wins over extension",
			hostFlag:    "10.0.0.1",
			hostFlagSet: true,
			extensions:  map[string]any{"server": map[string]any{"host": "0.0.0.0"}},
			wantHost:    "10.0.0.1",
		},
		{
			name:        "extension not a string returns error",
			hostFlag:    "127.0.0.1",
			hostFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"host": 123}},
			wantHost:    "",
			wantErr:     true,
		},
		{
			name:        "extension invalid IP returns error",
			hostFlag:    "127.0.0.1",
			hostFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"host": "not-an-ip"}},
			wantHost:    "",
			wantErr:     true,
		},
		{
			name:        "extension empty string returns error",
			hostFlag:    "127.0.0.1",
			hostFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"host": ""}},
			wantHost:    "",
			wantErr:     true,
		},
		{
			name:        "flag invalid IP returns error",
			hostFlag:    "hostname",
			hostFlagSet: true,
			extensions:  nil,
			wantHost:    "",
			wantErr:     true,
		},
		{
			name:        "absent server key returns default",
			hostFlag:    "127.0.0.1",
			hostFlagSet: false,
			extensions:  map[string]any{"tracker": map[string]any{"kind": "file"}},
			wantHost:    "127.0.0.1",
		},
		{
			name:        "server extension not a map returns default",
			hostFlag:    "127.0.0.1",
			hostFlagSet: false,
			extensions:  map[string]any{"server": "not-map"},
			wantHost:    "127.0.0.1",
		},
		{
			name:        "absent host key returns default",
			hostFlag:    "127.0.0.1",
			hostFlagSet: false,
			extensions:  map[string]any{"server": map[string]any{"port": 8080}},
			wantHost:    "127.0.0.1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			serverSection, _ := tt.extensions["server"].(map[string]any)
			gotHost, gotErr := resolveServerHost(tt.hostFlag, tt.hostFlagSet, serverSection)
			if gotHost != tt.wantHost {
				t.Errorf("resolveServerHost() host = %q, want %q", gotHost, tt.wantHost)
			}
			if (gotErr != nil) != tt.wantErr {
				t.Errorf("resolveServerHost() err = %v, wantErr %v", gotErr, tt.wantErr)
			}
		})
	}
}

func TestResolveServerAuth(t *testing.T) {
	t.Parallel()

	allowed := func(entries ...any) map[string]any { return map[string]any{"allowed_hosts": entries} }
	publicURL := func(value any) map[string]any { return map[string]any{"public_url": value} }
	proxies := func(entries ...any) map[string]any { return map[string]any{"trusted_proxies": entries} }
	tests := []struct {
		name      string
		section   map[string]any
		wantField string
		want      auth.Settings
	}{
		{name: "data_dir", section: map[string]any{"data_dir": "/var/lib/sortie"}, wantField: "server.data_dir"},
		{name: "trust_network string", section: map[string]any{"trust_network": "true"}, wantField: "server.trust_network"},
		{name: "trust_network number", section: map[string]any{"trust_network": 1}, wantField: "server.trust_network"},
		{name: "allowed_hosts not a list", section: map[string]any{"allowed_hosts": "sortie.example.com"}, wantField: "server.allowed_hosts"},
		{name: "allowed host not a string", section: allowed("sortie.example.com", 42), wantField: "server.allowed_hosts[1]"},
		{name: "allowed host with a port", section: allowed("sortie.example.com:443"), wantField: "server.allowed_hosts[0]"},
		{name: "allowed host with a colon that parses", section: allowed("[::1]"), wantField: "server.allowed_hosts[0]"},
		{name: "allowed host with a path", section: allowed("sortie.example.com/ui"), wantField: "server.allowed_hosts[0]"},
		{name: "public_url not a string", section: publicURL(42), wantField: "server.public_url"},
		{name: "public_url empty", section: publicURL(""), wantField: "server.public_url"},
		{name: "public_url without a scheme", section: publicURL("sortie.example.com"), wantField: "server.public_url"},
		{name: "public_url of another scheme", section: publicURL("ftp://sortie.example.com"), wantField: "server.public_url"},
		{name: "public_url without a host", section: publicURL("https://"), wantField: "server.public_url"},
		{name: "public_url with a malformed host", section: publicURL("https://sortie..example.com"), wantField: "server.public_url"},
		{name: "empty allowed_hosts counts as set", section: map[string]any{"allowed_hosts": []any{}}, want: auth.Settings{AllowedHostsSet: true}},
		{
			name:    "names of an allowed host and of public_url",
			section: map[string]any{"trust_network": true, "allowed_hosts": []any{"proxy.example.com"}, "public_url": "https://sortie.example.com/ui"},
			want:    auth.Settings{TrustNetwork: true, Hosts: []string{"proxy.example.com", "sortie.example.com"}, AllowedHostsSet: true, PublicURL: "https://sortie.example.com"},
		},
		{name: "public_url of an address with a port", section: publicURL("http://192.0.2.10:8080"), want: auth.Settings{PublicURL: "http://192.0.2.10:8080"}},
		{name: "trusted_proxies not a list", section: map[string]any{"trusted_proxies": "10.0.0.1"}, wantField: "server.trusted_proxies"},
		{name: "trusted proxy not a string", section: proxies("10.0.0.1", 42), wantField: "server.trusted_proxies[1]"},
		{name: "trusted proxy host name", section: proxies("proxy.example.com"), wantField: "server.trusted_proxies[0]"},
		{name: "trusted proxy with a port", section: proxies("10.0.0.1:443"), wantField: "server.trusted_proxies[0]"},
		{name: "trusted proxy range with a zone", section: proxies("fe80::%eth0/64"), wantField: "server.trusted_proxies[0]"},
		{name: "trusted proxy empty", section: proxies(""), wantField: "server.trusted_proxies[0]"},
		{name: "allow_insecure_transport string", section: map[string]any{"allow_insecure_transport": "true"}, wantField: "server.allow_insecure_transport"},
		{
			name:    "mapped address and host bits",
			section: proxies("::ffff:192.0.2.1", "10.0.0.5/8"),
			want:    auth.Settings{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32"), netip.MustParsePrefix("10.0.0.0/8")}},
		},
		{
			name:    "mapped range",
			section: proxies("::ffff:10.0.0.0/104"),
			want:    auth.Settings{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := resolveServerAuth(tt.section)

			if tt.wantField != "" {
				var configErr *config.ConfigError
				if !errors.As(err, &configErr) || configErr.Field != tt.wantField {
					t.Fatalf("resolveServerAuth(%v) = %+v, %v, want *config.ConfigError on %q", tt.section, got, err, tt.wantField)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveServerAuth(%v) unexpected error: %v", tt.section, err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("resolveServerAuth(%v) = %+v, want %+v", tt.section, got, tt.want)
			}
		})
	}
}

func TestResolveServerTLS(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		tls       any
		wantField string
	}{
		{name: "not a map", tls: "on", wantField: "server.tls"},
		{name: "certificate without a key", tls: map[string]any{"cert_file": "c.pem"}, wantField: "server.tls.key_file"},
		{name: "key without a certificate", tls: map[string]any{"key_file": "k.pem"}, wantField: "server.tls.cert_file"},
		{name: "path not a string", tls: map[string]any{"cert_file": 42, "key_file": "k.pem"}, wantField: "server.tls.cert_file"},
		{name: "empty paths", tls: map[string]any{"cert_file": "", "key_file": ""}, wantField: "server.tls.cert_file"},
		{name: "empty map", tls: map[string]any{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := resolveServerTLS(map[string]any{"tls": tt.tls})

			var field string
			if configErr, ok := errors.AsType[*config.ConfigError](err); ok {
				field = configErr.Field
			}
			if got != (serverTLS{}) || field != tt.wantField || (err == nil) != (tt.wantField == "") {
				t.Errorf("resolveServerTLS(tls: %v) = %+v, %v, want no files and an error on %q", tt.tls, got, err, tt.wantField)
			}
		})
	}
}

func TestResolveLogLevel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		flagValue  string
		flagSet    bool
		extensions map[string]any
		wantLevel  slog.Level
		wantErr    bool
	}{
		{
			name:      "flag set: debug",
			flagValue: "debug",
			flagSet:   true,
			wantLevel: slog.LevelDebug,
		},
		{
			name:       "flag set: error",
			flagValue:  "error",
			flagSet:    true,
			extensions: nil,
			wantLevel:  slog.LevelError,
		},
		{
			name:      "flag set: invalid",
			flagValue: "bogus",
			flagSet:   true,
			wantErr:   true,
		},
		{
			name:       "flag set overrides config",
			flagValue:  "debug",
			flagSet:    true,
			extensions: map[string]any{"logging": map[string]any{"level": "error"}},
			wantLevel:  slog.LevelDebug,
		},
		{
			name:       "extension: warn",
			flagSet:    false,
			extensions: map[string]any{"logging": map[string]any{"level": "warn"}},
			wantLevel:  slog.LevelWarn,
		},
		{
			name:       "extension: case insensitive",
			flagSet:    false,
			extensions: map[string]any{"logging": map[string]any{"level": "DEBUG"}},
			wantLevel:  slog.LevelDebug,
		},
		{
			name:       "extension: invalid string",
			flagSet:    false,
			extensions: map[string]any{"logging": map[string]any{"level": "bogus"}},
			wantErr:    true,
		},
		{
			name:       "extension: non-string type (int)",
			flagSet:    false,
			extensions: map[string]any{"logging": map[string]any{"level": 42}},
			wantErr:    true,
		},
		{
			name:       "no logging block",
			flagSet:    false,
			extensions: map[string]any{},
			wantLevel:  slog.LevelInfo,
		},
		{
			name:       "nil extensions",
			flagSet:    false,
			extensions: nil,
			wantLevel:  slog.LevelInfo,
		},
		{
			name:       "logging block without level key",
			flagSet:    false,
			extensions: map[string]any{"logging": map[string]any{"format": "json"}},
			wantLevel:  slog.LevelInfo,
		},
		{
			name:       "logging block is not a map",
			flagSet:    false,
			extensions: map[string]any{"logging": "not-a-map"},
			wantLevel:  slog.LevelInfo,
		},
		{
			name:       "extension: null value (YAML null)",
			flagSet:    false,
			extensions: map[string]any{"logging": map[string]any{"level": nil}},
			wantLevel:  slog.LevelInfo,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			loggingSection, _ := tt.extensions["logging"].(map[string]any)
			got, err := resolveLogLevel(tt.flagValue, tt.flagSet, loggingSection)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("resolveLogLevel(%q, %v, ...) = %v, want error", tt.flagValue, tt.flagSet, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveLogLevel(%q, %v, ...) unexpected error: %v", tt.flagValue, tt.flagSet, err)
			}
			if got != tt.wantLevel {
				t.Errorf("resolveLogLevel(%q, %v, ...) = %v, want %v", tt.flagValue, tt.flagSet, got, tt.wantLevel)
			}
		})
	}
}

// minimalWorkflowWithLogLevel returns a WORKFLOW.md with the given level
// set in the logging.level extension key.

func TestResolveLogFormat(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		flagValue  string
		flagSet    bool
		extensions map[string]any
		wantFormat logging.Format
		wantErr    bool
	}{
		{
			name:       "flag set: json",
			flagValue:  "json",
			flagSet:    true,
			wantFormat: logging.FormatJSON,
		},
		{
			name:       "flag set: text",
			flagValue:  "text",
			flagSet:    true,
			wantFormat: logging.FormatText,
		},
		{
			name:      "flag set: invalid",
			flagValue: "bogus",
			flagSet:   true,
			wantErr:   true,
		},
		{
			name:       "flag set overrides config",
			flagValue:  "text",
			flagSet:    true,
			extensions: map[string]any{"logging": map[string]any{"format": "json"}},
			wantFormat: logging.FormatText,
		},
		{
			name:       "extension: json",
			flagSet:    false,
			extensions: map[string]any{"logging": map[string]any{"format": "json"}},
			wantFormat: logging.FormatJSON,
		},
		{
			name:       "extension: case insensitive",
			flagSet:    false,
			extensions: map[string]any{"logging": map[string]any{"format": "JSON"}},
			wantFormat: logging.FormatJSON,
		},
		{
			name:       "extension: invalid string",
			flagSet:    false,
			extensions: map[string]any{"logging": map[string]any{"format": "yaml"}},
			wantErr:    true,
		},
		{
			name:       "extension: non-string type (int)",
			flagSet:    false,
			extensions: map[string]any{"logging": map[string]any{"format": 42}},
			wantErr:    true,
		},
		{
			name:       "no logging block",
			flagSet:    false,
			extensions: map[string]any{},
			wantFormat: logging.FormatText,
		},
		{
			name:       "nil extensions",
			flagSet:    false,
			extensions: nil,
			wantFormat: logging.FormatText,
		},
		{
			name:       "logging block without format key",
			flagSet:    false,
			extensions: map[string]any{"logging": map[string]any{"level": "info"}},
			wantFormat: logging.FormatText,
		},
		{
			name:       "logging block is not a map",
			flagSet:    false,
			extensions: map[string]any{"logging": "not-a-map"},
			wantFormat: logging.FormatText,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			loggingSection, _ := tt.extensions["logging"].(map[string]any)
			got, err := resolveLogFormat(tt.flagValue, tt.flagSet, loggingSection)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("resolveLogFormat(%q, %v, ...) = %v, want error", tt.flagValue, tt.flagSet, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveLogFormat(%q, %v, ...) unexpected error: %v", tt.flagValue, tt.flagSet, err)
			}
			if got != tt.wantFormat {
				t.Errorf("resolveLogFormat(%q, %v, ...) = %v, want %v", tt.flagValue, tt.flagSet, got, tt.wantFormat)
			}
		})
	}
}

// minimalWorkflowWithLogFormat returns a WORKFLOW.md with the given format
// set in the logging.format extension key.
