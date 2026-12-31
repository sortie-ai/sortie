package orchestrator

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/scm/scmcore"
)

// holdSettleDelay is how long a head must have been known before something
// missing on it counts, so that a workflow that starts on push can register.
const holdSettleDelay = 2 * time.Minute

// holdRefusedReadLimit is how many refused check reads in a row end a hold; a
// single refusal can be transient.
const holdRefusedReadLimit = 2

type heldCheck struct {
	ctx     context.Context
	state   *State
	params  ReconcileParams
	hold    *HandoffHoldEntry
	pending *PendingReaction
	pr      *CIReactionData
	now     time.Time
	base    time.Duration
	log     *slog.Logger
	metrics domain.Metrics

	status     domain.PRMergeStatus
	head       string
	checks     domain.PullRequestChecks
	verdict    scmcore.ChecksVerdict
	permission string
}

// The checks are always read before the limit is applied.
func (c *heldCheck) run() {
	// With the hold switched off, the hold pass hands the issue off.
	if !holdEnabled(c.params.CIFeedback, c.params.CIProvider, c.params.SCMAdapter, c.params.Once) {
		c.lookLater(waitPollInterval)
		return
	}
	if c.runAhead() {
		c.pending.PendingRetryAt = c.now
		requeueReaction(c.state, ReactionKey(c.pending.IssueID, ReactionKindCI), c.pending, waitRetrySlot)
		return
	}
	c.head = c.hold.commit()
	if c.readPullRequest() {
		c.judgeHead()
	}
}

func (c *heldCheck) runAhead() bool {
	if c.state.Running[c.pending.IssueID] != nil {
		return true
	}
	retry := c.state.RetryAttempts[c.pending.IssueID]
	return retry != nil && isFixKind(retry.ReactionKind)
}

// readPullRequest reads the pull request and reports whether it is open with
// a head to judge.
func (c *heldCheck) readPullRequest() bool {
	status, err := c.params.SCMAdapter.GetMergeability(c.ctx, c.pr.PRNumber, c.pr.Owner, c.pr.Repo)
	if err != nil {
		c.log.Warn("held handoff pull request read failed", slog.Any("error", err))
		c.readFailed()
		return false
	}
	c.status = status
	notePullRequestURL(c.pending, status)
	c.hold.PullRequestURL = c.pending.PullRequestURL
	if status.HeadSHA != "" {
		c.head = status.HeadSHA
	}

	switch {
	case status.Merged:
		c.end(HandoffReasonMerged)
	case status.Closed:
		c.end(HandoffReasonPullRequestClosed)
	case status.HeadSHA == "":
		c.readFailed()
	default:
		c.hold.ReadFailed = false
		return true
	}
	return false
}

func (c *heldCheck) judgeHead() {
	c.noteHead()

	record := c.hold.Record
	if record.PushedSHA != "" && sameCommit(c.head, record.PreviousHead) {
		if !c.hold.HeadAccepted && c.settled() {
			// Unrecorded, this head would count as new at the next check and
			// end the escalation.
			if _, _, ok := c.recordHead(); !ok {
				return
			}
			c.head = record.PushedSHA
			c.end(HandoffReasonCommitMissing)
			return
		}
		c.later(HandoffReasonLimitReached)
		return
	}
	c.hold.HeadAccepted = true

	marked, changed, ok := c.recordHead()
	if !ok || !c.readChecks() {
		return
	}
	c.judgeVerdict(!changed && markHolds(c.state, c.pending.IssueID, ReactionKindCI, c.head, marked, c.now))
}

func (c *heldCheck) recordHead() (marked, changed, ok bool) {
	rkey := ReactionKey(c.pending.IssueID, ReactionKindCI)
	marked, changed, err := recordCIHead(c.ctx, c.state, c.params, c.pending, rkey, c.head, c.now, c.log)
	if err != nil {
		c.log.Warn("failed to upsert reaction fingerprint, deferring the epoch transition", slog.Any("error", err))
		c.later(HandoffReasonLimitReached)
		return false, false, false
	}
	return marked, changed, true
}

func (c *heldCheck) noteHead() {
	if c.hold.Head == c.head {
		return
	}
	c.hold.Head = c.head
	c.hold.HeadReadAt = c.now
	c.hold.Checks = nil
	c.hold.CheckedAt = time.Time{}
}

func (c *heldCheck) settled() bool {
	return c.now.Sub(c.hold.HeadReadAt) >= holdSettleDelay
}

