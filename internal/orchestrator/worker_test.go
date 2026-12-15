package orchestrator

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/agent/procutil"
	agentusage "github.com/sortie-ai/sortie/internal/agent/usage"
	"github.com/sortie-ai/sortie/internal/commentfeed"
	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/prompt"
	"github.com/sortie-ai/sortie/internal/redact"
	"github.com/sortie-ai/sortie/internal/registry"
	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/waittest"
	"github.com/sortie-ai/sortie/internal/workspace"
)

func mustParseTemplate(t *testing.T, body string) *prompt.Template {
	t.Helper()
	tmpl, err := prompt.Parse(body, "test", 0)
	if err != nil {
		t.Fatalf("prompt.Parse(%q): %v", body, err)
	}
	return tmpl
}

func defaultWorkerConfig(workspaceRoot string) config.ServiceConfig {
	return config.ServiceConfig{
		Tracker: config.TrackerConfig{
			ActiveStates:   []string{"To Do", "In Progress"},
			TerminalStates: []string{"Done"},
		},
		Workspace: config.WorkspaceConfig{Root: workspaceRoot},
		Hooks:     config.HooksConfig{TimeoutMS: 5000},
		Agent: config.AgentConfig{
			Kind:          "mock",
			MaxTurns:      3,
			ReadTimeoutMS: 1000,
		},
	}
}

func readWorkerTestMCPServers(t *testing.T, path string) map[string]any {
	t.Helper()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", path, err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("Unmarshal(%q): %v", path, err)
	}
	servers, ok := parsed["mcpServers"].(map[string]any)
	if !ok {
		t.Fatalf("%q: mcpServers is not an object: %v", path, parsed["mcpServers"])
	}
	return servers
}

type startParamsRecorder struct {
	mockAgentAdapter

	mu     sync.Mutex
	params []domain.StartSessionParams
}

func (r *startParamsRecorder) StartSession(ctx context.Context, params domain.StartSessionParams) (domain.Session, error) {
	r.mu.Lock()
	r.params = append(r.params, params)
	r.mu.Unlock()
	return r.mockAgentAdapter.StartSession(ctx, params)
}

func (r *startParamsRecorder) recorded() []domain.StartSessionParams {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.params)
}

func workerTestIssue() domain.Issue {
	return domain.Issue{
		ID:         "issue-1",
		Identifier: "TEST-1",
		Title:      "Test issue",
		State:      "To Do",
	}
}

type mockAgentAdapter struct {
	startSessionFn func(ctx context.Context, params domain.StartSessionParams) (domain.Session, error)
	runTurnFn      func(ctx context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error)
	stopSessionFn  func(ctx context.Context, session domain.Session) error
}

var _ domain.AgentAdapter = (*mockAgentAdapter)(nil)

// mockAgentSessionMeta lets RunTurn and StopSession answer a credential
// verification session directly, bypassing a test's custom *Fn
// overrides: a verification call consuming their call-count or
// prompt-capture state would silently shift every assertion built on it.
type mockAgentSessionMeta struct {
	credentialVerification bool
}

func isMockVerificationSession(session domain.Session) bool {
	meta, ok := session.Internal.(*mockAgentSessionMeta)
	return ok && meta.credentialVerification
}

func (m *mockAgentAdapter) StartSession(ctx context.Context, params domain.StartSessionParams) (domain.Session, error) {
	if params.CredentialVerification {
		return domain.Session{ID: "sess-verify-mock", Internal: &mockAgentSessionMeta{credentialVerification: true}}, nil
	}
	if m.startSessionFn != nil {
		return m.startSessionFn(ctx, params)
	}
	return domain.Session{ID: "sess-1"}, nil
}

func (m *mockAgentAdapter) RunTurn(ctx context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
	if isMockVerificationSession(session) {
		return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
	}
	if m.runTurnFn != nil {
		return m.runTurnFn(ctx, session, params)
	}
	if params.OnEvent != nil {
		params.OnEvent(domain.AgentEvent{
			Type:      domain.EventNotification,
			Timestamp: time.Now().UTC(),
			Message:   "mock event",
		})
	}
	return domain.TurnResult{
		SessionID:  session.ID,
		ExitReason: domain.EventTurnCompleted,
	}, nil
}

func (m *mockAgentAdapter) StopSession(ctx context.Context, session domain.Session) error {
	if isMockVerificationSession(session) {
		return nil
	}
	if m.stopSessionFn != nil {
		return m.stopSessionFn(ctx, session)
	}
	return nil
}

// turnEmissionAdapter completes every turn, emitting session_started on
// the turns emits selects. beforeRunTurn and entered receive the turn number
// as RunTurn begins; release holds the turn open.
type turnEmissionAdapter struct {
	emits         func(turn int) bool
	beforeRunTurn func(turn int)
	entered       chan int
	release       chan struct{}
	turn          int
}

var _ domain.AgentAdapter = (*turnEmissionAdapter)(nil)

func (a *turnEmissionAdapter) StartSession(_ context.Context, params domain.StartSessionParams) (domain.Session, error) {
	if params.CredentialVerification {
		return domain.Session{ID: "sess-verify", Internal: &mockAgentSessionMeta{credentialVerification: true}}, nil
	}
	return domain.Session{ID: "sess-1"}, nil
}

func (a *turnEmissionAdapter) StopSession(_ context.Context, _ domain.Session) error {
	return nil
}

func (a *turnEmissionAdapter) RunTurn(ctx context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
	if isMockVerificationSession(session) {
		return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
	}
	a.turn++
	turn := a.turn
	if a.beforeRunTurn != nil {
		a.beforeRunTurn(turn)
	}
	if a.entered != nil {
		a.entered <- turn
	}
	if a.release != nil {
		select {
		case <-a.release:
		case <-ctx.Done():
			// Lets cleanup free a turn that a failed test never released.
			return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCancelled}, ctx.Err()
		}
	}
	if a.emits(turn) && params.OnEvent != nil {
		params.OnEvent(domain.AgentEvent{
			Type:      domain.EventSessionStarted,
			SessionID: session.ID,
			Timestamp: time.Now().UTC(),
		})
	}
	return domain.TurnResult{
		SessionID:  session.ID,
		ExitReason: domain.EventTurnCompleted,
	}, nil
}

func emitsSessionStartedEveryTurn(int) bool { return true }

func emitsSessionStartedFirstTurnOnly(turn int) bool { return turn == 1 }

func emitsSessionStartedNever(int) bool { return false }

type transitionIssueCall struct {
	IssueID     string
	TargetState string
}

type mockTrackerAdapter struct {
	fetchStatesFn     func(ctx context.Context, ids []string) (map[string]string, error)
	transitionIssueFn func(ctx context.Context, issueID, targetState string) error
	transitionCalls   []transitionIssueCall
	commentIssueFn    func(ctx context.Context, issueID, text string) error
	fetchIssueByIDFn  func(ctx context.Context, id string) (domain.Issue, error)
	fetchCommentsFn   func(ctx context.Context, id string) ([]domain.Comment, error)

	fetchStatesAndLabelsFn func(ctx context.Context, ids []string) (map[string]domain.IssueStateAndLabels, error)

	// commentMu guards commentCalls: several detached budget-hold-notice
	// goroutines can write it concurrently within a single tick.
	commentMu    sync.Mutex
	commentCalls []commentIssueCall

	fetchIssueByIDMu    sync.Mutex
	fetchIssueByIDCalls []string

	// fetchStatesCalls is atomic because the double is shared across the
	// worker goroutine and the test goroutine under -race.
	fetchStatesCalls atomic.Int64
}

var _ domain.TrackerAdapter = (*mockTrackerAdapter)(nil)

func (m *mockTrackerAdapter) FetchCandidateIssues(_ context.Context) ([]domain.Issue, error) {
	return nil, nil
}

func (m *mockTrackerAdapter) SetTrackerStates(func() domain.TrackerStates) {}

func (m *mockTrackerAdapter) FetchIssueByID(ctx context.Context, id string) (domain.Issue, error) {
	m.fetchIssueByIDMu.Lock()
	m.fetchIssueByIDCalls = append(m.fetchIssueByIDCalls, id)
	m.fetchIssueByIDMu.Unlock()
	if m.fetchIssueByIDFn != nil {
		return m.fetchIssueByIDFn(ctx, id)
	}
	return domain.Issue{}, nil
}

func (m *mockTrackerAdapter) FetchIssuesByStates(_ context.Context, _ []string) ([]domain.Issue, error) {
	return nil, nil
}

func (m *mockTrackerAdapter) FetchIssueStatesByIDs(ctx context.Context, ids []string) (map[string]string, error) {
	m.fetchStatesCalls.Add(1)
	if m.fetchStatesFn != nil {
		return m.fetchStatesFn(ctx, ids)
	}
	result := make(map[string]string, len(ids))
	for _, id := range ids {
		result[id] = "To Do"
	}
	return result, nil
}

func (m *mockTrackerAdapter) FetchIssueStatesAndLabelsByIDs(ctx context.Context, ids []string) (map[string]domain.IssueStateAndLabels, error) {
	if m.fetchStatesAndLabelsFn != nil {
		return m.fetchStatesAndLabelsFn(ctx, ids)
	}
	states, err := m.FetchIssueStatesByIDs(ctx, ids)
	reads := make(map[string]domain.IssueStateAndLabels, len(states))
	for id, state := range states {
		reads[id] = domain.IssueStateAndLabels{State: state}
	}
	return reads, err
}

func (m *mockTrackerAdapter) FetchIssueStatesByIdentifiers(_ context.Context, _ []string) (map[string]string, error) {
	return nil, nil
}

func (m *mockTrackerAdapter) FetchIssueComments(ctx context.Context, id string) ([]domain.Comment, error) {
	if m.fetchCommentsFn != nil {
		return m.fetchCommentsFn(ctx, id)
	}
	return []domain.Comment{}, nil
}

func (m *mockTrackerAdapter) TransitionIssue(ctx context.Context, issueID string, targetState string) error {
	m.transitionCalls = append(m.transitionCalls, transitionIssueCall{IssueID: issueID, TargetState: targetState})
	if m.transitionIssueFn != nil {
		return m.transitionIssueFn(ctx, issueID, targetState)
	}
	return nil
}

type commentIssueCall struct {
	IssueID string
	Text    string
}

func (m *mockTrackerAdapter) CommentIssue(ctx context.Context, issueID string, text string) (string, error) {
	m.commentMu.Lock()
	m.commentCalls = append(m.commentCalls, commentIssueCall{IssueID: issueID, Text: text})
	m.commentMu.Unlock()
	if m.commentIssueFn != nil {
		return commentResult(m.commentIssueFn(ctx, issueID, text))
	}
	return testCommentID, nil
}

const testCommentID = "comment-1"

func commentResult(err error) (string, error) {
	if err != nil {
		return "", err
	}
	return testCommentID, nil
}

func (m *mockTrackerAdapter) AddLabel(_ context.Context, _ string, _ string) error {
	return nil
}

func (m *mockTrackerAdapter) RemoveLabel(_ context.Context, _ string, _ string) error { return nil }

type stubAgentTool struct {
	toolName string
	desc     string
}

func (s *stubAgentTool) Name() string                 { return s.toolName }
func (s *stubAgentTool) Description() string          { return s.desc }
func (s *stubAgentTool) InputSchema() json.RawMessage { return json.RawMessage(`{}`) }
func (s *stubAgentTool) Execute(_ context.Context, _ json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

var _ domain.AgentTool = (*stubAgentTool)(nil)

type exitCapture struct {
	mu      sync.Mutex
	results []WorkerResult
	done    chan struct{}
}

func newExitCapture() *exitCapture {
	return &exitCapture{done: make(chan struct{}, 1)}
}

func (c *exitCapture) onExit(_ string, result WorkerResult) {
	c.mu.Lock()
	c.results = append(c.results, result)
	c.mu.Unlock()
	select {
	case c.done <- struct{}{}:
	default:
	}
}

func (c *exitCapture) waitResult(t *testing.T) WorkerResult {
	t.Helper()
	waittest.Receive(t, c.done, "OnExit call")
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.results) == 0 {
		t.Fatal("OnExit was never called")
	}
	return c.results[0]
}

func (c *exitCapture) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.results)
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(nopWriter{}, nil))
}

type nopWriter struct{}

func (nopWriter) Write(p []byte) (int, error) { return len(p), nil }

func writeStatusFile(t *testing.T, wsPath, status string) {
	t.Helper()
	dir := filepath.Join(wsPath, ".sortie")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll(.sortie): %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "status"), []byte(status), 0o600); err != nil {
		t.Fatalf("WriteFile(status): %v", err)
	}
}

func captureWorkspacePath() (startFn func(ctx context.Context, params domain.StartSessionParams) (domain.Session, error), path func() string) {
	var wsPath atomic.Value
	startFn = func(_ context.Context, params domain.StartSessionParams) (domain.Session, error) {
		wsPath.Store(params.WorkspacePath)
		return domain.Session{ID: "sess-1"}, nil
	}
	path = func() string {
		p, _ := wsPath.Load().(string)
		return p
	}
	return startFn, path
}

func isSelfReviewTurnPrompt(prompt string) bool {
	return strings.Contains(prompt, "## Self-Review: Iteration")
}

func isSelfReviewFixPrompt(prompt string) bool {
	return strings.Contains(prompt, "## Self-Review Fix: Iteration")
}

func TestNormalizeAttempt(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		attempt *int
		want    int
	}{
		{name: "nil returns 0", attempt: nil, want: 0},
		{name: "ptr(0) returns 0", attempt: new(0), want: 0},
		{name: "ptr(1) returns 1", attempt: new(1), want: 1},
		{name: "ptr(5) returns 5", attempt: new(5), want: 5},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := normalizeAttempt(tt.attempt)
			if got != tt.want {
				t.Errorf("normalizeAttempt(%v) = %d, want %d", tt.attempt, got, tt.want)
			}
		})
	}
}

func TestIsActiveState(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		state        string
		activeStates []string
		want         bool
	}{
		{name: "exact match", state: "To Do", activeStates: []string{"To Do", "In Progress"}, want: true},
		{name: "case-insensitive match", state: "to do", activeStates: []string{"To Do"}, want: true},
		{name: "uppercase input", state: "TO DO", activeStates: []string{"To Do"}, want: true},
		{name: "non-match", state: "Done", activeStates: []string{"To Do", "In Progress"}, want: false},
		{name: "empty active states", state: "To Do", activeStates: []string{}, want: false},
		{name: "nil active states", state: "To Do", activeStates: nil, want: false},
		{name: "empty state", state: "", activeStates: []string{"To Do"}, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := isActiveState(tt.state, tt.activeStates)
			if got != tt.want {
				t.Errorf("isActiveState(%q, %v) = %t, want %t", tt.state, tt.activeStates, got, tt.want)
			}
		})
	}
}

func TestIsTurnSuccess(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		reason domain.AgentEventType
		want   bool
	}{
		{name: "turn_completed", reason: domain.EventTurnCompleted, want: true},
		{name: "turn_failed", reason: domain.EventTurnFailed, want: false},
		{name: "turn_cancelled", reason: domain.EventTurnCancelled, want: false},
		{name: "turn_ended_with_error", reason: domain.EventTurnEndedWithError, want: false},
		{name: "turn_input_required", reason: domain.EventTurnInputRequired, want: false},
		{name: "unknown event", reason: domain.AgentEventType("unknown"), want: false},
		{name: "empty string", reason: domain.AgentEventType(""), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := isTurnSuccess(tt.reason)
			if got != tt.want {
				t.Errorf("isTurnSuccess(%q) = %t, want %t", tt.reason, got, tt.want)
			}
		})
	}
}

func TestToDomainAgentConfig(t *testing.T) {
	t.Parallel()

	timeouts := config.AgentConfig{TurnTimeoutMS: 30000, ReadTimeoutMS: 10000, StallTimeoutMS: 60000, StopGraceMS: 2000}
	withCommand := func(kind, command string, argv []string) config.ServiceConfig {
		agent := timeouts
		agent.Kind, agent.Command, agent.CommandArgv = kind, command, argv
		return config.ServiceConfig{Agent: agent}
	}
	converted := convertedConfig(t, map[string]any{
		"agent":    map[string]any{"kind": "kind-a", "command": "kind-a-cmd"},
		"dispatch": map[string]any{"rules": []any{backendRuleRaw("legacy")}},
	})

	tests := []struct {
		name        string
		cfg         config.ServiceConfig
		kind        string
		remote      bool
		wantCommand string
		wantArgv    []string
	}{
		{name: "default kind, string command", cfg: withCommand("kind-a", "kind-a --json", nil), kind: "kind-a", wantCommand: "kind-a --json"},
		{name: "default kind, string command, remote", cfg: withCommand("kind-a", "kind-a --json", nil), kind: "kind-a", remote: true, wantCommand: "kind-a --json"},
		{name: "default kind, list command", cfg: withCommand("kind-a", "", []string{"kind a", "--json"}), kind: "kind-a", wantArgv: []string{"kind a", "--json"}},
		{name: "default kind, list command, remote", cfg: withCommand("kind-a", "", []string{"kind a", "--json"}), kind: "kind-a", remote: true, wantArgv: []string{"kind a", "--json"}},
		{name: "routed kind has no command of its own", cfg: withCommand("kind-a", "kind-a --json", nil), kind: "codex"},
		{name: "routed kind has no command of its own, remote", cfg: withCommand("kind-a", "", []string{"kind-a"}), kind: "codex", remote: true},
		{name: "converted kind launches the converted command locally", cfg: converted, kind: "modern", wantCommand: "legacy-cli serve"},
		{name: "converted kind launches the converted command remotely", cfg: converted, kind: "modern", remote: true, wantCommand: "legacy-cli serve --remote"},
		{name: "default kind beside a converted kind keeps agent.command", cfg: converted, kind: "kind-a", wantCommand: "kind-a-cmd"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := toDomainAgentConfig(tt.cfg, tt.kind, tt.remote)

			if got.Kind != tt.kind {
				t.Errorf("Kind = %q, want the passed kind %q", got.Kind, tt.kind)
			}
			if got.Command != tt.wantCommand {
				t.Errorf("toDomainAgentConfig(kind %q, remote %v).Command = %q, want %q", tt.kind, tt.remote, got.Command, tt.wantCommand)
			}
			if !slices.Equal(got.CommandArgv, tt.wantArgv) {
				t.Errorf("toDomainAgentConfig(kind %q, remote %v).CommandArgv = %q, want %q", tt.kind, tt.remote, got.CommandArgv, tt.wantArgv)
			}
			cfgAgent := tt.cfg.Agent
			if got.TurnTimeoutMS != cfgAgent.TurnTimeoutMS || got.ReadTimeoutMS != cfgAgent.ReadTimeoutMS ||
				got.StallTimeoutMS != cfgAgent.StallTimeoutMS || got.StopGraceMS != cfgAgent.StopGraceMS {
				t.Errorf("timeouts = %d/%d/%d/%d, want %d/%d/%d/%d", got.TurnTimeoutMS, got.ReadTimeoutMS, got.StallTimeoutMS, got.StopGraceMS,
					cfgAgent.TurnTimeoutMS, cfgAgent.ReadTimeoutMS, cfgAgent.StallTimeoutMS, cfgAgent.StopGraceMS)
			}
		})
	}
}

func TestRunWorkerAttempt_SSHEnvNamesFunc(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)

	tests := []struct {
		name            string
		sshHost         string
		sshEnvNamesFunc SSHEnvNamesFunc
		want            []string
	}{
		{
			name:    "remote dispatch receives the resolved names",
			sshHost: "build01.internal",
			sshEnvNamesFunc: func(string) []string {
				return []string{"K1", "L"}
			},
			want: []string{"K1", "L"},
		},
		{
			name:    "local dispatch receives nil even with a func set",
			sshHost: "",
			sshEnvNamesFunc: func(string) []string {
				return []string{"K1", "L"}
			},
			want: nil,
		},
		{
			name:            "nil func leaves SSHEnvNames nil on a remote dispatch",
			sshHost:         "build01.internal",
			sshEnvNamesFunc: nil,
			want:            nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var captured []string
			var capturedSet bool
			ec := newExitCapture()

			deps := WorkerDeps{
				TrackerAdapter: &mockTrackerAdapter{},
				AgentAdapter: &mockAgentAdapter{
					startSessionFn: func(_ context.Context, params domain.StartSessionParams) (domain.Session, error) {
						captured = params.SSHEnvNames
						capturedSet = true
						return domain.Session{ID: "sess-1"}, nil
					},
				},
				ConfigFunc:             func() config.ServiceConfig { return cfg },
				PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
				OnEvent:                func(_ string, _ domain.AgentEvent) {},
				OnExit:                 ec.onExit,
				Logger:                 discardLogger(),
				SSHHost:                tt.sshHost,
				SSHEnvNamesFunc:        tt.sshEnvNamesFunc,
			}

			RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
			ec.waitResult(t)

			if !capturedSet {
				t.Fatal("StartSession was never called")
			}
			if !slices.Equal(captured, tt.want) {
				t.Errorf("StartSessionParams.SSHEnvNames = %v, want %v", captured, tt.want)
			}
		})
	}
}

func TestRunWorkerAttempt(t *testing.T) {
	t.Parallel()

	t.Run("multi_turn_success", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 3

		var eventCount atomic.Int64
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					if params.OnEvent != nil {
						params.OnEvent(domain.AgentEvent{
							Type:      domain.EventNotification,
							Timestamp: time.Now().UTC(),
							Message:   "working",
						})
					}
					eventCount.Add(1)
					return domain.TurnResult{
						SessionID:  session.ID,
						ExitReason: domain.EventTurnCompleted,
					}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "do work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		issue := workerTestIssue()
		RunWorkerAttempt(context.Background(), issue, nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}
		if result.TurnsCompleted != 3 {
			t.Errorf("TurnsCompleted = %d, want 3", result.TurnsCompleted)
		}
		if result.Error != nil {
			t.Errorf("Error = %v, want nil", result.Error)
		}
		if result.WorkspacePath == "" {
			t.Error("WorkspacePath is empty, want non-empty")
		}
		if result.SessionID != "sess-1" {
			t.Errorf("SessionID = %q, want %q", result.SessionID, "sess-1")
		}
		if got := eventCount.Load(); got < 3 {
			t.Errorf("OnEvent relay count = %d, want >= 3", got)
		}
		if ec.count() != 1 {
			t.Errorf("OnExit call count = %d, want 1", ec.count())
		}
	})

	t.Run("usage_fold_from_turn_result_only", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1

		wantUsage := domain.TokenUsage{InputTokens: 500, OutputTokens: 100, TotalTokens: 600}
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					if params.OnEvent != nil {
						params.OnEvent(domain.AgentEvent{Type: domain.EventNotification, Timestamp: time.Now().UTC()})
					}
					return domain.TurnResult{
						SessionID:  session.ID,
						ExitReason: domain.EventTurnCompleted,
						Usage:      wantUsage,
					}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "do work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.Usage != wantUsage {
			t.Errorf("WorkerResult.Usage = %+v, want %+v (folded from TurnResult.Usage alone)", result.Usage, wantUsage)
		}
	})

	t.Run("usage_fold_event_and_turn_result_not_doubled", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1

		sharedUsage := domain.TokenUsage{InputTokens: 500, OutputTokens: 100, TotalTokens: 600}
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					if params.OnEvent != nil {
						params.OnEvent(domain.AgentEvent{
							Type:      domain.EventTokenUsage,
							Timestamp: time.Now().UTC(),
							Usage:     sharedUsage,
						})
					}
					return domain.TurnResult{
						SessionID:  session.ID,
						ExitReason: domain.EventTurnCompleted,
						Usage:      sharedUsage,
					}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "do work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.Usage != sharedUsage {
			t.Errorf("WorkerResult.Usage = %+v, want %+v (single value, not doubled)", result.Usage, sharedUsage)
		}
	})

	t.Run("usage_measured_exit_before_first_turn_stays_true", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter:         &mockTrackerAdapter{},
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return nil },
			TemplateID:             "/nonexistent/template.md",
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			Metrics:                &domain.NoopMetrics{},
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		result := ec.waitResult(t)

		if !result.UsageMeasured {
			t.Error("WorkerResult.UsageMeasured = false, want true for an exit before any turn was entered")
		}
	})

	t.Run("usage_measured_drops_to_false_before_the_first_turn", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
					// No usage-bearing event and no UsageMeasured signal:
					// the mirror must stay at the false value it dropped to
					// before this call.
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnFailed}, errors.New("boom")
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "do work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		result := ec.waitResult(t)

		if result.UsageMeasured {
			t.Error("WorkerResult.UsageMeasured = true, want false after entering the first turn with no usage signal")
		}
	})

	t.Run("usage_measured_flips_true_on_a_usage_bearing_event", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					if params.OnEvent != nil {
						params.OnEvent(domain.AgentEvent{
							Type:      domain.EventTurnCompleted,
							Timestamp: time.Now().UTC(),
							Usage:     domain.TokenUsage{InputTokens: 5, OutputTokens: 5, TotalTokens: 10},
						})
					}
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnFailed}, errors.New("boom")
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "do work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		result := ec.waitResult(t)

		if !result.UsageMeasured {
			t.Error("WorkerResult.UsageMeasured = false, want true after a usage-bearing event, even on the error exit path")
		}
	})

	t.Run("usage_measured_flips_true_on_an_all_zero_token_usage_event", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					if params.OnEvent != nil {
						params.OnEvent(domain.AgentEvent{
							Type:      domain.EventTokenUsage,
							Timestamp: time.Now().UTC(),
						})
					}
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnFailed}, errors.New("boom")
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "do work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		result := ec.waitResult(t)

		if !result.UsageMeasured {
			t.Error("WorkerResult.UsageMeasured = false, want true after an all-zero token_usage event")
		}
	})

	t.Run("usage_measured_flips_true_on_turn_result_alone", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
					return domain.TurnResult{
						SessionID:     session.ID,
						ExitReason:    domain.EventTurnFailed,
						UsageMeasured: true,
					}, errors.New("boom")
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "do work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		result := ec.waitResult(t)

		if !result.UsageMeasured {
			t.Error("WorkerResult.UsageMeasured = false, want true when only TurnResult.UsageMeasured reports the run measured")
		}
	})

	t.Run("unaccounted_turns_sum_from_turn_results", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 2
		ec := newExitCapture()

		var turns, relayed atomic.Int64
		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
					// One turn unknown, the next measured, so the count is a
					// sum rather than a latch.
					if turns.Add(1) == 1 {
						return domain.TurnResult{
							SessionID:        session.ID,
							ExitReason:       domain.EventTurnCompleted,
							SpendUnaccounted: true,
						}, nil
					}
					return domain.TurnResult{
						SessionID:     session.ID,
						ExitReason:    domain.EventTurnCompleted,
						Usage:         domain.TokenUsage{InputTokens: 10, OutputTokens: 2, TotalTokens: 12},
						UsageMeasured: true,
					}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "do work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnUnaccountedTurns:     func(_ string, count int) { relayed.Store(int64(count)) },
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		result := ec.waitResult(t)

		if result.UnaccountedTurns != 1 {
			t.Errorf("WorkerResult.UnaccountedTurns = %d, want 1: one turn reported spend of an unknown amount",
				result.UnaccountedTurns)
		}
		if got := relayed.Load(); got != int64(result.UnaccountedTurns) {
			t.Errorf("last count relayed through OnUnaccountedTurns = %d, want %d (WorkerResult.UnaccountedTurns)",
				got, result.UnaccountedTurns)
		}
		if !result.UsageMeasured {
			t.Error("WorkerResult.UsageMeasured = false, want true: an unaccounted turn does not deny a measurement " +
				"another turn made")
		}
	})

	t.Run("early_exit_on_tracker_state_change", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 5

		var turnCount atomic.Int64
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{
				fetchStatesFn: func(_ context.Context, ids []string) (map[string]string, error) {
					turn := turnCount.Load()
					result := make(map[string]string, len(ids))
					for _, id := range ids {
						if turn >= 1 {
							result[id] = "Done"
						} else {
							result[id] = "To Do"
						}
					}
					return result, nil
				},
			},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					turnCount.Add(1)
					if params.OnEvent != nil {
						params.OnEvent(domain.AgentEvent{Type: domain.EventNotification, Timestamp: time.Now().UTC()})
					}
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}
		if result.TurnsCompleted != 1 {
			t.Errorf("TurnsCompleted = %d, want 1", result.TurnsCompleted)
		}
	})

	t.Run("max_turns_reached", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 2

		ec := newExitCapture()
		deps := WorkerDeps{
			TrackerAdapter:         &mockTrackerAdapter{},
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}
		if result.TurnsCompleted != 2 {
			t.Errorf("TurnsCompleted = %d, want 2", result.TurnsCompleted)
		}
	})

	t.Run("agent_failure_on_turn_2", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 5

		var turnCount atomic.Int64
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					n := turnCount.Add(1)
					if params.OnEvent != nil {
						params.OnEvent(domain.AgentEvent{Type: domain.EventNotification, Timestamp: time.Now().UTC()})
					}
					if n >= 2 {
						return domain.TurnResult{}, fmt.Errorf("agent crashed")
					}
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitError {
			t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitError)
		}
		if result.TurnsCompleted != 1 {
			t.Errorf("TurnsCompleted = %d, want 1", result.TurnsCompleted)
		}
		if result.Error == nil {
			t.Fatal("Error is nil, want non-nil")
		}
		if !strings.Contains(result.Error.Error(), "agent turn 2") {
			t.Errorf("Error = %q, want to contain %q", result.Error, "agent turn 2")
		}
	})

	t.Run("agent_turn_failure_exit_reason", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 5

		ec := newExitCapture()
		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					if params.OnEvent != nil {
						params.OnEvent(domain.AgentEvent{Type: domain.EventNotification, Timestamp: time.Now().UTC()})
					}
					return domain.TurnResult{
						SessionID:  session.ID,
						ExitReason: domain.EventTurnFailed,
					}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitError {
			t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitError)
		}
		if result.TurnsCompleted != 1 {
			t.Errorf("TurnsCompleted = %d, want 1", result.TurnsCompleted)
		}
		if result.Error == nil {
			t.Fatal("Error is nil, want non-nil")
		}
		if !strings.Contains(result.Error.Error(), "turn_failed") {
			t.Errorf("Error = %q, want to contain %q", result.Error, "turn_failed")
		}
	})

	t.Run("workspace_preparation_failure", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		badRoot := tmpDir + "/not-a-dir"
		createFileAtPath(t, badRoot)

		cfg := defaultWorkerConfig(badRoot)
		var startCalled atomic.Bool
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: func(_ context.Context, _ domain.StartSessionParams) (domain.Session, error) {
					startCalled.Store(true)
					return domain.Session{ID: "sess-1"}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitError {
			t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitError)
		}
		if result.TurnsCompleted != 0 {
			t.Errorf("TurnsCompleted = %d, want 0", result.TurnsCompleted)
		}
		if result.Error == nil {
			t.Fatal("Error is nil, want non-nil")
		}
		if !strings.Contains(result.Error.Error(), "workspace preparation") {
			t.Errorf("Error = %q, want to contain %q", result.Error, "workspace preparation")
		}
		if result.SessionID != "" {
			t.Errorf("SessionID = %q, want empty (no session started)", result.SessionID)
		}
		if startCalled.Load() {
			t.Error("StartSession was called, want no call on workspace failure")
		}
	})

	t.Run("session_start_failure", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: func(_ context.Context, _ domain.StartSessionParams) (domain.Session, error) {
					return domain.Session{}, errors.New("session launch failed")
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitError {
			t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitError)
		}
		if result.Error == nil {
			t.Fatal("Error is nil, want non-nil")
		}
		if !strings.Contains(result.Error.Error(), "agent session start") {
			t.Errorf("Error = %q, want to contain %q", result.Error, "agent session start")
		}
		if result.WorkspacePath == "" {
			t.Error("WorkspacePath is empty, want non-empty (workspace was prepared)")
		}
		if result.SessionID != "" {
			t.Errorf("SessionID = %q, want empty (StartSession failed)", result.SessionID)
		}
	})

	t.Run("context_cancellation", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 5
		cfg.Agent.ReadTimeoutMS = 2000

		ec := newExitCapture()

		var stopCtxCancelled atomic.Bool
		var stopCtxHasDeadline atomic.Bool
		stopCalled := make(chan struct{}, 1)

		ctx, cancel := context.WithCancel(context.Background())

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(runCtx context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					cancel()
					return domain.TurnResult{}, runCtx.Err()
				},
				stopSessionFn: func(sCtx context.Context, _ domain.Session) error {
					stopCtxCancelled.Store(sCtx.Err() != nil)
					_, hasDeadline := sCtx.Deadline()
					stopCtxHasDeadline.Store(hasDeadline)
					select {
					case stopCalled <- struct{}{}:
					default:
					}
					return nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(ctx, workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitCancelled {
			t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitCancelled)
		}

		waittest.Receive(t, stopCalled, "StopSession call")

		if stopCtxCancelled.Load() {
			t.Error("StopSession received cancelled context, want detached (not cancelled)")
		}
		if !stopCtxHasDeadline.Load() {
			t.Error("StopSession context has no deadline, want deadline from ReadTimeoutMS")
		}
	})

	t.Run("context_cancelled_before_session_start", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)

		ec := newExitCapture()

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		deps := WorkerDeps{
			TrackerAdapter:         &mockTrackerAdapter{},
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(ctx, workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitCancelled {
			t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitCancelled)
		}
	})

	t.Run("prompt_turn_semantics", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 2

		ec := newExitCapture()
		var capturedPrompts []string
		var mu sync.Mutex

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					mu.Lock()
					capturedPrompts = append(capturedPrompts, params.Prompt)
					mu.Unlock()
					if params.OnEvent != nil {
						params.OnEvent(domain.AgentEvent{Type: domain.EventNotification, Timestamp: time.Now().UTC()})
					}
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc: func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template {
				return mustParseTemplate(t, "turn={{ .run.turn_number }} cont={{ .run.is_continuation }}")
			},
			OnEvent: func(_ string, _ domain.AgentEvent) {},
			OnExit:  ec.onExit,
			Logger:  discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}
		if result.TurnsCompleted != 2 {
			t.Fatalf("TurnsCompleted = %d, want 2", result.TurnsCompleted)
		}

		mu.Lock()
		prompts := make([]string, len(capturedPrompts))
		copy(prompts, capturedPrompts)
		mu.Unlock()

		if len(prompts) != 2 {
			t.Fatalf("captured %d prompts, want 2", len(prompts))
		}

		if !strings.Contains(prompts[0], "turn=1") {
			t.Errorf("turn 1 prompt = %q, want to contain %q", prompts[0], "turn=1")
		}
		if !strings.Contains(prompts[0], "cont=false") {
			t.Errorf("turn 1 prompt = %q, want to contain %q", prompts[0], "cont=false")
		}

		if !strings.Contains(prompts[1], "turn=2") {
			t.Errorf("turn 2 prompt = %q, want to contain %q", prompts[1], "turn=2")
		}
		if !strings.Contains(prompts[1], "cont=true") {
			t.Errorf("turn 2 prompt = %q, want to contain %q", prompts[1], "cont=true")
		}
	})

	t.Run("tracker_state_refresh_failure", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 5

		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{
				fetchStatesFn: func(_ context.Context, _ []string) (map[string]string, error) {
					return nil, fmt.Errorf("tracker API timeout")
				},
			},
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitError {
			t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitError)
		}
		if result.Error == nil {
			t.Fatal("Error is nil, want non-nil")
		}
		if !strings.Contains(result.Error.Error(), "issue state refresh") {
			t.Errorf("Error = %q, want to contain %q", result.Error, "issue state refresh")
		}
	})

	t.Run("panic_recovery", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 5

		ec := newExitCapture()
		var stopCalled atomic.Bool

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, _ domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
					panic("unexpected agent crash")
				},
				stopSessionFn: func(_ context.Context, _ domain.Session) error {
					stopCalled.Store(true)
					return nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitError {
			t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitError)
		}
		if result.Error == nil {
			t.Fatal("Error is nil, want non-nil")
		}
		if !strings.Contains(result.Error.Error(), "worker panic") {
			t.Errorf("Error = %q, want to contain %q", result.Error, "worker panic")
		}
		if !strings.Contains(result.Error.Error(), "unexpected agent crash") {
			t.Errorf("Error = %q, want to contain panic value %q", result.Error, "unexpected agent crash")
		}
		if result.WorkspacePath == "" {
			t.Error("WorkspacePath is empty, want non-empty (workspace was prepared before panic)")
		}
		if result.SessionID != "sess-1" {
			t.Errorf("SessionID = %q, want %q (session started before panic)", result.SessionID, "sess-1")
		}
		if !stopCalled.Load() {
			t.Error("StopSession was not called during panic recovery, want teardown")
		}
		if ec.count() != 1 {
			t.Errorf("OnExit call count = %d, want 1", ec.count())
		}
	})

	t.Run("attempt_passed_through_to_result", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1

		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter:         &mockTrackerAdapter{},
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		attempt := new(3)
		RunWorkerAttempt(context.Background(), workerTestIssue(), attempt, deps)

		result := ec.waitResult(t)
		if result.Attempt == nil {
			t.Fatal("Attempt is nil, want non-nil")
		}
		if *result.Attempt != 3 {
			t.Errorf("Attempt = %d, want 3", *result.Attempt)
		}
		if result.AgentAdapter != "mock" {
			t.Errorf("AgentAdapter = %q, want %q", result.AgentAdapter, "mock")
		}
	})

	t.Run("issue_id_and_identifier_in_result", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1

		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter:         &mockTrackerAdapter{},
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		issue := workerTestIssue()
		RunWorkerAttempt(context.Background(), issue, nil, deps)

		result := ec.waitResult(t)
		if result.IssueID != issue.ID {
			t.Errorf("IssueID = %q, want %q", result.IssueID, issue.ID)
		}
		if result.Identifier != issue.Identifier {
			t.Errorf("Identifier = %q, want %q", result.Identifier, issue.Identifier)
		}
	})

	t.Run("resume_session_id_passed_through", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1

		ec := newExitCapture()
		var capturedResumeID atomic.Value

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: func(_ context.Context, params domain.StartSessionParams) (domain.Session, error) {
					capturedResumeID.Store(params.ResumeSessionID)
					return domain.Session{ID: "sess-resumed"}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			ResumeSessionID:        "prev-sess-123",
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}

		got, ok := capturedResumeID.Load().(string)
		if !ok {
			t.Fatal("StartSession was never called")
		}
		if got != "prev-sess-123" {
			t.Errorf("ResumeSessionID = %q, want %q", got, "prev-sess-123")
		}
		if result.SessionID != "sess-resumed" {
			t.Errorf("result.SessionID = %q, want %q", result.SessionID, "sess-resumed")
		}
	})

	t.Run("failed_start_keeps_resume_id_for_retry", func(t *testing.T) {
		t.Parallel()

		cfg := defaultWorkerConfig(t.TempDir())
		ec := newExitCapture()
		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: func(context.Context, domain.StartSessionParams) (domain.Session, error) {
					return domain.Session{}, &domain.AgentError{Kind: domain.ErrPortExit, Message: "connection lost"}
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			ResumeSessionID:        "prev-sess-123",
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitError {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitError)
		}
		if result.UnstartedResumeID != "prev-sess-123" {
			t.Errorf("UnstartedResumeID = %q, want %q", result.UnstartedResumeID, "prev-sess-123")
		}
	})

	t.Run("panic_after_workspace_calls_finish", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("after_run hook uses touch command")
		}
		t.Parallel()

		tmpDir := t.TempDir()
		markerPath := filepath.Join(tmpDir, "after_run_marker")

		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 5
		cfg.Hooks.AfterRun = fmt.Sprintf("touch %s", markerPath)

		ec := newExitCapture()
		var stopCalled atomic.Bool

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, _ domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
					panic("crash after session")
				},
				stopSessionFn: func(_ context.Context, _ domain.Session) error {
					stopCalled.Store(true)
					return nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitError {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitError)
		}

		if _, err := os.Stat(markerPath); err != nil {
			t.Errorf("after_run marker file not found: %v (workspace.Finish not called during panic recovery)", err)
		}
		if !stopCalled.Load() {
			t.Error("StopSession was not called during panic recovery, want teardown")
		}
	})

	for _, maxTurns := range []int{0, -5} {
		t.Run(fmt.Sprintf("max_turns_clamped_from_%d", maxTurns), func(t *testing.T) {
			t.Parallel()

			cfg := defaultWorkerConfig(t.TempDir())
			cfg.Agent.MaxTurns = maxTurns
			ec := newExitCapture()
			deps := WorkerDeps{
				TrackerAdapter:         &mockTrackerAdapter{},
				AgentAdapter:           &mockAgentAdapter{},
				ConfigFunc:             func() config.ServiceConfig { return cfg },
				PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
				OnEvent:                func(_ string, _ domain.AgentEvent) {},
				OnExit:                 ec.onExit,
				Logger:                 discardLogger(),
			}

			RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

			result := ec.waitResult(t)
			if result.ExitKind != WorkerExitNormal || result.TurnsCompleted != 1 || result.Error != nil {
				t.Errorf("RunWorkerAttempt(max_turns %d) = exit %q, turns %d, error %v, want normal exit after 1 turn", maxTurns, result.ExitKind, result.TurnsCompleted, result.Error)
			}
		})
	}

	t.Run("panic_with_turns_completed", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 5

		var turnCount atomic.Int64
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					n := turnCount.Add(1)
					if n >= 2 {
						panic("crash on turn 2")
					}
					if params.OnEvent != nil {
						params.OnEvent(domain.AgentEvent{Type: domain.EventNotification, Timestamp: time.Now().UTC()})
					}
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitError {
			t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitError)
		}
		if result.Error == nil {
			t.Fatal("Error is nil, want non-nil")
		}
		if !strings.Contains(result.Error.Error(), "worker panic") {
			t.Errorf("Error = %q, want to contain %q", result.Error, "worker panic")
		}
		if result.TurnsCompleted != 1 {
			t.Errorf("TurnsCompleted = %d, want 1 (turn 1 completed, panic on turn 2)", result.TurnsCompleted)
		}
		if result.SessionID != "sess-1" {
			t.Errorf("SessionID = %q, want %q", result.SessionID, "sess-1")
		}
	})

	t.Run("tool_advertisement_on_turn_1", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1
		cfg.Tracker.Project = "TESTPROJ"

		ec := newExitCapture()
		var capturedPrompt string
		var mu sync.Mutex

		reg := domain.NewToolRegistry()
		reg.Register(&stubAgentTool{toolName: "tracker_api", desc: "Query issues"})

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					mu.Lock()
					capturedPrompt = params.Prompt
					mu.Unlock()
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "do work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			ToolRegistry:           reg,
			AgentToolChannelFunc:   func(string) bool { return true },
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}

		mu.Lock()
		p := capturedPrompt
		mu.Unlock()

		if !strings.Contains(p, "tracker_api") {
			t.Errorf("turn 1 prompt missing tool name \"tracker_api\":\n%s", p)
		}
		if !strings.Contains(p, "Query issues") {
			t.Errorf("turn 1 prompt missing tool description:\n%s", p)
		}
		if !strings.Contains(p, "TESTPROJ") {
			t.Errorf("turn 1 prompt missing project name \"TESTPROJ\":\n%s", p)
		}
	})

	t.Run("tool_advertisement_not_on_continuation_turns", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 3
		cfg.Tracker.Project = "TESTPROJ"

		ec := newExitCapture()
		var capturedPrompts []string
		var mu sync.Mutex

		reg := domain.NewToolRegistry()
		reg.Register(&stubAgentTool{toolName: "tracker_api", desc: "Query issues"})

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					mu.Lock()
					capturedPrompts = append(capturedPrompts, params.Prompt)
					mu.Unlock()
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "turn={{ .run.turn_number }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			ToolRegistry:           reg,
			AgentToolChannelFunc:   func(string) bool { return true },
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}
		if result.TurnsCompleted != 3 {
			t.Fatalf("TurnsCompleted = %d, want 3", result.TurnsCompleted)
		}

		mu.Lock()
		prompts := make([]string, len(capturedPrompts))
		copy(prompts, capturedPrompts)
		mu.Unlock()

		if len(prompts) != 3 {
			t.Fatalf("captured %d prompts, want 3", len(prompts))
		}

		if !strings.Contains(prompts[0], "tracker_api") {
			t.Errorf("turn 1 prompt missing tool advertisement:\n%s", prompts[0])
		}

		for i := 1; i < len(prompts); i++ {
			if strings.Contains(prompts[i], "tracker_api") {
				t.Errorf("turn %d prompt should not contain tool advertisement:\n%s", i+1, prompts[i])
			}
		}
	})

	t.Run("nil_tool_registry_no_advertisement", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1

		ec := newExitCapture()
		var capturedPrompt string
		var mu sync.Mutex

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					mu.Lock()
					capturedPrompt = params.Prompt
					mu.Unlock()
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "do work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			ToolRegistry:           nil,
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}

		mu.Lock()
		p := capturedPrompt
		mu.Unlock()

		if strings.Contains(p, "Available Sortie tools") {
			t.Errorf("prompt should not contain tool advertisement with nil ToolRegistry:\n%s", p)
		}
	})

	t.Run("empty_tool_registry_no_advertisement", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1

		ec := newExitCapture()
		var capturedPrompt string
		var mu sync.Mutex

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					mu.Lock()
					capturedPrompt = params.Prompt
					mu.Unlock()
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "do work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			ToolRegistry:           domain.NewToolRegistry(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}

		mu.Lock()
		p := capturedPrompt
		mu.Unlock()

		if strings.Contains(p, "Available Sortie tools") {
			t.Errorf("prompt should not contain tool advertisement with empty ToolRegistry:\n%s", p)
		}
	})

	t.Run("SSHStrictHostKeyChecking propagated to StartSessionParams", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)

		var capturedSSHStrictHostKeyChecking string
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: func(_ context.Context, params domain.StartSessionParams) (domain.Session, error) {
					capturedSSHStrictHostKeyChecking = params.SSHStrictHostKeyChecking
					return domain.Session{ID: "sess-1"}, nil
				},
			},
			ConfigFunc:               func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc:   func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                  func(_ string, _ domain.AgentEvent) {},
			OnExit:                   ec.onExit,
			Logger:                   discardLogger(),
			SSHStrictHostKeyChecking: "yes",
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		ec.waitResult(t)

		if capturedSSHStrictHostKeyChecking != "yes" {
			t.Errorf("StartSessionParams.SSHStrictHostKeyChecking = %q, want %q", capturedSSHStrictHostKeyChecking, "yes")
		}
	})

	t.Run("nil resolver withholds advertisement and warns", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1

		ec := newExitCapture()
		var capturedPrompt string
		var mu sync.Mutex
		var logs bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

		reg := domain.NewToolRegistry()
		reg.Register(&stubAgentTool{toolName: "tracker_api", desc: "Query issues"})

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					mu.Lock()
					capturedPrompt = params.Prompt
					mu.Unlock()
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "do work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 logger,
			ToolRegistry:           reg,
			AgentToolChannelFunc:   nil,
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}

		mu.Lock()
		p := capturedPrompt
		mu.Unlock()

		if strings.Contains(p, "Available Sortie tools") {
			t.Errorf("prompt should not contain tool advertisement with nil AgentToolChannelFunc:\n%s", p)
		}

		logOutput := logs.String()
		if !strings.Contains(logOutput, "level=WARN") || !strings.Contains(logOutput, "tool channel unknown for agent kind") {
			t.Errorf("log output = %q, want a WARN log containing %q", logOutput, "tool channel unknown for agent kind")
		}
		if got := strings.Count(logOutput, "agent session id accepted"); got != 0 {
			t.Errorf("log contains %d %q records, want 0 (no replacement reported): %s", got, "agent session id accepted", logOutput)
		}
	})

	t.Run("a session without a tool channel withholds advertisement and logs info", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name             string
			resolverChannel  bool
			sessionNoChannel bool
		}{
			{"resolver reports no channel", false, false},
			{"session reports no tool channel", true, true},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()

				tmpDir := t.TempDir()
				cfg := defaultWorkerConfig(tmpDir)
				cfg.Agent.MaxTurns = 1

				ec := newExitCapture()
				var capturedPrompt string
				var mu sync.Mutex

				reg := domain.NewToolRegistry()
				reg.Register(&stubAgentTool{toolName: "tracker_api", desc: "Query issues"})

				deps := WorkerDeps{
					TrackerAdapter: &mockTrackerAdapter{},
					AgentAdapter: &mockAgentAdapter{
						startSessionFn: func(_ context.Context, _ domain.StartSessionParams) (domain.Session, error) {
							return domain.Session{ID: "sess-1", NoToolChannel: tt.sessionNoChannel}, nil
						},
						runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
							mu.Lock()
							capturedPrompt = params.Prompt
							mu.Unlock()
							return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
						},
					},
					ConfigFunc:             func() config.ServiceConfig { return cfg },
					PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "do work on {{ .issue.title }}") },
					OnEvent:                func(_ string, _ domain.AgentEvent) {},
					OnExit:                 ec.onExit,
					Logger:                 discardLogger(),
					ToolRegistry:           reg,
					AgentToolChannelFunc:   func(string) bool { return tt.resolverChannel },
				}

				RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

				result := ec.waitResult(t)
				if result.ExitKind != WorkerExitNormal {
					t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
				}

				mu.Lock()
				p := capturedPrompt
				mu.Unlock()

				if strings.Contains(p, "Available Sortie tools") {
					t.Errorf("turn 1 prompt contains the tool advertisement, want none:\n%s", p)
				}
			})
		}
	})
}

