package orchestrator

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/notify/render"
	"github.com/sortie-ai/sortie/internal/notify/route"
	"github.com/sortie-ai/sortie/internal/registry"
	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/waittest"
)

type mockRetryStore struct {
	storage.RetryEntryStore
	storage.StageHopStore
	storage.ParkedIssueStore
	storage.BudgetHoldNoticeStore
	reactionActivityLog
	livePassLog
	noopOutcomeRecorder
	noEscalationRecords
	unsupportedReactionObservationStore

	savedEntries   []storage.RetryEntry
	deletedIssueID []string

	upsertedAtRetryDelete int

	saveRetryEntryErr         error
	deleteRetryEntryErr       error
	runHistoryCount           int
	countRunHistoryByIssueErr error
	countedIssueIDs           []string
	absenceCounts             map[string]int
	absenceCountErr           error
	absenceCountedIssueIDs    []string

	tokenSum                 int64
	tokenCacheReads          int64
	tokenSessionCount        int
	tokenUnmeasured          int
	tokenUnaccounted         int
	tokenStoppedInFlight     int
	tokenRecordedCostUSD     float64
	tokenPriced              int
	tokenPartial             int
	tokenUnpriced            int
	sumTotalTokensByIssueErr error
	summedTokenIssueIDs      []string

	windowUsage storage.IssueTokenUsage

	markDispatchedCalls   int
	markDispatchedIssueID string
	markDispatchedKind    string
	markDispatchedErr     error

	latestRuns    map[string]storage.RunHistory
	latestRunsErr error

	parkedIssues     []storage.ParkedIssue
	deletedParkedIDs []string
	absenceResetOf   []string
	upsertParkedErr  error
	deleteParkedErr  error
	absenceResetErr  error

	budgetHoldNotices         []storage.BudgetHoldNotice
	upsertBudgetHoldNoticeErr error
}

var _ RetryTimerStore = (*mockRetryStore)(nil)

func (m *mockRetryStore) SaveRetryEntry(_ context.Context, entry storage.RetryEntry) error {
	m.savedEntries = append(m.savedEntries, entry)
	return m.saveRetryEntryErr
}

func (m *mockRetryStore) DeleteRetryEntry(_ context.Context, issueID string) error {
	m.deletedIssueID = append(m.deletedIssueID, issueID)
	m.upsertedAtRetryDelete = len(m.upserted)
	return m.deleteRetryEntryErr
}

func (m *mockRetryStore) CountRunHistoryByIssue(_ context.Context, issueID string) (int, error) {
	m.countedIssueIDs = append(m.countedIssueIDs, issueID)
	return m.runHistoryCount, m.countRunHistoryByIssueErr
}

func (m *mockRetryStore) QueryConsecutiveHandoffAbsenceCounts(_ context.Context, issueIDs []string) (map[string]int, error) {
	m.absenceCountedIssueIDs = append(m.absenceCountedIssueIDs, issueIDs...)
	if m.absenceCountErr != nil {
		return nil, m.absenceCountErr
	}
	result := make(map[string]int, len(issueIDs))
	for _, id := range issueIDs {
		result[id] = m.absenceCounts[id]
	}
	return result, nil
}

func (m *mockRetryStore) LatestAgentRuns(_ context.Context, _ []string) (map[string]storage.RunHistory, error) {
	return m.latestRuns, m.latestRunsErr
}

func (m *mockRetryStore) TokenUsageByIssue(_ context.Context, issueID string) (storage.IssueTokenUsage, error) {
	m.summedTokenIssueIDs = append(m.summedTokenIssueIDs, issueID)
	return storage.IssueTokenUsage{
		TotalTokens:        m.tokenSum,
		UncachedTokens:     m.tokenSum - m.tokenCacheReads,
		Sessions:           m.tokenSessionCount,
		UnmeasuredSessions: m.tokenUnmeasured,
		UnaccountedTurns:   m.tokenUnaccounted,
		StoppedInFlight:    m.tokenStoppedInFlight,
		RecordedCostUSD:    m.tokenRecordedCostUSD,
		PricedSessions:     m.tokenPriced,
		PartialSessions:    m.tokenPartial,
		UnpricedSessions:   m.tokenUnpriced,
	}, m.sumTotalTokensByIssueErr
}

func (m *mockRetryStore) UsageCompletedBetween(context.Context, time.Time, time.Time) (storage.IssueTokenUsage, error) {
	return m.windowUsage, nil
}

func (m *mockRetryStore) AppendRunHistory(_ context.Context, run storage.RunHistory) (storage.RunHistory, error) {
	return run, nil
}

func (m *mockRetryStore) UpsertReactionFingerprint(_ context.Context, _, _, _ string) error {
	return nil
}

func (m *mockRetryStore) GetReactionFingerprint(_ context.Context, _, _ string) (string, bool, error) {
	return "", false, nil
}

func (m *mockRetryStore) MarkReactionDispatched(_ context.Context, issueID, kind string) error {
	m.markDispatchedCalls++
	m.markDispatchedIssueID = issueID
	m.markDispatchedKind = kind
	return m.markDispatchedErr
}

func (m *mockRetryStore) DeleteReactionFingerprint(_ context.Context, _, _ string) error {
	return nil
}

func (m *mockRetryStore) UpsertParkedIssue(_ context.Context, entry storage.ParkedIssue) error {
	m.parkedIssues = append(m.parkedIssues, entry)
	return m.upsertParkedErr
}

func (m *mockRetryStore) DeleteParkedIssue(_ context.Context, issueID string) error {
	m.deletedParkedIDs = append(m.deletedParkedIDs, issueID)
	return m.deleteParkedErr
}

func (m *mockRetryStore) ResetHandoffAbsenceSequence(_ context.Context, issueID string) error {
	m.absenceResetOf = append(m.absenceResetOf, issueID)
	return m.absenceResetErr
}

func (m *mockRetryStore) UpsertBudgetHoldNotice(_ context.Context, notice storage.BudgetHoldNotice) error {
	m.budgetHoldNotices = append(m.budgetHoldNotices, notice)
	return m.upsertBudgetHoldNoticeErr
}

type mockRetryTracker struct {
	fetchedIssue domain.Issue
	fetchErr     error
	fetchCount   int
	fetchedID    string
	addLabelErr  error
	addedLabels  []string

	commentIssueErr error
	commentCalls    []mockRetryCommentCall
}

type mockRetryCommentCall struct {
	IssueID string
	Text    string
}

var _ domain.TrackerAdapter = (*mockRetryTracker)(nil)

func (m *mockRetryTracker) FetchCandidateIssues(_ context.Context) ([]domain.Issue, error) {
	panic("FetchCandidateIssues must not be called by HandleRetryTimer")
}

func (m *mockRetryTracker) SetTrackerStates(func() domain.TrackerStates) {}

func (m *mockRetryTracker) FetchIssueByID(_ context.Context, issueID string) (domain.Issue, error) {
	m.fetchCount++
	m.fetchedID = issueID
	return m.fetchedIssue, m.fetchErr
}

func (m *mockRetryTracker) FetchIssuesByStates(context.Context, []string) ([]domain.Issue, error) {
	panic("FetchIssuesByStates must not be called by HandleRetryTimer")
}

func (m *mockRetryTracker) FetchIssueStatesAndLabelsByIDs(context.Context, []string) (map[string]domain.IssueStateAndLabels, error) {
	return nil, nil
}

func (m *mockRetryTracker) FetchIssueStatesByIDs(context.Context, []string) (map[string]string, error) {
	panic("FetchIssueStatesByIDs must not be called by HandleRetryTimer")
}

func (m *mockRetryTracker) FetchIssueStatesByIdentifiers(context.Context, []string) (map[string]string, error) {
	panic("FetchIssueStatesByIdentifiers must not be called by HandleRetryTimer")
}

func (m *mockRetryTracker) FetchIssueComments(context.Context, string) ([]domain.Comment, error) {
	panic("FetchIssueComments must not be called by HandleRetryTimer")
}

func (m *mockRetryTracker) TransitionIssue(context.Context, string, string) error {
	panic("TransitionIssue must not be called by HandleRetryTimer")
}

// CommentIssue is reachable only from the budget hold notice path's
// detached goroutine, never synchronously from HandleRetryTimer.
func (m *mockRetryTracker) CommentIssue(_ context.Context, issueID, text string) (string, error) {
	m.commentCalls = append(m.commentCalls, mockRetryCommentCall{IssueID: issueID, Text: text})
	return commentResult(m.commentIssueErr)
}

func (m *mockRetryTracker) AddLabel(_ context.Context, _ string, label string) error {
	m.addedLabels = append(m.addedLabels, label)
	return m.addLabelErr
}

func (m *mockRetryTracker) RemoveLabel(_ context.Context, _ string, _ string) error { return nil }

func retryState(t *testing.T, id, identifier string, attempt int) *State {
	t.Helper()
	state := NewState(5000, 4, 0, nil, AgentTotals{})
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:    id,
		Identifier: identifier,
		Attempt:    attempt,
	}
	state.Claimed[id] = struct{}{}
	return state
}

func candidateIssue(id, identifier, st string) domain.Issue {
	return domain.Issue{
		ID:         id,
		Identifier: identifier,
		Title:      "title-" + identifier,
		State:      st,
	}
}

func defaultRetryParams(t *testing.T, store *mockRetryStore, tracker *mockRetryTracker) HandleRetryTimerParams {
	t.Helper()
	return HandleRetryTimerParams{
		Store:             store,
		TrackerAdapter:    tracker,
		Router:            route.NewRouter(tracker, nil, nil, nil),
		ActiveStates:      []string{"To Do", "In Progress"},
		TerminalStates:    []string{"Done"},
		MaxRetryBackoffMS: 300_000,
		MakeWorkerFn: func(_, _, _, _, _ string, _ domain.AgentAdapter, _ AttemptSettings) WorkerFunc {
			return func(_ context.Context, _ domain.Issue, _ *int) {}
		},
		AgentAdapterByKind: func(_ string) (domain.AgentAdapter, error) { return &mockAgentAdapter{}, nil },
		ResolveAttemptSettings: func(_ DispatchResolution) AttemptSettings {
			return AttemptSettings{}
		},
		OnRetryFire: noopRetryFire,
		Ctx:         context.Background(),
		Logger:      discardLogger(),
	}
}

var usageResetsAt = time.Date(2100, 1, 1, 12, 0, 0, 0, time.UTC)

func usageHeldState(id string, entry RetryEntry, holds ...UsageLimitHoldKey) *State {
	entry.AgentKind = "mock"
	state := frozenRetryState(id, entry)
	for _, key := range holds {
		state.UsageLimitHolds[key] = UsageLimitHold{ResetsAt: usageResetsAt}
	}
	return state
}

func usageFetchesIssue(id string) *mockRetryTracker {
	return &mockRetryTracker{fetchedIssue: candidateIssue(id, id, "To Do")}
}

func atUsageReset(p *HandleRetryTimerParams) {
	p.NowFunc = func() time.Time { return usageResetsAt }
	p.PollIntervalMS = 60_000
}

func workerSignals(ch chan<- struct{}) WorkerFunc {
	return func(context.Context, domain.Issue, *int) { ch <- struct{}{} }
}

func requireUsageDispatched(t *testing.T, id string, state *State, _ *mockRetryStore, _ *mockRetryTracker, workerCalled bool) {
	t.Helper()
	if _, running := state.Running[id]; !running || !workerCalled {
		t.Errorf("HandleRetryTimer: Running[%s] present = %v, worker invoked = %v, want both true", id, running, workerCalled)
	}
}

func requireUsageRearmed(attempt int) func(*testing.T, string, *State, *mockRetryStore, *mockRetryTracker, bool) {
	return func(t *testing.T, id string, state *State, store *mockRetryStore, _ *mockRetryTracker, _ bool) {
		t.Helper()
		stopRetryTimer(state, id)
		entry, queued := state.RetryAttempts[id]
		if !queued {
			t.Fatalf("RetryAttempts[%s] missing, want re-armed", id)
		}
		wantDue := usageResetsAt.Add(time.Minute).UnixMilli()
		if entry.Attempt != attempt || entry.DueAtMS != wantDue {
			t.Errorf("HandleRetryTimer re-armed attempt, due_at_ms = %d, %d, want %d, %d", entry.Attempt, entry.DueAtMS, attempt, wantDue)
		}
		if _, claimed := state.Claimed[id]; !claimed || len(state.Running) != 0 {
			t.Errorf("HandleRetryTimer claimed = %v, running = %d, want true, 0", claimed, len(state.Running))
		}
		if len(store.savedEntries) != 0 || len(store.deletedIssueID) != 0 {
			t.Errorf("persisted retry rows saved, deleted = %d, %v, want none touched", len(store.savedEntries), store.deletedIssueID)
		}
	}
}

func requireMoneyHold(t *testing.T, id string, state *State, store *mockRetryStore, tracker *mockRetryTracker) *BudgetExhaustedEntry {
	t.Helper()
	state.TrackerOpsWg.Wait()
	if _, claimed := state.Claimed[id]; claimed {
		t.Errorf("Claimed[%s] still present, want released", id)
	}
	if _, retrying := state.RetryAttempts[id]; retrying {
		t.Errorf("RetryAttempts[%s] present, want deleted", id)
	}
	if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
		t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
	}
	if tracker.fetchCount != 0 {
		t.Errorf("FetchIssueByID call count = %d, want 0", tracker.fetchCount)
	}
	entry, held := state.BudgetExhausted[id]
	if !held {
		t.Fatalf("BudgetExhausted[%s] missing, want a hold", id)
	}
	if len(tracker.commentCalls) != 1 || tracker.commentCalls[0].Text != render.Notification(budgetHeldNotification(id, entry)).Public {
		t.Errorf("hold comment calls = %+v, want exactly one carrying the hold comment", tracker.commentCalls)
	}
	return entry
}

func requireUsedUSD(t *testing.T, entry *BudgetExhaustedEntry, wantUSD float64, wantComplete bool) {
	t.Helper()
	if entry.UsedUSD == nil || entry.UsedUSDComplete == nil {
		t.Fatalf("BudgetExhaustedEntry (UsedUSD, UsedUSDComplete) = (%v, %v), want both set", entry.UsedUSD, entry.UsedUSDComplete)
	}
	if math.Abs(*entry.UsedUSD-wantUSD) > 1e-9 || *entry.UsedUSDComplete != wantComplete {
		t.Errorf("BudgetExhaustedEntry (UsedUSD, UsedUSDComplete) = (%v, %v), want (%v, %v)", *entry.UsedUSD, *entry.UsedUSDComplete, wantUSD, wantComplete)
	}
}

func requireDispatchedWithoutHold(t *testing.T, id string, state *State, workerCalled bool) {
	t.Helper()
	if entry, held := state.BudgetExhausted[id]; held {
		t.Errorf("BudgetExhausted[%s] = %+v, want absent", id, entry)
	}
	if _, running := state.Running[id]; !running || !workerCalled {
		t.Errorf("Running[%s] present = %v, worker invoked = %v, want both true", id, running, workerCalled)
	}
}

