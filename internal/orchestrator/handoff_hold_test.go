package orchestrator

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/notify/route"
	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/storage/sqlite"
	"github.com/sortie-ai/sortie/internal/workspace"
)

const (
	holdIssueID = "HH-1"
	holdIdent   = holdIssueID + "-ident"

	oldHead   = "a1a1a1a1"
	newHead   = "b2b2b2b2"
	fixedHead = "c3c3c3c3"

	holdLabel = "needs-human"
)

type holdTracker struct {
	domain.TrackerAdapter

	mu               sync.Mutex
	states           map[string]string
	labels           []string
	writes           []string
	comments         []string
	errs             map[string]error
	transitionSticks bool
}

func (f *holdTracker) SetTrackerStates(func() domain.TrackerStates) {}

func (f *holdTracker) FetchIssueByID(_ context.Context, id string) (domain.Issue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	state, ok := f.states[id]
	if !ok {
		return domain.Issue{}, &domain.TrackerError{Kind: domain.ErrTrackerNotFound}
	}
	issue := candidateIssue(id, id+"-ident", state)
	issue.Labels = slices.Clone(f.labels)
	return issue, nil
}

func (f *holdTracker) FetchIssueStatesAndLabelsByIDs(_ context.Context, ids []string) (map[string]domain.IssueStateAndLabels, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	read := make(map[string]domain.IssueStateAndLabels)
	for _, id := range ids {
		if state, ok := f.states[id]; ok {
			read[id] = domain.IssueStateAndLabels{State: state, Labels: slices.Clone(f.labels)}
		}
	}
	return read, nil
}

func (f *holdTracker) FetchIssueStatesByIDs(ctx context.Context, ids []string) (map[string]string, error) {
	read, err := f.FetchIssueStatesAndLabelsByIDs(ctx, ids)
	states := make(map[string]string)
	for id, issue := range read {
		states[id] = issue.State
	}
	return states, err
}

func (f *holdTracker) TransitionIssue(_ context.Context, id, target string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes = append(f.writes, "transition "+target)
	if err := f.errs["transition"]; err != nil && !f.transitionSticks {
		return err
	}
	f.states[id] = target
	return f.errs["transition"]
}

func (f *holdTracker) AddLabel(_ context.Context, _, label string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes = append(f.writes, "label "+label)
	f.labels = append(f.labels, label)
	return nil
}

func (f *holdTracker) RemoveLabel(_ context.Context, _, label string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes = append(f.writes, "unlabel "+label)
	f.labels = slices.DeleteFunc(f.labels, func(l string) bool { return l == label })
	return nil
}

func (f *holdTracker) CommentIssue(_ context.Context, _, text string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.comments = append(f.comments, text)
	return commentResult(nil)
}

type holdForge struct {
	*retrySlotSCM

	checks     map[string]domain.PullRequestChecks
	checkErrs  map[string]error
	checkReads int
	emptyGate  string
}

func (f *holdForge) FetchPullRequestChecks(_ context.Context, query domain.PullRequestChecksQuery) (domain.PullRequestChecks, error) {
	f.checkReads++
	return f.checks[query.HeadSHA], f.checkErrs[query.HeadSHA]
}

func (f *holdForge) FetchCIStatus(_ context.Context, _, _, ref string, _ ...string) (domain.CIResult, error) {
	result := f.checks[ref].Result
	result.Status = domain.CIStatusPassing
	for _, run := range result.CheckRuns {
		switch {
		case run.Conclusion == domain.CheckConclusionFailure:
			result.Status = domain.CIStatusFailing
		case run.Status != domain.CheckRunStatusCompleted && result.Status != domain.CIStatusFailing:
			result.Status = domain.CIStatusPending
		}
	}
	return result, f.checkErrs[ref]
}