func TestRunWorkerAttempt_TurnEndPairZeroAddedDelta(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 2

	const model = "claude-sonnet-5"
	s1 := domain.TokenUsage{InputTokens: 100, OutputTokens: 20, TotalTokens: 120, CacheReadTokens: 5, CacheWriteTokens: 2}
	s2 := domain.TokenUsage{InputTokens: 250, OutputTokens: 55, TotalTokens: 305, CacheReadTokens: 12, CacheWriteTokens: 6}

	var turnNumber atomic.Int64
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				usage := s1
				if turnNumber.Add(1) == 2 {
					usage = s2
				}
				if params.OnEvent != nil {
					params.OnEvent(domain.AgentEvent{Type: domain.EventTokenUsage, Timestamp: time.Now().UTC(), Model: model, Usage: usage})
					params.OnEvent(domain.AgentEvent{Type: domain.EventTurnCompleted, Timestamp: time.Now().UTC(), Usage: usage})
				}
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted, Usage: usage, UsageMeasured: true}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "do work on {{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

	result := ec.waitResult(t)
	if result.Usage != s2 {
		t.Errorf("WorkerResult.Usage = %+v, want %+v (equal to S2)", result.Usage, s2)
	}
}

func TestRunWorkerAttempt_WorkerMirrorFoldsModelAndRequestCount(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 1

	usage := domain.TokenUsage{InputTokens: 80, OutputTokens: 20, TotalTokens: 100}
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				params.OnEvent(domain.AgentEvent{Type: domain.EventTokenUsage, Timestamp: time.Now().UTC(), Model: "m", Usage: usage})
				params.OnEvent(domain.AgentEvent{Type: domain.EventTurnCompleted, Timestamp: time.Now().UTC(), Usage: usage})
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "do work on {{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

	result := ec.waitResult(t)
	if result.ModelName != "m" {
		t.Errorf("WorkerResult.ModelName = %q, want %q", result.ModelName, "m")
	}
	if result.APIRequestCount != 1 {
		t.Errorf("WorkerResult.APIRequestCount = %d, want 1", result.APIRequestCount)
	}
	if !result.UsageMeasured {
		t.Error("WorkerResult.UsageMeasured = false, want true")
	}
	if result.Usage != usage {
		t.Errorf("WorkerResult.Usage = %+v, want %+v", result.Usage, usage)
	}

	store := &mockExitStore{}
	state := exitState(t, result.IssueID, nil)

	HandleWorkerExit(state, result, defaultExitParams(t, store))

	if len(store.sessionMetadata) != 1 {
		t.Fatalf("UpsertSessionMetadata called %d times, want 1", len(store.sessionMetadata))
	}
	if got := store.sessionMetadata[0].ModelName; got != "m" {
		t.Errorf("SessionMetadata.ModelName = %q, want %q (survives an entry that applied no event)", got, "m")
	}
}

func TestRunWorkerAttempt_SelfReviewFoldsWorkerMirror(t *testing.T) {
	t.Parallel()

	mainUsage := domain.TokenUsage{InputTokens: 80, OutputTokens: 20, TotalTokens: 100}
	reviewUsage := domain.TokenUsage{InputTokens: 100, OutputTokens: 50, TotalTokens: 150}

	type receivedEvent struct {
		issueID string
		event   domain.AgentEvent
	}

	type buildRunTurnFn func(t *testing.T, wsPath func() string, record func(domain.AgentEvent), codingTurnState, reviewTurnState *workerState) func(context.Context, domain.Session, domain.RunTurnParams) (domain.TurnResult, error)

	runVariant := func(t *testing.T, build buildRunTurnFn, maxIterations int) {
		t.Helper()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 10
		cfg.SelfReview = config.SelfReviewConfig{
			Enabled:               true,
			MaxIterations:         maxIterations,
			VerificationCommands:  []string{"echo ok"},
			VerificationTimeoutMS: 5000,
		}

		startFn, wsPath := captureWorkspacePath()
		var received []receivedEvent
		var emitted []domain.AgentEvent
		var codingTurnState, reviewTurnState workerState
		record := func(event domain.AgentEvent) {
			emitted = append(emitted, event)
		}
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: startFn,
				runTurnFn:      build(t, wsPath, record, &codingTurnState, &reviewTurnState),
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent: func(issueID string, event domain.AgentEvent) {
				received = append(received, receivedEvent{issueID: issueID, event: event})
			},
			OnExit:       ec.onExit,
			Logger:       discardLogger(),
			WorkflowPath: "/fake/WORKFLOW.md",
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		result := ec.waitResult(t)

		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}
		if result.ModelName != "r" {
			t.Errorf("WorkerResult.ModelName = %q, want %q", result.ModelName, "r")
		}
		if result.APIRequestCount != 2 {
			t.Errorf("WorkerResult.APIRequestCount = %d, want 2", result.APIRequestCount)
		}
		if result.Usage.TotalTokens != reviewUsage.TotalTokens {
			t.Errorf("WorkerResult.Usage.TotalTokens = %d, want %d", result.Usage.TotalTokens, reviewUsage.TotalTokens)
		}

		if len(received) != len(emitted)+1 {
			t.Fatalf("deps.OnEvent received %d events, want %d (the verification start notification plus one per emitted event): %+v", len(received), len(emitted)+1, received)
		}
		if received[0].event.Type != domain.EventNotification || received[0].event.Message != "verifying the agent credential" {
			t.Errorf("received[0].event = %+v, want the verification start notification", received[0].event)
		}
		for i, want := range emitted {
			got := received[i+1]
			if got.issueID != workerTestIssue().ID {
				t.Errorf("received[%d].issueID = %q, want %q", i+1, got.issueID, workerTestIssue().ID)
			}
			if !reflect.DeepEqual(got.event, want) {
				t.Errorf("received[%d].event = %+v, want %+v (equal to the emitted event across every field)", i+1, got.event, want)
			}
		}

		assertTokenUsageMatches(t, reviewTurnState, reviewUsage)
		assertNonTokenFieldsMatch(t, reviewTurnState, codingTurnState)

		state := readWorkerStateFile(t, result.WorkspacePath)
		if state.TotalTokens == nil || *state.TotalTokens != reviewUsage.TotalTokens {
			t.Errorf(".sortie/state.json total_tokens = %v, want %d", state.TotalTokens, reviewUsage.TotalTokens)
		}
		assertNonTokenFieldsMatch(t, state, codingTurnState)
	}

	t.Run("event emitted during the review turn", func(t *testing.T) {
		t.Parallel()

		build := buildRunTurnFn(func(t *testing.T, wsPath func() string, record func(domain.AgentEvent), codingTurnState, reviewTurnState *workerState) func(context.Context, domain.Session, domain.RunTurnParams) (domain.TurnResult, error) {
			var codingTurnDone bool
			return func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				switch {
				case isSelfReviewTurnPrompt(params.Prompt):
					event := domain.AgentEvent{Type: domain.EventTokenUsage, Timestamp: time.Now().UTC(), Model: "r", Usage: reviewUsage, Message: "review notes"}
					params.OnEvent(event)
					*reviewTurnState = readWorkerStateFile(t, wsPath())
					record(event)
					writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "pass", Summary: "looks good"})
				case !codingTurnDone:
					codingTurnDone = true
					event := domain.AgentEvent{Type: domain.EventTokenUsage, Timestamp: time.Now().UTC(), Model: "m", Usage: mainUsage}
					params.OnEvent(event)
					record(event)
					writeStatusFile(t, wsPath(), "needs-human-review")
					*codingTurnState = readWorkerStateFile(t, wsPath())
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted, Usage: mainUsage}, nil
				}
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			}
		})

		runVariant(t, build, 1)
	})

	t.Run("event emitted during the fix turn", func(t *testing.T) {
		t.Parallel()

		build := buildRunTurnFn(func(t *testing.T, wsPath func() string, record func(domain.AgentEvent), codingTurnState, reviewTurnState *workerState) func(context.Context, domain.Session, domain.RunTurnParams) (domain.TurnResult, error) {
			var codingTurnDone bool
			return func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				switch {
				case isSelfReviewFixPrompt(params.Prompt):
					event := domain.AgentEvent{Type: domain.EventTokenUsage, Timestamp: time.Now().UTC(), Model: "r", Usage: reviewUsage, Message: "review notes"}
					params.OnEvent(event)
					*reviewTurnState = readWorkerStateFile(t, wsPath())
					record(event)
				case isSelfReviewTurnPrompt(params.Prompt):
					writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "iterate", Summary: "needs fix"})
				case !codingTurnDone:
					codingTurnDone = true
					event := domain.AgentEvent{Type: domain.EventTokenUsage, Timestamp: time.Now().UTC(), Model: "m", Usage: mainUsage}
					params.OnEvent(event)
					record(event)
					writeStatusFile(t, wsPath(), "needs-human-review")
					*codingTurnState = readWorkerStateFile(t, wsPath())
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted, Usage: mainUsage}, nil
				}
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			}
		})

		runVariant(t, build, 2)
	})
}

func TestRunWorkerAttempt_ObservedIssueStatePropagated(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		refresh    func(call int64) string
		wantTurns  int
		wantStated string
	}{
		{name: "a stated refresh is observed", refresh: func(int64) string { return "Done" }, wantTurns: 1, wantStated: "Done"},
		{
			name:       "an empty refresh keeps the last stated state and the turn loop running",
			refresh:    func(call int64) string { return map[int64]string{1: "To Do"}[call] },
			wantTurns:  3,
			wantStated: "To Do",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := defaultWorkerConfig(t.TempDir())
			cfg.Agent.MaxTurns = 3

			var refreshes atomic.Int64
			tracker := &mockTrackerAdapter{
				fetchStatesFn: func(_ context.Context, ids []string) (map[string]string, error) {
					return map[string]string{ids[0]: tt.refresh(refreshes.Add(1))}, nil
				},
			}
			ec := newExitCapture()
			deps := WorkerDeps{
				TrackerAdapter: tracker,
				AgentAdapter: &mockAgentAdapter{
					runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
						if params.OnEvent != nil {
							params.OnEvent(domain.AgentEvent{Type: domain.EventNotification, Timestamp: time.Now().UTC()})
						}
						return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
					},
				},
				ConfigFunc:             func() config.ServiceConfig { return cfg },
				PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
				OnEvent:                func(_ string, _ domain.AgentEvent) {},
				OnExit:                 ec.onExit,
				Logger:                 discardLogger(),
			}

			RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
			result := ec.waitResult(t)

			if result.ExitKind != WorkerExitNormal {
				t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
			}
			if result.TurnsCompleted != tt.wantTurns {
				t.Errorf("TurnsCompleted = %d, want %d", result.TurnsCompleted, tt.wantTurns)
			}
			if result.ObservedIssueState != tt.wantStated {
				t.Errorf("ObservedIssueState = %q, want %q", result.ObservedIssueState, tt.wantStated)
			}
		})
	}
}

func TestRunWorkerAttempt_ObservedIssueStateEmptyWhenNoRefresh(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 2

	var fetchCalls atomic.Int32
	tracker := &mockTrackerAdapter{
		fetchStatesFn: func(_ context.Context, ids []string) (map[string]string, error) {
			fetchCalls.Add(1)
			result := make(map[string]string, len(ids))
			for _, id := range ids {
				result[id] = "To Do"
			}
			return result, nil
		},
	}
	ec := newExitCapture()
	deps := WorkerDeps{
		TrackerAdapter:         tracker,
		AgentAdapter:           &mockAgentAdapter{},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
		Posture:                PostureReview,
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if fetchCalls.Load() != 0 {
		t.Errorf("FetchIssueStatesByIDs call count = %d, want 0 (review posture drives no issue state)", fetchCalls.Load())
	}
	if result.ObservedIssueState != "" {
		t.Errorf("ObservedIssueState = %q, want empty", result.ObservedIssueState)
	}
}

// TestRunWorkerAttempt_AfterRunHookCannotReachWorkerResult pins that the
// after_run hook runs after the last per-turn refresh and teardown, so
// nothing it does can feed back into ObservedIssueState.
func TestRunWorkerAttempt_AfterRunHookCannotReachWorkerResult(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("after_run hook uses touch command")
	}
	t.Parallel()

	tmpDir := t.TempDir()
	markerPath := filepath.Join(tmpDir, "after_run_marker")

	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 2
	cfg.Hooks.AfterRun = fmt.Sprintf("touch %s", markerPath)

	ec := newExitCapture()
	deps := WorkerDeps{
		TrackerAdapter:         &mockTrackerAdapter{},
		AgentAdapter:           &mockAgentAdapter{},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.ExitKind != WorkerExitNormal {
		t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
	}
	if _, err := os.Stat(markerPath); err != nil {
		t.Errorf("after_run marker file not found: %v (workspace.Finish not called)", err)
	}
	if result.ObservedIssueState != "To Do" {
		t.Errorf("ObservedIssueState = %q, want %q (the last per-turn refresh, not a hook write)", result.ObservedIssueState, "To Do")
	}
}

// TestStopSessionDeadline pins the formula: resolved grace plus three
// drain periods, tracking agent.stop_grace_ms rather than a fixed value.
func TestStopSessionDeadline(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		stopGraceMS int
	}{
		{"AbsentDefaultsToBuiltIn", 0},
		{"SmallConfiguredValue", 1000},
		{"LargeConfiguredValue", 60000},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := config.ServiceConfig{Agent: config.AgentConfig{StopGraceMS: tt.stopGraceMS}}
			want := procutil.StopGrace(tt.stopGraceMS) + 3*procutil.DefaultDrainGrace

			if got := stopSessionDeadline(cfg); got != want {
				t.Errorf("stopSessionDeadline(cfg with StopGraceMS=%d) = %v, want %v", tt.stopGraceMS, got, want)
			}
		})
	}
}

// TestStopSessionBestEffort_DeadlineTracksConfiguredStopGrace pins that
// with agent.read_timeout_ms fixed, raising agent.stop_grace_ms raises
// the deadline handed to StopSession, so it derives from the grace.
func TestStopSessionBestEffort_DeadlineTracksConfiguredStopGrace(t *testing.T) {
	t.Parallel()

	measureDeadline := func(t *testing.T, stopGraceMS int) time.Time {
		t.Helper()
		var deadlineReceived time.Time
		adapter := &mockAgentAdapter{
			stopSessionFn: func(ctx context.Context, _ domain.Session) error {
				dl, _ := ctx.Deadline()
				deadlineReceived = dl
				return nil
			},
		}
		cfg := config.ServiceConfig{
			Agent: config.AgentConfig{ReadTimeoutMS: 5000, StopGraceMS: stopGraceMS},
		}
		stopSessionBestEffort(context.Background(), adapter, domain.Session{ID: "s1"}, cfg, discardLogger())
		return deadlineReceived
	}

	shortDeadline := measureDeadline(t, 1000)
	longDeadline := measureDeadline(t, 60000)

	if !longDeadline.After(shortDeadline) {
		t.Errorf("deadline at stop_grace_ms=60000 (%v) is not after the deadline at stop_grace_ms=1000 (%v), want the configured grace to raise it", longDeadline, shortDeadline)
	}

	cfg := config.ServiceConfig{Agent: config.AgentConfig{ReadTimeoutMS: 5000, StopGraceMS: 60000}}
	wantGrowth := stopSessionDeadline(cfg) - (procutil.StopGrace(1000) + 3*procutil.DefaultDrainGrace)
	gotGrowth := longDeadline.Sub(shortDeadline)
	if gotGrowth < wantGrowth-2*time.Second || gotGrowth > wantGrowth+2*time.Second {
		t.Errorf("deadline grew by %v between stop_grace_ms=1000 and stop_grace_ms=60000, want ~%v", gotGrowth, wantGrowth)
	}
}

func TestStopSessionBestEffort(t *testing.T) {
	t.Parallel()

	t.Run("detached_context_with_timeout", func(t *testing.T) {
		t.Parallel()

		var receivedCtxCancelled atomic.Bool
		var receivedCtxHasDeadline atomic.Bool

		adapter := &mockAgentAdapter{
			stopSessionFn: func(ctx context.Context, _ domain.Session) error {
				receivedCtxCancelled.Store(ctx.Err() != nil)
				_, hasDeadline := ctx.Deadline()
				receivedCtxHasDeadline.Store(hasDeadline)
				return nil
			},
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		cfg := config.ServiceConfig{
			Agent: config.AgentConfig{ReadTimeoutMS: 5000},
		}

		stopSessionBestEffort(ctx, adapter, domain.Session{ID: "s1"}, cfg, discardLogger())

		if receivedCtxCancelled.Load() {
			t.Error("StopSession received cancelled context, want detached (not cancelled)")
		}
		if !receivedCtxHasDeadline.Load() {
			t.Error("StopSession context has no deadline, want deadline from ReadTimeoutMS")
		}
	})

	t.Run("default_timeout_when_zero", func(t *testing.T) {
		t.Parallel()

		var deadlineReceived time.Time

		adapter := &mockAgentAdapter{
			stopSessionFn: func(ctx context.Context, _ domain.Session) error {
				dl, _ := ctx.Deadline()
				deadlineReceived = dl
				return nil
			},
		}

		cfg := config.ServiceConfig{
			Agent: config.AgentConfig{ReadTimeoutMS: 0},
		}

		before := time.Now()
		stopSessionBestEffort(context.Background(), adapter, domain.Session{ID: "s1"}, cfg, discardLogger())

		// A zero read timeout carries no fallback of its own anymore:
		// the floor, teardown's specified ceiling, subsumes it.
		floor := procutil.DefaultStopGrace + 3*procutil.DefaultDrainGrace
		wantDeadline := before.Add(floor)
		if deadlineReceived.Before(wantDeadline.Add(-2 * time.Second)) {
			t.Errorf("deadline = %v, want >= %v (teardown's specified ceiling)", deadlineReceived, wantDeadline)
		}
	})

	t.Run("deadline_at_shipping_default_meets_the_floor", func(t *testing.T) {
		t.Parallel()

		var deadlineReceived time.Time
		adapter := &mockAgentAdapter{
			stopSessionFn: func(ctx context.Context, _ domain.Session) error {
				dl, _ := ctx.Deadline()
				deadlineReceived = dl
				return nil
			},
		}

		cfg := config.ServiceConfig{
			Agent: config.AgentConfig{ReadTimeoutMS: 5000},
		}

		before := time.Now()
		stopSessionBestEffort(context.Background(), adapter, domain.Session{ID: "s1"}, cfg, discardLogger())

		floor := procutil.DefaultStopGrace + 3*procutil.DefaultDrainGrace
		wantDeadline := before.Add(floor)
		if deadlineReceived.Before(wantDeadline.Add(-2 * time.Second)) {
			t.Errorf("deadline = %v, want >= %v: agent.read_timeout_ms=5000 must not shorten the deadline below the floor", deadlineReceived, wantDeadline)
		}
	})

	t.Run("deadline_below_the_floor_still_meets_it", func(t *testing.T) {
		t.Parallel()

		var deadlineReceived time.Time
		adapter := &mockAgentAdapter{
			stopSessionFn: func(ctx context.Context, _ domain.Session) error {
				dl, _ := ctx.Deadline()
				deadlineReceived = dl
				return nil
			},
		}

		cfg := config.ServiceConfig{
			Agent: config.AgentConfig{ReadTimeoutMS: 12000},
		}

		before := time.Now()
		stopSessionBestEffort(context.Background(), adapter, domain.Session{ID: "s1"}, cfg, discardLogger())

		floor := procutil.DefaultStopGrace + 3*procutil.DefaultDrainGrace
		wantDeadline := before.Add(floor)
		if deadlineReceived.Before(wantDeadline.Add(-2 * time.Second)) {
			t.Errorf("deadline = %v, want >= %v: agent.read_timeout_ms=12000 sits below the floor and must not reach the caller", deadlineReceived, wantDeadline)
		}
	})

	t.Run("deadline_does_not_follow_read_timeout_ms", func(t *testing.T) {
		t.Parallel()

		var deadlineReceived time.Time
		adapter := &mockAgentAdapter{
			stopSessionFn: func(ctx context.Context, _ domain.Session) error {
				dl, _ := ctx.Deadline()
				deadlineReceived = dl
				return nil
			},
		}

		// agent.read_timeout_ms no longer contributes to the deadline
		// at all: stopSessionDeadline derives it from agent.stop_grace_ms
		// alone, so a read timeout well above the floor still lands on
		// the same deadline an absent one would.
		cfg := config.ServiceConfig{
			Agent: config.AgentConfig{ReadTimeoutMS: 25000},
		}

		before := time.Now()
		stopSessionBestEffort(context.Background(), adapter, domain.Session{ID: "s1"}, cfg, discardLogger())

		wantDeadline := before.Add(stopSessionDeadline(cfg))
		if deadlineReceived.Before(wantDeadline.Add(-2*time.Second)) || deadlineReceived.After(wantDeadline.Add(2*time.Second)) {
			t.Errorf("deadline = %v, want ~%v: agent.read_timeout_ms=25000 must not reach the caller", deadlineReceived, wantDeadline)
		}
	})

	t.Run("fails_without_the_floor", func(t *testing.T) {
		t.Parallel()

		var deadlineReceived time.Time
		adapter := &mockAgentAdapter{
			stopSessionFn: func(ctx context.Context, _ domain.Session) error {
				dl, _ := ctx.Deadline()
				deadlineReceived = dl
				return nil
			},
		}

		// A value far below the floor: without the floor this would
		// build a deadline a handful of milliseconds from now, not the
		// ~20s ceiling the assertion below pins.
		cfg := config.ServiceConfig{
			Agent: config.AgentConfig{ReadTimeoutMS: 1},
		}

		before := time.Now()
		stopSessionBestEffort(context.Background(), adapter, domain.Session{ID: "s1"}, cfg, discardLogger())

		floor := procutil.DefaultStopGrace + 3*procutil.DefaultDrainGrace
		wantDeadline := before.Add(floor)
		if deadlineReceived.Before(wantDeadline.Add(-2 * time.Second)) {
			t.Errorf("deadline = %v, want >= %v", deadlineReceived, wantDeadline)
		}
	})

	t.Run("error_is_swallowed", func(t *testing.T) {
		t.Parallel()

		adapter := &mockAgentAdapter{
			stopSessionFn: func(_ context.Context, _ domain.Session) error {
				return errors.New("stop failed")
			},
		}

		cfg := config.ServiceConfig{
			Agent: config.AgentConfig{ReadTimeoutMS: 1000},
		}

		stopSessionBestEffort(context.Background(), adapter, domain.Session{ID: "s1"}, cfg, discardLogger())
	})
}

// TestStopSessionBestEffort_FloorStopsAFalseFailedStop pins that the
// floor stops the orchestrator reporting a failed stop for an adapter
// whose stop returns only after its own grace elapses. The stub stands
// in for that family to avoid spending the grace in wall clock and a
// layering-forbidden import.
func TestStopSessionBestEffort_FloorStopsAFalseFailedStop(t *testing.T) {
	t.Parallel()

	// Strictly between the 5000ms the unfloored path built at the
	// shipping default and the floor (20s at defaults), so neither arm
	// below is decided by scheduling noise around the threshold.
	threshold := procutil.DefaultStopGrace + procutil.DefaultDrainGrace

	newGraceBoundStub := func() *mockAgentAdapter {
		return &mockAgentAdapter{
			stopSessionFn: func(ctx context.Context, _ domain.Session) error {
				deadline, ok := ctx.Deadline()
				if !ok {
					return nil
				}
				if time.Until(deadline) < threshold {
					return context.DeadlineExceeded
				}
				return nil
			},
		}
	}

	t.Run("floored_deadline_reports_no_failed_stop", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&buf, nil))
		cfg := config.ServiceConfig{Agent: config.AgentConfig{ReadTimeoutMS: 5000}}

		stopSessionBestEffort(context.Background(), newGraceBoundStub(), domain.Session{ID: "s1"}, cfg, logger)

		if strings.Contains(buf.String(), "stop session failed") {
			t.Errorf("stopSessionBestEffort() logged a failed stop at the shipping default, want none: %s", buf.String())
		}
	})

	t.Run("unfloored_deadline_would_report_a_failed_stop", func(t *testing.T) {
		t.Parallel()

		// Reproduces the deadline stopSessionBestEffort built before the
		// floor existed: derived straight from ReadTimeoutMS, with
		// nothing raising it. Driving the same stub and the same
		// logging shape stopSessionBestEffort uses against that
		// deadline shows the floor is what the first subtest's silence
		// depends on.
		var buf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&buf, nil))

		unflooredCtx, cancel := context.WithTimeout(context.Background(), 5000*time.Millisecond)
		defer cancel()
		if err := newGraceBoundStub().StopSession(unflooredCtx, domain.Session{ID: "s1"}); err != nil {
			logger.Warn("stop session failed", slog.Any("error", err))
		}

		if !strings.Contains(buf.String(), "stop session failed") {
			t.Errorf("stub did not report a failed stop against the unfloored 5000ms deadline, want one: %s", buf.String())
		}
	})
}

