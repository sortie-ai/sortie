package main

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/registry"
	"github.com/sortie-ai/sortie/internal/workflow"
)

func notificationsWorkflow(url string) []byte {
	return []byte(`---
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: mock
notifications:
  - kind: webhook
    url: "` + url + `"
    events: [budget.held]
---
Do {{ .issue.title }}.
`)
}

func slackTemplateWorkflow(template string) []byte {
	return []byte(`---
tracker:
  kind: file
  active_states:
    - To Do
  terminal_states:
    - Done
agent:
  kind: mock
notifications:
  - kind: slack
    webhook_url: "https://hooks.slack.com/services/T000/B000/xxxx"
    events: [session.failed]
    templates:
      session.failed: "` + template + `"
---
Do {{ .issue.title }}.
`)
}

func TestWorkflowValidate_RejectedReloadKeepsPreviousConfiguration(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		initial   []byte
		reloaded  []byte
		wantField string
	}{
		{
			name:      "unconstructible destination",
			initial:   notificationsWorkflow("https://example.com/hook"),
			reloaded:  notificationsWorkflow(""),
			wantField: "notifications[0]",
		},
		{
			name:      "template naming an unknown value",
			initial:   slackTemplateWorkflow("failed {{ .issue }}"),
			reloaded:  slackTemplateWorkflow("failed {{ .sesion_id }}"),
			wantField: "notifications[0].templates[session.failed]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "WORKFLOW.md")
			if err := os.WriteFile(path, tt.initial, 0o644); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}
			mgr, err := workflow.NewManager(path, slog.New(slog.DiscardHandler),
				workflow.WithValidateFunc(workflowValidate),
				workflow.WithAgentKindProbe(registry.Agents.Has),
				workflow.WithRetiredAgents(registry.RetiredAgentOf),
				workflow.WithAdvisoryFunc(workflowAdvisories))
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			before := mgr.Config().Notifications

			if err := os.WriteFile(path, tt.reloaded, 0o644); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}
			reloadErr := mgr.Reload()

			if reloadErr == nil {
				t.Fatal("Reload() error = nil, want the rejected destination or template to fail the load")
			}
			configErr, ok := errors.AsType[*config.ConfigError](mgr.LastLoadError())
			if !ok || configErr.Field != tt.wantField {
				t.Errorf("LastLoadError() = %v, want a *config.ConfigError for field %q", mgr.LastLoadError(), tt.wantField)
			}
			if after := mgr.Config().Notifications; !reflect.DeepEqual(after, before) {
				t.Errorf("Notifications after a rejected reload = %+v, want the previous %+v", after, before)
			}
		})
	}
}

func TestWorkflowValidate_StartupRejectsUnconstructibleDestination(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "WORKFLOW.md")
	if err := os.WriteFile(path, notificationsWorkflow(""), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	_, err := workflow.NewManager(path, slog.New(slog.DiscardHandler),
		workflow.WithValidateFunc(workflowValidate),
		workflow.WithAgentKindProbe(registry.Agents.Has))

	if err == nil {
		t.Fatal("NewManager() error = nil, want the unconstructible destination to fail the load")
	}
}

func TestRunOnceWithDryRun(t *testing.T) {
	t.Parallel()

	var stderr lockedBuf
	args := []string{"--once", "--dry-run", filepath.Join(t.TempDir(), "missing", "WORKFLOW.md")}

	code := run(t.Context(), args, io.Discard, &stderr)

	if want := "--once and --dry-run cannot be used together"; code != 1 || !strings.Contains(stderr.String(), want) {
		t.Errorf("run(%q) = %d, stderr %q, want 1 and stderr containing %q", args, code, stderr.String(), want)
	}
}
