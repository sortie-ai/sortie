package orchestrator

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/waittest"
)

func (c *holdCycle) rebuildBudget(maxSessions int) {
	c.t.Helper()
	wm := budgetTickConfig(maxSessions)
	o := NewOrchestrator(OrchestratorParams{
		State:           c.state,
		Logger:          discardLogger(),
		TrackerAdapter:  c.tracker,
		Router:          c.params.Router,
		WorkflowManager: wm,
		Store:           c.store,
	})
	var candidates []domain.Issue
	if state := c.issueState(); slices.Contains(c.params.ActiveStates, state) {
		candidates = append(candidates, candidateIssue(holdIssueID, holdIdent, state))
	}
	o.rebuildBudgetExhausted(c.t.Context(), wm.Config(), candidates)
	c.state.TrackerOpsWg.Wait()
}

func (c *holdCycle) standingEscalation(kind string) bool {
	c.t.Helper()
	records, err := c.store.ListStandingReactionEscalations(c.t.Context())
	if err != nil {
		c.t.Fatalf("ListStandingReactionEscalations: %v", err)
	}
	for _, rec := range records {
		if rec.IssueID == holdIssueID && rec.Kind == kind {
			return true
		}
	}
	return false
}

func (c *holdCycle) holdLabelStored() string {
	c.t.Helper()
	return storedHoldLabel(c.t.Context(), c.store, holdIssueID, discardLogger())
}

func (c *holdCycle) ciFailedRows() int {
	c.t.Helper()
	runs, err := c.store.QueryRunHistoryByIssue(c.t.Context(), holdIssueID)
	if err != nil {
		c.t.Fatalf("QueryRunHistoryByIssue: %v", err)
	}
	failed := 0
	for _, run := range runs {
		if run.Status == "ci_failed" {
			failed++
		}
	}
	return failed
}

func noFixesLeft(c *holdCycle) {
	c.configure(func(cfg *config.CIFeedbackConfig) { cfg.MaxRetries = 0 })
}

func TestHandoffHold_Budgets(t *testing.T) {
	t.Parallel()

	c := newHoldCycle(t)
	c.retry.MaxSessions = 1
	c.forge.report(newHead, running())
	c.endRun(newHead)

	c.rebuildBudget(1)
	c.tick(time.Second)
	c.rebuildBudget(1)

	c.assertHeld()
	if len(c.state.BudgetExhausted) != 0 || len(c.comments()) != 0 {
		t.Fatalf("BudgetExhausted, comments = %v, %q, want none while checks run", c.state.BudgetExhausted, c.comments())
	}

	c.forge.report(newHead, red())
	c.tick(10 * time.Minute)
	stopRetryTimer(c.state, holdIssueID)
	c.state.RetryAttempts[holdIssueID].scheduledAt = time.Time{}
	HandleRetryTimer(c.state, holdIssueID, c.retry)
	c.state.TrackerOpsWg.Wait()
	if c.state.Running[holdIssueID] != nil {
		t.Fatalf("Running[%s] = a fix run, want the session budget to refuse it", holdIssueID)
	}
	c.rebuildBudget(1)
	c.tick(time.Second)

	c.assertHandedOff("Human Review", HandoffReasonFixRefused, holdLabel)
	c.assertComment("allows no further CI fix")
}

func TestHandoffHold_WriteRetry(t *testing.T) {
	t.Parallel()

	failures := []struct {
		name     string
		kind     domain.TrackerErrorKind
		comments int
	}{
		{"a failed write repeats without a run", domain.ErrTrackerTransport, 0},
		{"a write refused for the token announces once", domain.ErrTrackerAuth, 1},
	}
	for _, tt := range failures {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newHoldCycle(t)
			c.forge.report(newHead, green())
			c.endRun(newHead)
			c.tracker.errs["transition"] = &domain.TrackerError{Kind: tt.kind}

			for range 3 {
				c.tick(5 * time.Minute)
				c.assertHeld()
			}

			want := slices.Repeat([]string{"transition Human Review"}, 3)
			if tt.comments > 0 {
				want = slices.Insert(want, 1, "label "+holdLabel)
			}
			if !slices.Equal(c.tracker.writes, want) || len(c.comments()) != tt.comments || c.queued() || len(c.state.Running) != 0 {
				t.Fatalf("writes, comments, queued, running = %v, %d, %v, %d, want %v, %d, false, 0",
					c.tracker.writes, len(c.comments()), c.queued(), len(c.state.Running), want, tt.comments)
			}

			delete(c.tracker.errs, "transition")
			c.tick(5 * time.Minute)

			c.assertHandedOff("Human Review", HandoffReasonPassed)
			if len(c.comments()) != tt.comments {
				t.Errorf("comments after the write worked = %q, want %d", c.comments(), tt.comments)
			}
		})
	}

	t.Run("a write that took effect behind an error keeps its reason", func(t *testing.T) {
		t.Parallel()
		c := newHoldCycle(t, noFixesLeft)
		c.forge.report(newHead, red())
		c.endRun(newHead)
		c.tracker.errs["transition"] = &domain.TrackerError{Kind: domain.ErrTrackerTransport}
		c.tracker.transitionSticks = true
		c.tick(time.Second)
		if c.hold() == nil || c.issueState() != "Human Review" {
			t.Fatalf("held, state = %v, %q, want true, \"Human Review\"", c.hold() != nil, c.issueState())
		}

		c.tick(time.Minute)

		c.assertHandedOff("Human Review", HandoffReasonFixesUsedUp, holdLabel)
		c.assertComment("`build` did not pass on commit `b2b2b2b`.")
	})
}