func TestHandleRetryTimer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		issueID     string
		state       func(t *testing.T, issueID string) *State
		store       func() *mockRetryStore
		tracker     func(issueID string) *mockRetryTracker
		maxSessions int
		maxTokens   int
		maxCostUSD  float64
		configure   func(p *HandleRetryTimerParams)
		workerFn    func(ch chan<- struct{}) WorkerFunc
		check       func(t *testing.T, issueID string, state *State, store *mockRetryStore, tracker *mockRetryTracker, workerCalled bool)
	}{
		{
			name:    "entry missing is no-op",
			issueID: "ISS-1",
			state: func(t *testing.T, _ string) *State {
				t.Helper()
				return NewState(5000, 4, 0, nil, AgentTotals{})
			},
			store:   func() *mockRetryStore { return &mockRetryStore{} },
			tracker: func(_ string) *mockRetryTracker { return &mockRetryTracker{} },
			check: func(t *testing.T, _ string, _ *State, store *mockRetryStore, tracker *mockRetryTracker, _ bool) {
				t.Helper()
				if tracker.fetchCount != 0 {
					t.Errorf("FetchIssueByID call count = %d, want 0", tracker.fetchCount)
				}
				if len(store.savedEntries) != 0 {
					t.Errorf("SaveRetryEntry call count = %d, want 0", len(store.savedEntries))
				}
				if len(store.deletedIssueID) != 0 {
					t.Errorf("DeleteRetryEntry call count = %d, want 0", len(store.deletedIssueID))
				}
			},
		},
		{
			name:    "stale timer from replaced entry is skipped",
			issueID: "ISS-5",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				state := NewState(5000, 4, 0, nil, AgentTotals{})
				state.RetryAttempts[id] = &RetryEntry{
					IssueID:          id,
					Identifier:       id,
					Attempt:          2,
					DueAtMS:          time.Now().UnixMilli() + 3_600_000,
					scheduledAt:      time.Now(),
					scheduledDelayMS: 3_600_000,
				}
				state.Claimed[id] = struct{}{}
				return state
			},
			store:   func() *mockRetryStore { return &mockRetryStore{} },
			tracker: func(_ string) *mockRetryTracker { return &mockRetryTracker{} },
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, tracker *mockRetryTracker, _ bool) {
				t.Helper()
				if _, ok := state.RetryAttempts[id]; !ok {
					t.Errorf("RetryAttempts[%s] missing, want present (stale timer should not pop)", id)
				}
				if tracker.fetchCount != 0 {
					t.Errorf("FetchIssueByID call count = %d, want 0", tracker.fetchCount)
				}
				if len(store.savedEntries) != 0 {
					t.Errorf("SaveRetryEntry call count = %d, want 0", len(store.savedEntries))
				}
				if len(store.deletedIssueID) != 0 {
					t.Errorf("DeleteRetryEntry call count = %d, want 0", len(store.deletedIssueID))
				}
				if _, claimed := state.Claimed[id]; !claimed {
					t.Errorf("Claimed[%s] missing, want claimed", id)
				}
			},
		},
		{
			name:    "startup-reconstructed entry with future DueAtMS proceeds to dispatch",
			issueID: "ISS-7",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				state := NewState(5000, 4, 0, nil, AgentTotals{})
				// Startup recovery: zero scheduledAt with a future DueAtMS.
				// The old wall-clock code treated this as stale and
				// returned early; the current code proceeds.
				state.RetryAttempts[id] = &RetryEntry{
					IssueID:    id,
					Identifier: id,
					Attempt:    2,
					DueAtMS:    time.Now().UnixMilli() + 3_600_000,
				}
				state.Claimed[id] = struct{}{}
				return state
			},
			store: func() *mockRetryStore { return &mockRetryStore{} },
			tracker: func(id string) *mockRetryTracker {
				return &mockRetryTracker{
					fetchedIssue: candidateIssue(id, id, "To Do"),
				}
			},
			workerFn: func(ch chan<- struct{}) WorkerFunc {
				return func(_ context.Context, _ domain.Issue, _ *int) {
					ch <- struct{}{}
				}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, tracker *mockRetryTracker, workerCalled bool) {
				t.Helper()
				if tracker.fetchCount != 1 {
					t.Errorf("FetchIssueByID call count = %d, want 1", tracker.fetchCount)
				}
				if _, ok := state.Running[id]; !ok {
					t.Fatalf("Running[%s] missing after dispatch, want present", id)
				}
				if !workerCalled {
					t.Error("worker function not invoked, want invoked")
				}
				if _, ok := state.RetryAttempts[id]; ok {
					t.Errorf("RetryAttempts[%s] still present after dispatch, want cleared", id)
				}
				if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
					t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
				}
			},
		},
		{
			name:    "fetch failure reschedules with backoff",
			issueID: "ISS-2",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				state := retryState(t, id, id, 2)
				state.RetryAttempts[id].ReactionKind = ReactionKindCI
				return state
			},
			store: func() *mockRetryStore { return &mockRetryStore{} },
			tracker: func(_ string) *mockRetryTracker {
				return &mockRetryTracker{fetchErr: errors.New("connection refused")}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, _ *mockRetryTracker, _ bool) {
				t.Helper()
				entry, ok := state.RetryAttempts[id]
				if !ok {
					t.Fatalf("RetryAttempts[%s] missing after fetch failure", id)
				}
				if entry.Attempt != 3 {
					t.Errorf("RetryAttempts[%s].Attempt = %d, want 3", id, entry.Attempt)
				}
				if entry.Error != "retry issue fetch failed" {
					t.Errorf("RetryAttempts[%s].Error = %q, want %q", id, entry.Error, "retry issue fetch failed")
				}
				if entry.DueAtMS == 0 {
					t.Errorf("RetryAttempts[%s].DueAtMS = 0, want non-zero", id)
				}
				if entry.TimerHandle == nil {
					t.Errorf("RetryAttempts[%s].TimerHandle = nil, want non-nil", id)
				} else {
					entry.TimerHandle.Stop()
				}
				if entry.scheduledAt.IsZero() {
					t.Errorf("RetryAttempts[%s].scheduledAt is zero, want non-zero (set by ScheduleRetry)", id)
				}
				if entry.scheduledDelayMS == 0 {
					t.Errorf("RetryAttempts[%s].scheduledDelayMS = 0, want non-zero backoff delay", id)
				}
				if _, claimed := state.Claimed[id]; !claimed {
					t.Errorf("Claimed[%s] missing after fetch failure, want claimed", id)
				}
				if len(store.savedEntries) != 0 {
					t.Fatalf("SaveRetryEntry call count = %d, want 0", len(store.savedEntries))
				}
				if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
					t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
				}
				if entry.ReactionKind != ReactionKindCI {
					t.Errorf("RetryAttempts[%s].ReactionKind = %q, want %q", id, entry.ReactionKind, ReactionKindCI)
				}
			},
		},
		{
			name:    "issue not found releases claim",
			issueID: "ISS-1",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, id, 1)
			},
			store: func() *mockRetryStore { return &mockRetryStore{} },
			tracker: func(_ string) *mockRetryTracker {
				return &mockRetryTracker{
					fetchErr: &domain.TrackerError{Kind: domain.ErrTrackerNotFound, Message: "issue not found: ISS-1"},
				}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, tracker *mockRetryTracker, _ bool) {
				t.Helper()
				if _, claimed := state.Claimed[id]; claimed {
					t.Errorf("Claimed[%s] still present, want released", id)
				}
				if _, ok := state.RetryAttempts[id]; ok {
					t.Errorf("RetryAttempts[%s] still present, want removed", id)
				}
				if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
					t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
				}
				if len(store.savedEntries) != 0 {
					t.Errorf("SaveRetryEntry call count = %d, want 0", len(store.savedEntries))
				}
				if tracker.fetchCount != 1 {
					t.Errorf("FetchIssueByID call count = %d, want 1", tracker.fetchCount)
				}
			},
		},
		{
			name:    "no available slots rechecks at the poll interval",
			issueID: "ISS-1",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				state := retryState(t, id, id, 1)
				state.RetryAttempts[id].ReactionKind = ReactionKindCI
				state.MaxConcurrentAgents = 1
				state.Running["OTHER-1"] = &RunningEntry{
					Identifier: "OTHER-1",
					Issue:      candidateIssue("OTHER-1", "OTHER-1", "To Do"),
				}
				return state
			},
			store: func() *mockRetryStore { return &mockRetryStore{} },
			tracker: func(id string) *mockRetryTracker {
				return &mockRetryTracker{
					fetchedIssue: candidateIssue(id, id, "To Do"),
				}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, _ *mockRetryTracker, _ bool) {
				t.Helper()
				entry, ok := state.RetryAttempts[id]
				if !ok {
					t.Fatalf("RetryAttempts[%s] missing after no-slots", id)
				}
				if entry.Attempt != 1 {
					t.Errorf("RetryAttempts[%s].Attempt = %d, want 1 (a full slot is no failed attempt)", id, entry.Attempt)
				}
				if entry.Error != "no available orchestrator slots" {
					t.Errorf("RetryAttempts[%s].Error = %q, want %q", id, entry.Error, "no available orchestrator slots")
				}
				if entry.TimerHandle != nil {
					entry.TimerHandle.Stop()
				}
				if _, claimed := state.Claimed[id]; !claimed {
					t.Errorf("Claimed[%s] missing, want claimed", id)
				}
				if _, running := state.Running[id]; running {
					t.Errorf("Running[%s] present, want absent (no dispatch)", id)
				}
				if len(store.savedEntries) != 0 {
					t.Fatalf("SaveRetryEntry call count = %d, want 0", len(store.savedEntries))
				}
				if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
					t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
				}
				if entry.ReactionKind != ReactionKindCI {
					t.Errorf("RetryAttempts[%s].ReactionKind = %q, want %q", id, entry.ReactionKind, ReactionKindCI)
				}
			},
		},
		{
			name:    "eligible with slots dispatches issue",
			issueID: "ISS-1",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, id, 3)
			},
			store: func() *mockRetryStore { return &mockRetryStore{} },
			tracker: func(id string) *mockRetryTracker {
				return &mockRetryTracker{
					fetchedIssue: candidateIssue(id, id, "To Do"),
				}
			},
			workerFn: func(ch chan<- struct{}) WorkerFunc {
				return func(_ context.Context, _ domain.Issue, _ *int) {
					ch <- struct{}{}
				}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, _ *mockRetryTracker, workerCalled bool) {
				t.Helper()
				running, ok := state.Running[id]
				if !ok {
					t.Fatalf("Running[%s] missing after dispatch", id)
				}
				if running.RetryAttempt == nil || *running.RetryAttempt != 3 {
					t.Errorf("Running[%s].RetryAttempt = %v, want *3", id, running.RetryAttempt)
				}
				if _, claimed := state.Claimed[id]; !claimed {
					t.Errorf("Claimed[%s] missing after dispatch, want claimed", id)
				}
				if _, ok := state.RetryAttempts[id]; ok {
					t.Errorf("RetryAttempts[%s] still present after dispatch, want cleared", id)
				}
				if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
					t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
				}
				if !workerCalled {
					t.Error("worker function not invoked, want invoked")
				}
			},
		},
		{
			name:    "continuation retry dispatches with attempt 1",
			issueID: "ISS-1",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, id, 1)
			},
			store: func() *mockRetryStore { return &mockRetryStore{} },
			tracker: func(id string) *mockRetryTracker {
				return &mockRetryTracker{
					fetchedIssue: candidateIssue(id, id, "In Progress"),
				}
			},
			workerFn: func(ch chan<- struct{}) WorkerFunc {
				return func(_ context.Context, _ domain.Issue, _ *int) {
					ch <- struct{}{}
				}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, _ *mockRetryTracker, workerCalled bool) {
				t.Helper()
				running, ok := state.Running[id]
				if !ok {
					t.Fatalf("Running[%s] missing after continuation dispatch", id)
				}
				if running.RetryAttempt == nil || *running.RetryAttempt != 1 {
					t.Errorf("Running[%s].RetryAttempt = %v, want *1", id, running.RetryAttempt)
				}
				if !workerCalled {
					t.Error("worker function not invoked for continuation, want invoked")
				}
				if len(store.deletedIssueID) != 1 {
					t.Errorf("DeleteRetryEntry call count = %d, want 1", len(store.deletedIssueID))
				}
			},
		},
		{
			name:    "SQLite save error on reschedule is non-fatal",
			issueID: "ISS-1",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, id, 2)
			},
			store: func() *mockRetryStore {
				return &mockRetryStore{saveRetryEntryErr: errors.New("disk full")}
			},
			tracker: func(_ string) *mockRetryTracker {
				return &mockRetryTracker{fetchErr: errors.New("timeout")}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, _ *mockRetryTracker, _ bool) {
				t.Helper()
				entry, ok := state.RetryAttempts[id]
				if !ok {
					t.Fatalf("RetryAttempts[%s] missing, want present despite save error", id)
				}
				if entry.Attempt != 3 {
					t.Errorf("RetryAttempts[%s].Attempt = %d, want 3", id, entry.Attempt)
				}
				if entry.TimerHandle != nil {
					entry.TimerHandle.Stop()
				}
				if _, claimed := state.Claimed[id]; !claimed {
					t.Errorf("Claimed[%s] missing, want claimed", id)
				}
				if len(store.savedEntries) != 1 {
					t.Errorf("SaveRetryEntry call count = %d, want 1", len(store.savedEntries))
				}
			},
		},
		{
			name:    "SQLite delete error on claim release is non-fatal",
			issueID: "ISS-1",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, id, 1)
			},
			store: func() *mockRetryStore {
				return &mockRetryStore{deleteRetryEntryErr: errors.New("locked")}
			},
			tracker: func(_ string) *mockRetryTracker {
				return &mockRetryTracker{
					fetchErr: &domain.TrackerError{Kind: domain.ErrTrackerNotFound, Message: "issue not found: ISS-1"},
				}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, _ *mockRetryTracker, _ bool) {
				t.Helper()
				if _, claimed := state.Claimed[id]; claimed {
					t.Errorf("Claimed[%s] still present, want released despite delete error", id)
				}
				if len(store.deletedIssueID) != 1 {
					t.Errorf("DeleteRetryEntry call count = %d, want 1", len(store.deletedIssueID))
				}
				if _, ok := state.RetryAttempts[id]; ok {
					t.Errorf("RetryAttempts[%s] present, want absent", id)
				}
			},
		},
		{
			name:    "non-terminal blocker releases claim",
			issueID: "ISS-3",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, id, 1)
			},
			store: func() *mockRetryStore { return &mockRetryStore{} },
			tracker: func(id string) *mockRetryTracker {
				issue := candidateIssue(id, id, "To Do")
				issue.BlockedBy = []domain.BlockerRef{
					{ID: "BLOCK-1", Identifier: "BLOCK-1", State: "In Progress"},
				}
				return &mockRetryTracker{
					fetchedIssue: issue,
				}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, _ *mockRetryTracker, _ bool) {
				t.Helper()
				if _, claimed := state.Claimed[id]; claimed {
					t.Errorf("Claimed[%s] still present, want released due to blocker", id)
				}
				if _, ok := state.RetryAttempts[id]; ok {
					t.Errorf("RetryAttempts[%s] still present, want removed", id)
				}
				if _, running := state.Running[id]; running {
					t.Errorf("Running[%s] present, want absent (blocked issue should not dispatch)", id)
				}
				if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
					t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
				}
				if len(store.savedEntries) != 0 {
					t.Errorf("SaveRetryEntry call count = %d, want 0", len(store.savedEntries))
				}
			},
		},
		{
			name:    "missing required field releases claim",
			issueID: "ISS-4",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, id, 2)
			},
			store: func() *mockRetryStore { return &mockRetryStore{} },
			tracker: func(id string) *mockRetryTracker {
				return &mockRetryTracker{
					fetchedIssue: domain.Issue{ID: id, Identifier: id, Title: "", State: "To Do"},
				}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, _ *mockRetryTracker, _ bool) {
				t.Helper()
				if _, claimed := state.Claimed[id]; claimed {
					t.Errorf("Claimed[%s] still present, want released due to missing title", id)
				}
				if _, ok := state.RetryAttempts[id]; ok {
					t.Errorf("RetryAttempts[%s] still present, want removed", id)
				}
				if _, running := state.Running[id]; running {
					t.Errorf("Running[%s] present, want absent (ineligible issue should not dispatch)", id)
				}
				if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
					t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
				}
			},
		},
		{
			name:    "first no-state reading reschedules and keeps the session, the continuation, the reaction kind and the hop record",
			issueID: "ISS-8",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				state := retryState(t, id, id, 2)
				entry := state.RetryAttempts[id]
				entry.SessionID, entry.ReactionKind = "sess-keep", ReactionKindCI
				entry.Error = "worker exited: boom"
				entry.ContinuationContext = map[string]any{"ci_failure": "failing"}
				state.StageHops[id] = &StageHopEntry{Count: 2}
				return state
			},
			store: func() *mockRetryStore { return &mockRetryStore{} },
			tracker: func(id string) *mockRetryTracker {
				return &mockRetryTracker{fetchedIssue: candidateIssue(id, id, "")}
			},
			check: func(t *testing.T, id string, state *State, _ *mockRetryStore, _ *mockRetryTracker, _ bool) {
				t.Helper()
				entry, ok := state.RetryAttempts[id]
				if !ok {
					t.Fatalf("RetryAttempts[%s] missing after the first no-state reading, want rescheduled", id)
				}
				if entry.TimerHandle != nil {
					entry.TimerHandle.Stop()
				}
				if entry.Attempt != 2 || entry.SessionID != "sess-keep" || entry.ReactionKind != ReactionKindCI || entry.ContinuationContext == nil || !entry.noStateObserved {
					t.Errorf("RetryAttempts[%s] = %+v, want attempt 2, session, reaction kind and continuation kept, noStateObserved set", id, entry)
				}
				if entry.Error != "issue without a state label" || entry.Trigger != "timer" {
					t.Errorf("RetryAttempts[%s] error, trigger = %q, %q, want %q, %q", id, entry.Error, entry.Trigger, "issue without a state label", "timer")
				}
				if _, claimed := state.Claimed[id]; !claimed || state.StageHops[id] == nil || len(state.Running) != 0 {
					t.Errorf("after the first no-state reading claimed = %v, hop kept = %v, running = %d; want true, true, 0", claimed, state.StageHops[id] != nil, len(state.Running))
				}
			},
		},
		{
			name:    "second consecutive no-state reading releases the claim and keeps the hop record",
			issueID: "ISS-9",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				state := retryState(t, id, id, 2)
				state.RetryAttempts[id].noStateObserved = true
				state.StageHops[id] = &StageHopEntry{Count: 2}
				return state
			},
			store: func() *mockRetryStore { return &mockRetryStore{} },
			tracker: func(id string) *mockRetryTracker {
				return &mockRetryTracker{fetchedIssue: candidateIssue(id, id, "")}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, _ *mockRetryTracker, _ bool) {
				t.Helper()
				_, claimed := state.Claimed[id]
				_, queued := state.RetryAttempts[id]
				if claimed || queued || !slices.Equal(store.deletedIssueID, []string{id}) || state.StageHops[id] == nil {
					t.Errorf("after the second no-state reading claimed = %v, queued = %v, deleted = %v, hop kept = %v; want false, false, [%s], true",
						claimed, queued, store.deletedIssueID, state.StageHops[id] != nil, id)
				}
			},
		},
		{
			name:    "terminal state releases claim",
			issueID: "ISS-6",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, id, 1)
			},
			store: func() *mockRetryStore { return &mockRetryStore{} },
			tracker: func(id string) *mockRetryTracker {
				return &mockRetryTracker{
					fetchedIssue: candidateIssue(id, id, "Done"),
				}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, _ *mockRetryTracker, _ bool) {
				t.Helper()
				if _, claimed := state.Claimed[id]; claimed {
					t.Errorf("Claimed[%s] still present, want released due to terminal state", id)
				}
				if _, ok := state.RetryAttempts[id]; ok {
					t.Errorf("RetryAttempts[%s] still present, want removed", id)
				}
				if _, running := state.Running[id]; running {
					t.Errorf("Running[%s] present, want absent (terminal issue should not dispatch)", id)
				}
				if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
					t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
				}
				if len(store.savedEntries) != 0 {
					t.Errorf("SaveRetryEntry call count = %d, want 0", len(store.savedEntries))
				}
			},
		},
		{
			name:        "budget exhausted blocks dispatch",
			issueID:     "ISS-BUDGET",
			maxSessions: 3,
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, "PROJ-BUDGET", 2)
			},
			store: func() *mockRetryStore {
				return &mockRetryStore{runHistoryCount: 3}
			},
			tracker: func(_ string) *mockRetryTracker {
				return &mockRetryTracker{}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, tracker *mockRetryTracker, _ bool) {
				t.Helper()
				if _, claimed := state.Claimed[id]; claimed {
					t.Errorf("Claimed[%s] still present, want released (budget exhausted)", id)
				}
				if _, running := state.Running[id]; running {
					t.Errorf("Running[%s] present, want absent (budget exhausted)", id)
				}
				if _, exhausted := state.BudgetExhausted[id]; !exhausted {
					t.Errorf("BudgetExhausted[%s] missing, want present after budget exhaustion", id)
				}
				if tracker.fetchCount != 0 {
					t.Errorf("FetchIssueByID call count = %d, want 0", tracker.fetchCount)
				}
				if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
					t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
				}
				if len(store.countedIssueIDs) != 1 || store.countedIssueIDs[0] != id {
					t.Errorf("CountRunHistoryByIssue calls = %v, want [%s]", store.countedIssueIDs, id)
				}
			},
		},
		{
			name:        "budget not exhausted allows dispatch",
			issueID:     "ISS-UNDER",
			maxSessions: 3,
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, "PROJ-UNDER", 1)
			},
			store: func() *mockRetryStore {
				return &mockRetryStore{runHistoryCount: 2}
			},
			tracker: func(id string) *mockRetryTracker {
				return &mockRetryTracker{
					fetchedIssue: candidateIssue(id, "PROJ-UNDER", "To Do"),
				}
			},
			workerFn: func(ch chan<- struct{}) WorkerFunc {
				return func(_ context.Context, _ domain.Issue, _ *int) {
					ch <- struct{}{}
				}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, tracker *mockRetryTracker, workerCalled bool) {
				t.Helper()
				if tracker.fetchCount != 1 {
					t.Errorf("FetchIssueByID call count = %d, want 1", tracker.fetchCount)
				}
				if _, ok := state.Running[id]; !ok {
					t.Fatalf("Running[%s] missing after dispatch, want present", id)
				}
				if !workerCalled {
					t.Error("worker function not invoked, want invoked")
				}
				if len(store.countedIssueIDs) != 1 || store.countedIssueIDs[0] != id {
					t.Errorf("CountRunHistoryByIssue calls = %v, want [%s]", store.countedIssueIDs, id)
				}
			},
		},
		{
			name:    "max_sessions zero skips budget check",
			issueID: "ISS-NOLIMIT",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, "PROJ-NOLIMIT", 1)
			},
			store: func() *mockRetryStore {
				return &mockRetryStore{runHistoryCount: 999}
			},
			tracker: func(id string) *mockRetryTracker {
				return &mockRetryTracker{
					fetchedIssue: candidateIssue(id, "PROJ-NOLIMIT", "To Do"),
				}
			},
			workerFn: func(ch chan<- struct{}) WorkerFunc {
				return func(_ context.Context, _ domain.Issue, _ *int) {
					ch <- struct{}{}
				}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, tracker *mockRetryTracker, workerCalled bool) {
				t.Helper()
				if len(store.countedIssueIDs) != 0 {
					t.Errorf("CountRunHistoryByIssue calls = %v, want empty (MaxSessions=0)", store.countedIssueIDs)
				}
				if tracker.fetchCount != 1 {
					t.Errorf("FetchIssueByID call count = %d, want 1", tracker.fetchCount)
				}
				if _, ok := state.Running[id]; !ok {
					t.Fatalf("Running[%s] missing after dispatch, want present", id)
				}
				if !workerCalled {
					t.Error("worker function not invoked, want invoked")
				}
			},
		},
		{
			name:        "budget count store error is fail-open",
			issueID:     "ISS-FAIL",
			maxSessions: 3,
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, "PROJ-FAIL", 1)
			},
			store: func() *mockRetryStore {
				return &mockRetryStore{
					countRunHistoryByIssueErr: errors.New("database locked"),
				}
			},
			tracker: func(id string) *mockRetryTracker {
				return &mockRetryTracker{
					fetchedIssue: candidateIssue(id, "PROJ-FAIL", "To Do"),
				}
			},
			workerFn: func(ch chan<- struct{}) WorkerFunc {
				return func(_ context.Context, _ domain.Issue, _ *int) {
					ch <- struct{}{}
				}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, tracker *mockRetryTracker, workerCalled bool) {
				t.Helper()
				if len(store.countedIssueIDs) != 1 || store.countedIssueIDs[0] != id {
					t.Errorf("CountRunHistoryByIssue calls = %v, want [%s]", store.countedIssueIDs, id)
				}
				if tracker.fetchCount != 1 {
					t.Errorf("FetchIssueByID call count = %d, want 1 (fail-open)", tracker.fetchCount)
				}
				if _, ok := state.Running[id]; !ok {
					t.Fatalf("Running[%s] missing after dispatch, want present (fail-open)", id)
				}
				if !workerCalled {
					t.Error("worker function not invoked, want invoked (fail-open)")
				}
				if _, claimed := state.Claimed[id]; !claimed {
					t.Errorf("Claimed[%s] missing, want claimed", id)
				}
			},
		},
		{
			name:      "token budget exhausted blocks dispatch and records reason",
			issueID:   "ISS-TOK",
			maxTokens: 1000,
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, "PROJ-TOK", 2)
			},
			store: func() *mockRetryStore {
				return &mockRetryStore{tokenSum: 2500, tokenCacheReads: 1400, tokenSessionCount: 2}
			},
			tracker: func(_ string) *mockRetryTracker {
				return &mockRetryTracker{}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, tracker *mockRetryTracker, _ bool) {
				t.Helper()
				if _, claimed := state.Claimed[id]; claimed {
					t.Errorf("Claimed[%s] still present, want released (token budget exhausted)", id)
				}
				if _, running := state.Running[id]; running {
					t.Errorf("Running[%s] present, want absent (token budget exhausted)", id)
				}
				entry, exhausted := state.BudgetExhausted[id]
				if !exhausted {
					t.Fatalf("BudgetExhausted[%s] missing, want present after token budget exhaustion", id)
				}
				if entry.Reason != budgetReasonToken {
					t.Errorf("BudgetExhausted[%s].Reason = %q, want %q", id, entry.Reason, budgetReasonToken)
				}
				if ShouldDispatch(candidateIssue(id, "PROJ-TOK", "To Do"), state, []string{"To Do", "In Progress"}, []string{"Done"}) {
					t.Errorf("ShouldDispatch(%s) = true, want false (token budget exhausted)", id)
				}
				if tracker.fetchCount != 0 {
					t.Errorf("FetchIssueByID call count = %d, want 0", tracker.fetchCount)
				}
				if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
					t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
				}
				if len(store.summedTokenIssueIDs) != 1 || store.summedTokenIssueIDs[0] != id {
					t.Errorf("SumTotalTokensByIssue calls = %v, want [%s]", store.summedTokenIssueIDs, id)
				}
			},
		},
		{
			name:      "token budget under limit allows dispatch",
			issueID:   "ISS-TOK-UNDER",
			maxTokens: 1000,
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, "PROJ-TOK-UNDER", 1)
			},
			store: func() *mockRetryStore {
				return &mockRetryStore{tokenSum: 1600, tokenCacheReads: 1000, tokenSessionCount: 3}
			},
			tracker: func(id string) *mockRetryTracker {
				return &mockRetryTracker{
					fetchedIssue: candidateIssue(id, "PROJ-TOK-UNDER", "To Do"),
				}
			},
			workerFn: func(ch chan<- struct{}) WorkerFunc {
				return func(_ context.Context, _ domain.Issue, _ *int) {
					ch <- struct{}{}
				}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, tracker *mockRetryTracker, workerCalled bool) {
				t.Helper()
				if want := []string{id, id}; !slices.Equal(store.summedTokenIssueIDs, want) {
					t.Errorf("TokenUsageByIssue calls = %v, want %v (gate read, then freeze read)", store.summedTokenIssueIDs, want)
				}
				if tracker.fetchCount != 1 {
					t.Errorf("FetchIssueByID call count = %d, want 1", tracker.fetchCount)
				}
				if _, ok := state.Running[id]; !ok {
					t.Fatalf("Running[%s] missing after dispatch, want present", id)
				}
				if !workerCalled {
					t.Error("worker function not invoked, want invoked")
				}
				if entry, ok := state.BudgetExhausted[id]; ok {
					t.Errorf("BudgetExhausted[%s] = %+v, want absent", id, entry)
				}
			},
		},
		{
			name:    "max_tokens zero skips token check",
			issueID: "ISS-TOK-NOLIMIT",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, "PROJ-TOK-NOLIMIT", 1)
			},
			store: func() *mockRetryStore {
				return &mockRetryStore{tokenSum: 99999}
			},
			tracker: func(id string) *mockRetryTracker {
				return &mockRetryTracker{
					fetchedIssue: candidateIssue(id, "PROJ-TOK-NOLIMIT", "To Do"),
				}
			},
			workerFn: func(ch chan<- struct{}) WorkerFunc {
				return func(_ context.Context, _ domain.Issue, _ *int) {
					ch <- struct{}{}
				}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, tracker *mockRetryTracker, workerCalled bool) {
				t.Helper()
				if entry, ok := state.BudgetExhausted[id]; ok {
					t.Errorf("BudgetExhausted[%s] = %+v, want absent: no ceiling is set, so the token gate must not run", id, entry)
				}
				if tracker.fetchCount != 1 {
					t.Errorf("FetchIssueByID call count = %d, want 1", tracker.fetchCount)
				}
				if _, ok := state.Running[id]; !ok {
					t.Fatalf("Running[%s] missing after dispatch, want present", id)
				}
				if !workerCalled {
					t.Error("worker function not invoked, want invoked")
				}
			},
		},
		{
			name:      "token sum store error is fail-open",
			issueID:   "ISS-TOK-FAIL",
			maxTokens: 1000,
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, "PROJ-TOK-FAIL", 1)
			},
			store: func() *mockRetryStore {
				return &mockRetryStore{
					tokenSum:                 99999,
					sumTotalTokensByIssueErr: errors.New("database locked"),
				}
			},
			tracker: func(id string) *mockRetryTracker {
				return &mockRetryTracker{
					fetchedIssue: candidateIssue(id, "PROJ-TOK-FAIL", "To Do"),
				}
			},
			workerFn: func(ch chan<- struct{}) WorkerFunc {
				return func(_ context.Context, _ domain.Issue, _ *int) {
					ch <- struct{}{}
				}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, tracker *mockRetryTracker, workerCalled bool) {
				t.Helper()
				if want := []string{id, id}; !slices.Equal(store.summedTokenIssueIDs, want) {
					t.Errorf("TokenUsageByIssue calls = %v, want %v (gate read, then freeze read)", store.summedTokenIssueIDs, want)
				}
				if tracker.fetchCount != 1 {
					t.Errorf("FetchIssueByID call count = %d, want 1 (fail-open)", tracker.fetchCount)
				}
				if _, ok := state.Running[id]; !ok {
					t.Fatalf("Running[%s] missing after dispatch, want present (fail-open)", id)
				}
				if !workerCalled {
					t.Error("worker function not invoked, want invoked (fail-open)")
				}
				if _, exhausted := state.BudgetExhausted[id]; exhausted {
					t.Errorf("BudgetExhausted[%s] present after fail-open, want absent", id)
				}
				if _, claimed := state.Claimed[id]; !claimed {
					t.Errorf("Claimed[%s] missing, want claimed", id)
				}
			},
		},
		{
			name:        "both budgets exhausted records token budget reason",
			issueID:     "ISS-BOTH",
			maxSessions: 3,
			maxTokens:   1000,
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, "PROJ-BOTH", 2)
			},
			store: func() *mockRetryStore {
				return &mockRetryStore{
					runHistoryCount:   3,
					tokenSum:          1500,
					tokenSessionCount: 3,
				}
			},
			tracker: func(_ string) *mockRetryTracker {
				return &mockRetryTracker{}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, tracker *mockRetryTracker, _ bool) {
				t.Helper()
				if _, claimed := state.Claimed[id]; claimed {
					t.Errorf("Claimed[%s] still present, want released (both budgets exhausted)", id)
				}
				if tracker.fetchCount != 0 {
					t.Errorf("FetchIssueByID call count = %d, want 0", tracker.fetchCount)
				}
				entry, exhausted := state.BudgetExhausted[id]
				if !exhausted {
					t.Fatalf("BudgetExhausted[%s] missing, want present after exhaustion", id)
				}
				// One evaluation finding both ceilings exhausted reports
				// the token budget.
				if entry.Reason != budgetReasonToken {
					t.Errorf("BudgetExhausted[%s].Reason = %q, want %q (token precedence)", id, entry.Reason, budgetReasonToken)
				}
			},
		},
		{
			name:        "both budgets exhausted with token sum error keeps session reason",
			issueID:     "ISS-BOTH-TOK-FAIL",
			maxSessions: 3,
			maxTokens:   1000,
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, "PROJ-BOTH-TOK-FAIL", 2)
			},
			store: func() *mockRetryStore {
				return &mockRetryStore{
					runHistoryCount:          3,
					tokenSum:                 1500,
					tokenSessionCount:        3,
					sumTotalTokensByIssueErr: errors.New("database locked"),
				}
			},
			tracker: func(_ string) *mockRetryTracker {
				return &mockRetryTracker{}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, tracker *mockRetryTracker, _ bool) {
				t.Helper()
				if _, claimed := state.Claimed[id]; claimed {
					t.Errorf("Claimed[%s] still present, want released (session budget exhausted)", id)
				}
				entry, exhausted := state.BudgetExhausted[id]
				if !exhausted {
					t.Fatalf("BudgetExhausted[%s] missing, want present after session exhaustion", id)
				}
				// The errored token gate must not overwrite the session reason.
				if entry.Reason != budgetReasonSession {
					t.Errorf("BudgetExhausted[%s].Reason = %q, want %q (token axis failed open)", id, entry.Reason, budgetReasonSession)
				}
				if len(store.summedTokenIssueIDs) != 1 || store.summedTokenIssueIDs[0] != id {
					t.Errorf("SumTotalTokensByIssue calls = %v, want [%s]", store.summedTokenIssueIDs, id)
				}
				if tracker.fetchCount != 0 {
					t.Errorf("FetchIssueByID call count = %d, want 0", tracker.fetchCount)
				}
				if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
					t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
				}
			},
		},
		{
			name:       "recorded costs summing to the ceiling hold the issue under the money reason",
			issueID:    "ISS-USD-AT",
			maxCostUSD: 0.8,
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, "PROJ-USD-AT", 2)
			},
			store: func() *mockRetryStore {
				first, second := 0.7, 0.1
				return &mockRetryStore{tokenRecordedCostUSD: first + second, tokenPriced: 2, tokenSessionCount: 2}
			},
			tracker: func(_ string) *mockRetryTracker { return &mockRetryTracker{} },
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, tracker *mockRetryTracker, _ bool) {
				t.Helper()
				entry := requireMoneyHold(t, id, state, store, tracker)
				if entry.Reason != budgetReasonMoney {
					t.Errorf("BudgetExhausted[%s].Reason = %q, want %q", id, entry.Reason, budgetReasonMoney)
				}
				requireUsedUSD(t, entry, 0.8, true)
			},
		},
		{
			name:       "recorded costs one cent below the ceiling dispatch",
			issueID:    "ISS-USD-UNDER",
			maxCostUSD: 0.8,
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, "PROJ-USD-UNDER", 1)
			},
			store: func() *mockRetryStore {
				return &mockRetryStore{tokenRecordedCostUSD: 0.79, tokenPriced: 2, tokenSessionCount: 2}
			},
			tracker: func(id string) *mockRetryTracker {
				return &mockRetryTracker{fetchedIssue: candidateIssue(id, "PROJ-USD-UNDER", "To Do")}
			},
			workerFn: func(ch chan<- struct{}) WorkerFunc {
				return func(_ context.Context, _ domain.Issue, _ *int) { ch <- struct{}{} }
			},
			check: func(t *testing.T, id string, state *State, _ *mockRetryStore, _ *mockRetryTracker, workerCalled bool) {
				t.Helper()
				requireDispatchedWithoutHold(t, id, state, workerCalled)
			},
		},
		{
			name:       "an unpriced run beside a priced run below the ceiling dispatches",
			issueID:    "ISS-USD-UNPRICED",
			maxCostUSD: 0.8,
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, "PROJ-USD-UNPRICED", 1)
			},
			store: func() *mockRetryStore {
				return &mockRetryStore{tokenRecordedCostUSD: 0.5, tokenPriced: 1, tokenUnpriced: 1, tokenSessionCount: 2}
			},
			tracker: func(id string) *mockRetryTracker {
				return &mockRetryTracker{fetchedIssue: candidateIssue(id, "PROJ-USD-UNPRICED", "To Do")}
			},
			workerFn: func(ch chan<- struct{}) WorkerFunc {
				return func(_ context.Context, _ domain.Issue, _ *int) { ch <- struct{}{} }
			},
			check: func(t *testing.T, id string, state *State, _ *mockRetryStore, _ *mockRetryTracker, workerCalled bool) {
				t.Helper()
				requireDispatchedWithoutHold(t, id, state, workerCalled)
			},
		},
		{
			name:        "past the money and token ceilings records the money reason",
			issueID:     "ISS-USD-BOTH",
			maxTokens:   1000,
			maxCostUSD:  0.8,
			maxSessions: 3,
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, "PROJ-USD-BOTH", 2)
			},
			store: func() *mockRetryStore {
				return &mockRetryStore{runHistoryCount: 3, tokenSum: 1500, tokenRecordedCostUSD: 0.9, tokenPriced: 3, tokenSessionCount: 3}
			},
			tracker: func(_ string) *mockRetryTracker { return &mockRetryTracker{} },
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, tracker *mockRetryTracker, _ bool) {
				t.Helper()
				entry := requireMoneyHold(t, id, state, store, tracker)
				if entry.Reason != budgetReasonMoney {
					t.Errorf("BudgetExhausted[%s].Reason = %q, want %q (money overwrites the token and session holds)", id, entry.Reason, budgetReasonMoney)
				}
				if entry.UsedTokens == nil || *entry.UsedTokens != 1500 {
					t.Errorf("BudgetExhausted[%s].UsedTokens = %v, want 1500 (a money hold states the token figures too)", id, entry.UsedTokens)
				}
			},
		},
		{
			name:        "a session hold states an incomplete money figure below the ceiling",
			issueID:     "ISS-USD-ENRICH",
			maxSessions: 3,
			maxCostUSD:  1,
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, "PROJ-USD-ENRICH", 2)
			},
			store: func() *mockRetryStore {
				return &mockRetryStore{runHistoryCount: 3, tokenRecordedCostUSD: 0.5, tokenPriced: 1, tokenUnpriced: 1, tokenSessionCount: 3}
			},
			tracker: func(_ string) *mockRetryTracker { return &mockRetryTracker{} },
			check: func(t *testing.T, id string, state *State, _ *mockRetryStore, _ *mockRetryTracker, _ bool) {
				t.Helper()
				entry := state.BudgetExhausted[id]
				if entry == nil || entry.Reason != budgetReasonSession {
					t.Fatalf("BudgetExhausted[%s] = %+v, want a %q hold", id, entry, budgetReasonSession)
				}
				requireUsedUSD(t, entry, 0.5, false)
			},
		},
		{
			name:    "ErrTrackerNotFound releases claim",
			issueID: "ISS-X",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, id, 1)
			},
			store: func() *mockRetryStore { return &mockRetryStore{} },
			tracker: func(_ string) *mockRetryTracker {
				return &mockRetryTracker{
					fetchErr: &domain.TrackerError{Kind: domain.ErrTrackerNotFound, Message: "issue not found: ISS-X"},
				}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, tracker *mockRetryTracker, _ bool) {
				t.Helper()
				if _, claimed := state.Claimed[id]; claimed {
					t.Errorf("Claimed[%s] still present, want released", id)
				}
				if _, ok := state.RetryAttempts[id]; ok {
					t.Errorf("RetryAttempts[%s] still present, want removed", id)
				}
				if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
					t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
				}
				if len(store.savedEntries) != 0 {
					t.Errorf("SaveRetryEntry call count = %d, want 0", len(store.savedEntries))
				}
				if tracker.fetchCount != 1 {
					t.Errorf("FetchIssueByID call count = %d, want 1", tracker.fetchCount)
				}
			},
		},
		{
			name:    "non-NotFound tracker error reschedules with backoff",
			issueID: "ISS-TRANSPORT",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, id, 1)
			},
			store: func() *mockRetryStore { return &mockRetryStore{} },
			tracker: func(_ string) *mockRetryTracker {
				return &mockRetryTracker{
					fetchErr: &domain.TrackerError{Kind: domain.ErrTrackerTransport, Message: "timeout"},
				}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, tracker *mockRetryTracker, _ bool) {
				t.Helper()
				entry, ok := state.RetryAttempts[id]
				if !ok {
					t.Fatalf("RetryAttempts[%s] missing after transport error", id)
				}
				if entry.Attempt != 2 {
					t.Errorf("RetryAttempts[%s].Attempt = %d, want 2", id, entry.Attempt)
				}
				if entry.Error != "retry issue fetch failed" {
					t.Errorf("RetryAttempts[%s].Error = %q, want %q", id, entry.Error, "retry issue fetch failed")
				}
				if _, claimed := state.Claimed[id]; !claimed {
					t.Errorf("Claimed[%s] missing after transport error, want claimed", id)
				}
				if len(store.savedEntries) != 1 {
					t.Fatalf("SaveRetryEntry call count = %d, want 1", len(store.savedEntries))
				}
				if len(store.deletedIssueID) != 0 {
					t.Errorf("DeleteRetryEntry call count = %d, want 0", len(store.deletedIssueID))
				}
				if tracker.fetchCount != 1 {
					t.Errorf("FetchIssueByID call count = %d, want 1", tracker.fetchCount)
				}
				if entry.TimerHandle != nil {
					entry.TimerHandle.Stop()
				}
			},
		},
		{
			name:    "issue in non-active state releases claim",
			issueID: "ISS-INACTIVE",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, id, 1)
			},
			store: func() *mockRetryStore { return &mockRetryStore{} },
			tracker: func(id string) *mockRetryTracker {
				return &mockRetryTracker{
					fetchedIssue: candidateIssue(id, id, "Done"),
				}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, _ *mockRetryTracker, _ bool) {
				t.Helper()
				if _, claimed := state.Claimed[id]; claimed {
					t.Errorf("Claimed[%s] still present, want released (non-active state)", id)
				}
				if _, ok := state.RetryAttempts[id]; ok {
					t.Errorf("RetryAttempts[%s] still present, want removed", id)
				}
				if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
					t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
				}
				if len(store.savedEntries) != 0 {
					t.Errorf("SaveRetryEntry call count = %d, want 0", len(store.savedEntries))
				}
			},
		},
		{
			name:    "issue in active state proceeds to dispatch",
			issueID: "ISS-ACTIVE",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, id, 1)
			},
			store: func() *mockRetryStore { return &mockRetryStore{} },
			tracker: func(id string) *mockRetryTracker {
				return &mockRetryTracker{
					fetchedIssue: candidateIssue(id, id, "In Progress"),
				}
			},
			workerFn: func(ch chan<- struct{}) WorkerFunc {
				return func(_ context.Context, _ domain.Issue, _ *int) {
					ch <- struct{}{}
				}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, tracker *mockRetryTracker, workerCalled bool) {
				t.Helper()
				if _, ok := state.Running[id]; !ok {
					t.Fatalf("Running[%s] missing after dispatch, want present", id)
				}
				if !workerCalled {
					t.Error("worker function not invoked, want invoked")
				}
				if _, ok := state.RetryAttempts[id]; ok {
					t.Errorf("RetryAttempts[%s] still present after dispatch, want cleared", id)
				}
				if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
					t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
				}
				if tracker.fetchCount != 1 {
					t.Errorf("FetchIssueByID call count = %d, want 1", tracker.fetchCount)
				}
			},
		},
		{
			name:    "FetchIssueByID called with correct issueID",
			issueID: "ISS-IDCHECK",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, id, 1)
			},
			store: func() *mockRetryStore { return &mockRetryStore{} },
			tracker: func(id string) *mockRetryTracker {
				return &mockRetryTracker{
					fetchedIssue: candidateIssue(id, id, "To Do"),
				}
			},
			workerFn: func(ch chan<- struct{}) WorkerFunc {
				return func(_ context.Context, _ domain.Issue, _ *int) {
					ch <- struct{}{}
				}
			},
			check: func(t *testing.T, id string, _ *State, _ *mockRetryStore, tracker *mockRetryTracker, _ bool) {
				t.Helper()
				if tracker.fetchedID != id {
					t.Errorf("FetchIssueByID issueID = %q, want %q", tracker.fetchedID, id)
				}
			},
		},
		{
			name:    "context cancellation error reschedules",
			issueID: "ISS-CTX",
			state: func(t *testing.T, id string) *State {
				t.Helper()
				return retryState(t, id, id, 1)
			},
			store: func() *mockRetryStore { return &mockRetryStore{} },
			tracker: func(_ string) *mockRetryTracker {
				return &mockRetryTracker{
					fetchErr: context.Canceled,
				}
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, tracker *mockRetryTracker, _ bool) {
				t.Helper()
				entry, ok := state.RetryAttempts[id]
				if !ok {
					t.Fatalf("RetryAttempts[%s] missing after context cancellation", id)
				}
				if entry.Attempt != 2 {
					t.Errorf("RetryAttempts[%s].Attempt = %d, want 2", id, entry.Attempt)
				}
				if entry.Error != "retry issue fetch failed" {
					t.Errorf("RetryAttempts[%s].Error = %q, want %q", id, entry.Error, "retry issue fetch failed")
				}
				if tracker.fetchCount != 1 {
					t.Errorf("FetchIssueByID call count = %d, want 1", tracker.fetchCount)
				}
				if entry.TimerHandle != nil {
					entry.TimerHandle.Stop()
				}
			},
		},
		{
			name:    "usage-limit retry of the refused issue dispatches at the reset",
			issueID: "ISS-UL-OWN",
			state: func(_ *testing.T, id string) *State {
				return usageHeldState(id, RetryEntry{OriginTrigger: triggerUsageLimit}, UsageLimitHoldKey{AgentKind: "mock"})
			},
			store:     func() *mockRetryStore { return &mockRetryStore{} },
			tracker:   usageFetchesIssue,
			configure: atUsageReset,
			workerFn:  workerSignals,
			check:     requireUsageDispatched,
		},
		{
			name:    "other retry inside the grace re-arms at the reset plus the poll interval",
			issueID: "ISS-UL-GRACE",
			state: func(_ *testing.T, id string) *State {
				return usageHeldState(id, RetryEntry{Attempt: 3}, UsageLimitHoldKey{AgentKind: "mock"})
			},
			store:     func() *mockRetryStore { return &mockRetryStore{} },
			tracker:   usageFetchesIssue,
			configure: atUsageReset,
			check:     requireUsageRearmed(3),
		},
		{
			name:    "model hold of the configured model re-arms the retry",
			issueID: "ISS-UL-MODEL",
			state: func(_ *testing.T, id string) *State {
				return usageHeldState(id, RetryEntry{Attempt: 2, ConfiguredModel: "opus"}, UsageLimitHoldKey{AgentKind: "mock", ModelOnly: true, Model: "opus"})
			},
			store:     func() *mockRetryStore { return &mockRetryStore{} },
			tracker:   usageFetchesIssue,
			configure: atUsageReset,
			check:     requireUsageRearmed(2),
		},
		{
			name:    "retry held by a usage limit releases the claim and keeps the persisted row",
			issueID: "ISS-UL-RELEASE",
			state: func(_ *testing.T, id string) *State {
				return usageHeldState(id, RetryEntry{Attempt: 3}, UsageLimitHoldKey{AgentKind: "mock"})
			},
			store:   func() *mockRetryStore { return &mockRetryStore{} },
			tracker: usageFetchesIssue,
			configure: func(p *HandleRetryTimerParams) {
				atUsageReset(p)
				p.ReleaseHeld = true
			},
			check: func(t *testing.T, id string, state *State, store *mockRetryStore, _ *mockRetryTracker, _ bool) {
				t.Helper()
				_, claimed := state.Claimed[id]
				_, queued := state.RetryAttempts[id]
				if claimed || queued {
					t.Errorf("HandleRetryTimer(ReleaseHeld) claimed, queued = %v, %v, want false, false", claimed, queued)
				}
				if len(store.savedEntries) != 0 || len(store.deletedIssueID) != 0 {
					t.Errorf("persisted retry rows saved, deleted = %d, %v, want none touched", len(store.savedEntries), store.deletedIssueID)
				}
			},
		},
		{
			name:    "retry-now fire dispatches through a usage-limit hold",
			issueID: "ISS-UL-NOW",
			state: func(_ *testing.T, id string) *State {
				return usageHeldState(id, RetryEntry{dueBeforeRequestMS: 1}, UsageLimitHoldKey{AgentKind: "mock"})
			},
			store:     func() *mockRetryStore { return &mockRetryStore{} },
			tracker:   usageFetchesIssue,
			configure: atUsageReset,
			workerFn:  workerSignals,
			check:     requireUsageDispatched,
		},
		{
			name:    "fire on another configured model passes a model hold",
			issueID: "ISS-UL-OTHER",
			state: func(_ *testing.T, id string) *State {
				return usageHeldState(id, RetryEntry{ConfiguredModel: "opus"}, UsageLimitHoldKey{AgentKind: "mock", ModelOnly: true, Model: "opus"})
			},
			store:   func() *mockRetryStore { return &mockRetryStore{} },
			tracker: usageFetchesIssue,
			configure: func(p *HandleRetryTimerParams) {
				atUsageReset(p)
				p.ConfiguredModelOf = func(DispatchResolution) string { return "sonnet" }
			},
			workerFn: workerSignals,
			check:    requireUsageDispatched,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			id := tt.issueID
			state := tt.state(t, id)
			store := tt.store()
			tracker := tt.tracker(id)
			params := defaultRetryParams(t, store, tracker)
			params.MaxSessions = tt.maxSessions
			params.MaxTokens = tt.maxTokens
			params.MaxCostUSD = tt.maxCostUSD
			if tt.configure != nil {
				tt.configure(&params)
			}

			var workerCalled bool
			if tt.workerFn != nil {
				ch := make(chan struct{}, 1)
				wf := tt.workerFn(ch)
				params.MakeWorkerFn = func(_, _, _, _, _ string, _ domain.AgentAdapter, _ AttemptSettings) WorkerFunc { return wf }
				HandleRetryTimer(state, id, params)
				waittest.Receive(t, ch, "worker goroutine execution")
				workerCalled = true
			} else {
				HandleRetryTimer(state, id, params)
			}

			tt.check(t, id, state, store, tracker, workerCalled)
		})
	}
}