func TestStopSessionBestEffort_LogMessage(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))

	adapter := &mockAgentAdapter{
		stopSessionFn: func(_ context.Context, _ domain.Session) error {
			return errors.New("connection refused")
		},
	}

	cfg := config.ServiceConfig{
		Agent: config.AgentConfig{ReadTimeoutMS: 1000},
	}

	stopSessionBestEffort(context.Background(), adapter, domain.Session{ID: "s1"}, cfg, logger)

	output := buf.String()
	if !strings.Contains(output, "stop session failed") {
		t.Errorf("want log message %q, got: %s", "stop session failed", output)
	}
	if strings.Contains(output, "StopSession") {
		t.Errorf("log message contains uppercase StopSession, want lowercase: %s", output)
	}
	if !strings.Contains(output, "connection refused") {
		t.Errorf("log output missing error attribute, got: %s", output)
	}
}

func TestExitKindAtEnding(t *testing.T) {
	t.Parallel()

	ceilingCtx, cancelCeiling := context.WithCancelCause(context.Background())
	cancelCeiling(errCeilingStop)

	tests := []struct {
		name              string
		ctx               context.Context
		cancelledAtEnding bool
		want              WorkerExitKind
	}{
		{name: "cancelledAtEnding true always returns cancelled regardless of context", ctx: ceilingCtx, cancelledAtEnding: true, want: WorkerExitCancelled},
		{name: "cancelledAtEnding false, live context", ctx: context.Background(), want: WorkerExitError},
		{name: "cancelledAtEnding false, ceiling cause does not retroactively cancel a run that already ended", ctx: ceilingCtx, want: WorkerExitError},
		{name: "cancelledAtEnding false, other cancellation cause", ctx: func() context.Context { c, cancel := context.WithCancel(context.Background()); cancel(); return c }(), want: WorkerExitCancelled},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := exitKindAtEnding(tt.ctx, tt.cancelledAtEnding); got != tt.want {
				t.Errorf("exitKindAtEnding(_, %v) = %q, want %q", tt.cancelledAtEnding, got, tt.want)
			}
		})
	}
}

func createFileAtPath(t *testing.T, path string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("creating file at %s: %v", path, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("closing file at %s: %v", path, err)
	}
}

func TestRunWorkerAttempt_DispatchTransition(t *testing.T) {
	t.Parallel()

	t.Run("CalledWhenConfigured", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Tracker.InProgressState = "In Progress"

		spy := &spyMetrics{}
		var fetched []string
		var reads []domain.IssueStateAndLabels
		tracker := &mockTrackerAdapter{fetchStatesAndLabelsFn: func(_ context.Context, ids []string) (map[string]domain.IssueStateAndLabels, error) {
			fetched = append(fetched, ids...)
			return map[string]domain.IssueStateAndLabels{ids[0]: {Labels: []string{"ai:in-progress"}}}, nil
		}}
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter:         tracker,
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			OnIssueRead:            func(_ string, read domain.IssueStateAndLabels, _ time.Time) { reads = append(reads, read) },
			Logger:                 discardLogger(),
			Metrics:                spy,
		}

		issue := workerTestIssue()
		RunWorkerAttempt(context.Background(), issue, nil, deps)

		ec.waitResult(t)

		if len(tracker.transitionCalls) != 1 {
			t.Fatalf("TransitionIssue call count = %d, want 1", len(tracker.transitionCalls))
		}
		if got := tracker.transitionCalls[0].IssueID; got != issue.ID {
			t.Errorf("TransitionIssue IssueID = %q, want %q", got, issue.ID)
		}
		if got := tracker.transitionCalls[0].TargetState; got != "In Progress" {
			t.Errorf("TransitionIssue TargetState = %q, want %q", got, "In Progress")
		}

		if !slices.Equal(fetched, []string{issue.ID}) || len(reads) != 1 || !slices.Equal(reads[0].Labels, []string{"ai:in-progress"}) {
			t.Errorf("FetchIssueStatesAndLabelsByIDs ids, OnIssueRead reads = %v, %v, want [%q] and one read with the fake's labels", fetched, reads, issue.ID)
		}

		spy.mu.Lock()
		transitions := append([]string(nil), spy.dispatchTransitions...)
		spy.mu.Unlock()

		if len(transitions) != 1 || transitions[0] != outcomeSuccess {
			t.Errorf("dispatchTransitions = %v, want [%q]", transitions, outcomeSuccess)
		}
	})

	t.Run("WorkerProceedsOnFailure", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Tracker.InProgressState = "In Progress"

		spy := &spyMetrics{}
		tracker := &mockTrackerAdapter{
			fetchStatesAndLabelsFn: func(context.Context, []string) (map[string]domain.IssueStateAndLabels, error) {
				t.Error("FetchIssueStatesAndLabelsByIDs called after a failed transition, want none")
				return nil, nil
			},
			transitionIssueFn: func(_ context.Context, _, _ string) error {
				return errors.New("tracker forbidden")
			},
		}
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter:         tracker,
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			OnIssueRead:            func(string, domain.IssueStateAndLabels, time.Time) {},
			Logger:                 discardLogger(),
			Metrics:                spy,
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)

		if result.WorkspacePath == "" {
			t.Error("WorkspacePath is empty, want non-empty (worker proceeded past transition failure)")
		}

		if len(tracker.transitionCalls) != 1 {
			t.Fatalf("TransitionIssue call count = %d, want 1", len(tracker.transitionCalls))
		}

		spy.mu.Lock()
		transitions := append([]string(nil), spy.dispatchTransitions...)
		spy.mu.Unlock()

		if len(transitions) != 1 || transitions[0] != outcomeError {
			t.Errorf("dispatchTransitions = %v, want [%q]", transitions, outcomeError)
		}
	})

	t.Run("SkippedWhenAbsent", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)

		spy := &spyMetrics{}
		tracker := &mockTrackerAdapter{}
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter:         tracker,
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			Metrics:                spy,
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		ec.waitResult(t)

		if len(tracker.transitionCalls) != 0 {
			t.Errorf("TransitionIssue call count = %d, want 0", len(tracker.transitionCalls))
		}

		spy.mu.Lock()
		transitions := append([]string(nil), spy.dispatchTransitions...)
		spy.mu.Unlock()

		if len(transitions) != 0 {
			t.Errorf("dispatchTransitions = %v, want empty", transitions)
		}
	})

	t.Run("DynamicReload", func(t *testing.T) {
		t.Parallel()

		states := []string{"State A", "State B"}
		var callIdx atomic.Int64

		makeConfig := func(tmpDir string) func() config.ServiceConfig {
			return func() config.ServiceConfig {
				idx := int(callIdx.Add(1)) - 1
				if idx >= len(states) {
					idx = len(states) - 1
				}
				cfg := defaultWorkerConfig(tmpDir)
				cfg.Tracker.InProgressState = states[idx]
				cfg.Tracker.ActiveStates = append(cfg.Tracker.ActiveStates, states[idx])
				return cfg
			}
		}

		tmpDir1 := t.TempDir()
		tracker1 := &mockTrackerAdapter{}
		ec1 := newExitCapture()
		deps1 := WorkerDeps{
			TrackerAdapter:         tracker1,
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             makeConfig(tmpDir1),
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec1.onExit,
			Logger:                 discardLogger(),
			Metrics:                &spyMetrics{},
		}
		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps1)
		ec1.waitResult(t)

		tmpDir2 := t.TempDir()
		tracker2 := &mockTrackerAdapter{}
		ec2 := newExitCapture()
		deps2 := WorkerDeps{
			TrackerAdapter:         tracker2,
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             makeConfig(tmpDir2),
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec2.onExit,
			Logger:                 discardLogger(),
			Metrics:                &spyMetrics{},
		}
		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps2)
		ec2.waitResult(t)

		if len(tracker1.transitionCalls) != 1 {
			t.Fatalf("attempt 1: TransitionIssue call count = %d, want 1", len(tracker1.transitionCalls))
		}
		if got := tracker1.transitionCalls[0].TargetState; got != "State A" {
			t.Errorf("attempt 1: TargetState = %q, want %q", got, "State A")
		}

		if len(tracker2.transitionCalls) != 1 {
			t.Fatalf("attempt 2: TransitionIssue call count = %d, want 1", len(tracker2.transitionCalls))
		}
		if got := tracker2.transitionCalls[0].TargetState; got != "State B" {
			t.Errorf("attempt 2: TargetState = %q, want %q", got, "State B")
		}
	})

	t.Run("SkippedWhenAlreadyInTargetState", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Tracker.InProgressState = "In Progress"

		spy := &spyMetrics{}
		tracker := &mockTrackerAdapter{}
		ec := newExitCapture()

		issue := workerTestIssue()
		issue.State = "In Progress"

		deps := WorkerDeps{
			TrackerAdapter:         tracker,
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			Metrics:                spy,
		}

		RunWorkerAttempt(context.Background(), issue, nil, deps)
		ec.waitResult(t)

		if len(tracker.transitionCalls) != 0 {
			t.Errorf("TransitionIssue call count = %d, want 0 (issue already in target state)", len(tracker.transitionCalls))
		}

		spy.mu.Lock()
		transitions := append([]string(nil), spy.dispatchTransitions...)
		spy.mu.Unlock()

		if len(transitions) != 1 || transitions[0] != outcomeSkipped {
			t.Errorf("dispatchTransitions = %v, want [%q]", transitions, outcomeSkipped)
		}
	})

	t.Run("SkippedWhenAlreadyInTargetStateCaseInsensitive", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Tracker.InProgressState = "In Progress"

		spy := &spyMetrics{}
		tracker := &mockTrackerAdapter{}
		ec := newExitCapture()

		issue := workerTestIssue()
		issue.State = "in progress"

		deps := WorkerDeps{
			TrackerAdapter:         tracker,
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			Metrics:                spy,
		}

		RunWorkerAttempt(context.Background(), issue, nil, deps)
		ec.waitResult(t)

		if len(tracker.transitionCalls) != 0 {
			t.Errorf("TransitionIssue call count = %d, want 0 (case-insensitive match)", len(tracker.transitionCalls))
		}

		spy.mu.Lock()
		transitions := append([]string(nil), spy.dispatchTransitions...)
		spy.mu.Unlock()

		if len(transitions) != 1 || transitions[0] != outcomeSkipped {
			t.Errorf("dispatchTransitions = %v, want [%q]", transitions, outcomeSkipped)
		}
	})

	t.Run("NotSkippedWhenStatesDiffer", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Tracker.InProgressState = "In Progress"

		spy := &spyMetrics{}
		tracker := &mockTrackerAdapter{}
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter:         tracker,
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			Metrics:                spy,
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		ec.waitResult(t)

		if len(tracker.transitionCalls) != 1 {
			t.Errorf("TransitionIssue call count = %d, want 1 (states differ)", len(tracker.transitionCalls))
		}

		spy.mu.Lock()
		transitions := append([]string(nil), spy.dispatchTransitions...)
		spy.mu.Unlock()

		if len(transitions) != 1 || transitions[0] != outcomeSuccess {
			t.Errorf("dispatchTransitions = %v, want [%q]", transitions, outcomeSuccess)
		}
	})

	t.Run("SkippedOnRetryWhenAlreadyInTargetState", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Tracker.InProgressState = "In Progress"

		spy := &spyMetrics{}
		tracker := &mockTrackerAdapter{}
		ec := newExitCapture()

		issue := workerTestIssue()
		issue.State = "In Progress"

		deps := WorkerDeps{
			TrackerAdapter:         tracker,
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			Metrics:                spy,
		}

		RunWorkerAttempt(context.Background(), issue, new(2), deps)
		ec.waitResult(t)

		if len(tracker.transitionCalls) != 0 {
			t.Errorf("TransitionIssue call count = %d, want 0 (retry: already in target state)", len(tracker.transitionCalls))
		}

		spy.mu.Lock()
		transitions := append([]string(nil), spy.dispatchTransitions...)
		spy.mu.Unlock()

		if len(transitions) != 1 || transitions[0] != outcomeSkipped {
			t.Errorf("dispatchTransitions = %v, want [%q]", transitions, outcomeSkipped)
		}
	})
}

func TestRunWorkerAttempt_HandoffEvidenceBaselineBoundary(t *testing.T) {
	t.Run("full preparation captures after pre-run hook", func(t *testing.T) {
		root := t.TempDir()
		cfg := defaultWorkerConfig(root)
		cfg.Agent.MaxTurns = 1
		cfg.Tracker.HandoffEvidence = config.HandoffEvidenceObserved
		cfg.Hooks.AfterCreate = "git init && git config commit.gpgsign false && git config user.email test@example.com && git config user.name Test && git commit --allow-empty -m initial"
		cfg.Hooks.BeforeRun = "echo prepared > hook-output.txt"
		ec := newExitCapture()

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, WorkerDeps{
			TrackerAdapter:         &mockTrackerAdapter{},
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		})
		result := ec.waitResult(t)

		if result.HandoffEvidenceBaseline == nil {
			t.Fatalf("HandoffEvidenceBaseline is nil; capture error: %v", result.HandoffEvidenceBaselineError)
		}
		change, err := workspace.CompareHandoffEvidenceBaseline(context.Background(), result.WorkspacePath, *result.HandoffEvidenceBaseline)
		if err != nil {
			t.Fatalf("CompareHandoffEvidenceBaseline: %v", err)
		}
		if change.CommitMoved || change.WorktreeChanged {
			t.Errorf("pre-run hook output counted as agent work: %+v", change)
		}
	})

	t.Run("agent start runs after baseline capture", func(t *testing.T) {
		root := t.TempDir()
		cfg := defaultWorkerConfig(root)
		cfg.Agent.MaxTurns = 1
		cfg.Tracker.HandoffEvidence = config.HandoffEvidenceObserved
		cfg.Hooks.AfterCreate = "git init && git config commit.gpgsign false && git config user.email test@example.com && git config user.name Test && git commit --allow-empty -m initial"
		cfg.Hooks.BeforeRun = "echo prepared > hook-output.txt"
		ec := newExitCapture()

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: func(_ context.Context, params domain.StartSessionParams) (domain.Session, error) {
					if err := os.WriteFile(filepath.Join(params.WorkspacePath, "hook-output.txt"), []byte("changed by agent start\n"), 0o600); err != nil {
						t.Fatalf("update hook output: %v", err)
					}
					return domain.Session{ID: "sess-1"}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		})
		result := ec.waitResult(t)

		if result.HandoffEvidenceBaseline == nil {
			t.Fatalf("HandoffEvidenceBaseline is nil; capture error: %v", result.HandoffEvidenceBaselineError)
		}
		change, err := workspace.CompareHandoffEvidenceBaseline(context.Background(), result.WorkspacePath, *result.HandoffEvidenceBaseline)
		if err != nil {
			t.Fatalf("CompareHandoffEvidenceBaseline: %v", err)
		}
		if !change.WorktreeChanged {
			t.Errorf("change = %+v, want StartSession mutation after baseline", change)
		}
	})

	t.Run("ensure-only path reaches the same boundary", func(t *testing.T) {
		root := t.TempDir()
		issue := workerTestIssue()
		ensured, err := workspace.Ensure(root, issue.Identifier)
		if err != nil {
			t.Fatalf("workspace.Ensure: %v", err)
		}
		initGitRepo(t, ensured.Path)
		cfg := defaultWorkerConfig(root)
		cfg.Agent.MaxTurns = 1
		cfg.Tracker.HandoffEvidence = config.HandoffEvidenceObserved
		ec := newExitCapture()

		RunWorkerAttempt(context.Background(), issue, nil, WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: func(_ context.Context, params domain.StartSessionParams) (domain.Session, error) {
					if err := os.WriteFile(filepath.Join(params.WorkspacePath, "review-output.txt"), []byte("work\n"), 0o600); err != nil {
						t.Fatalf("write review output: %v", err)
					}
					return domain.Session{ID: "sess-1"}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			Posture:                PostureReview,
		})
		result := ec.waitResult(t)

		if result.HandoffEvidenceBaseline == nil {
			t.Fatalf("HandoffEvidenceBaseline is nil; capture error: %v", result.HandoffEvidenceBaselineError)
		}
		change, err := workspace.CompareHandoffEvidenceBaseline(context.Background(), result.WorkspacePath, *result.HandoffEvidenceBaseline)
		if err != nil {
			t.Fatalf("CompareHandoffEvidenceBaseline: %v", err)
		}
		if !change.WorktreeChanged {
			t.Errorf("change = %+v, want Ensure-path StartSession mutation", change)
		}
	})
}

func TestRunWorkerAttempt_HandoffEvidencePolicyIsFrozen(t *testing.T) {
	root := t.TempDir()
	cfg := defaultWorkerConfig(root)
	cfg.Agent.MaxTurns = 1
	cfg.Tracker.HandoffEvidence = config.HandoffEvidenceObserved
	cfg.Hooks.AfterCreate = "git init && git config commit.gpgsign false && git config user.email test@example.com && git config user.name Test && git commit --allow-empty -m initial"
	ec := newExitCapture()

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: func(_ context.Context, _ domain.StartSessionParams) (domain.Session, error) {
				cfg.Tracker.HandoffEvidence = config.HandoffEvidenceOff
				return domain.Session{ID: "sess-1"}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	})
	result := ec.waitResult(t)

	if got := result.HandoffEvidencePolicy; got != config.HandoffEvidenceObserved {
		t.Errorf("HandoffEvidencePolicy = %q, want frozen %q", got, config.HandoffEvidenceObserved)
	}
	if result.HandoffEvidenceBaseline == nil {
		t.Fatalf("HandoffEvidenceBaseline is nil; capture error: %v", result.HandoffEvidenceBaselineError)
	}
}

func TestRunWorkerAttempt_HandoffEvidenceOffSkipsCapture(t *testing.T) {
	for _, tt := range []struct {
		name           string
		policy         config.HandoffEvidencePolicy
		wantCaptureErr bool
	}{
		{name: "observed attempts capture", policy: config.HandoffEvidenceObserved, wantCaptureErr: true},
		{name: "off skips capture", policy: config.HandoffEvidenceOff, wantCaptureErr: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := defaultWorkerConfig(t.TempDir())
			cfg.Agent.MaxTurns = 1
			cfg.Tracker.HandoffEvidence = tt.policy
			ec := newExitCapture()

			RunWorkerAttempt(context.Background(), workerTestIssue(), nil, WorkerDeps{
				TrackerAdapter:         &mockTrackerAdapter{},
				AgentAdapter:           &mockAgentAdapter{},
				ConfigFunc:             func() config.ServiceConfig { return cfg },
				PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
				OnEvent:                func(_ string, _ domain.AgentEvent) {},
				OnExit:                 ec.onExit,
				Logger:                 discardLogger(),
			})
			result := ec.waitResult(t)

			if result.HandoffEvidenceBaseline != nil {
				t.Errorf("HandoffEvidenceBaseline = %+v, want nil for non-Git workspace", result.HandoffEvidenceBaseline)
			}
			if got := result.HandoffEvidenceBaselineError != nil; got != tt.wantCaptureErr {
				t.Errorf("capture error present = %v, want %v (error: %v)", got, tt.wantCaptureErr, result.HandoffEvidenceBaselineError)
			}
		})
	}
}

func TestRunWorkerAttempt_AfterRunCommitPushCountsAsHandoffWork(t *testing.T) {
	root := t.TempDir()
	remote := filepath.Join(t.TempDir(), "remote.git")
	runGit(t, filepath.Dir(remote), "init", "--bare", remote)
	issue := workerTestIssue()
	ensured, err := workspace.Ensure(root, issue.Identifier)
	if err != nil {
		t.Fatalf("workspace.Ensure: %v", err)
	}
	initGitRepo(t, ensured.Path)
	runGit(t, ensured.Path, "branch", "-M", "main")
	runGit(t, ensured.Path, "remote", "add", "origin", remote)
	runGit(t, ensured.Path, "push", "-u", "origin", "main")

	cfg := defaultWorkerConfig(root)
	cfg.Agent.MaxTurns = 1
	cfg.Tracker.HandoffEvidence = config.HandoffEvidenceObserved
	cfg.Hooks.AfterRun = "git add agent-output.txt && git commit -m after-run && git push origin HEAD"
	ec := newExitCapture()
	var agentWorkspace string

	RunWorkerAttempt(context.Background(), issue, nil, WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: func(_ context.Context, params domain.StartSessionParams) (domain.Session, error) {
				agentWorkspace = params.WorkspacePath
				return domain.Session{ID: "sess-1"}, nil
			},
			runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				if err := os.WriteFile(filepath.Join(agentWorkspace, "agent-output.txt"), []byte("work\n"), 0o600); err != nil {
					t.Fatalf("write agent output: %v", err)
				}
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	})
	result := ec.waitResult(t)

	if result.HandoffEvidenceBaseline == nil {
		t.Fatalf("HandoffEvidenceBaseline is nil; capture error: %v", result.HandoffEvidenceBaselineError)
	}
	if got := strings.TrimSpace(handoffEvidenceGitOutput(t, result.WorkspacePath, "status", "--porcelain")); got != "" {
		t.Fatalf("workspace is dirty after after_run commit/push: %q", got)
	}
	change, err := workspace.CompareHandoffEvidenceBaseline(context.Background(), result.WorkspacePath, *result.HandoffEvidenceBaseline)
	if err != nil {
		t.Fatalf("CompareHandoffEvidenceBaseline: %v", err)
	}
	if !change.CommitMoved {
		t.Fatalf("change = %+v, want commit movement from after_run", change)
	}

	store := &mockExitStore{}
	tracker := &mockTrackerAdapter{}
	state := exitStateWithIssue(t, result.IssueID, "To Do")
	params := handoffEvidenceExitParams(t, store, tracker, &spyMetrics{})
	params.ActiveStates = []string{"To Do"}
	HandleWorkerExit(state, result, params)
	if len(tracker.transitionCalls) != 1 {
		t.Fatalf("TransitionIssue called %d times, want 1 for clean after_run commit", len(tracker.transitionCalls))
	}
}

func handoffEvidenceGitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return string(output)
}

func TestRunWorkerAttempt_MCPConfig(t *testing.T) {
	t.Parallel()

	t.Run("skipped_when_workflow_path_empty", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1

		var capturedMCPConfigPath atomic.Value
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: func(_ context.Context, params domain.StartSessionParams) (domain.Session, error) {
					capturedMCPConfigPath.Store(params.MCPConfigPath)
					return domain.Session{ID: "sess-1"}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			WorkflowPath:           "",
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		result := ec.waitResult(t)

		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}

		got, _ := capturedMCPConfigPath.Load().(string)
		if got != "" {
			t.Errorf("StartSessionParams.MCPConfigPath = %q, want empty (workflow path not set)", got)
		}

		sortieDir := filepath.Join(result.WorkspacePath, ".sortie")
		if _, err := os.Stat(sortieDir); !os.IsNotExist(err) {
			t.Errorf(".sortie dir %q exists, want absent when MCP config skipped", sortieDir)
		}
	})

	t.Run("mcp_config_path_populated_in_start_session_params", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1

		var capturedMCPConfigPath atomic.Value
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: func(_ context.Context, params domain.StartSessionParams) (domain.Session, error) {
					capturedMCPConfigPath.Store(params.MCPConfigPath)
					return domain.Session{ID: "sess-1"}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			WorkflowPath:           "/fake/WORKFLOW.md",
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		result := ec.waitResult(t)

		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}

		got, _ := capturedMCPConfigPath.Load().(string)
		if got == "" {
			t.Fatal("StartSessionParams.MCPConfigPath is empty, want non-empty")
		}
		if !strings.HasSuffix(got, filepath.Join(".sortie", "mcp.json")) {
			t.Errorf("MCPConfigPath = %q, want suffix %q", got, filepath.Join(".sortie", "mcp.json"))
		}

		if _, err := os.Stat(got); err != nil {
			t.Errorf("mcp.json not found at %q: %v", got, err)
		}

		gitignorePath := filepath.Join(filepath.Dir(got), ".gitignore")
		giData, err := os.ReadFile(gitignorePath)
		if err != nil {
			t.Fatalf(".sortie/.gitignore not found: %v", err)
		}
		if string(giData) != "*\n" {
			t.Errorf(".sortie/.gitignore = %q, want %q", string(giData), "*\n")
		}
	})

	t.Run("generate_fails_fatal_to_attempt", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1

		operatorPath := filepath.Join(tmpDir, "op-mcp.json")
		collision := map[string]any{
			"mcpServers": map[string]any{
				"sortie-tools": map[string]any{"type": "stdio", "command": "/other"},
			},
		}
		collisionData, _ := json.Marshal(collision)
		if err := os.WriteFile(operatorPath, collisionData, 0o600); err != nil {
			t.Fatalf("WriteFile operator config: %v", err)
		}

		cfg.SetExtensionSection("mock", map[string]any{"mcp_config": operatorPath})

		var startCalled atomic.Bool
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: func(_ context.Context, _ domain.StartSessionParams) (domain.Session, error) {
					startCalled.Store(true)
					return domain.Session{ID: "sess-1"}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			AgentSettings:          config.ResolveAgentSettings(cfg, config.SettingsSelection{Kind: "mock"}, ""),
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			WorkflowPath:           "/fake/WORKFLOW.md",
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		result := ec.waitResult(t)

		if result.ExitKind != WorkerExitError {
			t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitError)
		}
		if result.Error == nil {
			t.Fatal("Error is nil, want non-nil")
		}
		if !strings.Contains(result.Error.Error(), "mcp config generation") {
			t.Errorf("Error = %q, want to contain %q", result.Error, "mcp config generation")
		}
		if result.WorkspacePath == "" {
			t.Error("WorkspacePath is empty, want non-empty (workspace was prepared before Phase 1.5)")
		}
		if startCalled.Load() {
			t.Error("StartSession was called, want no call after mcp config generation failure")
		}
	})

	t.Run("operator_config_merged_from_extensions", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1

		operatorPath := filepath.Join(tmpDir, "op-mcp.json")
		opConfig := map[string]any{
			"mcpServers": map[string]any{
				"my-custom-tool": map[string]any{"type": "stdio", "command": "/usr/bin/my-tool"},
			},
		}
		opData, _ := json.Marshal(opConfig)
		if err := os.WriteFile(operatorPath, opData, 0o600); err != nil {
			t.Fatalf("WriteFile operator config: %v", err)
		}

		cfg.SetExtensionSection("mock", map[string]any{"mcp_config": operatorPath})

		var capturedMCPConfigPath atomic.Value
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: func(_ context.Context, params domain.StartSessionParams) (domain.Session, error) {
					capturedMCPConfigPath.Store(params.MCPConfigPath)
					return domain.Session{ID: "sess-1"}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			AgentSettings:          config.ResolveAgentSettings(cfg, config.SettingsSelection{Kind: "mock"}, ""),
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			WorkflowPath:           "/fake/WORKFLOW.md",
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		result := ec.waitResult(t)

		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}

		mcpPath, _ := capturedMCPConfigPath.Load().(string)
		if mcpPath == "" {
			t.Fatal("MCPConfigPath is empty")
		}

		rawData, err := os.ReadFile(mcpPath)
		if err != nil {
			t.Fatalf("ReadFile(%q): %v", mcpPath, err)
		}
		var merged map[string]any
		if err := json.Unmarshal(rawData, &merged); err != nil {
			t.Fatalf("Unmarshal mcp.json: %v", err)
		}
		servers, ok := merged["mcpServers"].(map[string]any)
		if !ok {
			t.Fatalf("mcpServers is not an object: %v", merged["mcpServers"])
		}
		if _, ok := servers["sortie-tools"]; !ok {
			t.Error("sortie-tools missing from merged config")
		}
		if _, ok := servers["my-custom-tool"]; !ok {
			t.Error("my-custom-tool missing from merged config (operator entry was not preserved)")
		}
	})

	t.Run("routed_kind_selects_its_own_operator_block", func(t *testing.T) {
		t.Parallel()

		workflowDir := t.TempDir()
		workspaceTmpDir := t.TempDir()
		cfg := defaultWorkerConfig(workspaceTmpDir)
		cfg.Agent.MaxTurns = 1
		cfg.Agent.Kind = "claude-code"

		defaultPath := filepath.Join(workflowDir, "default-mcp.json")
		defaultData, err := json.Marshal(map[string]any{
			"mcpServers": map[string]any{
				"default-marker": map[string]any{"type": "stdio", "command": "/bin/default"},
			},
		})
		if err != nil {
			t.Fatalf("Marshal default operator config: %v", err)
		}
		if err := os.WriteFile(defaultPath, defaultData, 0o600); err != nil {
			t.Fatalf("WriteFile default operator config: %v", err)
		}

		routedPath := filepath.Join(workflowDir, "routed-mcp.json")
		routedData, err := json.Marshal(map[string]any{
			"mcpServers": map[string]any{
				"routed-marker": map[string]any{"type": "stdio", "command": "/bin/routed"},
			},
		})
		if err != nil {
			t.Fatalf("Marshal routed operator config: %v", err)
		}
		if err := os.WriteFile(routedPath, routedData, 0o600); err != nil {
			t.Fatalf("WriteFile routed operator config: %v", err)
		}

		cfg.SetExtensionSection("claude-code", map[string]any{"mcp_config": defaultPath})
		cfg.SetExtensionSection("codex", map[string]any{"mcp_config": routedPath})

		var capturedMCPConfigPath atomic.Value
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: func(_ context.Context, params domain.StartSessionParams) (domain.Session, error) {
					capturedMCPConfigPath.Store(params.MCPConfigPath)
					return domain.Session{ID: "sess-1"}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			AgentSettings:          config.ResolveAgentSettings(cfg, config.SettingsSelection{Kind: "codex"}, workflowDir),
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			WorkflowPath:           filepath.Join(workflowDir, "WORKFLOW.md"),
			// AgentKind is the dispatch-frozen kind, distinct from the
			// workflow default set on cfg.Agent.Kind above.
			AgentKind: "codex",
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		result := ec.waitResult(t)

		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}

		mcpPath, _ := capturedMCPConfigPath.Load().(string)
		if mcpPath == "" {
			t.Fatal("MCPConfigPath is empty")
		}

		rawData, err := os.ReadFile(mcpPath)
		if err != nil {
			t.Fatalf("ReadFile(%q): %v", mcpPath, err)
		}
		var merged map[string]any
		if err := json.Unmarshal(rawData, &merged); err != nil {
			t.Fatalf("Unmarshal mcp.json: %v", err)
		}
		servers, ok := merged["mcpServers"].(map[string]any)
		if !ok {
			t.Fatalf("mcpServers is not an object: %v", merged["mcpServers"])
		}
		if _, ok := servers["routed-marker"]; !ok {
			t.Error("routed-marker missing from mcpServers, want present (routed kind's own block)")
		}
		if _, ok := servers["default-marker"]; ok {
			t.Error("default-marker present in mcpServers, want absent (default kind's block must not leak into a routed session)")
		}

		sortieTools, ok := servers["sortie-tools"].(map[string]any)
		if !ok {
			t.Fatalf("sortie-tools is not an object: %v", servers["sortie-tools"])
		}
		env, ok := sortieTools["env"].(map[string]any)
		if !ok {
			t.Fatalf("sortie-tools.env is not an object: %v", sortieTools["env"])
		}
		if got, want := env["SORTIE_SESSION_AGENT_KIND"], "codex"; got != want {
			t.Errorf("SORTIE_SESSION_AGENT_KIND = %v, want %q", got, want)
		}
	})

	t.Run("agent_settings_reach_both_sessions_and_the_mcp_config", func(t *testing.T) {
		t.Parallel()

		workflowDir := t.TempDir()
		cfg := defaultWorkerConfig(t.TempDir())
		cfg.Agent.MaxTurns = 1

		suppliedPath := filepath.Join(workflowDir, "supplied-mcp.json")
		configPath := filepath.Join(workflowDir, "config-mcp.json")
		for path, marker := range map[string]string{suppliedPath: "supplied-marker", configPath: "config-marker"} {
			body := `{"mcpServers": {"` + marker + `": {"type": "stdio", "command": "/bin/x"}}}`
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatalf("WriteFile %s: %v", path, err)
			}
		}
		cfg.SetExtensionSection("mock", map[string]any{"model": "from-config-func", "mcp_config": configPath})

		settings := config.AgentSettings{
			Kind:          "mock",
			Passthrough:   map[string]any{"model": "from-attempt-settings"},
			MCPConfigPath: suppliedPath,
		}
		adapter := &startParamsRecorder{}
		ec := newExitCapture()
		deps := WorkerDeps{
			TrackerAdapter:         &mockTrackerAdapter{},
			AgentAdapter:           adapter,
			AgentSettings:          settings,
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			WorkflowPath:           filepath.Join(workflowDir, "WORKFLOW.md"),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		result := ec.waitResult(t)

		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}
		var verification, working int
		for _, params := range adapter.recorded() {
			if got := params.Settings["model"]; got != "from-attempt-settings" {
				t.Errorf("StartSession(CredentialVerification=%v).Settings[model] = %v, want %q", params.CredentialVerification, got, "from-attempt-settings")
			}
			if params.CredentialVerification {
				verification++
				continue
			}
			working++
			servers := readWorkerTestMCPServers(t, params.MCPConfigPath)
			_, hasSupplied := servers["supplied-marker"]
			_, hasConfig := servers["config-marker"]
			if !hasSupplied || hasConfig {
				t.Errorf("generated config has supplied-marker, config-marker = %v, %v, want true, false: the operator path of AgentSettings.MCPConfigPath, never re-resolved from ConfigFunc", hasSupplied, hasConfig)
			}
		}
		if verification != 1 || working != 1 {
			t.Errorf("StartSession calls = %d verification, %d working, want 1 of each", verification, working)
		}
	})

	// Env forwarding: deps.DBPath must appear as SORTIE_DB_PATH in the
	// generated config's env block.
	t.Run("dbpath_forwarded_to_mcp_config_env", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1

		const testDBPath = "/var/sortie/test.sqlite"

		var capturedMCPConfigPath atomic.Value
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: func(_ context.Context, params domain.StartSessionParams) (domain.Session, error) {
					capturedMCPConfigPath.Store(params.MCPConfigPath)
					return domain.Session{ID: "sess-1"}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			WorkflowPath:           "/fake/WORKFLOW.md",
			DBPath:                 testDBPath,
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		result := ec.waitResult(t)

		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}

		mcpPath, _ := capturedMCPConfigPath.Load().(string)
		rawData, err := os.ReadFile(mcpPath)
		if err != nil {
			t.Fatalf("ReadFile(%q): %v", mcpPath, err)
		}
		var mcpCfg map[string]any
		if err := json.Unmarshal(rawData, &mcpCfg); err != nil {
			t.Fatalf("Unmarshal mcp.json: %v", err)
		}
		servers, _ := mcpCfg["mcpServers"].(map[string]any)
		sortieEntry, _ := servers["sortie-tools"].(map[string]any)
		env, _ := sortieEntry["env"].(map[string]any)

		if got := env["SORTIE_DB_PATH"]; got != testDBPath {
			t.Errorf("env[SORTIE_DB_PATH] = %q, want %q", got, testDBPath)
		}
	})
}

