package orchestrator

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/logging"
	"github.com/sortie-ai/sortie/internal/notify/route"
	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/wording"
	"github.com/sortie-ai/sortie/internal/workspace"
)

const (
	handoffHoldCondition = "ci"
	handoffHoldTarget    = "handoff"
)

// unparkTriggerHandedOff lifts a park without a person's release: the hold of
// the issue has written the handoff.
const unparkTriggerHandedOff = "handed_off"

// HandoffHoldReason is why a handoff hold ends.
type HandoffHoldReason string

// The reasons a handoff hold ends with. Their values are stored and served.
const (
	HandoffReasonPassed              HandoffHoldReason = "passed"
	HandoffReasonNoChecks            HandoffHoldReason = "no_checks"
	HandoffReasonOptionalNotPassed   HandoffHoldReason = "optional_not_passed"
	HandoffReasonOtherAppFailed      HandoffHoldReason = "other_app_failed"
	HandoffReasonOtherAppsUnreadable HandoffHoldReason = "other_apps_unreadable"
	HandoffReasonMerged              HandoffHoldReason = "merged"
	HandoffReasonSwitchedOff         HandoffHoldReason = "switched_off"
	HandoffReasonMoved               HandoffHoldReason = "moved"
	HandoffReasonLimitReached        HandoffHoldReason = "limit_reached"
	HandoffReasonFixesUsedUp         HandoffHoldReason = "fixes_used_up"
	HandoffReasonFixRefused          HandoffHoldReason = "fix_refused"
	HandoffReasonTriage              HandoffHoldReason = "triage"
	HandoffReasonMergeConflict       HandoffHoldReason = "merge_conflict"
	HandoffReasonChecksUnreadable    HandoffHoldReason = "checks_unreadable"
	HandoffReasonCommitMissing       HandoffHoldReason = "commit_missing"
	HandoffReasonPullRequestClosed   HandoffHoldReason = "pull_request_closed"
)

// HandoffHoldEnd is the reason a hold ends and the facts its text names.
type HandoffHoldEnd struct {
	Reason HandoffHoldReason

	// Commit is the head that was read, or the pushed commit for
	// [HandoffReasonCommitMissing].
	Commit string

	// Checks names the checks behind the reason; empty when no name is known.
	Checks []string

	// Count is the number of CI fixes, for [HandoffReasonFixesUsedUp].
	Count int

	// Permission is the missing right, for [HandoffReasonChecksUnreadable].
	Permission string

	RequiredUnread bool

	// RequiredPassed reports that every required check was seen green.
	RequiredPassed bool

	// ReadFailed reports that the last read before the limit failed.
	ReadFailed bool
}

func (e HandoffHoldEnd) needsPerson() bool {
	switch e.Reason {
	case HandoffReasonLimitReached, HandoffReasonFixesUsedUp, HandoffReasonFixRefused,
		HandoffReasonTriage, HandoffReasonMergeConflict, HandoffReasonChecksUnreadable,
		HandoffReasonCommitMissing, HandoffReasonPullRequestClosed:
		return true
	case HandoffReasonOtherAppFailed:
		return !e.RequiredPassed
	default:
		return false
	}
}

// text returns the finished sentence of the reason and the commit that the
// sentence names, empty when it names none.
func (e HandoffHoldEnd) text(limit time.Duration) (sentence, commit string) {
	sentence, commit = e.reasonText(limit)
	if e.RequiredUnread && e.needsPerson() {
		sentence += " The list of required checks could not be read, so every check counts as required."
	}
	return sentence, commit
}

func (e HandoffHoldEnd) reasonText(limit time.Duration) (sentence, commit string) {
	on := ""
	if e.Commit != "" {
		on = " on commit " + quotedCommit(e.Commit)
	}
	switch e.Reason {
	case HandoffReasonPassed:
		return "Every required check passed" + on + ".", e.Commit
	case HandoffReasonNoChecks:
		return "No checks reported" + on + ".", e.Commit
	case HandoffReasonOptionalNotPassed:
		return "The required checks passed" + on + ". " + e.checkNames() + " did not pass.", e.Commit
	case HandoffReasonOtherAppFailed:
		return "A check of another app failed or was canceled" + on + ". This token cannot show which one.", e.Commit
	case HandoffReasonOtherAppsUnreadable:
		return "The visible checks passed" + on + ". This token cannot read the checks of other apps.", e.Commit
	case HandoffReasonMerged:
		return "The pull request was merged.", ""
	case HandoffReasonSwitchedOff:
		return "The hold was switched off before the checks finished.", ""
	case HandoffReasonMoved:
		return "Someone moved the issue before its checks passed.", ""
	case HandoffReasonLimitReached:
		if e.ReadFailed {
			return "The checks could not be read within " + wording.Span(limit.Seconds()) + ".", ""
		}
		return e.checkNames() + " did not pass within " + wording.Span(limit.Seconds()) + on + ".", e.Commit
	case HandoffReasonFixesUsedUp:
		after := ""
		if e.Count > 0 {
			noun := " CI fixes"
			if e.Count == 1 {
				noun = " CI fix"
			}
			after = " after " + strconv.Itoa(e.Count) + noun
		}
		return e.checkNames() + " did not pass" + on + after + ".", e.Commit
	case HandoffReasonFixRefused:
		return e.checkNames() + " did not pass" + on + ", and a session, token, or cost limit allows no further CI fix.", e.Commit
	case HandoffReasonTriage:
		return e.checkNames() + " did not pass" + on + ", and the triage command asked for a person.", e.Commit
	case HandoffReasonMergeConflict:
		return "A merge conflict keeps the checks from starting" + on + ".", e.Commit
	case HandoffReasonChecksUnreadable:
		sentence = "Sortie cannot read the checks of this repository."
		if e.Permission != "" {
			sentence += " The token needs `" + e.Permission + "`."
		}
		return sentence, ""
	case HandoffReasonCommitMissing:
		return "Commit " + quotedCommit(e.Commit) + " did not appear on the pull request.", e.Commit
	case HandoffReasonPullRequestClosed:
		return "The pull request was closed without a merge.", ""
	default:
		return "", ""
	}
}

func (e HandoffHoldEnd) checkNames() string {
	if len(e.Checks) == 0 {
		return "The checks"
	}
	quoted := make([]string, len(e.Checks))
	for i, name := range e.Checks {
		quoted[i] = "`" + name + "`"
	}
	return wording.Series(quoted)
}

