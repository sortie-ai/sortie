package main

import (
	"bytes"
	"errors"
	"fmt"
	"hash/crc32"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/sortie-ai/sortie/internal/auth"
	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/waittest"
)

func generatedToken(t *testing.T) string {
	t.Helper()
	code, stdout, stderr := stoppedRunAdmin(t, "token", "generate")
	if code != 0 {
		t.Fatalf("runAdmin(token generate) = %d, want 0; stderr: %s", code, stderr)
	}
	return strings.TrimSpace(stdout)
}

func tokenBody(token string) string {
	return strings.TrimPrefix(token, auth.APITokenPrefix+"_")
}

func writeAccessWorkflow(t *testing.T, dir, frontMatter string) {
	t.Helper()
	content := bytes.Replace(minimalWorkflow(), []byte("---\n"), []byte("---\n"+frontMatter), 1)
	writeWorkflowFileWithContent(t, dir, content)
}

func bearerStatus(t *testing.T, port int, token string) int {
	t.Helper()
	request, err := http.NewRequestWithContext(waittest.Context(t), http.MethodGet,
		"http://127.0.0.1:"+strconv.Itoa(port)+"/api/v1/state", http.NoBody)
	if err != nil {
		t.Fatalf("NewRequestWithContext() = %v, want nil", err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("GET /api/v1/state = %v, want nil", err)
	}
	defer response.Body.Close() //nolint:errcheck // only the status is read
	return response.StatusCode
}

func TestAccessDeclarationShape(t *testing.T) {
	t.Parallel()

	const (
		base    = "{revision: 1, service_accounts: [{name: ci, bindings: [{role: viewer}], tokens: [{name: main, secret: $CI_TOKEN}]}]}"
		account = "access.service_accounts[0]"
		binding = account + ".bindings[0]"
		token   = account + ".tokens[0]"
	)
	literal := generatedToken(t)
	tests := []struct {
		name      string
		old, new  string // one replacement in base
		rest      string // further front matter
		wantField string // empty for a block that loads
		wantNone  bool   // no declaration at all
	}{
		{name: "every optional key", old: base, new: `{revision: 0, service_accounts: [{name: ci, bindings: [{role: viewer, scope: root}], tokens: [{name: main, secret: "${CI_TOKEN}", role: admin}]}, {name: cd, bindings: [{role: admin}], tokens: [{name: main, secret_file: ~/token}]}]}`},
		{name: "null block", old: base, new: "null", wantNone: true},
		{name: "empty list that is allowed", old: base, new: "{revision: 1, allow_empty: true, service_accounts: []}"},
		{name: "block that is no map", old: base, new: "[]", wantField: "access"},
		{name: "unknown key of the block", old: "revision: 1", new: "revision: 1, allowEmpty: true", wantField: "access.allowEmpty"},
		{name: "unknown key of an account", old: "name: ci", new: "name: ci, role: viewer", wantField: account + ".role"},
		{name: "unknown key of a binding", old: "role: viewer", new: "role: viewer, scop: root", wantField: binding + ".scop"},
		{name: "misspelled role cap", old: "name: main", new: "name: main, rolle: viewer", wantField: token + ".rolle"},
		{name: "no revision", old: "revision: 1, ", wantField: "access.revision"},
		{name: "negative revision", old: "revision: 1", new: "revision: -1", wantField: "access.revision"},
		{name: "revision that is no integer", old: "revision: 1", new: "revision: latest", wantField: "access.revision"},
		{name: "allow_empty that is no boolean", old: "revision: 1", new: "revision: 1, allow_empty: sometimes", wantField: "access.allow_empty"},
		{name: "null list", old: base, new: "{revision: 1, allow_empty: true, service_accounts: null}", wantField: "access.service_accounts"},
		{name: "empty list", old: base, new: "{revision: 1, service_accounts: []}", wantField: "access.service_accounts"},
		{name: "account name outside the rule", old: "name: ci", new: "name: -ci", wantField: account + ".name"},
		{name: "account name twice", old: "]}]}", new: "]}, {name: CI, bindings: [{role: viewer}], tokens: [{name: main, secret: $CI_NEXT}]}]}", wantField: "access.service_accounts[1].name"},
		{name: "no binding", old: "{role: viewer}", wantField: account + ".bindings"},
		{name: "two bindings", old: "{role: viewer}", new: "{role: viewer}, {role: admin}", wantField: account + ".bindings"},
		{name: "unknown role", old: "role: viewer", new: "role: owner", wantField: binding + ".role"},
		{name: "scope other than root", old: "role: viewer", new: "role: viewer, scope: team", wantField: binding + ".scope"},
		{name: "no token", old: "{name: main, secret: $CI_TOKEN}", wantField: account + ".tokens"},
		{name: "token without a name", old: "name: main, ", wantField: token + ".name"},
		{name: "token name twice", old: "$CI_TOKEN}", new: "$CI_TOKEN}, {name: Main, secret: $CI_NEXT}", wantField: account + ".tokens[1].name"},
		{name: "unknown role cap", old: "name: main", new: "name: main, role: owner", wantField: token + ".role"},
		{name: "neither secret nor secret_file", old: ", secret: $CI_TOKEN", wantField: token},
		{name: "both secret and secret_file", old: "$CI_TOKEN", new: "$CI_TOKEN, secret_file: token", wantField: token},
		{name: "text around the reference", old: "$CI_TOKEN", new: "x$CI_TOKEN", wantField: token + ".secret"},
		{name: "literal secret", old: "$CI_TOKEN", new: literal, wantField: token + ".secret"},
		{name: "empty secret_file", old: "secret: $CI_TOKEN", new: `secret_file: ""`, wantField: token + ".secret_file"},
		{name: "variable in secret_file", old: "secret: $CI_TOKEN", new: "secret_file: $HOME/token", wantField: token + ".secret_file"},
		{name: "variable shared with tracker.api_key", rest: "tracker: {api_key: $CI_TOKEN}", wantField: "tracker.api_key"},
		{name: "shared variable in another letter case", rest: "workspace: {root: $ci_token}", wantField: "workspace.root"},
		{name: "variable that overrides a setting", old: "$CI_TOKEN", new: "$Sortie_Tracker_Api_Key", wantField: token + ".secret"},
		{name: "variable of the setup token", old: "$CI_TOKEN", new: "$Sortie_Setup_Token", wantField: token + ".secret"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if !strings.Contains(base, tt.old) {
				t.Fatalf("base block does not hold %q", tt.old)
			}
			front := "access: " + strings.Replace(base, tt.old, tt.new, 1) + "\n" + tt.rest
			var raw map[string]any
			if err := yaml.Unmarshal([]byte(front), &raw); err != nil {
				t.Fatalf("yaml.Unmarshal(%q) = %v, want nil", front, err)
			}

			cfg, err := config.NewServiceConfig(raw)
			var declaration *auth.Declaration
			if err == nil {
				declaration, err = resolveAccess(cfg)
			}

			if tt.wantField == "" {
				if err != nil || (declaration == nil) != tt.wantNone {
					t.Errorf("load of %q = declaration %v, error %v, want no declaration %t and no error", front, declaration, err, tt.wantNone)
				}
				return
			}
			var fault *config.ConfigError
			if !errors.As(err, &fault) || fault.Field != tt.wantField {
				t.Fatalf("load of %q = %v, want a *config.ConfigError on %q", front, err, tt.wantField)
			}
			if strings.Contains(err.Error(), tokenBody(literal)) {
				t.Errorf("load of %q = %v, want an error without the literal secret", front, err)
			}
		})
	}
}