func TestHandleRetryTimer_TokenBudgetLogLine(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	store := &mockRetryStore{tokenSum: 1500, tokenSessionCount: 2}
	tracker := &mockRetryTracker{}
	state := retryState(t, "ISS-TOK-LOG", "PROJ-TOK-LOG", 1)

	params := defaultRetryParams(t, store, tracker)
	params.MaxTokens = 1000
	params.Logger = logger

	HandleRetryTimer(state, "ISS-TOK-LOG", params)
	state.TrackerOpsWg.Wait()

	output := buf.String()
	if !strings.Contains(output, "token budget exhausted, blocking re-dispatch") {
		t.Fatalf("log output = %q, want to contain the token refusal message", output)
	}
	for _, attr := range []string{
		"reason=token_budget",
		"used_tokens=1500",
		"budget_tokens=1000",
		"used_sessions=2",
		"budget_sessions=0",
		"issue_id=ISS-TOK-LOG",
	} {
		if !strings.Contains(output, attr) {
			t.Errorf("log output missing attribute %q: %q", attr, output)
		}
	}
	if strings.Contains(output, "token budget cannot be fully evaluated") {
		t.Errorf("unexpected incomplete-budget warning for an issue blocked on measured spend: %q", output)
	}
}

func TestHandleRetryTimer_TokenBudgetIncomplete(t *testing.T) {
	t.Parallel()

	const warning = "token budget cannot be fully evaluated, allowing dispatch"

	tests := []struct {
		name      string
		store     *mockRetryStore
		wantAttrs []string
	}{
		{
			name:      "an unmeasured session",
			store:     &mockRetryStore{tokenSum: 500, tokenUnmeasured: 1},
			wantAttrs: []string{"used_tokens=500", "unmeasured_sessions=1"},
		},
		{
			name:      "a measured session with an unaccounted turn",
			store:     &mockRetryStore{tokenSum: 500, tokenSessionCount: 1, tokenUnaccounted: 1},
			wantAttrs: []string{"used_tokens=500", "unmeasured_sessions=0", "unaccounted_turns=1"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			tracker := &mockRetryTracker{fetchedIssue: candidateIssue("ISS-TOK-INC", "PROJ-TOK-INC", "To Do")}
			dispatched := make(chan struct{}, 2)
			params := defaultRetryParams(t, tt.store, tracker)
			params.MaxTokens = 1000
			params.Logger = logger
			params.MakeWorkerFn = func(_, _, _, _, _ string, _ domain.AgentAdapter, _ AttemptSettings) WorkerFunc {
				return func(_ context.Context, _ domain.Issue, _ *int) {
					dispatched <- struct{}{}
				}
			}

			// The retry lane runs once per retry rather than once per tick,
			// so the warning is not edge-triggered.
			for occurrence := 1; occurrence <= 2; occurrence++ {
				state := retryState(t, "ISS-TOK-INC", "PROJ-TOK-INC", 1)
				HandleRetryTimer(state, "ISS-TOK-INC", params)

				waittest.Receive(t, dispatched, fmt.Sprintf("occurrence %d: worker dispatch (an incomplete figure below the ceiling must not block dispatch)", occurrence))
			}

			output := buf.String()
			if got := strings.Count(output, warning); got != 2 {
				t.Fatalf("log contains %d %q records after two occurrences, want 2:\n%s", got, warning, output)
			}
			for _, attr := range append([]string{"budget_tokens=1000", "issue_id=ISS-TOK-INC"}, tt.wantAttrs...) {
				if !strings.Contains(output, attr) {
					t.Errorf("log output missing attribute %q: %q", attr, output)
				}
			}
		})
	}
}