func readWorkerStateFile(t *testing.T, wsPath string) workerState {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(wsPath, ".sortie", "state.json"))
	if err != nil {
		t.Fatalf("ReadFile(.sortie/state.json): %v", err)
	}
	var s workerState
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatalf("Unmarshal state.json %q: %v", data, err)
	}
	return s
}

// assertMeasuredZero requires TokensMeasured true beside five non-nil
// pointers to zero, the shape for a session that has spent nothing.
func assertMeasuredZero(t *testing.T, s workerState) {
	t.Helper()
	if !s.TokensMeasured {
		t.Fatal("TokensMeasured = false, want true")
	}
	for name, p := range map[string]*int64{
		"InputTokens": s.InputTokens, "OutputTokens": s.OutputTokens,
		"TotalTokens": s.TotalTokens, "CacheReadTokens": s.CacheReadTokens,
		"CacheWriteTokens": s.CacheWriteTokens,
	} {
		if p == nil {
			t.Errorf("%s = nil, want a non-nil pointer to 0", name)
			continue
		}
		if *p != 0 {
			t.Errorf("%s = %d, want 0", name, *p)
		}
	}
}

// assertUnmeasuredNull requires TokensMeasured false beside five nil
// pointers, the shape for a session with no measurement yet.
func assertUnmeasuredNull(t *testing.T, s workerState) {
	t.Helper()
	if s.TokensMeasured {
		t.Fatal("TokensMeasured = true, want false")
	}
	if s.InputTokens != nil || s.OutputTokens != nil || s.TotalTokens != nil ||
		s.CacheReadTokens != nil || s.CacheWriteTokens != nil {
		t.Errorf("token pointers = (%v, %v, %v, %v, %v), want all nil",
			s.InputTokens, s.OutputTokens, s.TotalTokens, s.CacheReadTokens, s.CacheWriteTokens)
	}
}

func assertTokenUsageMatches(t *testing.T, got workerState, want domain.TokenUsage) {
	t.Helper()
	if !got.TokensMeasured {
		t.Error("TokensMeasured = false, want true")
	}
	checks := map[string]struct {
		got  *int64
		want int64
	}{
		"InputTokens": {got.InputTokens, want.InputTokens}, "OutputTokens": {got.OutputTokens, want.OutputTokens},
		"TotalTokens": {got.TotalTokens, want.TotalTokens}, "CacheReadTokens": {got.CacheReadTokens, want.CacheReadTokens},
		"CacheWriteTokens": {got.CacheWriteTokens, want.CacheWriteTokens},
	}
	for name, c := range checks {
		if c.got == nil {
			t.Errorf("%s = nil, want %d", name, c.want)
			continue
		}
		if *c.got != c.want {
			t.Errorf("%s = %d, want %d", name, *c.got, c.want)
		}
	}
}

func assertNonTokenFieldsMatch(t *testing.T, got, want workerState) {
	t.Helper()
	if got.TurnNumber != want.TurnNumber {
		t.Errorf("TurnNumber = %d, want %d", got.TurnNumber, want.TurnNumber)
	}
	if got.MaxTurns != want.MaxTurns {
		t.Errorf("MaxTurns = %d, want %d", got.MaxTurns, want.MaxTurns)
	}
	if (got.Attempt == nil) != (want.Attempt == nil) || (got.Attempt != nil && *got.Attempt != *want.Attempt) {
		t.Errorf("Attempt = %v, want %v", got.Attempt, want.Attempt)
	}
	if got.StartedAt != want.StartedAt {
		t.Errorf("StartedAt = %q, want %q", got.StartedAt, want.StartedAt)
	}
}

func TestRunWorkerAttempt_StateFileTokenGate(t *testing.T) {
	t.Parallel()

	t.Run("turn-start write on turn one publishes the unmeasured verdict", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1

		startFn, wsPath := captureWorkspacePath()
		var captured workerState
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: startFn,
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					captured = readWorkerStateFile(t, wsPath())
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			WorkflowPath:           "/fake/WORKFLOW.md",
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}
		if captured.TurnNumber != 1 {
			t.Errorf("TurnNumber = %d, want 1 (the turn-start write for turn 1 follows the session-start write)", captured.TurnNumber)
		}
		assertUnmeasuredNull(t, captured)
	})

	t.Run("turn-start write on turn two reflects a run that reported nothing on turn one", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 2

		startFn, wsPath := captureWorkspacePath()
		var captured workerState
		var turnNumber atomic.Int64
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: startFn,
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					if turnNumber.Add(1) == 2 {
						captured = readWorkerStateFile(t, wsPath())
					}
					// Neither turn reports any usage: no event carries
					// it, and the TurnResult declares no measurement.
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted, UsageMeasured: false}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			WorkflowPath:           "/fake/WORKFLOW.md",
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}
		if captured.TurnNumber != 2 {
			t.Errorf("TurnNumber = %d, want 2", captured.TurnNumber)
		}
		assertUnmeasuredNull(t, captured)
	})

	t.Run("an all-zero token_usage event reaches the state file as a measured zero", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1

		startFn, wsPath := captureWorkspacePath()
		var captured workerState
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: startFn,
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					// A runtime that measured the turn and found it cost
					// nothing. The verdict changes; no figure does.
					params.OnEvent(domain.AgentEvent{
						Type:      domain.EventTokenUsage,
						Timestamp: time.Now().UTC(),
					})
					captured = readWorkerStateFile(t, wsPath())
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			WorkflowPath:           "/fake/WORKFLOW.md",
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}
		assertMeasuredZero(t, captured)
	})

	t.Run("on-event write carries the folded usage the moment it arrives", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1

		startFn, wsPath := captureWorkspacePath()
		var captured workerState
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: startFn,
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					params.OnEvent(domain.AgentEvent{
						Type:      domain.EventTokenUsage,
						Timestamp: time.Now().UTC(),
						Usage:     domain.TokenUsage{InputTokens: 120, OutputTokens: 30, TotalTokens: 150, CacheReadTokens: 10, CacheWriteTokens: 4},
					})
					captured = readWorkerStateFile(t, wsPath())
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			WorkflowPath:           "/fake/WORKFLOW.md",
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}
		if !captured.TokensMeasured {
			t.Fatal("TokensMeasured = false, want true after an event carrying usage")
		}
		checks := map[string]struct {
			got  *int64
			want int64
		}{
			"InputTokens": {captured.InputTokens, 120}, "OutputTokens": {captured.OutputTokens, 30},
			"TotalTokens": {captured.TotalTokens, 150}, "CacheReadTokens": {captured.CacheReadTokens, 10},
			"CacheWriteTokens": {captured.CacheWriteTokens, 4},
		}
		for name, c := range checks {
			if c.got == nil {
				t.Errorf("%s = nil, want %d", name, c.want)
				continue
			}
			if *c.got != c.want {
				t.Errorf("%s = %d, want %d", name, *c.got, c.want)
			}
		}
	})
}

func readDispatchRecord(t *testing.T, wsPath string) workspace.DispatchIdentity {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(wsPath, ".sortie", "dispatch.json"))
	if err != nil {
		t.Fatalf("ReadFile(.sortie/dispatch.json): %v", err)
	}
	var rec workspace.DispatchIdentity
	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatalf("Unmarshal dispatch.json %q: %v", data, err)
	}
	return rec
}

func dispatchRecordExists(wsPath string) bool {
	_, err := os.Stat(filepath.Join(wsPath, ".sortie", "dispatch.json"))
	return err == nil
}

func TestRunWorkerAttempt_DispatchIdentityRecordPoints(t *testing.T) {
	t.Parallel()

	t.Run("coding turns: session-start and relayed-event records, and survival of mid-turn removal", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 2

		startFn, wsPath := captureWorkspacePath()
		var turn int
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: startFn,
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					turn++
					if turn == 2 {
						rec := readDispatchRecord(t, wsPath())
						want := workspace.DispatchIdentity{DispatchID: "D1", SessionID: "X1"}
						if rec != want {
							t.Errorf("record at second RunTurn = %+v, want %+v (rewritten at turn start after mid-turn removal)", rec, want)
						}
						return domain.TurnResult{ExitReason: domain.EventTurnCompleted}, nil
					}

					rec := readDispatchRecord(t, wsPath())
					want := workspace.DispatchIdentity{DispatchID: "D1", SessionID: session.ID}
					if rec != want {
						t.Errorf("record at first RunTurn = %+v, want %+v", rec, want)
					}

					params.OnEvent(domain.AgentEvent{Type: domain.EventSessionStarted, SessionID: "X1", Timestamp: time.Now().UTC()})
					rec = readDispatchRecord(t, wsPath())
					want = workspace.DispatchIdentity{DispatchID: "D1", SessionID: "X1"}
					if rec != want {
						t.Errorf("record after session_started(X1) returns = %+v, want %+v", rec, want)
					}

					params.OnEvent(domain.AgentEvent{Type: domain.EventSessionStarted, SessionID: "", Timestamp: time.Now().UTC()})
					rec = readDispatchRecord(t, wsPath())
					if rec != want {
						t.Errorf("record after an empty-SessionID session_started = %+v, want unchanged %+v", rec, want)
					}

					if err := os.Remove(filepath.Join(wsPath(), ".sortie", "dispatch.json")); err != nil {
						t.Fatalf("Remove(dispatch.json): %v", err)
					}
					if dispatchRecordExists(wsPath()) {
						t.Fatal("dispatch.json still exists immediately after Remove")
					}

					return domain.TurnResult{ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			WorkflowPath:           "/fake/WORKFLOW.md",
			DispatchID:             "D1",
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}
		if turn != 2 {
			t.Fatalf("RunTurn called %d times, want 2", turn)
		}
	})

	t.Run("self-review turn: the turn-start record is rewritten before the turn runs, and updated before OnEvent returns", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 10
		cfg.SelfReview = config.SelfReviewConfig{
			Enabled:               true,
			MaxIterations:         1,
			VerificationCommands:  []string{"echo ok"},
			VerificationTimeoutMS: 5000,
		}

		startFn, wsPath := captureWorkspacePath()
		var codingDone bool
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: startFn,
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					switch {
					case isSelfReviewTurnPrompt(params.Prompt):
						rec := readDispatchRecord(t, wsPath())
						want := workspace.DispatchIdentity{DispatchID: "D1", SessionID: session.ID}
						if rec != want {
							t.Errorf("record at self-review turn start = %+v, want %+v (rewritten before the turn runs)", rec, want)
						}

						params.OnEvent(domain.AgentEvent{Type: domain.EventSessionStarted, SessionID: "R1", Timestamp: time.Now().UTC()})
						rec = readDispatchRecord(t, wsPath())
						want = workspace.DispatchIdentity{DispatchID: "D1", SessionID: "R1"}
						if rec != want {
							t.Errorf("record after self-review session_started(R1) returns = %+v, want %+v", rec, want)
						}

						writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "pass", Summary: "looks good"})
						return domain.TurnResult{ExitReason: domain.EventTurnCompleted}, nil
					case !codingDone:
						codingDone = true
						writeStatusFile(t, wsPath(), "needs-human-review")
						return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
					}
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			WorkflowPath:           "/fake/WORKFLOW.md",
			DispatchID:             "D1",
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}
	})

	t.Run("no record when workflow path is empty", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1
		startFn, wsPath := captureWorkspacePath()
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter:         &mockTrackerAdapter{},
			AgentAdapter:           &mockAgentAdapter{startSessionFn: startFn},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			WorkflowPath:           "",
			DispatchID:             "D1",
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}
		if dispatchRecordExists(wsPath()) {
			t.Error("dispatch.json exists, want none when WorkflowPath is empty")
		}
	})

	t.Run("no record when dispatch id is empty", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1
		startFn, wsPath := captureWorkspacePath()
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter:         &mockTrackerAdapter{},
			AgentAdapter:           &mockAgentAdapter{startSessionFn: startFn},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			WorkflowPath:           "/fake/WORKFLOW.md",
			DispatchID:             "",
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}
		if dispatchRecordExists(wsPath()) {
			t.Error("dispatch.json exists, want none when DispatchID is empty")
		}
	})
}

func TestRunWorkerAttempt_RelayedReplacementReachesWorkerResult(t *testing.T) {
	t.Parallel()

	cfg := defaultWorkerConfig(t.TempDir())
	cfg.Agent.MaxTurns = 1
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: func(context.Context, domain.StartSessionParams) (domain.Session, error) {
				return domain.Session{ID: "S0"}, nil
			},
			runTurnFn: func(_ context.Context, _ domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				params.OnEvent(domain.AgentEvent{Type: domain.EventSessionStarted, SessionID: "S1", Timestamp: time.Now().UTC()})
				return domain.TurnResult{ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.SessionID != "S1" {
		t.Errorf("WorkerResult.SessionID = %q, want %q", result.SessionID, "S1")
	}
}

func TestRunWorkerAttempt_TurnResultReplacementRecordedAndSurvives(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 1

	startFn, wsPath := captureWorkspacePath()
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	var recordDuringRefresh workspace.DispatchIdentity
	tracker := &mockTrackerAdapter{
		fetchStatesFn: func(_ context.Context, ids []string) (map[string]string, error) {
			recordDuringRefresh = readDispatchRecord(t, wsPath())
			result := make(map[string]string, len(ids))
			for _, id := range ids {
				result[id] = "To Do"
			}
			return result, nil
		},
	}

	ec := newExitCapture()
	deps := WorkerDeps{
		TrackerAdapter: tracker,
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, _ domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
				return domain.TurnResult{SessionID: "S2", ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 logger,
		WorkflowPath:           "/fake/WORKFLOW.md",
		DispatchID:             "D1",
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.ExitKind != WorkerExitNormal {
		t.Fatalf("ExitKind = %q, want %q (error: %v)", result.ExitKind, WorkerExitNormal, result.Error)
	}
	if recordDuringRefresh.SessionID != "S2" {
		t.Errorf("dispatch identity record read during issue state refresh = %+v, want SessionID %q", recordDuringRefresh, "S2")
	}
	if result.SessionID != "S2" {
		t.Errorf("WorkerResult.SessionID = %q, want %q", result.SessionID, "S2")
	}

	output := logs.String()
	if got := strings.Count(output, "agent session id accepted"); got != 1 {
		t.Fatalf("log contains %d %q records, want exactly 1: %s", got, "agent session id accepted", output)
	}
	if !strings.Contains(output, "previous_session_id=sess-1") || !strings.Contains(output, "accepted_session_id=S2") {
		t.Errorf("log record missing expected attributes, got: %s", output)
	}
}

func TestRunWorkerAttempt_ReplacementSurvivesEveryExitKind(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		maxTurns       int
		buildRunTurnFn func(cancel context.CancelFunc) func(context.Context, domain.Session, domain.RunTurnParams) (domain.TurnResult, error)
		wantExitKind   WorkerExitKind
	}{
		{
			name:     "normal exit",
			maxTurns: 1,
			buildRunTurnFn: func(_ context.CancelFunc) func(context.Context, domain.Session, domain.RunTurnParams) (domain.TurnResult, error) {
				return func(_ context.Context, _ domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					params.OnEvent(domain.AgentEvent{Type: domain.EventSessionStarted, SessionID: "S1", Timestamp: time.Now().UTC()})
					return domain.TurnResult{ExitReason: domain.EventTurnCompleted}, nil
				}
			},
			wantExitKind: WorkerExitNormal,
		},
		{
			name:     "turn error",
			maxTurns: 1,
			buildRunTurnFn: func(_ context.CancelFunc) func(context.Context, domain.Session, domain.RunTurnParams) (domain.TurnResult, error) {
				return func(_ context.Context, _ domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					params.OnEvent(domain.AgentEvent{Type: domain.EventSessionStarted, SessionID: "S1", Timestamp: time.Now().UTC()})
					return domain.TurnResult{}, errors.New("turn failed")
				}
			},
			wantExitKind: WorkerExitError,
		},
		{
			name:     "context cancellation",
			maxTurns: 2,
			buildRunTurnFn: func(cancel context.CancelFunc) func(context.Context, domain.Session, domain.RunTurnParams) (domain.TurnResult, error) {
				return func(_ context.Context, _ domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					params.OnEvent(domain.AgentEvent{Type: domain.EventSessionStarted, SessionID: "S1", Timestamp: time.Now().UTC()})
					cancel()
					return domain.TurnResult{ExitReason: domain.EventTurnCompleted}, nil
				}
			},
			wantExitKind: WorkerExitCancelled,
		},
		{
			name:     "panic",
			maxTurns: 1,
			buildRunTurnFn: func(_ context.CancelFunc) func(context.Context, domain.Session, domain.RunTurnParams) (domain.TurnResult, error) {
				return func(_ context.Context, _ domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					params.OnEvent(domain.AgentEvent{Type: domain.EventSessionStarted, SessionID: "S1", Timestamp: time.Now().UTC()})
					panic("crash after replacement")
				}
			},
			wantExitKind: WorkerExitError,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := defaultWorkerConfig(t.TempDir())
			cfg.Agent.MaxTurns = tt.maxTurns
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			ec := newExitCapture()
			deps := WorkerDeps{
				TrackerAdapter: &mockTrackerAdapter{},
				AgentAdapter: &mockAgentAdapter{
					startSessionFn: func(context.Context, domain.StartSessionParams) (domain.Session, error) {
						return domain.Session{ID: "S0"}, nil
					},
					runTurnFn: tt.buildRunTurnFn(cancel),
				},
				ConfigFunc:             func() config.ServiceConfig { return cfg },
				PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
				OnEvent:                func(_ string, _ domain.AgentEvent) {},
				OnExit:                 ec.onExit,
				Logger:                 discardLogger(),
			}

			RunWorkerAttempt(ctx, workerTestIssue(), nil, deps)
			result := ec.waitResult(t)

			if result.ExitKind != tt.wantExitKind {
				t.Fatalf("ExitKind = %q, want %q (error: %v)", result.ExitKind, tt.wantExitKind, result.Error)
			}
			if result.SessionID != "S1" {
				t.Errorf("WorkerResult.SessionID = %q, want %q", result.SessionID, "S1")
			}
		})
	}
}

func leaveHiddenByInterruptedRun(t *testing.T, dir, initRepo string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("MkdirAll(%q): %v", dir, err)
	}
	cmd := exec.Command("sh", "-c", initRepo)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("init repo in %s: %v\n%s", dir, err, out)
	}
	err := workspace.ReconcileHiddenPaths(context.Background(), workspace.HiddenPathsParams{
		Path:      dir,
		Patterns:  []string{"AGENTS.md"},
		TimeoutMS: 30_000,
		Logger:    discardLogger(),
	})
	if err != nil {
		t.Fatalf("ReconcileHiddenPaths(%q) = %v, want nil", dir, err)
	}
}

func TestRunWorkerAttempt_HiddenPaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hooks use sh")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	t.Parallel()

	const initRepo = "git init -q -b main . && echo agents > AGENTS.md && git add AGENTS.md && " +
		"git -c user.name=t -c user.email=t@example.com -c commit.gpgsign=false commit -q -m init"

	tests := []struct {
		name         string
		posture      DispatchPosture
		withRepo     bool
		turn         string
		wantExitKind WorkerExitKind
		wantStarted  bool
		interrupted  bool
	}{
		{name: "workspace left hidden by an interrupted run", withRepo: true, interrupted: true, wantExitKind: WorkerExitNormal, wantStarted: true},
		{name: "successful session", withRepo: true, wantExitKind: WorkerExitNormal, wantStarted: true},
		{name: "failed session", withRepo: true, turn: "fail", wantExitKind: WorkerExitError, wantStarted: true},
		{name: "cancelled session", withRepo: true, turn: "cancel", wantExitKind: WorkerExitCancelled, wantStarted: true},
		{name: "panicking session", withRepo: true, turn: "panic", wantExitKind: WorkerExitError, wantStarted: true},
		{name: "workspace without git never launches the agent", wantExitKind: WorkerExitError},
		{name: "read-only scratch without git launches the agent", posture: PostureReview, wantExitKind: WorkerExitNormal, wantStarted: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tmpDir := t.TempDir()
			afterRunMarker := filepath.Join(tmpDir, "after_run_marker")
			cfg := defaultWorkerConfig(filepath.Join(tmpDir, "workspaces"))
			cfg.Agent.MaxTurns = 2
			cfg.Hooks.AfterRun = "echo ran > " + afterRunMarker
			if tt.withRepo {
				cfg.Hooks.AfterCreate = initRepo
				cfg.Hooks.AfterRun = fmt.Sprintf("if [ -e AGENTS.md ]; then echo present; else echo absent; fi > %s", afterRunMarker)
			}
			if tt.interrupted {
				cfg.Hooks.BeforeRun = "test -f AGENTS.md"
				leaveHiddenByInterruptedRun(t, filepath.Join(cfg.Workspace.Root, "TEST-1"), initRepo)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			var starts atomic.Int32
			var agentsVisibleAtStart atomic.Bool
			ec := newExitCapture()
			deps := WorkerDeps{
				TrackerAdapter: &mockTrackerAdapter{},
				AgentAdapter: &mockAgentAdapter{
					startSessionFn: func(_ context.Context, params domain.StartSessionParams) (domain.Session, error) {
						starts.Add(1)
						_, err := os.Stat(filepath.Join(params.WorkspacePath, "AGENTS.md"))
						agentsVisibleAtStart.Store(err == nil)
						return domain.Session{ID: "sess-1"}, nil
					},
					runTurnFn: func(context.Context, domain.Session, domain.RunTurnParams) (domain.TurnResult, error) {
						switch tt.turn {
						case "fail":
							return domain.TurnResult{}, errors.New("turn failed")
						case "cancel":
							cancel()
						case "panic":
							panic("crash during turn")
						}
						return domain.TurnResult{ExitReason: domain.EventTurnCompleted}, nil
					},
				},
				ConfigFunc:             func() config.ServiceConfig { return cfg },
				PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
				AgentSettings:          config.AgentSettings{HiddenPaths: []string{"AGENTS.md"}},
				OnEvent:                func(_ string, _ domain.AgentEvent) {},
				OnExit:                 ec.onExit,
				Logger:                 discardLogger(),
				Posture:                tt.posture,
			}

			RunWorkerAttempt(ctx, workerTestIssue(), nil, deps)
			result := ec.waitResult(t)

			if result.ExitKind != tt.wantExitKind {
				t.Fatalf("ExitKind = %q, want %q (error: %v)", result.ExitKind, tt.wantExitKind, result.Error)
			}
			if got := starts.Load() > 0; got != tt.wantStarted {
				t.Fatalf("StartSession called = %t, want %t", got, tt.wantStarted)
			}
			if !tt.wantStarted && (!errors.Is(result.Error, workspace.ErrNotGitWorkTree) || !strings.Contains(result.Error.Error(), "hidden_paths")) {
				t.Errorf("WorkerResult.Error = %v, want an error naming hidden_paths that wraps ErrNotGitWorkTree", result.Error)
			}
			if !tt.wantStarted {
				if _, err := os.Stat(afterRunMarker); err != nil {
					t.Errorf("after_run hook after a failed hidden-paths step: %v, want it to have run", err)
				}
			}
			if !tt.withRepo {
				return
			}
			if agentsVisibleAtStart.Load() {
				t.Error("AGENTS.md exists when StartSession runs, want it hidden")
			}
			marker, err := os.ReadFile(afterRunMarker)
			if err != nil {
				t.Fatalf("reading after_run marker: %v", err)
			}
			if got := strings.TrimSpace(string(marker)); got != "present" {
				t.Errorf("AGENTS.md at after_run = %q, want %q", got, "present")
			}
		})
	}
}

func TestRunWorkerAttempt_WriteWorkerState_SymlinkContainment(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"state.json", "state.json.tmp"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tmpDir := t.TempDir()
			cfg := defaultWorkerConfig(tmpDir)
			cfg.Agent.MaxTurns = 1

			outsideDir := t.TempDir()
			targetPath := filepath.Join(outsideDir, "target-"+name)
			if err := os.WriteFile(targetPath, []byte("outside-content"), 0o600); err != nil {
				t.Fatalf("WriteFile(target): %v", err)
			}

			var linkPath string
			ec := newExitCapture()
			deps := WorkerDeps{
				TrackerAdapter: &mockTrackerAdapter{},
				AgentAdapter: &mockAgentAdapter{
					startSessionFn: func(_ context.Context, params domain.StartSessionParams) (domain.Session, error) {
						linkPath = filepath.Join(params.WorkspacePath, ".sortie", name)
						mustSymlink(t, targetPath, linkPath)
						return domain.Session{ID: "sess-1"}, nil
					},
				},
				ConfigFunc:             func() config.ServiceConfig { return cfg },
				PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
				OnEvent:                func(_ string, _ domain.AgentEvent) {},
				OnExit:                 ec.onExit,
				Logger:                 discardLogger(),
				WorkflowPath:           "/fake/WORKFLOW.md",
			}

			RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
			result := ec.waitResult(t)
			if result.ExitKind != WorkerExitNormal {
				t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
			}

			targetData, err := os.ReadFile(targetPath)
			if err != nil {
				t.Fatalf("ReadFile(target): %v", err)
			}
			if string(targetData) != "outside-content" {
				t.Errorf("symlink target for %q content = %q, want unchanged %q", name, targetData, "outside-content")
			}

			if name == "state.json.tmp" {
				fi, err := os.Lstat(linkPath)
				if err != nil {
					t.Fatalf("Lstat(%q): %v", name, err)
				}
				if fi.Mode()&os.ModeSymlink == 0 {
					t.Errorf("%q is no longer a symlink, want untouched (writeWorkerState uses a fresh temp name)", name)
				}
				return
			}

			fi, err := os.Lstat(linkPath)
			if err != nil {
				t.Fatalf("Lstat(%q): %v", name, err)
			}
			if fi.Mode()&os.ModeSymlink != 0 {
				t.Errorf("%q is still a symlink, want a regular file (link replaced, not followed)", name)
			}
			destData, err := os.ReadFile(linkPath)
			if err != nil {
				t.Fatalf("ReadFile(%q): %v", name, err)
			}
			var s workerState
			if err := json.Unmarshal(destData, &s); err != nil {
				t.Fatalf("Unmarshal %q %q: %v", name, destData, err)
			}
		})
	}
}

// syncWorkerLogBuffer is a bytes.Buffer guarded by a mutex, safe to read
// once RunWorkerAttempt's own logging goroutine has finished.
type syncWorkerLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncWorkerLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncWorkerLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestRunWorkerAttempt_WorkspaceReplacedBySymlinkRefusesWrites(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 1

	target := t.TempDir()
	if err := os.Mkdir(filepath.Join(target, ".sortie"), 0o750); err != nil {
		t.Fatalf("Mkdir(target/.sortie): %v", err)
	}
	var logBuf syncWorkerLogBuffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))

	ec := newExitCapture()
	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: func(_ context.Context, params domain.StartSessionParams) (domain.Session, error) {
				if err := os.RemoveAll(params.WorkspacePath); err != nil {
					t.Fatalf("RemoveAll(workspace): %v", err)
				}
				mustSymlink(t, target, params.WorkspacePath)
				return domain.Session{ID: "sess-1"}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 logger,
		WorkflowPath:           "/fake/WORKFLOW.md",
		DispatchID:             "D1",
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	ec.waitResult(t)

	entries, err := os.ReadDir(filepath.Join(target, ".sortie"))
	if err != nil {
		t.Fatalf("ReadDir(target/.sortie): %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("link target's .sortie gained entries %v, want none (a swapped workspace refuses every .sortie write)", entries)
	}

	logged := logBuf.String()
	if !strings.Contains(logged, "failed to write dispatch identity record") {
		t.Errorf("log output = %q, want a warning about the refused dispatch identity write", logged)
	}
	if !strings.Contains(logged, "failed to write status state file") {
		t.Errorf("log output = %q, want a warning about the refused state write", logged)
	}
}

func TestRunWorkerAttempt_UsageArrivalNoneDiscardsFigures(t *testing.T) {
	t.Parallel()

	reportingRunTurnFn := func(t *testing.T, wsPath func() string, model string, postEvent, turnTwoStart *workerState, turnNum *int) func(context.Context, domain.Session, domain.RunTurnParams) (domain.TurnResult, error) {
		return func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
			*turnNum++
			if *turnNum == 2 {
				*turnTwoStart = readWorkerStateFile(t, wsPath())
			}
			params.OnEvent(domain.AgentEvent{
				Type:      domain.EventTokenUsage,
				Timestamp: time.Now().UTC(),
				Model:     model,
				Usage:     domain.TokenUsage{InputTokens: 120, OutputTokens: 30, TotalTokens: 150, CacheReadTokens: 10, CacheWriteTokens: 4},
			})
			if *turnNum == 1 {
				*postEvent = readWorkerStateFile(t, wsPath())
			}
			return domain.TurnResult{
				SessionID:     session.ID,
				ExitReason:    domain.EventTurnCompleted,
				Usage:         domain.TokenUsage{InputTokens: 120, OutputTokens: 30, TotalTokens: 150, CacheReadTokens: 10, CacheWriteTokens: 4},
				UsageMeasured: true,
			}, nil
		}
	}

	const discardMessage = "token usage discarded: agent kind attaches no source that counts tokens"

	t.Run("none arrival discards every figure and warns exactly once", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 2

		startFn, wsPath := captureWorkspacePath()
		lb, logger := textLogger()
		ec := newExitCapture()

		var onEventCount atomic.Int64
		var postEventState, turnTwoStartState workerState
		turnNum := 0

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: startFn,
				runTurnFn:      reportingRunTurnFn(t, wsPath, "discarded-model", &postEventState, &turnTwoStartState, &turnNum),
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) { onEventCount.Add(1) },
			OnExit:                 ec.onExit,
			Logger:                 logger,
			WorkflowPath:           "/fake/WORKFLOW.md",
			AgentKind:              "mock",
			UsageArrival:           registry.UsageArrivalNone,
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}

		assertUnmeasuredNull(t, postEventState)
		assertUnmeasuredNull(t, turnTwoStartState)

		if result.Usage != (domain.TokenUsage{}) {
			t.Errorf("WorkerResult.Usage = %+v, want zero", result.Usage)
		}
		if result.UsageMeasured {
			t.Error("WorkerResult.UsageMeasured = true, want false")
		}
		if result.ModelName != "" {
			t.Errorf("WorkerResult.ModelName = %q, want empty", result.ModelName)
		}
		if result.APIRequestCount != 0 {
			t.Errorf("WorkerResult.APIRequestCount = %d, want 0", result.APIRequestCount)
		}
		if got := onEventCount.Load(); got != 3 {
			t.Errorf("OnEvent relayed %d times, want 3 (the verification start notification plus every emitted turn event still reaches deps.OnEvent)", got)
		}

		if got := strings.Count(lb.String(), discardMessage); got != 1 {
			t.Errorf("log contains %d %q records, want exactly 1:\n%s", got, discardMessage, lb.String())
		}
		if !strings.Contains(lb.String(), "agent_kind=mock") {
			t.Errorf("discard record missing agent_kind=mock:\n%s", lb.String())
		}
	})

	t.Run("incremental arrival keeps mirroring and never warns", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 2

		startFn, wsPath := captureWorkspacePath()
		lb, logger := textLogger()
		ec := newExitCapture()

		var postEventState, turnTwoStartState workerState
		turnNum := 0

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: startFn,
				runTurnFn:      reportingRunTurnFn(t, wsPath, "mirrored-model", &postEventState, &turnTwoStartState, &turnNum),
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 logger,
			WorkflowPath:           "/fake/WORKFLOW.md",
			AgentKind:              "mock",
			UsageArrival:           registry.UsageArrivalIncremental,
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}

		wantUsage := domain.TokenUsage{InputTokens: 120, OutputTokens: 30, TotalTokens: 150, CacheReadTokens: 10, CacheWriteTokens: 4}
		if result.Usage != wantUsage {
			t.Errorf("WorkerResult.Usage = %+v, want %+v", result.Usage, wantUsage)
		}
		if !result.UsageMeasured {
			t.Error("WorkerResult.UsageMeasured = false, want true")
		}
		if result.ModelName != "mirrored-model" {
			t.Errorf("WorkerResult.ModelName = %q, want %q", result.ModelName, "mirrored-model")
		}

		if strings.Contains(lb.String(), discardMessage) {
			t.Errorf("log unexpectedly contains the discard record for an incremental-arrival run:\n%s", lb.String())
		}
	})

	t.Run("none arrival with an adapter reporting nothing produces no discard record", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1

		startFn, _ := captureWorkspacePath()
		lb, logger := textLogger()
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: startFn,
				runTurnFn: func(_ context.Context, session domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 logger,
			WorkflowPath:           "/fake/WORKFLOW.md",
			AgentKind:              "mock",
			UsageArrival:           registry.UsageArrivalNone,
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}
		if strings.Contains(lb.String(), discardMessage) {
			t.Errorf("log unexpectedly contains the discard record for a run whose adapter reported nothing:\n%s", lb.String())
		}
	})
}

const sessionStartedText = "Sortie session started."

func workerDotEnvSecret(t *testing.T) string {
	t.Helper()
	return "worker-dotenv-secret-" + t.Name()
}

// credentialOrderAgentAdapter observes, at the moment its own
// StartSession runs the credential-verification session, whether
// wantMasked is already registered - proving registration order rather
// than merely that registration happened somewhere in the run.
type credentialOrderAgentAdapter struct {
	*mockAgentAdapter
	wantMasked           string
	maskedAtVerification atomic.Bool
}

func (a *credentialOrderAgentAdapter) StartSession(ctx context.Context, params domain.StartSessionParams) (domain.Session, error) {
	if params.CredentialVerification && redact.Mask(a.wantMasked) != a.wantMasked {
		a.maskedAtVerification.Store(true)
	}
	return a.mockAgentAdapter.StartSession(ctx, params)
}

func TestRunWorkerAttempt_RegistersDotEnvCredentialBeforeVerifyCredential(t *testing.T) {
	// Not parallel: mutates the process environment via t.Setenv.
	value := workerDotEnvSecret(t)
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte("SORTIE_WORKER_TEST_TOKEN="+value+"\n"), 0o600); err != nil {
		t.Fatalf("os.WriteFile: %v", err)
	}
	t.Setenv("SORTIE_ENV_FILE", path)

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	ec := newExitCapture()
	adapter := &credentialOrderAgentAdapter{mockAgentAdapter: &mockAgentAdapter{}, wantMasked: value}

	deps := WorkerDeps{
		TrackerAdapter:         &mockTrackerAdapter{},
		AgentAdapter:           adapter,
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
		Metrics:                &domain.NoopMetrics{},
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	ec.waitResult(t)

	if !adapter.maskedAtVerification.Load() {
		t.Error("the .env credential was not yet registered when the credential-verification StartSession ran, want it registered before VerifyCredential")
	}
}

