package orchestrator

import (
	"cmp"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/storage"
)

const fixIssueID = "RF-1"

type unreadableFingerprints struct{ WorkerExitStore }

func (unreadableFingerprints) GetReactionFingerprint(context.Context, string, string) (string, bool, error) {
	return "", false, errors.New("database is locked")
}

type fixCycle struct {
	t             *testing.T
	kind, key, ws string
	now           time.Time
	state         *State
	tracker       *mockRetryTracker
	params        ReconcileParams
	retry         HandleRetryTimerParams
	exit          HandleWorkerExitParams
}

func newFixCycle(t *testing.T, kind string) *fixCycle {
	t.Helper()
	store, tracker := openParkStore(t), &mockRetryTracker{fetchedIssue: candidateIssue(fixIssueID, fixIssueID+"-ident", "Human Review")}
	c := &fixCycle{t: t, kind: kind, key: ReactionKey(fixIssueID, kind), ws: t.TempDir(), now: retrySlotBaseTime(), state: NewState(5000, 4, 0, nil, AgentTotals{}), tracker: tracker}
	t.Cleanup(c.state.TrackerOpsWg.Wait)
	clock, active := func() time.Time { return c.now }, []string{"In Progress"}
	c.params, c.retry, c.exit = parkPassParams(store, clock), defaultRetryParams(t, nil, tracker), defaultExitParams(t, nil)
	c.params.HandoffState, c.retry.HandoffState, c.exit.HandoffState = "Human Review", "Human Review", "Human Review"
	c.retry.Store, c.retry.ActiveStates, c.exit.ActiveStates = store, active, active
	c.exit.Store, c.exit.NowFunc, c.exit.SCMAdapter, c.exit.TerminalStates = store, clock, c.params.SCMAdapter, []string{"Done"}
	c.exit.ReviewReactionConfigured, c.exit.BotReviewReactionConfigured = kind == ReactionKindReview, kind == ReactionKindBotReview
	c.exit.MergeConflictReactionConfigured = kind == ReactionKindMergeConflict
	if kind == ReactionKindCI {
		c.exit.CIProvider = c.params.CIProvider
	}
	prNumbers := map[string]int{ReactionKindCI: 50, ReactionKindReview: 20, ReactionKindBotReview: 21, ReactionKindMergeConflict: 30}
	writePRSCMMetadata(t, c.ws, prNumbers[kind], "acme", "widgets", "feature/x", "head-1")
	c.state.PendingReactions[c.key] = parkPassPendings[kind](fixIssueID, c.now)
	return c
}

func (c *fixCycle) queued() bool { return c.state.RetryAttempts[fixIssueID] != nil }

func (c *fixCycle) watch() *PendingReaction {
	return cmp.Or(c.state.PendingReactions[c.key], &PendingReaction{})
}

func (c *fixCycle) pass(after time.Duration) {
	c.now = c.now.Add(after)
	ReconcileRunningIssues(c.state, c.params)
}

func (c *fixCycle) fire() {
	c.t.Helper()
	if !c.queued() {
		c.t.Fatalf("RetryAttempts[%s] at %v = none, want a queued %s fix", fixIssueID, c.now, c.kind)
	}
	stopRetryTimer(c.state, fixIssueID)
	c.state.RetryAttempts[fixIssueID].scheduledAt = time.Time{}
	HandleRetryTimer(c.state, fixIssueID, c.retry)
}