func (f *holdForge) GetCIStatus(context.Context, int, string, string) (string, error) {
	if len(f.checks[f.mergeStatus.HeadSHA].Result.CheckRuns) == 0 {
		return f.emptyGate, nil
	}
	return "passing", nil
}

func (f *holdForge) report(head string, runs ...domain.CheckRun) {
	f.checks[head] = domain.PullRequestChecks{Result: domain.CIResult{CheckRuns: runs}}
}

func requiredCheck(name string, conclusion domain.CheckConclusion) domain.CheckRun {
	status := domain.CheckRunStatusCompleted
	if conclusion == domain.CheckConclusionPending {
		status = domain.CheckRunStatusInProgress
	}
	return domain.CheckRun{Name: name, Status: status, Conclusion: conclusion, Required: true}
}

func green() domain.CheckRun   { return requiredCheck("build", domain.CheckConclusionSuccess) }
func red() domain.CheckRun     { return requiredCheck("build", domain.CheckConclusionFailure) }
func running() domain.CheckRun { return requiredCheck("build", domain.CheckConclusionPending) }

type holdCycle struct {
	t       *testing.T
	now     time.Time
	root    string
	ws      string
	store   *sqlite.Store
	state   *State
	tracker *holdTracker
	forge   *holdForge
	params  ReconcileParams
	retry   HandleRetryTimerParams
	exit    HandleWorkerExitParams
}

func newHoldCycle(t *testing.T, opts ...func(*holdCycle)) *holdCycle {
	t.Helper()
	root := t.TempDir()
	path, err := workspace.ComputePath(root, holdIdent)
	if err != nil {
		t.Fatalf("ComputePath: %v", err)
	}
	c := &holdCycle{
		t: t, now: retrySlotBaseTime(), root: root, ws: filepath.Clean(path.Path), store: openParkStore(t),
		tracker: &holdTracker{states: map[string]string{holdIssueID: "In Progress"}, errs: map[string]error{}},
		forge: &holdForge{
			retrySlotSCM: &retrySlotSCM{mergeStatus: domain.PRMergeStatus{Mergeability: domain.MergeabilityClean, HeadSHA: oldHead, BaseBranch: "main"}},
			checks:       map[string]domain.PullRequestChecks{},
			checkErrs:    map[string]error{},
		},
		state: NewState(5000, 4, 0, nil, AgentTotals{}),
	}
	t.Cleanup(func() { c.state.TrackerOpsWg.Wait() })
	clock := func() time.Time { return c.now }
	active := []string{"In Progress"}
	cfg := config.CIFeedbackConfig{MaxRetries: 2, Escalation: "label", EscalationLabel: holdLabel, HoldHandoff: true, HoldTimeoutMS: 7_200_000}
	router := route.NewRouter(c.tracker, nil, nil, nil)

	c.params = parkPassParams(c.store, clock)
	c.params.TrackerAdapter, c.params.CIProvider, c.params.SCMAdapter, c.params.Router = c.tracker, c.forge, c.forge, router
	c.params.CIFeedback, c.params.HandoffState, c.params.ActiveStates = cfg, "Human Review", active
	c.params.BotReviewConfigured, c.params.MergeConflictReactionConfigured = false, false
	c.params.LabelReviewReactionConfigured, c.params.LabelFixReactionConfigured = false, false

	c.retry = defaultRetryParams(t, nil, nil)
	c.retry.Store, c.retry.TrackerAdapter, c.retry.Router = c.store, c.tracker, router
	c.retry.HandoffState, c.retry.ActiveStates, c.retry.NowFunc = "Human Review", active, clock

	c.exit = defaultExitParams(t, nil)
	c.exit.Store, c.exit.TrackerAdapter, c.exit.Router, c.exit.NowFunc = c.store, c.tracker, router, clock
	c.exit.HandoffState, c.exit.ActiveStates, c.exit.TerminalStates = "Human Review", active, []string{"Done"}
	c.exit.CIProvider, c.exit.SCMAdapter, c.exit.CIFeedback = c.forge, c.forge, cfg

	for _, opt := range opts {
		opt(c)
	}
	return c
}