func TestRunWorkerAttempt_DispatchComment(t *testing.T) {
	t.Parallel()

	t.Run("CalledWhenOnDispatchEnabled", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Tracker.Comments.OnDispatch = true

		spy := &spyMetrics{}
		tracker := &mockTrackerAdapter{}
		ec := newExitCapture()

		issue := workerTestIssue()

		deps := WorkerDeps{
			TrackerAdapter:         tracker,
			Router:                 routerWithComments(tracker, cfg.Tracker.Comments),
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			Metrics:                spy,
		}

		RunWorkerAttempt(context.Background(), issue, nil, deps)
		ec.waitResult(t)

		if len(tracker.commentCalls) != 1 {
			t.Fatalf("CommentIssue call count = %d, want 1", len(tracker.commentCalls))
		}
		if got := tracker.commentCalls[0].IssueID; got != issue.ID {
			t.Errorf("CommentIssue IssueID = %q, want %q", got, issue.ID)
		}
		if tracker.commentCalls[0].Text != sessionStartedText {
			t.Errorf("CommentIssue Text = %q, want %q", tracker.commentCalls[0].Text, sessionStartedText)
		}

		spy.mu.Lock()
		comments := append([]trackerCommentCall(nil), spy.trackerComments...)
		spy.mu.Unlock()

		if len(comments) < 1 {
			t.Fatalf("IncTrackerComments call count = %d, want >= 1", len(comments))
		}
		found := false
		for _, c := range comments {
			if c.lifecycle == "dispatch" && c.result == "success" {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("IncTrackerComments(\"dispatch\", \"success\") not recorded; got %v", comments)
		}
	})

	t.Run("TextIsIdenticalAcrossResolvedAgentKind", func(t *testing.T) {
		t.Parallel()

		for _, kind := range []string{"claude-code", "codex", "mock-agent"} {
			t.Run(kind, func(t *testing.T) {
				t.Parallel()

				tmpDir := t.TempDir()
				cfg := defaultWorkerConfig(tmpDir)
				cfg.Tracker.Comments.OnDispatch = true

				tracker := &mockTrackerAdapter{}
				ec := newExitCapture()

				deps := WorkerDeps{
					TrackerAdapter:         tracker,
					Router:                 routerWithComments(tracker, cfg.Tracker.Comments),
					AgentAdapter:           &mockAgentAdapter{},
					AgentKind:              kind,
					ConfigFunc:             func() config.ServiceConfig { return cfg },
					PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
					OnEvent:                func(_ string, _ domain.AgentEvent) {},
					OnExit:                 ec.onExit,
					Logger:                 discardLogger(),
					Metrics:                &spyMetrics{},
				}

				RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
				ec.waitResult(t)

				if len(tracker.commentCalls) != 1 {
					t.Fatalf("CommentIssue call count = %d, want 1", len(tracker.commentCalls))
				}
				if got := tracker.commentCalls[0].Text; got != sessionStartedText {
					t.Errorf("agent kind %q: CommentIssue Text = %q, want %q (unchanged across agent kind)", kind, got, sessionStartedText)
				}
			})
		}
	})

	t.Run("NotCalledWhenOnDispatchDisabled", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Tracker.Comments.OnDispatch = false

		spy := &spyMetrics{}
		tracker := &mockTrackerAdapter{}
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter:         tracker,
			Router:                 routerWithComments(tracker, cfg.Tracker.Comments),
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			Metrics:                spy,
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		ec.waitResult(t)

		if len(tracker.commentCalls) != 0 {
			t.Errorf("CommentIssue call count = %d, want 0 (OnDispatch disabled)", len(tracker.commentCalls))
		}

		spy.mu.Lock()
		comments := append([]trackerCommentCall(nil), spy.trackerComments...)
		spy.mu.Unlock()

		for _, c := range comments {
			if c.lifecycle == "dispatch" {
				t.Errorf("IncTrackerComments recorded dispatch metric when OnDispatch is false: %v", c)
			}
		}
	})

	t.Run("ErrorIsNonFatal", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Tracker.Comments.OnDispatch = true

		spy := &spyMetrics{}
		tracker := &mockTrackerAdapter{
			commentIssueFn: func(_ context.Context, _, _ string) error {
				return errors.New("comment API unavailable")
			},
		}
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter:         tracker,
			Router:                 routerWithComments(tracker, cfg.Tracker.Comments),
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			Metrics:                spy,
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		result := ec.waitResult(t)

		if result.ExitKind != WorkerExitNormal {
			t.Errorf("ExitKind = %q, want %q (comment error must be non-fatal)", result.ExitKind, WorkerExitNormal)
		}
		if result.Error != nil {
			t.Errorf("Error = %v, want nil (comment error must be non-fatal)", result.Error)
		}

		spy.mu.Lock()
		comments := append([]trackerCommentCall(nil), spy.trackerComments...)
		spy.mu.Unlock()

		found := false
		for _, c := range comments {
			if c.lifecycle == "dispatch" && c.result == "error" {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("IncTrackerComments(\"dispatch\", \"error\") not recorded; got %v", comments)
		}
	})

	t.Run("TextIsTheFixedHeadlineOnARetryDispatch", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Tracker.Comments.OnDispatch = true

		tracker := &mockTrackerAdapter{}
		ec := newExitCapture()

		attempt := new(2)

		deps := WorkerDeps{
			TrackerAdapter:         tracker,
			Router:                 routerWithComments(tracker, cfg.Tracker.Comments),
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			Metrics:                &domain.NoopMetrics{},
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), attempt, deps)
		ec.waitResult(t)

		if len(tracker.commentCalls) != 1 {
			t.Fatalf("CommentIssue call count = %d, want 1", len(tracker.commentCalls))
		}
		if got := tracker.commentCalls[0].Text; got != sessionStartedText {
			t.Errorf("CommentIssue Text = %q, want %q (unchanged on a retry dispatch)", got, sessionStartedText)
		}
	})

	t.Run("TextIsIdenticalAcrossTrackerAdapterImplementation", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Tracker.Comments.OnDispatch = true

		tracker := &ciTrackerStub{}
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter:         tracker,
			Router:                 routerWithComments(tracker, cfg.Tracker.Comments),
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			Metrics:                &domain.NoopMetrics{},
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		ec.waitResult(t)

		if tracker.commentIssueCalls != 1 {
			t.Fatalf("CommentIssue call count = %d, want 1", tracker.commentIssueCalls)
		}
		if tracker.lastComment != sessionStartedText {
			t.Errorf("CommentIssue text = %q, want %q (unchanged across tracker adapter implementation)", tracker.lastComment, sessionStartedText)
		}
	})

	t.Run("TextIsIdenticalOnAContinuationDispatch", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Tracker.Comments.OnDispatch = true

		tracker := &mockTrackerAdapter{}
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter:         tracker,
			Router:                 routerWithComments(tracker, cfg.Tracker.Comments),
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			Metrics:                &domain.NoopMetrics{},
			ContinuationContext:    map[string]any{"pr_number": 42},
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		ec.waitResult(t)

		if len(tracker.commentCalls) != 1 {
			t.Fatalf("CommentIssue call count = %d, want 1", len(tracker.commentCalls))
		}
		if got := tracker.commentCalls[0].Text; got != sessionStartedText {
			t.Errorf("CommentIssue Text = %q, want %q (unchanged on a continuation dispatch)", got, sessionStartedText)
		}
	})

	t.Run("TextIsIdenticalOnADrivingReactionRun", func(t *testing.T) {
		t.Parallel()

		for _, reactionKind := range []string{ReactionKindCI, ReactionKindBotReview, ReactionKindAutoMerge, ReactionKindMergeConflict} {
			t.Run(reactionKind, func(t *testing.T) {
				t.Parallel()

				tmpDir := t.TempDir()
				cfg := defaultWorkerConfig(tmpDir)
				cfg.Tracker.Comments.OnDispatch = true

				tracker := &mockTrackerAdapter{}
				ec := newExitCapture()

				deps := WorkerDeps{
					TrackerAdapter:         tracker,
					Router:                 routerWithComments(tracker, cfg.Tracker.Comments),
					AgentAdapter:           &mockAgentAdapter{},
					ConfigFunc:             func() config.ServiceConfig { return cfg },
					PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
					OnEvent:                func(_ string, _ domain.AgentEvent) {},
					OnExit:                 ec.onExit,
					Logger:                 discardLogger(),
					Metrics:                &domain.NoopMetrics{},
					Posture:                dispatchPostureForReactionKind(reactionKind),
				}

				RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
				ec.waitResult(t)

				if len(tracker.commentCalls) != 1 {
					t.Fatalf("CommentIssue call count = %d, want 1", len(tracker.commentCalls))
				}
				if got := tracker.commentCalls[0].Text; got != sessionStartedText {
					t.Errorf("reaction kind %q: CommentIssue Text = %q, want %q", reactionKind, got, sessionStartedText)
				}
			})
		}
	})
}

func TestRunWorkerAttempt_A2OStatusSignal(t *testing.T) {
	t.Parallel()

	t.Run("blocked_signal_exits_with_soft_stop", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 5

		var wsPath atomic.Value
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: func(_ context.Context, params domain.StartSessionParams) (domain.Session, error) {
					wsPath.Store(params.WorkspacePath)
					return domain.Session{ID: "sess-1"}, nil
				},
				runTurnFn: func(_ context.Context, session domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
					if p, ok := wsPath.Load().(string); ok && p != "" {
						statusDir := filepath.Join(p, ".sortie")
						if err := os.MkdirAll(statusDir, 0o755); err == nil {
							_ = os.WriteFile(filepath.Join(statusDir, "status"), []byte("blocked\n"), 0o644)
						}
					}
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}
		if !result.SoftStop {
			t.Error("SoftStop = false, want true (agent wrote 'blocked')")
		}
		if result.SoftStopReason != "blocked" {
			t.Errorf("SoftStopReason = %q, want %q", result.SoftStopReason, "blocked")
		}
		if result.TurnsCompleted != 1 {
			t.Errorf("TurnsCompleted = %d, want 1 (stopped after first turn with blocked signal)", result.TurnsCompleted)
		}
		if result.WorkspacePath == "" {
			t.Error("WorkspacePath is empty, want non-empty")
		}
	})

	t.Run("needs_human_review_signal_exits_with_soft_stop", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 5

		var wsPath atomic.Value
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: func(_ context.Context, params domain.StartSessionParams) (domain.Session, error) {
					wsPath.Store(params.WorkspacePath)
					return domain.Session{ID: "sess-1"}, nil
				},
				runTurnFn: func(_ context.Context, session domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
					if p, ok := wsPath.Load().(string); ok && p != "" {
						statusDir := filepath.Join(p, ".sortie")
						if err := os.MkdirAll(statusDir, 0o755); err == nil {
							_ = os.WriteFile(filepath.Join(statusDir, "status"), []byte("needs-human-review\n"), 0o644)
						}
					}
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}
		if !result.SoftStop {
			t.Error("SoftStop = false, want true (agent wrote 'needs-human-review')")
		}
		if result.SoftStopReason != "needs-human-review" {
			t.Errorf("SoftStopReason = %q, want %q", result.SoftStopReason, "needs-human-review")
		}
		if result.TurnsCompleted != 1 {
			t.Errorf("TurnsCompleted = %d, want 1", result.TurnsCompleted)
		}
	})

	t.Run("absent_signal_does_not_trigger_soft_stop", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 2

		var fetchStatesCalled atomic.Int64
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{
				fetchStatesFn: func(_ context.Context, ids []string) (map[string]string, error) {
					fetchStatesCalled.Add(1)
					result := make(map[string]string, len(ids))
					for _, id := range ids {
						result[id] = "To Do"
					}
					return result, nil
				},
			},
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}
		if result.SoftStop {
			t.Error("SoftStop = true, want false (no status file written)")
		}
		if result.SoftStopReason != "" {
			t.Errorf("SoftStopReason = %q, want empty", result.SoftStopReason)
		}
		if result.TurnsCompleted != 2 {
			t.Errorf("TurnsCompleted = %d, want 2 (ran all max_turns)", result.TurnsCompleted)
		}
		if fetchStatesCalled.Load() == 0 {
			t.Error("FetchIssueStatesByIDs not called; want called when no status signal")
		}
	})

	t.Run("stale_status_cleaned_before_dispatch", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1

		wsPath := filepath.Join(tmpDir, "TEST-1")
		statusDir := filepath.Join(wsPath, ".sortie")
		if err := os.MkdirAll(statusDir, 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		staleStatus := filepath.Join(statusDir, "status")
		if err := os.WriteFile(staleStatus, []byte("blocked\n"), 0o644); err != nil {
			t.Fatalf("WriteFile(stale status): %v", err)
		}

		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter:         &mockTrackerAdapter{},
			AgentAdapter:           &mockAgentAdapter{},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}
		if result.SoftStop {
			t.Error("SoftStop = true, want false (stale status should have been cleaned by PreRunFunc)")
		}
		if result.TurnsCompleted != 1 {
			t.Errorf("TurnsCompleted = %d, want 1", result.TurnsCompleted)
		}
	})
}

func runForPrompts(t *testing.T, ctx context.Context, cfg config.ServiceConfig, deps WorkerDeps, afterTurn func(turn int)) []string {
	t.Helper()

	ec := newExitCapture()
	var mu sync.Mutex
	var prompts []string
	deps.AgentAdapter = &mockAgentAdapter{
		runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
			mu.Lock()
			prompts = append(prompts, params.Prompt)
			turn := len(prompts)
			mu.Unlock()
			if afterTurn != nil {
				afterTurn(turn)
			}
			return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
		},
	}
	deps.ConfigFunc = func() config.ServiceConfig { return cfg }
	deps.OnEvent = func(string, domain.AgentEvent) {}
	deps.OnExit = ec.onExit
	deps.Logger = discardLogger()
	if deps.TrackerAdapter == nil {
		deps.TrackerAdapter = &mockTrackerAdapter{}
	}

	RunWorkerAttempt(ctx, workerTestIssue(), nil, deps)

	if result := ec.waitResult(t); result.TurnsCompleted != cfg.Agent.MaxTurns {
		t.Fatalf("WorkerResult.TurnsCompleted = %d, want %d", result.TurnsCompleted, cfg.Agent.MaxTurns)
	}
	mu.Lock()
	defer mu.Unlock()
	return slices.Clone(prompts)
}

func TestRuntimeStatusSuffixInjection(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		template      string
		advertiseTool bool
	}{
		{name: "first turn only", template: "turn={{ .run.turn_number }}"},
		{name: "empty template", template: ""},
		{name: "after the tool advertisement", template: "turn={{ .run.turn_number }}", advertiseTool: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := defaultWorkerConfig(t.TempDir())
			cfg.Agent.MaxTurns = 2
			deps := WorkerDeps{
				PromptTemplateByIDFunc: func(string) *prompt.Template { return mustParseTemplate(t, tt.template) },
			}
			if tt.advertiseTool {
				reg := domain.NewToolRegistry()
				reg.Register(&stubAgentTool{toolName: "tracker_api", desc: "Query issues"})
				deps.ToolRegistry = reg
				deps.AgentToolChannelFunc = func(string) bool { return true }
			}

			prompts := runForPrompts(t, context.Background(), cfg, deps, nil)

			suffixAt := strings.Index(prompts[0], prompt.RuntimeStatusSuffix)
			if suffixAt < 0 {
				t.Errorf("turn 1 prompt = %q, want it to contain RuntimeStatusSuffix", prompts[0])
			}
			if strings.Contains(prompts[1], prompt.RuntimeStatusSuffix) {
				t.Errorf("turn 2 prompt = %q, want no RuntimeStatusSuffix", prompts[1])
			}
			if toolAt := strings.Index(prompts[0], "## Available Sortie tools"); tt.advertiseTool && (toolAt < 0 || toolAt > suffixAt) {
				t.Errorf("turn 1 prompt = %q, want the tool advertisement before RuntimeStatusSuffix", prompts[0])
			}
		})
	}
}

func TestWorkerRendersParkOnFirstTurnOnly(t *testing.T) {
	t.Parallel()

	cfg := defaultWorkerConfig(t.TempDir())
	cfg.Agent.MaxTurns = 2
	tmpl := mustParseTemplate(t, "turn={{ .run.turn_number }} {{ if .park }}park={{ .park.reason }}{{ else }}park=nil{{ end }}")
	deps := WorkerDeps{PromptTemplateByIDFunc: func(string) *prompt.Template { return tmpl }}
	ctx := withParkRender(context.Background(), prompt.ParkContext{Reason: parkReasonAgentBlocked})

	prompts := runForPrompts(t, ctx, cfg, deps, nil)

	if !strings.Contains(prompts[0], "turn=1 park=agent_blocked") || !strings.Contains(prompts[1], "turn=2 park=nil") {
		t.Errorf("turn prompts = %q, want turn 1 to render the park and turn 2 to render park nil", prompts)
	}
}

type feedTracker struct {
	mockTrackerAdapter

	mu        sync.Mutex
	comments  []domain.Comment
	feedCalls atomic.Int64
}

var (
	_ domain.CommentChangeReader       = (*feedTracker)(nil)
	_ domain.CommentAuthorAccessReader = (*feedTracker)(nil)
	_ domain.CommentAuthorKindReader   = (*feedTracker)(nil)
)

func (f *feedTracker) add(c domain.Comment) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.comments = append(f.comments, c)
}

func (f *feedTracker) FetchIssueCommentChanges(_ context.Context, _ string, since domain.CommentReadPoint) (domain.CommentChanges, error) {
	f.feedCalls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	from, _ := strconv.Atoi(string(since))
	return domain.CommentChanges{
		Comments: append([]domain.Comment{}, f.comments[from:]...),
		Next:     domain.CommentReadPoint(strconv.Itoa(len(f.comments))),
	}, nil
}

func (f *feedTracker) CommentAuthorCanWrite(context.Context, domain.Comment) (bool, error) {
	f.feedCalls.Add(1)
	return true, nil
}

func (f *feedTracker) LookupCommentAuthorKind(context.Context, domain.Comment) (domain.CommentAuthorKind, error) {
	f.feedCalls.Add(1)
	return domain.CommentAuthorUnknown, nil
}

type countingFeedStore struct{ calls atomic.Int64 }

var _ commentfeed.Store = (*countingFeedStore)(nil)

func (s *countingFeedStore) ListPostedComments(context.Context, string) ([]string, error) {
	s.calls.Add(1)
	return nil, nil
}

func (s *countingFeedStore) ListGivenComments(context.Context, string, string) ([]storage.GivenComment, error) {
	s.calls.Add(1)
	return nil, nil
}

func (s *countingFeedStore) ListEarlierGivenComments(context.Context, string, string) ([]storage.GivenComment, error) {
	s.calls.Add(1)
	return nil, nil
}

type postedFeedStore struct {
	*stubStore
	posted []string
}

func (s postedFeedStore) ListPostedComments(context.Context, string) ([]string, error) {
	return s.posted, nil
}

func commentFeedWorkerDeps(t *testing.T, tracker domain.TrackerAdapter, store commentfeed.Store) WorkerDeps {
	t.Helper()
	tmpl := mustParseTemplate(t, "turn={{ .run.turn_number }}")
	return WorkerDeps{
		TrackerAdapter:         tracker,
		PromptTemplateByIDFunc: func(string) *prompt.Template { return tmpl },
		CommentFeedStore:       store,
		OnCommentsGiven:        func(string, []storage.GivenComment) {},
	}
}

func TestRunWorkerAttempt_CommentAddedBetweenTurnsReachesTheNextPromptOnce(t *testing.T) {
	t.Parallel()

	const body = "also cover the empty-input case"
	cfg := defaultWorkerConfig(t.TempDir())
	cfg.CommentFeed = config.CommentFeedConfig{Enabled: true, Authors: config.CommentFeedAuthorsAll}
	tracker := &feedTracker{}
	deps := commentFeedWorkerDeps(t, tracker, &stubStore{})

	prompts := runForPrompts(t, context.Background(), cfg, deps, func(turn int) {
		if turn == 1 {
			tracker.add(domain.Comment{ID: "c-1", Author: "Alice", AuthorID: "alice", Body: body, CreatedAt: "2026-11-02T10:00:00Z"})
		}
	})

	for turn, want := range []int{0, 1, 0} {
		if got := strings.Count(prompts[turn], body); got != want {
			t.Errorf("occurrences of the comment body in turn %d prompt = %d, want %d\n%s", turn+1, got, want, prompts[turn])
		}
	}
}

func TestRunWorkerAttempt_CommentFeedPlacement(t *testing.T) {
	t.Parallel()

	const placeNew = "{{ range .comment_feed.new }} {{ .body | toJSON }}{{ end }}"
	comment := func(id string) domain.Comment { return domain.Comment{ID: id, Body: "body of " + id} }
	releaseCtx := withDispatchCommentRead(withParkRender(context.Background(), prompt.ParkContext{Comments: []map[string]any{{"id": "c-window"}}}),
		[]domain.Comment{comment("c-new"), comment("c-earlier"), comment("c-own")})

	tests := []struct {
		name       string
		template   string
		ctx        context.Context
		initial    []domain.Comment
		added      domain.Comment
		wantCounts [2]map[string]int
		wantGiven  []string
	}{
		{
			name: "template places comment_feed.new", template: "turn={{ .run.turn_number }}" + placeNew, added: comment("c-1"),
			wantCounts: [2]map[string]int{nil, {"body of c-1": 1, "## New issue": 0}}, wantGiven: []string{"c-1"},
		},
		{
			name:     "template places the feed only on the first turn",
			template: "turn={{ .run.turn_number }}{{ if not .run.is_continuation }}" + placeNew + "{{ end }}",
			initial:  []domain.Comment{comment("c-0")}, added: comment("c-1"), wantGiven: []string{"c-0", "c-1"},
			wantCounts: [2]map[string]int{{"body of c-0": 1, "## New issue": 0}, {"body of c-1": 1, "body of c-0": 0, "## New issue": 1}},
		},
		{
			name:     "continuation that falls back to the default prompt gets the block",
			template: "{{ if .run.is_continuation }}{{ if not .comment_feed.new }}Continue{{ end }}{{ else }}start{{ end }}",
			added:    comment("c-1"), wantGiven: []string{"c-1"},
			wantCounts: [2]map[string]int{nil, {prompt.DefaultContinuationPrompt: 1, "body of c-1": 1}},
		},
		{
			name:     "release run serves .park.comments from the feed",
			template: "ids={{ if .park }}{{ range .park.comments }}[{{ .id }}]{{ end }}{{ end }}",
			ctx:      releaseCtx, wantGiven: []string{"c-earlier", "c-new"},
			wantCounts: [2]map[string]int{{"ids=[c-earlier][c-new]": 1, "c-window": 0, "c-own": 0, "## New issue": 0, "## Issue comments from": 0}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := defaultWorkerConfig(t.TempDir())
			cfg.CommentFeed = config.CommentFeedConfig{Enabled: true, Authors: config.CommentFeedAuthorsAll}
			tracker := &feedTracker{comments: tt.initial}
			earlier := map[string][]storage.GivenComment{workerTestIssue().ID: {{ConversationID: "earlier-session", Source: commentfeed.SourceTracker, CommentID: "c-earlier"}}}
			store := postedFeedStore{&stubStore{givenRows: earlier}, []string{"c-own"}}
			deps := commentFeedWorkerDeps(t, tracker, store)
			deps.PromptTemplateByIDFunc = func(string) *prompt.Template { return mustParseTemplate(t, tt.template) }
			var gotGiven []string
			deps.OnCommentsGiven = func(_ string, rows []storage.GivenComment) {
				for _, row := range rows {
					gotGiven = append(gotGiven, row.CommentID)
				}
			}

			prompts := runForPrompts(t, cmp.Or(tt.ctx, context.Background()), cfg, deps, func(turn int) {
				if turn == 1 && tt.added.ID != "" {
					tracker.add(tt.added)
				}
			})

			for turn, counts := range tt.wantCounts {
				for substr, want := range counts {
					if got := strings.Count(prompts[turn], substr); got != want {
						t.Errorf("occurrences of %q in turn %d prompt = %d, want %d\n%s", substr, turn+1, got, want, prompts[turn])
					}
				}
			}
			if !slices.Equal(gotGiven, tt.wantGiven) {
				t.Errorf("comment IDs reported given = %q, want %q", gotGiven, tt.wantGiven)
			}
		})
	}
}

func TestRunWorkerAttempt_CommentFeedOffSendsTodaysPromptsAndNoExtraCalls(t *testing.T) {
	t.Parallel()

	cfg := defaultWorkerConfig(t.TempDir())
	cfg.CommentFeed = config.CommentFeedConfig{Authors: config.CommentFeedAuthorsAll}
	tracker := &feedTracker{comments: []domain.Comment{{ID: "c-1", Author: "Alice", AuthorID: "alice", Body: "also cover the empty-input case"}}}
	store := &countingFeedStore{}
	ctx := withParkRender(withDispatchCommentRead(context.Background(), tracker.comments), prompt.ParkContext{Comments: []map[string]any{{"id": "w-1"}, {"id": "w-2"}}})
	deps := commentFeedWorkerDeps(t, tracker, store)
	tmpl := mustParseTemplate(t, "turn={{ .run.turn_number }}{{ if .park }} ids={{ range .park.comments }}[{{ .id }}]{{ end }}{{ end }}")
	deps.PromptTemplateByIDFunc = func(string) *prompt.Template { return tmpl }

	prompts := runForPrompts(t, ctx, cfg, deps, nil)

	want := []string{"turn=1 ids=[w-1][w-2]\n\n" + prompt.RuntimeStatusSuffix, "turn=2", "turn=3"}
	if !slices.Equal(prompts, want) {
		t.Errorf("prompts with the feed off = %q, want %q", prompts, want)
	}
	if got := tracker.feedCalls.Load(); got != 0 {
		t.Errorf("tracker feed calls with the feed off = %d, want 0", got)
	}
	if got := store.calls.Load(); got != 0 {
		t.Errorf("store feed calls with the feed off = %d, want 0", got)
	}
}

func TestRunWorkerAttempt_PromptTemplateByIDFunc_ForwardsTemplateID(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)

	const wantTemplateID = "/abs/prompts/bug.md"

	var capturedID string
	ruleTemplate := mustParseTemplate(t, "rule prompt: {{ .issue.title }}")

	ec := newExitCapture()
	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{
			fetchStatesFn: func(_ context.Context, ids []string) (map[string]string, error) {
				result := make(map[string]string, len(ids))
				for _, id := range ids {
					result[id] = "Done"
				}
				return result, nil
			},
		},
		AgentAdapter: &mockAgentAdapter{},
		ConfigFunc:   func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(id string) *prompt.Template {
			capturedID = id
			return ruleTemplate
		},
		TemplateID: wantTemplateID,
		OnEvent:    func(_ string, _ domain.AgentEvent) {},
		OnExit:     ec.onExit,
		Logger:     discardLogger(),
		Metrics:    &domain.NoopMetrics{},
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	ec.waitResult(t)

	if capturedID != wantTemplateID {
		t.Errorf("PromptTemplateByIDFunc(id) = %q, want %q", capturedID, wantTemplateID)
	}
}

func TestRunWorkerAttempt_PromptTemplateByIDFunc_NilTemplateExitsWithError(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)

	const badTemplateID = "/nonexistent/template.md"

	ec := newExitCapture()
	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter:   &mockAgentAdapter{},
		ConfigFunc:     func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template {
			return nil
		},
		TemplateID: badTemplateID,
		OnEvent:    func(_ string, _ domain.AgentEvent) {},
		OnExit:     ec.onExit,
		Logger:     discardLogger(),
		Metrics:    &domain.NoopMetrics{},
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.ExitKind != WorkerExitError {
		t.Errorf("WorkerResult.ExitKind = %q, want %q", result.ExitKind, WorkerExitError)
	}
	if result.Error == nil {
		t.Error("WorkerResult.Error = nil, want non-nil error for nil template")
	}
}

func TestRunWorkerAttempt_SessionToolRegistryFunc(t *testing.T) {
	t.Parallel()

	// fakeAllToolsRegistry builds a registry containing all five expected
	// per-session tools as stub entries.
	fakeAllToolsRegistry := func() *domain.ToolRegistry {
		reg := domain.NewToolRegistry()
		for _, name := range []string{
			"tracker_api",
			"sortie_status",
			"workspace_history",
			"cost_budget",
			"notify_operator",
		} {
			reg.Register(&stubAgentTool{toolName: name, desc: "stub description for " + name})
		}
		return reg
	}

	t.Run("injected_builder_all_five_tools_advertised", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1
		cfg.Tracker.Project = "TESTPROJ"

		ec := newExitCapture()
		var capturedPrompt string
		var mu sync.Mutex

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					mu.Lock()
					capturedPrompt = params.Prompt
					mu.Unlock()
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			SessionToolRegistryFunc: func(_ context.Context, _, _ string) (*domain.ToolRegistry, error) {
				return fakeAllToolsRegistry(), nil
			},
			AgentToolChannelFunc: func(string) bool { return true },
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
		}

		mu.Lock()
		p := capturedPrompt
		mu.Unlock()

		wantHeadings := []string{
			"### tracker_api",
			"### sortie_status",
			"### workspace_history",
			"### cost_budget",
			"### notify_operator",
		}
		for _, heading := range wantHeadings {
			if !strings.Contains(p, heading) {
				t.Errorf("first-turn prompt missing heading %q:\n%s", heading, p)
			}
		}

		if !strings.Contains(p, "## Available Sortie tools") {
			t.Errorf("first-turn prompt missing advertisement header:\n%s", p)
		}
	})

	t.Run("injected_builder_suffix_after_advertisement", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1
		cfg.Tracker.Project = "TESTPROJ"

		ec := newExitCapture()
		var capturedPrompt string
		var mu sync.Mutex

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					mu.Lock()
					capturedPrompt = params.Prompt
					mu.Unlock()
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			SessionToolRegistryFunc: func(_ context.Context, _, _ string) (*domain.ToolRegistry, error) {
				return fakeAllToolsRegistry(), nil
			},
			AgentToolChannelFunc: func(string) bool { return true },
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		ec.waitResult(t)

		mu.Lock()
		p := capturedPrompt
		mu.Unlock()

		advIdx := strings.Index(p, "## Available Sortie tools")
		if advIdx < 0 {
			t.Fatalf("first-turn prompt missing tool advertisement header:\n%s", p)
		}
		suffixIdx := strings.Index(p, prompt.RuntimeStatusSuffix)
		if suffixIdx < 0 {
			t.Fatalf("first-turn prompt missing RuntimeStatusSuffix:\n%s", p)
		}
		if suffixIdx <= advIdx {
			t.Errorf("RuntimeStatusSuffix (idx=%d) must appear after advertisement (idx=%d)", suffixIdx, advIdx)
		}
	})

	t.Run("injected_builder_no_advertisement_on_continuation_turns", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 3
		cfg.Tracker.Project = "TESTPROJ"

		ec := newExitCapture()
		var capturedPrompts []string
		var mu sync.Mutex

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					mu.Lock()
					capturedPrompts = append(capturedPrompts, params.Prompt)
					mu.Unlock()
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "turn={{ .run.turn_number }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			SessionToolRegistryFunc: func(_ context.Context, _, _ string) (*domain.ToolRegistry, error) {
				return fakeAllToolsRegistry(), nil
			},
			AgentToolChannelFunc: func(string) bool { return true },
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.TurnsCompleted != 3 {
			t.Fatalf("TurnsCompleted = %d, want 3", result.TurnsCompleted)
		}

		mu.Lock()
		prompts := make([]string, len(capturedPrompts))
		copy(prompts, capturedPrompts)
		mu.Unlock()

		if len(prompts) != 3 {
			t.Fatalf("captured %d prompts, want 3", len(prompts))
		}

		if !strings.Contains(prompts[0], "## Available Sortie tools") {
			t.Errorf("turn 1 prompt missing tool advertisement:\n%s", prompts[0])
		}

		for i := 1; i < len(prompts); i++ {
			if strings.Contains(prompts[i], "## Available Sortie tools") {
				t.Errorf("turn %d prompt must not contain tool advertisement:\n%s", i+1, prompts[i])
			}
		}
	})

	t.Run("injected_builder_error_degrades_no_advertisement", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1

		ec := newExitCapture()
		var capturedPrompt string
		var mu sync.Mutex

		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					mu.Lock()
					capturedPrompt = params.Prompt
					mu.Unlock()
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 logger,
			SessionToolRegistryFunc: func(_ context.Context, _, _ string) (*domain.ToolRegistry, error) {
				return nil, errors.New("simulated builder failure")
			},
			AgentToolChannelFunc: func(string) bool { return true },
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)

		if result.ExitKind != WorkerExitNormal {
			t.Errorf("ExitKind = %q, want %q (degrade not fail)", result.ExitKind, WorkerExitNormal)
		}

		mu.Lock()
		p := capturedPrompt
		mu.Unlock()

		if strings.Contains(p, "## Available Sortie tools") {
			t.Errorf("first-turn prompt must not contain tool advertisement after builder error:\n%s", p)
		}

		if !strings.Contains(p, prompt.RuntimeStatusSuffix) {
			t.Errorf("first-turn prompt missing RuntimeStatusSuffix after builder error:\n%s", p)
		}

		if !strings.Contains(logBuf.String(), "failed to build session tool advertisement") {
			t.Errorf("expected Warn log not found; got:\n%s", logBuf.String())
		}
	})

	t.Run("nil_builder_falls_back_to_tool_registry", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1
		cfg.Tracker.Project = "TESTPROJ"

		ec := newExitCapture()
		var capturedPrompt string
		var mu sync.Mutex

		reg := domain.NewToolRegistry()
		reg.Register(&stubAgentTool{toolName: "tracker_api", desc: "fallback tool"})

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					mu.Lock()
					capturedPrompt = params.Prompt
					mu.Unlock()
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:              func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc:  func(_ string) *prompt.Template { return mustParseTemplate(t, "work on {{ .issue.title }}") },
			OnEvent:                 func(_ string, _ domain.AgentEvent) {},
			OnExit:                  ec.onExit,
			Logger:                  discardLogger(),
			ToolRegistry:            reg,
			SessionToolRegistryFunc: nil,
			AgentToolChannelFunc:    func(string) bool { return true },
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		ec.waitResult(t)

		mu.Lock()
		p := capturedPrompt
		mu.Unlock()

		if !strings.Contains(p, "### tracker_api") {
			t.Errorf("first-turn prompt missing fallback tool heading \"### tracker_api\":\n%s", p)
		}
	})
}

func TestRunWorkerAttempt_ReadOnly_NoCloneWorkspace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hooks use touch, unavailable on windows")
	}
	t.Parallel()

	tmpDir := t.TempDir()
	afterCreateMarker := filepath.Join(tmpDir, "after_create_marker")
	beforeRunMarker := filepath.Join(tmpDir, "before_run_marker")

	cfg := defaultWorkerConfig(tmpDir)
	cfg.Hooks.AfterCreate = fmt.Sprintf("touch %s", afterCreateMarker)
	cfg.Hooks.BeforeRun = fmt.Sprintf("touch %s", beforeRunMarker)

	ec := newExitCapture()
	deps := WorkerDeps{
		TrackerAdapter:         &mockTrackerAdapter{},
		AgentAdapter:           &mockAgentAdapter{},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
		Posture:                PostureReview,
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.WorkspacePath == "" {
		t.Fatal("WorkspacePath is empty, want a scratch workspace to be created")
	}
	if _, err := os.Stat(result.WorkspacePath); err != nil {
		t.Errorf("workspace directory not found: %v", err)
	}
	if _, err := os.Stat(afterCreateMarker); err == nil {
		t.Error("after_create hook ran for a read-only dispatch; want no hook execution")
	}
	if _, err := os.Stat(beforeRunMarker); err == nil {
		t.Error("before_run hook ran for a read-only dispatch; want no hook execution")
	}
}

