package domain

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

// Compile-time interface satisfaction check.
var _ AgentAdapter = (*mockAgentAdapter)(nil)

type mockAgentAdapter struct{}

func (m *mockAgentAdapter) StartSession(_ context.Context, _ StartSessionParams) (Session, error) {
	return Session{}, nil
}

func (m *mockAgentAdapter) RunTurn(_ context.Context, _ Session, _ RunTurnParams) (TurnResult, error) {
	return TurnResult{}, nil
}

func (m *mockAgentAdapter) StopSession(_ context.Context, _ Session) error {
	return nil
}

func TestAgentEventType_Values(t *testing.T) {
	t.Parallel()

	tests := []struct {
		constant AgentEventType
		want     string
	}{
		{EventSessionStarted, "session_started"},
		{EventStartupFailed, "startup_failed"},
		{EventTurnCompleted, "turn_completed"},
		{EventTurnFailed, "turn_failed"},
		{EventTurnCancelled, "turn_cancelled"},
		{EventTurnEndedWithError, "turn_ended_with_error"},
		{EventTurnInputRequired, "turn_input_required"},
		{EventTokenUsage, "token_usage"},
		{EventNotification, "notification"},
		{EventOtherMessage, "other_message"},
		{EventMalformed, "malformed"},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			t.Parallel()
			if string(tt.constant) != tt.want {
				t.Errorf("AgentEventType constant = %q, want %q", tt.constant, tt.want)
			}
		})
	}
	if len(tests) != 11 {
		t.Errorf("expected 11 event types, got %d", len(tests))
	}
}

func TestAgentErrorKind_Values(t *testing.T) {
	t.Parallel()

	tests := []struct {
		constant AgentErrorKind
		want     string
	}{
		{ErrAgentNotFound, "agent_not_found"},
		{ErrInvalidWorkspaceCwd, "invalid_workspace_cwd"},
		{ErrResponseTimeout, "response_timeout"},
		{ErrTurnTimeout, "turn_timeout"},
		{ErrPortExit, "port_exit"},
		{ErrResponseError, "response_error"},
		{ErrTurnFailed, "turn_failed"},
		{ErrTurnCancelled, "turn_cancelled"},
		{ErrTurnInputRequired, "turn_input_required"},
		{ErrTurnIncomplete, "turn_incomplete"},
		{ErrTurnRefused, "turn_refused"},
		{ErrTurnOutcomeUnknown, "turn_outcome_unknown"},
		{ErrTurnTokenLimit, "turn_token_limit"},
		{ErrTurnRequestLimit, "turn_request_limit"},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			t.Parallel()
			if string(tt.constant) != tt.want {
				t.Errorf("AgentErrorKind constant = %q, want %q", tt.constant, tt.want)
			}
		})
	}
	if len(tests) != 14 {
		t.Errorf("expected 14 error kinds, got %d", len(tests))
	}
}