func quotedCommit(commit string) string {
	return "`" + commit[:min(len(commit), 7)] + "`"
}

// HandoffHoldEntry is one held handoff: the stored record and what only this
// process knows about it. Only the event loop reads and writes it.
type HandoffHoldEntry struct {
	Record storage.HandoffHold

	// Head is the head last read, empty from the end of a run with a known
	// commit until the next reading. HeadReadAt is when this process first
	// read it.
	Head       string
	HeadReadAt time.Time

	// HeadAccepted reports that a head other than the previous one was read
	// since the last run ended.
	HeadAccepted bool

	PullRequestURL string

	// Checks is the last reading of the checks of Head; nil before one.
	Checks    *domain.CIResult
	CheckedAt time.Time

	ReadFailed bool

	// RefusedReads counts the refused check reads in a row.
	RefusedReads int

	LastRunEndedAt time.Time

	RunCommit string

	WriteFailures int
	WriteRetryAt  time.Time

	// ending holds the facts of the end whose write is being made, so a
	// write that took effect behind an error keeps its text.
	ending          HandoffHoldEnd
	noStateObserved bool
}

func (h *HandoffHoldEntry) commit() string {
	return cmp.Or(h.Head, h.RunCommit, h.Record.PushedSHA)
}

// noteRunEnd voids what was read before the run ended.
func (h *HandoffHoldEntry) noteRunEnd(commit string, now time.Time) {
	h.LastRunEndedAt = now
	h.HeadAccepted = false
	if commit == "" {
		return
	}
	h.RunCommit = commit
	h.Head, h.HeadReadAt = "", time.Time{}
	h.Checks, h.CheckedAt = nil, time.Time{}
}

// A restart keeps the reason alone, so the other facts are what the entry
// still knows.
func (h *HandoffHoldEntry) storedEnd(state *State, reason HandoffHoldReason) HandoffHoldEnd {
	if h.ending.Reason == reason {
		return h.ending
	}
	return HandoffHoldEnd{
		Reason: reason,
		Commit: h.commit(),
		Count:  h.fixesUsed(state),
	}
}

// The work of a held issue is done, so another run would be a second one.
func handoffHeld(state *State, issueID string) bool {
	_, held := state.HandoffHolds[issueID]
	return held
}

func handoffHold(state *State, issueID string) *HandoffHoldEntry {
	return state.HandoffHolds[issueID]
}

func heldIssueIDs(state *State) []string {
	return slices.Sorted(maps.Keys(state.HandoffHolds))
}

type heldHandoffCtxKey struct{}

// The mark travels on the context because the holds belong to the event loop.
func markHeldDispatch(ctx context.Context, state *State, issueID string) context.Context {
	if !handoffHeld(state, issueID) {
		return ctx
	}
	return context.WithValue(ctx, heldHandoffCtxKey{}, true)
}

func heldHandoffFrom(ctx context.Context) bool {
	held, _ := ctx.Value(heldHandoffCtxKey{}).(bool)
	return held
}

// The stored count stands in while this process holds none, as after a restart.
func (h *HandoffHoldEntry) fixesUsed(state *State) int {
	if used, counted := state.ReactionAttempts[ReactionKey(h.Record.IssueID, ReactionKindCI)]; counted {
		return used
	}
	return h.Record.FixesUsed
}

// A stored count keeps a restart from renewing the CI fixes of a held issue.
func recordHeldFix(ctx context.Context, state *State, store storage.HandoffHoldStore, issueID string, log *slog.Logger) {
	hold := handoffHold(state, issueID)
	if hold == nil {
		return
	}
	hold.Record.FixesUsed = hold.fixesUsed(state)
	saveHandoffHold(ctx, store, hold, log)
}

// A held issue has no run to block until a queued fix of it is refused, and
// prior then carries the refusal.
func dropUnrefusedHeldBudgets(state *State, prior, fresh map[string]*BudgetExhaustedEntry) {
	maps.DeleteFunc(fresh, func(id string, _ *BudgetExhaustedEntry) bool {
		return handoffHeld(state, id) && prior[id] == nil
	})
}

// A held issue gets no notice, because the end of its hold tells the operator.
func budgetNoticeDue(state *State, issueID, reason string) bool {
	return !handoffHeld(state, issueID) && state.BudgetHoldNoticed[issueID] != reason
}

func watchOf(state *State, issueID, kind string) *PendingReaction {
	key := ReactionKey(issueID, kind)
	return cmp.Or(state.PendingReactions[key], state.QueuedWatches[key])
}

func holdEnabled(cfg config.CIFeedbackConfig, ci domain.CIStatusProvider, scm domain.SCMAdapter, once bool) bool {
	return cfg.HoldHandoff && ci != nil && scm != nil && !once
}

func holdLimit(timeoutMS int) time.Duration {
	return time.Duration(timeoutMS) * time.Millisecond
}

// ok is false while the issue is parked, because the limit does not run then.
func holdEndsAt(state *State, hold *HandoffHoldEntry, limit time.Duration) (endsAt time.Time, ok bool) {
	if _, parked := state.Parked[hold.Record.IssueID]; parked {
		return time.Time{}, false
	}
	// An unreadable clock counts as run out, because every hold must end.
	return parseDispatchedAt(hold.Record.ClockStartedAt).Add(limit), true
}

func holdLimitRunOut(state *State, hold *HandoffHoldEntry, cfg config.CIFeedbackConfig, now time.Time) bool {
	endsAt, runs := holdEndsAt(state, hold, holdLimit(cfg.HoldTimeoutMS))
	return runs && !now.Before(endsAt)
}

// A failed save leaves the hold in memory, and the next change saves it.
func saveHandoffHold(ctx context.Context, store storage.HandoffHoldStore, hold *HandoffHoldEntry, log *slog.Logger) {
	if err := store.SaveHandoffHold(ctx, hold.Record); err != nil {
		log.Error("failed to persist handoff hold", slog.Any("error", err))
	}
}

// removeHandoffHold is a no-op for an issue with no hold.
func removeHandoffHold(ctx context.Context, state *State, store storage.HandoffHoldStore, issueID string, log *slog.Logger) {
	if !handoffHeld(state, issueID) {
		return
	}
	delete(state.HandoffHolds, issueID)
	if err := store.DeleteHandoffHold(ctx, issueID, handoffHoldCondition); err != nil {
		log.Error("failed to delete handoff hold", slog.Any("error", err))
	}
}