func TestHandleRetryTimer_TokenBudgetFailOpenLogsWarning(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	store := &mockRetryStore{sumTotalTokensByIssueErr: errors.New("database locked")}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue("ISS-TOK-WARN", "PROJ-TOK-WARN", "To Do"),
	}
	state := retryState(t, "ISS-TOK-WARN", "PROJ-TOK-WARN", 1)

	dispatched := make(chan struct{}, 1)
	params := defaultRetryParams(t, store, tracker)
	params.MaxTokens = 1000
	params.Logger = logger
	params.MakeWorkerFn = func(_, _, _, _, _ string, _ domain.AgentAdapter, _ AttemptSettings) WorkerFunc {
		return func(_ context.Context, _ domain.Issue, _ *int) {
			dispatched <- struct{}{}
		}
	}

	HandleRetryTimer(state, "ISS-TOK-WARN", params)

	waittest.Receive(t, dispatched, "worker dispatch (fail-open must dispatch)")

	output := buf.String()
	if !strings.Contains(output, "token budget check failed, proceeding with dispatch") {
		t.Errorf("log output = %q, want to contain the fail-open warning", output)
	}
	if !strings.Contains(output, "error=") {
		t.Errorf("log output missing error attribute: %q", output)
	}
}

func TestHandleRetryTimer_WorkerStillRunningReschedulesInsteadOfDispatching(t *testing.T) {
	t.Parallel()

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{}

	state := retryState(t, "ISS-1", "ISS-1", 2)
	state.RetryAttempts["ISS-1"].Error = "worker exited: boom"
	state.Running["ISS-1"] = &RunningEntry{
		Identifier: "ISS-1",
		Issue:      candidateIssue("ISS-1", "ISS-1", "In Progress"),
		StartedAt:  time.Now().UTC(),
	}

	params := defaultRetryParams(t, store, tracker)

	workerCalled := false
	params.MakeWorkerFn = func(_, _, _, _, _ string, _ domain.AgentAdapter, _ AttemptSettings) WorkerFunc {
		return func(_ context.Context, _ domain.Issue, _ *int) {
			workerCalled = true
		}
	}

	HandleRetryTimer(state, "ISS-1", params)

	if workerCalled {
		t.Error("worker dispatched while issue still in Running, want no dispatch")
	}

	if tracker.fetchCount != 0 {
		t.Errorf("FetchIssueByID call count = %d, want 0", tracker.fetchCount)
	}

	entry, ok := state.RetryAttempts["ISS-1"]
	if !ok {
		t.Fatal("RetryAttempts[ISS-1] missing, want rescheduled")
	}
	if entry.Attempt != 2 {
		t.Errorf("rescheduled Attempt = %d, want 2 (same as original)", entry.Attempt)
	}
	if entry.Error != "worker still running" || entry.Trigger != "timer" {
		t.Errorf("rescheduled error, trigger = %q, %q, want %q, %q", entry.Error, entry.Trigger, "worker still running", "timer")
	}
	if entry.TimerHandle == nil {
		t.Error("rescheduled TimerHandle = nil, want non-nil")
	} else {
		entry.TimerHandle.Stop()
	}

	if _, claimed := state.Claimed["ISS-1"]; !claimed {
		t.Error("Claimed[ISS-1] missing, want preserved")
	}

	if len(store.savedEntries) != 1 {
		t.Fatalf("SaveRetryEntry call count = %d, want 1", len(store.savedEntries))
	}
	if store.savedEntries[0].Attempt != 2 {
		t.Errorf("saved Attempt = %d, want 2", store.savedEntries[0].Attempt)
	}
}

func TestHandleRetryTimer_SSHHostAcquisition(t *testing.T) {
	t.Parallel()

	t.Run("acquires host with preference", func(t *testing.T) {
		t.Parallel()

		hp := NewHostPool([]string{"host-a", "host-b"}, 2)
		store := &mockRetryStore{}
		tracker := &mockRetryTracker{
			fetchedIssue: candidateIssue("ISS-SSH", "ISS-SSH", "To Do"),
		}

		state := retryState(t, "ISS-SSH", "ISS-SSH", 2)
		state.RetryAttempts["ISS-SSH"].LastSSHHost = "host-b"

		params := defaultRetryParams(t, store, tracker)
		params.HostPool = hp

		ch := make(chan struct{}, 1)
		params.MakeWorkerFn = func(_, sshHost, _, _, _ string, _ domain.AgentAdapter, _ AttemptSettings) WorkerFunc {
			return func(_ context.Context, _ domain.Issue, _ *int) {
				if sshHost != "host-b" {
					t.Errorf("MakeWorkerFn sshHost = %q, want \"host-b\" (preferred)", sshHost)
				}
				ch <- struct{}{}
			}
		}

		HandleRetryTimer(state, "ISS-SSH", params)

		waittest.Receive(t, ch, "worker execution")

		if hp.HostFor("ISS-SSH") != "host-b" {
			t.Errorf("HostFor(ISS-SSH) = %q, want \"host-b\"", hp.HostFor("ISS-SSH"))
		}
	})

	t.Run("no SSH capacity reschedules", func(t *testing.T) {
		t.Parallel()

		hp := NewHostPool([]string{"host-a"}, 1)
		hp.AcquireHost("OTHER-1", "")

		store := &mockRetryStore{}
		tracker := &mockRetryTracker{
			fetchedIssue: candidateIssue("ISS-FULL", "ISS-FULL", "To Do"),
		}

		state := retryState(t, "ISS-FULL", "ISS-FULL", 1)
		state.RetryAttempts["ISS-FULL"].ReactionKind = ReactionKindCI
		params := defaultRetryParams(t, store, tracker)
		params.HostPool = hp

		HandleRetryTimer(state, "ISS-FULL", params)

		if _, ok := state.Running["ISS-FULL"]; ok {
			t.Error("Running[ISS-FULL] present, want absent (no SSH capacity)")
		}

		entry, ok := state.RetryAttempts["ISS-FULL"]
		if !ok {
			t.Fatal("RetryAttempts[ISS-FULL] missing, want rescheduled")
		}
		if entry.Attempt != 1 {
			t.Errorf("rescheduled Attempt = %d, want 1 (no free host is no failed attempt)", entry.Attempt)
		}
		if entry.Error != "no available SSH hosts" {
			t.Errorf("rescheduled Error = %q, want %q", entry.Error, "no available SSH hosts")
		}
		if entry.ReactionKind != ReactionKindCI {
			t.Errorf("rescheduled ReactionKind = %q, want %q", entry.ReactionKind, ReactionKindCI)
		}
		if entry.TimerHandle != nil {
			entry.TimerHandle.Stop()
		}
	})
}

func TestIsStaleRetryTimer(t *testing.T) {
	t.Parallel()

	// Each entry is built when its subtest runs: the timestamps are read
	// from the real clock, and a parallel subtest starved between the
	// table's construction and its run would age a freshly scheduled
	// entry past its own delay.
	tests := []struct {
		name  string
		entry func() *RetryEntry
		want  bool
	}{
		{
			name: "monotonic: freshly scheduled with long delay is stale",
			entry: func() *RetryEntry {
				return &RetryEntry{
					scheduledAt:      time.Now(),
					scheduledDelayMS: 60_000,
				}
			},
			want: true,
		},
		{
			name: "monotonic: delay already elapsed is not stale",
			entry: func() *RetryEntry {
				return &RetryEntry{
					scheduledAt:      time.Now().Add(-2 * time.Second),
					scheduledDelayMS: 1000,
				}
			},
			want: false,
		},
		{
			name: "monotonic: zero delay just scheduled is not stale",
			entry: func() *RetryEntry {
				return &RetryEntry{
					scheduledAt:      time.Now().Add(-time.Millisecond),
					scheduledDelayMS: 0,
				}
			},
			want: false,
		},
		{
			name: "startup-reconstructed: always non-stale regardless of DueAtMS",
			entry: func() *RetryEntry {
				return &RetryEntry{
					// scheduledAt left zero, as startup reconstruction leaves it.
					DueAtMS: time.Now().UnixMilli() + 3_600_000,
				}
			},
			want: false,
		},
		{
			name: "startup-reconstructed: past DueAtMS also non-stale",
			entry: func() *RetryEntry {
				return &RetryEntry{
					// Zero scheduledAt with a past DueAtMS: DueAtMS is
					// irrelevant to the decision, still non-stale.
					DueAtMS: time.Now().UnixMilli() - 10_000,
				}
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			entry := tt.entry()
			got := isStaleRetryTimer(entry)
			if got != tt.want {
				t.Errorf("isStaleRetryTimer(%+v) = %v, want %v", entry, got, tt.want)
			}
		})
	}
}

func TestHandleRetryTimer_WorkflowFilePropagated(t *testing.T) {
	t.Parallel()

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue("ISS-WF", "ISS-WF", "To Do"),
	}

	state := retryState(t, "ISS-WF", "ISS-WF", 1)

	params := defaultRetryParams(t, store, tracker)
	params.WorkflowFile = "infra.WORKFLOW.md"

	workerCalled := make(chan struct{}, 1)
	params.MakeWorkerFn = func(_, _, _, _, _ string, _ domain.AgentAdapter, _ AttemptSettings) WorkerFunc {
		return func(_ context.Context, _ domain.Issue, _ *int) {
			workerCalled <- struct{}{}
		}
	}

	HandleRetryTimer(state, "ISS-WF", params)

	waittest.Receive(t, workerCalled, "worker goroutine execution")

	running, ok := state.Running["ISS-WF"]
	if !ok {
		t.Fatal("Running[ISS-WF] missing after dispatch")
	}
	if running.WorkflowFile != "infra.WORKFLOW.md" {
		t.Errorf("Running[ISS-WF].WorkflowFile = %q, want %q", running.WorkflowFile, "infra.WORKFLOW.md")
	}
}

func TestHandleRetryTimer_UsageDispositionFrozen(t *testing.T) {
	t.Parallel()

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue("ISS-UD", "ISS-UD", "To Do"),
	}

	state := retryState(t, "ISS-UD", "ISS-UD", 1)

	params := defaultRetryParams(t, store, tracker)
	var resolveCalls int
	params.ResolveAttemptSettings = func(DispatchResolution) AttemptSettings {
		resolveCalls++
		return AttemptSettings{UsageArrival: registry.UsageArrivalNone, UsageAttribution: registry.UsageAttributionNone}
	}

	workerCalled := make(chan struct{}, 1)
	var capturedArrival registry.UsageArrival
	params.MakeWorkerFn = func(_, _, _, _, _ string, _ domain.AgentAdapter, attempt AttemptSettings) WorkerFunc {
		capturedArrival = attempt.UsageArrival
		return func(_ context.Context, _ domain.Issue, _ *int) {
			workerCalled <- struct{}{}
		}
	}

	HandleRetryTimer(state, "ISS-UD", params)

	waittest.Receive(t, workerCalled, "worker goroutine execution")

	running, ok := state.Running["ISS-UD"]
	if !ok {
		t.Fatal("Running[ISS-UD] missing after dispatch")
	}
	if running.UsageArrival != registry.UsageArrivalNone || running.UsageAttribution != registry.UsageAttributionNone {
		t.Errorf("Running[ISS-UD] (UsageArrival, UsageAttribution) = (%q, %q), want (%q, %q)",
			running.UsageArrival, running.UsageAttribution, registry.UsageArrivalNone, registry.UsageAttributionNone)
	}
	if capturedArrival != registry.UsageArrivalNone {
		t.Errorf("MakeWorkerFn received arrival = %q, want %q (the same value frozen onto the entry)", capturedArrival, registry.UsageArrivalNone)
	}
	if resolveCalls != 1 {
		t.Errorf("ResolveAttemptSettings called %d times, want 1 (resolved once and shared with the worker)", resolveCalls)
	}
}

func TestHandleRetryTimer_BudgetExhaustedBlocksShouldDispatch(t *testing.T) {
	t.Parallel()

	const id = "ISS-COMP"
	spy := &spyMetrics{}
	state := retryState(t, id, "PROJ-COMP", 2)
	state.RetryAttempts[id].RuleName = "plan"
	state.RetryAttempts[id].StageLineage = StageLineage{PreviousRule: "specify", ChainID: "chain-1"}
	store := &mockRetryStore{runHistoryCount: 3}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue(id, "PROJ-COMP", "To Do"),
	}

	params := defaultRetryParams(t, store, tracker)
	params.MaxSessions = 3
	params.Metrics = spy

	HandleRetryTimer(state, id, params)

	if _, exhausted := state.BudgetExhausted[id]; !exhausted {
		t.Fatalf("BudgetExhausted[%s] missing after HandleRetryTimer budget exhaustion", id)
	}

	if len(spy.dispatches) != 0 {
		t.Errorf("dispatches = %v, want [] (budget exhaustion is not a dispatch)", spy.dispatches)
	}

	if ShouldDispatch(candidateIssue(id, "PROJ-COMP", "To Do"), state, params.ActiveStates, params.TerminalStates) {
		t.Error("ShouldDispatch() = true after budget exhaustion, want false")
	}

	requireLivePasses(t, "UpsertLivePass", store.upserted, []storage.LivePass{{IssueID: id, Kind: storage.LivePassBudget, ChainID: "chain-1", RuleName: "plan", StagePrevious: "specify"}})
}

func TestHandleRetryTimer_BudgetMetrics(t *testing.T) {
	t.Parallel()

	t.Run("token gate enriches a session-blocked entry on a non-blocking read without a second increment", func(t *testing.T) {
		t.Parallel()

		spy := &spyMetrics{}
		store := &mockRetryStore{runHistoryCount: 5, tokenSum: 500, tokenSessionCount: 2, tokenUnmeasured: 0}
		tracker := &mockRetryTracker{}
		state := retryState(t, "ISS-ENRICH", "PROJ-ENRICH", 1)

		params := defaultRetryParams(t, store, tracker)
		params.MaxSessions = 3
		params.MaxTokens = 1000
		params.Metrics = spy

		HandleRetryTimer(state, "ISS-ENRICH", params)

		entry, ok := state.BudgetExhausted["ISS-ENRICH"]
		if !ok {
			t.Fatal("BudgetExhausted[ISS-ENRICH] missing, want present")
		}
		if entry.Reason != budgetReasonSession {
			t.Errorf("Reason = %q, want %q (session gate blocked first)", entry.Reason, budgetReasonSession)
		}
		if entry.UsedTokens == nil || *entry.UsedTokens != 500 {
			t.Errorf("UsedTokens = %v, want 500 (enriched by the non-blocking token read)", entry.UsedTokens)
		}
		if entry.UnmeasuredSessions == nil || *entry.UnmeasuredSessions != 0 {
			t.Errorf("UnmeasuredSessions = %v, want 0", entry.UnmeasuredSessions)
		}
		if len(spy.budgetExhaustions) != 1 || spy.budgetExhaustions[0] != budgetReasonSession {
			t.Errorf("IncBudgetExhaustions calls = %v, want [%q] (one increment; enrichment does not re-fire)", spy.budgetExhaustions, budgetReasonSession)
		}
	})

	t.Run("blocking on both ceilings in one timer fire produces exactly one increment carrying token_budget", func(t *testing.T) {
		t.Parallel()

		spy := &spyMetrics{}
		store := &mockRetryStore{runHistoryCount: 5, tokenSum: 1500, tokenSessionCount: 5}
		tracker := &mockRetryTracker{}
		state := retryState(t, "ISS-BOTH", "PROJ-BOTH", 1)

		params := defaultRetryParams(t, store, tracker)
		params.MaxSessions = 3
		params.MaxTokens = 1000
		params.Metrics = spy

		HandleRetryTimer(state, "ISS-BOTH", params)

		entry, ok := state.BudgetExhausted["ISS-BOTH"]
		if !ok {
			t.Fatal("BudgetExhausted[ISS-BOTH] missing, want present")
		}
		if entry.Reason != budgetReasonToken {
			t.Errorf("Reason = %q, want %q (the token gate overwrites the session block)", entry.Reason, budgetReasonToken)
		}
		if len(spy.budgetExhaustions) != 1 || spy.budgetExhaustions[0] != budgetReasonToken {
			t.Errorf("IncBudgetExhaustions calls = %v, want [%q] (once per timer fire, not once per gate)", spy.budgetExhaustions, budgetReasonToken)
		}
	})
}

func TestHandleRetryTimer_AbsenceCeilingIndependentOfMaxSessions(t *testing.T) {
	t.Parallel()

	t.Run("a generous absence ceiling leaves the tighter session budget as the block", func(t *testing.T) {
		t.Parallel()

		const issueID = "IND-BUDGET-BLOCKS"
		store := &mockRetryStore{absenceCounts: map[string]int{issueID: 4}, runHistoryCount: 2}
		tracker := &mockRetryTracker{}
		state := retryState(t, issueID, "PROJ-IND", 1)
		params := defaultRetryParams(t, store, tracker)
		params.MaxSessions = 2
		params.MaxConsecutiveAbsences = 5

		HandleRetryTimer(state, issueID, params)

		if _, ok := state.Parked[issueID]; ok {
			t.Error("issue parked before its own five-absence ceiling was reached")
		}
		entry, ok := state.BudgetExhausted[issueID]
		if !ok || entry.Reason != budgetReasonSession {
			t.Errorf("BudgetExhausted[%s] = %+v, want reason %q", issueID, entry, budgetReasonSession)
		}
	})

	t.Run("absence reaches its own ceiling and parks despite a tighter session budget", func(t *testing.T) {
		t.Parallel()

		const issueID = "IND-PARK-TIGHT-BUDGET"
		store := &mockRetryStore{absenceCounts: map[string]int{issueID: 5}, runHistoryCount: 2}
		tracker := &mockRetryTracker{}
		state := retryState(t, issueID, "PROJ-IND", 1)
		params := defaultRetryParams(t, store, tracker)
		params.MaxSessions = 2
		params.MaxConsecutiveAbsences = 5

		HandleRetryTimer(state, issueID, params)
		state.TrackerOpsWg.Wait()

		entry := state.Parked[issueID]
		if entry == nil || entry.Reason != parkReasonHandoffAbsence {
			t.Errorf("Parked[%s] = %+v, want reason %q", issueID, entry, parkReasonHandoffAbsence)
		}
		if _, ok := state.BudgetExhausted[issueID]; ok {
			t.Error("BudgetExhausted set for an issue the absence ceiling already parked")
		}
	})

	t.Run("absence reaches its own tight ceiling and parks despite a generous session budget", func(t *testing.T) {
		t.Parallel()

		const issueID = "IND-PARK-LOOSE-BUDGET"
		store := &mockRetryStore{absenceCounts: map[string]int{issueID: 2}, runHistoryCount: 1}
		tracker := &mockRetryTracker{}
		state := retryState(t, issueID, "PROJ-IND", 1)
		params := defaultRetryParams(t, store, tracker)
		params.MaxSessions = 10
		params.MaxConsecutiveAbsences = 2

		HandleRetryTimer(state, issueID, params)
		state.TrackerOpsWg.Wait()

		entry := state.Parked[issueID]
		if entry == nil || entry.Reason != parkReasonHandoffAbsence {
			t.Errorf("Parked[%s] = %+v, want reason %q", issueID, entry, parkReasonHandoffAbsence)
		}
		if _, ok := state.BudgetExhausted[issueID]; ok {
			t.Error("BudgetExhausted set for an issue the absence ceiling already parked")
		}
	})
}

func TestHandleRetryTimer_SessionBudgetLogLine(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	store := &mockRetryStore{runHistoryCount: 5}
	tracker := &mockRetryTracker{}
	state := retryState(t, "ISS-SESS-LOG", "PROJ-SESS-LOG", 1)

	params := defaultRetryParams(t, store, tracker)
	params.MaxSessions = 3
	params.Logger = logger

	HandleRetryTimer(state, "ISS-SESS-LOG", params)
	state.TrackerOpsWg.Wait()

	output := buf.String()
	if !strings.Contains(output, "effort budget exhausted, blocking re-dispatch") {
		t.Fatalf("log output = %q, want to contain the session refusal message", output)
	}
	for _, attr := range []string{
		"reason=session_budget",
		"count=5",
		"max_sessions=3",
		"issue_id=ISS-SESS-LOG",
	} {
		if !strings.Contains(output, attr) {
			t.Errorf("log output missing attribute %q: %q", attr, output)
		}
	}
}