func TestRunWorkerAttempt_ReadOnly_StaleStatusCleaned(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 1

	wsPath := filepath.Join(tmpDir, "TEST-1")
	statusDir := filepath.Join(wsPath, ".sortie")
	if err := os.MkdirAll(statusDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(statusDir, "status"), []byte("blocked\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(stale status): %v", err)
	}

	ec := newExitCapture()
	deps := WorkerDeps{
		TrackerAdapter:         &mockTrackerAdapter{},
		AgentAdapter:           &mockAgentAdapter{},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
		Posture:                PostureReview,
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.SoftStop {
		t.Error("SoftStop = true, want false (stale status should have been cleaned after workspace.Ensure)")
	}
	if result.ExitKind != WorkerExitNormal {
		t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
	}
	if result.TurnsCompleted != 1 {
		t.Errorf("TurnsCompleted = %d, want 1 (the read-only session ran a turn instead of soft-stopping)", result.TurnsCompleted)
	}
}

func TestRunWorkerAttempt_ReadOnly_SuppressesInProgressTransition(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Tracker.InProgressState = "In Progress"

	tracker := &mockTrackerAdapter{}
	ec := newExitCapture()
	deps := WorkerDeps{
		TrackerAdapter:         tracker,
		AgentAdapter:           &mockAgentAdapter{},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
		Posture:                PostureReview,
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	ec.waitResult(t)

	if len(tracker.transitionCalls) != 0 {
		t.Errorf("TransitionIssue call count = %d, want 0 (a read-only review changes no issue state)", len(tracker.transitionCalls))
	}
}

func TestRunWorkerAttempt_ReadOnly_SuppressesDispatchComment(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Tracker.Comments.OnDispatch = true

	tracker := &mockTrackerAdapter{}
	ec := newExitCapture()
	deps := WorkerDeps{
		TrackerAdapter:         tracker,
		Router:                 routerWithComments(tracker, cfg.Tracker.Comments),
		AgentAdapter:           &mockAgentAdapter{},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
		Posture:                PostureReview,
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	ec.waitResult(t)

	if len(tracker.commentCalls) != 0 {
		t.Errorf("CommentIssue call count = %d, want 0 (a read-only review is not a work claim)", len(tracker.commentCalls))
	}
}

func TestRunWorkerAttempt_ReadOnly_SuppressesPerTurnRefresh(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 3

	var fetchCalls atomic.Int32
	tracker := &mockTrackerAdapter{
		fetchStatesFn: func(_ context.Context, ids []string) (map[string]string, error) {
			fetchCalls.Add(1)
			result := make(map[string]string, len(ids))
			for _, id := range ids {
				result[id] = "To Do"
			}
			return result, nil
		},
	}
	ec := newExitCapture()
	deps := WorkerDeps{
		TrackerAdapter:         tracker,
		AgentAdapter:           &mockAgentAdapter{},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
		Posture:                PostureReview,
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if fetchCalls.Load() != 0 {
		t.Errorf("FetchIssueStatesByIDs call count = %d, want 0 (read-only loop rests on max_turns/status file only)", fetchCalls.Load())
	}
	if result.TurnsCompleted != cfg.Agent.MaxTurns {
		t.Errorf("TurnsCompleted = %d, want %d (loop terminates via max_turns, not tracker-state gating)",
			result.TurnsCompleted, cfg.Agent.MaxTurns)
	}
}

func TestRunWorkerAttempt_ReadOnly_SuppressesSelfReview(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("self-review verification command uses touch")
	}
	t.Parallel()

	tmpDir := t.TempDir()
	markerPath := filepath.Join(tmpDir, "self_review_marker")

	cfg := defaultWorkerConfig(tmpDir)
	cfg.SelfReview = config.SelfReviewConfig{
		Enabled:               true,
		MaxIterations:         1,
		VerificationCommands:  []string{fmt.Sprintf("touch %s", markerPath)},
		VerificationTimeoutMS: 5000,
	}

	startFn, wsPath := captureWorkspacePath()
	ec := newExitCapture()
	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, session domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
				writeStatusFile(t, wsPath(), "needs-human-review")
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
		Posture:                PostureReview,
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if _, err := os.Stat(markerPath); err == nil {
		t.Error("self-review verification command ran for a read-only dispatch; want no self-review")
	}
	if result.ReviewMetadata != nil {
		t.Error("ReviewMetadata != nil, want nil (a read-only dispatch must not enter the phase even on the completion signal)")
	}
}

func TestRunWorkerAttempt_ReadOnly_SuppressesAfterRunHook(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("after_run hook uses touch, unavailable on windows")
	}
	t.Parallel()

	tmpDir := t.TempDir()
	markerPath := filepath.Join(tmpDir, "after_run_marker")

	cfg := defaultWorkerConfig(tmpDir)
	cfg.Hooks.AfterRun = fmt.Sprintf("touch %s", markerPath)

	ec := newExitCapture()
	deps := WorkerDeps{
		TrackerAdapter:         &mockTrackerAdapter{},
		AgentAdapter:           &mockAgentAdapter{},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
		Posture:                PostureReview,
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	ec.waitResult(t)

	if _, err := os.Stat(markerPath); err == nil {
		t.Error("after_run hook ran for a read-only dispatch; want no operator teardown hook")
	}
}

func TestRunWorkerAttempt_NormalDispatchUnaffected(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hooks use touch, unavailable on windows")
	}
	t.Parallel()

	tmpDir := t.TempDir()
	afterCreateMarker := filepath.Join(tmpDir, "after_create_marker")
	afterRunMarker := filepath.Join(tmpDir, "after_run_marker")
	selfReviewMarker := filepath.Join(tmpDir, "self_review_marker")

	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 3
	cfg.Tracker.InProgressState = "In Progress"
	cfg.Tracker.Comments.OnDispatch = true
	cfg.Hooks.AfterCreate = fmt.Sprintf("touch %s", afterCreateMarker)
	cfg.Hooks.AfterRun = fmt.Sprintf("touch %s", afterRunMarker)
	cfg.SelfReview = config.SelfReviewConfig{
		Enabled:               true,
		MaxIterations:         1,
		VerificationCommands:  []string{fmt.Sprintf("touch %s", selfReviewMarker)},
		VerificationTimeoutMS: 5000,
	}

	var fetchCalls atomic.Int32
	tracker := &mockTrackerAdapter{
		fetchStatesFn: func(_ context.Context, ids []string) (map[string]string, error) {
			fetchCalls.Add(1)
			result := make(map[string]string, len(ids))
			for _, id := range ids {
				result[id] = "To Do"
			}
			return result, nil
		},
	}

	ec := newExitCapture()
	deps := WorkerDeps{
		TrackerAdapter:         tracker,
		Router:                 routerWithComments(tracker, cfg.Tracker.Comments),
		AgentAdapter:           &mockAgentAdapter{},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
		Posture:                PostureNormal,
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	ec.waitResult(t)

	if len(tracker.transitionCalls) != 1 {
		t.Errorf("TransitionIssue call count = %d, want 1 (normal dispatch still transitions in-progress)", len(tracker.transitionCalls))
	}
	if len(tracker.commentCalls) != 1 {
		t.Errorf("CommentIssue call count = %d, want 1 (normal dispatch still posts the dispatch comment)", len(tracker.commentCalls))
	}
	if fetchCalls.Load() == 0 {
		t.Error("FetchIssueStatesByIDs was never called; want per-turn refresh for a normal dispatch")
	}
	if _, err := os.Stat(afterCreateMarker); err != nil {
		t.Errorf("after_create hook did not run for a normal dispatch: %v", err)
	}
	if _, err := os.Stat(afterRunMarker); err != nil {
		t.Errorf("after_run hook did not run for a normal dispatch: %v", err)
	}
	if _, err := os.Stat(selfReviewMarker); err != nil {
		t.Errorf("self-review did not run for a normal dispatch: %v", err)
	}
}

func TestRunWorkerAttempt_Fix_RunsSetupHooksAndClones(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hooks use touch, unavailable on windows")
	}
	t.Parallel()

	tmpDir := t.TempDir()
	afterCreateMarker := filepath.Join(tmpDir, "after_create_marker")
	beforeRunMarker := filepath.Join(tmpDir, "before_run_marker")

	cfg := defaultWorkerConfig(tmpDir)
	cfg.Hooks.AfterCreate = fmt.Sprintf("touch %s", afterCreateMarker)
	cfg.Hooks.BeforeRun = fmt.Sprintf("touch %s", beforeRunMarker)

	ec := newExitCapture()
	deps := WorkerDeps{
		TrackerAdapter:         &mockTrackerAdapter{},
		AgentAdapter:           &mockAgentAdapter{},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
		Posture:                PostureFix,
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.WorkspacePath == "" {
		t.Fatal("WorkspacePath is empty, want the cloned per-issue workspace")
	}
	if _, err := os.Stat(afterCreateMarker); err != nil {
		t.Errorf("after_create hook did not run for a fix dispatch: %v", err)
	}
	if _, err := os.Stat(beforeRunMarker); err != nil {
		t.Errorf("before_run hook did not run for a fix dispatch: %v", err)
	}
}

func TestRunWorkerAttempt_Fix_FreshSessionClearsStaleStatus(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 1

	wsPath := filepath.Join(tmpDir, "TEST-1")
	statusDir := filepath.Join(wsPath, ".sortie")
	if err := os.MkdirAll(statusDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(statusDir, "status"), []byte("blocked\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(stale status): %v", err)
	}

	var gotResumeSessionID string
	var resumeSessionIDCaptured bool
	ec := newExitCapture()
	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: func(_ context.Context, params domain.StartSessionParams) (domain.Session, error) {
				gotResumeSessionID = params.ResumeSessionID
				resumeSessionIDCaptured = true
				return domain.Session{ID: "sess-1"}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
		Posture:                PostureFix,
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if !resumeSessionIDCaptured {
		t.Fatal("StartSession was never called")
	}
	if gotResumeSessionID != "" {
		t.Errorf("StartSessionParams.ResumeSessionID = %q, want empty (a fix dispatch starts a fresh session)", gotResumeSessionID)
	}
	if result.SoftStop {
		t.Error("SoftStop = true, want false (stale status should have been cleaned via the Prepare PreRunFunc)")
	}
	if result.ExitKind != WorkerExitNormal {
		t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
	}
	if result.TurnsCompleted != 1 {
		t.Errorf("TurnsCompleted = %d, want 1 (the fix session ran a turn instead of soft-stopping)", result.TurnsCompleted)
	}
}

func TestRunWorkerAttempt_Fix_SuppressesInProgressTransition(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Tracker.InProgressState = "In Progress"

	tracker := &mockTrackerAdapter{}
	ec := newExitCapture()
	deps := WorkerDeps{
		TrackerAdapter:         tracker,
		AgentAdapter:           &mockAgentAdapter{},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
		Posture:                PostureFix,
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	ec.waitResult(t)

	if len(tracker.transitionCalls) != 0 {
		t.Errorf("TransitionIssue call count = %d, want 0 (a fix dispatch drives no issue state)", len(tracker.transitionCalls))
	}
}

func TestRunWorkerAttempt_Fix_SuppressesDispatchComment(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Tracker.Comments.OnDispatch = true

	tracker := &mockTrackerAdapter{}
	ec := newExitCapture()
	deps := WorkerDeps{
		TrackerAdapter:         tracker,
		Router:                 routerWithComments(tracker, cfg.Tracker.Comments),
		AgentAdapter:           &mockAgentAdapter{},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
		Posture:                PostureFix,
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	ec.waitResult(t)

	if len(tracker.commentCalls) != 0 {
		t.Errorf("CommentIssue call count = %d, want 0 (a fix dispatch is not a work claim)", len(tracker.commentCalls))
	}
}

func TestRunWorkerAttempt_Fix_SuppressesPerTurnRefresh(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 3

	var fetchCalls atomic.Int32
	tracker := &mockTrackerAdapter{
		fetchStatesFn: func(_ context.Context, ids []string) (map[string]string, error) {
			fetchCalls.Add(1)
			result := make(map[string]string, len(ids))
			for _, id := range ids {
				result[id] = "To Do"
			}
			return result, nil
		},
	}
	ec := newExitCapture()
	deps := WorkerDeps{
		TrackerAdapter:         tracker,
		AgentAdapter:           &mockAgentAdapter{},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
		Posture:                PostureFix,
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if fetchCalls.Load() != 0 {
		t.Errorf("FetchIssueStatesByIDs call count = %d, want 0 (fix loop rests on max_turns/status file only)", fetchCalls.Load())
	}
	if result.TurnsCompleted != cfg.Agent.MaxTurns {
		t.Errorf("TurnsCompleted = %d, want %d (loop terminates via max_turns, not tracker-state gating)",
			result.TurnsCompleted, cfg.Agent.MaxTurns)
	}
}

func TestRunWorkerAttempt_Fix_SuppressesSelfReview(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("self-review verification command uses touch")
	}
	t.Parallel()

	tmpDir := t.TempDir()
	markerPath := filepath.Join(tmpDir, "self_review_marker")

	cfg := defaultWorkerConfig(tmpDir)
	cfg.SelfReview = config.SelfReviewConfig{
		Enabled:               true,
		MaxIterations:         1,
		VerificationCommands:  []string{fmt.Sprintf("touch %s", markerPath)},
		VerificationTimeoutMS: 5000,
	}

	startFn, wsPath := captureWorkspacePath()
	ec := newExitCapture()
	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, session domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
				writeStatusFile(t, wsPath(), "needs-human-review")
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
		Posture:                PostureFix,
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if _, err := os.Stat(markerPath); err == nil {
		t.Error("self-review verification command ran for a fix dispatch; want no self-review")
	}
	if result.ReviewMetadata != nil {
		t.Error("ReviewMetadata != nil, want nil (a fix dispatch must not enter the phase even on the completion signal)")
	}
}

func TestRunWorkerAttempt_Fix_AfterRunHookOnCleanExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("after_run hook uses touch, unavailable on windows")
	}
	t.Parallel()

	tmpDir := t.TempDir()
	markerPath := filepath.Join(tmpDir, "after_run_marker")

	cfg := defaultWorkerConfig(tmpDir)
	cfg.Hooks.AfterRun = fmt.Sprintf("touch %s", markerPath)

	ec := newExitCapture()
	deps := WorkerDeps{
		TrackerAdapter:         &mockTrackerAdapter{},
		AgentAdapter:           &mockAgentAdapter{},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
		Posture:                PostureFix,
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.ExitKind != WorkerExitNormal {
		t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
	}
	if _, err := os.Stat(markerPath); err != nil {
		t.Errorf("after_run hook did not run for a fix dispatch on clean exit: %v", err)
	}
}

func TestRunWorkerAttempt_Fix_AfterRunHookOnPanic(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("after_run hook uses touch, unavailable on windows")
	}
	t.Parallel()

	tmpDir := t.TempDir()
	markerPath := filepath.Join(tmpDir, "after_run_marker")

	cfg := defaultWorkerConfig(tmpDir)
	cfg.Hooks.AfterRun = fmt.Sprintf("touch %s", markerPath)

	ec := newExitCapture()
	var stopCalled atomic.Bool
	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			runTurnFn: func(_ context.Context, _ domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
				panic("crash after session")
			},
			stopSessionFn: func(_ context.Context, _ domain.Session) error {
				stopCalled.Store(true)
				return nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
		Posture:                PostureFix,
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.ExitKind != WorkerExitError {
		t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitError)
	}
	if _, err := os.Stat(markerPath); err != nil {
		t.Errorf("after_run hook did not run during panic recovery for a fix dispatch: %v", err)
	}
	if !stopCalled.Load() {
		t.Error("StopSession was not called during panic recovery, want teardown")
	}
}

func TestRunWorkerAttempt_CompletionSignalEntersSelfReview(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 10
	cfg.SelfReview = config.SelfReviewConfig{
		Enabled:               true,
		MaxIterations:         1,
		VerificationCommands:  []string{"echo ok"},
		VerificationTimeoutMS: 5000,
	}

	startFn, wsPath := captureWorkspacePath()
	var codingTurns atomic.Int32
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				switch {
				case isSelfReviewTurnPrompt(params.Prompt):
					writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "pass", Summary: "looks good"})
				case !isSelfReviewFixPrompt(params.Prompt):
					codingTurns.Add(1)
					if codingTurns.Load() == 1 {
						writeStatusFile(t, wsPath(), "needs-human-review")
					}
				}
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.ReviewMetadata == nil {
		t.Fatal("ReviewMetadata = nil, want non-nil (the phase must have run)")
	}
	if result.ReviewMetadata.TotalIterations < 1 {
		t.Fatalf("ReviewMetadata.TotalIterations = %d, want >= 1", result.ReviewMetadata.TotalIterations)
	}
	if got := len(result.ReviewMetadata.Iterations[0].VerificationResults); got < 1 {
		t.Errorf("Iterations[0].VerificationResults len = %d, want >= 1 (at least one verification command ran)", got)
	}
	if result.TurnsCompleted <= int(codingTurns.Load()) {
		t.Errorf("TurnsCompleted = %d, want > %d coding turns (review turns must have run)", result.TurnsCompleted, codingTurns.Load())
	}
}

func TestRunWorkerAttempt_BlockedSignalSkipsSelfReview(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 5
	cfg.SelfReview = config.SelfReviewConfig{
		Enabled:               true,
		MaxIterations:         1,
		VerificationCommands:  []string{"echo ok"},
		VerificationTimeoutMS: 5000,
	}

	startFn, wsPath := captureWorkspacePath()
	tracker := &mockTrackerAdapter{}
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: tracker,
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, session domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
				writeStatusFile(t, wsPath(), "blocked")
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.ReviewMetadata != nil {
		t.Error("ReviewMetadata != nil, want nil (blocked must never enter the phase)")
	}
	if result.SoftStopReason != "blocked" {
		t.Errorf("SoftStopReason = %q, want %q", result.SoftStopReason, "blocked")
	}
	if result.TurnsCompleted != 1 {
		t.Errorf("TurnsCompleted = %d, want 1", result.TurnsCompleted)
	}
	if got := tracker.fetchStatesCalls.Load(); got != 0 {
		t.Errorf("FetchIssueStatesByIDs called %d times, want 0 (no per-turn refresh on a blocked signal)", got)
	}

	statusPath := filepath.Join(result.WorkspacePath, ".sortie", "status")
	data, err := os.ReadFile(statusPath) //nolint:gosec // test-controlled path
	if err != nil {
		t.Fatalf("reading %q: %v", statusPath, err)
	}
	if strings.TrimSpace(string(data)) != "blocked" {
		t.Errorf("status file content = %q, want %q", strings.TrimSpace(string(data)), "blocked")
	}
}

func TestRunWorkerAttempt_SelfReviewDisabledSignalUnchanged(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 5
	// SelfReview left at its zero value: Enabled is false.

	startFn, wsPath := captureWorkspacePath()
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, session domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
				writeStatusFile(t, wsPath(), "needs-human-review")
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.ReviewMetadata != nil {
		t.Error("ReviewMetadata != nil, want nil (self-review disabled)")
	}
	if !result.SoftStop {
		t.Error("SoftStop = false, want true")
	}
	if result.SoftStopReason != "needs-human-review" {
		t.Errorf("SoftStopReason = %q, want %q", result.SoftStopReason, "needs-human-review")
	}
	if result.ExitKind != WorkerExitNormal {
		t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
	}
	if result.TurnsCompleted != 1 {
		t.Errorf("TurnsCompleted = %d, want 1", result.TurnsCompleted)
	}

	statusPath := filepath.Join(result.WorkspacePath, ".sortie", "status")
	data, err := os.ReadFile(statusPath) //nolint:gosec // test-controlled path
	if err != nil {
		t.Fatalf("reading %q: %v", statusPath, err)
	}
	if strings.TrimSpace(string(data)) != "needs-human-review" {
		t.Errorf("status file content = %q, want %q", strings.TrimSpace(string(data)), "needs-human-review")
	}
}

// TestRunWorkerAttempt_CompletionSignalConsumedOnEntry verifies the
// status file is removed at phase admission, before the first review
// turn reads it: an implementation that consumed the signal only
// in-phase would leave it present at that point.
func TestRunWorkerAttempt_CompletionSignalConsumedOnEntry(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 10
	cfg.SelfReview = config.SelfReviewConfig{
		Enabled:               true,
		MaxIterations:         1,
		VerificationCommands:  []string{"echo ok"},
		VerificationTimeoutMS: 5000,
	}

	startFn, wsPath := captureWorkspacePath()
	var statusExistedAtReviewTurn bool
	var codingTurnDone bool
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				switch {
				case isSelfReviewTurnPrompt(params.Prompt):
					statusPath := filepath.Join(wsPath(), ".sortie", "status")
					_, statErr := os.Stat(statusPath)
					statusExistedAtReviewTurn = statErr == nil
					writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "pass", Summary: "looks good"})
				case !codingTurnDone:
					codingTurnDone = true
					writeStatusFile(t, wsPath(), "needs-human-review")
				}
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if statusExistedAtReviewTurn {
		t.Error("status file was still present when the review turn began; want removed on phase entry")
	}
	if result.ReviewMetadata == nil {
		t.Fatal("ReviewMetadata = nil, want non-nil")
	}
	if result.ReviewMetadata.TotalIterations < 1 {
		t.Fatalf("TotalIterations = %d, want >= 1", result.ReviewMetadata.TotalIterations)
	}
	if got := result.ReviewMetadata.Iterations[0].VerdictParseError; strings.Contains(got, "aborted") {
		t.Errorf("Iterations[0].VerdictParseError = %q, want no status-signal abort marker (first iteration must not abort)", got)
	}
}

func TestRunWorkerAttempt_InPhaseBlockedOnReviewTurn(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 10
	cfg.SelfReview = config.SelfReviewConfig{
		Enabled:               true,
		MaxIterations:         3,
		VerificationCommands:  []string{"echo ok"},
		VerificationTimeoutMS: 5000,
	}

	startFn, wsPath := captureWorkspacePath()
	var codingTurnDone bool
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				switch {
				case isSelfReviewTurnPrompt(params.Prompt):
					writeStatusFile(t, wsPath(), "blocked")
				case !codingTurnDone:
					codingTurnDone = true
					writeStatusFile(t, wsPath(), "needs-human-review")
				}
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.SoftStopReason != "blocked" {
		t.Errorf("SoftStopReason = %q, want %q", result.SoftStopReason, "blocked")
	}
	if result.ReviewMetadata == nil {
		t.Fatal("ReviewMetadata = nil, want non-nil")
	}
	if len(result.ReviewMetadata.Iterations) == 0 {
		t.Fatal("Iterations is empty, want the aborted iteration recorded")
	}
	last := result.ReviewMetadata.Iterations[len(result.ReviewMetadata.Iterations)-1]
	if !strings.Contains(last.VerdictParseError, "blocked") {
		t.Errorf("last iteration VerdictParseError = %q, want to name %q", last.VerdictParseError, "blocked")
	}
	if result.ExitKind != WorkerExitNormal {
		t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
	}

	statusPath := filepath.Join(result.WorkspacePath, ".sortie", "status")
	if _, err := os.Stat(statusPath); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("os.Stat(%q) error = %v, want fs.ErrNotExist", statusPath, err)
	}
}

func TestRunWorkerAttempt_InPhaseBlockedOnFixTurn(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 10
	cfg.SelfReview = config.SelfReviewConfig{
		Enabled:               true,
		MaxIterations:         2, // room for a fix turn before the cap
		VerificationCommands:  []string{"echo ok"},
		VerificationTimeoutMS: 5000,
	}

	startFn, wsPath := captureWorkspacePath()
	var codingTurnDone bool
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				switch {
				case isSelfReviewFixPrompt(params.Prompt):
					writeStatusFile(t, wsPath(), "blocked")
				case isSelfReviewTurnPrompt(params.Prompt):
					writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "iterate", Summary: "needs fix"})
				case !codingTurnDone:
					codingTurnDone = true
					writeStatusFile(t, wsPath(), "needs-human-review")
				}
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.SoftStopReason != "blocked" {
		t.Errorf("SoftStopReason = %q, want %q", result.SoftStopReason, "blocked")
	}
	if result.ReviewMetadata == nil {
		t.Fatal("ReviewMetadata = nil, want non-nil")
	}
	if len(result.ReviewMetadata.Iterations) == 0 {
		t.Fatal("Iterations is empty, want the aborted iteration recorded")
	}
	last := result.ReviewMetadata.Iterations[len(result.ReviewMetadata.Iterations)-1]
	if !strings.Contains(last.VerdictParseError, "blocked") {
		t.Errorf("last iteration VerdictParseError = %q, want to name %q", last.VerdictParseError, "blocked")
	}
	if last.Verdict != "iterate" {
		t.Errorf("last iteration Verdict = %q, want %q (the review turn's verdict must survive the fix-turn abort)", last.Verdict, "iterate")
	}
	if result.ExitKind != WorkerExitNormal {
		t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
	}

	statusPath := filepath.Join(result.WorkspacePath, ".sortie", "status")
	if _, err := os.Stat(statusPath); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("os.Stat(%q) error = %v, want fs.ErrNotExist", statusPath, err)
	}
}

func TestRunWorkerAttempt_TurnBudgetInPhaseBlockedOnFixTurn_BecomesSoftStop(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 2 // exhausted without any coding-turn signal
	cfg.SelfReview = config.SelfReviewConfig{
		Enabled:               true,
		MaxIterations:         2, // room for a fix turn before the cap
		VerificationCommands:  []string{"echo ok"},
		VerificationTimeoutMS: 5000,
	}

	startFn, wsPath := captureWorkspacePath()
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				switch {
				case isSelfReviewFixPrompt(params.Prompt):
					writeStatusFile(t, wsPath(), "blocked")
				case isSelfReviewTurnPrompt(params.Prompt):
					writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "iterate", Summary: "needs fix"})
				}
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.SoftStopReason != "blocked" {
		t.Errorf("SoftStopReason = %q, want %q", result.SoftStopReason, "blocked")
	}
	if result.ReviewMetadata == nil {
		t.Fatal("ReviewMetadata = nil, want non-nil")
	}
	if len(result.ReviewMetadata.Iterations) == 0 {
		t.Fatal("Iterations is empty, want the aborted iteration recorded")
	}
	last := result.ReviewMetadata.Iterations[len(result.ReviewMetadata.Iterations)-1]
	if !strings.Contains(last.VerdictParseError, "blocked") {
		t.Errorf("last iteration VerdictParseError = %q, want to name %q", last.VerdictParseError, "blocked")
	}
	if last.Verdict != "iterate" {
		t.Errorf("last iteration Verdict = %q, want %q (the review turn's verdict must survive the fix-turn abort)", last.Verdict, "iterate")
	}
	if result.ExitKind != WorkerExitNormal {
		t.Errorf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
	}

	statusPath := filepath.Join(result.WorkspacePath, ".sortie", "status")
	if _, err := os.Stat(statusPath); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("os.Stat(%q) error = %v, want fs.ErrNotExist", statusPath, err)
	}
}

func TestRunWorkerAttempt_CompletionSignalRecordsReviewMetadata(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("after_run hook uses echo -n and $VAR expansion")
	}
	t.Parallel()

	tmpDir := t.TempDir()
	statusOut := filepath.Join(tmpDir, "self_review_status.txt")

	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 10
	cfg.Hooks.AfterRun = fmt.Sprintf(`echo -n "$SORTIE_SELF_REVIEW_STATUS" > %q`, statusOut)
	cfg.SelfReview = config.SelfReviewConfig{
		Enabled:               true,
		MaxIterations:         1,
		VerificationCommands:  []string{"echo ok"},
		VerificationTimeoutMS: 5000,
	}

	startFn, wsPath := captureWorkspacePath()
	var codingTurnDone bool
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				switch {
				case isSelfReviewTurnPrompt(params.Prompt):
					writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "pass", Summary: "looks good"})
				case !codingTurnDone:
					codingTurnDone = true
					writeStatusFile(t, wsPath(), "needs-human-review")
				}
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.ReviewMetadata == nil {
		t.Fatal("ReviewMetadata = nil, want non-nil")
	}

	data, err := os.ReadFile(statusOut) //nolint:gosec // test-controlled path
	if err != nil {
		t.Fatalf("reading %q: %v", statusOut, err)
	}
	if got := string(data); got != "passed" {
		t.Errorf("SORTIE_SELF_REVIEW_STATUS = %q, want %q", got, "passed")
	}
}

func TestRunWorkerAttempt_CompletionSignalPhaseRunsBeforeTeardown(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ordering marker uses touch")
	}
	t.Parallel()

	tmpDir := t.TempDir()
	issue := workerTestIssue()
	wsRoot := filepath.Join(tmpDir, issue.Identifier)
	summaryPath := filepath.Join(wsRoot, ".sortie", "review_summary.md")
	hookRanAfterSummary := filepath.Join(tmpDir, "hook_ran_after_summary")

	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 10
	cfg.Hooks.AfterRun = fmt.Sprintf("test -f %q && touch %q", summaryPath, hookRanAfterSummary)
	cfg.SelfReview = config.SelfReviewConfig{
		Enabled:               true,
		MaxIterations:         1,
		VerificationCommands:  []string{"echo ok"},
		VerificationTimeoutMS: 5000,
	}

	startFn, wsPath := captureWorkspacePath()
	var codingTurnDone bool
	var reviewTurnRan bool
	var stopCalledAfterReview bool
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				switch {
				case isSelfReviewTurnPrompt(params.Prompt):
					reviewTurnRan = true
					writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "pass", Summary: "looks good"})
				case !codingTurnDone:
					codingTurnDone = true
					writeStatusFile(t, wsPath(), "needs-human-review")
				}
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
			stopSessionFn: func(_ context.Context, _ domain.Session) error {
				stopCalledAfterReview = reviewTurnRan
				return nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), issue, nil, deps)
	result := ec.waitResult(t)

	if result.ExitKind != WorkerExitNormal {
		t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
	}
	if !stopCalledAfterReview {
		t.Error("StopSession was called before the last review turn ran, want after")
	}
	if _, err := os.Stat(hookRanAfterSummary); err != nil {
		t.Errorf("after_run hook did not observe the review summary already written: %v", err)
	}
}

func TestRunWorkerAttempt_TurnBudgetInPhaseNeedsHumanReview(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 2 // exhausted without any coding-turn signal
	cfg.SelfReview = config.SelfReviewConfig{
		Enabled:               true,
		MaxIterations:         1,
		VerificationCommands:  []string{"echo ok"},
		VerificationTimeoutMS: 5000,
	}

	startFn, wsPath := captureWorkspacePath()
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				if isSelfReviewTurnPrompt(params.Prompt) {
					writeStatusFile(t, wsPath(), "needs-human-review")
					writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "pass", Summary: "looks good"})
				}
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.SoftStop {
		t.Error("SoftStop = true, want false (turn-budget admission carries no reason)")
	}
	if result.SoftStopReason != "" {
		t.Errorf("SoftStopReason = %q, want empty", result.SoftStopReason)
	}
	if result.ReviewMetadata == nil {
		t.Fatal("ReviewMetadata = nil, want non-nil (the phase must have continued to a verdict)")
	}
	if result.ReviewMetadata.FinalVerdict != "pass" {
		t.Errorf("FinalVerdict = %q, want %q (the in-phase signal must not have aborted the phase)", result.ReviewMetadata.FinalVerdict, "pass")
	}

	statusPath := filepath.Join(result.WorkspacePath, ".sortie", "status")
	if _, err := os.Stat(statusPath); !os.IsNotExist(err) {
		t.Errorf("status file still present after an in-phase needs-human-review on the turn-budget path, want removed: err=%v", err)
	}
}

// TestRunWorkerAttempt_TurnBudgetInPhaseBlocked_BecomesSoftStop pins that
// an in-phase blocked signal on the agent.max_turns admission path
// becomes the run's soft-stop reason, not the ordinary completed-run
// disposition.
func TestRunWorkerAttempt_TurnBudgetInPhaseBlocked_BecomesSoftStop(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 2 // exhausted without any coding-turn signal
	cfg.SelfReview = config.SelfReviewConfig{
		Enabled:               true,
		MaxIterations:         1,
		VerificationCommands:  []string{"echo ok"},
		VerificationTimeoutMS: 5000,
	}

	startFn, wsPath := captureWorkspacePath()
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				if isSelfReviewTurnPrompt(params.Prompt) {
					writeStatusFile(t, wsPath(), "blocked")
				}
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if !result.SoftStop {
		t.Error("SoftStop = false, want true (an in-phase blocked on the turn-budget path must become the run's reason)")
	}
	if result.SoftStopReason != "blocked" {
		t.Errorf("SoftStopReason = %q, want %q", result.SoftStopReason, "blocked")
	}
	if result.ReviewMetadata == nil {
		t.Fatal("ReviewMetadata = nil, want non-nil")
	}
	if len(result.ReviewMetadata.Iterations) == 0 {
		t.Fatal("Iterations is empty, want the aborted iteration recorded")
	}
	last := result.ReviewMetadata.Iterations[len(result.ReviewMetadata.Iterations)-1]
	if !strings.Contains(last.VerdictParseError, "blocked") {
		t.Errorf("last iteration VerdictParseError = %q, want to name %q", last.VerdictParseError, "blocked")
	}

	statusPath := filepath.Join(result.WorkspacePath, ".sortie", "status")
	if _, err := os.Stat(statusPath); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("os.Stat(%q) error = %v, want fs.ErrNotExist", statusPath, err)
	}
}

func TestRunWorkerAttempt_AfterRunHookObservesConsumedBlockedStatus(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("after_run hook uses a shell test")
	}
	t.Parallel()

	tmpDir := t.TempDir()
	issue := workerTestIssue()
	wsRoot := filepath.Join(tmpDir, issue.Identifier)
	statusPath := filepath.Join(wsRoot, ".sortie", "status")
	hookObservedAbsent := filepath.Join(tmpDir, "hook_observed_absent")

	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 10
	cfg.Hooks.AfterRun = fmt.Sprintf("test ! -f %q && touch %q", statusPath, hookObservedAbsent)
	cfg.SelfReview = config.SelfReviewConfig{
		Enabled:               true,
		MaxIterations:         1,
		VerificationCommands:  []string{"echo ok"},
		VerificationTimeoutMS: 5000,
	}

	startFn, wsPath := captureWorkspacePath()
	var codingTurnDone bool
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				switch {
				case isSelfReviewTurnPrompt(params.Prompt):
					writeStatusFile(t, wsPath(), "blocked")
				case !codingTurnDone:
					codingTurnDone = true
					writeStatusFile(t, wsPath(), "needs-human-review")
				}
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), issue, nil, deps)
	result := ec.waitResult(t)

	if result.SoftStopReason != "blocked" {
		t.Errorf("SoftStopReason = %q, want %q", result.SoftStopReason, "blocked")
	}
	if _, err := os.Stat(hookObservedAbsent); err != nil {
		t.Errorf("after_run hook did not observe the status file as absent: %v", err)
	}
}

