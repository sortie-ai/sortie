package orchestrator

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/waittest"
)

func TestEvaluateCandidate_ReopenAfterTerminalRelease(t *testing.T) {
	t.Parallel()

	active := []string{"To Do"}
	terminal := []string{"Done"}
	issue := domain.Issue{ID: "REOPEN-1", Identifier: "REOPEN-1", Title: "T", State: "To Do"}

	state := NewState(1000, 10, 0, nil, AgentTotals{})
	state.Claimed[issue.ID] = struct{}{}

	if dispatchable(issue, state, active, terminal) {
		t.Fatal("dispatchable = true while the claim is still held before release; want false")
	}

	store := &mockReconcileStore{}
	releaseIssueRuntimeState(context.Background(), state, store, issue.ID, discardLogger())

	if len(state.Running) != 0 || len(state.RetryAttempts) != 0 || len(state.BudgetExhausted) != 0 {
		t.Fatalf("state not empty after release: running=%d retry=%d budget=%d",
			len(state.Running), len(state.RetryAttempts), len(state.BudgetExhausted))
	}

	if !dispatchable(issue, state, active, terminal) {
		t.Error("dispatchable = false after terminal release and reopen into an active state; want true")
	}
}

func TestIsBlockedByNonTerminal(t *testing.T) {
	t.Parallel()

	terminal := []string{"Done", "Closed"}

	tests := []struct {
		name           string
		issue          domain.Issue
		terminalStates []string
		want           bool
	}{
		{
			name:           "no blockers",
			issue:          domain.Issue{ID: "1", BlockedBy: nil},
			terminalStates: terminal,
			want:           false,
		},
		{
			name:           "empty blockers slice",
			issue:          domain.Issue{ID: "1", BlockedBy: []domain.BlockerRef{}},
			terminalStates: terminal,
			want:           false,
		},
		{
			name: "all blockers terminal",
			issue: domain.Issue{
				ID: "1",
				BlockedBy: []domain.BlockerRef{
					{ID: "2", State: "Done"},
					{ID: "3", State: "Closed"},
				},
			},
			terminalStates: terminal,
			want:           false,
		},
		{
			name: "one blocker non-terminal",
			issue: domain.Issue{
				ID: "1",
				BlockedBy: []domain.BlockerRef{
					{ID: "2", State: "Done"},
					{ID: "3", State: "In Progress"},
				},
			},
			terminalStates: terminal,
			want:           true,
		},
		{
			name: "blocker with empty state treated as non-terminal",
			issue: domain.Issue{
				ID: "1",
				BlockedBy: []domain.BlockerRef{
					{ID: "2", State: ""},
				},
			},
			terminalStates: terminal,
			want:           true,
		},
		{
			name: "case-insensitive terminal matching",
			issue: domain.Issue{
				ID: "1",
				BlockedBy: []domain.BlockerRef{
					{ID: "2", State: "done"},
				},
			},
			terminalStates: []string{"Done"},
			want:           false,
		},
		{
			name: "empty terminal states list blocks all",
			issue: domain.Issue{
				ID: "1",
				BlockedBy: []domain.BlockerRef{
					{ID: "2", State: "Done"},
				},
			},
			terminalStates: nil,
			want:           true,
		},
		{
			name: "unresolved blockers block dispatch even with no listed blockers",
			issue: domain.Issue{
				ID:                 "1",
				BlockedBy:          []domain.BlockerRef{},
				BlockersUnresolved: true,
			},
			terminalStates: terminal,
			want:           true,
		},
		{
			name: "resolved empty blocker list does not block dispatch",
			issue: domain.Issue{
				ID:                 "1",
				BlockedBy:          []domain.BlockerRef{},
				BlockersUnresolved: false,
			},
			terminalStates: terminal,
			want:           false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := IsBlockedByNonTerminal(tt.issue, tt.terminalStates)
			if got != tt.want {
				t.Errorf("IsBlockedByNonTerminal(issue %q) = %t, want %t", tt.issue.ID, got, tt.want)
			}
		})
	}
}

func TestStateSet(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		input  []string
		check  string
		wantIn bool
	}{
		{
			name:   "case folding to lowercase",
			input:  []string{"To Do", "IN PROGRESS"},
			check:  "to do",
			wantIn: true,
		},
		{
			name:   "empty input produces empty set",
			input:  []string{},
			check:  "anything",
			wantIn: false,
		},
		{
			name:   "nil input produces empty set",
			input:  nil,
			check:  "anything",
			wantIn: false,
		},
		{
			name:   "exact match required after lowering",
			input:  []string{"Done"},
			check:  "don",
			wantIn: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			set := stateSet(tt.input)
			_, got := set[tt.check]
			if got != tt.wantIn {
				t.Errorf("stateSet(%v)[%q] = %t, want %t", tt.input, tt.check, got, tt.wantIn)
			}
		})
	}
}

func testIssue(id string) domain.Issue {
	return domain.Issue{
		ID:         id,
		Identifier: id,
		Title:      "title-" + id,
		State:      "To Do",
	}
}

func newTestState() *State {
	return NewState(1000, 10, 0, nil, AgentTotals{})
}

func TestNextAttempt(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		current *int
		want    int
	}{
		{name: "nil returns 1", current: nil, want: 1},
		{name: "pointer to 0 returns 1", current: new(0), want: 1},
		{name: "pointer to 1 returns 2", current: new(1), want: 2},
		{name: "pointer to 5 returns 6", current: new(5), want: 6},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := NextAttempt(tt.current)
			if got != tt.want {
				t.Errorf("NextAttempt(%v) = %d, want %d", tt.current, got, tt.want)
			}
		})
	}
}

