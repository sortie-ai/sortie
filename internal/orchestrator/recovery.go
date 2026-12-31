package orchestrator

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/logging"
	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/workspace"
)

// PopulateRetries loads persisted retry entries into state maps without
// starting timers. Each entry is stored in [State.RetryAttempts] with
// TimerHandle == nil and its computed remaining delay preserved in
// scheduledDelayMS for later activation. The issue is marked as Claimed
// to prevent double-dispatch on the first poll tick.
//
// Legacy rows persisted before dispatch rule routing was added carry
// an empty AgentKind. The orchestrator treats the empty value as the
// workflow-wide default during retry dispatch; a one-shot audit log
// records each legacy row so operators can correlate the routing
// decision with run history.
//
// Must be called before [NewOrchestrator] so the retry timer channel
// buffer can be sized to accommodate immediate-fire entries.
func PopulateRetries(state *State, entries []storage.PendingRetry, log *slog.Logger) {
	if log == nil {
		log = slog.Default()
	}
	for _, pending := range entries {
		e := pending.Entry

		var errStr string
		if e.Error != nil {
			errStr = *e.Error
		}

		var sessionID string
		if e.SessionID != nil {
			sessionID = *e.SessionID
		}

		lineage := StageLineage{
			PreviousRule:    e.StagePrevious,
			PreviousOutcome: e.StagePreviousOutcome,
			ChainID:         e.ChainID,
			DispatchedAt:    parseDispatchedAt(e.DispatchedAt),
		}
		state.RetryAttempts[e.IssueID] = &RetryEntry{
			IssueID:    e.IssueID,
			Identifier: e.Identifier,
			DisplayID:  e.DisplayID,
			IssueIdentity: IssueIdentity{
				Title:     e.IssueTitle,
				URL:       e.IssueURL,
				IssueType: e.IssueType,
				Labels:    slices.Clone(e.IssueLabels),
				State:     e.IssueState,
			},
			SessionID:        sessionID,
			Attempt:          e.Attempt,
			DueAtMS:          e.DueAtMs,
			Error:            errStr,
			RuleName:         e.RuleName,
			StageLineage:     lineage,
			TemplateID:       e.TemplateID,
			AgentKind:        e.AgentKind,
			ConfiguredModel:  e.ConfiguredModel,
			Trigger:          e.Trigger,
			OriginTrigger:    e.OriginTrigger,
			scheduledDelayMS: pending.RemainingMs,

			UsageLimitNotified: e.UsageLimitNotified,
		}
		state.Claimed[e.IssueID] = struct{}{}

		if e.AgentKind == "" {
			log.Info("rehydrated legacy retry entry without agent kind",
				slog.String("recovery", "legacy_retry_default_agent"),
				slog.String("issue_id", e.IssueID),
			)
		}
	}
}

// PopulateUsageLimitHolds loads persisted usage-limit holds into the state.
// An expired hold loads and stays inert until a refusal replaces it or a
// run started after it clears it.
func PopulateUsageLimitHolds(state *State, holds []storage.UsageLimitHold) {
	for _, hold := range holds {
		key := UsageLimitHoldKey{AgentKind: hold.AgentKind, ModelOnly: hold.ModelOnly, Model: hold.Model}
		state.UsageLimitHolds[key] = UsageLimitHold{
			ResetsAt: time.UnixMilli(hold.ResetsAtMs).UTC(),
			Since:    time.UnixMilli(hold.HeldSinceMs).UTC(),
		}
	}
}

// PopulateHandoffHolds loads the persisted handoff holds into the state.
// Called during startup recovery, before the event loop starts and before
// [RecoverPendingReactions].
func PopulateHandoffHolds(state *State, rows []storage.HandoffHold, log *slog.Logger) {
	if log == nil {
		log = slog.Default()
	}
	if state.HandoffHolds == nil {
		state.HandoffHolds = make(map[string]*HandoffHoldEntry, len(rows))
	}
	for _, row := range rows {
		if row.IssueID == "" || row.Condition != handoffHoldCondition {
			log.Warn("skipping malformed handoff hold record", slog.String("issue_id", row.IssueID))
			continue
		}
		state.HandoffHolds[row.IssueID] = &HandoffHoldEntry{Record: row}
	}
}

// PendingReactionRecoveryLookback is the maximum age of a run_history row or
// SCM activity timestamp considered eligible for pending reaction recovery on
// startup.
const PendingReactionRecoveryLookback = 30 * 24 * time.Hour