func (c *heldCheck) readChecks() bool {
	checks, err := c.params.CIProvider.FetchPullRequestChecks(c.ctx, pullRequestChecksQuery(c.params, c.pr, c.status))
	if err != nil {
		c.metrics.IncCIStatusChecks("error")
		c.log.Warn("held handoff checks read failed",
			slog.String("head_sha", c.head),
			slog.Any("error", err),
		)
		c.countRefusal(err)
		return false
	}
	c.hold.RefusedReads = 0
	c.checks = checks
	c.verdict = scmcore.FoldChecks(checks)

	result := checks.Result
	result.Status = c.verdict.ReactionStatus()
	c.hold.Checks, c.hold.CheckedAt = &result, c.now
	c.pending.LastCheck = ciReactionCheck(result, c.head, c.now)
	c.metrics.IncCIStatusChecks(string(result.Status))
	return true
}

// countRefusal tells a forge that refuses the read, which no wait repairs,
// from any other failed read. An expired token names no permission and is the
// latter.
func (c *heldCheck) countRefusal(err error) {
	ciErr, ok := errors.AsType[*domain.CIError](err)
	if !ok || ciErr.Kind != domain.ErrCIAuth || ciErr.Permission == "" {
		c.hold.RefusedReads = 0
		c.readFailed()
		return
	}
	c.hold.RefusedReads++
	if c.hold.RefusedReads < holdRefusedReadLimit {
		c.readFailed()
		return
	}
	c.permission = ciErr.Permission
	c.end(HandoffReasonChecksUnreadable)
}

func (c *heldCheck) readFailed() {
	c.hold.ReadFailed = true
	c.later(HandoffReasonLimitReached)
}

func (c *heldCheck) judgeVerdict(markedHead bool) {
	switch c.verdict.Outcome {
	case scmcore.ChecksOutcomeFailed:
		c.judgeFailed(markedHead)
	case scmcore.ChecksOutcomeRunning:
		if c.conflictStuck() && c.onlyMissingRequired() {
			c.end(HandoffReasonMergeConflict)
			return
		}
		c.later(c.lateReason())
	case scmcore.ChecksOutcomeNone:
		c.judgeNone()
	default:
		reason := HandoffHoldReason(c.verdict.Outcome)
		if len(c.verdict.RequiredMissing) > 0 {
			if !c.settled() && !c.limitRunOut() {
				c.keepHolding(waitPollInterval)
				return
			}
			// The token cannot show whether a required check it never saw passed.
			reason = HandoffReasonOtherAppsUnreadable
		}
		c.end(reason)
	}
}

func (c *heldCheck) judgeNone() {
	absent := HandoffReasonNoChecks
	if c.checks.Total == domain.ChecksTotalRefused {
		absent = HandoffReasonOtherAppsUnreadable
	}
	switch {
	case c.conflictStuck():
		c.end(HandoffReasonMergeConflict)
	case c.status.Mergeability == domain.MergeabilityDirty:
		c.later(HandoffReasonMergeConflict)
	case c.settled() && c.secondLookFindsNothing():
		c.end(absent)
	default:
		c.later(absent)
	}
}

// secondLookFindsNothing asks the merge gate's reader, which can neither leave
// names out nor read what a restricted token hides, so it is not asked then.
func (c *heldCheck) secondLookFindsNothing() bool {
	if c.checks.IgnoredSeen || c.checks.Total != domain.ChecksTotalUnset {
		return true
	}
	gate, err := c.params.SCMAdapter.GetCIStatus(c.ctx, c.pr.PRNumber, c.pr.Owner, c.pr.Repo)
	if err != nil {
		c.log.Warn("held handoff second checks read failed", slog.Any("error", err))
		return false
	}
	// GitLab answers success for a skipped pipeline, which ran no check.
	found := scmcore.CIGate(gate)
	return found == scmcore.CIGateAbsent || found == scmcore.CIGateSuccess
}

// conflictStuck reports that a merge conflict keeps the checks from starting
// and no rebase is left to resolve it.
func (c *heldCheck) conflictStuck() bool {
	if !c.settled() || c.status.Mergeability != domain.MergeabilityDirty {
		return false
	}
	if _, exhausted := c.state.BudgetExhausted[c.pending.IssueID]; exhausted {
		return true
	}
	watch := watchOf(c.state, c.pending.IssueID, ReactionKindMergeConflict)
	return watch == nil || watch.escalationStands()
}

func (c *heldCheck) onlyMissingRequired() bool {
	return len(c.verdict.RequiredMissing) > 0 && !c.unfinished()
}

func (c *heldCheck) unfinished() bool {
	return len(c.verdict.RequiredUnfinished) > 0 || len(c.verdict.OptionalUnfinished) > 0 ||
		c.checks.Total == domain.ChecksTotalRunning
}

func (c *heldCheck) lateReason() HandoffHoldReason {
	if c.verdict.RequiredPassed {
		return HandoffReasonOptionalNotPassed
	}
	return HandoffReasonLimitReached
}