func TestCancelRetry(t *testing.T) {
	t.Parallel()

	t.Run("no-op when entry does not exist", func(t *testing.T) {
		t.Parallel()

		s := newTestState()
		CancelRetry(s, "nonexistent")

		if len(s.RetryAttempts) != 0 {
			t.Errorf("RetryAttempts length = %d, want 0", len(s.RetryAttempts))
		}
	})

	t.Run("stops timer and removes entry", func(t *testing.T) {
		t.Parallel()

		s := newTestState()
		timer := time.AfterFunc(time.Hour, func() {})
		s.RetryAttempts["ISS-1"] = &RetryEntry{
			IssueID:     "ISS-1",
			Identifier:  "ISS-1",
			Attempt:     1,
			DueAtMS:     time.Now().UnixMilli() + 3600000,
			Error:       "some error",
			TimerHandle: timer,
		}

		CancelRetry(s, "ISS-1")

		if _, exists := s.RetryAttempts["ISS-1"]; exists {
			t.Error("CancelRetry(ISS-1) did not remove entry from RetryAttempts")
		}
		// Timer.Stop returns false if already stopped; confirm it was stopped.
		if timer.Stop() {
			t.Error("CancelRetry(ISS-1) did not stop the timer")
		}
	})

	t.Run("nil timer handle does not panic", func(t *testing.T) {
		t.Parallel()

		s := newTestState()
		s.RetryAttempts["ISS-2"] = &RetryEntry{
			IssueID:     "ISS-2",
			Identifier:  "ISS-2",
			Attempt:     1,
			DueAtMS:     time.Now().UnixMilli(),
			TimerHandle: nil,
		}

		CancelRetry(s, "ISS-2")

		if _, exists := s.RetryAttempts["ISS-2"]; exists {
			t.Error("CancelRetry(ISS-2) did not remove entry with nil TimerHandle")
		}
	})

	t.Run("does not modify claimed set", func(t *testing.T) {
		t.Parallel()

		s := newTestState()
		s.Claimed["ISS-3"] = struct{}{}
		s.RetryAttempts["ISS-3"] = &RetryEntry{
			IssueID:     "ISS-3",
			TimerHandle: nil,
		}

		CancelRetry(s, "ISS-3")

		if _, claimed := s.Claimed["ISS-3"]; !claimed {
			t.Error("CancelRetry(ISS-3) removed entry from Claimed, want preserved")
		}
	})
}

func TestScheduleRetry(t *testing.T) {
	t.Parallel()

	t.Run("fresh schedule creates correct entry", func(t *testing.T) {
		t.Parallel()

		s := newTestState()
		before := time.Now().UnixMilli()

		ScheduleRetry(s, ScheduleRetryParams{
			IssueID:    "ISS-1",
			Identifier: "ISS-1",
			Attempt:    2,
			DelayMS:    5000,
			Error:      "some error",
		}, func(_ string) {})

		after := time.Now().UnixMilli()

		entry, exists := s.RetryAttempts["ISS-1"]
		if !exists {
			t.Fatal("ScheduleRetry() did not create RetryAttempts entry")
		}
		if entry.IssueID != "ISS-1" {
			t.Errorf("RetryEntry.IssueID = %q, want %q", entry.IssueID, "ISS-1")
		}
		if entry.Identifier != "ISS-1" {
			t.Errorf("RetryEntry.Identifier = %q, want %q", entry.Identifier, "ISS-1")
		}
		if entry.Attempt != 2 {
			t.Errorf("RetryEntry.Attempt = %d, want %d", entry.Attempt, 2)
		}
		if entry.Error != "some error" {
			t.Errorf("RetryEntry.Error = %q, want %q", entry.Error, "some error")
		}
		if entry.TimerHandle == nil {
			t.Error("RetryEntry.TimerHandle = nil, want non-nil")
		}
		// DueAtMS should be between before+5000 and after+5000.
		wantMin := before + 5000
		wantMax := after + 5000
		if entry.DueAtMS < wantMin || entry.DueAtMS > wantMax {
			t.Errorf("RetryEntry.DueAtMS = %d, want between %d and %d", entry.DueAtMS, wantMin, wantMax)
		}
		// Clean up timer.
		entry.TimerHandle.Stop()
	})

	t.Run("replaces existing retry and stops old timer", func(t *testing.T) {
		t.Parallel()

		s := newTestState()
		oldTimer := time.AfterFunc(time.Hour, func() {})
		s.RetryAttempts["ISS-1"] = &RetryEntry{
			IssueID:      "ISS-1",
			Attempt:      1,
			ReactionKind: ReactionKindCI,
			TimerHandle:  oldTimer,
		}

		var buf bytes.Buffer
		log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

		ScheduleRetry(s, ScheduleRetryParams{
			IssueID:      "ISS-1",
			Identifier:   "ISS-1",
			Attempt:      2,
			DelayMS:      1000,
			Error:        "retry again",
			ReactionKind: ReactionKindReview,
			Logger:       log,
		}, func(_ string) {})

		entry := s.RetryAttempts["ISS-1"]
		if entry.Attempt != 2 {
			t.Errorf("RetryEntry.Attempt = %d, want %d", entry.Attempt, 2)
		}
		if oldTimer.Stop() {
			t.Error("old timer was not stopped by ScheduleRetry")
		}

		output := buf.String()
		if !strings.Contains(output, "level=WARN") {
			t.Errorf("log output = %q, want a Warn-level record", output)
		}
		if !strings.Contains(output, "retry slot displaced") {
			t.Errorf("log output = %q, want message %q", output, "retry slot displaced")
		}
		if !strings.Contains(output, "challenger_kind=review") {
			t.Errorf("log output = %q, want challenger_kind=review", output)
		}
		if !strings.Contains(output, "incumbent_kind=ci") {
			t.Errorf("log output = %q, want incumbent_kind=ci", output)
		}
		if !strings.Contains(output, "incumbent_attempt=1") {
			t.Errorf("log output = %q, want incumbent_attempt=1", output)
		}

		// Clean up new timer.
		entry.TimerHandle.Stop()
	})

	for _, tt := range []struct {
		name    string
		issueID string
		delayMS int64
	}{
		{name: "timer fires callback with correct issueID", issueID: "ISS-FIRE", delayMS: 1},
		{name: "zero delay fires nearly immediately", issueID: "ISS-ZERO", delayMS: 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := newTestState()
			fired := make(chan string, 1)

			ScheduleRetry(s, ScheduleRetryParams{
				IssueID:    tt.issueID,
				Identifier: tt.issueID,
				Attempt:    1,
				DelayMS:    tt.delayMS,
			}, func(issueID string) {
				fired <- issueID
			})

			if got := waittest.Receive(t, fired, "retry timer fire"); got != tt.issueID {
				t.Errorf("onFire callback received issueID = %q, want %q", got, tt.issueID)
			}
		})
	}
}