// cancelQueuedFix cancels the queued run of a fix kind and returns its kind,
// or "" when none is queued. The watch it took and its try return on the next
// tick, so no pass of this tick schedules it again.
func cancelQueuedFix(state *State, issueID string) string {
	retry := state.RetryAttempts[issueID]
	if retry == nil || !isFixKind(retry.ReactionKind) {
		return ""
	}
	CancelRetry(state, issueID)
	releaseClaimUnlessRunning(state, issueID)
	return retry.ReactionKind
}

type holdStore interface {
	storage.HandoffHoldStore
	storage.IssueOutcomeStore
	storage.StageHopStore
	storage.RunHistoryStore
	storage.ParkedIssueStore
	storage.RetryEntryStore
	storage.ReactionFingerprintStore
	storage.ReactionEscalationStore
	storage.ReactionActivityStore
}

// log carries the issue.
type holdOps struct {
	ctx     context.Context
	state   *State
	store   holdStore
	tracker domain.TrackerAdapter
	router  *route.Router
	metrics domain.Metrics
	scm     domain.SCMAdapter
	ci      domain.CIStatusProvider

	ciFeedback      config.CIFeedbackConfig
	handoffState    string
	activeStates    []string
	terminalStates  []string
	mergeCompletion bool

	// removeLabel takes the hold's label off. Nil at an exit, where the next
	// passing check of the watch does it.
	removeLabel func(issueID string, log *slog.Logger)

	// issueID is set at an exit, which settles one issue.
	issueID string

	now time.Time
	log *slog.Logger
}

func reconcileHoldOps(ctx context.Context, state *State, params ReconcileParams, now time.Time, log *slog.Logger) *holdOps {
	metrics := params.Metrics
	if metrics == nil {
		metrics = &domain.NoopMetrics{}
	}
	return &holdOps{
		ctx:             ctx,
		state:           state,
		store:           params.Store,
		tracker:         params.TrackerAdapter,
		router:          params.Router,
		metrics:         metrics,
		scm:             params.SCMAdapter,
		ci:              params.CIProvider,
		ciFeedback:      params.CIFeedback,
		handoffState:    params.HandoffState,
		activeStates:    params.ActiveStates,
		terminalStates:  params.TerminalStates,
		mergeCompletion: params.MergeCompletionReactionConfigured,
		removeLabel: func(issueID string, log *slog.Logger) {
			removeHoldLabel(ctx, state, params, issueID, log)
		},
		now: now,
		log: log,
	}
}

func exitHoldOps(ctx context.Context, state *State, params HandleWorkerExitParams, issueID string, metrics domain.Metrics, now time.Time, log *slog.Logger) *holdOps {
	return &holdOps{
		ctx:             ctx,
		state:           state,
		store:           params.Store,
		tracker:         params.TrackerAdapter,
		router:          params.Router,
		metrics:         metrics,
		scm:             params.SCMAdapter,
		ci:              params.CIProvider,
		ciFeedback:      params.CIFeedback,
		handoffState:    params.HandoffState,
		activeStates:    params.ActiveStates,
		terminalStates:  params.TerminalStates,
		mergeCompletion: params.MergeCompletionReactionConfigured,
		issueID:         issueID,
		now:             now,
		log:             log,
	}
}

func (o *holdOps) isActive(state string) bool {
	return len(o.activeStates) == 0 || isActiveState(state, o.activeStates)
}

// endHandoffHold hands the held issue off for end.Reason unless a fresh read
// of the issue forbids it. The caller has put the issue's ci watch, when it
// holds it, back into state.PendingReactions with the time of its next check:
// the call may drop that watch or let an escalation stand on it, and a hold
// that stays is looked at again at that check.
func endHandoffHold(ctx context.Context, state *State, params ReconcileParams, hold *HandoffHoldEntry, end HandoffHoldEnd, now time.Time, log *slog.Logger) {
	reconcileHoldOps(ctx, state, params, now, log).end(hold, end)
}

func (o *holdOps) end(hold *HandoffHoldEntry, end HandoffHoldEnd) {
	issue, held := o.confirmHeld(hold, "")
	if !held {
		return
	}

	// Stored ahead of the write, so a write that times out but takes effect
	// still delivers the reason and the label.
	hold.Record.EndReason = string(end.Reason)
	hold.ending = end
	saveHandoffHold(o.ctx, o.store, hold, o.log)

	if err := o.tracker.TransitionIssue(o.ctx, hold.Record.IssueID, o.handoffState); err != nil {
		o.writeFailed(hold, end, issue.Labels, err)
		return
	}
	o.log.Info("handoff hold ended, handed off",
		slog.String("reason", string(end.Reason)),
		slog.String("handoff_state", o.handoffState),
	)
	o.recordWrittenHold(hold, end, issue.Labels)
}

func (o *holdOps) writeFailed(hold *HandoffHoldEntry, end HandoffHoldEnd, labels []string, err error) {
	o.metrics.IncHandoffTransitions(handoffError)
	if domain.IsNotFound(err) {
		o.releaseGone(hold)
		return
	}
	o.log.Warn("handoff transition failed, keeping the handoff held",
		slog.String("handoff_state", o.handoffState),
		slog.Any("error", err),
	)
	trackerErr, ok := errors.AsType[*domain.TrackerError](err)
	if ok && (trackerErr.Kind == domain.ErrTrackerAuth || trackerErr.Kind == domain.ErrTrackerPayload) {
		o.announce(hold, end, labels, domain.HandoffReasonWriteRefused)
	}
	hold.WriteFailures++
	base := time.Duration(o.state.PollIntervalMS) * time.Millisecond
	hold.WriteRetryAt = o.now.Add(computeCIPendingDelay(base, hold.WriteFailures))
}