func TestHandleRetryTimer_ExhaustedAtSourcedFromAnnouncement(t *testing.T) {
	t.Parallel()

	t.Run("matching reason reuses the announced time", func(t *testing.T) {
		t.Parallel()

		store := &mockRetryStore{runHistoryCount: 5}
		tracker := &mockRetryTracker{}
		state := retryState(t, "ISS-REUSE", "PROJ-REUSE", 1)
		announcedAt := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
		state.BudgetAnnounced["ISS-REUSE"] = BudgetAnnouncement{Reason: budgetReasonSession, At: announcedAt}

		params := defaultRetryParams(t, store, tracker)
		params.MaxSessions = 3

		HandleRetryTimer(state, "ISS-REUSE", params)

		entry, ok := state.BudgetExhausted["ISS-REUSE"]
		if !ok {
			t.Fatal("BudgetExhausted[ISS-REUSE] missing, want present")
		}
		if !entry.ExhaustedAt.Equal(announcedAt) {
			t.Errorf("ExhaustedAt = %v, want %v (reused from the matching announcement)", entry.ExhaustedAt, announcedAt)
		}
	})

	t.Run("no matching announcement uses the current time", func(t *testing.T) {
		t.Parallel()

		store := &mockRetryStore{runHistoryCount: 5}
		tracker := &mockRetryTracker{}
		state := retryState(t, "ISS-FRESH", "PROJ-FRESH", 1)
		state.BudgetAnnounced["ISS-FRESH"] = BudgetAnnouncement{Reason: budgetReasonToken, At: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)}

		params := defaultRetryParams(t, store, tracker)
		params.MaxSessions = 3

		before := time.Now().UTC()
		HandleRetryTimer(state, "ISS-FRESH", params)
		after := time.Now().UTC()

		entry, ok := state.BudgetExhausted["ISS-FRESH"]
		if !ok {
			t.Fatal("BudgetExhausted[ISS-FRESH] missing, want present")
		}
		if entry.ExhaustedAt.Before(before) || entry.ExhaustedAt.After(after) {
			t.Errorf("ExhaustedAt = %v, want within [%v, %v] (fresh timestamp on a reason mismatch)", entry.ExhaustedAt, before, after)
		}
	})
}

func TestHandleRetryTimer_ContinuationContextPropagated(t *testing.T) {
	t.Parallel()

	const id = "ISS-CI-RETRY"
	contContext := map[string]any{
		"ci_failure": map[string]any{
			"status":        "failing",
			"failing_count": 3,
			"ref":           "feature/fix",
		},
	}

	state := NewState(5000, 4, 0, nil, AgentTotals{})
	state.Claimed[id] = struct{}{}
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:             id,
		Identifier:          id,
		Attempt:             2,
		ContinuationContext: contContext,
	}

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue(id, id, "In Progress"),
	}
	params := defaultRetryParams(t, store, tracker)

	HandleRetryTimer(state, id, params)

	t.Cleanup(func() { state.WorkerWg.Wait() })

	entry, ok := state.Running[id]
	if !ok {
		t.Fatal("issue not dispatched; state.Running[id] missing")
	}
	if entry.ContinuationContext == nil {
		t.Fatal("RunningEntry.ContinuationContext is nil; want continuation map")
	}
	ciData, ok := entry.ContinuationContext["ci_failure"].(map[string]any)
	if !ok {
		t.Fatal("ContinuationContext[ci_failure] is not map[string]any")
	}
	if ciData["status"] != "failing" {
		t.Errorf("ContinuationContext[ci_failure][status] = %v, want %q", ciData["status"], "failing")
	}
	if ciData["failing_count"] != 3 {
		t.Errorf("ContinuationContext[ci_failure][failing_count] = %v, want 3", ciData["failing_count"])
	}
}

func TestHandleRetryTimer_NilContinuationContext_NotPropagated(t *testing.T) {
	t.Parallel()

	const id = "ISS-NO-CI"

	state := NewState(5000, 4, 0, nil, AgentTotals{})
	state.Claimed[id] = struct{}{}
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:             id,
		Identifier:          id,
		Attempt:             1,
		ContinuationContext: nil,
	}

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue(id, id, "In Progress"),
	}
	params := defaultRetryParams(t, store, tracker)

	HandleRetryTimer(state, id, params)

	t.Cleanup(func() { state.WorkerWg.Wait() })

	entry, ok := state.Running[id]
	if !ok {
		t.Fatal("issue not dispatched; state.Running[id] missing")
	}
	if entry.ContinuationContext != nil {
		t.Errorf("RunningEntry.ContinuationContext = %v, want nil", entry.ContinuationContext)
	}
}

func TestHandleRetryTimer_ContinuationDispatch_MarksReactionDispatched(t *testing.T) {
	t.Parallel()

	const id = "ISS-CI-1"

	state := NewState(5000, 4, 0, nil, AgentTotals{})
	state.Claimed[id] = struct{}{}
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:             id,
		Identifier:          id,
		Attempt:             1,
		ReactionKind:        ReactionKindCI,
		ContinuationContext: map[string]any{"ci_failure": map[string]any{}},
	}

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue(id, id, "In Progress"),
	}
	params := defaultRetryParams(t, store, tracker)

	HandleRetryTimer(state, id, params)
	t.Cleanup(func() { state.WorkerWg.Wait() })

	if store.markDispatchedCalls != 1 {
		t.Errorf("MarkReactionDispatched calls = %d, want 1", store.markDispatchedCalls)
	}
	if store.markDispatchedIssueID != id {
		t.Errorf("MarkReactionDispatched issueID = %q, want %q", store.markDispatchedIssueID, id)
	}
	if store.markDispatchedKind != ReactionKindCI {
		t.Errorf("MarkReactionDispatched kind = %q, want %q", store.markDispatchedKind, ReactionKindCI)
	}
	if _, ok := state.Running[id]; !ok {
		t.Errorf("Running[%s] missing after dispatch, want present", id)
	}
}

func TestHandleRetryTimer_NonReactionRetry_DoesNotMarkDispatched(t *testing.T) {
	t.Parallel()

	const id = "ISS-ERR-1"

	state := NewState(5000, 4, 0, nil, AgentTotals{})
	state.Claimed[id] = struct{}{}
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:    id,
		Identifier: id,
		Attempt:    2,
	}

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue(id, id, "To Do"),
	}
	params := defaultRetryParams(t, store, tracker)

	HandleRetryTimer(state, id, params)
	t.Cleanup(func() { state.WorkerWg.Wait() })

	if store.markDispatchedCalls != 0 {
		t.Errorf("MarkReactionDispatched calls = %d, want 0 for non-reaction retry", store.markDispatchedCalls)
	}
	if _, ok := state.Running[id]; !ok {
		t.Errorf("Running[%s] missing after dispatch, want present", id)
	}
}

func TestHandleRetryTimer_ReschedulePreservesReactionKind(t *testing.T) {
	t.Parallel()

	const id = "ISS-CI-2"

	state := NewState(5000, 4, 0, nil, AgentTotals{})
	state.Claimed[id] = struct{}{}
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:      id,
		Identifier:   id,
		Attempt:      1,
		ReactionKind: ReactionKindCI,
	}
	state.Running[id] = &RunningEntry{
		Identifier: id,
		Issue:      candidateIssue(id, id, "In Progress"),
		StartedAt:  time.Now().UTC(),
	}

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{}
	params := defaultRetryParams(t, store, tracker)

	HandleRetryTimer(state, id, params)

	if store.markDispatchedCalls != 0 {
		t.Errorf("MarkReactionDispatched calls = %d, want 0 (reschedule, no dispatch)", store.markDispatchedCalls)
	}

	entry, ok := state.RetryAttempts[id]
	if !ok {
		t.Fatal("RetryAttempts[ISS-CI-2] missing, want rescheduled")
	}
	if entry.ReactionKind != ReactionKindCI {
		t.Errorf("rescheduled RetryAttempts[%s].ReactionKind = %q, want %q", id, entry.ReactionKind, ReactionKindCI)
	}
	if entry.TimerHandle != nil {
		entry.TimerHandle.Stop()
	}
}

func TestHandleRetryTimer_ContinuationMarkDispatchedError(t *testing.T) {
	t.Parallel()

	const id = "ISS-CI-3"

	state := NewState(5000, 4, 0, nil, AgentTotals{})
	state.Claimed[id] = struct{}{}
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:             id,
		Identifier:          id,
		Attempt:             1,
		ReactionKind:        ReactionKindCI,
		ContinuationContext: map[string]any{"ci_failure": map[string]any{}},
	}

	store := &mockRetryStore{markDispatchedErr: errors.New("db locked")}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue(id, id, "In Progress"),
	}
	params := defaultRetryParams(t, store, tracker)

	HandleRetryTimer(state, id, params)
	t.Cleanup(func() { state.WorkerWg.Wait() })

	if store.markDispatchedCalls != 1 {
		t.Errorf("MarkReactionDispatched calls = %d, want 1", store.markDispatchedCalls)
	}
	if _, ok := state.Running[id]; !ok {
		t.Errorf("Running[%s] missing after dispatch, want present (error is non-fatal)", id)
	}
}

func TestHandleRetryTimer_SessionID_PassedToMakeWorkerFn(t *testing.T) {
	t.Parallel()

	const id = "ISS-SESS"
	const wantSessionID = "sess-abc"

	state := retryState(t, id, id, 2)
	state.RetryAttempts[id].SessionID = wantSessionID

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue(id, id, "In Progress"),
	}
	params := defaultRetryParams(t, store, tracker)

	var gotSessionID string
	ch := make(chan struct{}, 1)
	params.MakeWorkerFn = func(resumeSessionID, _, _, _, _ string, _ domain.AgentAdapter, _ AttemptSettings) WorkerFunc {
		gotSessionID = resumeSessionID
		return func(_ context.Context, _ domain.Issue, _ *int) {
			ch <- struct{}{}
		}
	}

	HandleRetryTimer(state, id, params)

	waittest.Receive(t, ch, "worker execution")

	if gotSessionID != wantSessionID {
		t.Errorf("MakeWorkerFn resumeSessionID = %q, want %q", gotSessionID, wantSessionID)
	}
}

func TestHandleRetryTimer_PassesReactionKindToMakeWorkerFn(t *testing.T) {
	t.Parallel()

	const id = "ISS-LR-RK"
	state := retryState(t, id, id, 1)
	state.RetryAttempts[id].ReactionKind = ReactionKindLabelReview
	state.RetryAttempts[id].RuleName = "plan"
	state.RetryAttempts[id].StageLineage = StageLineage{ChainID: "chain-1"}

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue(id, id, "In Progress"),
	}
	params := defaultRetryParams(t, store, tracker)

	var gotReactionKind string
	ch := make(chan struct{}, 1)
	params.MakeWorkerFn = func(_, _, _, _, reactionKind string, _ domain.AgentAdapter, _ AttemptSettings) WorkerFunc {
		gotReactionKind = reactionKind
		return func(_ context.Context, _ domain.Issue, _ *int) {
			ch <- struct{}{}
		}
	}

	HandleRetryTimer(state, id, params)

	waittest.Receive(t, ch, "worker execution")

	if gotReactionKind != ReactionKindLabelReview {
		t.Errorf("MakeWorkerFn reactionKind = %q, want %q", gotReactionKind, ReactionKindLabelReview)
	}
	requireLivePasses(t, "UpsertLivePass", store.upserted, nil)
}

func TestHandleRetryTimer_Reschedule_PreservesSessionID(t *testing.T) {
	t.Parallel()

	const id = "ISS-SESS-RESCHEDULE"
	const wantSessionID = "sess-preserve"

	state := retryState(t, id, id, 2)
	state.RetryAttempts[id].SessionID = wantSessionID
	state.MaxConcurrentAgents = 1
	state.Running["OTHER-1"] = &RunningEntry{
		Identifier: "OTHER-1",
		Issue:      candidateIssue("OTHER-1", "OTHER-1", "To Do"),
	}

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue(id, id, "To Do"),
	}
	params := defaultRetryParams(t, store, tracker)

	HandleRetryTimer(state, id, params)

	entry, ok := state.RetryAttempts[id]
	if !ok {
		t.Fatalf("RetryAttempts[%s] missing after no-slots reschedule, want present", id)
	}
	if entry.SessionID != wantSessionID {
		t.Errorf("RetryAttempts[%s].SessionID = %q, want %q", id, entry.SessionID, wantSessionID)
	}
	if entry.TimerHandle != nil {
		entry.TimerHandle.Stop()
	}
}

func TestHandleRetryTimer_ReactionReviewInHandoffStateDispatches(t *testing.T) {
	t.Parallel()

	const id = "HANDOFF-REVIEW"
	contContext := map[string]any{
		"review_comments": map[string]any{"count": 3},
	}

	state := NewState(5000, 4, 0, nil, AgentTotals{})
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:             id,
		Identifier:          id,
		Attempt:             1,
		ReactionKind:        ReactionKindReview,
		ContinuationContext: contContext,
		SessionID:           "sess-r1",
	}

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue(id, id, "Ready For Review"),
	}
	params := defaultRetryParams(t, store, tracker)
	params.HandoffState = "Ready For Review"

	HandleRetryTimer(state, id, params)
	t.Cleanup(func() { state.WorkerWg.Wait() })

	entry, ok := state.Running[id]
	if !ok {
		t.Fatalf("Running[%s] missing after handoff-state review dispatch", id)
	}
	if entry.ContinuationContext == nil {
		t.Fatal("RunningEntry.ContinuationContext is nil, want forwarded context")
	}
	if _, ok := entry.ContinuationContext["review_comments"]; !ok {
		t.Error("RunningEntry.ContinuationContext missing review_comments key")
	}
	if entry.ReactionKind != ReactionKindReview {
		t.Errorf("RunningEntry.ReactionKind = %q, want %q", entry.ReactionKind, ReactionKindReview)
	}
	if store.markDispatchedCalls != 1 {
		t.Errorf("MarkReactionDispatched calls = %d, want 1", store.markDispatchedCalls)
	}
	if store.markDispatchedIssueID != id {
		t.Errorf("MarkReactionDispatched issueID = %q, want %q", store.markDispatchedIssueID, id)
	}
	if store.markDispatchedKind != ReactionKindReview {
		t.Errorf("MarkReactionDispatched kind = %q, want %q", store.markDispatchedKind, ReactionKindReview)
	}
	if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
		t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
	}
	if _, claimed := state.Claimed[id]; !claimed {
		t.Errorf("Claimed[%s] missing after dispatch, want claimed (set by DispatchIssue)", id)
	}
	if _, ok := state.RetryAttempts[id]; ok {
		t.Errorf("RetryAttempts[%s] present after dispatch, want cleared", id)
	}
}

func TestHandleRetryTimer_ReactionCIInHandoffStateDispatches(t *testing.T) {
	t.Parallel()

	const id = "HANDOFF-CI"
	contContext := map[string]any{
		"ci_failure": map[string]any{"status": "failing"},
	}

	state := NewState(5000, 4, 0, nil, AgentTotals{})
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:             id,
		Identifier:          id,
		Attempt:             1,
		ReactionKind:        ReactionKindCI,
		ContinuationContext: contContext,
	}

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue(id, id, "Ready For Review"),
	}
	params := defaultRetryParams(t, store, tracker)
	params.HandoffState = "Ready For Review"

	HandleRetryTimer(state, id, params)
	t.Cleanup(func() { state.WorkerWg.Wait() })

	entry, ok := state.Running[id]
	if !ok {
		t.Fatalf("Running[%s] missing after handoff-state CI dispatch", id)
	}
	if entry.ReactionKind != ReactionKindCI {
		t.Errorf("RunningEntry.ReactionKind = %q, want %q", entry.ReactionKind, ReactionKindCI)
	}
	if entry.ContinuationContext == nil {
		t.Fatal("RunningEntry.ContinuationContext is nil, want forwarded context")
	}
	if store.markDispatchedCalls != 1 {
		t.Errorf("MarkReactionDispatched calls = %d, want 1", store.markDispatchedCalls)
	}
	if store.markDispatchedKind != ReactionKindCI {
		t.Errorf("MarkReactionDispatched kind = %q, want %q", store.markDispatchedKind, ReactionKindCI)
	}
	if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
		t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
	}
}

func TestHandleRetryTimer_NonReactionInHandoffStateReleasesClaim(t *testing.T) {
	t.Parallel()

	const id = "HANDOFF-NONREACTION"

	state := NewState(5000, 4, 0, nil, AgentTotals{})
	state.Claimed[id] = struct{}{}
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:    id,
		Identifier: id,
		Attempt:    1,
	}

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue(id, id, "Ready For Review"),
	}
	params := defaultRetryParams(t, store, tracker)
	params.HandoffState = "Ready For Review"

	HandleRetryTimer(state, id, params)

	if _, running := state.Running[id]; running {
		t.Errorf("Running[%s] present, want absent (non-reaction in handoff state)", id)
	}
	if _, claimed := state.Claimed[id]; claimed {
		t.Errorf("Claimed[%s] still present, want released (non-reaction in handoff state)", id)
	}
	if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
		t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
	}
	if _, ok := state.RetryAttempts[id]; ok {
		t.Errorf("RetryAttempts[%s] present, want absent", id)
	}
	if store.markDispatchedCalls != 0 {
		t.Errorf("MarkReactionDispatched calls = %d, want 0", store.markDispatchedCalls)
	}
}

func TestHandleRetryTimer_ReactionInUnrelatedStateReschedules(t *testing.T) {
	t.Parallel()

	const id = "UNRELATED-REVIEW"
	contContext := map[string]any{
		"review_comments": map[string]any{"count": 1},
	}

	state := NewState(5000, 4, 0, nil, AgentTotals{})
	state.Claimed[id] = struct{}{}
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:             id,
		Identifier:          id,
		Attempt:             1,
		ReactionKind:        ReactionKindReview,
		Error:               "worker exited: boom",
		ContinuationContext: contContext,
		SessionID:           "sess-x",
		LastSSHHost:         "host-a",
	}

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue(id, id, "QA Review"),
	}
	params := defaultRetryParams(t, store, tracker)
	params.HandoffState = "Ready For Review"

	HandleRetryTimer(state, id, params)

	if _, running := state.Running[id]; running {
		t.Errorf("Running[%s] present, want absent (paused reaction reschedule)", id)
	}
	entry, ok := state.RetryAttempts[id]
	if !ok {
		t.Fatalf("RetryAttempts[%s] missing after paused reaction reschedule", id)
	}
	if entry.Attempt != 2 {
		t.Errorf("RetryAttempts[%s].Attempt = %d, want 2", id, entry.Attempt)
	}
	if entry.ReactionKind != ReactionKindReview {
		t.Errorf("RetryAttempts[%s].ReactionKind = %q, want %q", id, entry.ReactionKind, ReactionKindReview)
	}
	if entry.Error != "reaction retry paused by issue state" || entry.Trigger != "timer" {
		t.Errorf("RetryAttempts[%s] error, trigger = %q, %q, want %q, %q", id, entry.Error, entry.Trigger, "reaction retry paused by issue state", "timer")
	}
	if entry.ContinuationContext == nil {
		t.Fatal("RetryAttempts.ContinuationContext is nil, want preserved")
	}
	if _, ok := entry.ContinuationContext["review_comments"]; !ok {
		t.Error("RetryAttempts.ContinuationContext missing review_comments key")
	}
	if entry.SessionID != "sess-x" {
		t.Errorf("RetryAttempts[%s].SessionID = %q, want %q", id, entry.SessionID, "sess-x")
	}
	if entry.LastSSHHost != "host-a" {
		t.Errorf("RetryAttempts[%s].LastSSHHost = %q, want %q", id, entry.LastSSHHost, "host-a")
	}
	if len(store.savedEntries) != 0 {
		t.Errorf("SaveRetryEntry call count = %d, want 0 (reaction retry is runtime-only)", len(store.savedEntries))
	}
	if store.markDispatchedCalls != 0 {
		t.Errorf("MarkReactionDispatched calls = %d, want 0 (no dispatch)", store.markDispatchedCalls)
	}
	if entry.TimerHandle != nil {
		entry.TimerHandle.Stop()
	}
}

func TestHandleRetryTimer_NonReactionInUnrelatedStateReleasesClaim(t *testing.T) {
	t.Parallel()

	const id = "UNRELATED-NONREACTION"

	state := NewState(5000, 4, 0, nil, AgentTotals{})
	state.Claimed[id] = struct{}{}
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:    id,
		Identifier: id,
		Attempt:    1,
	}

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue(id, id, "QA Review"),
	}
	params := defaultRetryParams(t, store, tracker)
	params.HandoffState = "Ready For Review"

	HandleRetryTimer(state, id, params)

	if _, running := state.Running[id]; running {
		t.Errorf("Running[%s] present, want absent (non-reaction in unrelated state)", id)
	}
	if _, claimed := state.Claimed[id]; claimed {
		t.Errorf("Claimed[%s] still present, want released (non-reaction in unrelated state)", id)
	}
	if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
		t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
	}
	if _, ok := state.RetryAttempts[id]; ok {
		t.Errorf("RetryAttempts[%s] present, want absent", id)
	}
	if store.markDispatchedCalls != 0 {
		t.Errorf("MarkReactionDispatched calls = %d, want 0", store.markDispatchedCalls)
	}
}

func TestHandleRetryTimer_ReactionInTerminalStateReleasesClaim(t *testing.T) {
	t.Parallel()

	const id = "TERMINAL-REACTION"

	state := NewState(5000, 4, 0, nil, AgentTotals{})
	state.Claimed[id] = struct{}{}
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:      id,
		Identifier:   id,
		Attempt:      1,
		ReactionKind: ReactionKindCI,
	}

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue(id, id, "Done"),
	}
	params := defaultRetryParams(t, store, tracker)
	params.HandoffState = "Ready For Review"

	HandleRetryTimer(state, id, params)

	if _, running := state.Running[id]; running {
		t.Errorf("Running[%s] present, want absent (terminal state must not dispatch)", id)
	}
	if _, claimed := state.Claimed[id]; claimed {
		t.Errorf("Claimed[%s] still present, want released (terminal state)", id)
	}
	if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
		t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
	}
	if _, ok := state.RetryAttempts[id]; ok {
		t.Errorf("RetryAttempts[%s] present, want absent (terminal state)", id)
	}
	if len(store.savedEntries) != 0 {
		t.Errorf("SaveRetryEntry call count = %d, want 0 (terminal state releases)", len(store.savedEntries))
	}
}