func TestRetrySlotIncumbent(t *testing.T) {
	t.Parallel()

	t.Run("nil on free slot", func(t *testing.T) {
		t.Parallel()

		s := newTestState()

		got := retrySlotIncumbent(s, "ISS-FREE")

		if got != nil {
			t.Errorf("retrySlotIncumbent(free slot) = %v, want nil", got)
		}
	})

	t.Run("returns the stored entry on an occupied slot", func(t *testing.T) {
		t.Parallel()

		s := newTestState()
		entry := &RetryEntry{IssueID: "ISS-1", Attempt: 3, ReactionKind: ReactionKindCI}
		s.RetryAttempts["ISS-1"] = entry

		got := retrySlotIncumbent(s, "ISS-1")

		if got != entry {
			t.Errorf("retrySlotIncumbent(occupied slot) = %v, want %v (the stored entry)", got, entry)
		}
	})
}

func TestLogRetrySlotDeferral(t *testing.T) {
	t.Parallel()

	t.Run("emits one Debug record with the expected attributes", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer
		log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		incumbent := &RetryEntry{ReactionKind: ReactionKindCI, Attempt: 4, DueAtMS: 123456}

		logRetrySlotDeferral(log, "review", incumbent)

		output := buf.String()
		if !strings.Contains(output, "level=DEBUG") {
			t.Errorf("log output = %q, want a Debug-level record", output)
		}
		if !strings.Contains(output, "retry slot occupied, deferring") {
			t.Errorf("log output = %q, want message %q", output, "retry slot occupied, deferring")
		}
		if !strings.Contains(output, "challenger_kind=review") {
			t.Errorf("log output = %q, want challenger_kind=review", output)
		}
		if !strings.Contains(output, "incumbent_kind=ci") {
			t.Errorf("log output = %q, want incumbent_kind=ci", output)
		}
		if !strings.Contains(output, "incumbent_attempt=4") {
			t.Errorf("log output = %q, want incumbent_attempt=4", output)
		}
		if !strings.Contains(output, "incumbent_due_at_ms=123456") {
			t.Errorf("log output = %q, want incumbent_due_at_ms=123456", output)
		}
	})

	t.Run("nil logger falls back to slog.Default without panicking", func(t *testing.T) {
		t.Parallel()

		incumbent := &RetryEntry{ReactionKind: ReactionKindCI, Attempt: 1}

		logRetrySlotDeferral(nil, "review", incumbent)
	})

	t.Run("empty incumbent reaction kind reports the literal continuation", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer
		log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		incumbent := &RetryEntry{ReactionKind: "", Attempt: 1}

		logRetrySlotDeferral(log, "ci", incumbent)

		output := buf.String()
		if !strings.Contains(output, "incumbent_kind=continuation") {
			t.Errorf("log output = %q, want incumbent_kind=continuation", output)
		}
	})
}