func (c *holdCycle) configure(change func(*config.CIFeedbackConfig)) {
	change(&c.params.CIFeedback)
	c.exit.CIFeedback = c.params.CIFeedback
}

func (c *holdCycle) setHandoffState(name string) {
	c.params.HandoffState, c.retry.HandoffState, c.exit.HandoffState = name, name, name
}

func withMergeConflictFixes(c *holdCycle) {
	c.params.MergeConflictReactionConfigured, c.exit.MergeConflictReactionConfigured = true, true
}

func (c *holdCycle) startRun() {
	c.state.Running[holdIssueID] = &RunningEntry{
		Identifier: holdIdent,
		StartedAt:  c.now,
		Issue:      candidateIssue(holdIssueID, holdIdent, c.tracker.states[holdIssueID]),
	}
	c.state.Claimed[holdIssueID] = struct{}{}
}

func (c *holdCycle) finishRun(kind WorkerExitKind, pushed string) {
	c.t.Helper()
	writePRSCMMetadata(c.t, c.ws, 50, "acme", "widgets", "feature/x", pushed)
	result := WorkerResult{
		IssueID: holdIssueID, Identifier: holdIdent, ExitKind: kind, WorkspacePath: c.ws,
		HandoffEvidencePolicy:   config.HandoffEvidenceOff,
		HandoffEvidenceBaseline: &workspace.HandoffEvidenceBaseline{Commit: c.forge.mergeStatus.HeadSHA},
	}
	if kind == WorkerExitError {
		result.Error = &domain.AgentError{Kind: domain.ErrTurnRefused}
	}
	HandleWorkerExit(c.state, result, c.exit)
	c.state.TrackerOpsWg.Wait()
}

func (c *holdCycle) endRun(pushed string) {
	c.t.Helper()
	c.startRun()
	c.finishRun(WorkerExitNormal, pushed)
	c.forge.mergeStatus.HeadSHA = pushed
}

func (c *holdCycle) fireFix() {
	c.t.Helper()
	if !c.queued() {
		c.t.Fatalf("RetryAttempts[%s] at %v = none, want a queued fix", holdIssueID, c.now)
	}
	stopRetryTimer(c.state, holdIssueID)
	c.state.RetryAttempts[holdIssueID].scheduledAt = time.Time{}
	HandleRetryTimer(c.state, holdIssueID, c.retry)
	if c.state.Running[holdIssueID] == nil {
		c.t.Fatalf("Running[%s] after the retry timer = none, want a fix run", holdIssueID)
	}
}

func (c *holdCycle) endFix(kind WorkerExitKind, pushed string) {
	c.t.Helper()
	if c.state.Running[holdIssueID] == nil {
		c.fireFix()
	}
	c.finishRun(kind, pushed)
	c.forge.mergeStatus.HeadSHA = pushed
}

func (c *holdCycle) tick(after time.Duration) {
	c.now = c.now.Add(after)
	ReconcileRunningIssues(c.state, c.params)
	c.state.TrackerOpsWg.Wait()
}