func TestHandleRetryTimer_ReactionHandoffNoSlotsPreservesContext(t *testing.T) {
	t.Parallel()

	const id = "HANDOFF-NO-SLOTS"
	contContext := map[string]any{
		"review_comments": map[string]any{"count": 2},
	}

	state := NewState(5000, 1, 0, nil, AgentTotals{})
	state.Claimed[id] = struct{}{}
	state.Running["OTHER-1"] = &RunningEntry{
		Identifier: "OTHER-1",
		Issue:      candidateIssue("OTHER-1", "OTHER-1", "In Progress"),
	}
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:             id,
		Identifier:          id,
		Attempt:             1,
		ReactionKind:        ReactionKindReview,
		ContinuationContext: contContext,
		SessionID:           "sess-ns",
		LastSSHHost:         "host-x",
	}

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue(id, id, "Ready For Review"),
	}
	params := defaultRetryParams(t, store, tracker)
	params.HandoffState = "Ready For Review"

	HandleRetryTimer(state, id, params)

	if _, running := state.Running[id]; running {
		t.Errorf("Running[%s] present, want absent (no global slots)", id)
	}
	entry, ok := state.RetryAttempts[id]
	if !ok {
		t.Fatalf("RetryAttempts[%s] missing after no-slots reschedule", id)
	}
	if entry.Attempt != 1 {
		t.Errorf("RetryAttempts[%s].Attempt = %d, want 1 (a full slot is no failed attempt)", id, entry.Attempt)
	}
	if entry.Error != "no available orchestrator slots" {
		t.Errorf("RetryAttempts[%s].Error = %q, want %q", id, entry.Error, "no available orchestrator slots")
	}
	if entry.ReactionKind != ReactionKindReview {
		t.Errorf("RetryAttempts[%s].ReactionKind = %q, want %q", id, entry.ReactionKind, ReactionKindReview)
	}
	if entry.ContinuationContext == nil {
		t.Fatal("RetryAttempts.ContinuationContext is nil after no-slots reschedule, want preserved")
	}
	if entry.SessionID != "sess-ns" {
		t.Errorf("RetryAttempts[%s].SessionID = %q, want %q", id, entry.SessionID, "sess-ns")
	}
	if entry.LastSSHHost != "host-x" {
		t.Errorf("RetryAttempts[%s].LastSSHHost = %q, want %q", id, entry.LastSSHHost, "host-x")
	}
	if _, claimed := state.Claimed[id]; !claimed {
		t.Errorf("Claimed[%s] missing after no-slots reschedule, want claimed", id)
	}
	if store.markDispatchedCalls != 0 {
		t.Errorf("MarkReactionDispatched calls = %d, want 0 (no dispatch)", store.markDispatchedCalls)
	}
	if len(store.savedEntries) != 0 {
		t.Errorf("SaveRetryEntry call count = %d, want 0 (reaction retry is runtime-only)", len(store.savedEntries))
	}
	if entry.TimerHandle != nil {
		entry.TimerHandle.Stop()
	}
}

func TestHandleRetryTimer_ReactionHandoffPerStateCapExhaustedPreservesContext(t *testing.T) {
	t.Parallel()

	const id = "HANDOFF-PER-STATE"
	contContext := map[string]any{
		"ci_failure": map[string]any{"status": "failing"},
	}

	perStateMap := map[string]int{"ready for review": 1}
	state := NewState(5000, 5, 0, perStateMap, AgentTotals{})
	state.Running["OTHER-RFR"] = &RunningEntry{
		Identifier: "OTHER-RFR",
		Issue:      candidateIssue("OTHER-RFR", "OTHER-RFR", "Ready For Review"),
	}
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:             id,
		Identifier:          id,
		Attempt:             1,
		ReactionKind:        ReactionKindCI,
		ContinuationContext: contContext,
	}

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue(id, id, "Ready For Review"),
	}
	params := defaultRetryParams(t, store, tracker)
	params.HandoffState = "Ready For Review"

	HandleRetryTimer(state, id, params)

	if _, running := state.Running[id]; running {
		t.Errorf("Running[%s] present, want absent (per-state cap exhausted)", id)
	}
	entry, ok := state.RetryAttempts[id]
	if !ok {
		t.Fatalf("RetryAttempts[%s] missing after per-state cap reschedule", id)
	}
	if entry.Attempt != 1 {
		t.Errorf("RetryAttempts[%s].Attempt = %d, want 1 (a full slot is no failed attempt)", id, entry.Attempt)
	}
	if entry.ReactionKind != ReactionKindCI {
		t.Errorf("RetryAttempts[%s].ReactionKind = %q, want %q", id, entry.ReactionKind, ReactionKindCI)
	}
	if entry.ContinuationContext == nil {
		t.Fatal("RetryAttempts.ContinuationContext is nil after per-state cap reschedule, want preserved")
	}
	if store.markDispatchedCalls != 0 {
		t.Errorf("MarkReactionDispatched calls = %d, want 0 (no dispatch)", store.markDispatchedCalls)
	}
	if len(store.savedEntries) != 0 {
		t.Errorf("SaveRetryEntry call count = %d, want 0 (reaction retry is runtime-only)", len(store.savedEntries))
	}
	if entry.TimerHandle != nil {
		entry.TimerHandle.Stop()
	}
}

func TestHandleRetryTimer_ReactionActiveStateBlockerReschedules(t *testing.T) {
	t.Parallel()

	const id = "ACTIVE-BLOCKER-REACTION"
	contContext := map[string]any{
		"review_comments": map[string]any{"count": 1},
	}

	state := NewState(5000, 4, 0, nil, AgentTotals{})
	state.Claimed[id] = struct{}{}
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:             id,
		Identifier:          id,
		Attempt:             1,
		ReactionKind:        ReactionKindReview,
		Error:               "worker exited: boom",
		ContinuationContext: contContext,
		SessionID:           "sess-b",
		LastSSHHost:         "host-b",
	}

	store := &mockRetryStore{}
	issue := candidateIssue(id, id, "To Do")
	issue.BlockedBy = []domain.BlockerRef{
		{ID: "BLOCK-1", Identifier: "BLOCK-1", State: "In Progress"},
	}
	tracker := &mockRetryTracker{fetchedIssue: issue}
	params := defaultRetryParams(t, store, tracker)
	params.HandoffState = "Ready For Review"

	HandleRetryTimer(state, id, params)

	if _, running := state.Running[id]; running {
		t.Errorf("Running[%s] present, want absent (blocked reaction retry)", id)
	}
	entry, ok := state.RetryAttempts[id]
	if !ok {
		t.Fatalf("RetryAttempts[%s] missing after blocked reaction reschedule", id)
	}
	if entry.Attempt != 2 {
		t.Errorf("RetryAttempts[%s].Attempt = %d, want 2", id, entry.Attempt)
	}
	if entry.ReactionKind != ReactionKindReview {
		t.Errorf("RetryAttempts[%s].ReactionKind = %q, want %q", id, entry.ReactionKind, ReactionKindReview)
	}
	if entry.Error != "reaction retry paused by an open blocking issue" || entry.Trigger != "timer" {
		t.Errorf("RetryAttempts[%s] error, trigger = %q, %q, want %q, %q", id, entry.Error, entry.Trigger, "reaction retry paused by an open blocking issue", "timer")
	}
	if entry.ContinuationContext == nil {
		t.Fatal("RetryAttempts.ContinuationContext nil after blocker reschedule, want preserved")
	}
	if entry.SessionID != "sess-b" {
		t.Errorf("RetryAttempts[%s].SessionID = %q, want %q", id, entry.SessionID, "sess-b")
	}
	if entry.LastSSHHost != "host-b" {
		t.Errorf("RetryAttempts[%s].LastSSHHost = %q, want %q", id, entry.LastSSHHost, "host-b")
	}
	if store.markDispatchedCalls != 0 {
		t.Errorf("MarkReactionDispatched calls = %d, want 0 (no dispatch)", store.markDispatchedCalls)
	}
	if len(store.savedEntries) != 0 {
		t.Errorf("SaveRetryEntry call count = %d, want 0 (reaction retry is runtime-only)", len(store.savedEntries))
	}
	if entry.TimerHandle != nil {
		entry.TimerHandle.Stop()
	}
}

func TestHandleRetryTimer_NonReactionActiveStateBlockerReleasesClaim(t *testing.T) {
	t.Parallel()

	const id = "ACTIVE-BLOCKER-NONREACTION"

	state := NewState(5000, 4, 0, nil, AgentTotals{})
	state.Claimed[id] = struct{}{}
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:    id,
		Identifier: id,
		Attempt:    1,
	}

	store := &mockRetryStore{}
	issue := candidateIssue(id, id, "To Do")
	issue.BlockedBy = []domain.BlockerRef{
		{ID: "BLOCK-1", Identifier: "BLOCK-1", State: "In Progress"},
	}
	tracker := &mockRetryTracker{fetchedIssue: issue}
	params := defaultRetryParams(t, store, tracker)
	params.HandoffState = "Ready For Review"

	HandleRetryTimer(state, id, params)

	if _, running := state.Running[id]; running {
		t.Errorf("Running[%s] present, want absent (non-reaction blocked)", id)
	}
	if _, claimed := state.Claimed[id]; claimed {
		t.Errorf("Claimed[%s] still present, want released (non-reaction blocked)", id)
	}
	if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
		t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
	}
	if _, ok := state.RetryAttempts[id]; ok {
		t.Errorf("RetryAttempts[%s] present, want absent (non-reaction blocked)", id)
	}
	if len(store.savedEntries) != 0 {
		t.Errorf("SaveRetryEntry call count = %d, want 0 (no reschedule)", len(store.savedEntries))
	}
}

func TestHandleRetryTimer_UnknownReactionKindInHandoffStateReleasesClaim(t *testing.T) {
	t.Parallel()

	const id = "HANDOFF-UNKNOWN"

	state := NewState(5000, 4, 0, nil, AgentTotals{})
	state.Claimed[id] = struct{}{}
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:      id,
		Identifier:   id,
		Attempt:      1,
		ReactionKind: "merge_conflict",
	}

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue(id, id, "Ready For Review"),
	}
	handler := &recordHandler{}
	params := defaultRetryParams(t, store, tracker)
	params.HandoffState = "Ready For Review"
	params.Logger = slog.New(handler)

	HandleRetryTimer(state, id, params)

	if _, running := state.Running[id]; running {
		t.Errorf("Running[%s] present, want absent (unknown reaction kind)", id)
	}
	if _, claimed := state.Claimed[id]; claimed {
		t.Errorf("Claimed[%s] still present, want released (unknown kind treated as non-reaction)", id)
	}
	if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
		t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
	}
	if handler.countByMessage("found unknown reaction kind in retry entry") != 1 {
		t.Errorf("Warn('found unknown reaction kind in retry entry') emitted %d times, want 1",
			handler.countByMessage("found unknown reaction kind in retry entry"))
	}
	if store.markDispatchedCalls != 0 {
		t.Errorf("MarkReactionDispatched calls = %d, want 0 (unknown kind)", store.markDispatchedCalls)
	}
}

func TestHandleRetryTimer_HandoffReactionStartsWithoutExistingClaim(t *testing.T) {
	t.Parallel()

	const id = "HANDOFF-NO-CLAIM"

	// No pre-existing claim: guards against a guard that wrongly requires
	// a prior claim before dispatching a handoff-state reaction retry.
	state := NewState(5000, 4, 0, nil, AgentTotals{})
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:      id,
		Identifier:   id,
		Attempt:      1,
		ReactionKind: ReactionKindReview,
	}

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue(id, id, "Ready For Review"),
	}
	params := defaultRetryParams(t, store, tracker)
	params.HandoffState = "Ready For Review"

	HandleRetryTimer(state, id, params)
	t.Cleanup(func() { state.WorkerWg.Wait() })

	if _, ok := state.Running[id]; !ok {
		t.Fatalf("Running[%s] missing after no-claim handoff dispatch, want worker dispatched", id)
	}
	if _, claimed := state.Claimed[id]; !claimed {
		t.Errorf("Claimed[%s] absent after dispatch, want DispatchIssue to add claim", id)
	}
}

func TestHandleRetryTimer_FrozenFieldsPropagatedToRunningEntry(t *testing.T) {
	t.Parallel()

	const id = "ISS-FROZEN"
	const wantAgentKind = "claude-code"
	const wantRuleName = "bug-rule"
	const wantTemplateID = "/abs/prompts/bug.md"

	state := NewState(5000, 4, 0, nil, AgentTotals{})
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:    id,
		Identifier: id,
		Attempt:    2,
		AgentKind:  wantAgentKind,
		RuleName:   wantRuleName,
		TemplateID: wantTemplateID,
	}
	state.Claimed[id] = struct{}{}

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue(id, id, "To Do"),
	}

	var capturedAgentKind, capturedTemplateID string
	params := defaultRetryParams(t, store, tracker)
	params.MakeWorkerFn = func(_, _, agentKind, templateID, _ string, _ domain.AgentAdapter, _ AttemptSettings) WorkerFunc {
		capturedAgentKind = agentKind
		capturedTemplateID = templateID
		return func(_ context.Context, _ domain.Issue, _ *int) {}
	}
	params.AgentAdapterByKind = func(kind string) (domain.AgentAdapter, error) {
		if kind != wantAgentKind {
			t.Errorf("AgentAdapterByKind(kind) = %q, want %q", kind, wantAgentKind)
		}
		return &mockAgentAdapter{}, nil
	}

	HandleRetryTimer(state, id, params)
	t.Cleanup(func() { state.WorkerWg.Wait() })

	entry, ok := state.Running[id]
	if !ok {
		t.Fatal("Running entry missing after retry dispatch")
	}

	if entry.AgentKind != wantAgentKind {
		t.Errorf("RunningEntry.AgentKind = %q, want %q", entry.AgentKind, wantAgentKind)
	}
	if entry.RuleName != wantRuleName {
		t.Errorf("RunningEntry.RuleName = %q, want %q", entry.RuleName, wantRuleName)
	}
	if entry.TemplateID != wantTemplateID {
		t.Errorf("RunningEntry.TemplateID = %q, want %q", entry.TemplateID, wantTemplateID)
	}
	if capturedAgentKind != wantAgentKind {
		t.Errorf("MakeWorkerFn agentKind = %q, want %q", capturedAgentKind, wantAgentKind)
	}
	if capturedTemplateID != wantTemplateID {
		t.Errorf("MakeWorkerFn templateID = %q, want %q", capturedTemplateID, wantTemplateID)
	}
}

func TestHandleRetryTimer_ReschedulePreservesFrozenFields(t *testing.T) {
	t.Parallel()

	const id = "ISS-RESCHED"
	const wantAgentKind = "copilot"
	const wantRuleName = "feature-rule"
	const wantTemplateID = "/abs/prompts/feature.md"

	state := NewState(1, 1, 0, nil, AgentTotals{})
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:    id,
		Identifier: id,
		Attempt:    1,
		AgentKind:  wantAgentKind,
		RuleName:   wantRuleName,
		TemplateID: wantTemplateID,
	}
	state.Claimed[id] = struct{}{}
	state.Running["OTHER"] = &RunningEntry{Identifier: "OTHER"}

	store := &mockRetryStore{}
	tracker := &mockRetryTracker{
		fetchedIssue: candidateIssue(id, id, "To Do"),
	}
	params := defaultRetryParams(t, store, tracker)

	HandleRetryTimer(state, id, params)

	newEntry, ok := state.RetryAttempts[id]
	if !ok {
		t.Fatal("RetryAttempts entry missing after no-slots reschedule")
	}
	if newEntry.AgentKind != wantAgentKind {
		t.Errorf("RetryEntry.AgentKind = %q, want %q", newEntry.AgentKind, wantAgentKind)
	}
	if newEntry.RuleName != wantRuleName {
		t.Errorf("RetryEntry.RuleName = %q, want %q", newEntry.RuleName, wantRuleName)
	}
	if newEntry.TemplateID != wantTemplateID {
		t.Errorf("RetryEntry.TemplateID = %q, want %q", newEntry.TemplateID, wantTemplateID)
	}
	if newEntry.TimerHandle != nil {
		newEntry.TimerHandle.Stop()
	}
}

func TestHandleRetryTimer_FrozenFieldsPersistedOnReschedule(t *testing.T) {
	t.Parallel()

	const id = "ISS-PERSIST"
	const wantAgentKind = "codex"
	const wantRuleName = "docs-rule"
	const wantTemplateID = "/abs/prompts/docs.md"

	state := NewState(1, 1, 0, nil, AgentTotals{})
	state.RetryAttempts[id] = &RetryEntry{
		IssueID:    id,
		Identifier: id,
		Attempt:    1,
		AgentKind:  wantAgentKind,
		RuleName:   wantRuleName,
		TemplateID: wantTemplateID,

		StageLineage:  StageLineage{PreviousRule: "specify", PreviousOutcome: "succeeded", ChainID: "chain-1"},
		IssueIdentity: IssueIdentity{Title: "held title", URL: "https://example.test/held"},
	}
	state.Claimed[id] = struct{}{}
	state.Running["OTHER"] = &RunningEntry{Identifier: "OTHER"}

	store := &mockRetryStore{}
	fired := candidateIssue(id, id, "To Do")
	fired.URL, fired.IssueType, fired.Labels = "https://example.test/fired", "Bug", []string{"a", "b"}
	tracker := &mockRetryTracker{fetchedIssue: fired}
	params := defaultRetryParams(t, store, tracker)

	HandleRetryTimer(state, id, params)

	if len(store.savedEntries) == 0 {
		t.Fatal("SaveRetryEntry not called after reschedule")
	}
	saved := store.savedEntries[0]
	if saved.AgentKind != wantAgentKind {
		t.Errorf("saved RetryEntry.AgentKind = %q, want %q", saved.AgentKind, wantAgentKind)
	}
	if saved.RuleName != wantRuleName {
		t.Errorf("saved RetryEntry.RuleName = %q, want %q", saved.RuleName, wantRuleName)
	}
	if saved.TemplateID != wantTemplateID {
		t.Errorf("saved RetryEntry.TemplateID = %q, want %q", saved.TemplateID, wantTemplateID)
	}
	if saved.StagePrevious != "specify" || saved.StagePreviousOutcome != "succeeded" || saved.ChainID != "chain-1" {
		t.Errorf("saved RetryEntry previous, outcome, chain = %q, %q, %q, want %q, %q, %q", saved.StagePrevious, saved.StagePreviousOutcome, saved.ChainID, "specify", "succeeded", "chain-1")
	}
	if saved.IssueTitle != "held title" || saved.IssueURL != "https://example.test/held" {
		t.Errorf("saved RetryEntry title, url = %q, %q, want the held %q, %q", saved.IssueTitle, saved.IssueURL, "held title", "https://example.test/held")
	}
	if saved.IssueType != "Bug" || !slices.Equal(saved.IssueLabels, []string{"a", "b"}) || saved.IssueState != "To Do" {
		t.Errorf("saved RetryEntry type, labels, state = %q, %q, %q, want %q, %q, %q", saved.IssueType, saved.IssueLabels, saved.IssueState, "Bug", []string{"a", "b"}, "To Do")
	}
	if entry, ok := state.RetryAttempts[id]; ok && entry.TimerHandle != nil {
		entry.TimerHandle.Stop()
	}
}

func stopRetryTimer(state *State, id string) {
	if entry, ok := state.RetryAttempts[id]; ok && entry.TimerHandle != nil {
		entry.TimerHandle.Stop()
	}
}

func logRecords(t *testing.T, buf *lockedBuf, message string) []map[string]any {
	t.Helper()
	var records []map[string]any
	for line := range strings.SplitSeq(buf.String(), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("log line %q is not JSON: %v", line, err)
		}
		if record["msg"] == message {
			records = append(records, record)
		}
	}
	return records
}

const selectionChangedMessage = "retry dispatching on the selection the configuration in force gives it"

type dispatchedWorker struct {
	resumeSessionID string
	host            string
	agentKind       string
	templateID      string
	reactionKind    string
}

func capturingRetryParams(t *testing.T, store *mockRetryStore, tracker *mockRetryTracker, dispatched *[]dispatchedWorker) HandleRetryTimerParams {
	t.Helper()
	params := defaultRetryParams(t, store, tracker)
	params.MakeWorkerFn = func(resumeSessionID, host, agentKind, templateID, reactionKind string, _ domain.AgentAdapter, _ AttemptSettings) WorkerFunc {
		*dispatched = append(*dispatched, dispatchedWorker{resumeSessionID, host, agentKind, templateID, reactionKind})
		return func(context.Context, domain.Issue, *int) {}
	}
	return params
}

func frozenRetryState(id string, entry RetryEntry) *State {
	state := NewState(5000, 4, 0, nil, AgentTotals{})
	entry.IssueID, entry.Identifier = id, id
	state.RetryAttempts[id] = &entry
	state.Claimed[id] = struct{}{}
	return state
}

func TestHandleRetryTimer_StageLineage(t *testing.T) {
	t.Parallel()

	const fresh = "<fresh>"
	passAt := time.Date(2026, 3, 19, 9, 0, 0, 0, time.UTC)
	hopPassAt := passAt.Add(-time.Hour)
	carried := StageLineage{PreviousRule: "specify", PreviousOutcome: "succeeded", ChainID: "chain-1", DispatchedAt: passAt}
	hop := &StageHopEntry{SourceRule: "plan", TargetRule: "implement", PreviousOutcome: "no_change", ChainID: "chain-hop", DispatchedAt: hopPassAt}
	tests := []struct {
		name        string
		lineage     StageLineage
		hop         *StageHopEntry
		resolveRule string
		want        StageLineage
	}{
		{"a retry keeping its rule carries the chain and pass time it was frozen with", carried, nil, "", carried},
		{"an empty carried chain is replaced and the pair is kept", StageLineage{PreviousRule: "specify", PreviousOutcome: "succeeded"}, nil, "",
			StageLineage{PreviousRule: "specify", PreviousOutcome: "succeeded", ChainID: fresh}},
		{"a retry routed afresh to a rule no hop targeted starts a chain", carried, nil, "implement", StageLineage{ChainID: fresh}},
		{"a retry routed afresh to the rule a hop targeted inherits the hop's chain and pass time", carried, hop, "implement",
			StageLineage{PreviousRule: "plan", PreviousOutcome: "no_change", ChainID: "chain-hop", DispatchedAt: hopPassAt}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			const id = "ISS-LINEAGE"
			state := frozenRetryState(id, RetryEntry{Attempt: 1, AgentKind: "kind-a", RuleName: "plan", StageLineage: tt.lineage})
			if tt.hop != nil {
				state.StageHops[id] = tt.hop
			}
			store := &mockRetryStore{}
			params := capturingRetryParams(t, store, &mockRetryTracker{fetchedIssue: candidateIssue(id, id, "To Do")}, new([]dispatchedWorker))
			if tt.resolveRule != "" {
				params.ResolveSelection = func(frozen DispatchResolution, _ domain.Issue) DispatchResolution {
					frozen.RuleName = tt.resolveRule
					return frozen
				}
			}

			HandleRetryTimer(state, id, params)

			running := state.Running[id]
			if running == nil {
				t.Fatal("Running[id] missing after dispatch")
			}
			want := tt.want
			if want.DispatchedAt.IsZero() {
				want.DispatchedAt = running.StartedAt
			}
			got := running.StageLineage
			if want.ChainID == fresh && got.ChainID != "" && got.ChainID != tt.lineage.ChainID {
				got.ChainID = fresh
			}
			if got != want {
				t.Errorf("RunningEntry.StageLineage = %+v, want %+v (a fresh chain differs from %q, an unset pass time is the run's start %v)", got, want, tt.lineage.ChainID, running.StartedAt)
			}
			requireLivePasses(t, "UpsertLivePass", store.upserted, []storage.LivePass{{IssueID: id, Kind: storage.LivePassRunning, ChainID: running.StageLineage.ChainID, RuleName: cmp.Or(tt.resolveRule, "plan"), StagePrevious: tt.want.PreviousRule}})
			if store.upsertedAtRetryDelete != 1 {
				t.Errorf("live passes stored before DeleteRetryEntry = %d, want 1", store.upsertedAtRetryDelete)
			}
		})
	}
}