func TestDispatchIssue(t *testing.T) {
	t.Parallel()

	t.Run("first dispatch claims issue and creates running entry", func(t *testing.T) {
		t.Parallel()

		s := newTestState()
		issue := testIssue("ISS-1")
		workerDone := make(chan struct{})

		DispatchIssue(context.Background(), s, issue, nil, "", func(_ context.Context, _ domain.Issue, _ *int) {
			close(workerDone)
		})

		waittest.Receive(t, workerDone, "worker goroutine execution")

		if _, claimed := s.Claimed[issue.ID]; !claimed {
			t.Error("DispatchIssue() did not add issue to Claimed set")
		}

		// Running entry must exist.
		entry, exists := s.Running[issue.ID]
		if !exists {
			t.Fatal("DispatchIssue() did not create Running entry")
		}

		if got := len(s.Running); got != 1 {
			t.Errorf("len(Running) = %d, want 1", got)
		}

		if entry.Identifier != issue.Identifier {
			t.Errorf("RunningEntry.Identifier = %q, want %q", entry.Identifier, issue.Identifier)
		}
		if entry.Issue.ID != issue.ID {
			t.Errorf("RunningEntry.Issue.ID = %q, want %q", entry.Issue.ID, issue.ID)
		}
		if entry.SessionID != "" {
			t.Errorf("RunningEntry.SessionID = %q, want empty", entry.SessionID)
		}
		if entry.ThreadID != "" {
			t.Errorf("RunningEntry.ThreadID = %q, want empty", entry.ThreadID)
		}
		if entry.TurnID != "" {
			t.Errorf("RunningEntry.TurnID = %q, want empty", entry.TurnID)
		}
		if entry.AgentPID != "" {
			t.Errorf("RunningEntry.AgentPID = %q, want empty", entry.AgentPID)
		}
		if entry.LastAgentEvent != "" {
			t.Errorf("RunningEntry.LastAgentEvent = %q, want empty", entry.LastAgentEvent)
		}
		if !entry.LastAgentTimestamp.IsZero() {
			t.Errorf("RunningEntry.LastAgentTimestamp = %v, want zero", entry.LastAgentTimestamp)
		}
		if entry.LastAgentMessage != "" {
			t.Errorf("RunningEntry.LastAgentMessage = %q, want empty", entry.LastAgentMessage)
		}
		if entry.AgentInputTokens != 0 {
			t.Errorf("RunningEntry.AgentInputTokens = %d, want 0", entry.AgentInputTokens)
		}
		if entry.AgentOutputTokens != 0 {
			t.Errorf("RunningEntry.AgentOutputTokens = %d, want 0", entry.AgentOutputTokens)
		}
		if entry.AgentTotalTokens != 0 {
			t.Errorf("RunningEntry.AgentTotalTokens = %d, want 0", entry.AgentTotalTokens)
		}
		if entry.LastReportedInputTokens != 0 {
			t.Errorf("RunningEntry.LastReportedInputTokens = %d, want 0", entry.LastReportedInputTokens)
		}
		if entry.LastReportedOutputTokens != 0 {
			t.Errorf("RunningEntry.LastReportedOutputTokens = %d, want 0", entry.LastReportedOutputTokens)
		}
		if entry.LastReportedTotalTokens != 0 {
			t.Errorf("RunningEntry.LastReportedTotalTokens = %d, want 0", entry.LastReportedTotalTokens)
		}
		if entry.TurnCount != 0 {
			t.Errorf("RunningEntry.TurnCount = %d, want 0", entry.TurnCount)
		}

		// RetryAttempt nil for first dispatch.
		if entry.RetryAttempt != nil {
			t.Errorf("RunningEntry.RetryAttempt = %v, want nil", entry.RetryAttempt)
		}
	})

	t.Run("WorkerDone is open at dispatch and closes once the worker context is cancelled", func(t *testing.T) {
		t.Parallel()

		s := newTestState()
		workerStarted := make(chan struct{})
		workerDone := make(chan struct{})

		DispatchIssue(context.Background(), s, testIssue("ISS-WD"), nil, "", func(ctx context.Context, _ domain.Issue, _ *int) {
			close(workerStarted)
			<-ctx.Done()
			close(workerDone)
		})
		<-workerStarted

		entry := s.Running["ISS-WD"]
		if entry.WorkerDone == nil {
			t.Fatal("RunningEntry.WorkerDone = nil, want non-nil")
		}
		select {
		case <-entry.WorkerDone:
			t.Fatal("RunningEntry.WorkerDone already closed before cancellation")
		default:
		}

		entry.CancelFunc()
		<-workerDone

		waittest.Receive(t, entry.WorkerDone, "RunningEntry.WorkerDone closing after cancellation")
	})

	t.Run("StartedAt is recent UTC", func(t *testing.T) {
		t.Parallel()

		s := newTestState()
		before := time.Now().UTC()
		workerDone := make(chan struct{})

		DispatchIssue(context.Background(), s, testIssue("ISS-T"), nil, "", func(_ context.Context, _ domain.Issue, _ *int) {
			close(workerDone)
		})
		<-workerDone

		after := time.Now().UTC()
		entry := s.Running["ISS-T"]

		if entry.StartedAt.Before(before) || entry.StartedAt.After(after) {
			t.Errorf("RunningEntry.StartedAt = %v, want between %v and %v", entry.StartedAt, before, after)
		}
	})

	t.Run("retry dispatch sets RetryAttempt", func(t *testing.T) {
		t.Parallel()

		s := newTestState()
		workerDone := make(chan struct{})

		DispatchIssue(context.Background(), s, testIssue("ISS-R"), new(3), "", func(_ context.Context, _ domain.Issue, _ *int) {
			close(workerDone)
		})
		<-workerDone

		entry := s.Running["ISS-R"]
		if entry.RetryAttempt == nil {
			t.Fatal("RunningEntry.RetryAttempt = nil, want non-nil")
		}
		if *entry.RetryAttempt != 3 {
			t.Errorf("RunningEntry.RetryAttempt = %d, want 3", *entry.RetryAttempt)
		}
	})

	t.Run("CancelFunc is non-nil", func(t *testing.T) {
		t.Parallel()

		s := newTestState()
		workerDone := make(chan struct{})

		DispatchIssue(context.Background(), s, testIssue("ISS-C"), nil, "", func(_ context.Context, _ domain.Issue, _ *int) {
			close(workerDone)
		})
		<-workerDone

		entry := s.Running["ISS-C"]
		if entry.CancelFunc == nil {
			t.Error("RunningEntry.CancelFunc = nil, want non-nil")
		}
	})

	t.Run("worker receives valid context issue and attempt", func(t *testing.T) {
		t.Parallel()

		s := newTestState()
		issue := testIssue("ISS-W")

		type workerArgs struct {
			ctx     context.Context
			issue   domain.Issue
			attempt *int
		}
		ch := make(chan workerArgs, 1)

		DispatchIssue(context.Background(), s, issue, new(2), "", func(ctx context.Context, iss domain.Issue, att *int) {
			ch <- workerArgs{ctx: ctx, issue: iss, attempt: att}
		})

		args := waittest.Receive(t, ch, "worker goroutine execution")
		if args.ctx == nil {
			t.Error("worker received nil context")
		}
		if args.issue.ID != issue.ID {
			t.Errorf("worker received issue.ID = %q, want %q", args.issue.ID, issue.ID)
		}
		if args.attempt == nil || *args.attempt != 2 {
			t.Errorf("worker received attempt = %v, want pointer to 2", args.attempt)
		}
	})

	t.Run("worker context is cancellable via stored CancelFunc", func(t *testing.T) {
		t.Parallel()

		s := newTestState()
		ch := make(chan context.Context, 1)

		DispatchIssue(context.Background(), s, testIssue("ISS-CTX"), nil, "", func(ctx context.Context, _ domain.Issue, _ *int) {
			ch <- ctx
		})

		workerCtx := waittest.Receive(t, ch, "worker execution")

		// Cancel via the stored CancelFunc.
		entry := s.Running["ISS-CTX"]
		entry.CancelFunc()

		waittest.Receive(t, workerCtx.Done(), "worker context cancellation by CancelFunc")
	})

	t.Run("existing retry entry is cleared on dispatch", func(t *testing.T) {
		t.Parallel()

		s := newTestState()
		timer := time.AfterFunc(time.Hour, func() {})
		s.RetryAttempts["ISS-X"] = &RetryEntry{
			IssueID:     "ISS-X",
			Identifier:  "ISS-X",
			Attempt:     1,
			TimerHandle: timer,
		}
		s.Claimed["ISS-X"] = struct{}{}
		workerDone := make(chan struct{})

		DispatchIssue(context.Background(), s, testIssue("ISS-X"), new(2), "", func(_ context.Context, _ domain.Issue, _ *int) {
			close(workerDone)
		})
		<-workerDone

		if _, exists := s.RetryAttempts["ISS-X"]; exists {
			t.Error("DispatchIssue() did not clear existing retry entry")
		}
		// Timer should have been stopped.
		if timer.Stop() {
			t.Error("DispatchIssue() did not stop existing retry timer")
		}
	})

	t.Run("nil workerFn panics", func(t *testing.T) {
		t.Parallel()

		s := newTestState()
		defer func() {
			r := recover()
			if r == nil {
				t.Fatal("DispatchIssue(nil workerFn) did not panic")
			}
			msg, ok := r.(string)
			if !ok {
				t.Fatalf("panic value type = %T, want string", r)
			}
			if msg != "DispatchIssue: nil WorkerFunc" {
				t.Errorf("panic message = %q, want %q", msg, "DispatchIssue: nil WorkerFunc")
			}
		}()

		DispatchIssue(context.Background(), s, testIssue("ISS-P"), nil, "", nil)
	})
}