func (c *heldCheck) judgeFailed(markedHead bool) {
	issueID := c.pending.IssueID
	rkey := ReactionKey(issueID, ReactionKindCI)

	wait, held := holdOn(c.state, issueID, onFix)
	if wait == waitParked {
		c.waitParked()
		return
	}
	if c.limitRunOut() {
		c.stop(HandoffReasonLimitReached)
		return
	}
	if c.answeredByTriage() {
		return
	}
	if markedHead {
		// A mark without a fix that ended is older than the hold.
		if _, fixEnded := c.state.FixEnds[rkey]; fixEnded {
			c.keepHolding(waitPollInterval)
			return
		}
		c.stop(HandoffReasonFixesUsedUp)
		return
	}
	if held {
		c.stop(HandoffReasonFixRefused)
		return
	}
	if incumbent := retrySlotIncumbent(c.state, issueID); incumbent != nil {
		logRetrySlotDeferral(c.log, ReactionKindCI, incumbent)
		c.keepHolding(waitRetrySlot)
		return
	}

	attempts := c.state.ReactionAttempts[rkey]
	request := ciTriageRequest(c.params, c.pending, c.checks.Result, c.head, attempts)
	switch reactionTriageGate(c.state, c.params, c.pending, c.params.CITriage, request, c.log, c.ctx) {
	case triageWait:
		c.clearEndReason()
		c.pending.PendingRetryAt = c.now.Add(computeCIPendingDelay(c.base, c.pending.PendingAttempts))
		requeueReaction(c.state, rkey, c.pending, waitTriage)
	case triageHandled:
		c.keepHolding(waitPollInterval)
	case triageEscalate:
		c.end(HandoffReasonTriage)
	default:
		if attempts >= c.params.CIFeedback.MaxRetries {
			c.stop(HandoffReasonFixesUsedUp)
			return
		}
		c.clearEndReason()
		handleCIFailure(c.state, c.params, c.pending, c.checks.Result, c.head, c.now, c.base, c.log, c.ctx, c.metrics)
	}
}

// answeredByTriage applies an answer triage already gave for this head. An
// unread answer waits, because acting without it could end a handled head.
func (c *heldCheck) answeredByTriage() bool {
	disposition, found, err := c.params.Store.LatestReactionTriageDisposition(c.ctx, c.pending.IssueID, ReactionKindCI, c.head)
	switch {
	case err != nil:
		c.log.Warn("failed to read reaction triage outcome",
			slog.String("reaction_kind", ReactionKindCI),
			slog.Any("error", err),
		)
		c.keepHolding(waitBackoff)
	case found && disposition == string(TriageHandled):
		c.keepHolding(waitPollInterval)
	case found && disposition == string(TriageEscalate):
		c.end(HandoffReasonTriage)
	default:
		return false
	}
	return true
}

func (c *heldCheck) waitParked() {
	c.clearEndReason()
	c.backOff()
	c.pending.WatchRestartedAt = c.pending.PendingRetryAt
	holdReaction(c.state, ReactionKey(c.pending.IssueID, ReactionKindCI), c.pending, waitParked, c.params, c.now, c.log)
}

// stop ends a hold that no fix will follow. Only a failed required check ends
// it for reason; the rest waits out what has not finished.
func (c *heldCheck) stop(reason HandoffHoldReason) {
	switch {
	case len(c.verdict.RequiredFailed) > 0:
		c.end(reason)
	case c.unfinished() || len(c.verdict.RequiredMissing) > 0:
		c.later(c.lateReason())
	default:
		c.end(HandoffReasonOptionalNotPassed)
	}
}

func (c *heldCheck) limitRunOut() bool {
	return holdLimitRunOut(c.state, c.hold, c.params.CIFeedback, c.now)
}

func (c *heldCheck) later(reason HandoffHoldReason) {
	if c.limitRunOut() {
		c.end(reason)
		return
	}
	wait := waitPollInterval
	if c.hold.ReadFailed {
		wait = waitBackoff
	}
	c.keepHolding(wait)
}

func (c *heldCheck) keepHolding(wait string) {
	c.clearEndReason()
	c.lookLater(wait)
}

// A check that ends nothing voids the reason of an earlier end whose handoff
// write failed.
func (c *heldCheck) clearEndReason() {
	if c.hold.Record.EndReason == "" {
		return
	}
	c.hold.Record.EndReason = ""
	saveHandoffHold(c.ctx, c.params.Store, c.hold, c.log)
}

func (c *heldCheck) backOff() {
	c.pending.PendingAttempts++
	c.pending.PendingRetryAt = c.now.Add(computeCIPendingDelay(c.base, c.pending.PendingAttempts))
}

func (c *heldCheck) lookLater(wait string) {
	c.backOff()
	requeueReaction(c.state, ReactionKey(c.pending.IssueID, ReactionKindCI), c.pending, wait)
}