func TestHandleRetryTimer_AdapterLookupFailureReschedulesWithBackoff(t *testing.T) {
	t.Parallel()

	const id = "ISS-BADKIND"
	const frozenKind = "unknown-agent"
	continuation := map[string]any{"review": "thread-1"}

	state := frozenRetryState(id, RetryEntry{
		Attempt:             2,
		AgentKind:           frozenKind,
		RuleName:            "some-rule",
		TemplateID:          "/prompts/some.md",
		SessionID:           "sess-keep",
		LastSSHHost:         "host-a",
		ContinuationContext: continuation,
	})
	store := &mockRetryStore{}
	tracker := &mockRetryTracker{fetchedIssue: candidateIssue(id, id, "To Do")}
	params := defaultRetryParams(t, store, tracker)
	params.AgentAdapterByKind = func(kind string) (domain.AgentAdapter, error) {
		if kind != frozenKind {
			t.Errorf("AgentAdapterByKind(kind) = %q, want %q", kind, frozenKind)
		}
		return nil, errors.New("adapter not registered")
	}

	HandleRetryTimer(state, id, params)
	defer stopRetryTimer(state, id)

	if _, claimed := state.Claimed[id]; !claimed {
		t.Error("Claimed[id] released after adapter lookup failure, want the claim kept")
	}
	if _, running := state.Running[id]; running {
		t.Error("Running[id] present after adapter lookup failure, want not dispatched")
	}
	entry, ok := state.RetryAttempts[id]
	if !ok {
		t.Fatal("RetryAttempts[id] missing after adapter lookup failure, want a rescheduled retry")
	}
	if entry.Attempt != 3 {
		t.Errorf("rescheduled RetryEntry.Attempt = %d, want 3", entry.Attempt)
	}
	if want := computeBackoffDelay(3, params.MaxRetryBackoffMS); entry.scheduledDelayMS != want {
		t.Errorf("rescheduled delay = %d ms, want the backoff of attempt 3, %d ms", entry.scheduledDelayMS, want)
	}
	if entry.AgentKind != frozenKind || entry.RuleName != "some-rule" || entry.TemplateID != "/prompts/some.md" ||
		entry.SessionID != "sess-keep" || entry.LastSSHHost != "host-a" || entry.ContinuationContext["review"] != "thread-1" {
		t.Errorf("rescheduled RetryEntry = %+v, want the frozen selection, session, host and continuation carried over", entry)
	}
	if len(store.savedEntries) != 1 || store.savedEntries[0].Attempt != 3 {
		t.Errorf("SaveRetryEntry calls = %+v, want one row at attempt 3", store.savedEntries)
	}
	if len(store.deletedIssueID) != 0 {
		t.Errorf("DeleteRetryEntry calls = %v, want none", store.deletedIssueID)
	}
}

func TestHandleRetryTimer_AdapterLookupFailureReleasesTheHost(t *testing.T) {
	t.Parallel()

	const id = "ISS-HOST"
	state := frozenRetryState(id, RetryEntry{Attempt: 1, AgentKind: "unknown-agent"})
	params := defaultRetryParams(t, &mockRetryStore{}, &mockRetryTracker{fetchedIssue: candidateIssue(id, id, "To Do")})
	params.HostPool = NewHostPool([]string{"host-a"}, 1)
	params.AgentAdapterByKind = func(string) (domain.AgentAdapter, error) { return nil, errors.New("adapter not registered") }

	HandleRetryTimer(state, id, params)
	defer stopRetryTimer(state, id)

	if used := params.HostPool.Snapshot()["host-a"]; used != 0 {
		t.Errorf("HostPool usage of host-a = %d after adapter lookup failure, want the host released", used)
	}
	if _, claimed := state.Claimed[id]; !claimed {
		t.Error("Claimed[id] released after adapter lookup failure, want the claim kept")
	}
}

func TestHandleRetryTimer_ReactionRetryKeepsItsClaimWhenTheAdapterIsUnavailable(t *testing.T) {
	t.Parallel()

	const id = "ISS-REACTION"
	state := frozenRetryState(id, RetryEntry{Attempt: 1, AgentKind: "unknown-agent", ReactionKind: ReactionKindCI, SessionID: "sess-keep"})
	params := defaultRetryParams(t, &mockRetryStore{}, &mockRetryTracker{fetchedIssue: candidateIssue(id, id, "Ready For Review")})
	params.HandoffState = "Ready For Review"
	params.AgentAdapterByKind = func(string) (domain.AgentAdapter, error) { return nil, errors.New("adapter not registered") }

	HandleRetryTimer(state, id, params)
	defer stopRetryTimer(state, id)

	entry, ok := state.RetryAttempts[id]
	if !ok {
		t.Fatal("RetryAttempts[id] missing, want the reaction retry rescheduled instead of dropped")
	}
	if entry.ReactionKind != ReactionKindCI || entry.SessionID != "sess-keep" || entry.Attempt != 2 {
		t.Errorf("rescheduled RetryEntry = %+v, want reaction %q, session %q, attempt 2", entry, ReactionKindCI, "sess-keep")
	}
	if _, claimed := state.Claimed[id]; !claimed {
		t.Error("Claimed[id] released, want the claim kept")
	}
}

func TestHandleRetryTimer_LaterFireDispatchesOnceTheAdapterExists(t *testing.T) {
	t.Parallel()

	const id = "ISS-LATER"
	state := frozenRetryState(id, RetryEntry{Attempt: 1, AgentKind: "late-agent", TemplateID: "/prompts/late.md", SessionID: "sess-keep"})
	tracker := &mockRetryTracker{fetchedIssue: candidateIssue(id, id, "To Do")}
	var dispatched []dispatchedWorker
	params := capturingRetryParams(t, &mockRetryStore{}, tracker, &dispatched)
	available := false
	params.AgentAdapterByKind = func(string) (domain.AgentAdapter, error) {
		if !available {
			return nil, errors.New("adapter not registered")
		}
		return &mockAgentAdapter{}, nil
	}

	HandleRetryTimer(state, id, params)
	entry := state.RetryAttempts[id]
	if entry == nil {
		t.Fatal("RetryAttempts[id] missing after the failed lookup")
	}
	stopRetryTimer(state, id)
	entry.scheduledAt = time.Time{}
	available = true
	HandleRetryTimer(state, id, params)

	if _, running := state.Running[id]; !running {
		t.Fatal("Running[id] missing after the later fire, want the retry dispatched")
	}
	if _, pending := state.RetryAttempts[id]; pending {
		t.Error("RetryAttempts[id] still present after the dispatch")
	}
	want := dispatchedWorker{resumeSessionID: "sess-keep", agentKind: "late-agent", templateID: "/prompts/late.md"}
	if len(dispatched) != 1 || dispatched[0] != want {
		t.Errorf("dispatched = %+v, want one worker %+v", dispatched, want)
	}
}

func TestHandleRetryTimer_ResolveSelection(t *testing.T) {
	t.Parallel()

	frozenEntry := RetryEntry{Attempt: 1, AgentKind: "kind-a", TemplateID: "/prompts/a.md", RuleName: "rule-a", SessionID: "sess-1"}
	frozen := DispatchResolution{AgentKind: "kind-a", TemplateID: "/prompts/a.md", RuleName: "rule-a"}

	tests := []struct {
		name         string
		entry        RetryEntry
		resolve      func(t *testing.T, gotFrozen DispatchResolution, issue domain.Issue) DispatchResolution
		wantFrozen   DispatchResolution
		want         dispatchedWorker
		wantLogged   bool
		wantSelected DispatchResolution
	}{
		{
			name:         "nil keeps the frozen selection",
			entry:        frozenEntry,
			want:         dispatchedWorker{resumeSessionID: "sess-1", agentKind: "kind-a", templateID: "/prompts/a.md"},
			wantSelected: frozen,
		},
		{
			name:  "unchanged selection logs nothing",
			entry: frozenEntry,
			resolve: func(_ *testing.T, f DispatchResolution, _ domain.Issue) DispatchResolution {
				return f
			},
			wantFrozen:   frozen,
			want:         dispatchedWorker{resumeSessionID: "sess-1", agentKind: "kind-a", templateID: "/prompts/a.md"},
			wantSelected: frozen,
		},
		{
			name:  "kind change clears the resume identifier",
			entry: frozenEntry,
			resolve: func(_ *testing.T, f DispatchResolution, _ domain.Issue) DispatchResolution {
				return DispatchResolution{AgentKind: "kind-b", TemplateID: f.TemplateID, RuleName: f.RuleName}
			},
			wantFrozen:   frozen,
			want:         dispatchedWorker{resumeSessionID: "", agentKind: "kind-b", templateID: "/prompts/a.md"},
			wantLogged:   true,
			wantSelected: DispatchResolution{AgentKind: "kind-b", TemplateID: "/prompts/a.md", RuleName: "rule-a"},
		},
		{
			name:  "template change clears the resume identifier",
			entry: frozenEntry,
			resolve: func(_ *testing.T, f DispatchResolution, _ domain.Issue) DispatchResolution {
				return DispatchResolution{AgentKind: f.AgentKind, TemplateID: "/prompts/b.md", RuleName: f.RuleName}
			},
			wantFrozen:   frozen,
			want:         dispatchedWorker{resumeSessionID: "", agentKind: "kind-a", templateID: "/prompts/b.md"},
			wantLogged:   true,
			wantSelected: DispatchResolution{AgentKind: "kind-a", TemplateID: "/prompts/b.md", RuleName: "rule-a"},
		},
		{
			name:  "rule name change keeps the resume identifier",
			entry: frozenEntry,
			resolve: func(_ *testing.T, f DispatchResolution, _ domain.Issue) DispatchResolution {
				return DispatchResolution{AgentKind: f.AgentKind, TemplateID: f.TemplateID, RuleName: "rule-b"}
			},
			wantFrozen:   frozen,
			want:         dispatchedWorker{resumeSessionID: "sess-1", agentKind: "kind-a", templateID: "/prompts/a.md"},
			wantLogged:   true,
			wantSelected: DispatchResolution{AgentKind: "kind-a", TemplateID: "/prompts/a.md", RuleName: "rule-b"},
		},
		{
			name:  "legacy row without a kind is resolved from the default kind",
			entry: RetryEntry{Attempt: 1, TemplateID: "/prompts/a.md", RuleName: "rule-a", SessionID: "sess-1"},
			resolve: func(_ *testing.T, f DispatchResolution, _ domain.Issue) DispatchResolution {
				return f
			},
			wantFrozen:   DispatchResolution{AgentKind: "default-kind", TemplateID: "/prompts/a.md", RuleName: "rule-a"},
			want:         dispatchedWorker{resumeSessionID: "sess-1", agentKind: "default-kind", templateID: "/prompts/a.md"},
			wantSelected: DispatchResolution{AgentKind: "default-kind", TemplateID: "/prompts/a.md", RuleName: "rule-a"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			const id = "ISS-SELECT"
			state := frozenRetryState(id, tt.entry)
			tracker := &mockRetryTracker{fetchedIssue: candidateIssue(id, id, "To Do")}
			var dispatched []dispatchedWorker
			var logs lockedBuf
			params := capturingRetryParams(t, &mockRetryStore{}, tracker, &dispatched)
			params.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			params.DefaultAgentKind = "default-kind"
			var adapterKinds []string
			params.AgentAdapterByKind = func(kind string) (domain.AgentAdapter, error) {
				adapterKinds = append(adapterKinds, kind)
				return &mockAgentAdapter{}, nil
			}
			if tt.resolve != nil {
				params.ResolveSelection = func(gotFrozen DispatchResolution, issue domain.Issue) DispatchResolution {
					if gotFrozen != tt.wantFrozen {
						t.Errorf("ResolveSelection frozen = %+v, want %+v", gotFrozen, tt.wantFrozen)
					}
					if issue.ID != id {
						t.Errorf("ResolveSelection issue.ID = %q, want the fetched issue %q", issue.ID, id)
					}
					return tt.resolve(t, gotFrozen, issue)
				}
			}

			HandleRetryTimer(state, id, params)

			if len(dispatched) != 1 || dispatched[0] != tt.want {
				t.Fatalf("dispatched = %+v, want one worker %+v", dispatched, tt.want)
			}
			if len(adapterKinds) != 1 || adapterKinds[0] != tt.want.agentKind {
				t.Errorf("AgentAdapterByKind kinds = %v, want [%q]", adapterKinds, tt.want.agentKind)
			}
			running := state.Running[id]
			if running == nil {
				t.Fatal("Running[id] missing after dispatch")
			}
			if running.AgentKind != tt.wantSelected.AgentKind || running.TemplateID != tt.wantSelected.TemplateID || running.RuleName != tt.wantSelected.RuleName {
				t.Errorf("RunningEntry selection = {%q, %q, %q}, want {%q, %q, %q}", running.AgentKind, running.TemplateID, running.RuleName,
					tt.wantSelected.AgentKind, tt.wantSelected.TemplateID, tt.wantSelected.RuleName)
			}
			records := logRecords(t, &logs, selectionChangedMessage)
			if !tt.wantLogged {
				if len(records) != 0 {
					t.Errorf("selection records = %v, want none", records)
				}
				return
			}
			if len(records) != 1 {
				t.Fatalf("selection records = %v, want exactly one", records)
			}
			wantAttrs := map[string]string{
				"agent_kind":           tt.wantFrozen.AgentKind,
				"template_id":          tt.wantFrozen.TemplateID,
				"rule_name":            tt.wantFrozen.RuleName,
				"dispatch_agent_kind":  tt.wantSelected.AgentKind,
				"dispatch_template_id": tt.wantSelected.TemplateID,
				"dispatch_rule_name":   tt.wantSelected.RuleName,
			}
			if records[0]["level"] != "INFO" {
				t.Errorf("selection record level = %v, want INFO", records[0]["level"])
			}
			for key, want := range wantAttrs {
				if records[0][key] != want {
					t.Errorf("selection record %q = %v, want %q", key, records[0][key], want)
				}
			}
		})
	}
}

func TestHandleRetryTimer_PausedDwellBound(t *testing.T) {
	t.Parallel()

	t.Run("non-handoff arm: first fire re-occupies slot with incremented attempt and non-zero pausedSinceMS", func(t *testing.T) {
		t.Parallel()

		const id = "DWELL-UNRELATED-1"
		state := NewState(5000, 4, 0, nil, AgentTotals{})
		state.Claimed[id] = struct{}{}
		state.RetryAttempts[id] = &RetryEntry{
			IssueID:      id,
			Identifier:   id,
			Attempt:      1,
			ReactionKind: ReactionKindCI,
		}

		store := &mockRetryStore{}
		tracker := &mockRetryTracker{
			fetchedIssue: candidateIssue(id, id, "QA Review"),
		}
		params := defaultRetryParams(t, store, tracker)
		params.HandoffState = "Ready For Review"

		before := time.Now().UnixMilli()
		HandleRetryTimer(state, id, params)
		after := time.Now().UnixMilli()

		entry, ok := state.RetryAttempts[id]
		if !ok {
			t.Fatal("RetryAttempts missing after non-handoff paused reschedule")
		}
		if entry.Attempt != 2 {
			t.Errorf("RetryAttempts[%s].Attempt = %d, want 2", id, entry.Attempt)
		}
		if entry.pausedSinceMS < before || entry.pausedSinceMS > after {
			t.Errorf("pausedSinceMS = %d, want between %d and %d", entry.pausedSinceMS, before, after)
		}
		if entry.TimerHandle != nil {
			entry.TimerHandle.Stop()
		}
	})

	t.Run("non-handoff arm: second fire past max dwell drops the entry", func(t *testing.T) {
		t.Parallel()

		const id = "DWELL-UNRELATED-2"
		state := NewState(5000, 4, 0, nil, AgentTotals{})
		state.Claimed[id] = struct{}{}
		staleSince := time.Now().Add(-(pausedRetryMaxDwell + time.Minute)).UnixMilli()
		state.RetryAttempts[id] = &RetryEntry{
			IssueID:       id,
			Identifier:    id,
			Attempt:       2,
			ReactionKind:  ReactionKindCI,
			pausedSinceMS: staleSince,
		}

		store := &mockRetryStore{}
		tracker := &mockRetryTracker{
			fetchedIssue: candidateIssue(id, id, "QA Review"),
		}
		var buf bytes.Buffer
		log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		params := defaultRetryParams(t, store, tracker)
		params.HandoffState = "Ready For Review"
		params.Logger = log

		HandleRetryTimer(state, id, params)

		if _, ok := state.RetryAttempts[id]; ok {
			t.Error("RetryAttempts entry present after dwell exceeded, want dropped")
		}
		if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
			t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
		}
		if _, claimed := state.Claimed[id]; claimed {
			t.Error("Claimed still present after dwell exceeded, want released")
		}

		output := buf.String()
		if !strings.Contains(output, "paused reaction retry exceeded max dwell, dropping") {
			t.Errorf("log output = %q, want message %q", output, "paused reaction retry exceeded max dwell, dropping")
		}
		if !strings.Contains(output, "kind=ci") {
			t.Errorf("log output = %q, want kind=ci", output)
		}
		if !strings.Contains(output, `issue_state="QA Review"`) {
			t.Errorf("log output = %q, want issue_state=\"QA Review\"", output)
		}
		if !strings.Contains(output, "attempt=2") {
			t.Errorf("log output = %q, want attempt=2", output)
		}
		if !strings.Contains(output, "dwell_ms=") {
			t.Errorf("log output = %q, want a dwell_ms attribute", output)
		}
		if !strings.Contains(output, "max_dwell_ms=") {
			t.Errorf("log output = %q, want a max_dwell_ms attribute", output)
		}
	})

	t.Run("blocked-issue arm: first fire re-occupies slot with incremented attempt and non-zero pausedSinceMS", func(t *testing.T) {
		t.Parallel()

		const id = "DWELL-BLOCKED-1"
		state := NewState(5000, 4, 0, nil, AgentTotals{})
		state.Claimed[id] = struct{}{}
		state.RetryAttempts[id] = &RetryEntry{
			IssueID:      id,
			Identifier:   id,
			Attempt:      1,
			ReactionKind: ReactionKindCI,
		}

		issue := candidateIssue(id, id, "To Do")
		issue.BlockedBy = []domain.BlockerRef{
			{ID: "BLOCK-1", Identifier: "BLOCK-1", State: "In Progress"},
		}
		store := &mockRetryStore{}
		tracker := &mockRetryTracker{fetchedIssue: issue}
		params := defaultRetryParams(t, store, tracker)

		before := time.Now().UnixMilli()
		HandleRetryTimer(state, id, params)
		after := time.Now().UnixMilli()

		entry, ok := state.RetryAttempts[id]
		if !ok {
			t.Fatal("RetryAttempts missing after blocked-issue paused reschedule")
		}
		if entry.Attempt != 2 {
			t.Errorf("RetryAttempts[%s].Attempt = %d, want 2", id, entry.Attempt)
		}
		if entry.pausedSinceMS < before || entry.pausedSinceMS > after {
			t.Errorf("pausedSinceMS = %d, want between %d and %d", entry.pausedSinceMS, before, after)
		}
		if entry.TimerHandle != nil {
			entry.TimerHandle.Stop()
		}
	})

	t.Run("blocked-issue arm: second fire past max dwell drops the entry", func(t *testing.T) {
		t.Parallel()

		const id = "DWELL-BLOCKED-2"
		state := NewState(5000, 4, 0, nil, AgentTotals{})
		state.Claimed[id] = struct{}{}
		staleSince := time.Now().Add(-(pausedRetryMaxDwell + time.Minute)).UnixMilli()
		state.RetryAttempts[id] = &RetryEntry{
			IssueID:       id,
			Identifier:    id,
			Attempt:       3,
			ReactionKind:  ReactionKindReview,
			pausedSinceMS: staleSince,
		}

		issue := candidateIssue(id, id, "To Do")
		issue.BlockedBy = []domain.BlockerRef{
			{ID: "BLOCK-1", Identifier: "BLOCK-1", State: "In Progress"},
		}
		store := &mockRetryStore{}
		tracker := &mockRetryTracker{fetchedIssue: issue}
		var buf bytes.Buffer
		log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		params := defaultRetryParams(t, store, tracker)
		params.Logger = log

		HandleRetryTimer(state, id, params)

		if _, ok := state.RetryAttempts[id]; ok {
			t.Error("RetryAttempts entry present after dwell exceeded, want dropped")
		}
		if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != id {
			t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, id)
		}
		if _, claimed := state.Claimed[id]; claimed {
			t.Error("Claimed still present after dwell exceeded, want released")
		}

		output := buf.String()
		if !strings.Contains(output, "paused reaction retry exceeded max dwell, dropping") {
			t.Errorf("log output = %q, want message %q", output, "paused reaction retry exceeded max dwell, dropping")
		}
		if !strings.Contains(output, "kind=review") {
			t.Errorf("log output = %q, want kind=review", output)
		}
		if !strings.Contains(output, "attempt=3") {
			t.Errorf("log output = %q, want attempt=3", output)
		}
	})

	t.Run("pausedSinceMS resets to zero after a paused fire followed by a no-orchestrator-slots fire", func(t *testing.T) {
		t.Parallel()

		const id = "DWELL-RESET"
		state := NewState(5000, 1, 0, nil, AgentTotals{})
		state.Claimed[id] = struct{}{}
		state.RetryAttempts[id] = &RetryEntry{
			IssueID:      id,
			Identifier:   id,
			Attempt:      1,
			ReactionKind: ReactionKindCI,
		}

		store := &mockRetryStore{}
		tracker := &mockRetryTracker{
			fetchedIssue: candidateIssue(id, id, "QA Review"),
		}
		params := defaultRetryParams(t, store, tracker)
		params.HandoffState = "Ready For Review"

		HandleRetryTimer(state, id, params)

		firstEntry, ok := state.RetryAttempts[id]
		if !ok {
			t.Fatal("RetryAttempts missing after first paused fire")
		}
		if firstEntry.pausedSinceMS == 0 {
			t.Fatal("pausedSinceMS not set after first paused fire")
		}
		if firstEntry.TimerHandle != nil {
			firstEntry.TimerHandle.Stop()
		}
		// A real timer fire only reaches HandleRetryTimer after its full
		// delay elapses; clearing the monotonic staleness fields models
		// that without the test sleeping out the backoff delay.
		firstEntry.scheduledAt = time.Time{}
		firstEntry.scheduledDelayMS = 0

		tracker.fetchedIssue = candidateIssue(id, id, "To Do")
		state.Running["OTHER-1"] = &RunningEntry{
			Identifier: "OTHER-1",
			Issue:      candidateIssue("OTHER-1", "OTHER-1", "To Do"),
		}

		HandleRetryTimer(state, id, params)

		secondEntry, ok := state.RetryAttempts[id]
		if !ok {
			t.Fatal("RetryAttempts missing after no-orchestrator-slots fire")
		}
		if secondEntry.pausedSinceMS != 0 {
			t.Errorf("pausedSinceMS = %d, want 0 after a non-paused reschedule arm", secondEntry.pausedSinceMS)
		}
		if secondEntry.TimerHandle != nil {
			secondEntry.TimerHandle.Stop()
		}
	})
}