func TestDispatchIssue_TokenCeilingContexts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		trigger     func(entry *RunningEntry)
		wantCause   error
		wantRunDone bool
	}{
		{
			name:      "CeilingCancelFunc cancels the worker context with the ceiling cause and leaves the run context live",
			trigger:   func(entry *RunningEntry) { entry.CeilingCancelFunc() },
			wantCause: errCeilingStop,
		},
		{
			name:        "CancelFunc cancels both the run and worker contexts with context.Canceled",
			trigger:     func(entry *RunningEntry) { entry.CancelFunc() },
			wantCause:   context.Canceled,
			wantRunDone: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := newTestState()
			ch := make(chan context.Context, 1)
			DispatchIssue(context.Background(), s, testIssue("ISS-TC"), nil, "", func(ctx context.Context, _ domain.Issue, _ *int) {
				ch <- ctx
			})

			workerCtx := waittest.Receive(t, ch, "worker execution")

			entry := s.Running["ISS-TC"]
			if entry.CeilingCancelFunc == nil {
				t.Fatal("RunningEntry.CeilingCancelFunc = nil, want non-nil")
			}
			tt.trigger(entry)

			waittest.Receive(t, workerCtx.Done(), "worker context cancellation")
			if cause := context.Cause(workerCtx); !errors.Is(cause, tt.wantCause) {
				t.Errorf("context.Cause(workerCtx) = %v, want %v", cause, tt.wantCause)
			}

			if runDone := runContextFrom(workerCtx).Err() != nil; runDone != tt.wantRunDone {
				t.Errorf("run context done = %v, want %v", runDone, tt.wantRunDone)
			}
		})
	}
}

// TestDispatchIssue_DispatchID covers dispatch-ID minting and context
// propagation: two dispatches mint non-empty, distinct dispatch IDs, and
// each worker's context carries the dispatch ID [DispatchIssue] stored on
// its own [RunningEntry].
func TestDispatchIssue_DispatchID(t *testing.T) {
	t.Parallel()

	t.Run("two distinct issues mint distinct non-empty dispatch IDs", func(t *testing.T) {
		t.Parallel()

		s := newTestState()
		ch := make(chan string, 2)
		worker := func(ctx context.Context, _ domain.Issue, _ *int) {
			ch <- dispatchIDFromContext(ctx)
		}

		DispatchIssue(context.Background(), s, testIssue("ISS-DID-A"), nil, "", worker)
		idA := s.Running["ISS-DID-A"].DispatchID

		DispatchIssue(context.Background(), s, testIssue("ISS-DID-B"), nil, "", worker)
		idB := s.Running["ISS-DID-B"].DispatchID

		if idA == "" || idB == "" {
			t.Fatalf("RunningEntry.DispatchID = (%q, %q), want both non-empty", idA, idB)
		}
		if idA == idB {
			t.Fatalf("RunningEntry.DispatchID = %q for both issues, want distinct values", idA)
		}

		want := map[string]bool{idA: true, idB: true}
		for range 2 {
			got := waittest.Receive(t, ch, "worker goroutine execution")
			if !want[got] {
				t.Errorf("dispatchIDFromContext(workerCtx) = %q, want one of %q or %q", got, idA, idB)
			}
			delete(want, got)
		}
		if len(want) != 0 {
			t.Errorf("worker contexts did not carry both dispatch IDs; missing %v", want)
		}
	})

	t.Run("re-dispatching the same issue mints a new dispatch ID", func(t *testing.T) {
		t.Parallel()

		s := newTestState()
		ch := make(chan string, 1)
		worker := func(ctx context.Context, _ domain.Issue, _ *int) {
			ch <- dispatchIDFromContext(ctx)
		}

		DispatchIssue(context.Background(), s, testIssue("ISS-DID-REDISPATCH"), nil, "", worker)
		first := s.Running["ISS-DID-REDISPATCH"].DispatchID
		got := waittest.Receive(t, ch, "first worker goroutine execution")
		if got != first {
			t.Fatalf("first dispatch: dispatchIDFromContext(ctx) = %q, want %q", got, first)
		}

		DispatchIssue(context.Background(), s, testIssue("ISS-DID-REDISPATCH"), nil, "", worker)
		second := s.Running["ISS-DID-REDISPATCH"].DispatchID
		got = waittest.Receive(t, ch, "second worker goroutine execution")
		if got != second {
			t.Fatalf("second dispatch: dispatchIDFromContext(ctx) = %q, want %q", got, second)
		}

		if first == "" || second == "" {
			t.Fatalf("RunningEntry.DispatchID = (%q, %q), want both non-empty", first, second)
		}
		if first == second {
			t.Fatalf("RunningEntry.DispatchID = %q for both dispatches, want distinct values", first)
		}
	})
}

// fakeBlockerResolver is a test double for BlockerResolver. Both
// functions default to a no-op when nil: NeedsRead reports false and
// Resolve returns the issue unchanged. Every Resolve call is recorded
// in callOrder, in the order EvaluateCandidate makes them.
type fakeBlockerResolver struct {
	needsReadFn func(domain.Issue) bool
	resolveFn   func(context.Context, domain.Issue) (domain.Issue, error)
	callOrder   []string
}

func (f *fakeBlockerResolver) NeedsRead(issue domain.Issue) bool {
	if f.needsReadFn == nil {
		return false
	}
	return f.needsReadFn(issue)
}

func (f *fakeBlockerResolver) Resolve(ctx context.Context, issue domain.Issue) (domain.Issue, error) {
	f.callOrder = append(f.callOrder, issue.ID)
	if f.resolveFn == nil {
		return issue, nil
	}
	return f.resolveFn(ctx, issue)
}

