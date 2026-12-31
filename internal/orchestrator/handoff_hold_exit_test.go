package orchestrator

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/domain"
)

const (
	laterHead    = "d4d4d4d4"
	backlogState = "Backlog"
	reworkState  = "Rework"
)

type listingTracker struct {
	*holdTracker

	listing    []domain.Issue
	batchState string
}

func (l *listingTracker) FetchCandidateIssues(context.Context) ([]domain.Issue, error) {
	return l.listing, nil
}

func (l *listingTracker) FetchIssueStatesAndLabelsByIDs(ctx context.Context, ids []string) (map[string]domain.IssueStateAndLabels, error) {
	if l.batchState != "" {
		return map[string]domain.IssueStateAndLabels{holdIssueID: {State: l.batchState}}, nil
	}
	return l.holdTracker.FetchIssueStatesAndLabelsByIDs(ctx, ids)
}

func staleListing(c *holdCycle) *listingTracker {
	return &listingTracker{
		holdTracker: c.tracker,
		listing:     []domain.Issue{candidateIssue(holdIssueID, holdIdent, "In Progress")},
	}
}

func withActiveStates(states ...string) func(*holdCycle) {
	return func(c *holdCycle) {
		c.params.ActiveStates, c.retry.ActiveStates, c.exit.ActiveStates = states, states, states
	}
}

func withClockAtRealTimeForPoll(c *holdCycle) { c.now = time.Now().UTC() }

func (c *holdCycle) poll(tracker *listingTracker) {
	c.t.Helper()
	wm := &stubWorkflowManager{template: mustParseTemplate(c.t, "{{ .issue.title }}"), config: config.ServiceConfig{
		Tracker: config.TrackerConfig{
			Kind: "mock", APIKey: "key", HandoffState: c.params.HandoffState,
			ActiveStates: c.params.ActiveStates, TerminalStates: []string{"Done"},
		},
		Polling:    config.PollingConfig{IntervalMS: 5000},
		Agent:      config.AgentConfig{Kind: "mock", MaxConcurrentAgents: 4},
		Workspace:  config.WorkspaceConfig{Root: c.root},
		CIFeedback: c.params.CIFeedback,
	}}
	preflight := passingPreflightRegistries()
	preflight.ReloadWorkflow = func() error { return nil }
	preflight.ConfigFunc = wm.Config
	NewOrchestrator(OrchestratorParams{
		State: c.state, Logger: discardLogger(), TrackerAdapter: tracker, Router: c.params.Router,
		AgentAdapter: &mockAgentAdapter{}, WorkflowManager: wm, Store: c.store, PreflightParams: preflight,
		CIProvider: c.forge, SCMAdapter: c.forge,
	}).handleTick(c.t.Context())
	c.state.TrackerOpsWg.Wait()
	c.state.WorkerWg.Wait()
}

func (c *holdCycle) assertNoRun() {
	c.t.Helper()
	if c.state.Running[holdIssueID] != nil || c.queued() {
		c.t.Fatalf("at %v: running, queued = %v, %v, want false, false", c.now, c.state.Running[holdIssueID] != nil, c.queued())
	}
}

func TestHandoffHold_NoSecondRun(t *testing.T) {
	t.Parallel()

	releases := []struct {
		name    string
		release func(*holdCycle, *listingTracker)
	}{
		{"until a direct read shows an active state", func(c *holdCycle, _ *listingTracker) {
			c.tracker.states[holdIssueID] = "In Progress"
		}},
		{"until a listing has lacked the issue", func(c *holdCycle, tracker *listingTracker) {
			listing := tracker.listing
			tracker.listing = nil
			c.poll(tracker)
			tracker.listing = listing
		}},
	}
	for _, tt := range releases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newHoldCycle(t, withClockAtRealTimeForPoll)
			tracker := staleListing(c)
			c.forge.report(newHead, running())
			c.endRun(newHead)
			if _, claimed := c.state.Claimed[holdIssueID]; claimed {
				t.Errorf("Claimed[%s] while the handoff is held = true, want false", holdIssueID)
			}
			for range 2 {
				c.poll(tracker)
				c.assertNoRun()
				c.assertHeld()
			}
			c.configure(func(cfg *config.CIFeedbackConfig) { cfg.HoldHandoff = false })
			for range 2 {
				c.poll(tracker)
				c.assertNoRun()
			}
			c.assertHandedOff("Human Review", HandoffReasonSwitchedOff)

			tt.release(c, tracker)
			c.poll(tracker)

			if c.state.Running[holdIssueID] == nil {
				t.Errorf("Running[%s] after the release = none, want a run", holdIssueID)
			}
		})
	}

	t.Run("a closed issue is not dispatched from a trailing listing", func(t *testing.T) {
		t.Parallel()
		c := newHoldCycle(t, withClockAtRealTimeForPoll)
		c.endRun(newHead)
		c.tracker.states[holdIssueID] = "Done"
		c.poll(staleListing(c))
		c.assertNoRun()
	})

	t.Run("a restart keeps the hold and the fixes used", func(t *testing.T) {
		t.Parallel()
		c := newHoldCycle(t, withClockAtRealTimeForPoll)
		c.forge.report(newHead, red())
		c.forge.report(fixedHead, running())
		c.endRun(newHead)
		c.tick(time.Second)
		c.now = c.now.Add(time.Minute)
		c.endFix(WorkerExitNormal, fixedHead)
		before := c.hold()

		c.restart()

		c.poll(staleListing(c))
		c.assertNoRun()
		c.assertHeld()
		after := c.hold()
		if after.StartedAt != before.StartedAt || after.ClockStartedAt != before.ClockStartedAt || after.FixesUsed != 1 {
			t.Errorf("after restart StartedAt, ClockStartedAt, FixesUsed = %q, %q, %d, want %q, %q, 1",
				after.StartedAt, after.ClockStartedAt, after.FixesUsed, before.StartedAt, before.ClockStartedAt)
		}
		c.forge.report(fixedHead, red())
		c.tick(10 * time.Minute)
		c.endFix(WorkerExitNormal, fixedHead)
		c.tick(10 * time.Minute)
		c.tick(10 * time.Minute)
		c.assertHandedOff("Human Review", HandoffReasonFixesUsedUp, holdLabel)
		c.assertNoRun()
	})

	t.Run("a restart reads the checks before it applies the limit", func(t *testing.T) {
		t.Parallel()
		c := newHoldCycle(t)
		c.forge.report(newHead, running())
		c.endRun(newHead)
		c.restart()
		c.forge.report(newHead, green())

		c.tick(3 * time.Hour)

		c.assertHandedOff("Human Review", HandoffReasonPassed)
		c.assertNoRun()
	})
}