func (c *holdCycle) restart() {
	c.t.Helper()
	ctx := c.t.Context()
	c.state.TrackerOpsWg.Wait()
	state := NewState(5000, 4, 0, nil, AgentTotals{})
	log := discardLogger()

	retries, err := c.store.LoadRetryEntriesForRecovery(ctx, c.now.UnixMilli())
	if err != nil {
		c.t.Fatalf("LoadRetryEntriesForRecovery: %v", err)
	}
	PopulateRetries(state, retries, log)
	parked, err := c.store.ListParkedIssues(ctx)
	if err != nil {
		c.t.Fatalf("ListParkedIssues: %v", err)
	}
	PopulateParked(state, parked, log)
	holds, err := c.store.ListHandoffHolds(ctx)
	if err != nil {
		c.t.Fatalf("ListHandoffHolds: %v", err)
	}
	PopulateHandoffHolds(state, holds, log)

	runs, err := c.store.LoadLatestSuccessfulRunsForReactionRecovery(ctx, c.now.Add(-PendingReactionRecoveryLookback), PendingReactionRecoveryMaxCandidates)
	if err != nil {
		c.t.Fatalf("LoadLatestSuccessfulRunsForReactionRecovery: %v", err)
	}
	recovery := PendingReactionRecoveryParams{
		WorkspaceRoot: c.root, TrackerAdapter: c.tracker, HandoffState: c.params.HandoffState,
		TerminalStates: c.params.TerminalStates, CIProvider: c.forge, SCMAdapter: c.forge,
		MergeConflictReactionConfigured: c.params.MergeConflictReactionConfigured,
		RecoveryLookback:                PendingReactionRecoveryLookback,
		MaxCandidates:                   PendingReactionRecoveryMaxCandidates,
		NowFunc:                         c.params.NowFunc, Logger: log, Store: c.store,
	}
	if _, err := RecoverPendingReactions(ctx, state, runs, recovery); err != nil {
		c.t.Fatalf("RecoverPendingReactions: %v", err)
	}
	if _, err := RestoreReactionEscalations(ctx, state, c.store, recovery); err != nil {
		c.t.Fatalf("RestoreReactionEscalations: %v", err)
	}
	c.state = state
}

func (c *holdCycle) issueState() string { return c.tracker.states[holdIssueID] }

func (c *holdCycle) queued() bool { return c.state.RetryAttempts[holdIssueID] != nil }

func (c *holdCycle) labels() []string { return slices.Clone(c.tracker.labels) }

func (c *holdCycle) comments() []string { return slices.Clone(c.tracker.comments) }

func (c *holdCycle) hold() *storage.HandoffHold {
	c.t.Helper()
	holds, err := c.store.ListHandoffHolds(c.t.Context())
	if err != nil {
		c.t.Fatalf("ListHandoffHolds: %v", err)
	}
	for _, hold := range holds {
		if hold.IssueID == holdIssueID {
			return &hold
		}
	}
	return nil
}

func (c *holdCycle) outcome() storage.IssueOutcome {
	c.t.Helper()
	outcomes, err := c.store.IssueOutcomes(c.t.Context(), []string{holdIssueID})
	if err != nil {
		c.t.Fatalf("IssueOutcomes: %v", err)
	}
	return outcomes[holdIssueID]
}

func (c *holdCycle) assertHeld() {
	c.t.Helper()
	if c.hold() == nil || c.issueState() != "In Progress" {
		c.t.Fatalf("at %v: held, state = %v, %q, want true, \"In Progress\" (outcome %+v)", c.now, c.hold() != nil, c.issueState(), c.outcome())
	}
}

func (c *holdCycle) assertHandedOff(state string, reason HandoffHoldReason, labels ...string) {
	c.t.Helper()
	got := c.outcome()
	if c.hold() != nil || c.issueState() != state || got.ChecksReason != string(reason) || !slices.Equal(c.labels(), labels) {
		c.t.Fatalf("at %v: held, state, reason, labels = %v, %q, %q, %v, want false, %q, %q, %v",
			c.now, c.hold() != nil, c.issueState(), got.ChecksReason, c.labels(), state, reason, labels)
	}
}

func (c *holdCycle) assertComment(want string) {
	c.t.Helper()
	if got := c.comments(); len(got) != 1 || !strings.Contains(got[0], want) {
		c.t.Fatalf("comments = %q, want one containing %q", got, want)
	}
}