func TestAccessSecretEndsStart(t *testing.T) {
	value := generatedToken(t)
	letters := auth.APITokenPrefix + "_" + strings.Repeat("g", 40)
	lettersToken := fmt.Sprintf("%s%08x", letters, crc32.ChecksumIEEE([]byte(letters)))
	const fromFile = "{name: main, secret_file: ci-token}"
	tests := []struct {
		name      string
		tokens    string
		current   string // of SORTIE_CI_TOKEN, unset when empty
		next      string // of SORTIE_CI_NEXT, unset when empty
		file      string // content of ci-token, no file when empty
		wantNamed []string
		wantFile  bool
	}{
		{name: "unset variable", tokens: "{name: main, secret: $SORTIE_CI_TOKEN}", wantNamed: []string{"SORTIE_CI_TOKEN"}},
		{name: "missing file", tokens: fromFile, wantFile: true},
		// Nothing registers a file content for masking, so a fault that quotes it shows it.
		{name: "value of another form", tokens: fromFile, file: tokenBody(value), wantFile: true},
		{name: "value of other characters with a right checksum", tokens: fromFile, file: lettersToken, wantFile: true},
		{
			name:      "one value in two entries",
			tokens:    "{name: main, secret: $SORTIE_CI_TOKEN}, {name: next, secret: $SORTIE_CI_NEXT}",
			current:   value,
			next:      value,
			wantNamed: []string{"SORTIE_CI_TOKEN", "SORTIE_CI_NEXT"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wfPath := setupRunDir(t)
			dir := filepath.Dir(wfPath)
			writeAccessWorkflow(t, dir, "access: {revision: 1, service_accounts: [{name: ci, bindings: [{role: viewer}], tokens: ["+tt.tokens+"]}]}\n")
			for name, set := range map[string]string{"SORTIE_CI_TOKEN": tt.current, "SORTIE_CI_NEXT": tt.next} {
				t.Setenv(name, set)
				if set == "" {
					os.Unsetenv(name) //nolint:errcheck,gosec // the name is well formed, and t.Setenv restores it
				}
			}
			if tt.file != "" {
				if err := os.WriteFile(filepath.Join(dir, "ci-token"), []byte(tt.file), 0o600); err != nil {
					t.Fatalf("WriteFile(ci-token) = %v, want nil", err)
				}
			}
			wantNamed := tt.wantNamed
			if tt.wantFile {
				// The log quotes the path, which doubles a Windows separator.
				wantNamed = []string{strings.Trim(strconv.Quote(filepath.Join(dir, "ci-token")), `"`)}
			}

			var stdout, stderr bytes.Buffer
			code := runUntilStarted(t, []string{"--port", "0", wfPath}, &stdout, &stderr)

			if code != 1 {
				t.Fatalf("run() = %d, want 1; stderr: %s", code, stderr.String())
			}
			for _, named := range wantNamed {
				if !strings.Contains(stderr.String(), named) {
					t.Errorf("run() stderr = %q, want it to name %q", stderr.String(), named)
				}
			}
			if strings.Contains(stderr.String(), tokenBody(value)) {
				t.Errorf("run() stderr = %q, want it without the secret value", stderr.String())
			}
		})
	}
}