func TestHandleRetryTimerParkGate(t *testing.T) {
	t.Parallel()

	t.Run("already parked issue is refused under every evidence policy", func(t *testing.T) {
		t.Parallel()

		policies := []config.HandoffEvidencePolicy{"", config.HandoffEvidenceOff}
		for _, policy := range policies {
			t.Run(string(policy)+"_policy", func(t *testing.T) {
				t.Parallel()

				const issueID = "PARK-REFUSE"
				store := &mockRetryStore{}
				tracker := &mockRetryTracker{}
				state := retryState(t, issueID, "PROJ-PARK", 1)
				state.Parked[issueID] = &ParkedEntry{Identifier: "PROJ-PARK", Reason: parkReasonAgentBlocked}
				params := defaultRetryParams(t, store, tracker)
				params.HandoffEvidencePolicy = policy

				HandleRetryTimer(state, issueID, params)

				if _, ok := state.Claimed[issueID]; ok {
					t.Error("claim remains after the retry timer fired for a parked issue")
				}
				if len(store.deletedIssueID) != 1 || store.deletedIssueID[0] != issueID {
					t.Errorf("DeleteRetryEntry calls = %v, want [%s]", store.deletedIssueID, issueID)
				}
				// The discriminating assertion: a conjoined reaction-and-policy
				// test would skip the park refusal entirely under the off
				// policy and fall through to a tracker fetch instead.
				if tracker.fetchCount != 0 {
					t.Errorf("FetchIssueByID calls = %d, want 0 for an already-parked issue", tracker.fetchCount)
				}
				if len(store.absenceCountedIssueIDs) != 0 {
					t.Errorf("absence query ran for %v, want none for an already-parked issue", store.absenceCountedIssueIDs)
				}
			})
		}
	})

	t.Run("newly exhausted issue parks under a policy other than off", func(t *testing.T) {
		t.Parallel()

		const issueID = "PARK-NEWLY"
		store := &mockRetryStore{absenceCounts: map[string]int{issueID: 3}}
		tracker := &mockRetryTracker{}
		state := retryState(t, issueID, "PROJ-NEWLY", 1)
		params := defaultRetryParams(t, store, tracker)
		params.MaxSessions = 0

		HandleRetryTimer(state, issueID, params)
		state.TrackerOpsWg.Wait()

		if tracker.fetchCount != 0 {
			t.Errorf("FetchIssueByID calls = %d, want 0: parking short-circuits before the fetch", tracker.fetchCount)
		}
		entry := state.Parked[issueID]
		if entry == nil || entry.Reason != parkReasonHandoffAbsence {
			t.Errorf("Parked[%s] = %+v, want reason %q", issueID, entry, parkReasonHandoffAbsence)
		}
	})

	t.Run("known reaction kind dispatches regardless of park state or policy", func(t *testing.T) {
		t.Parallel()

		policies := []config.HandoffEvidencePolicy{"", config.HandoffEvidenceOff}
		for _, policy := range policies {
			t.Run(string(policy)+"_policy", func(t *testing.T) {
				t.Parallel()

				const issueID = "PARK-REACTION"
				store := &mockRetryStore{absenceCounts: map[string]int{issueID: 99}}
				tracker := &mockRetryTracker{fetchedIssue: candidateIssue(issueID, "PROJ-REACTION", "In Progress")}
				state := retryState(t, issueID, "PROJ-REACTION", 1)
				state.RetryAttempts[issueID].ReactionKind = ReactionKindReview
				state.Parked[issueID] = &ParkedEntry{Identifier: "PROJ-REACTION", Reason: parkReasonAgentBlocked}
				params := defaultRetryParams(t, store, tracker)
				params.HandoffEvidencePolicy = policy

				HandleRetryTimer(state, issueID, params)
				state.TrackerOpsWg.Wait()

				if tracker.fetchCount != 1 {
					t.Errorf("FetchIssueByID calls = %d, want 1: a known reaction kind is exempt from the park gate", tracker.fetchCount)
				}
			})
		}
	})
}

func TestHandleRetryTimer_BudgetHoldNotice(t *testing.T) {
	t.Parallel()

	t.Run("a session-gate block posts exactly one comment naming the ceiling and the setting", func(t *testing.T) {
		t.Parallel()

		const id = "ISS-NOTICE"
		store := &mockRetryStore{runHistoryCount: 3}
		tracker := &mockRetryTracker{}
		state := retryState(t, id, "PROJ-NOTICE", 1)

		params := defaultRetryParams(t, store, tracker)
		params.MaxSessions = 3

		HandleRetryTimer(state, id, params)
		state.TrackerOpsWg.Wait()

		entry, ok := state.BudgetExhausted[id]
		if !ok {
			t.Fatal("BudgetExhausted[ISS-NOTICE] missing, want present after the block")
		}
		want := "Sortie stopped dispatching this issue.\n" +
			"Recorded: " + entry.ExhaustedAt.Format(time.RFC3339) + "\n" +
			"Ceiling: session budget (agent.max_sessions)\n" +
			"Sessions: 3 of 3\n" +
			"Raising agent.max_sessions raises this ceiling."

		if len(tracker.commentCalls) != 1 {
			t.Fatalf("commentCalls = %+v, want exactly one comment", tracker.commentCalls)
		}
		if tracker.commentCalls[0].IssueID != id {
			t.Errorf("commentCalls[0].IssueID = %q, want %q", tracker.commentCalls[0].IssueID, id)
		}
		if tracker.commentCalls[0].Text != want {
			t.Errorf("commentCalls[0].Text =\n%q\nwant\n%q", tracker.commentCalls[0].Text, want)
		}
		if len(store.budgetHoldNotices) != 1 || store.budgetHoldNotices[0].IssueID != id {
			t.Errorf("store.budgetHoldNotices = %+v, want exactly one row for %q", store.budgetHoldNotices, id)
		}
	})

	t.Run("the retry lane spends the last slot of the pacing window it shares with the rebuild", func(t *testing.T) {
		t.Parallel()

		const id = "ISS-WINDOW"
		store := &mockRetryStore{runHistoryCount: 3}
		tracker := &mockRetryTracker{}
		state := retryState(t, id, "PROJ-WINDOW", 1)
		state.BudgetHoldNoticeWindowStart = time.Now().UTC()
		state.BudgetHoldNoticesInWindow = maxBudgetHoldNoticesPerWindow - 1

		params := defaultRetryParams(t, store, tracker)
		params.MaxSessions = 3

		HandleRetryTimer(state, id, params)
		state.TrackerOpsWg.Wait()

		if len(tracker.commentCalls) != 1 {
			t.Fatalf("commentCalls = %+v, want exactly one comment (the window's last slot)", tracker.commentCalls)
		}
		if state.BudgetHoldNoticesInWindow != maxBudgetHoldNoticesPerWindow {
			t.Errorf("BudgetHoldNoticesInWindow = %d, want %d (the retry lane spent the shared window's last slot)",
				state.BudgetHoldNoticesInWindow, maxBudgetHoldNoticesPerWindow)
		}
	})

	t.Run("the retry lane is refused when the shared window is already spent", func(t *testing.T) {
		t.Parallel()

		const id = "ISS-SPENT"
		store := &mockRetryStore{runHistoryCount: 3}
		tracker := &mockRetryTracker{}
		state := retryState(t, id, "PROJ-SPENT", 1)
		state.BudgetHoldNoticeWindowStart = time.Now().UTC()
		state.BudgetHoldNoticesInWindow = maxBudgetHoldNoticesPerWindow

		params := defaultRetryParams(t, store, tracker)
		params.MaxSessions = 3

		HandleRetryTimer(state, id, params)
		state.TrackerOpsWg.Wait()

		if len(tracker.commentCalls) != 0 {
			t.Errorf("commentCalls = %+v, want none (the shared window is already spent)", tracker.commentCalls)
		}
		if _, ok := state.BudgetExhausted[id]; !ok {
			t.Error("BudgetExhausted missing, want present even though the notice was withheld by the window")
		}
	})

	t.Run("a second retry-timer fire for the same issue and reason posts nothing", func(t *testing.T) {
		t.Parallel()

		const id = "ISS-REPEAT"
		store := &mockRetryStore{runHistoryCount: 3}
		tracker := &mockRetryTracker{}
		state := retryState(t, id, "PROJ-REPEAT", 1)

		params := defaultRetryParams(t, store, tracker)
		params.MaxSessions = 3

		HandleRetryTimer(state, id, params)
		state.TrackerOpsWg.Wait()

		if len(tracker.commentCalls) != 1 {
			t.Fatalf("commentCalls after the first fire = %+v, want exactly one", tracker.commentCalls)
		}

		state.RetryAttempts[id] = &RetryEntry{IssueID: id, Identifier: "PROJ-REPEAT", Attempt: 2}
		state.Claimed[id] = struct{}{}

		HandleRetryTimer(state, id, params)
		state.TrackerOpsWg.Wait()

		if len(tracker.commentCalls) != 1 {
			t.Errorf("commentCalls after the second fire = %+v, want still exactly one (same reason already noticed)", tracker.commentCalls)
		}
	})
}

func jsonLogger(buf *lockedBuf) *slog.Logger {
	return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
}

func requireOneRecord(t *testing.T, buf *lockedBuf, message string, want map[string]any) {
	t.Helper()
	records := logRecords(t, buf, message)
	if len(records) != 1 {
		t.Fatalf("log records %q = %v, want exactly one", message, records)
	}
	for key, value := range want {
		if records[0][key] != value {
			t.Errorf("log record %q field %q = %v, want %v", message, key, records[0][key], value)
		}
	}
}

func TestHandleRetryTimer_RefusedSettingsRescheduleAndKeepTheClaim(t *testing.T) {
	t.Parallel()

	const id = "ISS-REFUSED"
	state := frozenRetryState(id, RetryEntry{
		Attempt: 2, AgentKind: "kind-a", RuleName: "cheap", RuleSettingsApplied: true,
		SessionID: "sess-keep", LastSSHHost: "host-a", ContinuationContext: map[string]any{"review": "thread-1"},
	})
	logs := &lockedBuf{}
	var dispatched []dispatchedWorker
	params := capturingRetryParams(t, &mockRetryStore{}, &mockRetryTracker{fetchedIssue: candidateIssue(id, id, "To Do")}, &dispatched)
	params.Logger = jsonLogger(logs)
	params.HostPool = NewHostPool([]string{"host-a"}, 1)
	params.ResolveAttemptSettings = func(DispatchResolution) AttemptSettings {
		return AttemptSettings{Refusals: []PreflightError{{Check: "kind-a.permission_mode.interactive", Message: "permission mode asks"}}}
	}

	HandleRetryTimer(state, id, params)
	defer stopRetryTimer(state, id)

	if _, claimed := state.Claimed[id]; len(dispatched) != 0 || state.Running[id] != nil || !claimed {
		t.Errorf("MakeWorkerFn calls, Running[id], claimed = %+v, %v, %v, want no session and the claim kept", dispatched, state.Running[id], claimed)
	}
	if used := params.HostPool.Snapshot()["host-a"]; used != 0 {
		t.Errorf("HostPool usage of host-a = %d, want the host released", used)
	}
	entry, ok := state.RetryAttempts[id]
	if !ok {
		t.Fatal("RetryAttempts[id] missing, want a rescheduled retry")
	}
	if entry.Attempt != 3 || entry.Error != "retry agent settings refused" || entry.scheduledDelayMS != computeBackoffDelay(3, params.MaxRetryBackoffMS) {
		t.Errorf("rescheduled RetryEntry attempt, error, delay = %d, %q, %d ms, want 3, %q, the backoff of attempt 3", entry.Attempt, entry.Error, entry.scheduledDelayMS, "retry agent settings refused")
	}
	if entry.SessionID != "sess-keep" || entry.ContinuationContext["review"] != "thread-1" || !entry.RuleSettingsApplied || entry.RuleName != "cheap" {
		t.Errorf("rescheduled RetryEntry = %+v, want session, continuation, rule and the settings flag carried over", entry)
	}
	requireOneRecord(t, logs, "retry agent settings refused", map[string]any{
		"level": "ERROR", "rule_name": "cheap", "agent_kind": "kind-a", "check": "kind-a.permission_mode.interactive",
		"diagnostic": "permission mode asks", "attempt": float64(3),
	})
}

func TestHandleRetryTimer_RecordsTheResolvedSettingsAndLogsAVanishedRuleBlockOnce(t *testing.T) {
	t.Parallel()

	const message = "rule settings no longer present, attempt runs on the kind's top-level settings"
	applied := RetryEntry{Attempt: 1, AgentKind: "kind-a", RuleName: "cheap", RuleSettingsApplied: true}
	unapplied := RetryEntry{Attempt: 1, AgentKind: "kind-a", RuleName: "cheap"}
	bare := AttemptSettings{Settings: config.AgentSettings{Kind: "kind-a"}}
	inForce := AttemptSettings{
		Settings:         config.AgentSettings{Kind: "kind-a", RuleName: "cheap", Model: "model-a", Effort: "low"},
		UsageArrival:     registry.UsageArrivalTurnEnd,
		UsageAttribution: registry.UsageAttributionSessionTotal,
	}
	tests := []struct {
		name       string
		entry      RetryEntry
		resolved   AttemptSettings
		selection  *DispatchResolution
		wantRecord bool
	}{
		{name: "block applied before and gone now", entry: applied, resolved: bare, wantRecord: true},
		{name: "block never applied", entry: unapplied, resolved: bare},
		{name: "block still applies", entry: applied, resolved: inForce},
		{name: "claim moved to another rule", entry: applied, resolved: bare, selection: &DispatchResolution{AgentKind: "kind-a", RuleName: "other"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			const id = "ISS-RECORD"
			state := frozenRetryState(id, tt.entry)
			logs := &lockedBuf{}
			params := defaultRetryParams(t, &mockRetryStore{}, &mockRetryTracker{fetchedIssue: candidateIssue(id, id, "To Do")})
			params.Logger = jsonLogger(logs)
			params.ResolveAttemptSettings = func(DispatchResolution) AttemptSettings { return tt.resolved }
			if tt.selection != nil {
				params.ResolveSelection = func(DispatchResolution, domain.Issue) DispatchResolution { return *tt.selection }
			}

			HandleRetryTimer(state, id, params)

			settings, rule := tt.resolved.Settings, tt.entry.RuleName
			if tt.selection != nil {
				rule = tt.selection.RuleName
			}
			entry := state.Running[id]
			if entry == nil {
				t.Fatal("Running[id] missing after dispatch")
			}
			if entry.ConfiguredModel != settings.Model || entry.ConfiguredEffort != settings.Effort || entry.RuleSettingsApplied != (settings.RuleName != "") ||
				entry.UsageArrival != tt.resolved.UsageArrival || entry.UsageAttribution != tt.resolved.UsageAttribution {
				t.Errorf("running entry = %+v, want the resolved model, effort, rule flag and usage pair of %+v", entry, tt.resolved)
			}
			requireOneRecord(t, logs, "retried issue dispatched", map[string]any{"agent_kind": "kind-a", "rule_name": rule, "model": settings.Model, "effort": settings.Effort})
			if vanished := logRecords(t, logs, message); len(vanished) != map[bool]int{true: 1}[tt.wantRecord] || (tt.wantRecord && (vanished[0]["level"] != "INFO" || vanished[0]["rule_name"] != "cheap" || vanished[0]["agent_kind"] != "kind-a")) {
				t.Errorf("vanished-block records = %v, want %d, an INFO with rule_name and agent_kind", vanished, map[bool]int{true: 1}[tt.wantRecord])
			}
		})
	}
}

func (m *mockRetryStore) AddReactionHandedOffComments(_ context.Context, _, _ string, _ []string) error {
	return nil
}

func (m *mockRetryStore) ListReactionHandedOffComments(_ context.Context, _, _ string) ([]string, error) {
	return nil, nil
}

func TestHandleRetryTimer_ReactionRetryRecordsNoHandedOffComments(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		issueState  string
		wantRunning bool
	}{
		{"a dispatched retry", "In Progress", true},
		{"a retry that releases the claim for a terminal issue", "Done", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			const id = "ISS-RETRY-REC"
			state := frozenRetryState(id, RetryEntry{
				Attempt:      1,
				ReactionKind: ReactionKindReview,
				ContinuationContext: map[string]any{
					reviewCommentsKey: buildReviewTemplateMap([]domain.ReviewComment{summaryComment("a"), inlineComment("b")}),
				},
			})
			store := newFingerprintModelStore()
			tracker := &mockRetryTracker{fetchedIssue: candidateIssue(id, id, tt.issueState)}
			params := defaultRetryParams(t, &mockRetryStore{}, tracker)
			params.Store = store

			HandleRetryTimer(state, id, params)
			t.Cleanup(state.WorkerWg.Wait)

			if _, running := state.Running[id]; running != tt.wantRunning {
				t.Errorf("Running[%s] present = %v, want %v", id, running, tt.wantRunning)
			}
			assertStoredHandedOff(t, store, id, ReactionKindReview)
			assertStoredHandedOff(t, store, id, ReactionKindBotReview)
		})
	}
}

func (m *mockRetryStore) DeleteStageHop(context.Context, string) error { return nil }

func (m *mockRetryStore) MarkStageHopDispatched(context.Context, string) error { return nil }

func TestHandleRetryTimer_SpendCeilingKeepsTheRetry(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		entry      RetryEntry
		issueState string
	}{
		{"plain retry", RetryEntry{Attempt: 3, Error: "agent exited"}, "To Do"},
		{"reaction continuation", RetryEntry{Attempt: 1, Error: "review comments", ReactionKind: ReactionKindReview, ContinuationContext: map[string]any{"review_comments": map[string]any{"count": 2}}}, "Ready For Review"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			const id = "ISS-SPEND"
			entry := tt.entry
			entry.IssueID, entry.Identifier = id, id
			state := frozenRetryState(id, entry)
			state.MaxConcurrentAgents = 1
			state.Running["OTHER-1"] = &RunningEntry{Identifier: "OTHER-1", Issue: candidateIssue("OTHER-1", "OTHER-1", "In Progress")}
			store := &mockRetryStore{windowUsage: storage.IssueTokenUsage{RecordedCostUSD: 5, PricedSessions: 1, Sessions: 1}}
			tracker := &mockRetryTracker{fetchedIssue: candidateIssue(id, id, tt.issueState)}
			var dispatched []dispatchedWorker
			params := capturingRetryParams(t, store, tracker, &dispatched)
			params.HandoffState = "Ready For Review"
			params.SpendCeilings = map[SpendWindow]float64{SpendWindowDaily: 5}
			params.PollIntervalMS = 60_000
			t.Cleanup(func() {
				stopRetryTimer(state, id)
				state.WorkerWg.Wait()
			})
			fire := func() {
				stopRetryTimer(state, id)
				state.RetryAttempts[id].scheduledAt = time.Time{}
				HandleRetryTimer(state, id, params)
			}
			requireKept := func(when string) {
				t.Helper()
				kept := state.RetryAttempts[id]
				if kept == nil {
					t.Fatalf("RetryAttempts[%s] missing %s, want the retry kept", id, when)
				}
				got := RetryEntry{Attempt: kept.Attempt, Error: kept.Error, ReactionKind: kept.ReactionKind, ContinuationContext: kept.ContinuationContext}
				if want := (RetryEntry{Attempt: tt.entry.Attempt, Error: tt.entry.Error, ReactionKind: tt.entry.ReactionKind, ContinuationContext: tt.entry.ContinuationContext}); !reflect.DeepEqual(got, want) {
					t.Errorf("RetryAttempts[%s] %s = %+v, want %+v", id, when, got, want)
				}
				if _, claimed := state.Claimed[id]; !claimed || len(dispatched) != 0 {
					t.Errorf("claim kept, workers started %s = %v, %d, want true, 0", when, claimed, len(dispatched))
				}
			}

			fire()

			requireKept("under the hold")
			if len(store.savedEntries) != 0 || len(store.deletedIssueID) != 0 || tracker.fetchCount != 0 {
				t.Errorf("fire under the hold (saved entries, deleted entries, tracker fetches) = (%d, %d, %d), want all 0", len(store.savedEntries), len(store.deletedIssueID), tracker.fetchCount)
			}

			params.SpendCeilings = map[SpendWindow]float64{SpendWindowDaily: 10}
			fire()

			requireKept("with the ceiling raised and every slot taken")

			delete(state.Running, "OTHER-1")
			fire()

			if running := state.Running[id]; running == nil || running.RetryAttempt == nil || *running.RetryAttempt != tt.entry.Attempt {
				t.Errorf("Running[%s] after the slot freed = %+v, want dispatched with RetryAttempt %d", id, running, tt.entry.Attempt)
			}
		})
	}
}