// PendingReactionRecoveryMaxCandidates is the maximum number of unique issues
// considered for pending reaction recovery in a single startup pass.
const PendingReactionRecoveryMaxCandidates = 200

// PendingReactionRecoveryParams holds all inputs for [RecoverPendingReactions].
type PendingReactionRecoveryParams struct {
	Store                             ReconcileStore // nil keeps every stored mark in force
	WorkspaceRoot                     string
	TrackerAdapter                    domain.TrackerAdapter
	HandoffState                      string
	TerminalStates                    []string
	CIProvider                        domain.CIStatusProvider
	SCMAdapter                        domain.SCMAdapter
	AutoMergeReactionConfigured       bool
	ReviewReactionConfigured          bool
	BotReviewReactionConfigured       bool
	MergeConflictReactionConfigured   bool
	LabelReviewReactionConfigured     bool
	LabelFixReactionConfigured        bool
	MergeCompletionReactionConfigured bool
	RecoveryLookback                  time.Duration
	MaxCandidates                     int
	NowFunc                           func() time.Time
	Logger                            *slog.Logger
}

// PendingReactionRecoveryResult reports outcome counts from a single
// [RecoverPendingReactions] call.
type PendingReactionRecoveryResult struct {
	Candidates               int
	CapSkipped               int
	StateChecked             int
	ReviewRecovered          int
	CIRecovered              int
	AutoMergeRecovered       int
	BotReviewRecovered       int
	MergeConflictRecovered   int
	LabelReviewRecovered     int
	LabelFixRecovered        int
	MergeCompletionRecovered int
	StaleSkipped             int
	Skipped                  int
}

// RecoverPendingReactions reconstructs runtime pending reaction entries from
// persisted run history, tracker state, and workspace SCM metadata. Startup
// calls it before the orchestrator event loop starts; a retry after a failed
// startup pass calls it on the event loop.
//
// Recovery is best-effort: per-candidate invalid data is skipped, while a
// tracker state fetch failure aborts the pass and returns a zero result with
// the fetch error, leaving state untouched so the pass can run again
// (see [OrchestratorParams.PendingReactionRecovery]). A pass skips every kind
// already watched and every issue running, retry-queued, or claimed.
func RecoverPendingReactions(ctx context.Context, state *State, runs []storage.RunHistory, params PendingReactionRecoveryParams) (PendingReactionRecoveryResult, error) {
	if params.HandoffState == "" || (params.SCMAdapter == nil && params.CIProvider == nil && !params.AutoMergeReactionConfigured) {
		return PendingReactionRecoveryResult{}, nil
	}
	if err := ctx.Err(); err != nil {
		return PendingReactionRecoveryResult{}, err
	}

	log := params.Logger
	if log == nil {
		log = slog.Default()
	}

	now := time.Now().UTC()
	if params.NowFunc != nil {
		now = params.NowFunc().UTC()
	}
	lookback := params.RecoveryLookback
	if lookback <= 0 {
		lookback = PendingReactionRecoveryLookback
	}
	if lookback > PendingReactionRecoveryLookback {
		lookback = PendingReactionRecoveryLookback
	}
	cutoff := now.Add(-lookback)

	maxCandidates := params.MaxCandidates
	if maxCandidates <= 0 {
		maxCandidates = PendingReactionRecoveryMaxCandidates
	}
	if maxCandidates > PendingReactionRecoveryMaxCandidates {
		maxCandidates = PendingReactionRecoveryMaxCandidates
	}

	outcome := PendingReactionRecoveryResult{Candidates: len(runs)}
	eligibleRuns := filterReactionRecoveryRuns(state, runs, &outcome)
	if len(eligibleRuns) > maxCandidates {
		outcome.CapSkipped = len(eligibleRuns) - maxCandidates
		eligibleRuns = eligibleRuns[:maxCandidates]
	}

	validRuns, issueIDs := validReactionRecoveryRuns(eligibleRuns, log, &outcome)
	if len(validRuns) == 0 {
		return outcome, nil
	}

	statesByID, err := params.TrackerAdapter.FetchIssueStatesByIDs(ctx, issueIDs)
	if err != nil {
		return PendingReactionRecoveryResult{}, fmt.Errorf("fetch pending reaction recovery issue states: %w", err)
	}
	outcome.StateChecked = len(issueIDs)

	params.Logger = log
	terminalSet := stateSet(params.TerminalStates)
	if state.PendingReactions == nil {
		state.PendingReactions = make(map[string]*PendingReaction)
	}

	for _, run := range validRuns {
		if err := ctx.Err(); err != nil {
			return PendingReactionRecoveryResult{}, err
		}

		stateName, ok := statesByID[run.IssueID]
		if !ok {
			outcome.Skipped++
			continue
		}
		if _, terminal := terminalSet[strings.ToLower(stateName)]; terminal {
			outcome.Skipped++
			continue
		}
		if !handoffHeld(state, run.IssueID) && !strings.EqualFold(stateName, params.HandoffState) {
			outcome.Skipped++
			continue
		}

		pathResult, err := workspace.ComputePath(params.WorkspaceRoot, run.Identifier)
		if err != nil {
			warnReactionRecoverySkip(log, run, "workspace path", slog.Any("error", err))
			outcome.Skipped++
			continue
		}

		meta := workspace.ReadSCMMetadata(pathResult.Path, log)
		if meta == (domain.SCMMetadata{}) {
			outcome.Skipped++
			continue
		}
		if !freshReactionRecoveryActivity(run, meta, cutoff) {
			outcome.StaleSkipped++
			continue
		}

		if recoverPendingReactionKinds(ctx, state, run, meta, now, params, &outcome) == 0 {
			outcome.Skipped++
		}
	}

	return outcome, nil
}