func TestHandoffHold_Off(t *testing.T) {
	t.Parallel()

	c := newHoldCycle(t)
	c.configure(func(cfg *config.CIFeedbackConfig) { cfg.HoldHandoff = false })
	c.forge.report(newHead, red())

	c.endRun(newHead)

	if want := []string{"transition Human Review"}; !slices.Equal(c.tracker.writes, want) || c.hold() != nil {
		t.Fatalf("after the exit writes, held = %v, %v, want %v, false", c.tracker.writes, c.hold() != nil, want)
	}
	c.tick(time.Second)
	c.endFix(WorkerExitNormal, fixedHead)
	c.tick(10 * time.Minute)
	if got := c.outcome(); c.forge.checkReads != 0 || got.ChecksReason != "" || got.ChecksText != "" {
		t.Errorf("checks reads, ChecksReason, ChecksText = %d, %q, %q, want 0, empty, empty",
			c.forge.checkReads, got.ChecksReason, got.ChecksText)
	}
}

func moveAtFirstExit(c *holdCycle, to string) (pushed string) {
	c.forge.report(newHead, running())
	c.startRun()
	c.tracker.states[holdIssueID] = to
	c.finishRun(WorkerExitNormal, newHead)
	return newHead
}

func moveOnTick(c *holdCycle, to string) (pushed string) {
	c.forge.report(newHead, running())
	c.endRun(newHead)
	c.tracker.states[holdIssueID] = to
	return newHead
}

func moveWithQueuedFix(c *holdCycle, to string) (pushed string) {
	c.t.Helper()
	c.forge.report(newHead, red())
	c.endRun(newHead)
	c.tick(time.Second)
	if !c.queued() {
		c.t.Fatalf("queued after a red head = false, want a CI fix")
	}
	c.tracker.states[holdIssueID] = to
	return newHead
}

func moveDuringFix(kind WorkerExitKind) func(*holdCycle, string) string {
	return func(c *holdCycle, to string) (pushed string) {
		c.t.Helper()
		c.forge.report(newHead, red())
		c.forge.report(fixedHead, red())
		c.endRun(newHead)
		c.tick(time.Second)
		c.fireFix()
		c.tracker.states[holdIssueID] = to
		c.finishRun(kind, fixedHead)
		return fixedHead
	}
}