func TestHandoffHold_FixLoop(t *testing.T) {
	t.Parallel()

	redAfterRun := func(t *testing.T) *holdCycle {
		t.Helper()
		c := newHoldCycle(t)
		c.forge.report(newHead, red())
		c.endRun(newHead)
		c.tick(time.Second)
		return c
	}
	runFix := func(t *testing.T, c *holdCycle, kind WorkerExitKind) {
		t.Helper()
		c.fireFix()
		c.assertHeld()
		c.endFix(kind, newHead)
		c.assertHeld()
		if len(c.tracker.writes) != 0 {
			t.Fatalf("tracker writes during a fix = %v, want none", c.tracker.writes)
		}
	}

	t.Run("a red head gets max_retries fixes, a restart between them, and then the label", func(t *testing.T) {
		t.Parallel()
		c := redAfterRun(t)
		runFix(t, c, WorkerExitNormal)
		c.restart()
		c.tick(time.Second)
		c.assertHeld()
		if c.queued() {
			t.Fatalf("queued right after a fix = true, want the next fix after a minute")
		}

		c.tick(5 * time.Minute)

		c.assertHeld()
		runFix(t, c, WorkerExitNormal)
		c.tick(time.Second)
		c.tick(5 * time.Minute)
		c.assertHandedOff("Human Review", HandoffReasonFixesUsedUp, holdLabel)
		c.assertComment("`build` did not pass on commit `b2b2b2b` after 2 CI fixes.")
		if c.queued() {
			t.Errorf("queued after max_retries fixes = true, want false")
		}
	})

	t.Run("the worker of a fix makes no in-progress write", func(t *testing.T) {
		t.Parallel()
		c := redAfterRun(t)
		dispatched := make(chan context.Context, 1)
		c.retry.MakeWorkerFn = func(_, _, _, _, _ string, _ domain.AgentAdapter, _ AttemptSettings) WorkerFunc {
			return func(ctx context.Context, _ domain.Issue, _ *int) { dispatched <- ctx }
		}
		c.fireFix()
		cfg := defaultWorkerConfig(t.TempDir())
		cfg.Tracker.InProgressState = "Implementing"

		runWorkerForResult(t, waittest.Receive(t, dispatched, "fix worker context"), cfg, c.tracker, &mockAgentAdapter{})

		if len(c.tracker.writes) != 0 {
			t.Errorf("tracker writes of a fix worker = %v, want none", c.tracker.writes)
		}
	})

	t.Run("a failed fix passes on a later green reading of the same head", func(t *testing.T) {
		t.Parallel()
		c := redAfterRun(t)
		runFix(t, c, WorkerExitError)
		c.forge.report(newHead, green())

		c.tick(time.Second)

		c.assertHandedOff("Human Review", HandoffReasonPassed)
	})
}