func filterReactionRecoveryRuns(state *State, runs []storage.RunHistory, outcome *PendingReactionRecoveryResult) []storage.RunHistory {
	eligibleRuns := make([]storage.RunHistory, 0, len(runs))
	for _, run := range runs {
		if _, exists := state.Running[run.IssueID]; exists {
			outcome.Skipped++
			continue
		}
		if _, exists := state.RetryAttempts[run.IssueID]; exists {
			outcome.Skipped++
			continue
		}
		if _, exists := state.Claimed[run.IssueID]; exists {
			outcome.Skipped++
			continue
		}
		eligibleRuns = append(eligibleRuns, run)
	}
	return eligibleRuns
}

func validReactionRecoveryRuns(runs []storage.RunHistory, log *slog.Logger, outcome *PendingReactionRecoveryResult) ([]storage.RunHistory, []string) {
	validRuns := make([]storage.RunHistory, 0, len(runs))
	issueIDs := make([]string, 0, len(runs))
	seen := make(map[string]struct{}, len(runs))

	for _, run := range runs {
		switch {
		case run.IssueID == "":
			warnReactionRecoverySkip(log, run, "missing issue id")
			outcome.Skipped++
			continue
		case run.Identifier == "":
			warnReactionRecoverySkip(log, run, "missing identifier")
			outcome.Skipped++
			continue
		case run.Workspace == "":
			warnReactionRecoverySkip(log, run, "missing workspace")
			outcome.Skipped++
			continue
		case run.Attempt <= 0:
			warnReactionRecoverySkip(log, run, "invalid attempt", slog.Int("attempt", run.Attempt))
			outcome.Skipped++
			continue
		}

		validRuns = append(validRuns, run)
		if _, exists := seen[run.IssueID]; exists {
			continue
		}
		seen[run.IssueID] = struct{}{}
		issueIDs = append(issueIDs, run.IssueID)
	}

	return validRuns, issueIDs
}

// stageLineageOf returns the lineage frozen with the dispatch that wrote
// run.
func stageLineageOf(run storage.RunHistory) StageLineage {
	return StageLineage{
		PreviousRule:    run.StagePrevious,
		PreviousOutcome: run.StagePreviousOutcome,
		ChainID:         run.ChainID,
		DispatchedAt:    parseDispatchedAt(run.DispatchedAt),
	}
}

// issueIdentityOfRun returns the identity run recorded at dispatch: a title
// and link with nil Labels, because run history keeps no other fact.
func issueIdentityOfRun(run storage.RunHistory) IssueIdentity {
	return IssueIdentity{Title: run.IssueTitle, URL: run.IssueURL}
}

func recoverPendingReactionKinds(
	ctx context.Context,
	state *State,
	run storage.RunHistory,
	meta domain.SCMMetadata,
	now time.Time,
	params PendingReactionRecoveryParams,
	outcome *PendingReactionRecoveryResult,
) int {
	pr := metadataPullRequest(meta)
	pr.HeadSHA = meta.SHA
	held := handoffHeld(state, run.IssueID)
	added := 0

	for _, kind := range watchedKinds {
		rule := reactionKinds[kind].watch
		if held && rule.restart == leftToHold {
			continue
		}
		key := ReactionKey(run.IssueID, kind)
		if _, exists := state.PendingReactions[key]; exists {
			continue
		}
		watch := buildWatch(kind, params, func() pullRequestRef { return pr }, recoveredRun(run, now))
		if watch == nil {
			continue
		}
		state.PendingReactions[key] = watch
		*rule.recovered(outcome)++
		added++
		endRestartedFix(ctx, state, params.Store, run.IssueID, kind, now, logging.WithIssue(params.Logger, run.IssueID, run.Identifier))
	}

	return added
}