func TestEvaluateCandidate(t *testing.T) {
	t.Parallel()

	active := []string{"To Do"}
	terminal := []string{"Done"}
	activeSet := stateSet(active)
	terminalSet := stateSet(terminal)

	readErr := &domain.TrackerError{Kind: domain.ErrTrackerTransport, Message: "boom"}

	tests := []struct {
		name            string
		issue           domain.Issue
		resolver        *fakeBlockerResolver
		wantDispatch    bool
		wantReason      SkipReason
		wantErr         error
		wantResolverLen int
	}{
		{
			name:            "ineligible candidate makes zero resolver calls",
			issue:           domain.Issue{ID: "", Identifier: "X-1", Title: "T", State: "To Do"},
			resolver:        &fakeBlockerResolver{needsReadFn: func(domain.Issue) bool { return true }},
			wantDispatch:    false,
			wantReason:      SkipIneligible,
			wantResolverLen: 0,
		},
		{
			name:         "eligible with no blockers dispatches",
			issue:        domain.Issue{ID: "1", Identifier: "X-1", Title: "T", State: "To Do"},
			wantDispatch: true,
			wantReason:   SkipNone,
		},
		{
			name: "eligible with only a terminal blocker dispatches",
			issue: domain.Issue{
				ID: "1", Identifier: "X-1", Title: "T", State: "To Do",
				BlockedBy: []domain.BlockerRef{{ID: "b", State: "Done"}},
			},
			wantDispatch: true,
			wantReason:   SkipNone,
		},
		{
			name: "eligible with a non-terminal blocker holds as blocked_by",
			issue: domain.Issue{
				ID: "1", Identifier: "X-1", Title: "T", State: "To Do",
				BlockedBy: []domain.BlockerRef{{ID: "b", State: "To Do"}},
			},
			wantDispatch: false,
			wantReason:   SkipBlockedBy,
		},
		{
			name: "resolver read failure holds as blockers_unresolved and carries the error",
			issue: domain.Issue{
				ID: "1", Identifier: "X-1", Title: "T", State: "To Do", BlockersUnresolved: true,
			},
			resolver: &fakeBlockerResolver{
				needsReadFn: func(domain.Issue) bool { return true },
				resolveFn: func(_ context.Context, issue domain.Issue) (domain.Issue, error) {
					issue.BlockersUnresolved = true
					return issue, readErr
				},
			},
			wantDispatch:    false,
			wantReason:      SkipBlockersUnresolved,
			wantErr:         readErr,
			wantResolverLen: 1,
		},
		{
			name: "producer-declared incomplete list with no read attempted",
			issue: domain.Issue{
				ID: "1", Identifier: "X-1", Title: "T", State: "To Do", BlockersUnresolved: true,
			},
			resolver:        &fakeBlockerResolver{needsReadFn: func(domain.Issue) bool { return false }},
			wantDispatch:    false,
			wantReason:      SkipBlockersIncomplete,
			wantResolverLen: 0,
		},
		{
			name: "a resolver error holds the candidate even when it leaves the flag false",
			issue: domain.Issue{
				ID: "1", Identifier: "X-1", Title: "T", State: "To Do", BlockersUnresolved: true,
			},
			resolver: &fakeBlockerResolver{
				needsReadFn: func(domain.Issue) bool { return true },
				resolveFn: func(_ context.Context, issue domain.Issue) (domain.Issue, error) {
					issue.BlockersUnresolved = false
					return issue, readErr
				},
			},
			wantDispatch:    false,
			wantReason:      SkipBlockersUnresolved,
			wantErr:         readErr,
			wantResolverLen: 1,
		},
		{
			name: "nil resolver reproduces the gate without blocker reads when blocked",
			issue: domain.Issue{
				ID: "1", Identifier: "X-1", Title: "T", State: "To Do",
				BlockedBy: []domain.BlockerRef{{ID: "b", State: "To Do"}},
			},
			resolver:     nil,
			wantDispatch: false,
			wantReason:   SkipBlockedBy,
		},
		{
			name:         "nil resolver reproduces the gate without blocker reads when eligible",
			issue:        domain.Issue{ID: "1", Identifier: "X-1", Title: "T", State: "To Do"},
			resolver:     nil,
			wantDispatch: true,
			wantReason:   SkipNone,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := NewState(1000, 10, 0, nil, AgentTotals{})
			pass := &TickResolution{}

			var resolver BlockerResolver
			if tt.resolver != nil {
				resolver = tt.resolver
			}

			got := EvaluateCandidate(context.Background(), tt.issue, s, activeSet, terminalSet, resolver, pass)

			if got.Dispatch != tt.wantDispatch {
				t.Errorf("EvaluateCandidate(%q).Dispatch = %t, want %t", tt.issue.Identifier, got.Dispatch, tt.wantDispatch)
			}
			if got.Reason != tt.wantReason {
				t.Errorf("EvaluateCandidate(%q).Reason = %q, want %q", tt.issue.Identifier, got.Reason, tt.wantReason)
			}
			if tt.wantErr != nil {
				if !errors.Is(got.Err, tt.wantErr) {
					t.Errorf("EvaluateCandidate(%q).Err = %v, want %v", tt.issue.Identifier, got.Err, tt.wantErr)
				}
			} else if got.Err != nil {
				t.Errorf("EvaluateCandidate(%q).Err = %v, want nil", tt.issue.Identifier, got.Err)
			}
			if tt.resolver != nil && len(tt.resolver.callOrder) != tt.wantResolverLen {
				t.Errorf("resolver calls = %d, want %d", len(tt.resolver.callOrder), tt.wantResolverLen)
			}
		})
	}
}

func dispatchable(issue domain.Issue, state *State, active, terminal []string) bool {
	return EvaluateCandidate(context.Background(), issue, state, stateSet(active), stateSet(terminal), nil, &TickResolution{}).Dispatch
}