func TestHandoffHold_PersonMove(t *testing.T) {
	t.Parallel()

	const handoff = "Human Review"
	moves := []struct {
		name        string
		moment      func(c *holdCycle, to string) (pushed string)
		path        []string
		wantReason  HandoffHoldReason
		wantWatch   bool
		wantNextFix bool
	}{
		{"at the first exit to the handoff state", moveAtFirstExit, []string{handoff}, HandoffReasonMoved, true, true},
		{"at the first exit to an inactive state", moveAtFirstExit, []string{backlogState}, "", false, false},
		{"on a tick through an inactive state", moveOnTick, []string{backlogState, handoff}, "", false, false},
		{"with a fix queued to the handoff state", moveWithQueuedFix, []string{handoff}, HandoffReasonMoved, true, true},
		{"with a fix queued through an inactive state", moveWithQueuedFix, []string{backlogState, handoff}, "", false, false},
		{"with a fix queued to another active state", moveWithQueuedFix, []string{reworkState}, "", true, false},
		{"during a fix that ends normally", moveDuringFix(WorkerExitNormal), []string{handoff}, HandoffReasonMoved, true, true},
		{"during a fix that ends in an error", moveDuringFix(WorkerExitError), []string{handoff}, HandoffReasonMoved, true, true},
		{"during a fix through an inactive state", moveDuringFix(WorkerExitNormal), []string{backlogState, handoff}, "", false, false},
	}
	for _, tt := range moves {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newHoldCycle(t, withActiveStates("In Progress", reworkState))

			pushed := tt.moment(c, tt.path[0])
			c.tick(time.Second)
			for _, to := range tt.path[1:] {
				c.tracker.states[holdIssueID] = to
				c.tick(time.Second)
			}
			c.tick(recordingLag - 3*time.Second)
			c.forge.mergeStatus.HeadSHA = pushed
			c.tick(6 * time.Minute)
			c.tick(6 * time.Minute)

			c.assertNoRun()
			want := tt.path[len(tt.path)-1]
			if got := c.outcome().ChecksReason; c.hold() != nil || c.issueState() != want || got != string(tt.wantReason) {
				t.Errorf("held, state, reason = %v, %q, %q, want false, %q, %q", c.hold() != nil, c.issueState(), got, want, tt.wantReason)
			}
			if len(c.tracker.writes) != 0 || len(c.comments()) != 0 {
				t.Errorf("tracker writes, comments = %v, %q, want none", c.tracker.writes, c.comments())
			}
			if got := c.state.PendingReactions[ReactionKey(holdIssueID, ReactionKindCI)] != nil; got != tt.wantWatch {
				t.Errorf("ci watch kept = %v, want %v", got, tt.wantWatch)
			}
			c.forge.report(laterHead, red())
			c.forge.mergeStatus.HeadSHA = laterHead
			c.tick(6 * time.Minute)
			if c.queued() != tt.wantNextFix {
				t.Errorf("queued for a later red head = %v, want %v", c.queued(), tt.wantNextFix)
			}
			if !tt.wantNextFix {
				return
			}
			c.fireFix()
			c.restart()
			c.tick(time.Second)
			c.tick(recordingLag)
			if !c.queued() {
				t.Errorf("queued after a restart cut that fix off = false, want true")
			}
		})
	}

	returns := []struct {
		name string
		act  func(c *holdCycle)
	}{
		{"a move to an inactive state", func(c *holdCycle) {
			c.tracker.states[holdIssueID] = backlogState
			c.tick(time.Second)
		}},
		{"a move to another active state", func(c *holdCycle) {
			c.tracker.states[holdIssueID] = reworkState
			c.tick(time.Second)
		}},
		{"a release of its park", func(c *holdCycle) {
			c.state.Parked[holdIssueID] = &ParkedEntry{Identifier: holdIdent, Label: holdLabel}
			unparkIssue(c.t.Context(), c.state, holdIssueID, unparkTriggerLabelRemoved, c.params.Store, discardLogger())
		}},
	}
	for _, tt := range returns {
		t.Run(tt.name+" renews the ci fixes", func(t *testing.T) {
			t.Parallel()
			c := newHoldCycle(t, withActiveStates("In Progress", reworkState))
			c.configure(func(cfg *config.CIFeedbackConfig) { cfg.MaxRetries = 1 })
			c.forge.report(newHead, red())
			c.forge.report(fixedHead, running())
			c.forge.report(laterHead, red())
			c.endRun(newHead)
			c.tick(time.Second)
			c.endFix(WorkerExitNormal, fixedHead)
			c.assertHeld()

			tt.act(c)
			if c.hold() != nil {
				t.Fatalf("hold after %s = %+v, want none", tt.name, c.hold())
			}
			c.tracker.states[holdIssueID] = "In Progress"
			c.endRun(laterHead)
			c.tick(time.Second)

			c.assertHeld()
			if !c.queued() {
				t.Errorf("queued after a red head of the next run = false, want a CI fix")
			}
		})
	}

	t.Run("an in-progress write that failed but took effect is no move", func(t *testing.T) {
		t.Parallel()
		c := newHoldCycle(t, withActiveStates("To Do", "In Progress"))
		tracker := staleListing(c)
		tracker.batchState = "To Do"
		c.params.TrackerAdapter = tracker
		c.forge.report(newHead, running())
		c.tracker.states[holdIssueID] = "To Do"
		c.startRun()
		c.tracker.states[holdIssueID] = "In Progress"
		c.finishRun(WorkerExitNormal, newHead)
		c.forge.mergeStatus.HeadSHA = newHead

		c.tick(time.Second)
		c.tick(10 * time.Minute)

		c.assertHeld()
		if got := c.hold().HeldState; got != "In Progress" {
			t.Errorf("HeldState = %q, want \"In Progress\"", got)
		}
	})
}