func TestAgentError_Error(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  AgentError
		want string
	}{
		{
			name: "without wrapped error",
			err:  AgentError{Kind: ErrTurnFailed, Message: "exit code 1"},
			want: "agent: turn_failed: exit code 1",
		},
		{
			name: "with wrapped error",
			err:  AgentError{Kind: ErrPortExit, Message: "agent subprocess died", Err: fmt.Errorf("status 137")},
			want: "agent: port_exit: agent subprocess died: status 137",
		},
		{
			name: "wrapped error restating the message prints once",
			err:  AgentError{Kind: ErrAgentNotFound, Message: "bad setting", Err: fmt.Errorf("bad setting")},
			want: "agent: agent_not_found: bad setting",
		},
		{
			name: "agent not found",
			err:  AgentError{Kind: ErrAgentNotFound, Message: "command not in PATH"},
			want: "agent: agent_not_found: command not in PATH",
		},
		{
			name: "invalid workspace",
			err:  AgentError{Kind: ErrInvalidWorkspaceCwd, Message: "path does not exist"},
			want: "agent: invalid_workspace_cwd: path does not exist",
		},
		{
			name: "response timeout",
			err:  AgentError{Kind: ErrResponseTimeout, Message: "deadline exceeded"},
			want: "agent: response_timeout: deadline exceeded",
		},
		{
			name: "turn timeout",
			err:  AgentError{Kind: ErrTurnTimeout, Message: "turn exceeded limit"},
			want: "agent: turn_timeout: turn exceeded limit",
		},
		{
			name: "response error",
			err:  AgentError{Kind: ErrResponseError, Message: "bad protocol"},
			want: "agent: response_error: bad protocol",
		},
		{
			name: "turn cancelled",
			err:  AgentError{Kind: ErrTurnCancelled, Message: "context cancelled"},
			want: "agent: turn_cancelled: context cancelled",
		},
		{
			name: "turn input required",
			err:  AgentError{Kind: ErrTurnInputRequired, Message: "agent needs input"},
			want: "agent: turn_input_required: agent needs input",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.err.Error(); got != tt.want {
				t.Errorf("Error() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAgentError_Unwrap(t *testing.T) {
	t.Parallel()

	inner := fmt.Errorf("underlying error")
	agentErr := &AgentError{
		Kind:    ErrTurnTimeout,
		Message: "turn exceeded deadline",
		Err:     inner,
	}

	if agentErr.Unwrap() != inner {
		t.Errorf("Unwrap() = %v, want %v", agentErr.Unwrap(), inner)
	}

	// Verify errors.As works through a wrapping chain.
	wrapped := fmt.Errorf("outer: %w", agentErr)
	var extracted *AgentError
	if !errors.As(wrapped, &extracted) {
		t.Fatal("errors.As failed to extract *AgentError from wrapped chain")
	}
	if extracted.Kind != ErrTurnTimeout {
		t.Errorf("extracted.Kind = %q, want %q", extracted.Kind, ErrTurnTimeout)
	}
}

func TestAgentError_UnwrapNil(t *testing.T) {
	t.Parallel()

	err := &AgentError{
		Kind:    ErrAgentNotFound,
		Message: "command not in PATH",
	}
	if err.Unwrap() != nil {
		t.Errorf("Unwrap() = %v, want nil", err.Unwrap())
	}
}

func TestSession_InternalRoundTrip(t *testing.T) {
	t.Parallel()

	type adapterState struct {
		pid  int
		pipe string
	}
	state := &adapterState{pid: 42, pipe: "/tmp/agent.sock"}

	s := Session{
		ID:       "sess-1",
		AgentPID: "42",
		Internal: state,
	}

	if s.ID != "sess-1" {
		t.Errorf("ID = %q, want %q", s.ID, "sess-1")
	}
	if s.AgentPID != "42" {
		t.Errorf("AgentPID = %q, want %q", s.AgentPID, "42")
	}

	got, ok := s.Internal.(*adapterState)
	if !ok {
		t.Fatalf("Internal type assertion failed, got %T", s.Internal)
	}
	if got.pid != 42 {
		t.Errorf("Internal.pid = %d, want 42", got.pid)
	}
	if got.pipe != "/tmp/agent.sock" {
		t.Errorf("Internal.pipe = %q, want %q", got.pipe, "/tmp/agent.sock")
	}
}

func TestAgentErrorKind_RetryClassification(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		kind          AgentErrorKind
		wantRetryable bool
		wantBackoff   BackoffStrategy
	}{
		{"agent_not_found", ErrAgentNotFound, true, BackoffExponential},
		{"invalid_workspace_cwd", ErrInvalidWorkspaceCwd, true, BackoffExponential},
		{"response_timeout", ErrResponseTimeout, true, BackoffExponential},
		{"turn_timeout", ErrTurnTimeout, true, BackoffExponential},
		{"port_exit", ErrPortExit, true, BackoffExponential},
		{"response_error", ErrResponseError, true, BackoffExponential},
		{"turn_failed", ErrTurnFailed, true, BackoffExponential},
		{"turn_cancelled", ErrTurnCancelled, false, BackoffNone},
		{"turn_input_required", ErrTurnInputRequired, false, BackoffNone},
		{"turn_incomplete", ErrTurnIncomplete, true, BackoffExponential},
		{"turn_refused", ErrTurnRefused, false, BackoffNone},
		{"turn_outcome_unknown", ErrTurnOutcomeUnknown, false, BackoffNone},
		{"turn_token_limit", ErrTurnTokenLimit, false, BackoffNone},
		{"turn_request_limit", ErrTurnRequestLimit, true, BackoffExponential},
		{"credential_unverified", ErrCredentialUnverified, true, BackoffExponential},
	}

	if len(tests) != 15 {
		t.Errorf("expected 15 agent error kinds, got %d", len(tests))
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := tt.kind.RetryClassification()

			if got.Retryable != tt.wantRetryable {
				t.Errorf("%s.RetryClassification().Retryable = %v, want %v", tt.kind, got.Retryable, tt.wantRetryable)
			}
			if got.Backoff != tt.wantBackoff {
				t.Errorf("%s.RetryClassification().Backoff = %q, want %q", tt.kind, got.Backoff, tt.wantBackoff)
			}
		})
	}

	t.Run("unknown_kind", func(t *testing.T) {
		t.Parallel()

		got := AgentErrorKind("unknown_future_kind").RetryClassification()

		if !got.Retryable {
			t.Errorf("unknown kind: Retryable = false, want true")
		}
		if got.Backoff != BackoffExponential {
			t.Errorf("unknown kind: Backoff = %q, want %q", got.Backoff, BackoffExponential)
		}
	})
}