// confirmHeld settles every successful reading that moves the issue off its
// hold. listed is the state a listing gave, or "" to force a direct read.
func (o *holdOps) confirmHeld(hold *HandoffHoldEntry, listed string) (domain.Issue, bool) {
	record := &hold.Record
	place, issue, err := readIssuePlace(o.ctx, o.tracker, record.IssueID, listed, record.HeldState, o.terminalStates, &hold.noStateObserved)
	switch {
	case domain.IsNotFound(err):
		o.releaseGone(hold)
		return issue, false
	case err != nil:
		o.log.Warn("tracker read for a held issue failed", slog.Any("error", err))
		return issue, false
	case place == placeUnknown:
		return issue, false
	case place == placeFinished:
		o.releaseTerminal(hold, issue.State)
		return issue, false
	}
	if record.HeldState == "" && issue.State != "" && o.isActive(issue.State) {
		record.HeldState = issue.State
		saveHandoffHold(o.ctx, o.store, hold, o.log)
		return issue, true
	}
	if place == placeMoved {
		o.personMove(hold, issue.State, issue.Labels)
		return issue, false
	}
	return issue, true
}

// personMove ends the hold of an issue that a person moved to stateName, and
// never undoes the move.
func (o *holdOps) personMove(hold *HandoffHoldEntry, stateName string, labels []string) {
	issueID := hold.Record.IssueID
	canceled := cancelQueuedFix(o.state, issueID)
	o.log.Info("handoff hold ended: issue was moved", slog.String("state", stateName))

	switch {
	case strings.EqualFold(stateName, o.handoffState):
		reason := cmp.Or(HandoffHoldReason(hold.Record.EndReason), HandoffReasonMoved)
		o.recordWrittenHold(hold, hold.storedEnd(o.state, reason), labels)
		if reason == HandoffReasonMoved {
			o.markHeadAnswered(hold)
		}
	case o.isActive(stateName):
		removeHandoffHold(o.ctx, o.state, o.store, issueID, o.log)
	default:
		removeHandoffHold(o.ctx, o.state, o.store, issueID, o.log)
		o.dropWatch(issueID, ReactionKindCI)
		if canceled != "" {
			o.dropWatch(issueID, canceled)
		}
		markHandoffReleased(o.state, issueID)
	}
}

// markHeadAnswered keeps a CI fix from starting on the commit a person handed
// off, which would pull the issue out of the handoff state again.
func (o *holdOps) markHeadAnswered(hold *HandoffHoldEntry) {
	issueID := hold.Record.IssueID
	key := ReactionKey(issueID, ReactionKindCI)

	if commit := hold.commit(); commit != "" {
		if err := o.store.UpsertReactionFingerprint(o.ctx, issueID, ReactionKindCI, commit); err != nil {
			o.log.Warn("failed to store the head of a moved issue", slog.Any("error", err))
		} else if err := o.store.MarkReactionDispatched(o.ctx, issueID, ReactionKindCI); err != nil {
			o.log.Warn("failed to mark the head of a moved issue", slog.Any("error", err))
		}
	}
	delete(o.state.FixEnds, key)

	// A forge can show a push late, and the older head must not lift the mark.
	watch := watchOf(o.state, issueID, ReactionKindCI)
	if watch == nil || hold.LastRunEndedAt.IsZero() {
		return
	}
	if earliest := hold.LastRunEndedAt.Add(recordingLag); watch.PendingRetryAt.Before(earliest) {
		watch.PendingRetryAt = earliest
	}
}

func (o *holdOps) dropWatch(issueID, kind string) {
	forgetQueuedFix(o.state, issueID, kind)
	key := ReactionKey(issueID, kind)
	if watch := o.state.PendingReactions[key]; watch != nil {
		cancelReactionTriage(watch)
		delete(o.state.PendingReactions, key)
	}
}

// watchFromRecord builds a watch of the held pull request, due at once, or
// nil when the run history cannot be read.
func (o *holdOps) watchFromRecord(hold *HandoffHoldEntry, kind string) *PendingReaction {
	record := hold.Record
	runs, err := o.store.LoadLatestSuccessfulRunsForIssues(o.ctx, []string{record.IssueID})
	if err != nil {
		o.log.Warn("failed to load the run of a held issue",
			slog.String("reaction_kind", kind),
			slog.Any("error", err),
		)
		return nil
	}
	run := storage.RunHistory{
		IssueID:       record.IssueID,
		Identifier:    record.Identifier,
		DisplayID:     record.DisplayID,
		IssueTitle:    record.IssueTitle,
		IssueURL:      record.IssueURL,
		RuleName:      record.RuleName,
		StagePrevious: record.StagePrevious,
		Attempt:       1,
	}
	if len(runs) > 0 {
		run = runs[0]
	}
	pr := pullRequestRef{
		Number:  record.PRNumber,
		Owner:   record.PROwner,
		Repo:    record.PRRepo,
		Branch:  record.PRBranch,
		HeadSHA: record.PushedSHA,
	}
	return recoveredPendingReaction(run, kind, pr, o.now)
}

// ensureCIWatch reports whether it created the watch, not whether one exists.
func (o *holdOps) ensureCIWatch(hold *HandoffHoldEntry) bool {
	issueID := hold.Record.IssueID
	if o.ci == nil || o.scm == nil || watchOf(o.state, issueID, ReactionKindCI) != nil {
		return false
	}
	watch := o.watchFromRecord(hold, ReactionKindCI)
	if watch == nil {
		return false
	}
	key := ReactionKey(issueID, ReactionKindCI)
	o.state.PendingReactions[key] = watch
	o.state.ReactionAttempts[key] = hold.Record.FixesUsed
	recordReactionActivity(o.ctx, o.store, issueID, watch.StageLineage,
		storage.ReactionActivityWatch, []string{ReactionKindCI}, o.now, o.log)
	return true
}

func (o *holdOps) recordWrittenHold(hold *HandoffHoldEntry, end HandoffHoldEnd, labels []string) {
	issueID := hold.Record.IssueID
	o.ensureCIWatch(hold)

	outcome := holdEndOutcome(issueID, o.handoffState, o.terminalStates, o.now, end, holdLimit(o.ciFeedback.HoldTimeoutMS))
	recordWrittenHandoff(o.ctx, o.state, o.store, o.metrics, outcome, o.log)

	if end.Reason != HandoffReasonMoved {
		unparkIssue(o.ctx, o.state, issueID, unparkTriggerHandedOff, o.store, o.log)
	}
	if end.needsPerson() {
		o.announce(hold, end, labels, string(end.Reason))
	}
	passed := end.Reason == HandoffReasonPassed || end.Reason == HandoffReasonOptionalNotPassed
	if passed && o.removeLabel != nil {
		o.removeLabel(issueID, o.log)
	}
	switch {
	case end.Reason == HandoffReasonMerged:
		o.dropWatch(issueID, ReactionKindCI)
	case end.needsPerson():
		o.standEscalation(issueID, end, outcome.ChecksText)
	}
	o.startMergeCompletion(hold)

	removeHandoffHold(o.ctx, o.state, o.store, issueID, o.log)
	delete(o.state.BudgetExhausted, issueID)
	markHandoffReleased(o.state, issueID)
}