func TestHandoffHold_AfterHandoff(t *testing.T) {
	t.Parallel()

	t.Run("a standing conflict escalation survives the hold and the handoff", func(t *testing.T) {
		t.Parallel()
		c := newHoldCycle(t, withMergeConflictFixes)
		c.params.MergeConflictConfig.MaxRetries = 1
		c.params.MergeConflictConfig.EscalationLabel = "rebase-stuck"
		c.forge.report(newHead, running())
		c.forge.mergeStatus.Mergeability = domain.MergeabilityDirty
		c.endRun(newHead)
		c.tick(time.Second)
		c.endFix(WorkerExitNormal, newHead)
		c.tick(time.Second)
		c.tick(time.Minute)
		c.assertHeld()
		if !c.standingEscalation(ReactionKindMergeConflict) {
			t.Fatalf("standing merge-conflict escalation while held = false, want true")
		}
		c.forge.report(newHead, green())

		c.tick(10 * time.Minute)
		c.tick(10 * time.Minute)

		c.assertHandedOff("Human Review", HandoffReasonPassed, "rebase-stuck")
		if !c.standingEscalation(ReactionKindMergeConflict) {
			t.Errorf("standing merge-conflict escalation after the handoff = false, want true")
		}
	})

	handedOffRed := func(t *testing.T, opts ...func(*holdCycle)) *holdCycle {
		t.Helper()
		c := newHoldCycle(t, append(opts, noFixesLeft)...)
		c.forge.report(newHead, red())
		c.endRun(newHead)
		c.tick(time.Second)
		c.tick(10 * time.Minute)
		c.assertHandedOff("Human Review", HandoffReasonFixesUsedUp, holdLabel)
		return c
	}

	labels := []struct {
		name    string
		act     func(*holdCycle)
		removed bool
	}{
		{"the label goes when the required checks pass", func(c *holdCycle) { c.forge.report(newHead, green()) }, true},
		{"a park that uses the label keeps it", func(c *holdCycle) {
			c.state.Parked[holdIssueID] = &ParkedEntry{Identifier: holdIdent, Label: holdLabel}
			c.forge.report(newHead, green())
		}, false},
	}
	for _, tt := range labels {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := handedOffRed(t)
			c.tick(10 * time.Minute)
			if got := c.labels(); !slices.Equal(got, []string{holdLabel}) {
				t.Fatalf("labels while the head is red = %v, want [%s]", got, holdLabel)
			}
			tt.act(c)

			c.tick(10 * time.Minute)

			removed := !slices.Contains(c.labels(), holdLabel)
			if removed != tt.removed || c.holdLabelStored() != "" {
				t.Errorf("label removed, stored label = %v, %q, want %v, \"\"", removed, c.holdLabelStored(), tt.removed)
			}
		})
	}

	t.Run("another standing escalation that uses the label keeps it", func(t *testing.T) {
		t.Parallel()
		c := handedOffRed(t, withMergeConflictFixes)
		c.params.MergeConflictConfig.MaxRetries = 0
		c.params.MergeConflictConfig.EscalationLabel = holdLabel
		c.forge.mergeStatus.Mergeability = domain.MergeabilityDirty
		c.tick(10 * time.Minute)
		if !c.standingEscalation(ReactionKindMergeConflict) {
			t.Fatalf("standing merge-conflict escalation = false, want true")
		}
		c.forge.report(newHead, green())

		c.tick(10 * time.Minute)

		if !slices.Contains(c.labels(), holdLabel) || c.holdLabelStored() != "" || slices.Contains(c.tracker.writes, "unlabel "+holdLabel) {
			t.Errorf("labels, stored label, writes = %v, %q, %v, want the label kept and only the stored one cleared",
				c.labels(), c.holdLabelStored(), c.tracker.writes)
		}
	})

	t.Run("the green old head of a push that never showed keeps the label and the escalation", func(t *testing.T) {
		t.Parallel()
		c := newHoldCycle(t)
		c.forge.report(oldHead, green())
		c.startRun()
		c.finishRun(WorkerExitNormal, newHead)
		c.tick(time.Second)
		c.tick(3 * time.Minute)
		c.assertHandedOff("Human Review", HandoffReasonCommitMissing, holdLabel)

		for _, restarted := range []bool{false, true} {
			if restarted {
				c.restart()
			}
			c.tick(10 * time.Minute)
			if !slices.Equal(c.labels(), []string{holdLabel}) || !c.standingEscalation(ReactionKindCI) {
				t.Fatalf("labels, standing escalation on the old head, restarted %v = %v, %v, want [%s], true",
					restarted, c.labels(), c.standingEscalation(ReactionKindCI), holdLabel)
			}
		}
		c.forge.report(newHead, green())
		c.forge.mergeStatus.HeadSHA = newHead
		c.tick(10 * time.Minute)

		if len(c.labels()) != 0 || c.standingEscalation(ReactionKindCI) {
			t.Errorf("labels, standing escalation once another commit passed = %v, %v, want none, false",
				c.labels(), c.standingEscalation(ReactionKindCI))
		}
	})

	t.Run("a closed pull request keeps its escalation after a restart and starts no run", func(t *testing.T) {
		t.Parallel()
		c := newHoldCycle(t)
		c.forge.report(newHead, red())
		c.endRun(newHead)
		c.forge.mergeStatus.Closed = true
		c.tick(time.Second)
		c.assertHandedOff("Human Review", HandoffReasonPullRequestClosed, holdLabel)
		c.restart()

		for range 3 {
			c.tick(10 * time.Minute)
		}

		watch := c.state.PendingReactions[ReactionKey(holdIssueID, ReactionKindCI)]
		if watch == nil || watch.EscalationTrigger != EscalationTriggerPullRequestClosed || !c.standingEscalation(ReactionKindCI) {
			t.Fatalf("ci watch = %+v, standing record = %v, want the pull_request_closed escalation", watch, c.standingEscalation(ReactionKindCI))
		}
		if c.queued() || c.ciFailedRows() != 0 || len(c.comments()) != 1 || !slices.Equal(c.labels(), []string{holdLabel}) {
			t.Errorf("queued, ci_failed rows, comments, labels = %v, %d, %d, %v, want false, 0, 1, [%s]",
				c.queued(), c.ciFailedRows(), len(c.comments()), c.labels(), holdLabel)
		}

		delete(c.tracker.states, holdIssueID)
		c.tick(10 * time.Minute)

		if len(c.state.PendingReactions) != 0 || c.standingEscalation(ReactionKindCI) {
			t.Errorf("watches, standing record after the issue was deleted = %d, %v, want 0, false",
				len(c.state.PendingReactions), c.standingEscalation(ReactionKindCI))
		}
	})
}
