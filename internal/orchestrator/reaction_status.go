package orchestrator

import (
	"context"
	"log/slog"
	"time"

	"github.com/sortie-ai/sortie/internal/domain"
)

// Reasons a pending reaction waits for its next check.
const (
	waitPollInterval = "poll_interval"
	waitDebounce     = "debounce"
	waitBackoff      = "backoff"
	waitRetrySlot    = "retry_slot"
	waitTriage       = "triage"
	waitParked       = "parked"
	waitIssueState   = "issue_state"
	waitBudget       = "budget"
)

// requeueReaction returns entry to the pending set under key and records why
// it waits for its next check.
//
// A check that a request brought forward gives back the due time and backoff
// count the entry had before the request, so asking early never delays a
// later check.
func requeueReaction(state *State, key string, entry *PendingReaction, wait string) {
	if !entry.dueBeforeRequest.IsZero() {
		entry.PendingRetryAt = entry.dueBeforeRequest
		entry.PendingAttempts = min(entry.PendingAttempts, entry.attemptsBeforeRequest)
		entry.dueBeforeRequest = time.Time{}
		entry.attemptsBeforeRequest = 0
	}
	entry.Wait = wait
	state.PendingReactions[key] = entry
}

// holdReaction needs PendingRetryAt and WatchRestartedAt set by the caller, and
// Wait left as the previous check set it, which tells a new hold from a
// continuing one.
func holdReaction(state *State, key string, pending *PendingReaction, wait string, params ReconcileParams, now time.Time, log *slog.Logger) {
	if pending.heldSince.IsZero() || !isHoldWait(pending.Wait) {
		pending.heldSince = now
	}
	// The retention sweep may by then have removed the checkout that carries
	// the pull request's branch.
	if params.RetentionDays > 0 && now.Sub(pending.heldSince) > time.Duration(params.RetentionDays)*24*time.Hour {
		cancelReactionTriage(pending)
		forgetWatchCounts(state, key, pending.Kind, params)
		log.Warn("reaction hold outlasted the workspace retention, dropping",
			slog.String("reaction_kind", pending.Kind),
			slog.String("wait", wait),
			slog.Int("retention_days", params.RetentionDays),
		)
		return
	}
	requeueReaction(state, key, pending, wait)
}

// A spent comment budget outlives its watch, so that a watch seeded again cannot
// reopen it over comments every turn already carried, or report them again. The
// handed-off cache goes at any count, because the next check reloads it.
func forgetWatchCounts(state *State, key, kind string, params ReconcileParams) {
	switch kind {
	case ReactionKindReview:
		if state.ReactionAttempts[key] < params.ReviewConfig.MaxContinuationTurns {
			delete(state.ReactionAttempts, key)
		}
		delete(state.ReactionHandedOffComments, key)
	case ReactionKindBotReview:
		if state.ReactionAttempts[key] < params.BotReviewConfig.MaxContinuationTurns {
			delete(state.ReactionAttempts, key)
			delete(state.ReactionReportedComments, key)
		}
		delete(state.ReactionHandedOffComments, key)
	default:
		delete(state.ReactionAttempts, key)
	}
}

func isHoldWait(wait string) bool {
	return wait == waitIssueState || wait == waitParked || wait == waitBudget
}

// An ended fix may have left its subject unfixed, so its mark stops deciding.
// The wait that remains covers a run that may still push and a forge that does
// not show a push yet.
func markHolds(state *State, issueID, kind, subject string, marked bool, now time.Time) bool {
	end, ended := state.FixEnds[ReactionKey(issueID, kind)]
	if !ended {
		return marked
	}
	if end.subject != "" && subject != end.subject {
		return false
	}
	return state.Running[issueID] != nil || now.Sub(end.at) < recordingLag
}

// reactionWaits reports whether entry's next check is still in the future at
// now. Once now reaches the due time a request replaced, it forgets that due
// time, because the check is one the entry had anyway.
func reactionWaits(entry *PendingReaction, now time.Time) bool {
	if !entry.dueBeforeRequest.IsZero() && !now.Before(entry.dueBeforeRequest) {
		entry.dueBeforeRequest = time.Time{}
		entry.attemptsBeforeRequest = 0
	}
	return now.Before(entry.PendingRetryAt)
}

// notePullRequestURL keeps the link status reports; an empty one changes
// nothing.
func notePullRequestURL(entry *PendingReaction, status domain.PRMergeStatus) {
	if status.URL != "" {
		entry.PullRequestURL = status.URL
	}
}