// announce tells the operator, once per hold, that the issue needs a person.
// reason is the end's reason, or the one of a refused write.
func (o *holdOps) announce(hold *HandoffHoldEntry, end HandoffHoldEnd, labels []string, reason string) {
	record := &hold.Record
	if record.Announced {
		return
	}
	record.Announced = true
	saveHandoffHold(o.ctx, o.store, hold, o.log)

	issueID := record.IssueID
	ref := cmp.Or(end.Commit, hold.commit(), record.PRBranch)
	attempts := o.state.ReactionAttempts[ReactionKey(issueID, ReactionKindCI)]
	ciFacts := domain.CIFailureFacts{Ref: ref, Attempts: attempts}
	if hold.Checks != nil {
		ciFacts = ciFailureFacts(*hold.Checks, ref, attempts)
	}
	text, _ := end.text(holdLimit(o.ciFeedback.HoldTimeoutMS))
	delivery := o.router.Route(orchestratorNotification(domain.EventEscalationCIFailure, "",
		domain.NotificationEnvelope{IssueID: issueID, Identifier: record.Identifier, DisplayID: record.DisplayID},
		domain.HandoffEscalationFacts{CIFailureFacts: ciFacts, Reason: reason, Text: text, State: o.handoffState},
	))

	log, metrics := o.log, o.metrics
	count := metrics.IncCIEscalations
	if o.ciFeedback.Escalation == "label" {
		label := ciEscalationLabel(o.ciFeedback)
		if !slices.ContainsFunc(labels, func(l string) bool { return strings.EqualFold(l, label) }) {
			o.addHoldLabel(issueID, label)
			count = nil
		}
	}
	publishEscalation(o.ctx, &o.state.TrackerOpsWg, delivery, log, count, func(err error) {
		log.Warn("CI escalation comment failed", slog.Any("error", err))
	})
}

func (o *holdOps) addHoldLabel(issueID, label string) {
	if err := o.store.SetReactionEscalationHoldLabel(o.ctx, issueID, ReactionKindCI, label); err != nil {
		o.log.Error("failed to persist the label of a handoff hold", slog.Any("error", err))
	}
	addCIEscalationLabel(o.ctx, o.state, o.tracker, o.metrics, issueID, label, o.ciFeedback.Escalation, o.log)
}

// It begins at the outcome's time, which is how the two are matched.
func (o *holdOps) standEscalation(issueID string, end HandoffHoldEnd, text string) {
	watch := watchOf(o.state, issueID, ReactionKindCI)
	if watch == nil {
		return
	}
	trigger := EscalationTriggerHandoffHold
	switch {
	case end.Reason == HandoffReasonTriage:
		trigger = EscalationTriggerTriage
	case end.Reason == HandoffReasonPullRequestClosed:
		trigger = EscalationTriggerPullRequestClosed
	case end.Reason == HandoffReasonFixesUsedUp &&
		o.state.ReactionAttempts[ReactionKey(issueID, ReactionKindCI)] >= o.ciFeedback.MaxRetries:
		trigger = EscalationTriggerBudget
	}
	watch.HandoffEndReason, watch.HandoffEndText = end.Reason, text
	beginEscalation(o.ctx, o.state, o.store, watch, trigger, end.Commit, o.now, o.log)
}

func (o *holdOps) startMergeCompletion(hold *HandoffHoldEntry) {
	issueID := hold.Record.IssueID
	key := ReactionKey(issueID, ReactionKindMergeCompletion)
	if _, watched := o.state.PendingReactions[key]; watched || !o.mergeCompletion || o.scm == nil {
		return
	}
	watch := o.watchFromRecord(hold, ReactionKindMergeCompletion)
	if watch == nil {
		return
	}
	watch.IssueIdentity.State = o.handoffState
	o.state.PendingReactions[key] = watch
	recordReactionActivity(o.ctx, o.store, issueID, watch.StageLineage,
		storage.ReactionActivityWatch, []string{ReactionKindMergeCompletion}, o.now, o.log)
}

func (o *holdOps) releaseGone(hold *HandoffHoldEntry) {
	issueID := hold.Record.IssueID
	o.log.Info("handoff hold ended: issue not found in the tracker")
	releaseIssueRuntimeState(o.ctx, o.state, o.store, issueID, o.log)
	delete(o.state.BudgetExhausted, issueID)
	markHandoffReleased(o.state, issueID)
}

func (o *holdOps) releaseTerminal(hold *HandoffHoldEntry, stateName string) {
	issueID := hold.Record.IssueID
	watch := pendingMergeWatch(o.state, issueID)
	recordIssueOutcome(o.ctx, o.store, releaseReadOutcome(o.ctx, o.scm, watch, issueID, stateName, o.now, o.log), o.log)
	resetStageHop(o.ctx, o.state, o.store, issueID, stageResetTerminal, o.log)
	o.log.Info("handoff hold ended: issue is terminal", slog.String("state", stateName))
	releaseIssueRuntimeState(o.ctx, o.state, o.store, issueID, o.log)
	delete(o.state.BudgetExhausted, issueID)
	markHandoffReleased(o.state, issueID)
}