func TestClassifyBlockerFailureClass(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		err            error
		wantDeployment bool
	}{
		{
			name:           "ErrNoBlockerReader is deployment class",
			err:            domain.ErrNoBlockerReader,
			wantDeployment: true,
		},
		{
			name:           "auth error is deployment class",
			err:            &domain.TrackerError{Kind: domain.ErrTrackerAuth},
			wantDeployment: true,
		},
		{
			name:           "not found error is deployment class",
			err:            &domain.TrackerError{Kind: domain.ErrTrackerNotFound, Status: 404},
			wantDeployment: true,
		},
		{
			name:           "payload error is deployment class",
			err:            &domain.TrackerError{Kind: domain.ErrTrackerPayload},
			wantDeployment: true,
		},
		{
			name:           "api error with status 403 is deployment class",
			err:            &domain.TrackerError{Kind: domain.ErrTrackerAPI, Status: 403},
			wantDeployment: true,
		},
		{
			name:           "api error with status 429 is deployment class",
			err:            &domain.TrackerError{Kind: domain.ErrTrackerAPI, Status: 429},
			wantDeployment: true,
		},
		{
			name:           "api error with status 423 is deployment class",
			err:            &domain.TrackerError{Kind: domain.ErrTrackerAPI, Status: 423},
			wantDeployment: true,
		},
		{
			name:           "api error with status 405 is deployment class",
			err:            &domain.TrackerError{Kind: domain.ErrTrackerAPI, Status: 405},
			wantDeployment: true,
		},
		{
			name:           "api error with status 410 is deployment class",
			err:            &domain.TrackerError{Kind: domain.ErrTrackerAPI, Status: 410},
			wantDeployment: true,
		},
		{
			name:           "api error with status 500 stays transient",
			err:            &domain.TrackerError{Kind: domain.ErrTrackerAPI, Status: 500},
			wantDeployment: false,
		},
		{
			name:           "transport error stays transient",
			err:            &domain.TrackerError{Kind: domain.ErrTrackerTransport},
			wantDeployment: false,
		},
		{
			name:           "cancelled context stays transient",
			err:            context.Canceled,
			wantDeployment: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := classifyBlockerFailureClass(tt.err)
			if got != tt.wantDeployment {
				t.Errorf("classifyBlockerFailureClass(%v) = %t, want %t", tt.err, got, tt.wantDeployment)
			}
		})
	}
}

// TestEvaluateCandidate_HaltLatch pins that once a deployment-class
// failure halts a pass, every later candidate needing a read is held
// with zero further resolver calls, and the halting error is recorded
// only against the candidate whose own read produced it.
func TestEvaluateCandidate_HaltLatch(t *testing.T) {
	t.Parallel()

	active := []string{"To Do"}
	terminal := []string{"Done"}
	activeSet := stateSet(active)
	terminalSet := stateSet(terminal)

	deploymentErr := &domain.TrackerError{Kind: domain.ErrTrackerAuth}

	s := NewState(1000, 10, 0, nil, AgentTotals{})
	pass := &TickResolution{}

	resolver := &fakeBlockerResolver{
		needsReadFn: func(domain.Issue) bool { return true },
		resolveFn: func(_ context.Context, issue domain.Issue) (domain.Issue, error) {
			issue.BlockersUnresolved = true
			return issue, deploymentErr
		},
	}

	first := domain.Issue{ID: "1", Identifier: "X-1", Title: "T", State: "To Do", BlockersUnresolved: true}
	second := domain.Issue{ID: "2", Identifier: "X-2", Title: "T", State: "To Do", BlockersUnresolved: true}
	third := domain.Issue{ID: "3", Identifier: "X-3", Title: "T", State: "To Do", BlockersUnresolved: true}

	got1 := EvaluateCandidate(context.Background(), first, s, activeSet, terminalSet, resolver, pass)
	if got1.Reason != SkipBlockersUnresolved || !errors.Is(got1.Err, deploymentErr) {
		t.Fatalf("first candidate decision = %+v, want reason %q carrying the halting error", got1, SkipBlockersUnresolved)
	}
	if !pass.halted {
		t.Fatal("pass.halted = false after a deployment-class failure, want true")
	}

	got2 := EvaluateCandidate(context.Background(), second, s, activeSet, terminalSet, resolver, pass)
	got3 := EvaluateCandidate(context.Background(), third, s, activeSet, terminalSet, resolver, pass)

	if len(resolver.callOrder) != 1 {
		t.Errorf("resolver calls after halt = %d, want 1 (only the candidate that halted the pass)", len(resolver.callOrder))
	}
	if got2.Reason != SkipBlockersUnresolved || got2.Err != nil {
		t.Errorf("halt-skipped candidate decision = %+v, want reason %q with no per-issue error", got2, SkipBlockersUnresolved)
	}
	if got3.Reason != SkipBlockersUnresolved || got3.Err != nil {
		t.Errorf("halt-skipped candidate decision = %+v, want reason %q with no per-issue error", got3, SkipBlockersUnresolved)
	}
	if pass.heldUnread != 2 {
		t.Errorf("pass.heldUnread = %d, want 2", pass.heldUnread)
	}
}

// TestEvaluateCandidate_TransientFailureDoesNotHalt pins that a
// transient-class failure holds only the candidate it happened to,
// and the pass keeps reading later candidates.
func TestEvaluateCandidate_TransientFailureDoesNotHalt(t *testing.T) {
	t.Parallel()

	active := []string{"To Do"}
	terminal := []string{"Done"}
	activeSet := stateSet(active)
	terminalSet := stateSet(terminal)

	transientErr := &domain.TrackerError{Kind: domain.ErrTrackerTransport}

	s := NewState(1000, 10, 0, nil, AgentTotals{})
	pass := &TickResolution{}

	resolver := &fakeBlockerResolver{
		needsReadFn: func(domain.Issue) bool { return true },
		resolveFn: func(_ context.Context, issue domain.Issue) (domain.Issue, error) {
			issue.BlockersUnresolved = true
			return issue, transientErr
		},
	}

	first := domain.Issue{ID: "1", Identifier: "X-1", Title: "T", State: "To Do", BlockersUnresolved: true}
	second := domain.Issue{ID: "2", Identifier: "X-2", Title: "T", State: "To Do", BlockersUnresolved: true}

	EvaluateCandidate(context.Background(), first, s, activeSet, terminalSet, resolver, pass)
	if pass.halted {
		t.Fatal("pass.halted = true after a transient-class failure, want false")
	}

	EvaluateCandidate(context.Background(), second, s, activeSet, terminalSet, resolver, pass)
	if len(resolver.callOrder) != 2 {
		t.Errorf("resolver calls = %d, want 2 (transient failure does not halt the pass)", len(resolver.callOrder))
	}
}

