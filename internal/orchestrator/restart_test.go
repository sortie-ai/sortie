package orchestrator

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/storage/sqlite"
	"github.com/sortie-ai/sortie/internal/workspace"
)

var recordedRestartChanges = map[string]string{
	"first lost watch ci":               "the hold pass creates the ci watch of a held issue on its first tick",
	"first lost watch merge-completion": "a held issue is not handed over yet, so the hold starts this watch",
	"fix lost queued watch own":         "a fix retry is not persisted, so its watch comes back unqueued",
	"fix lost retry error own":          "a fix retry is not persisted; the stored mark brings the fix back",
	"fix lost issue claim":              "the claim belonged to the retry that is not persisted",
	"fix lost tries own":                "tries start at zero after a restart",
	"fix gained watch":                  "a restart rebuilds every watch of a handed-off issue; this run's state held only its own",
}

func loadRows[R any](rows R, err error) R {
	if err != nil {
		panic(err)
	}
	return rows
}

func restarted(t *testing.T, store *sqlite.Store, issueState string, failedReads int, now time.Time, params PendingReactionRecoveryParams) *State {
	t.Helper()
	ctx, state, log := t.Context(), NewState(5000, 4, 0, nil, AgentTotals{}), discardLogger()
	params.Store, params.HandoffState, params.Logger, params.NowFunc = store, "Human Review", log, func() time.Time { return now }
	params.TrackerAdapter = &mockTrackerAdapter{fetchStatesFn: func(_ context.Context, ids []string) (map[string]string, error) {
		if failedReads > 0 {
			failedReads--
			return nil, errors.New("tracker unreachable")
		}
		return map[string]string{ids[0]: issueState}, nil
	}}
	PopulateRetries(state, loadRows(store.LoadRetryEntriesForRecovery(ctx, now.UnixMilli())), log)
	PopulateUsageLimitHolds(state, loadRows(store.LoadUsageLimitHolds(ctx)))
	PopulateParked(state, loadRows(store.ListParkedIssues(ctx)), log)
	PopulateHandoffHolds(state, loadRows(store.ListHandoffHolds(ctx)), log)
	PopulateStageHops(state, loadRows(store.ListStageHops(ctx)), log)
	PopulateBudgetHoldNotices(state, loadRows(store.ListBudgetHoldNotices(ctx)), log)
	PopulateAttentionAcknowledgements(state, loadRows(store.ListAttentionAcknowledgements(ctx)), log)
	runs := loadRows(store.LoadLatestSuccessfulRunsForReactionRecovery(ctx, now.Add(-24*time.Hour), PendingReactionRecoveryMaxCandidates))
	_, failed := RecoverPendingReactions(ctx, state, runs, params)
	loadRows(RestoreReactionEscalations(ctx, state, store, params))
	if failed != nil {
		loadRows(RecoverPendingReactions(ctx, state, runs, params))
	}
	return state
}

func factsOf(state *State, run string) map[string]bool {
	facts := map[string]bool{}
	add := func(what, kind string) {
		if kind == run {
			kind = "own"
		}
		facts[what+" "+kind] = true
	}
	for _, watch := range state.PendingReactions {
		add("watch", watch.Kind)
		if watch.escalationStands() {
			add("escalation", watch.Kind)
		}
	}
	for _, watch := range state.QueuedWatches {
		add("queued watch", watch.Kind)
	}
	for _, retry := range state.RetryAttempts {
		add("retry "+retry.Trigger, retry.ReactionKind)
	}
	for _, parked := range state.Parked {
		add("park", parked.Reason)
	}
	if state.ReactionAttempts[ReactionKey("RX", run)] > 0 {
		add("tries", run)
	}
	for range state.Claimed {
		add("issue", "claim")
	}
	for range state.HandoffHolds {
		add("handoff", "hold")
	}
	for range state.UsageLimitHolds {
		add("usage", "hold")
	}
	return facts
}