// reconcileHandoffHolds leaves every held issue with a run, a queued run, or a
// watch that acts, and releases the holds of a process that holds none. listed
// reports that the tick's batched tracker read succeeded.
func reconcileHandoffHolds(ctx context.Context, state *State, params ReconcileParams, refreshed map[string]domain.IssueStateAndLabels, listed bool, now time.Time, log *slog.Logger) {
	enabled := holdEnabled(params.CIFeedback, params.CIProvider, params.SCMAdapter, params.Once)
	for _, issueID := range heldIssueIDs(state) {
		hold := handoffHold(state, issueID)
		if _, running := state.Running[issueID]; hold == nil || running {
			continue
		}
		ops := reconcileHoldOps(ctx, state, params, now, logging.WithIssue(log, issueID, hold.Record.Identifier))
		if !enabled {
			ops.releaseSwitchedOff(hold)
			continue
		}
		if listed {
			if _, held := ops.confirmHeld(hold, refreshed[issueID].State); !held {
				continue
			}
		}
		if holdLimitRunOut(state, hold, params.CIFeedback, now) {
			cancelQueuedFix(state, issueID)
		}
		if _, queued := state.RetryAttempts[issueID]; !queued {
			ops.restoreLostWatch(hold, params.Store)
		}
	}
	if listed {
		releaseDeletedClosedIssues(ctx, state, params, refreshed, log)
	}
}

func (o *holdOps) releaseSwitchedOff(hold *HandoffHoldEntry) {
	switch {
	case o.now.Before(hold.WriteRetryAt):
	case o.handoffState == "":
		removeHandoffHold(o.ctx, o.state, o.store, hold.Record.IssueID, o.log)
	default:
		o.end(hold, HandoffHoldEnd{Reason: HandoffReasonSwitchedOff})
	}
}

// restoreLostWatch gives a held issue its watch back after a restart, a long
// park, or a tracker that did not find it for a moment.
func (o *holdOps) restoreLostWatch(hold *HandoffHoldEntry, triaged storage.ReactionTriageOutcomeStore) {
	if !o.ensureCIWatch(hold) {
		return
	}
	issueID := hold.Record.IssueID
	head, marked, err := o.store.GetReactionFingerprint(o.ctx, issueID, ReactionKindCI)
	if err != nil {
		o.log.Warn("failed to read the ci head of a held issue", slog.Any("error", err))
		return
	}
	if !marked || head == "" {
		return
	}
	disposition, found, err := triaged.LatestReactionTriageDisposition(o.ctx, issueID, ReactionKindCI, head)
	if err != nil {
		o.log.Warn("failed to read the triage outcome of a held issue", slog.Any("error", err))
		return
	}
	if found && ReactionTriageDisposition(disposition) == TriageHandled {
		return
	}
	o.state.FixEnds[ReactionKey(issueID, ReactionKindCI)] = fixEnd{at: o.now, subject: head}
}

// releaseDeletedClosedIssues releases an issue that the tracker deleted while
// the escalation of its closed pull request stands, which nothing else ends.
func releaseDeletedClosedIssues(ctx context.Context, state *State, params ReconcileParams, refreshed map[string]domain.IssueStateAndLabels, log *slog.Logger) {
	var missing []*PendingReaction
	for _, watch := range state.PendingReactions {
		if watch.Kind != ReactionKindCI || watch.EscalationTrigger != EscalationTriggerPullRequestClosed {
			continue
		}
		if _, found := refreshed[watch.IssueID]; found || state.Running[watch.IssueID] != nil {
			continue
		}
		missing = append(missing, watch)
	}
	for _, watch := range missing {
		issueLog := logging.WithIssue(log, watch.IssueID, watch.Identifier)
		_, err := params.TrackerAdapter.FetchIssueByID(ctx, watch.IssueID)
		if !domain.IsNotFound(err) {
			continue
		}
		releaseIssueRuntimeState(ctx, state, params.Store, watch.IssueID, issueLog)
		issueLog.Info("released reaction state for deleted issue")
	}
}

func removeTerminalHold(ctx context.Context, state *State, store storage.HandoffHoldStore, issueID string, log *slog.Logger) {
	if handoffHeld(state, issueID) {
		markHandoffReleased(state, issueID)
	}
	removeHandoffHold(ctx, state, store, issueID, log)
}

// markHandoffReleased keeps a listing that trails the end of a hold from
// dispatching the issue.
func markHandoffReleased(state *State, issueID string) {
	if state.handoffReleased == nil {
		state.handoffReleased = make(map[string]struct{})
	}
	state.handoffReleased[issueID] = struct{}{}
}

// admitReleasedIssue reports whether a listed issue may be dispatched. One
// whose hold ended outside the active states needs a direct read that shows
// an active state.
func admitReleasedIssue(ctx context.Context, state *State, tracker domain.TrackerAdapter, issueID string, activeStates []string, log *slog.Logger) bool {
	if _, released := state.handoffReleased[issueID]; !released {
		return true
	}
	issue, err := tracker.FetchIssueByID(ctx, issueID)
	if err != nil {
		log.Warn("tracker read after a handoff hold failed, not dispatching",
			slog.String("issue_id", issueID),
			slog.Any("error", err),
		)
		return false
	}
	if !isActiveState(issue.State, activeStates) {
		return false
	}
	delete(state.handoffReleased, issueID)
	return true
}

func forgetUnlistedReleases(state *State, listing []domain.Issue) {
	maps.DeleteFunc(state.handoffReleased, func(issueID string, _ struct{}) bool {
		return !slices.ContainsFunc(listing, func(issue domain.Issue) bool { return issue.ID == issueID })
	})
}

// runCommits is what a run pushed: the commit expected on its pull request,
// empty when it pushed none or the commit is unknown, and the head the pull
// request had before it, empty when unknown or equal to the former.
type runCommits struct {
	pushed, previous string
}

func readRunCommits(ctx context.Context, store storage.ReactionFingerprintStore, result WorkerResult, sha string, log *slog.Logger) runCommits {
	var baseline string
	if result.HandoffEvidenceBaseline != nil {
		baseline = result.HandoffEvidenceBaseline.Commit
	}
	stored, _, err := store.GetReactionFingerprint(ctx, result.IssueID, ReactionKindCI)
	if err != nil {
		log.Warn("failed to read the ci head of a held issue", slog.Any("error", err))
		stored = ""
	}
	previous := cmp.Or(stored, baseline)
	head := workspaceHead(ctx, result.WorkspacePath, log)
	pushed := pushedCommit(sha, head, baseline, previous)
	// Such a workspace can trail the pull request, and its file can still name
	// the push of an earlier run.
	if sameCommit(head, baseline) || sameCommit(head, previous) || sameCommit(pushed, baseline) {
		return runCommits{}
	}
	if sameCommit(previous, pushed) {
		previous = ""
	}
	return runCommits{pushed: pushed, previous: previous}
}

