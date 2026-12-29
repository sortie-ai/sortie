package github

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/httpkit"
	"github.com/sortie-ai/sortie/internal/scm/scmcore"
)

var _ domain.OutdatedCommentFactsReader = (*GitHubSCMAdapter)(nil)

type githubActivity struct {
	Before    string `json:"before"`
	Timestamp string `json:"timestamp"`
}

// FetchOutdatedCommentFacts implements [domain.OutdatedCommentFactsReader].
// CodeChangedAt is when the head branch last moved off the commit a thread is
// anchored to. It is zero when the head repository is gone, when the token may
// not read that repository's activity log, or when the log shows no such move.
func (a *GitHubSCMAdapter) FetchOutdatedCommentFacts(ctx context.Context, prNumber int, owner, repo string, commentIDs []string) (map[string]domain.OutdatedCommentFacts, error) {
	comments, err := a.fetchAllReviewComments(ctx, prNumber, owner, repo)
	if err != nil {
		return nil, err
	}
	moves, err := a.fetchHeadMoves(ctx, prNumber, owner, repo)
	if err != nil {
		return nil, err
	}

	facts := make(map[string]domain.OutdatedCommentFacts, len(commentIDs))
	for _, comment := range comments {
		commentID := strconv.FormatInt(comment.ID, 10)
		if !slices.Contains(commentIDs, commentID) {
			continue
		}
		facts[commentID] = domain.OutdatedCommentFacts{
			Reply:         comment.InReplyToID != nil,
			CodeChangedAt: scmcore.AnchorLeftAt(comment.CommitID, moves),
		}
	}
	return facts, nil
}

// fetchHeadMoves returns the moves of the pull request's head branch, newest
// first. A log that is out of the token's reach yields none rather than an
// error: failing would block all review feedback over one permission.
func (a *GitHubSCMAdapter) fetchHeadMoves(ctx context.Context, prNumber int, owner, repo string) ([]scmcore.HeadMove, error) {
	pr, err := a.fetchPullRequest(ctx, prNumber, owner, repo)
	if err != nil {
		return nil, err
	}
	headOwner, headRepo, found := strings.Cut(pr.Head.Repo.FullName, "/")
	if !found {
		return nil, nil
	}

	path := fmt.Sprintf("/repos/%s/%s/activity", url.PathEscape(headOwner), url.PathEscape(headRepo))
	params := url.Values{"ref": {"refs/heads/" + pr.Head.Ref}, "per_page": {"100"}}

	paginator := httpkit.NewLinkPaginator(a.client, path, params, decodeHeadMoves, httpkit.PaginatorOptions{
		MaxPages: maxReviewPages,
		OnLimitReached: func(limit int) {
			slog.WarnContext(ctx, "branch activity response truncated at page limit",
				slog.String("owner", headOwner),
				slog.String("repo", headRepo),
				slog.Int("pr_number", prNumber),
				slog.Int("max_pages", limit))
		},
	})

	moves, err := paginator.All(ctx)
	if err != nil {
		scmErr := scmcore.AsSCMError(err)
		if scmErr.Kind == domain.ErrSCMAuth || scmErr.Kind == domain.ErrSCMNotFound {
			return nil, nil
		}
		return nil, scmErr
	}
	return moves, nil
}

func decodeHeadMoves(body []byte) ([]scmcore.HeadMove, error) {
	var batch []githubActivity
	if err := json.Unmarshal(body, &batch); err != nil {
		return nil, &domain.SCMError{
			Kind:    domain.ErrSCMPayload,
			Message: "failed to parse branch activity response",
			Err:     err,
		}
	}
	moves := make([]scmcore.HeadMove, 0, len(batch))
	for _, activity := range batch {
		moves = append(moves, scmcore.HeadMove{
			From: activity.Before,
			At:   scmcore.ParseTimestampOrZero(activity.Timestamp),
		})
	}
	return moves, nil
}