// endRestartedFix treats a dispatched subject of a fix kind as that of an ended
// fix, because no run outlives the process that started it.
func endRestartedFix(ctx context.Context, state *State, store ReconcileStore, issueID, kind string, now time.Time, log *slog.Logger) {
	key := ReactionKey(issueID, kind)
	if _, ended := state.FixEnds[key]; ended || store == nil || !isFixKind(kind) {
		return
	}
	// A person who moved the issue before its checks passed marked this commit
	// so that no fix pulls the issue back.
	var answered string
	if kind == ReactionKindCI {
		outcomes, err := store.IssueOutcomes(ctx, []string{issueID})
		if err != nil {
			log.Warn("failed to read the outcome of a recovered issue", slog.Any("error", err))
			return
		}
		answered = outcomes[issueID].AnsweredCommit
	}

	subject, dispatched, err := store.GetReactionFingerprint(ctx, issueID, kind)
	if err != nil {
		log.Warn("failed to read the fingerprint of an ended fix", slog.String("reaction_kind", kind), slog.Any("error", err))
		state.FixEnds[key] = fixEnd{at: now}
		return
	}
	if !dispatched || sameCommit(subject, answered) {
		return
	}
	// A subject that triage handled never had a run to end.
	disposition, _, err := store.LatestReactionTriageDisposition(ctx, issueID, kind, subject)
	if err != nil {
		log.Warn("failed to read the triage outcome of an ended fix", slog.String("reaction_kind", kind), slog.Any("error", err))
	}
	if disposition != string(TriageHandled) {
		state.FixEnds[key] = fixEnd{at: now, subject: subject}
	}
}

// reactionKindConfigured reports whether params carries what it takes to
// watch a pull request under the kind.
func reactionKindConfigured(params PendingReactionRecoveryParams, kind string) bool {
	spec, known := reactionKinds[kind]
	return known && spec.watch.configured(params)
}

// recoveredPendingReaction builds the entry startup rebuilds for a pull
// request, whether or not the kind could be watched anew.
func recoveredPendingReaction(run storage.RunHistory, kind string, pr pullRequestRef, now time.Time) *PendingReaction {
	return watchOfKind(kind, pr, recoveredRun(run, now))
}

// recoveredRun returns what every watch restored from run carries.
// HeadRecordedAt stays zero: a head recorded by a previous process cannot
// bound this process's attribution query, so the first pass after a restart
// records a baseline and classifies it unknown rather than resetting a
// counter against a boundary this process never observed.
func recoveredRun(run storage.RunHistory, now time.Time) PendingReaction {
	return PendingReaction{
		IssueID:    run.IssueID,
		Identifier: run.Identifier,
		DisplayID:  run.DisplayID,
		Attempt:    run.Attempt,
		CreatedAt:  now,

		AgentKind:       run.AgentAdapter,
		RuleName:        run.RuleName,
		StageLineage:    stageLineageOf(run),
		ConfiguredModel: run.ConfiguredModel,
		TemplateID:      run.TemplateID,

		IssueIdentity: issueIdentityOfRun(run),
	}
}

func freshReactionRecoveryActivity(run storage.RunHistory, meta domain.SCMMetadata, cutoff time.Time) bool {
	activity := meta.PushedAt
	if activity == "" {
		activity = run.CompletedAt
	}
	parsed, err := time.Parse(time.RFC3339, activity)
	if err != nil {
		return false
	}
	return !parsed.UTC().Before(cutoff)
}

func warnReactionRecoverySkip(log *slog.Logger, run storage.RunHistory, reason string, attrs ...slog.Attr) {
	entryLog := logging.WithIssue(log, run.IssueID, run.Identifier)
	logAttrs := []any{
		slog.Int64("run_history_id", run.ID),
		slog.String("reason", reason),
	}
	for _, attr := range attrs {
		logAttrs = append(logAttrs, attr)
	}
	entryLog.Warn("skipped pending reaction recovery candidate", logAttrs...)
}