// pushedCommit prefers the sha the run reported. HEAD stands in when there is
// none, and when the run moved HEAD while sha still names the previous head,
// as after a failed push.
func pushedCommit(sha, head, baseline, previous string) string {
	moved := baseline != "" && head != "" && !sameCommit(head, baseline)
	switch {
	case sha == "":
		return head
	case moved && sameCommit(sha, previous):
		return head
	case head != "" && sameCommit(sha, head):
		return head
	default:
		return sha
	}
}

func workspaceHead(ctx context.Context, workspacePath string, log *slog.Logger) string {
	if workspacePath == "" {
		return ""
	}
	inspectCtx, cancel := context.WithTimeout(ctx, handoffEvidenceTimeout)
	defer cancel()
	head, err := workspace.HeadCommit(inspectCtx, workspacePath)
	if err != nil {
		log.Debug("workspace HEAD not determinable", slog.Any("error", err))
		return ""
	}
	return head
}

func exitSCMMetadata(result WorkerResult, log *slog.Logger) domain.SCMMetadata {
	if result.WorkspacePath == "" {
		return domain.SCMMetadata{}
	}
	return workspace.ReadSCMMetadata(result.WorkspacePath, log)
}

func metadataPullRequest(scm domain.SCMMetadata) pullRequestRef {
	return pullRequestRef{Number: scm.PRNumber, Owner: scm.Owner, Repo: scm.Repo, Branch: scm.Branch}
}

// noteHeldRunEnd records, for a held issue, when a run ended and which commit
// it left, whatever way it ended. A review's run counts for nothing: it pushes
// nothing, yet its agent may leave another commit checked out.
func noteHeldRunEnd(ctx context.Context, state *State, store storage.ReactionFingerprintStore, reactionKind string, result WorkerResult, now time.Time, log *slog.Logger) runCommits {
	hold := handoffHold(state, result.IssueID)
	if hold == nil || dispatchPostureForReactionKind(reactionKind) == PostureReview {
		return runCommits{}
	}
	left := readRunCommits(ctx, store, result, exitSCMMetadata(result, log).SHA, log)
	hold.noteRunEnd(left.pushed, now)
	return left
}

// keepHeldPush stores the commit that a run outside the holding exit left, so
// that the head from before it never passes for it. A CI fix stores its own at
// its exit, which restarts the limit.
func keepHeldPush(ctx context.Context, state *State, store storage.HandoffHoldStore, entry *RunningEntry, result WorkerResult, left runCommits, log *slog.Logger) {
	hold := handoffHold(state, result.IssueID)
	if hold == nil || entry.ReactionKind == ReactionKindCI || left.pushed == "" || left.previous == "" {
		return
	}
	hold.Record.PushedSHA, hold.Record.PreviousHead = left.pushed, left.previous
	saveHandoffHold(ctx, store, hold, log)
}

type heldExitKind int

const (
	exitNotHeld heldExitKind = iota
	exitHeld
	exitMoved
	exitTerminalIssue
	exitElsewhere
)

// heldExit is the decision of one exit. issue is the direct read, zero when it
// failed or found nothing; record is set for exitHeld.
type heldExit struct {
	kind   heldExitKind
	issue  domain.Issue
	gone   bool
	record storage.HandoffHold
}

// planHeldExit writes nothing.
func planHeldExit(ctx context.Context, state *State, params HandleWorkerExitParams, entry *RunningEntry, result WorkerResult, target string, left runCommits, now time.Time, log *slog.Logger) heldExit {
	prev := handoffHold(state, result.IssueID)
	notHeld := func(reason string) {
		if params.CIFeedback.HoldHandoff {
			log.Info("handoff not held", slog.String("reason", reason))
		}
	}

	var refusal string
	switch {
	case !holdEnabled(params.CIFeedback, params.CIProvider, params.SCMAdapter, params.Once):
		refusal = "the process holds no handoff"
	case params.TrackerAdapter == nil:
		refusal = "no tracker adapter"
	case prev == nil && !strings.EqualFold(target, params.HandoffState):
		refusal = "the target is not the handoff state"
	}
	if refusal != "" {
		notHeld(refusal)
		return heldExit{}
	}

	scm := exitSCMMetadata(result, log)
	pr := metadataPullRequest(scm)
	if prev == nil && !canBeWatched(pr) {
		notHeld("the workspace names no pull request")
		return heldExit{}
	}

	issue, err := params.TrackerAdapter.FetchIssueByID(ctx, result.IssueID)
	switch {
	case domain.IsNotFound(err):
		notHeld("issue not found in the tracker")
		return heldExit{kind: exitElsewhere, gone: true}
	case err != nil:
		log.Warn("tracker read before holding the handoff failed", slog.Any("error", err))
		issue = domain.Issue{}
	}
	if kind := classifyHeldRead(params, prev, issue.State); kind != exitHeld {
		// The suppression of a terminal issue is logged where it is applied.
		if kind != exitTerminalIssue {
			notHeld("the issue is in state " + issue.State)
		}
		return heldExit{kind: kind, issue: issue}
	}

	if prev == nil {
		left = readRunCommits(ctx, params.Store, result, scm.SHA, log)
	}
	record := holdRecordAfter(state, prev, entry, result, left, now)
	if record.HeldState == "" {
		record.HeldState = issue.State
	}
	if canBeWatched(pr) {
		record.PRNumber, record.PROwner, record.PRRepo, record.PRBranch = pr.Number, pr.Owner, pr.Repo, pr.Branch
	}
	return heldExit{kind: exitHeld, issue: issue, record: record}
}

// An empty state is a failed read, which the next tick repeats.
func classifyHeldRead(params HandleWorkerExitParams, prev *HandoffHoldEntry, stateName string) heldExitKind {
	switch {
	case stateName == "":
		return exitHeld
	case isTerminalState(stateName, params.TerminalStates):
		return exitTerminalIssue
	case prev != nil && prev.Record.HeldState != "" && strings.EqualFold(stateName, prev.Record.HeldState):
		return exitHeld
	case strings.EqualFold(stateName, params.HandoffState):
		return exitMoved
	case prev != nil && prev.Record.HeldState != "":
		return exitElsewhere
	case len(params.ActiveStates) == 0 || isActiveState(stateName, params.ActiveStates):
		return exitHeld
	default:
		return exitElsewhere
	}
}