func TestReactionFix_AttemptLimits(t *testing.T) {
	t.Parallel()

	refused := &domain.AgentError{Kind: domain.ErrTurnRefused}
	tests := []struct {
		name, kind string
		limit      int
		exit       WorkerExitKind
		err        error
		headMoves  bool
		unreadable bool
	}{
		{"refused ci fixes", ReactionKindCI, 2, WorkerExitError, refused, false, false},
		{"refused review fixes", ReactionKindReview, 3, WorkerExitError, refused, false, false},
		{"refused bot review fixes", ReactionKindBotReview, 3, WorkerExitError, refused, false, false},
		{"refused rebases", ReactionKindMergeConflict, 3, WorkerExitError, refused, false, false},
		{"ci fixes leaving the head unchanged", ReactionKindCI, 2, WorkerExitNormal, nil, false, false},
		{"rebases leaving the head unchanged", ReactionKindMergeConflict, 3, WorkerExitNormal, nil, false, false},
		{"rebase that moved the head is followed at once", ReactionKindMergeConflict, 3, WorkerExitNormal, nil, true, false},
		{"ci fixes whose subject cannot be read at the exit", ReactionKindCI, 2, WorkerExitNormal, nil, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newFixCycle(t, tt.kind)
			labels := c.params.TrackerAdapter.(*reviewTrackerStub)
			if tt.unreadable {
				c.exit.Store = unreadableFingerprints{c.exit.Store}
			}

			runs := 0
			for c.pass(2 * time.Minute); c.queued() && runs <= tt.limit; c.pass(2 * time.Minute) {
				c.fire()
				if c.state.Running[fixIssueID] == nil {
					t.Fatalf("Running[%s] after retry %d = none, want a %s run", fixIssueID, runs+1, tt.kind)
				}
				runs++
				HandleWorkerExit(c.state, WorkerResult{IssueID: fixIssueID, Identifier: fixIssueID + "-ident", ExitKind: tt.exit, Error: tt.err, WorkspacePath: c.ws}, c.exit)
				if tt.headMoves {
					c.params.SCMAdapter.(*retrySlotSCM).mergeStatus.HeadSHA = "head-2"
				}
				c.pass(30 * time.Second)
				if escalated := !c.watch().EscalatedAt.IsZero(); c.queued() != tt.headMoves || escalated {
					t.Fatalf("pass 30s after exit %d: queued, escalated = %v, %v, want %v, false", runs, c.queued(), escalated, tt.headMoves)
				}
				if tt.headMoves {
					return
				}
			}

			for range 2 {
				c.state.TrackerOpsWg.Wait()
				if escalated := !c.watch().EscalatedAt.IsZero(); runs != tt.limit || c.queued() || !escalated || labels.addLabelCalled != 1 {
					t.Fatalf("at %v: runs, queued, escalated, labels = %d, %v, %v, %d, want %d, false, true, 1", c.now, runs, c.queued(), escalated, labels.addLabelCalled, tt.limit)
				}
				c.pass(2 * time.Minute)
			}
		})
	}
}

func TestReactionFix_DroppedFix(t *testing.T) {
	t.Parallel()

	pausedInBacklog := func(c *fixCycle) {
		c.tracker.fetchedIssue.State = "Backlog"
		c.state.RetryAttempts[fixIssueID].pausedSinceMS = time.Now().Add(-31 * time.Minute).UnixMilli()
	}
	tests := []struct {
		name, kind, wait string
		cause, release   func(*fixCycle)
		tries            int
	}{
		{"rebase paused by its issue state resumes in the handoff state", ReactionKindMergeConflict, "issue_state", pausedInBacklog, func(c *fixCycle) {
			c.tracker.fetchedIssue.State = "Human Review"
			c.pass(10 * time.Minute)
			c.fire()
		}, 2},
		{"ci fix over max_sessions needs two more sessions than used", ReactionKindCI, "budget", func(c *fixCycle) {
			c.retry.MaxSessions = 1
			if _, err := c.params.Store.AppendRunHistory(c.t.Context(), storage.RunHistory{IssueID: fixIssueID, Status: "succeeded"}); err != nil {
				c.t.Fatalf("AppendRunHistory: %v", err)
			}
		}, func(c *fixCycle) {
			for i, limit := range []int{3, 5} {
				if got, err := c.retry.Store.CountRunHistoryByIssue(c.t.Context(), fixIssueID); err != nil || got != i+2 {
					c.t.Fatalf("CountRunHistoryByIssue() = %d, %v, want %d, nil", got, err, i+2)
				}
				c.retry.MaxSessions = limit
				delete(c.state.BudgetExhausted, fixIssueID)
				c.pass(10 * time.Minute)
				c.fire()
			}
		}, 2},
		{"rebase held past retention_days ends the watch", ReactionKindMergeConflict, "issue_state", func(c *fixCycle) {
			c.params.RetentionDays = 30
			pausedInBacklog(c)
		}, func(c *fixCycle) { c.pass(31 * 24 * time.Hour) }, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newFixCycle(t, tt.kind)
			c.params.TrackerAdapter = &mockTrackerAdapter{fetchStatesAndLabelsFn: func(context.Context, []string) (map[string]domain.IssueStateAndLabels, error) {
				return map[string]domain.IssueStateAndLabels{fixIssueID: {State: c.tracker.fetchedIssue.State}}, nil
			}}
			c.state.ReactionAttempts[c.key] = 1
			c.pass(2 * time.Minute)
			tt.cause(c)
			c.fire()

			for range 16 {
				c.pass(2 * time.Minute)
				if wait, got := c.watch().Wait, c.state.ReactionAttempts[c.key]; c.queued() || wait != tt.wait || got != 1 {
					t.Fatalf("pass at %v: queued, wait, tries = %v, %q, %d, want false, %q, 1", c.now, c.queued(), wait, got, tt.wait)
				}
			}

			tt.release(c)
			_, watched := c.state.PendingReactions[c.key]
			if running, got := c.state.Running[fixIssueID] != nil, c.state.ReactionAttempts[c.key]; c.queued() || watched || running != (tt.tries > 0) || got != tt.tries {
				t.Errorf("after the release: queued, watched, running, tries = %v, %v, %v, %d, want false, false, %v, %d", c.queued(), watched, running, got, tt.tries > 0, tt.tries)
			}
		})
	}
}