// pullRequestRead is the outcome of one mergeability read. made is false
// when no read happened.
type pullRequestRead struct {
	status domain.PRMergeStatus
	made   bool
	err    error
}

// readPullRequestURL reads entry's pull request once and keeps its link when
// entry holds none, reporting the read it made. A failed read is logged at
// Debug and changes nothing else: no backoff, no wait reason, no
// PendingAttempts.
func readPullRequestURL(ctx context.Context, scm domain.SCMAdapter, entry *PendingReaction, log *slog.Logger) pullRequestRead {
	if entry.PullRequestURL != "" {
		return pullRequestRead{}
	}
	return readPullRequest(ctx, scm, entry, log)
}

// readPullRequest reads entry's pull request and keeps its link, whether or
// not entry already holds one.
func readPullRequest(ctx context.Context, scm domain.SCMAdapter, entry *PendingReaction, log *slog.Logger) pullRequestRead {
	pr := pullRequestOf(entry)
	status, err := scm.GetMergeability(ctx, pr.Number, pr.Owner, pr.Repo)
	if err != nil {
		log.DebugContext(ctx, "pull request link read failed", slog.Any("error", err))
		return pullRequestRead{made: true, err: err}
	}
	notePullRequestURL(entry, status)
	return pullRequestRead{status: status, made: true}
}

// pullRequestRef is the pull request a pending reaction's kind data records.
type pullRequestRef struct {
	Number  int
	Owner   string
	Repo    string
	Branch  string
	HeadSHA string
}

// pullRequestOf returns the pull request entry's kind data records, branch
// and head empty where the kind keeps none; the zero value for other data.
func pullRequestOf(entry *PendingReaction) pullRequestRef {
	switch data := entry.KindData.(type) {
	case *CIReactionData:
		return pullRequestRef{Number: data.PRNumber, Owner: data.Owner, Repo: data.Repo, Branch: data.Branch, HeadSHA: data.SHA}
	case *ReviewReactionData:
		return pullRequestRef{Number: data.PRNumber, Owner: data.Owner, Repo: data.Repo, Branch: data.Branch, HeadSHA: data.SHA}
	case *BotReviewReactionData:
		return pullRequestRef{Number: data.PRNumber, Owner: data.Owner, Repo: data.Repo, Branch: data.Branch, HeadSHA: data.SHA}
	case *AutoMergeReactionData:
		return pullRequestRef{Number: data.PRNumber, Owner: data.Owner, Repo: data.Repo, Branch: data.Branch, HeadSHA: data.SHA}
	case *MergeConflictReactionData:
		return pullRequestRef{Number: data.PRNumber, Owner: data.Owner, Repo: data.Repo, Branch: data.Branch, HeadSHA: data.SHA}
	case *LabelReviewReactionData:
		return pullRequestRef{Number: data.PRNumber, Owner: data.Owner, Repo: data.Repo}
	case *LabelFixReactionData:
		return pullRequestRef{Number: data.PRNumber, Owner: data.Owner, Repo: data.Repo, Branch: data.Branch}
	case *MergeCompletionReactionData:
		return pullRequestRef{Number: data.PRNumber, Owner: data.Owner, Repo: data.Repo}
	default:
		return pullRequestRef{}
	}
}

// continuationTargetOf returns the target of the continuation that fixes the
// pull request entry watches, on the given try of its reaction.
func continuationTargetOf(entry *PendingReaction, attempt int) ContinuationTarget {
	pr := pullRequestOf(entry)
	return ContinuationTarget{PRNumber: pr.Number, Owner: pr.Owner, Repo: pr.Repo, Branch: pr.Branch, Attempt: attempt}
}

// watchWindowElapsed reports whether entry's watch window of length ttl has
// run out; a zero ttl and a standing escalation never age out. The window of a
// held issue does not run: each call restarts it, so that it is measured from
// the handoff.
func watchWindowElapsed(state *State, entry *PendingReaction, ttl time.Duration, now time.Time) bool {
	if handoffHeld(state, entry.IssueID) {
		entry.WatchRestartedAt = now
		return false
	}
	return ttl > 0 && !entry.escalationStands() && now.Sub(watchWindowStart(entry)) > ttl
}

// watchWindowStart returns when entry's watch window began: its last
// restart, or its creation.
func watchWindowStart(entry *PendingReaction) time.Time {
	if !entry.WatchRestartedAt.IsZero() {
		return entry.WatchRestartedAt
	}
	return entry.CreatedAt
}