// end requeues the watch before it ends the hold, because the end may drop the
// watch or let an escalation stand on it.
func (c *heldCheck) end(reason HandoffHoldReason) {
	c.lookLater(waitPollInterval)
	endHandoffHold(c.ctx, c.state, c.params, c.hold, HandoffHoldEnd{
		Reason:         reason,
		Commit:         c.head,
		Checks:         c.checksBehind(reason),
		Count:          c.state.ReactionAttempts[ReactionKey(c.pending.IssueID, ReactionKindCI)],
		Permission:     c.permission,
		RequiredUnread: c.checks.RequiredUnread,
		RequiredPassed: c.verdict.RequiredPassed,
		ReadFailed:     c.hold.ReadFailed,
	}, c.now, c.log)
}

func (c *heldCheck) checksBehind(reason HandoffHoldReason) []string {
	v := c.verdict
	switch reason {
	case HandoffReasonOptionalNotPassed:
		return uniqueNames(v.OptionalFailed, v.OptionalUnfinished)
	case HandoffReasonTriage:
		return uniqueNames(v.RequiredFailed, v.OptionalFailed)
	case HandoffReasonLimitReached, HandoffReasonFixesUsedUp, HandoffReasonFixRefused:
		return uniqueNames(v.RequiredFailed, v.RequiredUnfinished, v.RequiredMissing)
	default:
		return nil
	}
}

func uniqueNames(lists ...[]string) []string {
	var names []string
	for _, name := range slices.Concat(lists...) {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// A short commit ID equals the full ID it abbreviates.
func sameCommit(a, b string) bool {
	return a != "" && b != "" && (strings.HasPrefix(a, b) || strings.HasPrefix(b, a))
}

func pullRequestChecksQuery(params ReconcileParams, pr *CIReactionData, status domain.PRMergeStatus) domain.PullRequestChecksQuery {
	return domain.PullRequestChecksQuery{
		Owner:      pr.Owner,
		Repo:       pr.Repo,
		PRNumber:   pr.PRNumber,
		HeadSHA:    status.HeadSHA,
		BaseBranch: status.BaseBranch,
		Ignore:     params.CIFeedback.IgnoreChecks,
	}
}

// storedHoldLabel returns empty also when the record cannot be read.
func storedHoldLabel(ctx context.Context, store ReconcileStore, issueID string, log *slog.Logger) string {
	record, _, err := store.GetReactionEscalation(ctx, issueID, ReactionKindCI)
	if err != nil {
		log.Warn("failed to read the handoff hold label", slog.Any("error", err))
		return ""
	}
	return record.HoldLabel
}

// A label that a park or another standing escalation of the issue uses stays on
// the issue and is theirs from then on. A refused removal keeps the label stored
// for the next call.
func removeHoldLabel(ctx context.Context, state *State, params ReconcileParams, issueID string, log *slog.Logger) {
	label := storedHoldLabel(ctx, params.Store, issueID, log)
	if label == "" {
		return
	}
	if !labelInUse(state, params, issueID, label) {
		if params.TrackerAdapter == nil {
			return
		}
		if err := params.TrackerAdapter.RemoveLabel(ctx, issueID, label); err != nil {
			log.Warn("failed to remove the handoff hold label",
				slog.String("label", label),
				slog.Any("error", err),
			)
			return
		}
	}
	if err := params.Store.SetReactionEscalationHoldLabel(ctx, issueID, ReactionKindCI, ""); err != nil {
		log.Warn("failed to clear the stored handoff hold label", slog.Any("error", err))
	}
}

func labelInUse(state *State, params ReconcileParams, issueID, label string) bool {
	if park := state.Parked[issueID]; park != nil && strings.EqualFold(park.Label, label) {
		return true
	}
	for _, entry := range state.PendingReactions {
		if entry.IssueID == issueID && entry.Kind != ReactionKindCI && entry.escalationStands() &&
			strings.EqualFold(escalationLabelOf(params, entry.Kind), label) {
			return true
		}
	}
	return false
}

func escalationLabelOf(params ReconcileParams, kind string) string {
	var escalation, label string
	switch kind {
	case ReactionKindReview:
		escalation, label = params.ReviewConfig.Escalation, params.ReviewConfig.EscalationLabel
	case ReactionKindBotReview:
		escalation, label = params.BotReviewConfig.Escalation, params.BotReviewConfig.EscalationLabel
	case ReactionKindMergeConflict:
		escalation, label = params.MergeConflictConfig.Escalation, params.MergeConflictConfig.EscalationLabel
	case ReactionKindAutoMerge:
		escalation, label = params.AutoMergeConfig.Escalation, params.AutoMergeConfig.EscalationLabel
	case ReactionKindMergeCompletion:
		escalation, label = params.MergeCompletionConfig.Escalation, params.MergeCompletionConfig.EscalationLabel
	}
	if escalation != "label" {
		return ""
	}
	return label
}