func TestHandoffHold_OldHead(t *testing.T) {
	t.Parallel()
	c := newHoldCycle(t)
	c.forge.report(oldHead, green())
	c.startRun()
	c.finishRun(WorkerExitNormal, newHead)
	c.tick(time.Second)
	c.tick(90 * time.Second)
	c.assertHeld()

	c.tick(time.Minute)

	c.assertHandedOff("Human Review", HandoffReasonCommitMissing, holdLabel)
	c.assertComment("Commit `b2b2b2b` did not appear on the pull request.")
	if c.forge.checkReads != 0 || c.queued() {
		t.Errorf("checks read for the old head = %d, queued = %v, want 0, false", c.forge.checkReads, c.queued())
	}
}

func TestHandoffHold_Limit(t *testing.T) {
	t.Parallel()

	expiredToken := &domain.CIError{Kind: domain.ErrCIAuth, Message: "bad credentials"}
	outage := &domain.CIError{Kind: domain.ErrCITransport, Message: "connection reset"}
	reads := []struct {
		name   string
		change func(*holdCycle)
		reason HandoffHoldReason
		labels []string
		text   string
	}{
		{"checks that turned green by the limit pass", func(c *holdCycle) { c.forge.report(newHead, green()) }, HandoffReasonPassed, nil, "Every required check passed"},
		{"checks still running", func(*holdCycle) {}, HandoffReasonLimitReached, []string{holdLabel}, "`build` did not pass within 2h on commit `b2b2b2b`."},
		{"expired token", func(c *holdCycle) { c.forge.checkErrs[newHead] = expiredToken }, HandoffReasonLimitReached, []string{holdLabel}, "The checks could not be read within 2h."},
		{"failed pull request read", func(c *holdCycle) { c.forge.mergeErr = outage }, HandoffReasonLimitReached, []string{holdLabel}, "The checks could not be read within 2h."},
	}
	for _, tt := range reads {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newHoldCycle(t)
			c.forge.report(newHead, running())
			c.endRun(newHead)
			c.tick(time.Second)
			tt.change(c)
			if tt.reason != HandoffReasonPassed {
				for range 3 {
					c.tick(30 * time.Minute)
					c.assertHeld()
				}
			}

			c.tick(2 * time.Hour)

			c.assertHandedOff("Human Review", tt.reason, tt.labels...)
			if got := c.outcome().ChecksText; !strings.HasPrefix(got, tt.text) {
				t.Errorf("ChecksText = %q, want prefix %q", got, tt.text)
			}
		})
	}

	t.Run("runs while a fix is queued", func(t *testing.T) {
		t.Parallel()
		c := newHoldCycle(t)
		c.forge.report(newHead, red())
		c.endRun(newHead)
		c.tick(time.Second)
		c.assertHeld()
		if !c.queued() {
			t.Fatalf("queued after a red head = false, want a CI fix")
		}

		c.tick(3 * time.Hour)
		c.tick(time.Minute)

		c.assertHandedOff("Human Review", HandoffReasonLimitReached, holdLabel)
		if c.queued() {
			t.Errorf("queued after the limit = true, want the CI fix canceled")
		}
	})

	fixes := []struct {
		name, pushed string
		restarts     bool
	}{
		{"restarts after a fix that moved the head", fixedHead, true},
		{"does not restart after a fix that pushed nothing", newHead, false},
	}
	for _, tt := range fixes {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newHoldCycle(t)
			c.forge.report(newHead, red())
			c.endRun(newHead)
			c.tick(time.Second)
			c.fireFix()
			c.now = c.now.Add(110 * time.Minute)
			c.forge.report(tt.pushed, running())
			c.endFix(WorkerExitNormal, tt.pushed)

			c.tick(20 * time.Minute)

			if !tt.restarts {
				c.assertHandedOff("Human Review", HandoffReasonLimitReached, holdLabel)
				return
			}
			c.assertHeld()
			c.tick(2 * time.Hour)
			c.assertHandedOff("Human Review", HandoffReasonLimitReached, holdLabel)
		})
	}

	t.Run("a red head stays held until a fix turns it green", func(t *testing.T) {
		t.Parallel()
		c := newHoldCycle(t)
		c.forge.report(newHead, red())
		c.forge.report(fixedHead, green())
		c.endRun(newHead)
		c.tick(time.Second)
		c.assertHeld()
		c.endFix(WorkerExitNormal, fixedHead)
		c.assertHeld()

		c.tick(10 * time.Minute)

		c.assertHandedOff("Human Review", HandoffReasonPassed)
		if want := []string{"transition Human Review"}; !slices.Equal(c.tracker.writes, want) || len(c.comments()) != 0 {
			t.Errorf("tracker writes, comments = %v, %q, want %v, none", c.tracker.writes, c.comments(), want)
		}
	})

	for name, gate := range map[string]string{"no gate": "", "a skipped pipeline's success": "success"} {
		t.Run("a head with no checks and "+name+" hands off after the grace period", func(t *testing.T) {
			t.Parallel()
			c := newHoldCycle(t)
			c.forge.emptyGate = gate
			c.endRun(fixedHead)
			c.tick(time.Second)
			c.assertHeld()

			c.tick(3 * time.Minute)

			c.assertHandedOff("Human Review", HandoffReasonNoChecks)
		})
	}
}