// holdRecordAfter returns the record of a hold that starts or goes on after
// the run of entry, without the pull request and the held state.
func holdRecordAfter(state *State, prev *HandoffHoldEntry, entry *RunningEntry, result WorkerResult, left runCommits, now time.Time) storage.HandoffHold {
	stamp := now.UTC().Format(time.RFC3339)
	if prev == nil {
		identity := issueIdentityOf(entry.Issue)
		return storage.HandoffHold{
			IssueID:        result.IssueID,
			Condition:      handoffHoldCondition,
			Target:         handoffHoldTarget,
			Identifier:     cmp.Or(result.Identifier, entry.Identifier),
			DisplayID:      entry.Issue.DisplayID,
			IssueTitle:     identity.Title,
			IssueURL:       identity.URL,
			PushedSHA:      left.pushed,
			PreviousHead:   left.previous,
			StartedAt:      stamp,
			ClockStartedAt: stamp,
			FixesUsed:      state.ReactionAttempts[ReactionKey(result.IssueID, ReactionKindCI)],
			RuleName:       entry.RuleName,
			StagePrevious:  entry.StageLineage.PreviousRule,
		}
	}
	record := prev.Record
	record.EndReason = ""
	if left.pushed == "" {
		return record
	}
	if entry.ReactionKind == ReactionKindCI && !sameCommit(left.pushed, record.PushedSHA) {
		record.ClockStartedAt = stamp
	}
	record.PushedSHA, record.PreviousHead = left.pushed, left.previous
	return record
}

func keepHold(state *State, record storage.HandoffHold, now time.Time) (hold *HandoffHoldEntry, started bool) {
	if hold = handoffHold(state, record.IssueID); hold != nil {
		hold.Record = record
		hold.ending = HandoffHoldEnd{}
		hold.WriteFailures, hold.WriteRetryAt = 0, time.Time{}
		return hold, false
	}
	hold = &HandoffHoldEntry{Record: record, LastRunEndedAt: now, RunCommit: record.PushedSHA}
	if state.HandoffHolds == nil {
		state.HandoffHolds = make(map[string]*HandoffHoldEntry)
	}
	state.HandoffHolds[record.IssueID] = hold
	delete(state.handoffReleased, record.IssueID)
	return hold, true
}

// settleHeldExit applies what an exit found out about a held issue. It runs
// after the run's own watch and ended fix are put back, so a person's move
// removes them again. recordedInactive is the run having recorded its issue
// outside the active states.
func (o *holdOps) settleHeldExit(held heldExit, recordedInactive bool) {
	hold := handoffHold(o.state, o.issueID)
	if hold == nil {
		return
	}
	switch {
	case held.gone:
		removeHandoffHold(o.ctx, o.state, o.store, o.issueID, o.log)
	case held.kind == exitMoved || held.kind == exitElsewhere:
		o.personMove(hold, held.issue.State, held.issue.Labels)
	case held.kind == exitNotHeld && recordedInactive && o.tracker != nil:
		o.confirmHeld(hold, "")
	}
}

func hasNextStage(dispatch config.DispatchConfig, ruleName string) bool {
	rule, ok := dispatch.RuleByName(ruleName)
	return ok && rule.Next != ""
}

// releaseAfterHandoff keeps the slot and the claim for a queued fix or label
// command. Any other retry would run finished work again, and so would the
// stall retry of the run that is ending, which carries that run's kind.
func releaseAfterHandoff(ctx context.Context, state *State, store storage.RetryEntryStore, issueID string, log *slog.Logger) (retryKept bool) {
	if incumbent := retrySlotIncumbent(state, issueID); incumbent != nil && incumbent.ReactionKind != "" && incumbent.OriginTrigger != triggerStall {
		logRetrySlotDeferral(log, triggerContinuation, incumbent)
		return true
	}
	CancelRetry(state, issueID)
	if err := store.DeleteRetryEntry(ctx, issueID); err != nil {
		log.Error("failed to delete retry entry from store", slog.Any("error", err))
	}
	delete(state.Claimed, issueID)
	return false
}

// endStandingCIEscalation ends the escalation that the start of a hold
// answers, on the watch and in its record.
func endStandingCIEscalation(ctx context.Context, state *State, store escalationRecordStore, issueID string, log *slog.Logger) {
	key := ReactionKey(issueID, ReactionKindCI)
	for _, watch := range []*PendingReaction{state.PendingReactions[key], state.QueuedWatches[key]} {
		if watch != nil {
			endEscalation(ctx, store, watch, log)
		}
	}
	if err := store.EndReactionEscalation(ctx, issueID, ReactionKindCI); err != nil {
		log.Warn("failed to end reaction escalation record",
			slog.String("reaction_kind", ReactionKindCI),
			slog.Any("error", err),
		)
	}
}

func movedOutcome(issueID, handoffState string, terminalStates []string, at time.Time) storage.IssueOutcome {
	return holdEndOutcome(issueID, handoffState, terminalStates, at, HandoffHoldEnd{Reason: HandoffReasonMoved}, 0)
}

func holdEndOutcome(issueID, handoffState string, terminalStates []string, at time.Time, end HandoffHoldEnd, limit time.Duration) storage.IssueOutcome {
	text, commit := end.text(limit)
	outcome := handoffOutcome(issueID, handoffState, terminalStates, at)
	outcome.ChecksReason = string(end.Reason)
	outcome.ChecksCommit = commit
	outcome.ChecksNamed = end.Checks
	outcome.ChecksNeedPerson = end.needsPerson()
	outcome.ChecksText = text
	if end.Reason == HandoffReasonMoved {
		outcome.AnsweredCommit = end.Commit
	}
	return outcome
}

// A run dispatched in the handoff state, such as a fix after the handoff, shows
// no move.
func movedDuringRun(state *State, params HandleWorkerExitParams, entry *RunningEntry, result WorkerResult, log *slog.Logger) bool {
	if handoffHeld(state, result.IssueID) {
		return false
	}
	if !holdEnabled(params.CIFeedback, params.CIProvider, params.SCMAdapter, params.Once) ||
		params.HandoffState == "" ||
		!strings.EqualFold(entry.Issue.State, params.HandoffState) ||
		strings.EqualFold(entry.dispatchState, params.HandoffState) {
		return false
	}
	return canBeWatched(metadataPullRequest(exitSCMMetadata(result, log)))
}