func TestAccessDeclaredTokenAcrossStarts(t *testing.T) {
	// Hooks inherit only SORTIE_ variables, so another name would never reach one.
	const variable = "SORTIE_CI_TOKEN"
	first, second := generatedToken(t), generatedToken(t)
	wfPath := setupRunDir(t)
	dir := filepath.Dir(wfPath)
	root := filepath.Join(dir, "ws")
	record := filepath.Join(root, "hook-saw")
	script := `if [ -n "${SORTIE_CI_TOKEN+x}" ]; then echo seen; else echo unseen; fi > ../hook-saw`
	if runtime.GOOS == "windows" {
		script = `if defined SORTIE_CI_TOKEN (echo seen>..\hook-saw) else (echo unseen>..\hook-saw)`
	}
	writeAccessWorkflow(t, dir, `access: {revision: 1, service_accounts: [{name: ci, bindings: [{role: viewer}], tokens: [{name: ci-main, secret: $SORTIE_CI_TOKEN}]}]}
workspace:
  root: '`+root+`'
hooks:
  before_remove: |
    `+script+"\n")
	if err := os.WriteFile(filepath.Join(dir, "issues.json"), []byte(`[{"id":"10001","identifier":"PROJ-1","title":"Done issue","state":"Done"}]`), 0o600); err != nil {
		t.Fatalf("WriteFile(issues.json) = %v, want nil", err)
	}

	starts := []struct {
		name  string
		value string
		want  []int // of first, then of second
	}{
		{name: "first start", value: first, want: []int{http.StatusOK, http.StatusUnauthorized}},
		{name: "changed variable", value: second, want: []int{http.StatusUnauthorized, http.StatusOK}},
		{name: "old value restored", value: first, want: []int{http.StatusUnauthorized, http.StatusOK}},
	}
	var log bytes.Buffer
	for _, start := range starts {
		t.Setenv(variable, start.value)
		if err := os.MkdirAll(filepath.Join(root, "PROJ-1"), 0o750); err != nil {
			t.Fatalf("%s: MkdirAll(workspace) = %v, want nil", start.name, err)
		}
		if err := os.RemoveAll(record); err != nil {
			t.Fatalf("%s: RemoveAll(%q) = %v, want nil", start.name, record, err)
		}
		port := freePort(t)
		var got []int
		var left bool
		useTokens := func() {
			_, left = os.LookupEnv(variable)
			got = []int{bearerStatus(t, port, first), bearerStatus(t, port, second)}
		}

		code := runUntilStarted(t, []string{"--log-level", "debug", "--port", strconv.Itoa(port), wfPath}, &log, &log, useTokens)

		if code != 0 {
			t.Fatalf("%s: run() = %d, want 0; log: %s", start.name, code, log.String())
		}
		if !slices.Equal(got, start.want) {
			t.Errorf("%s: statuses of state with the first and the second value = %v, want %v", start.name, got, start.want)
		}
		if left {
			t.Errorf("%s: LookupEnv(%q) after the start reports set, want unset", start.name, variable)
		}
		if saw, err := os.ReadFile(record); strings.TrimSpace(string(saw)) != "unseen" {
			t.Errorf("%s: before_remove hook recorded %q, %v, want %q; log: %s", start.name, saw, err, "unseen", log.String())
		}
	}

	files := stoppedFiles(t, dir)
	if !strings.Contains(files[".sortie.db"], "ci-main") {
		t.Fatalf("database file does not hold the token name %q, so a search of it proves nothing", "ci-main")
	}
	files["the log"] = log.String()
	for name, content := range files {
		for _, value := range []string{first, second} {
			if strings.Contains(content, tokenBody(value)) {
				t.Errorf("%s holds a declared secret value, want none", name)
			}
		}
	}
}