func TestRestartKeepsWhatRunEndsLeave(t *testing.T) {
	t.Parallel()
	got := map[string][]string{}
	for _, run := range append([]string{"first"}, fixKinds...) {
		for _, end := range runEnds(t) {
			store, root, ctx := openParkStore(t), t.TempDir(), t.Context()
			if run != "first" {
				loadRows(store.AppendRunHistory(ctx, storage.RunHistory{IssueID: "RX", Identifier: "RX", AgentAdapter: "mock", Status: "succeeded", Workspace: root, Attempt: 1, CompletedAt: reviewBaseTime.Add(-time.Hour).Format(time.RFC3339)}))
			}
			state := endRun(t, store, run, end)
			writePRSCMMetadata(t, loadRows(workspace.ComputePath(root, "RX")).Path, 7, "corp", "api", "feature/RX", "beef")
			if run != "first" {
				state.ReactionAttempts[ReactionKey("RX", run)] = 1
			} else if end.name == "needs-human-review" {
				escalated := state.PendingReactions[ReactionKey("RX", ReactionKindMergeConflict)]
				escalated.EscalatedAt, state.HandoffHolds = reviewBaseTime, map[string]*HandoffHoldEntry{"RX": {}}
				if err := errors.Join(store.SaveReactionEscalation(ctx, storage.ReactionEscalation{IssueID: "RX", Kind: escalated.Kind, EscalatedAt: &escalated.EscalatedAt}),
					store.SaveHandoffHold(ctx, storage.HandoffHold{IssueID: "RX", Condition: handoffHoldCondition})); err != nil {
					t.Fatalf("seeding an escalation and a hold: %v", err)
				}
			}
			issueState := "In Progress"
			if run != "first" || len(state.PendingReactions) > 0 {
				issueState = "Human Review"
			}
			params := PendingReactionRecoveryParams{
				WorkspaceRoot: root, CIProvider: &ciProviderStubExit{}, SCMAdapter: &scmAdapterStubExit{},
				ReviewReactionConfigured: true, BotReviewReactionConfigured: true, MergeConflictReactionConfigured: true, AutoMergeReactionConfigured: true,
				LabelReviewReactionConfigured: true, LabelFixReactionConfigured: true, MergeCompletionReactionConfigured: true,
			}
			before, after := factsOf(state, run), factsOf(restarted(t, store, issueState, 0, reviewBaseTime, params), run)
			if retried := factsOf(restarted(t, store, issueState, 1, reviewBaseTime, params), run); !maps.Equal(retried, after) {
				t.Errorf("a %s run ending %q: restart after a failed tracker read leaves %v, want %v", run, end.name, retried, after)
			}
			group := "fix"
			if run == "first" {
				group = run
			}
			for verb, pair := range map[string][2]map[string]bool{"lost": {before, after}, "gained": {after, before}} {
				for fact := range pair[0] {
					if pair[1][fact] {
						continue
					}
					if verb == "gained" && strings.HasPrefix(fact, "watch ") {
						fact = "watch"
					}
					if change := group + " " + verb + " " + fact; !slices.Contains(got[change], end.name) {
						got[change] = append(got[change], end.name)
					}
				}
			}
		}
	}
	for _, change := range slices.Sorted(maps.Keys(got)) {
		if recordedRestartChanges[change] == "" {
			t.Errorf("a restart changes state with no recorded reason: %q after %v", change, got[change])
		}
	}
	for change := range recordedRestartChanges {
		if got[change] == nil {
			t.Errorf("recorded restart change %q no longer happens", change)
		}
	}
}

func TestRestartStartsOnlyTheInterruptedFix(t *testing.T) {
	t.Parallel()
	for kind, want := range map[string]bool{ReactionKindMergeConflict: true, ReactionKindCI: true, ReactionKindReview: false} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			c, root, identifier := newFixCycle(t, kind), t.TempDir(), fixIssueID+"-ident"
			c.ws = loadRows(workspace.ComputePath(root, identifier)).Path
			pr, store := pullRequestOf(c.watch()), c.params.Store.(*sqlite.Store)
			writePRSCMMetadata(t, c.ws, pr.Number, pr.Owner, pr.Repo, "feature/x", "head-1")
			loadRows(store.AppendRunHistory(t.Context(), storage.RunHistory{IssueID: fixIssueID, Identifier: identifier, AgentAdapter: "mock", Status: "succeeded", Workspace: c.ws, Attempt: 1, CompletedAt: c.now.Format(time.RFC3339)}))
			c.pass(2 * time.Minute)
			c.fire()
			if !want {
				HandleWorkerExit(c.state, WorkerResult{IssueID: fixIssueID, Identifier: identifier, WorkspacePath: c.ws, ExitKind: WorkerExitNormal, HandedOffComments: map[string][]string{kind: {"900"}}}, c.exit)
			}
			params := c.exit.watchSources()
			params.WorkspaceRoot = root

			c.state = restarted(t, store, "Human Review", 0, c.now, params)

			if got := c.watch().Kind; got != kind {
				t.Fatalf("recovered watch = %q, want %q", got, kind)
			}
			for range 5 {
				if !c.queued() {
					c.pass(2 * time.Minute)
				}
			}
			if c.queued() != want {
				t.Errorf("%s fix queued after restart = %t, want %t", kind, c.queued(), want)
			}
		})
	}
}