func TestRunWorkerAttempt_StatusSignalLogLines(t *testing.T) {
	t.Parallel()

	runWithSignal := func(t *testing.T, status string, selfReviewEnabled bool) string {
		t.Helper()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 5
		if selfReviewEnabled {
			cfg.SelfReview = config.SelfReviewConfig{
				Enabled:               true,
				MaxIterations:         1,
				VerificationCommands:  []string{"echo ok"},
				VerificationTimeoutMS: 5000,
			}
		}

		startFn, wsPath := captureWorkspacePath()
		var buf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		ec := newExitCapture()

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: startFn,
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					if isSelfReviewTurnPrompt(params.Prompt) {
						writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "pass", Summary: "ok"})
						return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
					}
					writeStatusFile(t, wsPath(), status)
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 logger,
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
		ec.waitResult(t)
		return buf.String()
	}

	t.Run("blocked_exits_without_phase", func(t *testing.T) {
		t.Parallel()
		output := runWithSignal(t, "blocked", false)

		if !strings.Contains(output, "agent signaled status, exiting worker") {
			t.Errorf("log output missing the exit line; got: %s", output)
		}
		if !strings.Contains(output, "status=blocked") {
			t.Errorf("log output missing status=blocked attribute; got: %s", output)
		}
		if !strings.Contains(output, "turns_completed=") {
			t.Errorf("log output missing turns_completed attribute; got: %s", output)
		}
	})

	t.Run("needs_human_review_disabled_exits_without_phase", func(t *testing.T) {
		t.Parallel()
		output := runWithSignal(t, "needs-human-review", false)

		if !strings.Contains(output, "agent signaled status, exiting worker") {
			t.Errorf("log output missing the exit line; got: %s", output)
		}
		if !strings.Contains(output, "status=needs-human-review") {
			t.Errorf("log output missing status=needs-human-review attribute; got: %s", output)
		}
	})

	t.Run("needs_human_review_enabled_enters_phase", func(t *testing.T) {
		t.Parallel()
		output := runWithSignal(t, "needs-human-review", true)

		if !strings.Contains(output, "agent signaled a status admitting self-review, entering the phase") {
			t.Errorf("log output missing the admission line; got: %s", output)
		}
		if strings.Contains(output, "agent signaled status, exiting worker") {
			t.Errorf("log output contains the exit line, want the admission line only; got: %s", output)
		}
		if !strings.Contains(output, "status=needs-human-review") {
			t.Errorf("log output missing status=needs-human-review attribute; got: %s", output)
		}
	})
}

// boundedTurnStubEventInterval is the fixed tick at which the turn from
// newBoundedTurnFn emits an event while it is still running.
const boundedTurnStubEventInterval = 10 * time.Millisecond

// newBoundedTurnFn returns a turn that emits an event each tick until ctx is
// done or waittest.HangGuard elapses. Only a turn deadline or a cancellation
// ends it earlier, so a missing one surfaces as a completed turn.
func newBoundedTurnFn() func(ctx context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
	return func(ctx context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
		ticker := time.NewTicker(boundedTurnStubEventInterval)
		defer ticker.Stop()
		timer := time.NewTimer(waittest.HangGuard)
		defer timer.Stop()

		for {
			select {
			case <-ctx.Done():
				return domain.TurnResult{}, ctx.Err()
			case <-timer.C:
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			case <-ticker.C:
				if params.OnEvent != nil {
					params.OnEvent(domain.AgentEvent{Type: domain.EventNotification, Timestamp: time.Now().UTC()})
				}
			}
		}
	}
}

func linesWithAttr(logOutput, key string) []string {
	var lines []string
	for line := range strings.SplitSeq(logOutput, "\n") {
		if strings.Contains(line, key+"=") {
			lines = append(lines, line)
		}
	}
	return lines
}

func TestRunWorkerAttempt_TurnTimeoutExpires(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.TurnTimeoutMS = 150
	cfg.Agent.StallTimeoutMS = 0
	cfg.Agent.MaxTurns = 1

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))

	runTurnFn := newBoundedTurnFn()
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter:         &mockTrackerAdapter{},
		AgentAdapter:           &mockAgentAdapter{runTurnFn: runTurnFn},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 logger,
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	var agentErr *domain.AgentError
	if !errors.As(result.Error, &agentErr) {
		t.Fatalf("result.Error = %v (%T), want *domain.AgentError", result.Error, result.Error)
	}
	if agentErr.Kind != domain.ErrTurnTimeout {
		t.Errorf("AgentError.Kind = %q, want %q", agentErr.Kind, domain.ErrTurnTimeout)
	}

	lines := linesWithAttr(logBuf.String(), "turn_timeout_ms")
	if len(lines) != 1 {
		t.Fatalf("WARN records carrying turn_timeout_ms = %d, want 1; log:\n%s", len(lines), logBuf.String())
	}
	if !strings.Contains(lines[0], "level=WARN") {
		t.Errorf("record = %q, want level=WARN", lines[0])
	}
	if !strings.Contains(lines[0], "turn_timeout_ms=150") {
		t.Errorf("record = %q, want turn_timeout_ms=150", lines[0])
	}
	if !strings.Contains(lines[0], "turn_number=1") {
		t.Errorf("record = %q, want turn_number=1", lines[0])
	}
}

func TestRunWorkerAttempt_TurnTimeoutSchedulesRetry(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.TurnTimeoutMS = 150
	cfg.Agent.StallTimeoutMS = 0
	cfg.Agent.MaxTurns = 1

	runTurnFn := newBoundedTurnFn()
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter:         &mockTrackerAdapter{},
		AgentAdapter:           &mockAgentAdapter{runTurnFn: runTurnFn},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.ExitKind != WorkerExitError {
		t.Fatalf("ExitKind = %q, want %q (a deadline placed on the worker context instead of the turn would yield %q and no retry entry)",
			result.ExitKind, WorkerExitError, WorkerExitCancelled)
	}

	store := &mockExitStore{}
	state := exitStateWithIssue(t, result.IssueID, "To Do")
	params := defaultExitParams(t, store)

	HandleWorkerExit(state, result, params)

	retryEntry, ok := state.RetryAttempts[result.IssueID]
	if !ok {
		t.Fatal("retry not scheduled after turn-timeout error exit")
	}
	if want := NextAttempt(nil); retryEntry.Attempt != want {
		t.Errorf("retry Attempt = %d, want %d", retryEntry.Attempt, want)
	}
}

func TestRunWorkerAttempt_CancellationNotReportedAsTimeout(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.TurnTimeoutMS = 60_000
	cfg.Agent.MaxTurns = 1

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))

	boundedTurn := newBoundedTurnFn()
	entered := make(chan struct{})
	runTurnFn := func(ctx context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
		close(entered)
		return boundedTurn(ctx, session, params)
	}
	ec := newExitCapture()
	ctx, cancel := context.WithCancel(waittest.Context(t))

	deps := WorkerDeps{
		TrackerAdapter:         &mockTrackerAdapter{},
		AgentAdapter:           &mockAgentAdapter{runTurnFn: runTurnFn},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 logger,
	}

	go func() {
		select {
		case <-entered:
			cancel()
		case <-ctx.Done():
		}
	}()

	RunWorkerAttempt(ctx, workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.ExitKind != WorkerExitCancelled {
		t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitCancelled)
	}
	var agentErr *domain.AgentError
	if errors.As(result.Error, &agentErr) && agentErr.Kind == domain.ErrTurnTimeout {
		t.Errorf("result.Error classified as turn_timeout on a plain cancellation: %v", result.Error)
	}
	if lines := linesWithAttr(logBuf.String(), "turn_timeout_ms"); len(lines) != 0 {
		t.Errorf("WARN records carrying turn_timeout_ms = %v, want none on a cancellation", lines)
	}
}

func statesToDo(ids []string) map[string]string {
	states := make(map[string]string, len(ids))
	for _, id := range ids {
		states[id] = "To Do"
	}
	return states
}

func runWorkerForResult(t *testing.T, ctx context.Context, cfg config.ServiceConfig, tracker domain.TrackerAdapter, agent domain.AgentAdapter) WorkerResult {
	t.Helper()

	ec := newExitCapture()
	RunWorkerAttempt(ctx, workerTestIssue(), nil, WorkerDeps{
		TrackerAdapter:         tracker,
		AgentAdapter:           agent,
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	})
	return ec.waitResult(t)
}

func TestRunWorkerAttempt_TurnLoopCancellationCheck(t *testing.T) {
	t.Parallel()

	cfg := defaultWorkerConfig(t.TempDir())
	cfg.Agent.MaxTurns = 2

	ctx, cancel := context.WithCancel(context.Background())
	var runTurnCalls atomic.Int32
	tracker := &mockTrackerAdapter{fetchStatesFn: func(_ context.Context, ids []string) (map[string]string, error) {
		cancel()
		return statesToDo(ids), nil
	}}
	agent := &mockAgentAdapter{runTurnFn: func(_ context.Context, session domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
		runTurnCalls.Add(1)
		return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
	}}

	result := runWorkerForResult(t, ctx, cfg, tracker, agent)

	if result.ExitKind != WorkerExitCancelled {
		t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitCancelled)
	}
	if got := runTurnCalls.Load(); got != 1 {
		t.Errorf("RunTurn called %d times, want 1 (the loop-top check must stop the second iteration before it starts)", got)
	}
}

func TestRunWorkerAttempt_PostTurnRefreshUsesRunContext(t *testing.T) {
	t.Parallel()

	cfg := defaultWorkerConfig(t.TempDir())
	cfg.Agent.MaxTurns = 1

	runCtx := context.Background()
	workerCtx, cancelWorker := context.WithCancelCause(runCtx)
	ctx := withRunContext(workerCtx, runCtx)

	tracker := &mockTrackerAdapter{fetchStatesFn: func(refreshCtx context.Context, ids []string) (map[string]string, error) {
		cancelWorker(errCeilingStop)
		if refreshCtx.Err() != nil {
			return nil, refreshCtx.Err()
		}
		return statesToDo(ids), nil
	}}

	result := runWorkerForResult(t, ctx, cfg, tracker, &mockAgentAdapter{})

	if result.ExitKind != WorkerExitNormal {
		t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
	}
	if result.StoppedByCeiling {
		t.Error("StoppedByCeiling = true, want false")
	}
}

func TestRunWorkerAttempt_TurnFailureStaysFailureDespiteCeilingDuringTeardown(t *testing.T) {
	t.Parallel()

	cfg := defaultWorkerConfig(t.TempDir())
	cfg.Agent.MaxTurns = 1

	ctx, cancel := context.WithCancelCause(context.Background())
	turnErr := errors.New("turn boom")
	agent := &mockAgentAdapter{
		runTurnFn: func(_ context.Context, _ domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
			return domain.TurnResult{}, turnErr
		},
		stopSessionFn: func(_ context.Context, _ domain.Session) error {
			cancel(errCeilingStop)
			return nil
		},
	}

	result := runWorkerForResult(t, ctx, cfg, &mockTrackerAdapter{}, agent)

	if result.ExitKind != WorkerExitError {
		t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitError)
	}
	if result.StoppedByCeiling {
		t.Error("StoppedByCeiling = true, want false: the turn failed on its own before the teardown's cancellation")
	}
	if !errors.Is(result.Error, turnErr) {
		t.Errorf("Error = %v, want it to wrap %v", result.Error, turnErr)
	}
}

func TestRunWorkerAttempt_CancellationCausePriority(t *testing.T) {
	t.Parallel()

	cfg := defaultWorkerConfig(t.TempDir())
	cfg.Agent.MaxTurns = 1

	runCtx, cancelRun := context.WithCancel(context.Background())
	workerCtx, cancelCeiling := context.WithCancelCause(runCtx)
	ctx := withRunContext(workerCtx, runCtx)

	tracker := &mockTrackerAdapter{fetchStatesFn: func(_ context.Context, _ []string) (map[string]string, error) {
		cancelRun()
		cancelCeiling(errCeilingStop)
		return nil, errors.New("refresh failed")
	}}

	result := runWorkerForResult(t, ctx, cfg, tracker, &mockAgentAdapter{})

	if result.ExitKind != WorkerExitCancelled {
		t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitCancelled)
	}
	if result.StoppedByCeiling {
		t.Error("StoppedByCeiling = true, want false: the run context was cancelled before the stop request")
	}
}

func TestRunWorkerAttempt_SelfReviewCeilingAttribution(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name               string
		cancelDuringCoding bool
		cancelCause        error
		wantExitKind       WorkerExitKind
		wantAttributed     bool
	}{
		{name: "ceiling during the last coding turn keeps the phase from starting", cancelDuringCoding: true, cancelCause: errCeilingStop, wantExitKind: WorkerExitCancelled, wantAttributed: true},
		{name: "a non-ceiling cancellation cuts the review turn short and exits normal", cancelCause: errors.New("shutdown"), wantExitKind: WorkerExitNormal},
		{name: "the ceiling cancellation cuts the review turn short and records an attributed cancellation", cancelCause: errCeilingStop, wantExitKind: WorkerExitCancelled, wantAttributed: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := defaultWorkerConfig(t.TempDir())
			cfg.Agent.MaxTurns = 1
			cfg.SelfReview = config.SelfReviewConfig{Enabled: true, MaxIterations: 2}

			ctx, cancel := context.WithCancelCause(context.Background())
			calls := 0
			agent := &mockAgentAdapter{runTurnFn: func(turnCtx context.Context, session domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
				calls++
				if calls == 1 {
					if tt.cancelDuringCoding {
						cancel(tt.cancelCause)
					}
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				}
				cancel(tt.cancelCause)
				return domain.TurnResult{}, turnCtx.Err()
			}}

			result := runWorkerForResult(t, ctx, cfg, &mockTrackerAdapter{}, agent)

			if result.ExitKind != tt.wantExitKind {
				t.Fatalf("ExitKind = %q, want %q", result.ExitKind, tt.wantExitKind)
			}
			if result.StoppedByCeiling != tt.wantAttributed {
				t.Errorf("StoppedByCeiling = %v, want %v", result.StoppedByCeiling, tt.wantAttributed)
			}
			if tt.wantAttributed && !tt.cancelDuringCoding && result.ReviewMetadata == nil {
				t.Error("ReviewMetadata = nil, want the phase's partial record to survive the ceiling exit")
			}
		})
	}
}

func TestRunWorkerAttempt_SelfReviewPassVerdictThenCeilingStopExitsNormal(t *testing.T) {
	t.Parallel()

	cfg := defaultWorkerConfig(t.TempDir())
	cfg.Agent.MaxTurns = 1
	cfg.SelfReview = config.SelfReviewConfig{Enabled: true, MaxIterations: 2}

	ctx, cancel := context.WithCancelCause(context.Background())
	startFn, wsPath := captureWorkspacePath()
	agent := &mockAgentAdapter{
		startSessionFn: startFn,
		runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
			if isSelfReviewTurnPrompt(params.Prompt) {
				writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "pass", Summary: "looks good"})
				cancel(errCeilingStop)
			}
			return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
		},
	}

	result := runWorkerForResult(t, ctx, cfg, &mockTrackerAdapter{}, agent)

	if result.ExitKind != WorkerExitNormal {
		t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
	}
	if result.StoppedByCeiling {
		t.Error("StoppedByCeiling = true, want false: the phase ended on its own before the stop request was read")
	}
	if result.ReviewMetadata == nil || result.ReviewMetadata.FinalVerdict != "pass" {
		t.Errorf("ReviewMetadata.FinalVerdict = %v, want %q", result.ReviewMetadata, "pass")
	}
}

func TestRunWorkerAttempt_TurnTimeoutTeardownIgnoresReadTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("after_run hook uses touch command")
	}
	t.Parallel()

	tmpDir := t.TempDir()
	markerPath := filepath.Join(tmpDir, "after_run_marker")

	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.TurnTimeoutMS = 150
	// stopSessionDeadline no longer reads agent.read_timeout_ms at all,
	// so a value well above the deadline it derives from
	// agent.stop_grace_ms must not reach the caller.
	cfg.Agent.ReadTimeoutMS = 25000
	cfg.Agent.StallTimeoutMS = 0
	cfg.Agent.MaxTurns = 1
	cfg.Hooks.AfterRun = fmt.Sprintf("touch %s", markerPath)

	runTurnFn := newBoundedTurnFn()
	ec := newExitCapture()

	// The context itself must be inspected inside the StopSession call:
	// stopSessionBestEffort's own deferred cancel fires as soon as the
	// call returns, so a context object captured here and inspected only
	// after RunWorkerAttempt returns would always read back canceled.
	var (
		stopCalledMu    sync.Mutex
		stopCalled      bool
		stopErrAtCall   error
		stopDeadline    time.Time
		stopHadDeadline bool
	)

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			runTurnFn: runTurnFn,
			stopSessionFn: func(ctx context.Context, _ domain.Session) error {
				stopCalledMu.Lock()
				stopCalled = true
				stopErrAtCall = ctx.Err()
				stopDeadline, stopHadDeadline = ctx.Deadline()
				stopCalledMu.Unlock()
				return nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	ec.waitResult(t)

	stopCalledMu.Lock()
	called, errAtCall, deadline, hadDeadline := stopCalled, stopErrAtCall, stopDeadline, stopHadDeadline
	stopCalledMu.Unlock()

	if !called {
		t.Fatal("StopSession was never called")
	}
	if errAtCall != nil {
		t.Errorf("StopSession context already done at call time: %v, want live", errAtCall)
	}
	if !hadDeadline {
		t.Fatal("StopSession context has no deadline")
	}
	wantDeadline := stopSessionDeadline(cfg)
	if remaining := time.Until(deadline); remaining <= wantDeadline-2*time.Second || remaining > wantDeadline {
		t.Errorf("StopSession context deadline = %v from now, want in (%v, %v], derived from agent.stop_grace_ms rather than agent.read_timeout_ms=25000", remaining, wantDeadline-2*time.Second, wantDeadline)
	}

	if _, err := os.Stat(markerPath); err != nil {
		t.Errorf("after_run marker file not found: %v (teardown must still run after a turn timeout)", err)
	}
}

func TestRunWorkerAttempt_NonPositiveTurnTimeoutSubstitutesDefault(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		value int
	}{
		{name: "zero", value: 0},
		{name: "negative", value: -1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tmpDir := t.TempDir()
			cfg := defaultWorkerConfig(tmpDir)
			cfg.Agent.TurnTimeoutMS = tt.value
			cfg.Agent.MaxTurns = 1

			var logBuf bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logBuf, nil))
			ec := newExitCapture()

			deps := WorkerDeps{
				TrackerAdapter:         &mockTrackerAdapter{},
				AgentAdapter:           &mockAgentAdapter{},
				ConfigFunc:             func() config.ServiceConfig { return cfg },
				PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
				OnEvent:                func(_ string, _ domain.AgentEvent) {},
				OnExit:                 ec.onExit,
				Logger:                 logger,
			}

			RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
			result := ec.waitResult(t)

			if result.ExitKind != WorkerExitNormal {
				t.Fatalf("ExitKind = %q, want %q (a non-positive bound must still bound the turn at the package default, not skip it)",
					result.ExitKind, WorkerExitNormal)
			}

			lines := linesWithAttr(logBuf.String(), "configured_turn_timeout_ms")
			if len(lines) != 1 {
				t.Fatalf("WARN records carrying configured_turn_timeout_ms = %d, want 1; log:\n%s", len(lines), logBuf.String())
			}
			if want := fmt.Sprintf("configured_turn_timeout_ms=%d", tt.value); !strings.Contains(lines[0], want) {
				t.Errorf("record = %q, want it to contain %q", lines[0], want)
			}
		})
	}
}

func TestRunWorkerAttempt_SelfReviewTurnTimeoutFailsAttempt(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.TurnTimeoutMS = 150
	cfg.Agent.StallTimeoutMS = 0
	cfg.Agent.MaxTurns = 1
	cfg.Tracker.HandoffState = "Human Review"
	cfg.SelfReview = config.SelfReviewConfig{
		Enabled:               true,
		MaxIterations:         2,
		VerificationCommands:  []string{"echo ok"},
		VerificationTimeoutMS: 5000,
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))

	reviewTurnFn := newBoundedTurnFn()
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			runTurnFn: func(ctx context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				if isSelfReviewTurnPrompt(params.Prompt) {
					return reviewTurnFn(ctx, session, params)
				}
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 logger,
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	var agentErr *domain.AgentError
	if !errors.As(result.Error, &agentErr) {
		t.Fatalf("result.Error = %v (%T), want *domain.AgentError", result.Error, result.Error)
	}
	if agentErr.Kind != domain.ErrTurnTimeout {
		t.Errorf("AgentError.Kind = %q, want %q", agentErr.Kind, domain.ErrTurnTimeout)
	}
	if result.ExitKind != WorkerExitError {
		t.Errorf("ExitKind = %q, want %q (a self-review turn expiry must fail the attempt, not degrade it)", result.ExitKind, WorkerExitError)
	}
	if !strings.Contains(result.Error.Error(), "iteration 1") {
		t.Errorf("error text = %q, want it to name iteration 1", result.Error.Error())
	}
	if !strings.Contains(result.Error.Error(), "review turn") {
		t.Errorf("error text = %q, want it to name the review turn", result.Error.Error())
	}
	if result.ReviewMetadata == nil {
		t.Fatal("ReviewMetadata is nil, want non-nil")
	}

	store := &mockExitStore{}
	tracker := &mockTrackerAdapter{}
	state := exitStateWithIssue(t, result.IssueID, "To Do")
	params := handoffEvidenceExitParams(t, store, tracker, &domain.NoopMetrics{})
	params.Router = routerWithComments(params.TrackerAdapter, config.TrackerCommentsConfig{OnFailure: true})

	HandleWorkerExit(state, result, params)
	state.TrackerOpsWg.Wait()

	if len(tracker.commentCalls) != 1 {
		t.Errorf("commentCalls = %v, want exactly 1 failure comment", tracker.commentCalls)
	}
	if len(tracker.transitionCalls) != 0 {
		t.Errorf("transitionCalls = %v, want 0 (no handoff attempted on a phase failure exit, even with handoff_state configured)", tracker.transitionCalls)
	}

	lines := linesWithAttr(logBuf.String(), "turn_timeout_ms")
	if len(lines) != 1 {
		t.Fatalf("WARN records carrying turn_timeout_ms = %d, want 1; log:\n%s", len(lines), logBuf.String())
	}
	if !strings.Contains(lines[0], "level=WARN") {
		t.Errorf("record = %q, want level=WARN", lines[0])
	}
	if !strings.Contains(lines[0], "iteration=1") {
		t.Errorf("record = %q, want iteration=1", lines[0])
	}
	if !strings.Contains(lines[0], "review_turn=review") {
		t.Errorf("record = %q, want review_turn=review", lines[0])
	}
	if strings.Contains(lines[0], "turn_number=") {
		t.Errorf("record = %q, want no turn_number attribute for a phase-turn expiry", lines[0])
	}
}

func TestRunWorkerAttempt_SelfReviewNonTimeoutTurnErrorStillExitsNormal(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 1
	cfg.SelfReview = config.SelfReviewConfig{
		Enabled:               true,
		MaxIterations:         2,
		VerificationCommands:  []string{"echo ok"},
		VerificationTimeoutMS: 5000,
	}

	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				if isSelfReviewTurnPrompt(params.Prompt) {
					return domain.TurnResult{}, fmt.Errorf("simulated turn error")
				}
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.ExitKind != WorkerExitNormal {
		t.Errorf("ExitKind = %q, want %q (a non-timeout phase turn error must not fail the attempt)", result.ExitKind, WorkerExitNormal)
	}
	if result.Error != nil {
		t.Errorf("result.Error = %v, want nil on a normal exit", result.Error)
	}
}

func TestRunWorkerAttempt_TurnTimeoutBoundIsAttemptStartSnapshot(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	baseCfg := defaultWorkerConfig(tmpDir)
	baseCfg.Agent.MaxTurns = 1
	baseCfg.SelfReview = config.SelfReviewConfig{
		Enabled:               true,
		MaxIterations:         1,
		VerificationCommands:  []string{"echo ok"},
		VerificationTimeoutMS: 5000,
	}

	const attemptStartBoundMS = 10_000 // T
	const postSwitchBoundMS = 100      // U

	var useSecondConfig atomic.Bool
	configFunc := func() config.ServiceConfig {
		cfg := baseCfg
		if useSecondConfig.Load() {
			cfg.Agent.TurnTimeoutMS = postSwitchBoundMS
		} else {
			cfg.Agent.TurnTimeoutMS = attemptStartBoundMS
		}
		return cfg
	}

	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				if isSelfReviewTurnPrompt(params.Prompt) {
					// Between U (100ms) and T (10s): correct under T, expires under U.
					time.Sleep(300 * time.Millisecond)
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				}
				// The primary-loop coding turn: flip the switch after this
				// turn's own work is done but before returning, so the
				// phase's later reviewCfg := deps.ConfigFunc() read has
				// already observed the flip by the time it runs.
				useSecondConfig.Store(true)
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             configFunc,
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.ExitKind != WorkerExitNormal {
		t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
	}
	if result.Error != nil {
		t.Errorf("result.Error = %v, want nil (the self-review turn must be bounded by the attempt-start T, not a later re-read of U)", result.Error)
	}
}

func TestRunBoundedTurn_ExpiryOutcomes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		result         domain.TurnResult
		wantTimeout    bool
		wantExitReason domain.AgentEventType
	}{
		{
			name:           "a cancellation reported with a nil error is turn_timeout",
			result:         domain.TurnResult{ExitReason: domain.EventTurnCancelled},
			wantTimeout:    true,
			wantExitReason: domain.EventTurnCancelled,
		},
		{
			name:           "a completed turn delivered after the deadline stands",
			result:         domain.TurnResult{ExitReason: domain.EventTurnCompleted},
			wantTimeout:    false,
			wantExitReason: domain.EventTurnCompleted,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			adapter := &mockAgentAdapter{
				runTurnFn: func(ctx context.Context, _ domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
					<-ctx.Done()
					return tt.result, nil
				},
			}

			result, err := runBoundedTurn(
				context.Background(),
				adapter,
				domain.Session{ID: "sess"},
				domain.RunTurnParams{},
				50,
				discardLogger(),
			)

			if !tt.wantTimeout {
				if err != nil {
					t.Fatalf("runBoundedTurn() error = %v, want nil", err)
				}
				if result.ExitReason != tt.wantExitReason {
					t.Errorf("TurnResult.ExitReason = %q, want %q", result.ExitReason, tt.wantExitReason)
				}
				return
			}
			var agentErr *domain.AgentError
			if !errors.As(err, &agentErr) {
				t.Fatalf("err = %v (%T), want *domain.AgentError", err, err)
			}
			if agentErr.Kind != domain.ErrTurnTimeout {
				t.Errorf("AgentError.Kind = %q, want %q", agentErr.Kind, domain.ErrTurnTimeout)
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("err = %v, want the deadline substituted as the wrapped cause", err)
			}
		})
	}
}

func TestRunWorkerAttempt_AdmissionParity(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		modify       func(cfg *config.ServiceConfig, deps *WorkerDeps)
		wantAdmitted bool
	}{
		{
			name:         "enabled, active state, driving posture admits",
			modify:       func(_ *config.ServiceConfig, _ *WorkerDeps) {},
			wantAdmitted: true,
		},
		{
			name: "self_review disabled skips",
			modify: func(cfg *config.ServiceConfig, _ *WorkerDeps) {
				cfg.SelfReview.Enabled = false
			},
			wantAdmitted: false,
		},
		{
			name: "inactive issue state skips",
			modify: func(cfg *config.ServiceConfig, _ *WorkerDeps) {
				cfg.Tracker.ActiveStates = []string{"Somewhere Else"}
			},
			wantAdmitted: false,
		},
		{
			name: "posture that does not drive issue state skips",
			modify: func(_ *config.ServiceConfig, deps *WorkerDeps) {
				deps.Posture = PostureReview
			},
			wantAdmitted: false,
		},
	}

	for _, signal := range []string{"needs-human-review", "no-change-needed"} {
		for _, tc := range cases {
			t.Run(signal+"/"+tc.name, func(t *testing.T) {
				t.Parallel()

				tmpDir := t.TempDir()
				cfg := defaultWorkerConfig(tmpDir)
				cfg.Agent.MaxTurns = 10
				cfg.SelfReview = config.SelfReviewConfig{
					Enabled:               true,
					MaxIterations:         1,
					VerificationCommands:  []string{"echo ok"},
					VerificationTimeoutMS: 5000,
				}

				startFn, wsPath := captureWorkspacePath()
				ec := newExitCapture()

				deps := WorkerDeps{
					TrackerAdapter: &mockTrackerAdapter{},
					AgentAdapter: &mockAgentAdapter{
						startSessionFn: startFn,
						runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
							switch {
							case isSelfReviewTurnPrompt(params.Prompt):
								writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "pass", Summary: "looks good"})
							case !isSelfReviewFixPrompt(params.Prompt):
								writeStatusFile(t, wsPath(), signal)
							}
							return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
						},
					},
					ConfigFunc:             func() config.ServiceConfig { return cfg },
					PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
					OnEvent:                func(_ string, _ domain.AgentEvent) {},
					OnExit:                 ec.onExit,
					Logger:                 discardLogger(),
				}
				tc.modify(&cfg, &deps)

				RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
				result := ec.waitResult(t)

				statusPath := filepath.Join(result.WorkspacePath, ".sortie", "status")
				if tc.wantAdmitted {
					if result.ReviewMetadata == nil {
						t.Fatal("ReviewMetadata = nil, want non-nil (the phase must have run)")
					}
					if _, err := os.Stat(statusPath); !os.IsNotExist(err) {
						t.Errorf("status file still present after admission to the phase, want removed: err=%v", err)
					}
					return
				}
				if result.ReviewMetadata != nil {
					t.Error("ReviewMetadata != nil, want nil (the phase must not have run)")
				}
				if result.SoftStopReason != signal {
					t.Errorf("SoftStopReason = %q, want %q (unadmitted run keeps the signal as its soft-stop reason)", result.SoftStopReason, signal)
				}
				if data, err := os.ReadFile(statusPath); err != nil || strings.TrimSpace(string(data)) != signal { //nolint:gosec // test-controlled path
					t.Errorf("status file content = (err=%v) %q, want %q (present at teardown for a run that did not enter the phase)", err, data, signal)
				}
			})
		}
	}
}

func TestRunWorkerAttempt_AdmissionLogRecord(t *testing.T) {
	t.Parallel()

	for _, signal := range []string{"needs-human-review", "no-change-needed"} {
		t.Run(signal, func(t *testing.T) {
			t.Parallel()

			tmpDir := t.TempDir()
			cfg := defaultWorkerConfig(tmpDir)
			cfg.Agent.MaxTurns = 10
			cfg.SelfReview = config.SelfReviewConfig{
				Enabled:               true,
				MaxIterations:         1,
				VerificationCommands:  []string{"echo ok"},
				VerificationTimeoutMS: 5000,
			}

			startFn, wsPath := captureWorkspacePath()
			ec := newExitCapture()
			var logs bytes.Buffer

			deps := WorkerDeps{
				TrackerAdapter: &mockTrackerAdapter{},
				AgentAdapter: &mockAgentAdapter{
					startSessionFn: startFn,
					runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
						switch {
						case isSelfReviewTurnPrompt(params.Prompt):
							writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "pass", Summary: "looks good"})
						case !isSelfReviewFixPrompt(params.Prompt):
							writeStatusFile(t, wsPath(), signal)
						}
						return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
					},
				},
				ConfigFunc:             func() config.ServiceConfig { return cfg },
				PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
				OnEvent:                func(_ string, _ domain.AgentEvent) {},
				OnExit:                 ec.onExit,
				Logger:                 slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
			}

			RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
			ec.waitResult(t)

			output := logs.String()
			if !strings.Contains(output, "agent signaled a status admitting self-review, entering the phase") {
				t.Errorf("log output missing the admission record\ngot: %s", output)
			}
			if !strings.Contains(output, "status="+signal) {
				t.Errorf("log output missing status=%s\ngot: %s", signal, output)
			}
			if strings.Contains(output, "signaled completion") {
				t.Errorf("log output asserts completion for a run that may not have completed\ngot: %s", output)
			}
		})
	}
}

func TestRetractUnconfirmedNoChangeDeclaration(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		pending    string
		reviewMeta *domain.ReviewMetadata
		want       string
		wantLog    string
	}{
		{
			name:    "different pending reason passes through unchanged",
			pending: "blocked",
			reviewMeta: &domain.ReviewMetadata{
				TotalIterations: 5, FinalVerdict: "iterate",
			},
			want: "blocked",
		},
		{
			name:       "phase did not run passes through unchanged",
			pending:    "no-change-needed",
			reviewMeta: nil,
			want:       "no-change-needed",
		},
		{
			name:    "one iteration, pass, no verification commands stands",
			pending: "no-change-needed",
			reviewMeta: &domain.ReviewMetadata{
				TotalIterations: 1,
				FinalVerdict:    "pass",
				Iterations:      []domain.ReviewIterationRecord{{Iteration: 1, Verdict: "pass"}},
			},
			want: "no-change-needed",
		},
		{
			name:    "one iteration, pass, one command exits zero stands",
			pending: "no-change-needed",
			reviewMeta: &domain.ReviewMetadata{
				TotalIterations: 1,
				FinalVerdict:    "pass",
				Iterations: []domain.ReviewIterationRecord{{
					Iteration:           1,
					Verdict:             "pass",
					VerificationResults: []domain.VerificationResult{{Command: "go test ./...", ExitCode: 0}},
				}},
			},
			want: "no-change-needed",
		},
		{
			name:    "one command exits non-zero retracts",
			pending: "no-change-needed",
			reviewMeta: &domain.ReviewMetadata{
				TotalIterations: 1,
				FinalVerdict:    "pass",
				Iterations: []domain.ReviewIterationRecord{{
					Iteration:           1,
					Verdict:             "pass",
					VerificationResults: []domain.VerificationResult{{Command: "go test ./...", ExitCode: 1}},
				}},
			},
			want:    "",
			wantLog: `cause=verification command="go test ./..." exit_code=1 timed_out=false`,
		},
		{
			name:    "one command times out retracts",
			pending: "no-change-needed",
			reviewMeta: &domain.ReviewMetadata{
				TotalIterations: 1,
				FinalVerdict:    "pass",
				Iterations: []domain.ReviewIterationRecord{{
					Iteration:           1,
					Verdict:             "pass",
					VerificationResults: []domain.VerificationResult{{Command: "go test ./...", ExitCode: -1, TimedOut: true}},
				}},
			},
			want:    "",
			wantLog: `cause=verification command="go test ./..." exit_code=-1 timed_out=true`,
		},
		{
			name:    "one command cannot start retracts",
			pending: "no-change-needed",
			reviewMeta: &domain.ReviewMetadata{
				TotalIterations: 1,
				FinalVerdict:    "pass",
				Iterations: []domain.ReviewIterationRecord{{
					Iteration: 1,
					Verdict:   "pass",
					VerificationResults: []domain.VerificationResult{{
						Command: "nonexistent-binary", ExitCode: -1, TimedOut: false, ExecutionError: "exec: not found",
					}},
				}},
			},
			want:    "",
			wantLog: `cause=verification command=nonexistent-binary exit_code=-1 timed_out=false`,
		},
		{
			name:    "two recorded iterations with every command passing retracts (fix-turn case)",
			pending: "no-change-needed",
			reviewMeta: &domain.ReviewMetadata{
				TotalIterations: 2,
				FinalVerdict:    "pass",
				Iterations: []domain.ReviewIterationRecord{
					{Iteration: 1, Verdict: "iterate"},
					{Iteration: 2, Verdict: "pass"},
				},
			},
			want:    "",
			wantLog: `cause=phase_unconfirmed iterations=2 final_verdict=pass`,
		},
		{
			name:    "one iteration ending iterate retracts",
			pending: "no-change-needed",
			reviewMeta: &domain.ReviewMetadata{
				TotalIterations: 1,
				FinalVerdict:    "iterate",
				Iterations:      []domain.ReviewIterationRecord{{Iteration: 1, Verdict: "iterate"}},
			},
			want:    "",
			wantLog: `cause=phase_unconfirmed iterations=1 final_verdict=iterate`,
		},
		{
			name:    "one iteration with no verdict retracts",
			pending: "no-change-needed",
			reviewMeta: &domain.ReviewMetadata{
				TotalIterations: 1,
				FinalVerdict:    "",
				Iterations:      []domain.ReviewIterationRecord{{Iteration: 1, Verdict: ""}},
			},
			want:    "",
			wantLog: `cause=phase_unconfirmed iterations=1 final_verdict=""`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))

			got := retractUnconfirmedNoChangeDeclaration(tt.pending, tt.reviewMeta, logger)

			if got != tt.want {
				t.Errorf("retractUnconfirmedNoChangeDeclaration(%q, %+v) = %q, want %q", tt.pending, tt.reviewMeta, got, tt.want)
			}
			if tt.wantLog != "" && !strings.Contains(logs.String(), tt.wantLog) {
				t.Errorf("log output missing %q\ngot: %s", tt.wantLog, logs.String())
			}
			if tt.wantLog == "" && strings.Contains(logs.String(), "no-change declaration retracted") {
				t.Errorf("log output unexpectedly retracted a standing declaration\ngot: %s", logs.String())
			}
		})
	}
}

