package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/sortie-ai/sortie/internal/agent/usage"
	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/registry"
)

type errWriter struct{ err error }

func unknownTrackerKindWorkflow() []byte {
	return []byte(`---
polling:
  interval_ms: 30000
tracker:
  kind: nonexistent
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

func jiraEmptyAPIKeyWorkflow() []byte {
	return []byte(`---
polling:
  interval_ms: 30000
tracker:
  kind: jira
  api_key: "$SORTIE_TEST_NONEXISTENT_VAR_198"
  project: TEST
  active_states:
    - In Progress
  terminal_states:
    - Done
agent:
  kind: mock
---
Do {{ .issue.title }}.
`)
}

func TestValidateValidWorkflow(t *testing.T) {
	wfPath := setupRunDir(t)

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(validate) = %d, want 0; stderr: %s", code, stderr.String())
	}
	const wantMockNoToolChannelWarning = "warning: agent.kind.no_tool_channel: agent kind \"mock\" has no tool execution channel: Sortie's tools are neither advertised nor callable for it\n"
	if stderr.String() != wantMockNoToolChannelWarning {
		t.Errorf("stderr = %q, want %q", stderr.String(), wantMockNoToolChannelWarning)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want empty (text format produces no output on success)", stdout.String())
	}
}

func TestValidateValidWorkflowJSON(t *testing.T) {
	wfPath := setupRunDir(t)

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(validate --format json) = %d, want 0; stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if !out.Valid {
		t.Errorf("validateOutput.Valid = false, want true")
	}
	if out.Errors == nil {
		t.Errorf("validateOutput.Errors = nil, want [] (must not be null in JSON)")
	}
	if len(out.Errors) != 0 {
		t.Errorf("validateOutput.Errors = %v, want empty slice", out.Errors)
	}

	raw := stdout.String()
	if !strings.Contains(raw, `"errors":[]`) {
		t.Errorf("JSON output = %q, want to contain %q", raw, `"errors":[]`)
	}

	if len(out.Warnings) != 1 || out.Warnings[0].Check != "agent.kind.no_tool_channel" {
		t.Errorf("validateOutput.Warnings = %v, want one agent.kind.no_tool_channel warning", out.Warnings)
	}
}

func TestValidateDefaultPath(t *testing.T) {
	setupRunDir(t)

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(validate) = %d, want 0; stderr: %s", code, stderr.String())
	}
}

func TestValidateMissingFile(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "/nonexistent/sortie-test-workflow.md"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate /nonexistent) = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "workflow") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "workflow")
	}
}

func TestValidateMissingFileJSON(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", "/nonexistent/sortie-test-workflow.md"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate --format json /nonexistent) = %d, want 1", code)
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if out.Valid {
		t.Errorf("validateOutput.Valid = true, want false")
	}
	if len(out.Errors) == 0 {
		t.Errorf("validateOutput.Errors is empty, want at least one diagnostic")
	}
	if len(out.Errors) > 0 && !strings.Contains(out.Errors[0].Check, "workflow") {
		t.Errorf("validateOutput.Errors[0].Check = %q, want to contain %q", out.Errors[0].Check, "workflow")
	}
}

func TestValidateMissingTrackerKind(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, noTrackerKindWorkflow())

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate) = %d, want 1; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "tracker.kind") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "tracker.kind")
	}
}

func TestValidateMissingTrackerKindJSON(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, noTrackerKindWorkflow())

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate --format json) = %d, want 1", code)
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if out.Valid {
		t.Errorf("validateOutput.Valid = true, want false")
	}

	found := false
	for _, d := range out.Errors {
		if d.Check == "tracker.kind" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("validateOutput.Errors = %v, want a diagnostic with check %q", out.Errors, "tracker.kind")
	}
}

func TestValidateUnregisteredAdapter(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, unknownTrackerKindWorkflow())

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate) = %d, want 1; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "tracker_adapter") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "tracker_adapter")
	}
}

func TestValidateInvalidFormat(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "xml"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate --format xml) = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "invalid --format") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "invalid --format")
	}
}

func TestValidateExplicitTextFormat(t *testing.T) {
	wfPath := setupRunDir(t)

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "text", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(validate --format text) = %d, want 0; stderr: %s", code, stderr.String())
	}
	const wantMockNoToolChannelWarning = "warning: agent.kind.no_tool_channel: agent kind \"mock\" has no tool execution channel: Sortie's tools are neither advertised nor callable for it\n"
	if stderr.String() != wantMockNoToolChannelWarning {
		t.Errorf("stderr = %q, want %q", stderr.String(), wantMockNoToolChannelWarning)
	}
}

func TestValidateHelp(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--help"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(validate --help) = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "format") {
		t.Errorf("stdout = %q, want help text containing %q", stdout.String(), "format")
	}
}

func TestValidateUnknownFlagText(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--unknown-flag-xyz"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate --unknown-flag-xyz) = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "args: ") {
		t.Errorf("stderr = %q, want to contain %q (emitDiags prefix)", stderr.String(), "args: ")
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want empty for text-mode error", stdout.String())
	}
}

func TestValidateUnknownFlagJSON(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", "--unknown-flag-xyz"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate --format json --unknown-flag-xyz) = %d, want 1", code)
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want empty for JSON-mode error", stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if out.Valid {
		t.Errorf("validateOutput.Valid = true, want false")
	}
	if len(out.Errors) == 0 {
		t.Errorf("validateOutput.Errors is empty, want at least one diagnostic")
	}
	if len(out.Errors) > 0 && out.Errors[0].Check != "args" {
		t.Errorf("validateOutput.Errors[0].Check = %q, want %q", out.Errors[0].Check, "args")
	}
}

func TestValidateTooManyArgs(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "a.md", "b.md"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate a.md b.md) = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "too many arguments") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "too many arguments")
	}
}

func TestValidateUnresolvedEnvVar(t *testing.T) {
	t.Setenv("SORTIE_TEST_NONEXISTENT_VAR_198", "")

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, jiraEmptyAPIKeyWorkflow())

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate) = %d, want 1; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "tracker.api_key") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "tracker.api_key")
	}
}

func TestValidateDoesNotCreateDB(t *testing.T) {
	wfPath := setupRunDir(t)
	wfDir := filepath.Dir(wfPath)

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(validate) = %d, want 0; stderr: %s", code, stderr.String())
	}

	dbPath := filepath.Join(wfDir, ".sortie.db")
	if _, err := os.Stat(dbPath); err == nil {
		t.Errorf("database file %s must not be created by validate subcommand", dbPath)
	}
}

func TestValidateDoesNotStartWatcher(t *testing.T) {
	wfPath := setupRunDir(t)

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(validate) = %d, want 0; stderr: %s", code, stderr.String())
	}
}

func typoTopLevelKeyWorkflow() []byte {
	return []byte(`---
trackers:
  kind: file
tracker:
  kind: file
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

func typoSubKeyWorkflow() []byte {
	return []byte(`---
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
  typo_endpoint: "should not be here"
agent:
  kind: mock
---
Do {{ .issue.title }}.
`)
}

func typeMismatchWorkflow() []byte {
	return []byte(`---
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: mock
hooks:
  timeout_ms: not-a-number
---
Do {{ .issue.title }}.
`)
}

func nonPositiveHooksTimeoutWorkflow() []byte {
	return []byte(`---
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: mock
hooks:
  timeout_ms: -1
---
Do {{ .issue.title }}.
`)
}

func tokenRateWorkflow(frontMatter string) []byte {
	return []byte(`---
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: mock
` + frontMatter + `---
Do {{ .issue.title }}.
`)
}

func errorAndWarningWorkflow() []byte {
	return []byte(`---
trackers:
  kind: file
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

func TestValidateWarningTypoTopLevelKeyText(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, typoTopLevelKeyWorkflow())

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(validate) = %d, want 0; stderr: %s", code, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want empty (text mode, no errors)", stdout.String())
	}
	if !strings.Contains(stderr.String(), "warning:") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "warning:")
	}
	if !strings.Contains(stderr.String(), "trackers") {
		t.Errorf("stderr = %q, want to contain %q (typo key name)", stderr.String(), "trackers")
	}
}

func TestValidateWarningTypoTopLevelKeyJSON(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, typoTopLevelKeyWorkflow())

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(validate --format json) = %d, want 0; stderr: %s", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want empty (JSON mode, no fallback)", stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if !out.Valid {
		t.Errorf("validateOutput.Valid = false, want true")
	}
	if len(out.Errors) != 0 {
		t.Errorf("validateOutput.Errors = %v, want empty", out.Errors)
	}
	const wantTypoAndMockNoToolChannel = 2
	if len(out.Warnings) != wantTypoAndMockNoToolChannel {
		t.Fatalf("validateOutput.Warnings = %v (len %d), want %d", out.Warnings, len(out.Warnings), wantTypoAndMockNoToolChannel)
	}
	if out.Warnings[0].Severity != "warning" {
		t.Errorf("warnings[0].Severity = %q, want %q", out.Warnings[0].Severity, "warning")
	}
	if out.Warnings[0].Check != "unknown_key" {
		t.Errorf("warnings[0].Check = %q, want %q", out.Warnings[0].Check, "unknown_key")
	}
	if !strings.Contains(out.Warnings[0].Message, "trackers") {
		t.Errorf("warnings[0].Message = %q, want to contain %q", out.Warnings[0].Message, "trackers")
	}
	if out.Warnings[1].Check != "agent.kind.no_tool_channel" {
		t.Errorf("warnings[1].Check = %q, want %q", out.Warnings[1].Check, "agent.kind.no_tool_channel")
	}
}

func TestValidateWarningTypoSubKeyText(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, typoSubKeyWorkflow())

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(validate) = %d, want 0; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "warning:") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "warning:")
	}
	if !strings.Contains(stderr.String(), "unknown_sub_key") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "unknown_sub_key")
	}
}

func TestValidateWarningTypeMismatchText(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, typeMismatchWorkflow())

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(validate) = %d, want 0; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "warning:") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "warning:")
	}
	if !strings.Contains(stderr.String(), "type_mismatch") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "type_mismatch")
	}
}

func TestValidateWarningNonPositiveHooksTimeout(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, nonPositiveHooksTimeoutWorkflow())

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(validate) = %d, want 0; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "non-positive") {
		t.Errorf("stderr = %q, want to contain %q", stderr.String(), "non-positive")
	}
}

func TestValidateTokenRateAdvisoryWarning(t *testing.T) {
	t.Parallel()

	const modelWithoutCacheWrite = `token_rates:
  my-local-model: {input_per_mtok: 0.5, output_per_mtok: 1.5, cache_read_per_mtok: 0.05}
`

	tests := []struct {
		name          string
		frontMatter   string
		wantExit      int
		wantCheck     string
		wantCount     int
		wantInMessage string
	}{
		{
			name:        "incomplete kind entry prices nothing",
			frontMatter: "token_rates:\n  claude-code: {output_per_mtok: 15}\n",
			wantCheck:   "token_rates", wantCount: 1,
		},
		{
			name:        "each kind entry turns off per-model pricing",
			frontMatter: "token_rates:\n  claude-code: {input_per_mtok: 3, output_per_mtok: 15}\n  codex: {input_per_mtok: 2, output_per_mtok: 8}\n",
			wantCheck:   "token_rates.per_kind", wantCount: 2,
		},
		{
			name:        "unlisted model entry leaves a rate unset",
			frontMatter: modelWithoutCacheWrite,
			wantCheck:   "token_rates.model_incomplete", wantCount: 1, wantInMessage: "cache_write_per_mtok",
		},
		{
			name:        "operator table that cannot be read",
			frontMatter: "price_table:\n  replace_file: missing-prices.json\n",
			wantExit:    1, wantCheck: "price_table.replace_file", wantCount: 1,
		},
		{
			name:        "both replace keys set",
			frontMatter: "price_table:\n  replace_file: prices.json\n  replace_url: https://prices.example.com/table.json\n",
			wantExit:    1, wantCheck: "price_table.replace_conflict", wantCount: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			wfPath := writeCustomWorkflowFile(t, t.TempDir(), tokenRateWorkflow(tt.frontMatter))
			var stdout, stderr bytes.Buffer

			code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)

			var out validateOutput
			if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
				t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
			}
			diags := out.Warnings
			if tt.wantExit != 0 {
				diags = out.Errors
			}
			var matching []validateDiag
			for _, d := range diags {
				if d.Check == tt.wantCheck {
					matching = append(matching, d)
				}
			}
			if code != tt.wantExit || out.Valid != (tt.wantExit == 0) {
				t.Errorf("run(validate) = %d (valid %t), want %d (valid %t); stderr: %s", code, out.Valid, tt.wantExit, tt.wantExit == 0, stderr.String())
			}
			if len(matching) != tt.wantCount {
				t.Fatalf("diagnostics under %q = %+v, want %d of them in %+v", tt.wantCheck, matching, tt.wantCount, diags)
			}
			if tt.wantInMessage != "" && !strings.Contains(matching[0].Message, tt.wantInMessage) {
				t.Errorf("%q message = %q, want it to name %q", tt.wantCheck, matching[0].Message, tt.wantInMessage)
			}
		})
	}
}

func TestValidateErrorAndWarningsTogether(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, errorAndWarningWorkflow())

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate --format json) = %d, want 1; stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if out.Valid {
		t.Errorf("validateOutput.Valid = true, want false")
	}
	if len(out.Errors) == 0 {
		t.Errorf("validateOutput.Errors is empty, want at least one error diagnostic")
	}
	if len(out.Warnings) == 0 {
		t.Errorf("validateOutput.Warnings is empty, want at least one warning diagnostic")
	}
	foundTrackerKind := false
	for _, d := range out.Errors {
		if d.Check == "tracker.kind" {
			foundTrackerKind = true
			if d.Severity != "error" {
				t.Errorf("errors[tracker.kind].Severity = %q, want %q", d.Severity, "error")
			}
		}
	}
	if !foundTrackerKind {
		t.Errorf("validateOutput.Errors = %v, want a diagnostic with check %q", out.Errors, "tracker.kind")
	}
	foundTrackers := false
	for _, w := range out.Warnings {
		if w.Check == "unknown_key" && strings.Contains(w.Message, "trackers") {
			foundTrackers = true
			if w.Severity != "warning" {
				t.Errorf("warnings[unknown_key].Severity = %q, want %q", w.Severity, "warning")
			}
		}
	}
	if !foundTrackers {
		t.Errorf("validateOutput.Warnings = %v, want a warning with check %q containing %q", out.Warnings, "unknown_key", "trackers")
	}
}

func dotContextWorkflow() []byte {
	return []byte(`---
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: mock
---
{{ range .issue.labels }}{{ .issue.title }}{{ end }}
`)
}

func unknownVarWorkflow() []byte {
	return []byte(`---
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: mock
---
{{ .config }}
`)
}

func unknownFieldWorkflow() []byte {
	return []byte(`---
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: mock
---
{{ .run.nonexistent }}
`)
}

func multipleTemplateWarningWorkflow() []byte {
	return []byte(`---
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: mock
---
{{ range .issue.labels }}{{ .issue.title }}{{ $.config }}{{ end }}
`)
}

func TestValidateTemplateWarnings(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		workflow []byte
		check    string
	}{
		{"dot context", dotContextWorkflow(), "dot_context"},
		{"unknown var", unknownVarWorkflow(), "unknown_var"},
		{"unknown field", unknownFieldWorkflow(), "unknown_field"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			wfPath := writeCustomWorkflowFile(t, t.TempDir(), tt.workflow)

			code, out := runValidateJSON(t, wfPath)
			textCode, stderr := runValidateWorkflow(t, tt.workflow)

			if code != 0 || !out.Valid || len(out.Errors) != 0 {
				t.Errorf("validate --format json = exit %d, valid %v, errors %v, want exit 0, valid true, no errors", code, out.Valid, out.Errors)
			}
			if !slices.ContainsFunc(out.Warnings, func(d validateDiag) bool { return d.Check == tt.check && d.Severity == "warning" }) {
				t.Errorf("validateOutput.Warnings = %v, want a warning with check %q", out.Warnings, tt.check)
			}
			if textCode != 0 || !strings.Contains(stderr, "warning:") || !strings.Contains(stderr, tt.check) {
				t.Errorf("validate = exit %d, stderr %q, want exit 0 and a %q warning", textCode, stderr, tt.check)
			}
		})
	}
}

func TestValidateTemplateMultipleWarnings(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, multipleTemplateWarningWorkflow())

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(validate --format json) = %d, want 0; stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q): %v", stdout.String(), err)
	}
	if !out.Valid {
		t.Errorf("validateOutput.Valid = false, want true")
	}
	if len(out.Errors) != 0 {
		t.Errorf("validateOutput.Errors = %v, want empty", out.Errors)
	}
	hasDotContext := false
	hasUnknownVar := false
	for _, w := range out.Warnings {
		if w.Check == "dot_context" {
			hasDotContext = true
		}
		if w.Check == "unknown_var" {
			hasUnknownVar = true
		}
	}
	if !hasDotContext {
		t.Errorf("validateOutput.Warnings = %v, want at least one %q warning", out.Warnings, "dot_context")
	}
	if !hasUnknownVar {
		t.Errorf("validateOutput.Warnings = %v, want at least one %q warning", out.Warnings, "unknown_var")
	}
}

func TestValidateTemplateCleanNoWarnings(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, minimalWorkflow())

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"validate", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(validate) = %d, want 0; stderr: %s", code, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want empty", stdout.String())
	}
	got := stderr.String()
	if strings.Contains(got, "dot_context") || strings.Contains(got, "unknown_var") || strings.Contains(got, "unknown_field") {
		t.Errorf("stderr = %q, want no template warnings for a clean workflow", got)
	}
}

func allContinuationKeysWorkflow() []byte {
	return []byte(`---
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: mock
---
{{ if .ci_failure }}x{{ end }}
{{ if .review_comments }}x{{ end }}
{{ if .bot_review_comments }}x{{ end }}
{{ if .merge_conflict }}x{{ end }}
{{ if .label_review }}x{{ end }}
{{ if .label_fix }}x{{ end }}
{{ .ci_failure.status }}
{{ .merge_conflict.base }}
{{ .label_review.actor }}
{{ .label_fix.branch }}
{{ range .review_comments }}{{ .body }}{{ end }}
{{ range .bot_review_comments }}{{ .body }}{{ end }}
{{ .not_a_reaction }}
`)
}

func TestValidateTemplateContinuationKeysCleanJSON(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, allContinuationKeysWorkflow())

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(validate --format json) = %d, want 0; stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q): %v", stdout.String(), err)
	}
	if !out.Valid {
		t.Errorf("validateOutput.Valid = false, want true")
	}

	var unknownVarWarnings []validateDiag
	for _, w := range out.Warnings {
		switch w.Check {
		case "unknown_var":
			unknownVarWarnings = append(unknownVarWarnings, w)
		case "unknown_field", "dot_context":
			t.Errorf("validateOutput.Warnings contains check=%q: %v, want no %q or %q warnings for the continuation keys and their documented fields",
				w.Check, w, "unknown_field", "dot_context")
		}
	}
	if len(unknownVarWarnings) != 1 {
		t.Fatalf("validateOutput.Warnings has %d unknown_var entries, want exactly 1: %v", len(unknownVarWarnings), unknownVarWarnings)
	}
	got := unknownVarWarnings[0]
	if !strings.Contains(got.Message, ".not_a_reaction") {
		t.Errorf("unknown_var warning message = %q, want to contain %q", got.Message, ".not_a_reaction")
	}
	if !strings.HasPrefix(got.Message, wfPath+" (line ") {
		t.Errorf("unknown_var warning message = %q, want prefix %q", got.Message, wfPath+" (line ")
	}
}

func TestWriteJSON(t *testing.T) {
	t.Parallel()

	t.Run("success returns nil", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer
		if err := writeJSON(&buf, validateOutput{Valid: true, Errors: []validateDiag{}}); err != nil {
			t.Errorf("writeJSON() unexpected error: %v", err)
		}
		if buf.Len() == 0 {
			t.Error("writeJSON() wrote nothing to the buffer")
		}
	})

	t.Run("writer failure is returned as error", func(t *testing.T) {
		t.Parallel()

		w := errWriter{err: fmt.Errorf("disk full")}
		if err := writeJSON(w, validateOutput{Valid: false, Errors: []validateDiag{}}); err == nil {
			t.Error("writeJSON() expected error from failing writer, got nil")
		}
	})
}

func TestEmitDiagsJSONFallback(t *testing.T) {
	t.Parallel()

	diags := []validateDiag{
		{Severity: "error", Check: "tracker.kind", Message: "tracker kind is required"},
	}
	var stderr bytes.Buffer
	emitDiags(errWriter{err: fmt.Errorf("disk full")}, &stderr, "json", diags, nil, nil)

	got := stderr.String()
	if !strings.Contains(got, "tracker.kind") {
		t.Errorf("stderr = %q, want to contain %q (fallback text)", got, "tracker.kind")
	}
	if !strings.Contains(got, "tracker kind is required") {
		t.Errorf("stderr = %q, want to contain %q (fallback text)", got, "tracker kind is required")
	}
}

func TestRunValidateJSONSuccessStdoutFails(t *testing.T) {
	// claude-code rather than mock: mock always draws a no-tool-channel warning, which would give emitDiags something to print.
	dir := t.TempDir()
	t.Chdir(dir)
	writeIssuesFixture(t, dir)
	wfPath := writeWorkflowFileWithContent(t, dir, []byte(`---
polling:
  interval_ms: 30000
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: claude-code
  command: /usr/bin/true
file:
  path: issues.json
---
Do {{ .issue.title }}.
`))

	var stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", wfPath},
		errWriter{err: fmt.Errorf("disk full")}, &stderr)
	if code != 0 {
		t.Fatalf("run(validate --format json) with failing stdout = %d, want 0; stderr: %s",
			code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want empty (no diags to fall back on)", stderr.String())
	}
}

func githubInvalidProjectWorkflow() []byte {
	return []byte(`---
polling:
  interval_ms: 30000
tracker:
  kind: github
  api_key: "tok"
  project: "notvalid"
  active_states:
    - backlog
  terminal_states:
    - done
agent:
  kind: mock
---
Do {{ .issue.title }}.
`)
}

func githubStateOverlapWorkflow() []byte {
	return []byte(`---
polling:
  interval_ms: 30000
tracker:
  kind: github
  api_key: "tok"
  project: "sortie-ai/sortie"
  active_states:
    - backlog
    - done
  terminal_states:
    - done
agent:
  kind: mock
---
Do {{ .issue.title }}.
`)
}

func githubMissingAPIKeyWorkflow() []byte {
	return []byte(`---
polling:
  interval_ms: 30000
tracker:
  kind: github
  api_key: "$SORTIE_TEST_NONEXISTENT_VAR_303"
  project: "sortie-ai/sortie"
  active_states:
    - backlog
  terminal_states:
    - done
agent:
  kind: mock
---
Do {{ .issue.title }}.
`)
}

func TestValidateGitHubInvalidProject(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, githubInvalidProjectWorkflow())

	t.Run("text output", func(t *testing.T) {
		t.Parallel()

		var stdout, stderr bytes.Buffer
		ctx := context.Background()

		code := run(ctx, []string{"validate", wfPath}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("run(validate) = %d, want 1; stderr: %s", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "tracker.project.format") {
			t.Errorf("stderr = %q, want to contain %q", stderr.String(), "tracker.project.format")
		}
	})

	t.Run("json output", func(t *testing.T) {
		t.Parallel()

		var stdout, stderr bytes.Buffer
		ctx := context.Background()

		code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("run(validate --format json) = %d, want 1; stderr: %s", code, stderr.String())
		}

		var out validateOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
		}
		if out.Valid {
			t.Errorf("validateOutput.Valid = true, want false")
		}

		found := false
		for _, e := range out.Errors {
			if e.Check == "tracker.project.format" {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("validateOutput.Errors = %v, want entry with check %q", out.Errors, "tracker.project.format")
		}
	})
}

func TestValidateGitHubStateOverlapWarning(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, githubStateOverlapWorkflow())

	t.Run("text output", func(t *testing.T) {
		t.Parallel()

		var stdout, stderr bytes.Buffer
		ctx := context.Background()

		code := run(ctx, []string{"validate", wfPath}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("run(validate) = %d, want 0; stderr: %s", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "tracker.states.overlap") {
			t.Errorf("stderr = %q, want to contain %q", stderr.String(), "tracker.states.overlap")
		}
	})

	t.Run("json output", func(t *testing.T) {
		t.Parallel()

		var stdout, stderr bytes.Buffer
		ctx := context.Background()

		code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("run(validate --format json) = %d, want 0; stderr: %s", code, stderr.String())
		}

		var out validateOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
		}
		if !out.Valid {
			t.Errorf("validateOutput.Valid = false, want true")
		}
		if len(out.Errors) != 0 {
			t.Errorf("validateOutput.Errors = %v, want empty", out.Errors)
		}

		found := false
		for _, w := range out.Warnings {
			if w.Check == "tracker.states.overlap" {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("validateOutput.Warnings = %v, want entry with check %q", out.Warnings, "tracker.states.overlap")
		}
	})
}

func TestValidateGitHubTokenHintWarning(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "ghp_test_token_validate_hint")

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, githubMissingAPIKeyWorkflow())

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate --format json) = %d, want 1 (generic api_key error); stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if out.Valid {
		t.Errorf("validateOutput.Valid = true, want false")
	}

	foundErr := false
	for _, e := range out.Errors {
		if e.Check == "tracker.api_key" {
			foundErr = true
			break
		}
	}
	if !foundErr {
		t.Errorf("validateOutput.Errors = %v, want entry with check %q", out.Errors, "tracker.api_key")
	}

	foundWarn := false
	for _, w := range out.Warnings {
		if w.Check == "tracker.api_key.github_token_hint" {
			foundWarn = true
			break
		}
	}
	if !foundWarn {
		t.Errorf("validateOutput.Warnings = %v, want entry with check %q", out.Warnings, "tracker.api_key.github_token_hint")
	}
}

func codexInteractiveApprovalPolicyWorkflow() []byte {
	return []byte(`---
polling:
  interval_ms: 30000
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: codex
  command: /usr/bin/true
codex:
  approval_policy: untrusted
file:
  path: issues.json
---
Do {{ .issue.title }}.
`)
}

func TestValidateAgentConfigOfflineVerdict(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, codexInteractiveApprovalPolicyWorkflow())

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate --format json) = %d, want 1; stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if out.Valid {
		t.Errorf("validateOutput.Valid = true, want false")
	}

	foundErr := false
	for _, e := range out.Errors {
		if e.Check == "codex.approval_policy.interactive" {
			foundErr = true
			break
		}
	}
	if !foundErr {
		t.Errorf("validateOutput.Errors = %v, want entry with check %q", out.Errors, "codex.approval_policy.interactive")
	}
}

func retiredCopilotKindWorkflow() []byte {
	return []byte(`---
polling:
  interval_ms: 30000
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: copilot-cli
  command: /usr/bin/true
copilot-cli:
  allowed_tools: bash
file:
  path: issues.json
---
Do {{ .issue.title }}.
`)
}

func TestValidateAgentConfigOfflineVerdict_RetiredCopilotKind(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, retiredCopilotKindWorkflow())

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(validate --format json) = %d, want 0; stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if !out.Valid {
		t.Errorf("validateOutput.Valid = false, want true (a warning must not fail validation)")
	}

	checks := diagChecks(out.Warnings)
	if !slices.Contains(checks, "agent.kind.retired") {
		t.Errorf("validateOutput.Warnings checks = %v, want entry %q", checks, "agent.kind.retired")
	}
	if slices.Contains(checks, "copilot-cli.allowed_tools.auto_deny") {
		t.Errorf("validateOutput.Warnings checks = %v, want no entry %q", checks, "copilot-cli.allowed_tools.auto_deny")
	}
}

func opencodeToolOverlapWorkflow() []byte {
	return []byte(`---
polling:
  interval_ms: 30000
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: opencode
  command: /usr/bin/true
opencode:
  allowed_tools:
    - bash
  denied_tools:
    - bash
file:
  path: issues.json
---
Do {{ .issue.title }}.
`)
}

func TestValidateAgentConfigOfflineVerdict_ConvertedOpenCodeToolOverlap(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, opencodeToolOverlapWorkflow())

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate --format json) = %d, want 1; stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if out.Valid {
		t.Errorf("validateOutput.Valid = true, want false")
	}

	if !slices.ContainsFunc(out.Errors, func(d validateDiag) bool { return d.Check == "config.opencode.allowed_tools" }) {
		t.Errorf("validateOutput.Errors = %v, want entry with check %q", out.Errors, "config.opencode.allowed_tools")
	}
}

func effortWorkflow(kind, effortBlock string) []byte {
	agentBlock := "agent:\n  kind: " + kind + "\n"
	if kind != "mock" {
		agentBlock += "  command: /usr/bin/true\n"
	}
	return []byte("---\n" +
		"polling:\n  interval_ms: 30000\n" +
		"tracker:\n  kind: file\n  active_states:\n    - To Do\n  terminal_states:\n    - Done\n" +
		agentBlock +
		effortBlock +
		"file:\n  path: issues.json\n" +
		"---\nDo {{ .issue.title }}.\n")
}

func validateEffortJSON(t *testing.T, content []byte) (int, validateOutput) {
	t.Helper()

	wfPath := writeCustomWorkflowFile(t, t.TempDir(), content)

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v; stderr: %s", stdout.String(), err, stderr.String())
	}
	return code, out
}

func TestValidateEffortNotForwarded(t *testing.T) {
	t.Parallel()

	const wantCheck = "agent.effort.not_forwarded"

	tests := []struct {
		name        string
		kind        string
		effortBlock string
		wantWarning bool
	}{
		{name: "mock with effort", kind: "mock", effortBlock: "mock:\n  " + registry.EffortKey + ": high\n", wantWarning: true},
		{name: "claude-code with effort forwards it", kind: "claude-code", effortBlock: "claude-code:\n  " + registry.EffortKey + ": high\n"},
		{name: "agent-client-protocol with effort forwards it", kind: "agent-client-protocol", effortBlock: "agent-client-protocol:\n  " + registry.EffortKey + ": high\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			wantCode, _ := validateEffortJSON(t, effortWorkflow(tt.kind, ""))

			code, out := validateEffortJSON(t, effortWorkflow(tt.kind, tt.effortBlock))

			if code != wantCode {
				t.Errorf("run(validate) with effort = %d, want %d, the code without the key", code, wantCode)
			}
			var got *validateDiag
			for i := range out.Warnings {
				if out.Warnings[i].Check == wantCheck {
					got = &out.Warnings[i]
				}
			}
			if !tt.wantWarning {
				if got != nil {
					t.Errorf("validateOutput.Warnings = %+v, want no %q", out.Warnings, wantCheck)
				}
				return
			}
			if got == nil {
				t.Fatalf("validateOutput.Warnings = %+v, want a warning under %q", out.Warnings, wantCheck)
			}
			if got.Severity != "warning" {
				t.Errorf("warning Severity = %q, want %q", got.Severity, "warning")
			}
		})
	}
}

func TestValidateEffortNotForwardedText(t *testing.T) {
	t.Parallel()

	wfPath := writeCustomWorkflowFile(t, t.TempDir(), effortWorkflow("mock", "mock:\n  "+registry.EffortKey+": high\n"))

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"validate", wfPath}, &stdout, &stderr)

	if code != 0 {
		t.Fatalf("run(validate) = %d, want 0; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "warning:") || !strings.Contains(stderr.String(), "agent.effort.not_forwarded") {
		t.Errorf("stderr = %q, want a warning naming %q", stderr.String(), "agent.effort.not_forwarded")
	}
}

var registerDeprecatedOrderFixture = sync.OnceFunc(func() {
	registry.Agents.RegisterWithMeta("deprecated-order-fixture",
		func() (domain.AgentAdapter, error) {
			return nil, errors.New("fixture kind is never constructed")
		},
		registry.AgentMeta{
			Deprecation: &registry.AgentDeprecation{Replacement: "mock"},
			UsageSources: usage.Sources{Live: usage.Source{
				Category: usage.SourceOutput,
				Strategy: usage.StrategyLive,
				Spend:    usage.SpendDeclaration{Shape: usage.SpendProcessCumulative},
			}},
		})
})

func TestWorkflowAdvisories_EffortAdvisoryFollowsDeprecations(t *testing.T) {
	t.Parallel()

	registerDeprecatedOrderFixture()
	cfg := config.ServiceConfig{
		Agent:    config.AgentConfig{Kind: "deprecated-order-fixture"},
		Dispatch: config.DispatchConfig{Default: config.DispatchSelection{AgentKind: "mock"}},
	}
	cfg.SetExtensionSection("mock", map[string]any{registry.EffortKey: "high"})

	var got []string
	for _, advisory := range workflowAdvisories(cfg) {
		got = append(got, advisory.Check)
	}

	want := []string{"agent.kind.deprecated", "agent.effort.not_forwarded"}
	if !slices.Equal(got, want) {
		t.Errorf("workflowAdvisories(...) checks = %v, want %v", got, want)
	}
}

func claudeCodeInteractivePermissionModeWorkflow() []byte {
	return []byte(`---
polling:
  interval_ms: 30000
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: claude-code
  command: /usr/bin/true
claude-code:
  permission_mode: acceptEdits
file:
  path: issues.json
---
Do {{ .issue.title }}.
`)
}

func TestValidateAgentConfigOfflineVerdict_ClaudeCodePermissionMode(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, claudeCodeInteractivePermissionModeWorkflow())

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate --format json) = %d, want 1; stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if out.Valid {
		t.Errorf("validateOutput.Valid = true, want false")
	}

	foundErr := false
	for _, e := range out.Errors {
		if e.Check == "claude-code.permission_mode.interactive" {
			foundErr = true
			break
		}
	}
	if !foundErr {
		t.Errorf("validateOutput.Errors = %v, want entry with check %q", out.Errors, "claude-code.permission_mode.interactive")
	}
}

const wantSessionResumeMessage = "claude-code.session_persistence stops this agent kind from resuming a session across separate agent launches, " +
	"but Sortie resumes an issue's earlier session on a continuation, including one queued before a restart, on the retry after a stall while Sortie keeps running, and on the first run after a person releases a park, " +
	"and every such turn fails. Change claude-code.session_persistence, or use an agent kind that can resume a session."

func claudeCodeSessionResumeWorkflow(maxTurns, sessionPersistence string) []byte {
	agentBlock := "agent:\n  kind: claude-code\n  command: /usr/bin/true\n"
	if maxTurns != "" {
		agentBlock += "  max_turns: " + maxTurns + "\n"
	}
	claudeBlock := ""
	if sessionPersistence != "" {
		claudeBlock = "claude-code:\n  session_persistence: " + sessionPersistence + "\n"
	}
	return []byte("---\n" +
		"polling:\n  interval_ms: 30000\n" +
		"tracker:\n  kind: file\n  active_states:\n    - To Do\n  terminal_states:\n    - Done\n" +
		agentBlock +
		claudeBlock +
		"file:\n  path: issues.json\n" +
		"---\nDo {{ .issue.title }}.\n")
}

func TestValidateAgentConfigOfflineVerdict_ClaudeCodeSessionResume(t *testing.T) {
	t.Parallel()

	t.Run("json", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		wfPath := writeCustomWorkflowFile(t, dir, claudeCodeSessionResumeWorkflow("", "false"))

		var stdout, stderr bytes.Buffer
		ctx := context.Background()

		code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("run(validate --format json) = %d, want 1; stderr: %s", code, stderr.String())
		}

		var out validateOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
		}
		if out.Valid {
			t.Errorf("validateOutput.Valid = true, want false")
		}

		var got []validateDiag
		for _, e := range out.Errors {
			if e.Check == "agent.kind.session_resume" {
				got = append(got, e)
			}
		}
		if len(got) != 1 {
			t.Fatalf("validateOutput.Errors = %v, want exactly one entry with check %q", out.Errors, "agent.kind.session_resume")
		}
		if got[0].Message != wantSessionResumeMessage {
			t.Errorf("validateOutput.Errors[0].Message = %q, want %q", got[0].Message, wantSessionResumeMessage)
		}
	})

	t.Run("text", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		wfPath := writeCustomWorkflowFile(t, dir, claudeCodeSessionResumeWorkflow("", "false"))

		var stdout, stderr bytes.Buffer
		ctx := context.Background()

		code := run(ctx, []string{"validate", wfPath}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("run(validate) = %d, want 1; stdout: %s", code, stdout.String())
		}

		wantLine := "error: agent.kind.session_resume: " + wantSessionResumeMessage + "\n"
		if stderr.String() != wantLine {
			t.Errorf("stderr = %q, want %q", stderr.String(), wantLine)
		}
	})
}

func TestValidateAgentConfigOfflineVerdict_ClaudeCodeSessionResumeFalsifiers(t *testing.T) {
	t.Parallel()

	t.Run("max_turns absent with session_persistence absent draws nothing", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		wfPath := writeCustomWorkflowFile(t, dir, claudeCodeSessionResumeWorkflow("5", ""))

		var stdout, stderr bytes.Buffer
		code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("run(validate --format json) = %d, want 0; stderr: %s", code, stderr.String())
		}

		var out validateOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
		}
		for _, e := range out.Errors {
			if e.Check == "agent.kind.session_resume" {
				t.Errorf("validateOutput.Errors contains %v, want no agent.kind.session_resume entry", out.Errors)
			}
		}
	})

	t.Run("max_turns 5 with session_persistence false draws the diagnostic", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		wfPath := writeCustomWorkflowFile(t, dir, claudeCodeSessionResumeWorkflow("5", "false"))

		var stdout, stderr bytes.Buffer
		code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("run(validate --format json) = %d, want 1; stderr: %s", code, stderr.String())
		}

		var out validateOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
		}
		found := false
		for _, e := range out.Errors {
			if e.Check == "agent.kind.session_resume" {
				found = true
			}
		}
		if !found {
			t.Errorf("validateOutput.Errors = %v, want an agent.kind.session_resume entry", out.Errors)
		}
	})

	for _, maxTurns := range []string{"20", "2", "1", "0", "-1"} {
		t.Run(fmt.Sprintf("session_persistence false is refused identically at max_turns %s", maxTurns), func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			wfPath := writeCustomWorkflowFile(t, dir, claudeCodeSessionResumeWorkflow(maxTurns, "false"))

			var stdout, stderr bytes.Buffer
			code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
			if code != 1 {
				t.Fatalf("run(validate --format json) = %d, want 1; stderr: %s", code, stderr.String())
			}

			var out validateOutput
			if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
				t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
			}
			var got []validateDiag
			for _, e := range out.Errors {
				if e.Check == "agent.kind.session_resume" {
					got = append(got, e)
				}
			}
			if len(got) != 1 {
				t.Fatalf("validateOutput.Errors = %v, want exactly one agent.kind.session_resume entry at max_turns %s", out.Errors, maxTurns)
			}
			if got[0].Message != wantSessionResumeMessage {
				t.Errorf("validateOutput.Errors[0].Message = %q, want %q", got[0].Message, wantSessionResumeMessage)
			}
		})
	}

	t.Run(`session_persistence written as the string "false" draws nothing`, func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		wfPath := writeCustomWorkflowFile(t, dir, claudeCodeSessionResumeWorkflow("", `"false"`))

		var stdout, stderr bytes.Buffer
		code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("run(validate --format json) = %d, want 0; stderr: %s", code, stderr.String())
		}

		var out validateOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
		}
		for _, e := range out.Errors {
			if e.Check == "agent.kind.session_resume" {
				t.Errorf("validateOutput.Errors contains %v, want no agent.kind.session_resume entry", out.Errors)
			}
		}
	})
}

func TestValidateAgentConfigOfflineVerdict_MockKindSessionResume(t *testing.T) {
	t.Parallel()

	for _, maxTurns := range []string{"", "1", "5", "-1"} {
		t.Run(fmt.Sprintf("max_turns %q", maxTurns), func(t *testing.T) {
			t.Parallel()

			agentBlock := "agent:\n  kind: mock\n"
			if maxTurns != "" {
				agentBlock += "  max_turns: " + maxTurns + "\n"
			}
			content := []byte("---\n" +
				"polling:\n  interval_ms: 30000\n" +
				"tracker:\n  kind: file\n  active_states:\n    - To Do\n  terminal_states:\n    - Done\n" +
				agentBlock +
				"mock:\n  arbitrary_passthrough_key: some-value\n" +
				"file:\n  path: issues.json\n" +
				"---\nDo {{ .issue.title }}.\n")

			dir := t.TempDir()
			wfPath := writeCustomWorkflowFile(t, dir, content)

			var stdout, stderr bytes.Buffer
			code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("run(validate --format json) = %d, want 0; stderr: %s", code, stderr.String())
			}

			var out validateOutput
			if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
				t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
			}
			for _, e := range out.Errors {
				if e.Check == "agent.kind.session_resume" {
					t.Errorf("validateOutput.Errors contains %v, want no agent.kind.session_resume entry", out.Errors)
				}
			}

			foundWarning := false
			for _, w := range out.Warnings {
				if w.Check == "agent.kind.no_tool_channel" {
					foundWarning = true
				}
			}
			if !foundWarning {
				t.Errorf("validateOutput.Warnings = %v, want the existing agent.kind.no_tool_channel warning", out.Warnings)
			}
		})
	}
}

func TestValidateShortHelp(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "-h"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run([validate -h]) = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "--format") {
		t.Errorf("run([validate -h]) stdout = %q, want to contain %q", stdout.String(), "--format")
	}
	if stderr.Len() != 0 {
		t.Errorf("run([validate -h]) stderr = %q, want empty", stderr.String())
	}
}

func makeDispatchWorkflow(t *testing.T, dir string, dispatchYAML string) string {
	t.Helper()
	content := []byte("---\n" +
		"polling:\n  interval_ms: 30000\n" +
		"tracker:\n  kind: file\n  active_states: [\"To Do\"]\n  terminal_states: [\"Done\"]\n" +
		"agent:\n  kind: mock\n" +
		"file:\n  path: issues.json\n" +
		dispatchYAML +
		"---\nDo {{ .issue.title }}.\n")
	return writeCustomWorkflowFile(t, dir, content)
}

func TestValidateDispatch_MalformedGlob(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := makeDispatchWorkflow(t, dir, `dispatch:
  rules:
    - name: bad-glob
      match:
        labels: ["[unclosed"]
      agent: mock
`)

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate) = %d, want 1; stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if out.Valid {
		t.Errorf("validateOutput.Valid = true, want false")
	}
	found := false
	for _, d := range out.Errors {
		if strings.Contains(d.Check, "dispatch.rules") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("validateOutput.Errors = %v, want a diagnostic mentioning dispatch.rules", out.Errors)
	}
}

func TestValidateDispatch_UnreachableRule(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "catch.md"), []byte("catch all"), 0o644); err != nil {
		t.Fatalf("write catch.md: %v", err)
	}
	wfPath := makeDispatchWorkflow(t, dir, `dispatch:
  rules:
    - name: catch-all
      template: catch.md

    - name: unreachable
      match:
        labels: ["bug"]
      agent: mock
`)

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate) = %d, want 1; stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if out.Valid {
		t.Errorf("validateOutput.Valid = true, want false")
	}
	found := false
	for _, d := range out.Errors {
		if strings.Contains(d.Message, "unreachable_rules") || strings.Contains(d.Check, "dispatch.rules") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("validateOutput.Errors = %v, want a diagnostic mentioning unreachable_rules", out.Errors)
	}
}

func TestValidateTemplateAndPartialFaults(t *testing.T) {
	t.Parallel()

	rule := func(template string) string {
		return "  rules:\n    - name: r\n      match:\n        labels: [\"bug\"]\n      template: " + template + "\n"
	}
	partials := "  partials: [\"p/*.md\"]\n"
	tests := []struct {
		name      string
		dispatch  string
		files     map[string]string
		wantCheck string
		wantWarn  map[string]string
	}{
		{"rule template absolute path", rule("/etc/hosts"), nil, "config.dispatch.rules[0].template", nil},
		{"rule template tilde path", rule("~/templates/custom.md"), nil, "config.dispatch.rules[0].template", nil},
		{"rule template missing file", rule("nonexistent/file.md"), nil, "config.dispatch.rules[0].template", nil},
		{"rule template front matter", rule("r.md"), map[string]string{"r.md": "---\nkey: value\n---\nBody."}, "template_parse", nil},
		{"rule template undefined call", rule("r.md"), map[string]string{"r.md": `{{ template "nope" . }}`}, "template_parse", nil},
		{"partial absolute path", "  partials: [\"/etc/hosts\"]\n", nil, "config.dispatch.partials[0]", nil},
		{"partial syntax error", partials, map[string]string{"p/a.md": `{{ define "a" }}{{ if }}{{ end }}`}, "template_parse", nil},
		{"partial name defined twice", partials, map[string]string{"p/a.md": `{{ define "x" }}a{{ end }}`, "p/b.md": `{{ define "x" }}b{{ end }}`}, "template_parse", nil},
		{
			"clean workflow warns inside partial", partials + rule("r.md"),
			map[string]string{"r.md": `{{ template "intro" . }}`, "p/a.md": "{{ define \"intro\" }}x\n{{ .nope }}{{ end }}\n{{ define \"spare\" }}x{{ end }}\n"},
			"", map[string]string{"unknown_var": "p/a.md (line 2): ", "unused_partial": "p/a.md (line 3): "},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Diagnostics carry symlink-resolved paths (8.3 short names on Windows).
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatalf("EvalSymlinks(t.TempDir()): %v", err)
			}
			for name, content := range tt.files {
				path := filepath.Join(dir, name)
				if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(content), 0o644)); err != nil {
					t.Fatalf("writing %q: %v", path, err)
				}
			}

			code, out := runValidateJSON(t, makeDispatchWorkflow(t, dir, "dispatch:\n"+tt.dispatch))

			wantCode := 0
			if tt.wantCheck != "" {
				wantCode = 1
			}
			if code != wantCode || out.Valid != (wantCode == 0) {
				t.Fatalf("validate = exit %d, valid %v, errors %v, want exit %d", code, out.Valid, out.Errors, wantCode)
			}
			if tt.wantCheck != "" && !slices.Contains(diagChecks(out.Errors), tt.wantCheck) {
				t.Errorf("validate error checks = %v, want to contain %q", diagChecks(out.Errors), tt.wantCheck)
			}
			for check, at := range tt.wantWarn {
				prefix := filepath.Join(dir, at)
				if !slices.ContainsFunc(out.Warnings, func(d validateDiag) bool { return d.Check == check && strings.HasPrefix(d.Message, prefix) }) {
					t.Errorf("validate warnings = %v, want a %q warning starting with %q", out.Warnings, check, prefix)
				}
			}
		})
	}
}

func TestValidateDispatch_ValidRulesPassThrough(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	tmplDir := filepath.Join(dir, "prompts")
	if err := os.MkdirAll(tmplDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmplDir, "bug.md"),
		[]byte("You are a bug-fixing agent for {{ .issue.identifier }}."), 0o644); err != nil {
		t.Fatalf("write bug.md: %v", err)
	}
	wfPath := makeDispatchWorkflow(t, dir, `dispatch:
  rules:
    - name: bug
      match:
        labels: ["bug"]
      template: prompts/bug.md
`)

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(validate) = %d, want 0; stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if !out.Valid {
		t.Errorf("validateOutput.Valid = false, want true; errors: %v", out.Errors)
	}
}

func TestValidateWorkspaceRetentionDaysOutOfRange(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	content := []byte("---\n" +
		"polling:\n  interval_ms: 30000\n" +
		"tracker:\n  kind: file\n  active_states: [\"To Do\"]\n  terminal_states: [\"Done\"]\n" +
		"agent:\n  kind: mock\n" +
		"file:\n  path: issues.json\n" +
		"workspace:\n  retention_days: 7\n" +
		"---\nDo {{ .issue.title }}.\n")
	wfPath := writeCustomWorkflowFile(t, dir, content)

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate) = %d, want 1; stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if out.Valid {
		t.Errorf("validateOutput.Valid = true, want false")
	}

	found := false
	for _, d := range out.Errors {
		if d.Check == "config.workspace.retention_days" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("validateOutput.Errors = %v, want a diagnostic with check %q", out.Errors, "config.workspace.retention_days")
	}
}

func nonPositiveTurnTimeoutWorkflow() []byte {
	return []byte(`---
polling:
  interval_ms: 30000
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: mock
  turn_timeout_ms: 0
file:
  path: issues.json
---
Do {{ .issue.title }}.
`)
}

func TestValidateNonPositiveTurnTimeoutMSJSON(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, nonPositiveTurnTimeoutWorkflow())

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate) = %d, want 1; stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if out.Valid {
		t.Errorf("validateOutput.Valid = true, want false")
	}

	found := false
	for _, d := range out.Errors {
		if d.Check == "config.agent.turn_timeout_ms" {
			found = true
			if d.Message != "must be greater than 0" {
				t.Errorf("diagnostic.Message = %q, want %q", d.Message, "must be greater than 0")
			}
			break
		}
	}
	if !found {
		t.Errorf("validateOutput.Errors = %v, want a diagnostic with check %q", out.Errors, "config.agent.turn_timeout_ms")
	}
}

func outOfRangeTurnTimeoutWorkflow(numeral string) []byte {
	return []byte(`---
polling:
  interval_ms: 30000
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: mock
  turn_timeout_ms: ` + numeral + `
file:
  path: issues.json
---
Do {{ .issue.title }}.
`)
}

func TestValidateAgentTurnTimeoutMSOutOfRange(t *testing.T) {
	t.Parallel()

	wantLine := "error: config.agent.turn_timeout_ms: " +
		"value is outside the range an integer setting accepts, -9223372036854775808 to 9223372036854775807\n"

	tests := []struct {
		name    string
		numeral string
	}{
		{"beyond uint64 range decodes as float64", "99999999999999999999"},
		{"exactly 2^63 decodes as uint64", "9223372036854775808"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			wfPath := writeCustomWorkflowFile(t, dir, outOfRangeTurnTimeoutWorkflow(tt.numeral))

			var stdout, stderr bytes.Buffer
			ctx := context.Background()

			code := run(ctx, []string{"validate", wfPath}, &stdout, &stderr)

			if code != 1 {
				t.Fatalf("run(validate) = %d, want 1; stderr: %s", code, stderr.String())
			}
			if stderr.String() != wantLine {
				t.Errorf("stderr = %q, want %q", stderr.String(), wantLine)
			}
			if stdout.String() != "" {
				t.Errorf("stdout = %q, want empty", stdout.String())
			}
		})
	}
}

func TestValidateWorkspaceRetentionDaysValid(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	content := []byte("---\n" +
		"polling:\n  interval_ms: 30000\n" +
		"tracker:\n  kind: file\n  active_states: [\"To Do\"]\n  terminal_states: [\"Done\"]\n" +
		"agent:\n  kind: mock\n" +
		"file:\n  path: issues.json\n" +
		"workspace:\n  retention_days: 30\n" +
		"---\nDo {{ .issue.title }}.\n")
	wfPath := writeCustomWorkflowFile(t, dir, content)

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(validate) = %d, want 0; stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if !out.Valid {
		t.Errorf("validateOutput.Valid = false, want true; errors: %v", out.Errors)
	}
	if len(out.Warnings) != 1 || out.Warnings[0].Check != "agent.kind.no_tool_channel" {
		t.Errorf("validateOutput.Warnings = %v, want one agent.kind.no_tool_channel warning", out.Warnings)
	}
}

func TestValidateWorkspaceRetentionDaysFromEnvOverride(t *testing.T) {
	t.Setenv("SORTIE_WORKSPACE_RETENTION_DAYS", "30")

	dir := t.TempDir()
	content := []byte("---\n" +
		"polling:\n  interval_ms: 30000\n" +
		"tracker:\n  kind: file\n  active_states: [\"To Do\"]\n  terminal_states: [\"Done\"]\n" +
		"agent:\n  kind: mock\n" +
		"file:\n  path: issues.json\n" +
		"---\nDo {{ .issue.title }}.\n")
	wfPath := writeCustomWorkflowFile(t, dir, content)

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(validate) = %d, want 0; stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if !out.Valid {
		t.Errorf("validateOutput.Valid = false, want true; errors: %v", out.Errors)
	}
	if len(out.Warnings) != 1 || out.Warnings[0].Check != "agent.kind.no_tool_channel" {
		t.Errorf("validateOutput.Warnings = %v, want one agent.kind.no_tool_channel warning", out.Warnings)
	}
}

func TestValidateDispatch_ConfigErrorRouting(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := makeDispatchWorkflow(t, dir, `dispatch:
  rules:
    - name: Invalid Name!
      agent: mock
`)

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate) = %d, want 1; stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if out.Valid {
		t.Errorf("validateOutput.Valid = true, want false")
	}

	found := false
	for _, d := range out.Errors {
		if strings.HasPrefix(d.Check, "config.dispatch") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("validateOutput.Errors = %v, want a diagnostic with check prefixed 'config.dispatch'", out.Errors)
	}
}

func titleRuleDispatch(matchBody string) string {
	return "dispatch:\n  rules:\n    - name: titled\n      match:\n" + matchBody + "      agent: mock\n"
}

func validateJSON(t *testing.T, wfPath string) (int, validateOutput) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v; stderr: %s", stdout.String(), err, stderr.String())
	}
	return code, out
}

func TestValidateDispatch_TitleFaults(t *testing.T) {
	t.Parallel()

	const (
		needsPhrase = "needs at least one phrase; remove the key to leave the title out of the match"
		blankPhrase = "a phrase needs a character other than white space"
		hintList    = `; quote a phrase that starts with "[", as in "[infra]"`
		hintMap     = `; quote a phrase that contains ": ", as in "fix: typo"`
		hintQuote   = "; quote the phrase"
		titleCheck  = "config.dispatch.rules[0].match.title"
	)
	tests := []struct {
		name      string
		matchBody string
		wantCheck string
		wantMsg   string
	}{
		{name: "T-1 bare key", matchBody: "        title:\n", wantCheck: titleCheck, wantMsg: needsPhrase},
		{name: "T-1 null", matchBody: "        title: null\n", wantCheck: titleCheck, wantMsg: needsPhrase},
		{name: "T-1 empty list", matchBody: "        title: []\n", wantCheck: titleCheck, wantMsg: needsPhrase},

		{name: "T-2 number", matchBody: "        title: 404\n", wantCheck: titleCheck, wantMsg: "expected a phrase or a list of phrases, got a number" + hintQuote},
		{name: "T-2 true/false value", matchBody: "        title: true\n", wantCheck: titleCheck, wantMsg: "expected a phrase or a list of phrases, got a true/false value" + hintQuote},
		{name: "T-2 map", matchBody: "        title: {fix: typo}\n", wantCheck: titleCheck, wantMsg: "expected a phrase or a list of phrases, got a map" + hintMap},
		{name: "T-2 timestamp", matchBody: "        title: 2026-10-01\n", wantCheck: titleCheck, wantMsg: "expected a phrase or a list of phrases, got a value of an unexpected type" + hintQuote},

		{name: "T-3 unquoted bracket phrase", matchBody: "        title:\n          - fix\n          - [infra]\n", wantCheck: titleCheck + "[1]", wantMsg: "expected a phrase, got a list" + hintList},
		{name: "T-3 unquoted colon phrase", matchBody: "        title:\n          - fix: typo\n", wantCheck: titleCheck + "[0]", wantMsg: "expected a phrase, got a map" + hintMap},
		{name: "T-3 number element", matchBody: "        title:\n          - fix\n          - 404\n", wantCheck: titleCheck + "[1]", wantMsg: "expected a phrase, got a number" + hintQuote},
		{name: "T-3 true/false element", matchBody: "        title:\n          - true\n", wantCheck: titleCheck + "[0]", wantMsg: "expected a phrase, got a true/false value" + hintQuote},
		{name: "T-3 timestamp element", matchBody: "        title:\n          - 2026-10-01\n", wantCheck: titleCheck + "[0]", wantMsg: "expected a phrase, got a value of an unexpected type" + hintQuote},
		{name: "T-3 null element carries no hint", matchBody: "        title:\n          - fix\n          -\n", wantCheck: titleCheck + "[1]", wantMsg: "expected a phrase, got no value"},

		{name: "T-4 empty scalar", matchBody: "        title: \"\"\n", wantCheck: titleCheck + "[0]", wantMsg: blankPhrase},
		{name: "T-4 spaces scalar", matchBody: "        title: \"   \"\n", wantCheck: titleCheck + "[0]", wantMsg: blankPhrase},
		{name: "T-4 no-break space", matchBody: "        title: \"\\u00a0\"\n", wantCheck: titleCheck + "[0]", wantMsg: blankPhrase},
		{name: "T-4 ideographic space in a list", matchBody: "        title: [\"fix\", \"\\u3000\"]\n", wantCheck: titleCheck + "[1]", wantMsg: blankPhrase},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			code, out := validateJSON(t, makeDispatchWorkflow(t, t.TempDir(), titleRuleDispatch(tt.matchBody)))

			if code != 1 {
				t.Errorf("run(validate) = %d, want 1", code)
			}
			if out.Valid {
				t.Errorf("validateOutput.Valid = true, want false")
			}
			if !slices.ContainsFunc(out.Errors, func(d validateDiag) bool { return d.Check == tt.wantCheck && d.Message == tt.wantMsg }) {
				t.Errorf("validateOutput.Errors = %+v, want one with check %q and message %q", out.Errors, tt.wantCheck, tt.wantMsg)
			}
		})
	}

	t.Run("text rendering names the phrase index and carries the hint", func(t *testing.T) {
		t.Parallel()

		wfPath := makeDispatchWorkflow(t, t.TempDir(), titleRuleDispatch("        title:\n          - fix\n          - [infra]\n"))
		var stdout, stderr bytes.Buffer

		code := run(context.Background(), []string{"validate", wfPath}, &stdout, &stderr)

		if code != 1 {
			t.Fatalf("run(validate) = %d, want 1; stderr: %s", code, stderr.String())
		}
		for _, want := range []string{"config.dispatch.rules[0].match.title[1]", `expected a phrase, got a list; quote a phrase that starts with "[", as in "[infra]"`} {
			if !strings.Contains(stderr.String(), want) {
				t.Errorf("stderr = %q, want to contain %q", stderr.String(), want)
			}
		}
	})
}

func TestValidateDispatch_TitleAccepted(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		dispatch string
	}{
		{name: "scalar phrase", dispatch: titleRuleDispatch("        title: \"[docs]\"\n")},
		{name: "quoted list", dispatch: titleRuleDispatch("        title: [\"[infra]\", \"WIP:\"]\n")},
		{name: "unquoted bracket scalar reads as the bare word", dispatch: titleRuleDispatch("        title: [infra]\n")},
		{name: "asterisk phrase is ordinary text", dispatch: titleRuleDispatch("        title: \"*infra*\"\n")},
		{name: "title beside labels", dispatch: titleRuleDispatch("        title: [\"[docs]\", \"low-cost\", \"*infra*\"]\n        labels: [\"bug\"]\n")},
		{name: "title-only rule before a later rule", dispatch: "dispatch:\n  rules:\n    - name: by-title\n      match:\n        title: \"[infra]\"\n      agent: mock\n    - name: by-label\n      match:\n        labels: [\"bug\"]\n      agent: mock\n    - name: rest\n      agent: mock\n"},
		{name: "workflow without title", dispatch: "dispatch:\n  rules:\n    - name: by-label\n      match:\n        labels: [\"bug\"]\n      agent: mock\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			code, out := validateJSON(t, makeDispatchWorkflow(t, t.TempDir(), tt.dispatch))

			if code != 0 {
				t.Errorf("run(validate) = %d, want 0; errors: %+v", code, out.Errors)
			}
			if !out.Valid || len(out.Errors) != 0 {
				t.Errorf("validateOutput = {Valid:%v Errors:%+v}, want valid with no errors", out.Valid, out.Errors)
			}
			if len(out.Warnings) != 1 || out.Warnings[0].Check != "agent.kind.no_tool_channel" {
				t.Errorf("validateOutput.Warnings = %+v, want only agent.kind.no_tool_channel", out.Warnings)
			}
		})
	}
}

const stageWorkflowRules = `dispatch:
  rules:
    - name: everything
      agent: mock
    - name: plan
      stage: Stage-Plan
      agent: mock
    - name: implement
      stage: stage-implement
      agent: mock
`

func makeStageCollisionWorkflow(t *testing.T, trackerExtra, rulesYAML string) string {
	t.Helper()
	content := []byte("---\n" +
		"polling:\n  interval_ms: 30000\n" +
		"tracker:\n  kind: file\n" + trackerExtra +
		"agent:\n  kind: mock\n" +
		"file:\n  path: issues.json\n" +
		rulesYAML +
		"---\nDo {{ .issue.title }}.\n")
	return writeCustomWorkflowFile(t, t.TempDir(), content)
}

func TestValidateDispatch_StageLabelsAccepted(t *testing.T) {
	t.Parallel()

	code, out := validateJSON(t, makeDispatchWorkflow(t, t.TempDir(), stageWorkflowRules))

	if code != 0 {
		t.Errorf("run(validate) = %d, want 0; errors: %+v", code, out.Errors)
	}
	if !out.Valid || len(out.Errors) != 0 {
		t.Errorf("validateOutput = {Valid:%v Errors:%+v}, want valid with no errors", out.Valid, out.Errors)
	}
	if len(out.Warnings) != 1 || out.Warnings[0].Check != "agent.kind.no_tool_channel" {
		t.Errorf("validateOutput.Warnings = %+v, want only agent.kind.no_tool_channel and no unknown_sub_key for stage", out.Warnings)
	}
}

func TestValidateDispatch_StageFaults(t *testing.T) {
	t.Parallel()

	const (
		needsLabel = "needs a label with a character other than white space"
		withMatch  = "a rule with a stage label is selected by that label and cannot also carry match"
	)
	tests := []struct {
		name      string
		dispatch  string
		wantCheck string
		wantMsg   string
	}{
		{
			name:      "duplicate label differing in case",
			dispatch:  stageWorkflowRules + "    - name: plan2\n      stage: STAGE-PLAN\n      agent: mock\n",
			wantCheck: "config.dispatch.rules[3].stage",
			wantMsg:   `duplicate stage label "STAGE-PLAN" (first at index 1)`,
		},
		{
			name:      "rule without a stage after the catch-all",
			dispatch:  stageWorkflowRules + "    - name: tail\n      agent: mock\n",
			wantCheck: "config.dispatch.rules[0]",
			wantMsg:   "unreachable_rules: catch-all rule at index 0 precedes rule at index 3",
		},
		{
			name:      "match beside stage",
			dispatch:  strings.Replace(stageWorkflowRules, "      stage: Stage-Plan\n", "      stage: Stage-Plan\n      match:\n        labels: [p]\n", 1),
			wantCheck: "config.dispatch.rules[1]",
			wantMsg:   withMatch,
		},
		{
			name:      "empty stage",
			dispatch:  strings.Replace(stageWorkflowRules, "stage: Stage-Plan", `stage: ""`, 1),
			wantCheck: "config.dispatch.rules[1].stage",
			wantMsg:   needsLabel,
		},
		{
			name:      "stage that is a number",
			dispatch:  strings.Replace(stageWorkflowRules, "stage: Stage-Plan", "stage: 5", 1),
			wantCheck: "config.dispatch.rules[1].stage",
			wantMsg:   "expected a label, got a number",
		},
		{
			name:      "staged rule without a name",
			dispatch:  strings.Replace(stageWorkflowRules, "    - name: plan\n", "    -\n", 1),
			wantCheck: "config.dispatch.rules[1]",
			wantMsg:   "a rule that carries a stage label must have a name",
		},
		{
			name:      "stage under dispatch.default",
			dispatch:  "dispatch:\n  default:\n    stage: stage-plan\n",
			wantCheck: "config.dispatch.default.stage",
			wantMsg:   "unknown key",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			code, out := validateJSON(t, makeDispatchWorkflow(t, t.TempDir(), tt.dispatch))

			if code != 1 {
				t.Errorf("run(validate) = %d, want 1", code)
			}
			if out.Valid {
				t.Errorf("validateOutput.Valid = true, want false")
			}
			if !slices.ContainsFunc(out.Errors, func(d validateDiag) bool {
				return d.Check == tt.wantCheck && d.Message == tt.wantMsg
			}) {
				t.Errorf("validateOutput.Errors = %+v, want one with check %q and message %q", out.Errors, tt.wantCheck, tt.wantMsg)
			}
		})
	}
}

func TestValidateDispatch_StageCollisions(t *testing.T) {
	t.Parallel()

	const (
		suffix        = "; a stage label must not equal a tracker state or a label Sortie applies to issues"
		plainTracker  = "  active_states: [\"To Do\"]\n  terminal_states: [\"Done\"]\n"
		parkingRules  = "dispatch:\n  rules:\n    - name: everything\n      agent: mock\n    - name: implement\n      stage: Needs-Human\n      agent: mock\n"
		collisionName = "dispatch.stage.collision"
	)
	tests := []struct {
		name         string
		trackerExtra string
		rules        string
		want         []validateDiag
	}{
		{
			name:         "stage label equal to an active state",
			trackerExtra: "  active_states: [\"To Do\", \"stage-plan\"]\n  terminal_states: [\"Done\"]\n",
			rules:        stageWorkflowRules,
			want: []validateDiag{
				{Severity: "error", Check: collisionName, Message: `dispatch rule "plan" (dispatch.rules[1].stage): stage label "Stage-Plan" collides with active state "stage-plan"` + suffix},
			},
		},
		{
			name:         "stage label equal to the parking label with no reactions block",
			trackerExtra: plainTracker,
			rules:        parkingRules,
			want: []validateDiag{
				{Severity: "error", Check: collisionName, Message: `dispatch rule "implement" (dispatch.rules[1].stage): stage label "Needs-Human" collides with the parking label "needs-human"` + suffix},
			},
		},
		{
			name:         "one line per staged rule and source in rule order",
			trackerExtra: "  active_states: [\"To Do\"]\n  terminal_states: [\"STAGE-IMPLEMENT\"]\n  handoff_state: Stage-Plan\n",
			rules:        stageWorkflowRules,
			want: []validateDiag{
				{Severity: "error", Check: collisionName, Message: `dispatch rule "plan" (dispatch.rules[1].stage): stage label "Stage-Plan" collides with tracker.handoff_state "Stage-Plan"` + suffix},
				{Severity: "error", Check: collisionName, Message: `dispatch rule "implement" (dispatch.rules[2].stage): stage label "stage-implement" collides with terminal state "STAGE-IMPLEMENT"` + suffix},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			code, out := validateJSON(t, makeStageCollisionWorkflow(t, tt.trackerExtra, tt.rules))

			if code != 1 {
				t.Errorf("run(validate) = %d, want 1", code)
			}
			if out.Valid {
				t.Errorf("validateOutput.Valid = true, want false")
			}
			got := slices.DeleteFunc(slices.Clone(out.Errors), func(d validateDiag) bool { return d.Check != collisionName })
			if !slices.Equal(got, tt.want) {
				t.Errorf("validateOutput.Errors %s = %+v, want %+v", collisionName, got, tt.want)
			}
		})
	}
}

func unresolvedExtVarWorkflow(varName string) []byte {
	return []byte("---\n" +
		"tracker:\n  kind: file\n  active_states:\n    - To Do\n  terminal_states:\n    - Done\n" +
		"agent:\n  kind: mock\n" +
		"myext:\n  api_key: \"$" + varName + "\"\n" +
		"---\nDo {{ .issue.title }}.\n")
}

func TestValidateUnresolvedExtensionVar(t *testing.T) {
	const missingVar = "SORTIE_TEST_512_E2E_MISSING"

	t.Run("TextMode", func(t *testing.T) {
		t.Setenv(missingVar, "")

		dir := t.TempDir()
		wfPath := writeCustomWorkflowFile(t, dir, unresolvedExtVarWorkflow(missingVar))

		var stdout, stderr bytes.Buffer
		ctx := context.Background()

		code := run(ctx, []string{"validate", wfPath}, &stdout, &stderr)

		if code != 0 {
			t.Fatalf("run(validate) = %d, want 0 (warning is advisory); stderr: %s", code, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("stdout = %q, want empty (text mode)", stdout.String())
		}
		got := stderr.String()
		if !strings.Contains(got, "warning:") {
			t.Errorf("stderr = %q, want to contain %q", got, "warning:")
		}
		if !strings.Contains(got, "unresolved_extension_var") {
			t.Errorf("stderr = %q, want to contain %q", got, "unresolved_extension_var")
		}
		if !strings.Contains(got, "myext.api_key") {
			t.Errorf("stderr = %q, want to contain field path %q", got, "myext.api_key")
		}
		if !strings.Contains(got, missingVar) {
			t.Errorf("stderr = %q, want to contain variable name %q", got, missingVar)
		}
	})

	t.Run("JSONMode", func(t *testing.T) {
		t.Setenv(missingVar, "")

		dir := t.TempDir()
		wfPath := writeCustomWorkflowFile(t, dir, unresolvedExtVarWorkflow(missingVar))

		var stdout, stderr bytes.Buffer
		ctx := context.Background()

		code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)

		if code != 0 {
			t.Fatalf("run(validate --format json) = %d, want 0; stderr: %s", code, stderr.String())
		}
		if stderr.Len() != 0 {
			t.Errorf("stderr = %q, want empty (JSON mode)", stderr.String())
		}

		var out validateOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
		}
		if !out.Valid {
			t.Errorf("validateOutput.Valid = false, want true")
		}
		if len(out.Errors) != 0 {
			t.Errorf("validateOutput.Errors = %v, want empty", out.Errors)
		}

		var found *validateDiag
		for i := range out.Warnings {
			if out.Warnings[i].Check == "unresolved_extension_var" {
				found = new(out.Warnings[i])
				break
			}
		}
		if found == nil {
			t.Fatalf("validateOutput.Warnings = %v, want at least one unresolved_extension_var entry", out.Warnings)
		}
		if found.Severity != "warning" {
			t.Errorf("warning.Severity = %q, want %q", found.Severity, "warning")
		}
		if !strings.Contains(found.Message, "myext.api_key") {
			t.Errorf("warning.Message = %q, want field path %q", found.Message, "myext.api_key")
		}
		if !strings.Contains(found.Message, missingVar) {
			t.Errorf("warning.Message = %q, want variable name %q", found.Message, missingVar)
		}
	})

	t.Run("ValidTrueExitZero", func(t *testing.T) {
		t.Setenv(missingVar, "")

		dir := t.TempDir()
		wfPath := writeCustomWorkflowFile(t, dir, unresolvedExtVarWorkflow(missingVar))

		var stdout, stderr bytes.Buffer
		ctx := context.Background()

		code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("run(validate --format json) = %d, want 0", code)
		}

		var out validateOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		if !out.Valid {
			t.Errorf("validateOutput.Valid = false, want true")
		}
	})
}

func labelCommandsBothLabelsEmptyWorkflow() []byte {
	return []byte(`---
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
reactions:
  label_commands:
    provider: github
    review_label: ""
    fix_label: ""
---
Do {{ .issue.title }}.
`)
}

func labelCommandsUnregisteredProviderWorkflow() []byte {
	return []byte(`---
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
reactions:
  label_commands:
    provider: not-a-real-adapter
---
Do {{ .issue.title }}.
`)
}

func TestRunValidate_LabelCommandsBothLabelsEmpty(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeIssuesFixture(t, dir)
	wfPath := writeCustomWorkflowFile(t, dir, labelCommandsBothLabelsEmptyWorkflow())

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate) = %d, want 1; stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if out.Valid {
		t.Error("validateOutput.Valid = true, want false")
	}

	found := false
	for _, d := range out.Errors {
		if d.Check == "config.reactions.label_commands" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("validateOutput.Errors = %v, want a diagnostic with check %q", out.Errors, "config.reactions.label_commands")
	}
}

func TestRunValidate_LabelCommandsUnregisteredProviderRejected(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeIssuesFixture(t, dir)
	wfPath := writeCustomWorkflowFile(t, dir, labelCommandsUnregisteredProviderWorkflow())

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate --format json) = %d, want 1; stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if out.Valid {
		t.Errorf("validateOutput.Valid = true, want false")
	}
	if d := diagWithCheck(out.Errors, "scm_adapter"); d == nil {
		t.Errorf("validateOutput.Errors = %v, want a diagnostic with check %q", out.Errors, "scm_adapter")
	}
}

func labelCommandsFixOnlyWorkflow() []byte {
	return []byte(`---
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
reactions:
  label_commands:
    provider: github
    review_label: ""
    fix_label: "sortie:fix"
---
Do {{ .issue.title }}.
`)
}

func TestRunValidate_LabelCommandsFixOnlyValid(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeIssuesFixture(t, dir)
	wfPath := writeCustomWorkflowFile(t, dir, labelCommandsFixOnlyWorkflow())

	var stdout, stderr bytes.Buffer
	ctx := context.Background()

	code := run(ctx, []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(validate) = %d, want 0 (fix-only config is valid); stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if !out.Valid {
		t.Errorf("validateOutput.Valid = false, want true; errors: %v", out.Errors)
	}
}

func diagWithCheck(diags []validateDiag, want string) *validateDiag {
	for i := range diags {
		if diags[i].Check == want {
			return &diags[i]
		}
	}
	return nil
}

var forgeCheckKeys = []string{
	"reactions.review_comments",
	"reactions.bot_review",
	"reactions.auto_merge",
	"reactions.merge_conflicts",
	"scm_adapter",
	"ci_provider",
	"reactions.scm_provider_conflict",
}

func giteaForgeWorkflow(extraYAML string) []byte {
	return []byte(`---
tracker:
  kind: gitea
  endpoint: "https://gitea.example.com"
  api_key: "gitea-forge-test-token"
  project: "acme/widgets"
  active_states:
    - backlog
  terminal_states:
    - done
agent:
  kind: mock
` + extraYAML + `---
Do {{ .issue.title }}.
`)
}

func forgeFaultWorkflow(extraYAML string) []byte {
	return []byte(`---
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: mock
` + extraYAML + `---
Do {{ .issue.title }}.
`)
}

func TestActivationChecks(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                string
		cfg                 config.ServiceConfig
		wantChecks          []string
		wantMessageContains map[string]string
	}{
		{
			name: "unregistered SCM provider",
			cfg: config.ServiceConfig{
				Reactions: map[string]config.ReactionConfig{
					"bot_review": {Provider: "gitea-scm"},
				},
			},
			wantChecks: []string{"scm_adapter"},
		},
		{
			name: "unregistered CI provider",
			cfg: config.ServiceConfig{
				CIFeedback: config.CIFeedbackConfig{Kind: "gitea-ci"},
			},
			wantChecks: []string{"scm_adapter", "ci_provider"},
			wantMessageContains: map[string]string{
				"scm_adapter": `"gitea-ci" named by active SCM reactions [ci_failure]`,
			},
		},
		{
			name: "ci_failure disagrees with an active review_comments provider",
			cfg: config.ServiceConfig{
				Reactions: map[string]config.ReactionConfig{
					"review_comments": {Provider: "gitea"},
				},
				CIFeedback: config.CIFeedbackConfig{Kind: "github"},
			},
			wantChecks: []string{"reactions.scm_provider_conflict"},
			wantMessageContains: map[string]string{
				"reactions.scm_provider_conflict": "ci_failure",
			},
		},
		{
			name: "two active reactions naming different providers",
			cfg: config.ServiceConfig{
				Reactions: map[string]config.ReactionConfig{
					"bot_review": {Provider: "gitea"},
					"auto_merge": {Provider: "github"},
				},
			},
			wantChecks: []string{"reactions.scm_provider_conflict"},
		},
		{
			name: "all gitea is clean",
			cfg: config.ServiceConfig{
				Reactions: map[string]config.ReactionConfig{
					"bot_review": {Provider: "gitea"},
					"auto_merge": {Provider: "gitea"},
				},
				CIFeedback: config.CIFeedbackConfig{Kind: "gitea"},
			},
			wantChecks: nil,
		},
		{
			// Guards against merge_completion joining activeSCMKinds despite an empty provider.
			name: "no merge_completion block leaves a single active reaction clean",
			cfg: config.ServiceConfig{
				Reactions: map[string]config.ReactionConfig{
					"bot_review": {Provider: "gitea"},
				},
			},
			wantChecks: nil,
		},
		{
			name: "merge_completion as the sole active SCM reaction constructs an adapter path",
			cfg: config.ServiceConfig{
				Reactions: map[string]config.ReactionConfig{
					"merge_completion": {Provider: "gitea"},
				},
			},
			wantChecks: nil,
		},
		{
			name: "merge_completion provider disagreement with another active SCM reaction",
			cfg: config.ServiceConfig{
				Reactions: map[string]config.ReactionConfig{
					"merge_completion": {Provider: "github"},
					"bot_review":       {Provider: "gitea"},
				},
			},
			wantChecks: []string{"reactions.scm_provider_conflict"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := activationChecks(tt.cfg)

			if len(got) != len(tt.wantChecks) {
				t.Fatalf("activationChecks(cfg) = %v, want %d diag(s) with checks %v", got, len(tt.wantChecks), tt.wantChecks)
			}
			for i, wantCheck := range tt.wantChecks {
				if got[i].Check != wantCheck {
					t.Errorf("activationChecks(cfg) diag[%d].Check = %q, want %q", i, got[i].Check, wantCheck)
				}
				if got[i].Severity != "error" {
					t.Errorf("activationChecks(cfg) diag[%d].Severity = %q, want %q", i, got[i].Severity, "error")
				}
			}
			for check, substr := range tt.wantMessageContains {
				d := diagWithCheck(got, check)
				if d == nil {
					t.Fatalf("activationChecks(cfg) = %v, want a diagnostic with check %q", got, check)
				}
				if !strings.Contains(d.Message, substr) {
					t.Errorf("activationChecks(cfg) diag[%q].Message = %q, want substring %q", check, d.Message, substr)
				}
			}
		})
	}
}

func mergeCompletionFaultWorkflow() []byte {
	return []byte(`---
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
  handoff_state: In Review
agent:
  kind: mock
reactions:
  merge_completion:
    provider: gitea
    target_state: To Do
---
Do {{ .issue.title }}.
`)
}

func TestValidateMergeCompletionNonTerminalTargetState(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, mergeCompletionFaultWorkflow())

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate --format json) = %d, want 1; stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if out.Valid {
		t.Errorf("validateOutput.Valid = true, want false")
	}
	if d := diagWithCheck(out.Errors, "reactions.merge_completion"); d == nil {
		t.Errorf("validateOutput.Errors = %v, want a diagnostic with check %q", out.Errors, "reactions.merge_completion")
	} else if d.Severity != "error" {
		t.Errorf("reactions.merge_completion diagnostic severity = %q, want %q", d.Severity, "error")
	}
}

func TestValidateReviewAndMergeConflictReactionConfigs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		extraYAML    string
		wantCheck    string
		wantField    string
		wantExitCode int
	}{
		{
			name: "review_comments poll_interval_ms below minimum",
			extraYAML: `reactions:
  review_comments:
    provider: gitea
    poll_interval_ms: 1000
`,
			wantCheck:    "reactions.review_comments",
			wantField:    "poll_interval_ms",
			wantExitCode: 1,
		},
		{
			name: "review_comments debounce_ms negative",
			extraYAML: `reactions:
  review_comments:
    provider: gitea
    debounce_ms: -1
`,
			wantCheck:    "reactions.review_comments",
			wantField:    "debounce_ms",
			wantExitCode: 1,
		},
		{
			name: "review_comments max_continuation_turns zero",
			extraYAML: `reactions:
  review_comments:
    provider: gitea
    max_continuation_turns: 0
`,
			wantCheck:    "reactions.review_comments",
			wantField:    "max_continuation_turns",
			wantExitCode: 1,
		},
		{
			name: "merge_conflicts poll_interval_ms below minimum",
			extraYAML: `reactions:
  merge_conflicts:
    provider: gitea
    poll_interval_ms: 1000
`,
			wantCheck:    "reactions.merge_conflicts",
			wantField:    "poll_interval_ms",
			wantExitCode: 1,
		},
		{
			name: "valid numeric settings",
			extraYAML: `reactions:
  review_comments:
    provider: gitea
    poll_interval_ms: 30000
    debounce_ms: 0
    max_continuation_turns: 1
  merge_conflicts:
    provider: gitea
    poll_interval_ms: 30000
`,
			wantExitCode: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			wfPath := writeCustomWorkflowFile(t, dir, forgeFaultWorkflow(tt.extraYAML))

			var stdout, stderr bytes.Buffer
			code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
			if code != tt.wantExitCode {
				t.Fatalf("run(validate --format json) = %d, want %d; stderr: %s", code, tt.wantExitCode, stderr.String())
			}

			var out validateOutput
			if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
				t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
			}

			if tt.wantCheck == "" {
				if !out.Valid {
					t.Errorf("validateOutput.Valid = false, want true; errors: %v", out.Errors)
				}
				for _, check := range []string{"reactions.review_comments", "reactions.merge_conflicts"} {
					if d := diagWithCheck(out.Errors, check); d != nil {
						t.Errorf("validateOutput.Errors contains %q = %v, want none", check, d)
					}
				}
				return
			}

			if out.Valid {
				t.Errorf("validateOutput.Valid = true, want false")
			}
			d := diagWithCheck(out.Errors, tt.wantCheck)
			if d == nil {
				t.Fatalf("validateOutput.Errors = %v, want a diagnostic with check %q", out.Errors, tt.wantCheck)
			}
			if !strings.Contains(d.Message, tt.wantField) {
				t.Errorf("diagnostic message = %q, want field %q", d.Message, tt.wantField)
			}
		})
	}
}

// Each row needs a single-fault fixture: a ci_failure rejection fails NewServiceConfig and suppresses every later diagnostic.
func TestValidateWatchWindowMSAcrossKinds(t *testing.T) {
	t.Parallel()

	const overCeiling = 9223372036855

	tests := []struct {
		name      string
		extraYAML string
		wantCheck string
	}{
		{
			name: "ci_failure",
			extraYAML: `reactions:
  ci_failure:
    provider: github-actions
    watch_window_ms: 9223372036855
`,
			wantCheck: "config.reactions.ci_failure.watch_window_ms",
		},
		{
			name: "review_comments",
			extraYAML: `reactions:
  review_comments:
    provider: gitea
    watch_window_ms: 9223372036855
`,
			wantCheck: "reactions.review_comments",
		},
		{
			name: "bot_review",
			extraYAML: `reactions:
  bot_review:
    provider: gitea
    watch_window_ms: 9223372036855
`,
			wantCheck: "reactions.bot_review",
		},
		{
			name: "merge_conflicts",
			extraYAML: `reactions:
  merge_conflicts:
    provider: gitea
    watch_window_ms: 9223372036855
`,
			wantCheck: "reactions.merge_conflicts",
		},
		{
			name: "auto_merge",
			extraYAML: `reactions:
  auto_merge:
    provider: gitea
    watch_window_ms: 9223372036855
`,
			wantCheck: "reactions.auto_merge",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			wfPath := writeCustomWorkflowFile(t, dir, forgeFaultWorkflow(tt.extraYAML))

			var stdout, stderr bytes.Buffer
			code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
			if code != 1 {
				t.Fatalf("run(validate --format json) = %d, want 1; stderr: %s", code, stderr.String())
			}

			var out validateOutput
			if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
				t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
			}
			if out.Valid {
				t.Errorf("validateOutput.Valid = true, want false")
			}

			d := diagWithCheck(out.Errors, tt.wantCheck)
			if d == nil {
				t.Fatalf("validateOutput.Errors = %v, want a diagnostic with check %q", out.Errors, tt.wantCheck)
			}
			if want := fmt.Sprintf("%d", overCeiling); !strings.Contains(d.Message, want) {
				t.Errorf("diagnostic message = %q, want offending value %q", d.Message, want)
			}
		})
	}
}

func TestValidateGiteaForge(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                string
		extraYAML           string
		wantChecks          []string
		wantMessageContains map[string]string
		wantCode            int
	}{
		{
			name: "bot_review bare string bot_usernames",
			extraYAML: `reactions:
  bot_review:
    provider: gitea
    bot_usernames: alice
`,
			wantChecks: []string{"reactions.bot_review"},
			wantCode:   1,
		},
		{
			name: "auto_merge strategy rebase-merge",
			extraYAML: `reactions:
  auto_merge:
    provider: gitea
    strategy: rebase-merge
`,
			wantChecks: []string{"reactions.auto_merge"},
			wantCode:   1,
		},
		{
			name: "unregistered SCM provider",
			extraYAML: `reactions:
  bot_review:
    provider: gitea-scm
`,
			wantChecks: []string{"scm_adapter"},
			wantCode:   1,
		},
		{
			name: "unregistered CI provider",
			extraYAML: `reactions:
  ci_failure:
    provider: gitea-ci
`,
			wantChecks: []string{"scm_adapter", "ci_provider"},
			wantMessageContains: map[string]string{
				"scm_adapter": "ci_failure",
			},
			wantCode: 1,
		},
		{
			name: "active reactions naming different providers",
			extraYAML: `reactions:
  bot_review:
    provider: gitea
  auto_merge:
    provider: github
`,
			wantChecks: []string{"reactions.scm_provider_conflict"},
			wantCode:   1,
		},
		{
			name: "ci_failure provider conflict with review_comments",
			extraYAML: `reactions:
  review_comments:
    provider: gitlab
  ci_failure:
    provider: github
`,
			wantChecks: []string{"reactions.scm_provider_conflict"},
			wantMessageContains: map[string]string{
				"reactions.scm_provider_conflict": "ci_failure",
			},
			wantCode: 1,
		},
		{
			name: "fully valid gitea forge configuration",
			extraYAML: `reactions:
  bot_review:
    provider: gitea
    bot_usernames:
      - sortie-bot
  auto_merge:
    provider: gitea
    strategy: squash
  ci_failure:
    provider: gitea
`,
			wantChecks: nil,
			wantCode:   0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			wfPath := writeCustomWorkflowFile(t, dir, giteaForgeWorkflow(tt.extraYAML))

			var stdout, stderr bytes.Buffer
			code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
			if code != tt.wantCode {
				t.Fatalf("run(validate) = %d, want %d; stderr: %s", code, tt.wantCode, stderr.String())
			}

			var out validateOutput
			if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
				t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
			}

			if len(tt.wantChecks) == 0 {
				if !out.Valid {
					t.Errorf("validateOutput.Valid = false, want true; errors: %v", out.Errors)
				}
				for _, key := range forgeCheckKeys {
					if d := diagWithCheck(out.Errors, key); d != nil {
						t.Errorf("validateOutput.Errors contains forge diagnostic %q = %v, want none", key, d)
					}
					if d := diagWithCheck(out.Warnings, key); d != nil {
						t.Errorf("validateOutput.Warnings contains forge diagnostic %q = %v, want none", key, d)
					}
				}
				return
			}

			if out.Valid {
				t.Errorf("validateOutput.Valid = true, want false")
			}
			for _, wantCheck := range tt.wantChecks {
				d := diagWithCheck(out.Errors, wantCheck)
				if d == nil {
					t.Fatalf("validateOutput.Errors = %v, want a diagnostic with check %q", out.Errors, wantCheck)
				}
				if d.Severity != "error" {
					t.Errorf("validateOutput.Errors[%q].Severity = %q, want %q", wantCheck, d.Severity, "error")
				}
			}
			for check, substr := range tt.wantMessageContains {
				d := diagWithCheck(out.Errors, check)
				if d == nil {
					t.Fatalf("validateOutput.Errors = %v, want a diagnostic with check %q", out.Errors, check)
				}
				if !strings.Contains(d.Message, substr) {
					t.Errorf("validateOutput.Errors[%q].Message = %q, want substring %q", check, d.Message, substr)
				}
			}
		})
	}

	t.Run("messages never leak the tracker api key", func(t *testing.T) {
		t.Parallel()

		const apiKey = "gitea-forge-test-token"

		dir := t.TempDir()
		wfPath := writeCustomWorkflowFile(t, dir, giteaForgeWorkflow(`reactions:
  bot_review:
    provider: gitea
    bot_usernames: not-a-list
  auto_merge:
    provider: gitea
    strategy: rebase-merge
`))

		var stdout, stderr bytes.Buffer
		code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("run(validate) = %d, want 1; stderr: %s", code, stderr.String())
		}

		var out validateOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
		}
		for _, d := range out.Errors {
			if strings.Contains(d.Message, apiKey) {
				t.Errorf("validateOutput.Errors contains message %q with the tracker api key", d.Message)
			}
		}
	})
}

func TestValidateForgeFoldPointJSON(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		extraYAML string
		wantCheck string
	}{
		{
			name: "auto_merge invalid strategy, no preflight error",
			extraYAML: `reactions:
  auto_merge:
    provider: gitea
    strategy: rebase-merge
`,
			wantCheck: "reactions.auto_merge",
		},
		{
			name: "unregistered SCM provider, no preflight error",
			extraYAML: `reactions:
  bot_review:
    provider: gitea-scm
`,
			wantCheck: "scm_adapter",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			wfPath := writeCustomWorkflowFile(t, dir, forgeFaultWorkflow(tt.extraYAML))

			var stdout, stderr bytes.Buffer
			code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
			if code != 1 {
				t.Fatalf("run(validate --format json) = %d, want 1; stderr: %s", code, stderr.String())
			}

			var out validateOutput
			if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
				t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
			}
			if out.Valid {
				t.Errorf("validateOutput.Valid = true, want false (forge-only error must not be masked by a passing preflight)")
			}
			if d := diagWithCheck(out.Errors, tt.wantCheck); d == nil {
				t.Errorf("validateOutput.Errors = %v, want a diagnostic with check %q", out.Errors, tt.wantCheck)
			}
		})
	}

	t.Run("text format also exits 1 with no preflight error", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		wfPath := writeCustomWorkflowFile(t, dir, forgeFaultWorkflow(`reactions:
  auto_merge:
    provider: gitea
    strategy: rebase-merge
`))

		var stdout, stderr bytes.Buffer
		code := run(context.Background(), []string{"validate", wfPath}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("run(validate) = %d, want 1; stderr: %s", code, stderr.String())
		}
	})
}

func giteaShadowedEscalationWorkflow() []byte {
	return []byte(`---
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: mock
reactions:
  bot_review:
    provider: gitea
    escalation: bogus
---
Do {{ .issue.title }}.
`)
}

func TestValidateShadowedEscalation(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, giteaShadowedEscalationWorkflow())

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate --format json) = %d, want 1; stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if out.Valid {
		t.Errorf("validateOutput.Valid = true, want false")
	}

	const wantCheck = "config.reactions.bot_review.escalation"
	if d := diagWithCheck(out.Errors, wantCheck); d == nil {
		t.Errorf("validateOutput.Errors = %v, want a diagnostic with check %q", out.Errors, wantCheck)
	}

	for _, shadowed := range []string{"reactions.bot_review", "reactions.auto_merge"} {
		if d := diagWithCheck(out.Errors, shadowed); d != nil {
			t.Errorf("validateOutput.Errors contains shadowed check %q = %v, want absent (config layer must exit first)", shadowed, d)
		}
	}
}

func handoffStateWorkflow(kind, handoff string) []byte {
	return fmt.Appendf(nil, `---
polling:
  interval_ms: 30000
tracker:
  kind: %s
  active_states:
    - "In Review"
  terminal_states:
    - "Done"
  handoff_state: %q
agent:
  kind: mock
---
Do {{ .issue.title }}.
`, kind, handoff)
}

func TestValidateRejectsInvalidHandoffEvidenceOffline(t *testing.T) {
	t.Parallel()

	workflow := []byte(`---
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
  handoff_state: Human Review
  handoff_evidence: required
agent:
  kind: mock
---
Do {{ .issue.title }}.
`)
	wfPath := writeCustomWorkflowFile(t, t.TempDir(), workflow)

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(validate --format json) = %d, want 1; stderr: %s", code, stderr.String())
	}

	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q): %v", stdout.String(), err)
	}
	if out.Valid {
		t.Error("validateOutput.Valid = true, want false")
	}
	const wantCheck = "config.tracker.handoff_evidence"
	diagnostic := diagWithCheck(out.Errors, wantCheck)
	if diagnostic == nil {
		t.Fatalf("validateOutput.Errors = %v, want diagnostic %q", out.Errors, wantCheck)
	}
	if !strings.Contains(diagnostic.Message, "observed, strict, or off") {
		t.Errorf("diagnostic.Message = %q, want allowed policy names", diagnostic.Message)
	}
}

func TestValidateHandoffStateCollisionEveryTrackerKind(t *testing.T) {
	t.Parallel()

	kinds := registry.Trackers.Kinds()
	if len(kinds) == 0 {
		t.Fatal("registry.Trackers.Kinds() is empty; the subtests below would assert nothing")
	}

	collisions := []struct {
		name    string
		handoff string
		wantMsg string
	}{
		{
			name:    "active state",
			handoff: "In Review",
			wantMsg: `config.tracker.handoff_state: "In Review" collides with active state "In Review"`,
		},
		{
			name:    "terminal state",
			handoff: "Done",
			wantMsg: `config.tracker.handoff_state: "Done" collides with terminal state "Done"`,
		},
		{
			name:    "terminal state, different casing",
			handoff: "done",
			wantMsg: `config.tracker.handoff_state: "done" collides with terminal state "Done"`,
		},
	}

	for _, kind := range kinds {
		for _, tc := range collisions {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				t.Parallel()

				wfPath := writeCustomWorkflowFile(t, t.TempDir(), handoffStateWorkflow(kind, tc.handoff))

				var stdout, stderr bytes.Buffer
				code := run(context.Background(), []string{"validate", wfPath}, &stdout, &stderr)
				if code != 1 {
					t.Fatalf("run(validate) = %d, want 1; stderr: %s", code, stderr.String())
				}
				if !strings.Contains(stderr.String(), tc.wantMsg) {
					t.Errorf("stderr = %q, want to contain %q", stderr.String(), tc.wantMsg)
				}
			})
		}

		t.Run(kind+"/no collision", func(t *testing.T) {
			t.Parallel()

			wfPath := writeCustomWorkflowFile(t, t.TempDir(), handoffStateWorkflow(kind, "Awaiting Human"))

			var stdout, stderr bytes.Buffer
			run(context.Background(), []string{"validate", wfPath}, &stdout, &stderr)

			// Exit code is unconstrained: some kinds fail preflight on missing credentials.
			if strings.Contains(stderr.String(), "config.tracker.handoff_state") {
				t.Errorf("stderr = %q, want no handoff_state diagnostic for a non-colliding state", stderr.String())
			}
		})
	}
}

func runValidateWorkflow(t *testing.T, content []byte) (int, string) {
	t.Helper()
	wfPath := writeCustomWorkflowFile(t, t.TempDir(), content)

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"validate", wfPath}, &stdout, &stderr)
	return code, stderr.String()
}

func TestValidateNoChangeStateRejectionsAreOffline(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		trackerYAM string
		wantCheck  string
		wantMsg    string
	}{
		{
			name: "requires handoff_state",
			trackerYAM: "tracker:\n  kind: file\n  active_states: [\"To Do\"]\n  terminal_states: [\"Done\"]\n" +
				"  no_change_state: Done\n",
			wantCheck: "config.tracker.no_change_state",
			wantMsg:   "requires tracker.handoff_state",
		},
		{
			name: "neither handoff_state nor a terminal state",
			trackerYAM: "tracker:\n  kind: file\n  active_states: [\"To Do\"]\n  terminal_states: [\"Done\"]\n" +
				"  handoff_state: Human Review\n  no_change_state: Somewhere Else\n",
			wantCheck: "config.tracker.no_change_state",
			wantMsg:   "must equal tracker.handoff_state or name a member of tracker.terminal_states",
		},
		{
			name: "explicit empty string",
			trackerYAM: "tracker:\n  kind: file\n  active_states: [\"To Do\"]\n  terminal_states: [\"Done\"]\n" +
				"  handoff_state: Human Review\n  no_change_state: \"\"\n",
			wantCheck: "config.tracker.no_change_state",
			wantMsg:   "must not be empty",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			content := []byte("---\n" +
				"polling:\n  interval_ms: 30000\n" +
				tt.trackerYAM +
				"agent:\n  kind: mock\n" +
				"file:\n  path: issues.json\n" +
				"---\nDo {{ .issue.title }}.\n")
			wfPath := writeCustomWorkflowFile(t, t.TempDir(), content)

			var stdout, stderr bytes.Buffer
			code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
			if code != 1 {
				t.Fatalf("run(validate) = %d, want 1; stderr: %s", code, stderr.String())
			}

			var out validateOutput
			if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
				t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
			}
			if out.Valid {
				t.Errorf("validateOutput.Valid = true, want false")
			}

			found := false
			for _, d := range out.Errors {
				if d.Check == tt.wantCheck {
					found = true
					if !strings.Contains(d.Message, tt.wantMsg) {
						t.Errorf("diagnostic.Message = %q, want substring %q", d.Message, tt.wantMsg)
					}
					break
				}
			}
			if !found {
				t.Errorf("validateOutput.Errors = %v, want a diagnostic with check %q", out.Errors, tt.wantCheck)
			}
		})
	}
}

func nonEmptyLines(s string) []string {
	var lines []string
	for line := range strings.SplitSeq(s, "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func TestValidateDispatch_MissingAgentBlock(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	content := []byte("---\n" +
		"polling:\n  interval_ms: 30000\n" +
		"tracker:\n  kind: file\n  active_states: [\"To Do\"]\n  terminal_states: [\"Done\"]\n" +
		"agent:\n  kind: claude-code\n  command: /usr/bin/claude\n" +
		"claude-code: {}\n" +
		"file:\n  path: issues.json\n" +
		"dispatch:\n  rules:\n    - agent: codex\n" +
		"---\nDo {{ .issue.title }}.\n")
	wfPath := writeCustomWorkflowFile(t, dir, content)

	t.Run("text format", func(t *testing.T) {
		t.Parallel()

		var stdout, stderr bytes.Buffer
		code := run(context.Background(), []string{"validate", wfPath}, &stdout, &stderr)

		if code != 1 {
			t.Fatalf("run(validate) = %d, want 1; stderr: %s", code, stderr.String())
		}

		lines := nonEmptyLines(stderr.String())
		if len(lines) != 1 {
			t.Fatalf("stderr lines = %v, want exactly 1", lines)
		}
		if !strings.Contains(lines[0], "dispatch.agent.missing_block") {
			t.Errorf("stderr line = %q, want it to mention dispatch.agent.missing_block", lines[0])
		}
	})

	t.Run("json format", func(t *testing.T) {
		t.Parallel()

		var stdout, stderr bytes.Buffer
		code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)

		if code != 1 {
			t.Fatalf("run(validate) = %d, want 1; stderr: %s", code, stderr.String())
		}

		var out validateOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
		}
		if out.Valid {
			t.Errorf("validateOutput.Valid = true, want false")
		}
		if len(out.Errors) != 1 {
			t.Fatalf("validateOutput.Errors = %v, want exactly 1", out.Errors)
		}
		if out.Errors[0].Check != "dispatch.agent.missing_block" {
			t.Errorf("validateOutput.Errors[0].Check = %q, want %q", out.Errors[0].Check, "dispatch.agent.missing_block")
		}
	})
}

// Lives in cmd/sortie because only its blank imports populate every registry; elsewhere the check would pass vacuously.
func TestAgentRegistryKindsDisjointFromOtherFamilies(t *testing.T) {
	t.Parallel()

	families := map[string][]string{
		"registry.Trackers":    registry.Trackers.Kinds(),
		"registry.SCMAdapters": registry.SCMAdapters.Kinds(),
		"registry.CIProviders": registry.CIProviders.Kinds(),
		"registry.Notifiers":   registry.Notifiers.Kinds(),
	}
	agentKinds := registry.Agents.Kinds()

	if len(agentKinds) == 0 {
		t.Fatal("registry.Agents.Kinds() is empty; the disjointness assertion below would assert nothing")
	}
	for name, kinds := range families {
		if len(kinds) == 0 {
			t.Fatalf("%s.Kinds() is empty; the disjointness assertion below would assert nothing", name)
		}
	}

	for _, agentKind := range agentKinds {
		for familyName, kinds := range families {
			if slices.Contains(kinds, agentKind) {
				t.Errorf("agent kind %q also registered in %s; kind names must be disjoint across families", agentKind, familyName)
			}
		}
	}
}

func triageUnsupportedKeyWorkflow() []byte {
	return []byte(`---
polling:
  interval_ms: 30000
tracker:
  kind: file
  api_key: "unused"
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: mock
file:
  path: issues.json
reactions:
  auto_merge:
    provider: github
    triage:
      script: "./triage.sh"
---
Do {{ .issue.title }}.
`)
}

func triageBlankScriptWorkflow() []byte {
	return []byte(`---
polling:
  interval_ms: 30000
tracker:
  kind: file
  api_key: "unused"
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: mock
file:
  path: issues.json
reactions:
  merge_conflicts:
    provider: github
    triage:
      script: "   "
---
Do {{ .issue.title }}.
`)
}

func triageTimeoutOutOfRangeWorkflow() []byte {
	return []byte(`---
polling:
  interval_ms: 30000
tracker:
  kind: file
  api_key: "unused"
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: mock
file:
  path: issues.json
reactions:
  merge_conflicts:
    provider: github
    triage:
      script: "./triage.sh"
      timeout_ms: 700000
---
Do {{ .issue.title }}.
`)
}

func TestValidateTriageConfigErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		workflow  []byte
		wantCheck string
	}{
		{"unsupported_key", triageUnsupportedKeyWorkflow(), "config.reactions.auto_merge.triage"},
		{"blank_script", triageBlankScriptWorkflow(), "config.reactions.merge_conflicts.triage.script"},
		{"timeout_out_of_range", triageTimeoutOutOfRangeWorkflow(), "config.reactions.merge_conflicts.triage.timeout_ms"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			writeIssuesFixture(t, dir)
			wfPath := writeCustomWorkflowFile(t, dir, tt.workflow)

			var stdout, stderr bytes.Buffer
			code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
			if code != 1 {
				t.Fatalf("run(validate) = %d, want 1; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
			}

			var out validateOutput
			if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
				t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
			}
			if out.Valid {
				t.Error("validateOutput.Valid = true, want false")
			}

			found := false
			for _, d := range out.Errors {
				if d.Check == tt.wantCheck {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("validateOutput.Errors = %v, want a diagnostic with check %q", out.Errors, tt.wantCheck)
			}
		})
	}
}

const retiredValidateKind = "fixture-legacy-agent"

func init() {
	registry.RetiredAgents.Register(retiredValidateKind, registry.RetiredAgent{
		Replacement:   "mock",
		CredentialEnv: registry.DeclareCredentialEnv(),
		Convert: func(in registry.AgentConversionInput) (registry.AgentConversion, *registry.AgentConversionFault) {
			if _, refused := in.Settings["bad"]; refused {
				return registry.AgentConversion{}, &registry.AgentConversionFault{Key: "bad", Message: "bad is refused"}
			}
			return registry.AgentConversion{
				Command:        domain.AgentCommand{Line: "fixture-cli serve"},
				Args:           []string{"serve"},
				DefaultCommand: "fixture-cli",
			}, nil
		},
	})
}

func agentKindWorkflow(agentBlock, extraBlocks string) []byte {
	return fmt.Appendf(nil, `---
polling:
  interval_ms: 30000
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
%s
file:
  path: issues.json
%s---
Do {{ .issue.title }}.
`, agentBlock, extraBlocks)
}

func runValidateJSON(t *testing.T, wfPath string) (int, validateOutput) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)
	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v; stderr: %s", stdout.String(), err, stderr.String())
	}
	return code, out
}

func diagChecks(diags []validateDiag) []string {
	checks := make([]string, len(diags))
	for i, d := range diags {
		checks[i] = d.Check
	}
	slices.Sort(checks)
	return checks
}

func TestValidateRetiredKind_MatchesItsHandConvertedForm(t *testing.T) {
	dir := filepath.Dir(setupRunDir(t))
	retiredPath := writeCustomWorkflowFile(t, dir, agentKindWorkflow("  kind: "+retiredValidateKind, ""))
	convertedPath := filepath.Join(dir, "CONVERTED.md")
	if err := os.WriteFile(convertedPath, agentKindWorkflow("  kind: mock", ""), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("json", func(t *testing.T) {
		retiredCode, retired := runValidateJSON(t, retiredPath)
		convertedCode, converted := runValidateJSON(t, convertedPath)

		if retiredCode != convertedCode || retired.Valid != converted.Valid {
			t.Errorf("retired form exit code %d, valid %v; converted form exit code %d, valid %v; want the same",
				retiredCode, retired.Valid, convertedCode, converted.Valid)
		}
		wantChecks := append(diagChecks(converted.Warnings), "agent.kind.retired")
		slices.Sort(wantChecks)
		if got := diagChecks(retired.Warnings); !slices.Equal(got, wantChecks) {
			t.Errorf("retired form warnings = %v, want the converted form's plus one agent.kind.retired: %v", got, wantChecks)
		}
		if slices.Contains(diagChecks(retired.Warnings), "agent.kind.deprecated") {
			t.Errorf("retired form warnings = %v, want no agent.kind.deprecated", retired.Warnings)
		}
	})

	t.Run("text", func(t *testing.T) {
		var stdout, stderr bytes.Buffer

		code := run(context.Background(), []string{"validate", retiredPath}, &stdout, &stderr)

		if code != 0 {
			t.Fatalf("run(validate) = %d, want 0; stderr: %s", code, stderr.String())
		}
		if got := strings.Count(stderr.String(), "warning: agent.kind.retired: "); got != 1 {
			t.Errorf("stderr holds %d agent.kind.retired warnings, want exactly 1: %s", got, stderr.String())
		}
		if strings.Contains(stderr.String(), "agent.kind.deprecated") {
			t.Errorf("stderr = %q, want no agent.kind.deprecated", stderr.String())
		}
	})
}

func TestValidateAgentCommandForms(t *testing.T) {
	dir := filepath.Dir(setupRunDir(t))

	tests := []struct {
		name      string
		command   string
		wantCheck string
	}{
		{name: "list of strings passes", command: `  command: ["/usr/bin/true", "a b"]`},
		{name: "string passes", command: `  command: /usr/bin/true --flag`},
		{name: "empty list", command: `  command: []`, wantCheck: "config.agent.command"},
		{name: "mapping", command: `  command: {run: agent}`, wantCheck: "config.agent.command"},
		{name: "number", command: `  command: 7`, wantCheck: "config.agent.command"},
		{name: "empty element zero", command: `  command: ["", "x"]`, wantCheck: "config.agent.command[0]"},
		{name: "whitespace-only element zero", command: `  command: [" ", "x"]`, wantCheck: "config.agent.command[0]"},
		{name: "non-string element", command: `  command: ["agent", 5]`, wantCheck: "config.agent.command[1]"},
		{name: "empty later element", command: `  command: ["agent", ""]`, wantCheck: "config.agent.command[1]"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wfPath := writeCustomWorkflowFile(t, dir, agentKindWorkflow("  kind: mock\n"+tt.command, ""))

			code, out := runValidateJSON(t, wfPath)

			if tt.wantCheck == "" {
				if code != 0 || !out.Valid {
					t.Fatalf("run(validate) = %d, valid %v, errors %v, want a valid workflow", code, out.Valid, out.Errors)
				}
				if slices.Contains(diagChecks(out.Warnings), "type_mismatch") {
					t.Errorf("warnings = %v, want no type_mismatch", out.Warnings)
				}
				return
			}
			if code != 1 || out.Valid {
				t.Fatalf("run(validate) = %d, valid %v, want exit 1 and invalid", code, out.Valid)
			}
			if got := diagChecks(out.Errors); !slices.Equal(got, []string{tt.wantCheck}) {
				t.Errorf("errors = %v, want exactly [%s]", got, tt.wantCheck)
			}
		})
	}
}

func TestValidateRetiredKind_ConversionFaultReportsTheRetiredKey(t *testing.T) {
	dir := filepath.Dir(setupRunDir(t))
	wfPath := writeCustomWorkflowFile(t, dir, agentKindWorkflow("  kind: "+retiredValidateKind, retiredValidateKind+":\n  bad: true\n"))

	code, out := runValidateJSON(t, wfPath)

	if code != 1 || out.Valid {
		t.Fatalf("run(validate) = %d, valid %v, want exit 1 and invalid", code, out.Valid)
	}
	if got, want := diagChecks(out.Errors), []string{"config." + retiredValidateKind + ".bad"}; !slices.Equal(got, want) {
		t.Errorf("errors = %v, want %v", got, want)
	}
}

func ruleBlockValidateWorkflow(extraRule string) []byte {
	return fmt.Appendf(nil, `---
tracker:
  kind: file
  active_states: [To Do]
  terminal_states: [Done]
agent: {kind: agent-client-protocol, command: /usr/bin/true}
agent-client-protocol: {model: provider/strong, effort: high, args: [--top, $SORTIE_TEST_1711_UNSET]}
dispatch:
  rules:
    - {name: low-cost, match: {labels: [cheap]}, agent-client-protocol: {model: $SORTIE_TEST_1191_MODEL}}
%sfile: {path: issues.json}
---
Do {{ .issue.title }}.
`, extraRule)
}

func TestValidateRuleSettingsBlocks(t *testing.T) {
	t.Setenv("SORTIE_TEST_1191_MODEL", "")

	const badRulePrefix = `dispatch rule "bad" (dispatch.rules[1].agent-client-protocol): `
	tests := []struct {
		name       string
		extraRule  string
		wantCode   int
		wantCheck  string
		wantPrefix string
	}{
		{name: "a rule's wrong-typed key draws its diagnostic and exits 1", extraRule: "    - {name: bad, match: {labels: [bad]}, agent-client-protocol: {effort: 5}}\n", wantCode: 1, wantCheck: "agent-client-protocol.effort.wrong_type", wantPrefix: badRulePrefix},
		{name: "a rule's empty args element draws its diagnostic and exits 1", extraRule: "    - {name: bad, match: {labels: [bad]}, agent-client-protocol: {args: [--x, \"\"]}}\n", wantCode: 1, wantCheck: "agent-client-protocol.args.empty_element", wantPrefix: badRulePrefix},
		{name: "a clean rule block with an unset variable in args exits 0", extraRule: "    - {name: scoped, match: {labels: [scoped]}, agent-client-protocol: {args: [--deny-tool, $SORTIE_TEST_1711_UNSET]}}\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, out := validateEffortJSON(t, ruleBlockValidateWorkflow(tt.extraRule))

			wantError := tt.wantCheck != ""
			if code != tt.wantCode || out.Valid == wantError {
				t.Errorf("validate exit code, valid = %d, %v, want %d, %v; errors: %+v", code, out.Valid, tt.wantCode, !wantError, out.Errors)
			}
			reported := slices.ContainsFunc(out.Errors, func(d validateDiag) bool {
				return d.Check == tt.wantCheck && strings.HasPrefix(d.Message, tt.wantPrefix)
			})
			if reported != wantError {
				t.Errorf("errors = %+v, want %s prefixed %q: %v", out.Errors, tt.wantCheck, tt.wantPrefix, wantError)
			}
			unresolved := slices.ContainsFunc(out.Warnings, func(d validateDiag) bool {
				return d.Check == "unresolved_extension_var" && strings.HasPrefix(d.Message, "dispatch.rules[0].agent-client-protocol.model: ")
			})
			inherited := slices.ContainsFunc(out.Warnings, func(d validateDiag) bool { return d.Check == "agent.effort.inherited" })
			if !unresolved || !inherited {
				t.Errorf("warnings = %+v, want unresolved_extension_var on dispatch.rules[0].agent-client-protocol.model and agent.effort.inherited", out.Warnings)
			}
			if slices.ContainsFunc(out.Warnings, func(d validateDiag) bool {
				return d.Check == "unresolved_extension_var" && strings.Contains(d.Message, "agent-client-protocol.args")
			}) {
				t.Errorf("warnings = %+v, want none naming agent-client-protocol.args, which loads its elements as written", out.Warnings)
			}
		})
	}
}

func deprecatedNotificationsWorkflow() []byte {
	return []byte(`---
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
  comments:
    on_dispatch: true
agent:
  kind: mock
notifications:
  - kind: webhook
    url: $SORTIE_TEST_WEBHOOK_URL
---
Do {{ .issue.title }}.
`)
}

func TestValidateDeprecatedNotificationSettingsAreWarnings(t *testing.T) {
	t.Setenv("SORTIE_TEST_WEBHOOK_URL", "https://example.com/hook")
	dir := t.TempDir()
	wfPath := writeCustomWorkflowFile(t, dir, deprecatedNotificationsWorkflow())

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)

	if code != 0 {
		t.Fatalf("run(validate) = %d, want 0; stderr: %s", code, stderr.String())
	}
	var out validateOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
	}
	if !out.Valid {
		t.Errorf("validateOutput.Valid = false, want true: deprecated settings are warnings only")
	}

	want := map[string]string{
		"tracker.comments.on_dispatch.deprecated": "tracker.comments.on_dispatch is deprecated and keeps posting until it is removed; list session.started in the events of a notifications entry of kind tracker_comment, then remove the key",
		"notifications[0].events.missing":         "notifications[0] has no events and receives agent.message only, which is deprecated; add events: [agent.message] to keep its current behavior",
	}
	for _, w := range out.Warnings {
		if wantMessage, ok := want[w.Check]; ok {
			if w.Message != wantMessage || w.Severity != "warning" {
				t.Errorf("warning %q = {%q %q}, want severity warning and message %q", w.Check, w.Severity, w.Message, wantMessage)
			}
			delete(want, w.Check)
		}
	}
	for check := range want {
		t.Errorf("validateOutput.Warnings = %v, want a warning under check %q", out.Warnings, check)
	}
}

func TestValidateChecksDestinationConstruction(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		entry    string
		wantCode int
		wantDiag bool
	}{
		{
			name:     "webhook with an empty url is rejected",
			entry:    "  - kind: webhook\n    url: \"\"\n",
			wantCode: 1,
			wantDiag: true,
		},
		{
			name:     "telegram token and chat id construct",
			entry:    "  - kind: telegram\n    bot_token: \"123456:test-token\"\n    chat_id: -1001234567890\n",
			wantCode: 0,
		},
		{
			name:     "telegram without chat id is rejected",
			entry:    "  - kind: telegram\n    bot_token: \"123456:test-token\"\n",
			wantCode: 1,
			wantDiag: true,
		},
		{
			name:     "discord webhook url constructs",
			entry:    "  - kind: discord\n    webhook_url: \"https://discord.com/api/webhooks/1/test-token\"\n",
			wantCode: 0,
		},
		{
			name:     "discord without webhook url is rejected",
			entry:    "  - kind: discord\n",
			wantCode: 1,
			wantDiag: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			wfPath := writeCustomWorkflowFile(t, t.TempDir(), []byte(`---
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: mock
notifications:
`+tt.entry+`    events: [budget.held]
---
Do {{ .issue.title }}.
`))

			var stdout, stderr bytes.Buffer
			code := run(context.Background(), []string{"validate", "--format", "json", wfPath}, &stdout, &stderr)

			if code != tt.wantCode {
				t.Fatalf("run(validate) = %d, want %d; stdout: %s stderr: %s", code, tt.wantCode, stdout.String(), stderr.String())
			}
			var out validateOutput
			if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
				t.Fatalf("json.Unmarshal(%q) error: %v", stdout.String(), err)
			}
			hasDiag := slices.ContainsFunc(out.Errors, func(d validateDiag) bool { return d.Check == "config.notifications[0]" })
			if hasDiag != tt.wantDiag || out.Valid == tt.wantDiag {
				t.Errorf("validateOutput (Valid, config.notifications[0] diagnostic) = (%v, %v), want (%v, %v)", out.Valid, hasDiag, !tt.wantDiag, tt.wantDiag)
			}
		})
	}
}

const (
	slackFailedTemplate = `  - kind: slack
    webhook_url: "https://hooks.slack.com/services/T000/B000/xxxx"
    events: [session.failed, session.stopped, escalation.ci_failure]
    templates:
      session.failed: "failed:{{ .severity }}:{{ duration .elapsed_seconds }}"
`
	trackerCommentFailedTemplate = `  - kind: tracker_comment
    events: [session.failed]
    templates:
      session.failed: "failed:{{ .severity }}:{{ duration .elapsed_seconds }}"
`
)

func runValidateNotifications(t *testing.T, entries string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	wfPath := writeCustomWorkflowFile(t, t.TempDir(), []byte(`---
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: mock
notifications:
`+entries+`---
Do {{ .issue.title }}.
`))

	var out, errOut bytes.Buffer
	code = run(context.Background(), append([]string{"validate"}, append(args, wfPath)...), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestValidateNotificationTemplates(t *testing.T) {
	t.Parallel()

	type renderWant struct {
		destination string
		kind        string
		profile     string
		text        *regexp.Regexp
	}
	failedText := regexp.MustCompile(`^failed:(info|warning|critical):[1-9][0-9hms]*$`)
	bareText := regexp.MustCompile(`^failed:(info|warning|critical):0s$`)

	tests := []struct {
		name        string
		entries     string
		render      string
		wantCode    int
		wantErrors  []string
		wantMessage *regexp.Regexp
		wantWarning string
		wantRenders []renderWant
	}{
		{
			name:        "unknown name names the entry, event, position, and names on offer",
			entries:     strings.Replace(slackFailedTemplate, ".severity", ".sesion_id", 1),
			wantCode:    1,
			wantErrors:  []string{"config.notifications[0].templates[session.failed]"},
			wantMessage: regexp.MustCompile(`line \d+, column \d+.*sesion_id.*elapsed_seconds`),
		},
		{
			name:       "error on the second entry names that entry",
			entries:    slackFailedTemplate + strings.Replace(trackerCommentFailedTemplate, ".severity", ".run", 1),
			wantCode:   1,
			wantErrors: []string{"config.notifications[1].templates[session.failed]"},
		},
		{
			name:        "error renders nothing",
			entries:     slackFailedTemplate + "reactions:\n  label_commands:\n    provider: not-a-real-adapter\n",
			render:      "session.failed",
			wantCode:    1,
			wantErrors:  []string{"scm_adapter"},
			wantRenders: []renderWant{},
		},
		{
			name:        "session.stopped template without agent_text warns and stays valid",
			entries:     strings.Replace(slackFailedTemplate, `      session.failed:`, "      session.stopped: \"stopped {{ .stop_reason }}\"\n      session.failed:", 1),
			wantWarning: "notifications[0].templates[session.stopped].agent_text",
		},
		{
			name:     "session.failed render covers every destination, full then bare",
			entries:  slackFailedTemplate + trackerCommentFailedTemplate,
			render:   "session.failed",
			wantCode: 0,
			wantRenders: []renderWant{
				{destination: "notifications[0]", kind: "slack", profile: "full", text: failedText},
				{destination: "notifications[0]", kind: "slack", profile: "bare", text: bareText},
				{destination: "notifications[1]", kind: "tracker_comment", profile: "full", text: failedText},
				{destination: "notifications[1]", kind: "tracker_comment", profile: "bare", text: bareText},
			},
		},
		{
			name:        "unknown event is an args error",
			entries:     slackFailedTemplate,
			render:      "session.nope",
			wantCode:    1,
			wantErrors:  []string{"args"},
			wantRenders: []renderWant{},
		},
		{
			name:        "unknown case is an args error",
			entries:     slackFailedTemplate,
			render:      "escalation.ci_failure:nope",
			wantCode:    1,
			wantErrors:  []string{"args"},
			wantRenders: []renderWant{},
		},
		{
			name:        "case on an event without cases is an args error",
			entries:     slackFailedTemplate,
			render:      "session.failed:exhausted",
			wantCode:    1,
			wantErrors:  []string{"args"},
			wantRenders: []renderWant{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			args := []string{"--format", "json"}
			if tt.render != "" {
				args = append(args, "--render", tt.render)
			}

			code, stdout, stderr := runValidateNotifications(t, tt.entries, args...)

			if code != tt.wantCode {
				t.Fatalf("run(validate %v) = %d, want %d; stdout: %s stderr: %s", args, code, tt.wantCode, stdout, stderr)
			}
			var out validateOutput
			if err := json.Unmarshal([]byte(stdout), &out); err != nil {
				t.Fatalf("json.Unmarshal(%q): %v", stdout, err)
			}
			if gotErrors := diagChecks(out.Errors); !slices.Equal(gotErrors, tt.wantErrors) {
				t.Errorf("validate %v error checks = %v, want %v", args, gotErrors, tt.wantErrors)
			}
			if tt.wantMessage != nil && !tt.wantMessage.MatchString(out.Errors[0].Message) {
				t.Errorf("validate %v error message = %q, want it to match %q", args, out.Errors[0].Message, tt.wantMessage)
			}
			if tt.wantWarning != "" && !slices.Contains(diagChecks(out.Warnings), tt.wantWarning) {
				t.Errorf("validate %v warning checks = %v, want %q", args, diagChecks(out.Warnings), tt.wantWarning)
			}
			if tt.render == "" {
				if out.Renders != nil {
					t.Errorf("validate %v renders = %v, want absent without --render", args, out.Renders)
				}
				return
			}
			if out.Renders == nil || len(out.Renders) != len(tt.wantRenders) {
				t.Fatalf("validate %v renders = %+v, want %d entries", args, out.Renders, len(tt.wantRenders))
			}
			for i, want := range tt.wantRenders {
				got := out.Renders[i]
				if got.Destination != want.destination || got.Kind != want.kind || got.Profile != want.profile || got.Event != tt.render || got.Case != "" || !want.text.MatchString(got.Text) {
					t.Errorf("validate %v renders[%d] = %+v, want destination %q kind %q profile %q event %q no case text matching %q", args, i, got, want.destination, want.kind, want.profile, tt.render, want.text)
				}
			}
		})
	}
}

func TestValidateRenderTextFormat(t *testing.T) {
	t.Parallel()

	const slackHead = `  - kind: slack
    webhook_url: "https://hooks.slack.com/services/T000/B000/xxxx"
    events: [session.failed, escalation.ci_failure]
    templates:
`
	tests := []struct {
		name       string
		entries    string
		render     string
		wantStdout string
	}{
		{
			name:       "event without cases omits the case",
			entries:    slackHead + "      session.failed: sent\n",
			render:     "session.failed",
			wantStdout: "notifications[0].templates[session.failed] slack full\nsent\n\nnotifications[0].templates[session.failed] slack bare\nsent\n\n",
		},
		{
			name:    "plain string on an event with cases renders every case",
			entries: slackHead + "      escalation.ci_failure: sent\n",
			render:  "escalation.ci_failure",
			wantStdout: "notifications[0].templates[escalation.ci_failure][exhausted] slack full\nsent\n\n" +
				"notifications[0].templates[escalation.ci_failure][exhausted] slack bare\nsent\n\n" +
				"notifications[0].templates[escalation.ci_failure][triage] slack full\nsent\n\n" +
				"notifications[0].templates[escalation.ci_failure][triage] slack bare\nsent\n\n",
		},
		{
			name:    "named case renders that case only",
			entries: slackHead + "      escalation.ci_failure: sent\n",
			render:  "escalation.ci_failure:triage",
			wantStdout: "notifications[0].templates[escalation.ci_failure][triage] slack full\nsent\n\n" +
				"notifications[0].templates[escalation.ci_failure][triage] slack bare\nsent\n\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			code, stdout, stderr := runValidateNotifications(t, tt.entries, "--render", tt.render)

			if code != 0 {
				t.Fatalf("run(validate --render %s) = %d, want 0; stderr: %s", tt.render, code, stderr)
			}
			if stdout != tt.wantStdout {
				t.Errorf("run(validate --render %s) stdout = %q, want %q", tt.render, stdout, tt.wantStdout)
			}
		})
	}
}
