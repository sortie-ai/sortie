package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/scm/scmcore"
)

// recordingLag allows for a platform that records a push late: a reply
// written in that gap looks older than the change, and the run that pushed
// can already be over.
const recordingLag = time.Minute

// commentRequest names the comments of one review-family reaction kind on one
// pull request. botUsernames is the bot allowlist, which the bot-review kind
// selects by and the review kind excludes.
type commentRequest struct {
	kind         string
	issueID      string
	prNumber     int
	owner        string
	repo         string
	botUsernames []string
}

// errCommentStateUnread marks a failed store read, which a caller defers on
// without counting it against the platform.
var errCommentStateUnread = errors.New("stored comment state unread")

// fetchActionableComments returns, in platform order, the comments a run may
// be given, and how many comments that are not outdated the allowlist removed.
// An outdated comment is returned only when it is not older than the upgrade
// that began delivering such comments, no run was given it, and [reachesRun]
// holds.
//
// A failed store read wraps [errCommentStateUnread]; a failed platform read is
// returned as the adapter reported it. It may load the kind's handed-off set
// into state, so it must run on the event loop.
func fetchActionableComments(ctx context.Context, state *State, adapter domain.SCMAdapter, store ReconcileStore, req commentRequest, log *slog.Logger) ([]domain.ReviewComment, int, error) {
	var comments []domain.ReviewComment
	var err error
	switch req.kind {
	case ReactionKindReview:
		comments, err = adapter.FetchPendingReviews(ctx, req.prNumber, req.owner, req.repo)
	default:
		comments, err = adapter.FetchBotReviewComments(ctx, req.prNumber, req.owner, req.repo, req.botUsernames)
	}
	if err != nil {
		return nil, 0, err
	}

	var allowed []domain.ReviewComment
	excluded := 0
	for _, c := range comments {
		// The adapter already applied the platform's bot marker, and a comment
		// with no known author is never treated as a bot.
		if req.kind == ReactionKindReview && c.Reviewer != "" && scmcore.IsBotAuthor(c.Reviewer, false, req.botUsernames) {
			if !c.Outdated {
				excluded++
			}
			continue
		}
		allowed = append(allowed, c)
	}

	delivered, err := outdatedCommentsToDeliver(ctx, state, adapter, store, req, allowed, log)
	if err != nil {
		return nil, 0, err
	}
	actionable := slices.DeleteFunc(allowed, func(c domain.ReviewComment) bool {
		_, deliver := delivered[c.ID]
		return c.Outdated && !deliver
	})
	return actionable, excluded, nil
}

// outdatedCommentsToDeliver returns the IDs of the outdated comments that
// still go to a run. The cutover and the handed-off set are read before the
// platform is asked, so a comment either of them settles costs no request.
func outdatedCommentsToDeliver(ctx context.Context, state *State, adapter domain.SCMAdapter, store ReconcileStore, req commentRequest, comments []domain.ReviewComment, log *slog.Logger) (map[string]struct{}, error) {
	reader, ok := adapter.(domain.OutdatedCommentFactsReader)
	if !ok || !slices.ContainsFunc(comments, func(c domain.ReviewComment) bool { return c.Outdated }) {
		return nil, nil
	}

	cutover, err := store.OutdatedCommentCutover(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: read outdated comment cutover: %w", errCommentStateUnread, err)
	}
	// An unknown upgrade time would open every old thread at once.
	if cutover.IsZero() {
		return nil, nil
	}
	if err := loadHandedOffComments(ctx, state, store, req.issueID, req.kind); err != nil {
		return nil, fmt.Errorf("%w: load handed-off comments: %w", errCommentStateUnread, err)
	}
	given := state.ReactionHandedOffComments[ReactionKey(req.issueID, req.kind)]

	var open []domain.ReviewComment
	var openIDs []string
	for _, c := range comments {
		if _, handedOff := given[c.ID]; !c.Outdated || handedOff || c.SubmittedAt.Before(cutover) {
			continue
		}
		open = append(open, c)
		openIDs = append(openIDs, c.ID)
	}
	if len(open) == 0 {
		return nil, nil
	}

	facts, err := reader.FetchOutdatedCommentFacts(ctx, req.prNumber, req.owner, req.repo, openIDs)
	if err != nil {
		return nil, err
	}

	delivered := make(map[string]struct{}, len(open))
	dropped := 0
	for _, c := range open {
		commentFacts, known := facts[c.ID]
		if !known {
			continue
		}
		reaches, err := reachesRun(ctx, state, store, req.issueID, c, commentFacts)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errCommentStateUnread, err)
		}
		if !reaches {
			dropped++
			continue
		}
		delivered[c.ID] = struct{}{}
	}
	if dropped > 0 {
		log.Debug("outdated comments reach no run",
			slog.String("reaction_kind", req.kind),
			slog.Int("dropped_count", dropped),
		)
	}
	return delivered, nil
}

// reachesRun reports whether an outdated comment no run was given still goes
// to one. It returns an error only when run history cannot be read.
//
// Only evidence drops a reply, because it may be about the new code. A first
// comment is about the code that changed, so it needs a run that was live at
// the change and may have missed it.
func reachesRun(ctx context.Context, state *State, store ReconcileStore, issueID string, comment domain.ReviewComment, facts domain.OutdatedCommentFacts) (bool, error) {
	changedAt := facts.CodeChangedAt
	if changedAt.IsZero() {
		return facts.Reply, nil
	}
	if facts.Reply && !comment.SubmittedAt.Before(changedAt.Add(-recordingLag)) {
		return true, nil
	}
	if !comment.SubmittedAt.Before(changedAt) {
		return false, nil
	}
	return runLiveAt(ctx, state, store, issueID, changedAt)
}

// runLiveAt reports whether a run of the issue was live at the given time. A
// run that started later does not count, or every new run would bring settled
// comments back.
func runLiveAt(ctx context.Context, state *State, store ReconcileStore, issueID string, at time.Time) (bool, error) {
	if entry := state.Running[issueID]; entry != nil && !entry.StartedAt.After(at) {
		return true, nil
	}
	live, err := store.RunLiveAt(ctx, issueID, at, recordingLag)
	if err != nil {
		return false, fmt.Errorf("read run history: %w", err)
	}
	return live, nil
}