func TestAgentEvent_Construction(t *testing.T) {
	t.Parallel()

	ts := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC)
	event := AgentEvent{
		Type:      EventTokenUsage,
		Timestamp: ts,
		AgentPID:  "1234",
		Usage: TokenUsage{
			InputTokens:  500,
			OutputTokens: 200,
			TotalTokens:  700,
		},
		Message: "token update",
	}

	if event.Type != EventTokenUsage {
		t.Errorf("Type = %q, want %q", event.Type, EventTokenUsage)
	}
	if !event.Timestamp.Equal(ts) {
		t.Errorf("Timestamp = %v, want %v", event.Timestamp, ts)
	}
	if event.Usage.InputTokens != 500 {
		t.Errorf("Usage.InputTokens = %d, want 500", event.Usage.InputTokens)
	}
	if event.Usage.OutputTokens != 200 {
		t.Errorf("Usage.OutputTokens = %d, want 200", event.Usage.OutputTokens)
	}
	if event.Usage.TotalTokens != 700 {
		t.Errorf("Usage.TotalTokens = %d, want 700", event.Usage.TotalTokens)
	}
	if event.AgentPID != "1234" {
		t.Errorf("AgentPID = %q, want %q", event.AgentPID, "1234")
	}
	if event.Message != "token update" {
		t.Errorf("Message = %q, want %q", event.Message, "token update")
	}
}

func TestTokenUsage_Uncached(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		usage     TokenUsage
		want      int64
		wantFresh int64
	}{
		{"zero value", TokenUsage{}, 0, 0},
		{"subtracts cache counters and the kinds add up to uncached", TokenUsage{InputTokens: 800, OutputTokens: 200, TotalTokens: 1000, CacheReadTokens: 300, CacheWriteTokens: 200}, 700, 300},
		{"cache reads above the total and input floor at zero", TokenUsage{InputTokens: 100, TotalTokens: 100, CacheReadTokens: 250}, 0, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := tt.usage.Uncached()
			gotFresh := tt.usage.FreshInput()

			if got != tt.want {
				t.Errorf("%+v.Uncached() = %d, want %d", tt.usage, got, tt.want)
			}
			if gotFresh != tt.wantFresh {
				t.Errorf("%+v.FreshInput() = %d, want %d", tt.usage, gotFresh, tt.wantFresh)
			}
		})
	}
}