func TestHandoffHold_Ends(t *testing.T) {
	t.Parallel()

	conflicting := func(c *holdCycle) { c.forge.mergeStatus.Mergeability = domain.MergeabilityDirty }
	passed := func(c *holdCycle) { c.assertHandedOff("Human Review", HandoffReasonPassed) }
	fixThatPushesNothing := func(baseline, head string) func(*holdCycle) {
		return func(c *holdCycle) {
			c.forge.report(fixedHead, red())
			c.forge.mergeStatus.HeadSHA = fixedHead
			c.tick(time.Second)
			c.fireFix()
			if head != "" {
				runGit(c.t, c.ws, "init")
				if err := os.WriteFile(filepath.Join(c.ws, ".git", "HEAD"), []byte(head+"\n"), 0o600); err != nil {
					c.t.Fatalf("detach HEAD: %v", err)
				}
			}
			c.forge.mergeStatus.HeadSHA = baseline
			c.finishRun(WorkerExitNormal, newHead)
			c.forge.mergeStatus.HeadSHA = fixedHead
			c.forge.report(fixedHead, green())
			c.tick(3 * time.Minute)
			c.tick(3 * time.Minute)
		}
	}
	tests := []struct {
		name string
		opts []func(*holdCycle)
		act  func(*holdCycle)
		want func(*holdCycle)
	}{
		{
			name: "deleted issue loses its record",
			act: func(c *holdCycle) {
				delete(c.tracker.states, holdIssueID)
				c.tick(time.Minute)
			},
			want: func(c *holdCycle) {
				if c.hold() != nil || len(c.tracker.writes) != 0 {
					c.t.Errorf("held, tracker writes = %v, %v, want false, none", c.hold() != nil, c.tracker.writes)
				}
			},
		},
		{
			name: "unread required list with no fix left",
			opts: []func(*holdCycle){func(c *holdCycle) {
				c.configure(func(cfg *config.CIFeedbackConfig) { cfg.MaxRetries = 0 })
			}},
			act: func(c *holdCycle) {
				optional := red()
				optional.Required = false
				c.forge.checks[newHead] = domain.PullRequestChecks{Result: domain.CIResult{CheckRuns: []domain.CheckRun{optional}}, RequiredUnread: true}
				c.tick(time.Second)
			},
			want: func(c *holdCycle) {
				c.assertHandedOff("Human Review", HandoffReasonFixesUsedUp, holdLabel)
				c.assertComment("`build` did not pass on commit `b2b2b2b`. The list of required checks could not be read, so every check counts as required.")
			},
		},
		{
			name: "renamed handoff state",
			act: func(c *holdCycle) {
				c.forge.report(newHead, green())
				c.setHandoffState("In Review")
				c.tick(time.Second)
			},
			want: func(c *holdCycle) { c.assertHandedOff("In Review", HandoffReasonPassed) },
		},
		{
			name: "conflict with merge-conflict fixes off",
			act: func(c *holdCycle) {
				conflicting(c)
				c.tick(time.Second)
				c.assertHeld()
				c.tick(3 * time.Minute)
			},
			want: func(c *holdCycle) {
				c.assertHandedOff("Human Review", HandoffReasonMergeConflict, holdLabel)
				c.assertComment("A merge conflict keeps the checks from starting on commit `b2b2b2b`.")
			},
		},
		{
			name: "conflict with a rebase left",
			opts: []func(*holdCycle){withMergeConflictFixes},
			act: func(c *holdCycle) {
				conflicting(c)
				c.tick(time.Second)
				c.endFix(WorkerExitNormal, newHead)
				c.tick(time.Second)
				c.tick(3 * time.Minute)
			},
			want: func(c *holdCycle) {
				c.assertHeld()
				if len(c.tracker.writes) != 0 || !c.queued() {
					c.t.Errorf("tracker writes, queued = %v, %v, want none, the next rebase", c.tracker.writes, c.queued())
				}
			},
		},
		{
			name: "conflict after the last rebase pushed nothing",
			opts: []func(*holdCycle){withMergeConflictFixes, func(c *holdCycle) {
				c.params.MergeConflictConfig.MaxRetries = 1
				c.params.MergeConflictConfig.EscalationLabel = "rebase-stuck"
			}},
			act: func(c *holdCycle) {
				conflicting(c)
				c.tick(time.Second)
				c.endFix(WorkerExitNormal, newHead)
				c.tick(3 * time.Minute)
				c.tick(10 * time.Minute)
			},
			want: func(c *holdCycle) {
				c.assertHandedOff("Human Review", HandoffReasonMergeConflict, "rebase-stuck", holdLabel)
			},
		},
		{
			name: "switched off",
			act: func(c *holdCycle) {
				c.forge.report(newHead, red())
				c.configure(func(cfg *config.CIFeedbackConfig) { cfg.HoldHandoff = false })
				c.tick(time.Second)
			},
			want: func(c *holdCycle) {
				c.assertHandedOff("Human Review", HandoffReasonSwitchedOff)
				if len(c.comments()) != 0 {
					c.t.Errorf("comments = %q, want none", c.comments())
				}
			},
		},
		{
			name: "blocked label command keeps the hold",
			act: func(c *holdCycle) {
				c.startRun()
				c.state.Running[holdIssueID].ReactionKind = ReactionKindLabelFix
				HandleWorkerExit(c.state, WorkerResult{IssueID: holdIssueID, Identifier: holdIdent, ExitKind: WorkerExitNormal,
					SoftStop: true, SoftStopReason: string(workspace.StatusBlocked)}, c.exit)
			},
			want: (*holdCycle).assertHeld,
		},
		{
			name: "commit of a label fix is waited for",
			act: func(c *holdCycle) {
				c.forge.report(newHead, green())
				c.startRun()
				c.state.Running[holdIssueID].ReactionKind = ReactionKindLabelFix
				c.finishRun(WorkerExitNormal, fixedHead)
				c.tick(time.Second)
			},
			want: (*holdCycle).assertHeld,
		},
		{
			name: "commit that a label review left checked out is no push",
			act: func(c *holdCycle) {
				c.forge.report(newHead, running())
				c.startRun()
				c.state.Running[holdIssueID].ReactionKind = ReactionKindLabelReview
				c.finishRun(WorkerExitNormal, fixedHead)
				c.tick(time.Second)
				c.tick(3 * time.Minute)
			},
			want: (*holdCycle).assertHeld,
		},
		{
			name: "fix that pushed nothing in a workspace behind the pull request",
			act:  fixThatPushesNothing(newHead, ""),
			want: passed,
		},
		{
			name: "fix that pulled the head and left an older sha",
			act:  fixThatPushesNothing(oldHead, strings.Repeat("c3", 20)),
			want: passed,
		},
		{
			name: "fix in a reset workspace that left an older sha",
			act:  fixThatPushesNothing(oldHead, strings.Repeat("a1", 20)),
			want: passed,
		},
		{
			name: "run that pushes nothing keeps the commit that never showed",
			act: func(c *holdCycle) {
				c.forge.report(newHead, green())
				c.startRun()
				c.finishRun(WorkerExitError, fixedHead)
				c.startRun()
				c.finishRun(WorkerExitNormal, newHead)
				c.tick(time.Second)
				c.tick(3 * time.Minute)
			},
			want: func(c *holdCycle) { c.assertHandedOff("Human Review", HandoffReasonCommitMissing, holdLabel) },
		},
		{
			name: "required check that the token never saw",
			act: func(c *holdCycle) {
				c.forge.checks[newHead] = domain.PullRequestChecks{Result: domain.CIResult{CheckRuns: []domain.CheckRun{green()}},
					Total: domain.ChecksTotalPassed, MissingRequired: []string{"lint"}}
				c.tick(time.Second)
				c.tick(3 * time.Minute)
			},
			want: func(c *holdCycle) { c.assertHandedOff("Human Review", HandoffReasonOtherAppsUnreadable) },
		},
		{
			name: "failed aggregate behind a required check the token never saw",
			act: func(c *holdCycle) {
				c.forge.checks[newHead] = domain.PullRequestChecks{Result: domain.CIResult{CheckRuns: []domain.CheckRun{green()}},
					Total: domain.ChecksTotalFailed, MissingRequired: []string{"lint"}}
				c.tick(time.Second)
				c.tick(3 * time.Minute)
			},
			want: func(c *holdCycle) { c.assertHandedOff("Human Review", HandoffReasonOtherAppFailed, holdLabel) },
		},
		{
			name: "holding exit drops the stall retry of a fix",
			act: func(c *holdCycle) {
				c.startRun()
				c.state.Running[holdIssueID].ReactionKind = ReactionKindCI
				ScheduleRetry(c.state, ScheduleRetryParams{IssueID: holdIssueID, ReactionKind: ReactionKindCI, Trigger: triggerStall, DelayMS: 60_000}, func(string) {})
				c.finishRun(WorkerExitNormal, newHead)
			},
			want: (*holdCycle).assertNoRun,
		},
		{
			name: "holding exit drops the retry of a stalled run",
			act: func(c *holdCycle) {
				c.startRun()
				ScheduleRetry(c.state, ScheduleRetryParams{IssueID: holdIssueID, DelayMS: 60_000}, func(string) {})
				c.finishRun(WorkerExitNormal, newHead)
			},
			want: (*holdCycle).assertNoRun,
		},
		{
			name: "watch window is measured from the handoff",
			opts: []func(*holdCycle){func(c *holdCycle) { c.params.CIWatchWindow = time.Hour }},
			act: func(c *holdCycle) {
				c.forge.report(newHead, running())
				c.tick(time.Second)
				c.tick(90 * time.Minute)
				c.forge.report(newHead, green())
				c.tick(10 * time.Minute)
				c.tick(10 * time.Minute)
			},
			want: func(c *holdCycle) {
				c.assertHandedOff("Human Review", HandoffReasonPassed)
				if c.state.PendingReactions[ReactionKey(holdIssueID, ReactionKindCI)] == nil {
					c.t.Errorf("ci watch ten minutes after the handoff = none, want it kept")
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newHoldCycle(t, tt.opts...)
			c.endRun(newHead)

			tt.act(c)

			tt.want(c)
		})
	}
}