func TestRunWorkerAttempt_NoChangeSignalRetractedOnFailingVerification(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 10
	cfg.SelfReview = config.SelfReviewConfig{
		Enabled:               true,
		MaxIterations:         1,
		VerificationCommands:  []string{"exit 1"},
		VerificationTimeoutMS: 5000,
	}

	startFn, wsPath := captureWorkspacePath()
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				switch {
				case isSelfReviewTurnPrompt(params.Prompt):
					writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "pass", Summary: "looks good"})
				case !isSelfReviewFixPrompt(params.Prompt):
					writeStatusFile(t, wsPath(), "no-change-needed")
				}
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.SoftStop {
		t.Error("SoftStop = true, want false (a failing verification command retracts the declaration)")
	}
	if result.SoftStopReason != "" {
		t.Errorf("SoftStopReason = %q, want empty", result.SoftStopReason)
	}
	if result.ReviewMetadata == nil {
		t.Fatal("ReviewMetadata = nil, want non-nil (the phase must have run)")
	}
}

func TestRunWorkerAttempt_NoChangeSignalRetractionYieldsToBlocked(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 10
	cfg.SelfReview = config.SelfReviewConfig{
		Enabled:               true,
		MaxIterations:         1,
		VerificationCommands:  []string{"echo ok"},
		VerificationTimeoutMS: 5000,
	}

	startFn, wsPath := captureWorkspacePath()
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				switch {
				case isSelfReviewTurnPrompt(params.Prompt):
					writeStatusFile(t, wsPath(), "blocked")
				case !isSelfReviewFixPrompt(params.Prompt):
					writeStatusFile(t, wsPath(), "no-change-needed")
				}
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.SoftStopReason != "blocked" {
		t.Errorf("SoftStopReason = %q, want %q (blocked wins over a declaration read earlier in the phase)", result.SoftStopReason, "blocked")
	}
}

func TestRunWorkerAttempt_TurnBudgetInPhaseNoChangeNeeded(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 2 // exhausted without any coding-turn signal
	cfg.SelfReview = config.SelfReviewConfig{
		Enabled:               true,
		MaxIterations:         2, // room for a fix turn before the cap
		VerificationCommands:  []string{"echo ok"},
		VerificationTimeoutMS: 5000,
	}

	startFn, wsPath := captureWorkspacePath()
	var reviewTurnCalls int
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				switch {
				case isSelfReviewFixPrompt(params.Prompt):
					writeStatusFile(t, wsPath(), "no-change-needed")
				case isSelfReviewTurnPrompt(params.Prompt):
					reviewTurnCalls++
					if reviewTurnCalls == 1 {
						writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "iterate", Summary: "needs fix"})
					} else {
						writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "pass", Summary: "looks good"})
					}
				}
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.SoftStop {
		t.Error("SoftStop = true, want false (an in-phase declaration is consumed and ignored, not promoted to the run's reason)")
	}
	if result.SoftStopReason != "" {
		t.Errorf("SoftStopReason = %q, want empty", result.SoftStopReason)
	}
	if result.ReviewMetadata == nil {
		t.Fatal("ReviewMetadata = nil, want non-nil (the phase must have continued to a verdict)")
	}
	if result.ReviewMetadata.FinalVerdict != "pass" {
		t.Errorf("FinalVerdict = %q, want %q (the in-phase declaration must not have aborted the phase)", result.ReviewMetadata.FinalVerdict, "pass")
	}

	statusPath := filepath.Join(result.WorkspacePath, ".sortie", "status")
	if _, err := os.Stat(statusPath); !os.IsNotExist(err) {
		t.Errorf("status file still present after an in-phase no-change-needed declaration, want removed: err=%v", err)
	}
}

// TestStopGraceDefaultMatchesBuiltIn pins the invariant the two layers
// cannot state to each other: the config layer defaults
// agent.stop_grace_ms to a literal because it must not import the
// package owning the built-in grace, so only this test, importing both,
// catches a drift between them.
func TestStopGraceDefaultMatchesBuiltIn(t *testing.T) {
	t.Parallel()

	cfg, err := config.NewServiceConfig(map[string]any{
		"agent": map[string]any{"kind": "mock"},
	})
	if err != nil {
		t.Fatalf("config.NewServiceConfig() = %v, want nil", err)
	}
	got := time.Duration(cfg.Agent.StopGraceMS) * time.Millisecond
	if got != procutil.DefaultStopGrace {
		t.Errorf("agent.stop_grace_ms default = %v, want %v (procutil.DefaultStopGrace)", got, procutil.DefaultStopGrace)
	}
}

func TestRunWorkerAttempt_StateFileMeasuresResultUsageWithoutFlag(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 1

	startFn, wsPath := captureWorkspacePath()
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, session domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
				return domain.TurnResult{
					SessionID:  session.ID,
					ExitReason: domain.EventTurnCompleted,
					Usage:      domain.TokenUsage{InputTokens: 500, OutputTokens: 100, TotalTokens: 600},
					// UsageMeasured deliberately left false.
				}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
		WorkflowPath:           "/fake/WORKFLOW.md",
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

	result := ec.waitResult(t)
	if result.ExitKind != WorkerExitNormal {
		t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
	}
	if !result.UsageMeasured {
		t.Error("WorkerResult.UsageMeasured = false, want true when the result carried a figure")
	}

	got := readWorkerStateFile(t, wsPath())
	if !got.TokensMeasured {
		t.Error("TokensMeasured = false, want true")
	}
	if got.TotalTokens == nil {
		t.Fatal("TotalTokens = nil, want the figure the result carried")
	}
	if *got.TotalTokens != 600 {
		t.Errorf("TotalTokens = %d, want 600", *got.TotalTokens)
	}
}

func TestRunWorkerAttempt_StateFileCarriesResultOnlyMeasurement(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 1

	startFn, wsPath := captureWorkspacePath()
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, session domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
				// No event at all: the whole measurement arrives here.
				return domain.TurnResult{
					SessionID:     session.ID,
					ExitReason:    domain.EventTurnCompleted,
					Usage:         domain.TokenUsage{InputTokens: 90, OutputTokens: 10, TotalTokens: 100},
					UsageMeasured: true,
				}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
		WorkflowPath:           "/fake/WORKFLOW.md",
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

	result := ec.waitResult(t)
	if result.ExitKind != WorkerExitNormal {
		t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
	}

	got := readWorkerStateFile(t, wsPath())
	if !got.TokensMeasured {
		t.Error("TokensMeasured = false, want true after a result-only measurement")
	}
	if got.TotalTokens == nil {
		t.Fatal("TotalTokens = nil, want the figure the result carried")
	}
	if *got.TotalTokens != 100 {
		t.Errorf("TotalTokens = %d, want 100", *got.TotalTokens)
	}
}

func requireStampBetweenLastTwoTurns(t *testing.T, got time.Time, turnReads []time.Time) {
	t.Helper()

	if len(turnReads) < 2 {
		t.Fatalf("RunTurn calls = %d, want at least 2", len(turnReads))
	}
	prev, last := turnReads[len(turnReads)-2], turnReads[len(turnReads)-1]
	if got.Before(prev) || got.After(last) {
		t.Errorf("WorkerResult.LastPromptAt = %v, want within [%v, %v]", got, prev, last)
	}
}

func TestRunWorkerAttempt_OnTurnStartedDeliversPerTurnTally(t *testing.T) {
	t.Parallel()

	const wantTurns = 4

	patterns := []struct {
		name  string
		emits func(int) bool
	}{
		{"session_started every turn", emitsSessionStartedEveryTurn},
		{"session_started first turn only", emitsSessionStartedFirstTurnOnly},
		{"session_started never", emitsSessionStartedNever},
	}

	for _, pattern := range patterns {
		t.Run(pattern.name, func(t *testing.T) {
			t.Parallel()

			tmpDir := t.TempDir()
			cfg := defaultWorkerConfig(tmpDir)
			cfg.Agent.MaxTurns = wantTurns

			// Both callbacks run on the worker goroutine, so append order is
			// call order.
			var order []string
			var onTurnStartedCalls []int
			var turnReads []time.Time

			adapter := &turnEmissionAdapter{
				emits: pattern.emits,
				beforeRunTurn: func(turn int) {
					order = append(order, fmt.Sprintf("run:%d", turn))
					turnReads = append(turnReads, time.Now())
				},
			}

			ec := newExitCapture()
			deps := WorkerDeps{
				TrackerAdapter:         &mockTrackerAdapter{},
				AgentAdapter:           adapter,
				ConfigFunc:             func() config.ServiceConfig { return cfg },
				PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
				OnEvent:                func(_ string, _ domain.AgentEvent) {},
				OnExit:                 ec.onExit,
				OnTurnStarted: func(_ string, turnsStarted int) {
					onTurnStartedCalls = append(onTurnStartedCalls, turnsStarted)
					order = append(order, fmt.Sprintf("started:%d", turnsStarted))
				},
				Logger: discardLogger(),
			}

			RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
			result := ec.waitResult(t)

			if result.ExitKind != WorkerExitNormal {
				t.Fatalf("ExitKind = %q, want %q (error: %v)", result.ExitKind, WorkerExitNormal, result.Error)
			}

			wantCalls := []int{1, 2, 3, 4}
			if !slices.Equal(onTurnStartedCalls, wantCalls) {
				t.Errorf("OnTurnStarted calls = %v, want %v", onTurnStartedCalls, wantCalls)
			}
			if result.TurnsStarted != wantTurns {
				t.Errorf("WorkerResult.TurnsStarted = %d, want %d", result.TurnsStarted, wantTurns)
			}

			wantOrder := []string{
				"started:1", "run:1",
				"started:2", "run:2",
				"started:3", "run:3",
				"started:4", "run:4",
			}
			if !slices.Equal(order, wantOrder) {
				t.Errorf("interleaved OnTurnStarted/RunTurn order = %v, want %v", order, wantOrder)
			}
			requireStampBetweenLastTwoTurns(t, result.LastPromptAt, turnReads)
		})
	}
}

func TestRunWorkerAttempt_SelfReviewTurnsCountTowardTurnsStarted(t *testing.T) {
	t.Parallel()

	const codingTurns = 2

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = codingTurns
	cfg.SelfReview = config.SelfReviewConfig{
		Enabled:               true,
		MaxIterations:         2,
		VerificationCommands:  []string{"echo ok"},
		VerificationTimeoutMS: 5000,
	}

	startFn, wsPath := captureWorkspacePath()
	var onTurnStartedCalls []int
	var turnReads []time.Time
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				turnReads = append(turnReads, time.Now())
				if isSelfReviewTurnPrompt(params.Prompt) {
					writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "iterate", Summary: "needs fix"})
				}
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		OnTurnStarted: func(_ string, turnsStarted int) {
			onTurnStartedCalls = append(onTurnStartedCalls, turnsStarted)
		},
		Logger: discardLogger(),
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
	result := ec.waitResult(t)

	if result.ExitKind != WorkerExitNormal {
		t.Fatalf("ExitKind = %q, want %q (error: %v)", result.ExitKind, WorkerExitNormal, result.Error)
	}

	// The cap (MaxIterations=2) ends the phase after iteration 2's
	// review turn, with no further fix turn.
	wantCalls := []int{1, 2, 3, 4, 5}
	if !slices.Equal(onTurnStartedCalls, wantCalls) {
		t.Errorf("OnTurnStarted calls = %v, want %v", onTurnStartedCalls, wantCalls)
	}
	if result.TurnsStarted != len(wantCalls) {
		t.Errorf("WorkerResult.TurnsStarted = %d, want %d", result.TurnsStarted, len(wantCalls))
	}
	if result.TurnsCompleted != len(wantCalls) {
		t.Errorf("WorkerResult.TurnsCompleted = %d, want %d", result.TurnsCompleted, len(wantCalls))
	}
	if result.ReviewMetadata == nil {
		t.Fatal("ReviewMetadata = nil, want non-nil")
	}
	if !result.ReviewMetadata.CapReached {
		t.Error("ReviewMetadata.CapReached = false, want true")
	}
	requireStampBetweenLastTwoTurns(t, result.LastPromptAt, turnReads)
}

func turnStartedFixture(t *testing.T, turnStartedChCap int) (*Orchestrator, domain.Issue) {
	t.Helper()

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 1
	wm := &stubWorkflowManager{config: cfg, template: mustParseTemplate(t, "{{ .issue.title }}")}

	o := &Orchestrator{
		state:           NewState(1000, 5, 0, nil, AgentTotals{}),
		logger:          discardLogger(),
		trackerAdapter:  &mockTrackerAdapter{},
		agentAdapter:    &mockAgentAdapter{},
		workflowManager: wm,
		workerExitCh:    make(chan WorkerResult, 4),
		agentEventCh:    make(chan agentEventMsg, 4),
		selfReviewCh:    make(chan selfReviewProgressMsg, 4),
		turnStartedCh:   make(chan turnStartedMsg, turnStartedChCap),
		hostPool:        NewHostPool(nil, 0),
		preflightParams: passingPreflightRegistries(),
	}

	issue := workerTestIssue()
	o.state.Running[issue.ID] = &RunningEntry{Identifier: issue.Identifier, Issue: issue}

	return o, issue
}

func TestMakeWorkerFn_OnTurnStartedBlocksThenEscapesOnContextDone(t *testing.T) {
	t.Parallel()

	t.Run("blocks while full, delivers once a slot frees", func(t *testing.T) {
		t.Parallel()

		o, issue := turnStartedFixture(t, 1)
		o.turnStartedCh <- turnStartedMsg{IssueID: "filler", TurnsStarted: -1}

		entered := make(chan struct{})
		release := make(chan struct{})
		o.agentAdapter = &mockAgentAdapter{
			runTurnFn: func(_ context.Context, session domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
				close(entered)
				<-release
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		}

		wfn := o.makeWorkerFn("", "", "", "", "", nil, AttemptSettings{})
		ctx := t.Context()

		workerDone := make(chan struct{})
		go func() {
			wfn(ctx, issue, nil)
			close(workerDone)
		}()

		waittest.Never(t, entered, 200*time.Millisecond, "RunTurn entry while turnStartedCh is full, want OnTurnStarted to block first")

		<-o.turnStartedCh

		waittest.Receive(t, entered, "RunTurn entry after a slot freed")
		close(release)

		waittest.Receive(t, workerDone, "worker exit")
		<-o.workerExitCh

		select {
		case msg := <-o.turnStartedCh:
			if msg.IssueID != issue.ID || msg.TurnsStarted != 1 {
				t.Errorf("delivered message = %+v, want {IssueID: %q, TurnsStarted: 1}", msg, issue.ID)
			}
		default:
			t.Fatal("turnStartedCh is empty, want the delivered message")
		}
	})

	t.Run("escapes without delivering when the worker context ends", func(t *testing.T) {
		t.Parallel()

		o, issue := turnStartedFixture(t, 1)
		o.turnStartedCh <- turnStartedMsg{IssueID: "filler", TurnsStarted: -1}

		entered := make(chan struct{})
		o.agentAdapter = &mockAgentAdapter{
			runTurnFn: func(_ context.Context, session domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
				close(entered)
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCancelled}, context.Canceled
			},
		}

		wfn := o.makeWorkerFn("", "", "", "", "", nil, AttemptSettings{})
		ctx, cancel := context.WithCancel(context.Background())

		workerDone := make(chan struct{})
		go func() {
			wfn(ctx, issue, nil)
			close(workerDone)
		}()

		waittest.Never(t, entered, 200*time.Millisecond, "RunTurn entry while turnStartedCh is full, want OnTurnStarted to block first")

		cancel()

		waittest.Receive(t, entered, "RunTurn entry after cancelling the worker context")

		waittest.Receive(t, workerDone, "worker exit")
		<-o.workerExitCh

		if got := len(o.turnStartedCh); got != 1 {
			t.Fatalf("len(turnStartedCh) = %d, want 1 (the filler message, undisturbed)", got)
		}
		msg := <-o.turnStartedCh
		if msg.IssueID != "filler" {
			t.Errorf("turnStartedCh holds %+v, want the untouched filler message", msg)
		}
	})
}

func TestRunWorkerAttempt_SelfReviewResultOnlyMeasurementFoldsWorkerMirror(t *testing.T) {
	t.Parallel()

	mainUsage := domain.TokenUsage{InputTokens: 80, OutputTokens: 20, TotalTokens: 100}
	reviewUsage := domain.TokenUsage{InputTokens: 100, OutputTokens: 50, TotalTokens: 150}

	tmpDir := t.TempDir()
	cfg := defaultWorkerConfig(tmpDir)
	cfg.Agent.MaxTurns = 10
	cfg.SelfReview = config.SelfReviewConfig{Enabled: true, MaxIterations: 2}

	startFn, wsPath := captureWorkspacePath()
	var fixTurnStartState workerState
	var codingTurnDone bool
	ec := newExitCapture()

	deps := WorkerDeps{
		TrackerAdapter: &mockTrackerAdapter{},
		AgentAdapter: &mockAgentAdapter{
			startSessionFn: startFn,
			runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
				switch {
				case isSelfReviewFixPrompt(params.Prompt):
					if fixTurnStartState == (workerState{}) {
						fixTurnStartState = readWorkerStateFile(t, wsPath())
					}
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				case isSelfReviewTurnPrompt(params.Prompt):
					if fixTurnStartState != (workerState{}) {
						writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "pass", Summary: "looks good"})
						return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
					}
					writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "iterate", Summary: "needs fix"})
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted, Usage: reviewUsage, UsageMeasured: true}, nil
				case !codingTurnDone:
					codingTurnDone = true
					params.OnEvent(domain.AgentEvent{Type: domain.EventTokenUsage, Timestamp: time.Now().UTC(), Usage: mainUsage})
					writeStatusFile(t, wsPath(), "needs-human-review")
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted, Usage: mainUsage}, nil
				}
				return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
			},
		},
		ConfigFunc:             func() config.ServiceConfig { return cfg },
		PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
		OnEvent:                func(_ string, _ domain.AgentEvent) {},
		OnExit:                 ec.onExit,
		Logger:                 discardLogger(),
		WorkflowPath:           "/fake/WORKFLOW.md",
	}

	RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

	result := ec.waitResult(t)
	if result.ExitKind != WorkerExitNormal {
		t.Fatalf("ExitKind = %q, want %q (error: %v)", result.ExitKind, WorkerExitNormal, result.Error)
	}

	assertTokenUsageMatches(t, fixTurnStartState, reviewUsage)
}

func TestRunWorkerAttempt_SelfReviewTurnResultsCountUnaccountedSpend(t *testing.T) {
	t.Parallel()

	t.Run("review and fix turns each add one unaccounted turn", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1
		cfg.SelfReview = config.SelfReviewConfig{Enabled: true, MaxIterations: 2}

		startFn, wsPath := captureWorkspacePath()
		var reviewCalls int
		var codingTurnDone bool
		ec := newExitCapture()

		const codingTurnsUnaccounted = 1

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: startFn,
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					switch {
					case isSelfReviewFixPrompt(params.Prompt):
						return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted, SpendUnaccounted: true}, nil
					case isSelfReviewTurnPrompt(params.Prompt):
						reviewCalls++
						if reviewCalls == 1 {
							writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "iterate", Summary: "needs fix"})
							return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted, SpendUnaccounted: true}, nil
						}
						writeVerdictFile(t, wsPath(), domain.ReviewVerdict{Verdict: "pass", Summary: "looks good"})
						return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
					case !codingTurnDone:
						codingTurnDone = true
						return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted, SpendUnaccounted: true}, nil
					}
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			WorkflowPath:           "/fake/WORKFLOW.md",
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q (error: %v)", result.ExitKind, WorkerExitNormal, result.Error)
		}
		want := codingTurnsUnaccounted + 2
		if result.UnaccountedTurns != want {
			t.Errorf("WorkerResult.UnaccountedTurns = %d, want %d", result.UnaccountedTurns, want)
		}
	})

	t.Run("a review turn's non-timeout error still counts its result", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		cfg := defaultWorkerConfig(tmpDir)
		cfg.Agent.MaxTurns = 1
		cfg.SelfReview = config.SelfReviewConfig{Enabled: true, MaxIterations: 1}

		figureF := domain.TokenUsage{InputTokens: 30, OutputTokens: 10, TotalTokens: 40}
		startFn, _ := captureWorkspacePath()
		var codingTurnDone bool
		ec := newExitCapture()

		const codingTurnsUnaccounted = 0

		deps := WorkerDeps{
			TrackerAdapter: &mockTrackerAdapter{},
			AgentAdapter: &mockAgentAdapter{
				startSessionFn: startFn,
				runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
					switch {
					case isSelfReviewTurnPrompt(params.Prompt):
						return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnFailed, SpendUnaccounted: true, Usage: figureF}, errors.New("review turn failed")
					case !codingTurnDone:
						codingTurnDone = true
						return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
					}
					return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
				},
			},
			ConfigFunc:             func() config.ServiceConfig { return cfg },
			PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
			OnEvent:                func(_ string, _ domain.AgentEvent) {},
			OnExit:                 ec.onExit,
			Logger:                 discardLogger(),
			WorkflowPath:           "/fake/WORKFLOW.md",
		}

		RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

		result := ec.waitResult(t)
		if result.ExitKind != WorkerExitNormal {
			t.Fatalf("ExitKind = %q, want %q (error: %v)", result.ExitKind, WorkerExitNormal, result.Error)
		}
		want := codingTurnsUnaccounted + 1
		if result.UnaccountedTurns != want {
			t.Errorf("WorkerResult.UnaccountedTurns = %d, want %d", result.UnaccountedTurns, want)
		}
		if result.Usage != figureF {
			t.Errorf("WorkerResult.Usage = %+v, want %+v", result.Usage, figureF)
		}
	})
}

func TestRunWorkerAttempt_CoverRuleSettlesCoverableMarks(t *testing.T) {
	t.Parallel()

	coverable := func(session string) domain.TurnResult {
		return domain.TurnResult{SessionID: session, SpendUnaccounted: true, SpendCoverable: true}
	}
	marked := func(session string) domain.TurnResult {
		return domain.TurnResult{SessionID: session, SpendUnaccounted: true}
	}
	covers := func(session string) domain.TurnResult {
		return domain.TurnResult{SessionID: session, CoversSession: true}
	}

	tests := []struct {
		name  string
		turns []domain.TurnResult
		want  int
	}{
		{"a coverable mark clears on a later cover of its session", []domain.TurnResult{coverable("s1"), covers("s1")}, 0},
		{"a non-coverable mark stays", []domain.TurnResult{marked("s1"), covers("s1")}, 1},
		{"a coverable mark followed by a non-coverable one stays", []domain.TurnResult{coverable("s1"), marked("s1"), covers("s1")}, 2},
		{"a coverable last turn stays", []domain.TurnResult{covers("s1"), coverable("s1")}, 1},
		{"another session's cover leaves the mark counted", []domain.TurnResult{coverable("s1"), covers("s2")}, 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := defaultWorkerConfig(t.TempDir())
			cfg.Agent.MaxTurns = len(tt.turns)
			var next atomic.Int64
			ec := newExitCapture()
			deps := WorkerDeps{
				TrackerAdapter: &mockTrackerAdapter{},
				AgentAdapter: &mockAgentAdapter{
					runTurnFn: func(_ context.Context, _ domain.Session, _ domain.RunTurnParams) (domain.TurnResult, error) {
						result := tt.turns[next.Add(1)-1]
						result.ExitReason = domain.EventTurnCompleted
						return result, nil
					},
				},
				ConfigFunc:             func() config.ServiceConfig { return cfg },
				PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
				OnEvent:                func(_ string, _ domain.AgentEvent) {},
				OnExit:                 ec.onExit,
				Logger:                 discardLogger(),
				WorkflowPath:           "/fake/WORKFLOW.md",
			}

			RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

			result := ec.waitResult(t)
			if result.ExitKind != WorkerExitNormal {
				t.Fatalf("ExitKind = %q, want %q (error: %v)", result.ExitKind, WorkerExitNormal, result.Error)
			}
			if got := next.Load(); got != int64(len(tt.turns)) {
				t.Fatalf("RunTurn calls = %d, want %d", got, len(tt.turns))
			}
			if result.UnaccountedTurns != tt.want {
				t.Errorf("WorkerResult.UnaccountedTurns = %d, want %d", result.UnaccountedTurns, tt.want)
			}
		})
	}
}

func TestRenderFirstTurnPrompt(t *testing.T) {
	t.Parallel()

	reviewSeed := map[string]any{reviewCommentsKey: buildReviewTemplateMap([]domain.ReviewComment{summaryComment("a"), inlineComment("b")})}
	botSeed := map[string]any{botReviewCommentsKey: buildReviewTemplateMap([]domain.ReviewComment{summaryComment("x")})}
	bothSeed := map[string]any{
		reviewCommentsKey:    reviewSeed[reviewCommentsKey],
		botReviewCommentsKey: botSeed[botReviewCommentsKey],
	}
	const (
		elseIfTemplate    = "task\n{{ if .review_comments }}R\n{{ else if .bot_review_comments }}B\n{{ end }}"
		modeSwitch        = "{{ if .review_comments }}Fix the comments{{ else }}Do the task{{ end }}\n"
		failsWhenSeeded   = "task\n{{ if .review_comments }}{{ index .review_comments 99 }}{{ end }}\n"
		attemptOnlyBlock  = "task\n{{ if .attempt }}{{ range .review_comments }}{{ .id }}{{ end }}{{ end }}\n"
		unreferenced      = "Resolve {{ .issue.identifier }}.\n"
		failsAlways       = "{{ .issue.no_such_field }}\n"
		referenceTemplate = commentsPromptTemplate
	)

	tests := []struct {
		name          string
		body          string
		attempt       int
		continuation  map[string]any
		wantPresented map[string][]string
		wantRender    string
		wantContains  string
		wantErr       bool
	}{
		{
			name:          "the added block presents both kinds on a fresh run",
			body:          referenceTemplate,
			continuation:  bothSeed,
			wantPresented: map[string][]string{ReactionKindReview: {"a", "b"}, ReactionKindBotReview: {"x"}},
			wantContains:  "- x",
		},
		{
			name:         "a template that never references the key presents nothing on a fresh run",
			body:         unreferenced,
			continuation: reviewSeed,
			wantRender:   "Resolve ISS-1.\n",
		},
		{
			name:         "a reference only inside an attempt block presents nothing on a first attempt",
			body:         attemptOnlyBlock,
			continuation: reviewSeed,
			wantRender:   "task\n\n",
		},
		{
			name:          "a reference behind the other kind's else-if presents only the shadowing kind",
			body:          elseIfTemplate,
			continuation:  bothSeed,
			wantPresented: map[string][]string{ReactionKindReview: {"a", "b"}},
			wantRender:    "task\nR\n",
		},
		{
			name:         "a fresh run whose seeded render drops a line gets the unseeded render",
			body:         modeSwitch,
			continuation: reviewSeed,
			wantRender:   "Do the task\n",
		},
		{
			name:         "a fresh run whose seeded render fails gets the unseeded render",
			body:         failsWhenSeeded,
			continuation: reviewSeed,
			wantRender:   "task\n\n",
		},
		{
			name:         "a fresh run whose unseeded render fails returns the error",
			body:         failsAlways,
			continuation: reviewSeed,
			wantErr:      true,
		},
		{
			name:         "no continuation renders the template alone",
			body:         referenceTemplate,
			wantContains: "Resolve ISS-1.",
		},
		{
			name:    "no continuation returns the render error",
			body:    failsAlways,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tmpl := mustParseTemplate(t, tt.body)
			issue := domain.Issue{ID: "1", Identifier: "ISS-1"}

			rendered, presented, err := renderFirstTurnPrompt(tmpl, issue.ToTemplateMap(), tt.attempt, 3, tt.continuation)

			if tt.wantErr {
				var templateErr *prompt.TemplateError
				if !errors.As(err, &templateErr) || templateErr.Kind != prompt.ErrTemplateRender {
					t.Fatalf("renderFirstTurnPrompt() error = %v, want a render *prompt.TemplateError", err)
				}
				if rendered != "" || presented != nil {
					t.Errorf("renderFirstTurnPrompt() = %q, %v on error, want empty", rendered, presented)
				}
				return
			}
			if err != nil {
				t.Fatalf("renderFirstTurnPrompt() error = %v, want nil", err)
			}
			if !maps.EqualFunc(presented, tt.wantPresented, slices.Equal) {
				t.Errorf("renderFirstTurnPrompt() presented = %v, want %v", presented, tt.wantPresented)
			}
			if tt.wantRender != "" && rendered != tt.wantRender {
				t.Errorf("renderFirstTurnPrompt() rendered = %q, want %q", rendered, tt.wantRender)
			}
			if tt.wantContains != "" && !strings.Contains(rendered, tt.wantContains) {
				t.Errorf("renderFirstTurnPrompt() rendered = %q, want it to contain %q", rendered, tt.wantContains)
			}
		})
	}
}

func TestRunWorkerAttempt_ReactionRunNeverSendsWorkPrompt(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		kind          string
		template      string
		turns         int
		continuation  map[string]any
		wantContains  string
		wantHandedOff []string
	}{
		{
			name:         "label-fix turn 2 keeps the fix branch",
			kind:         ReactionKindLabelFix,
			template:     "{{ if .label_fix }}FIX{{ else }}WORK{{ end }}",
			turns:        2,
			continuation: map[string]any{"label_fix": map[string]any{"branch": "feature/x"}},
			wantContains: "FIX",
		},
		{
			name:     "review turn 1 shows the comment instead of the work prompt",
			kind:     ReactionKindReview,
			template: "WORK",
			turns:    1,
			continuation: map[string]any{"review_comments": buildReviewTemplateMap([]domain.ReviewComment{
				{ID: "c1", Reviewer: "alice", FilePath: "main.go", StartLine: 3, EndLine: 3, Body: "Rename the helper to buildWidget"},
			})},
			wantContains:  "buildWidget",
			wantHandedOff: []string{"c1"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := defaultWorkerConfig(t.TempDir())
			cfg.Agent.MaxTurns = tt.turns

			var mu sync.Mutex
			var prompts []string
			ec := newExitCapture()
			deps := WorkerDeps{
				TrackerAdapter: &mockTrackerAdapter{},
				AgentAdapter: &mockAgentAdapter{
					runTurnFn: func(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
						mu.Lock()
						prompts = append(prompts, params.Prompt)
						mu.Unlock()
						return domain.TurnResult{SessionID: session.ID, ExitReason: domain.EventTurnCompleted}, nil
					},
				},
				ConfigFunc:             func() config.ServiceConfig { return cfg },
				PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, tt.template) },
				OnEvent:                func(_ string, _ domain.AgentEvent) {},
				OnExit:                 ec.onExit,
				Logger:                 discardLogger(),
				Posture:                dispatchPostureForReactionKind(tt.kind),
				ReactionKind:           tt.kind,
				ContinuationContext:    tt.continuation,
			}

			RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)
			result := ec.waitResult(t)

			mu.Lock()
			defer mu.Unlock()
			if len(prompts) < tt.turns {
				t.Fatalf("RunWorkerAttempt(kind=%q) ran %d turns, want at least %d", tt.kind, len(prompts), tt.turns)
			}
			got := prompts[tt.turns-1]
			if !strings.Contains(got, tt.wantContains) || strings.Contains(got, "WORK") {
				t.Errorf("RunWorkerAttempt(kind=%q) turn %d prompt = %q, want it to contain %q and not WORK", tt.kind, tt.turns, got, tt.wantContains)
			}
			if gotIDs := result.HandedOffComments[ReactionKindReview]; !slices.Equal(gotIDs, tt.wantHandedOff) {
				t.Errorf("RunWorkerAttempt(kind=%q) HandedOffComments[%q] = %v, want %v", tt.kind, ReactionKindReview, gotIDs, tt.wantHandedOff)
			}
		})
	}
}

type amountReportingAdapter struct {
	mockAgentAdapter

	verification domain.TurnResult
	working      domain.TurnResult
	viaEvent     bool
}

func (a *amountReportingAdapter) RunTurn(_ context.Context, session domain.Session, params domain.RunTurnParams) (domain.TurnResult, error) {
	result := a.working
	if isMockVerificationSession(session) {
		result = a.verification
	} else if a.viaEvent {
		params.OnEvent(domain.AgentEvent{Type: domain.EventNotification, Timestamp: time.Now().UTC(), ReportedAmounts: result.ReportedAmounts})
		result.ReportedAmounts = nil
	}
	result.SessionID, result.ExitReason = session.ID, domain.EventTurnCompleted
	return result, nil
}

func TestRunWorkerAttempt_VerificationAmountsAddToWorkingSessionAmounts(t *testing.T) {
	t.Parallel()

	verificationSource := domain.UsageProvenance{Source: agentusage.SourceOutput, Strategy: agentusage.StrategyLive}
	workingSource := domain.UsageProvenance{Source: agentusage.SourceJournal, Strategy: agentusage.StrategyRecords}
	tests := []struct {
		name     string
		viaEvent bool
	}{
		{name: "working turn result carries the amounts"},
		{name: "working turn event carries the amounts", viaEvent: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := defaultWorkerConfig(t.TempDir())
			cfg.Agent.MaxTurns = 1
			ec := newExitCapture()
			deps := WorkerDeps{
				TrackerAdapter: &mockTrackerAdapter{},
				AgentAdapter: &amountReportingAdapter{
					viaEvent: tt.viaEvent,
					verification: domain.TurnResult{
						UsageProvenance: []domain.UsageProvenance{verificationSource},
						ReportedAmounts: []domain.ReportedAmount{{Unit: domain.UnitUSD, Model: "model-x", Amount: 0.25}},
					},
					working: domain.TurnResult{
						UsageProvenance: []domain.UsageProvenance{workingSource},
						ReportedAmounts: []domain.ReportedAmount{{Unit: domain.UnitUSD, Model: "model-x", Amount: 0.5}},
					},
				},
				ConfigFunc:             func() config.ServiceConfig { return cfg },
				PromptTemplateByIDFunc: func(_ string) *prompt.Template { return mustParseTemplate(t, "{{ .issue.title }}") },
				OnEvent:                func(_ string, _ domain.AgentEvent) {},
				OnExit:                 ec.onExit,
				Logger:                 discardLogger(),
				WorkflowPath:           "/fake/WORKFLOW.md",
			}

			RunWorkerAttempt(context.Background(), workerTestIssue(), nil, deps)

			result := ec.waitResult(t)
			if result.ExitKind != WorkerExitNormal {
				t.Fatalf("ExitKind = %q, want %q", result.ExitKind, WorkerExitNormal)
			}
			wantAmounts := []domain.ReportedAmount{{Unit: domain.UnitUSD, Model: "model-x", Amount: 0.75}}
			if !slices.Equal(result.ReportedAmounts, wantAmounts) {
				t.Errorf("WorkerResult.ReportedAmounts = %+v, want %+v: the verification amount adds to the working session's", result.ReportedAmounts, wantAmounts)
			}
			wantProvenance := []domain.UsageProvenance{verificationSource, workingSource}
			if !slices.Equal(result.UsageProvenance, wantProvenance) {
				t.Errorf("WorkerResult.UsageProvenance = %+v, want %+v: the union includes the verification result's", result.UsageProvenance, wantProvenance)
			}
		})
	}
}