type ciByHead struct {
	domain.CIStatusProvider
	heads map[string]domain.CIStatus
}

func (p ciByHead) FetchCIStatus(_ context.Context, _, _, ref string, _ ...string) (domain.CIResult, error) {
	return domain.CIResult{Status: p.heads[ref]}, nil
}

func TestReactionFix_WaitsForActiveRun(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{ReactionKindCI, ReactionKindReview, ReactionKindBotReview, ReactionKindMergeConflict} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			c := newFixCycle(t, kind)
			issueState := "In Progress"
			tracker := &mockTrackerAdapter{
				fetchStatesFn: func(context.Context, []string) (map[string]string, error) {
					return map[string]string{fixIssueID: issueState}, nil
				},
				transitionIssueFn: func(_ context.Context, _, target string) error {
					issueState = target
					return nil
				},
			}
			c.params.TrackerAdapter, c.exit.TrackerAdapter = tracker, tracker
			c.params.CIProvider = ciByHead{heads: map[string]domain.CIStatus{"head-1": domain.CIStatusFailing, "head-2": domain.CIStatusPassing}}
			c.state.Running[fixIssueID] = &RunningEntry{Identifier: fixIssueID + "-ident", StartedAt: c.now, Issue: candidateIssue(fixIssueID, fixIssueID+"-ident", issueState)}

			c.pass(2 * time.Minute)

			if wait := c.watch().Wait; c.queued() || wait != waitRetrySlot {
				t.Fatalf("pass during a run: queued, wait = %v, %q, want false, %q", c.queued(), wait, waitRetrySlot)
			}
			if kind != ReactionKindCI {
				return
			}

			writePRSCMMetadata(t, c.ws, 50, "acme", "widgets", "feature/x", "head-2")
			c.params.SCMAdapter.(*retrySlotSCM).mergeStatus.HeadSHA = "head-2"
			HandleWorkerExit(c.state, WorkerResult{IssueID: fixIssueID, Identifier: fixIssueID + "-ident", ExitKind: WorkerExitNormal, WorkspacePath: c.ws, HandoffEvidencePolicy: config.HandoffEvidenceOff}, c.exit)
			c.pass(10 * time.Minute)

			if check := c.watch().LastCheck; check == nil || check.HeadSHA != "head-2" {
				t.Fatalf("LastCheck after the run = %+v, want a read of head-2", check)
			}
			if c.queued() || issueState != "Human Review" {
				t.Errorf("after the run: queued, issue state = %v, %q, want false, \"Human Review\"", c.queued(), issueState)
			}
		})
	}
}