// budgetWindowIssueCount is the fixed number of needy candidates
// budgetWindowIssues returns: more than maxBlockerReadsPerPass, so the
// read budget binds in every test that uses this fixture.
const budgetWindowIssueCount = 6

// budgetWindowIssues returns budgetWindowIssueCount needy candidates
// that stay eligible and needy across as many passes as the caller
// drives: nothing in the table claims, runs, or exhausts them, so only
// a read outcome changes their state.
func budgetWindowIssues() []domain.Issue {
	issues := make([]domain.Issue, budgetWindowIssueCount)
	for i := range issues {
		id := fmt.Sprintf("N-%d", i+1)
		issues[i] = domain.Issue{ID: id, Identifier: id, Title: "T", State: "To Do", BlockersUnresolved: true}
	}
	return issues
}

func blockerQueue(ids ...string) []domain.Issue {
	issues := make([]domain.Issue, len(ids))
	for i, id := range ids {
		issues[i] = candidate(id, id)
		issues[i].BlockersUnresolved = !strings.HasSuffix(id, "-noread")
		if strings.HasSuffix(id, "-backend") {
			issues[i].Labels = []string{"backend"}
		}
	}
	return issues
}

func TestHandleTick_BlockerReadRounds(t *testing.T) {
	t.Parallel()

	type poll struct {
		arrives    string
		noFreeSlot bool
		want       []string
	}

	tests := []struct {
		name  string
		slots int
		queue []string
		setup func(h *runHarness)
		polls []poll
	}{
		{
			name:  "an issue arriving on top in mid-round goes first",
			queue: []string{"1-blocked", "2-blocked", "3-blocked", "4-blocked", "5-blocked"},
			polls: []poll{{}, {arrives: "0-ready", want: []string{"0-ready"}}},
		},
		{
			name:  "nothing starts ahead of an unread issue, across a tick without a free slot",
			slots: 1,
			queue: []string{"1-blocked", "2-blocked", "3-blocked", "4-blocked", "5-ready", "6-noread"},
			polls: []poll{{}, {noFreeSlot: true}, {want: []string{"5-ready"}}},
		},
		{
			name:  "issues held by their agent's usage limit leave reads for another agent",
			queue: []string{"1-ready", "2-ready", "3-ready", "4-ready", "5-ready-backend"},
			setup: func(h *runHarness) {
				h.state.UsageLimitHolds[UsageLimitHoldKey{AgentKind: "kind-a"}] = UsageLimitHold{ResetsAt: time.Now().Add(time.Hour)}
			},
			polls: []poll{{}, {want: []string{"5-ready-backend"}}},
		},
		{
			name:  "issues whose stage hop stays unconfirmed leave reads for the ones behind",
			queue: []string{"1-ready", "2-ready", "3-ready", "4-ready", "5-ready"},
			setup: func(h *runHarness) {
				for _, id := range []string{"1-ready", "2-ready", "3-ready", "4-ready"} {
					h.state.StageHops[id] = &StageHopEntry{Identifier: id, TargetLabel: "stage-x"}
				}
			},
			polls: []poll{{}, {want: []string{"5-ready"}}},
		},
		{
			name:  "issues whose comments stay unread leave reads for the ones behind",
			queue: []string{"1-ready", "2-ready", "3-ready", "4-ready", "5-ready"},
			setup: func(h *runHarness) {
				for _, id := range []string{"1-ready", "2-ready", "3-ready", "4-ready"} {
					h.state.ParkReleases[id] = &ParkedEntry{Identifier: id}
				}
				h.tracker.fetchCommentsFn = func(context.Context, string) ([]domain.Comment, error) {
					return nil, &domain.TrackerError{Kind: domain.ErrTrackerTransport}
				}
			},
			polls: []poll{{}, {want: []string{"5-ready"}}},
		},
		{
			name:  "a forbidden read does not hold an issue that needs none",
			queue: []string{"1-forbidden", "2-ready", "3-noread"},
			polls: []poll{{want: []string{"3-noread"}}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := runConfig(t, rawWithBackendRule(map[string]any{"kind": "kind-a", "command": "a-cmd"}, "kind-b"))
			cfg.Agent.MaxConcurrentAgents = cmp.Or(tt.slots, cfg.Agent.MaxConcurrentAgents)
			h := newRunHarness(t, cfg, "kind-a", "kind-b")
			h.build()
			t.Cleanup(h.state.WorkerWg.Wait)
			h.o.blockerResolver = &fakeBlockerResolver{
				needsReadFn: func(issue domain.Issue) bool { return issue.BlockersUnresolved },
				resolveFn: func(_ context.Context, issue domain.Issue) (domain.Issue, error) {
					if strings.HasSuffix(issue.ID, "-forbidden") {
						return issue, &domain.TrackerError{Kind: domain.ErrTrackerAPI, Status: 403}
					}
					issue.BlockersUnresolved = false
					if strings.HasSuffix(issue.ID, "-blocked") {
						issue.BlockedBy = []domain.BlockerRef{{ID: "dep", State: "To Do"}}
					}
					return issue, nil
				},
			}
			h.tracker.candidates = blockerQueue(tt.queue...)
			if tt.setup != nil {
				tt.setup(h)
			}

			for i, p := range tt.polls {
				if p.arrives != "" {
					h.tracker.candidates = append(h.tracker.candidates, blockerQueue(p.arrives)...)
				}
				delete(h.state.Running, "busy")
				if p.noFreeSlot {
					h.state.Running["busy"] = &RunningEntry{Issue: candidate("busy", "busy")}
				}
				before := maps.Clone(h.state.Running)

				h.o.handleTick(t.Context())

				var started []string
				for id := range h.state.Running {
					if before[id] == nil {
						started = append(started, id)
					}
				}
				slices.Sort(started)
				if !slices.Equal(started, p.want) {
					t.Errorf("handleTick() poll %d of queue %q started %q, want %q", i+1, tt.queue, started, p.want)
				}
			}
		})
	}
}
