package gitlab

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/scm/scmcore"
)

var _ domain.OutdatedCommentFactsReader = (*GitLabSCMAdapter)(nil)

// gitlabDiscussion is one thread from the merge-request discussions route,
// its notes oldest first. The notes route carries no thread identity, so
// only this route tells a reply from the note that opened the thread.
type gitlabDiscussion struct {
	Notes []gitlabNote `json:"notes"`
}

// FetchOutdatedCommentFacts implements [domain.OutdatedCommentFactsReader].
// CodeChangedAt is zero when no diff version replaced the refs a note is
// anchored to, or when the time of that version does not parse.
func (a *GitLabSCMAdapter) FetchOutdatedCommentFacts(ctx context.Context, prNumber int, owner, repo string, commentIDs []string) (map[string]domain.OutdatedCommentFacts, error) {
	discussions, err := a.fetchDiscussions(ctx, prNumber, owner, repo)
	if err != nil {
		return nil, err
	}
	// Reading the versions after the discussions keeps a push that lands in
	// between from anchoring a note to a version the list does not hold.
	versions, err := a.fetchDiffVersions(ctx, prNumber, owner, repo)
	if err != nil {
		return nil, err
	}
	moves := versionMoves(versions)

	facts := make(map[string]domain.OutdatedCommentFacts, len(commentIDs))
	for _, discussion := range discussions {
		for i, note := range discussion.Notes {
			id := strconv.FormatInt(note.ID, 10)
			if !slices.Contains(commentIDs, id) {
				continue
			}
			fact := domain.OutdatedCommentFacts{Reply: i > 0}
			if position := note.Position; position != nil {
				anchor := diffAnchor(position.BaseSHA, position.StartSHA, position.HeadSHA)
				fact.CodeChangedAt = scmcore.AnchorLeftAt(anchor, moves)
			}
			facts[id] = fact
		}
	}
	return facts, nil
}

func (a *GitLabSCMAdapter) fetchDiscussions(ctx context.Context, prNumber int, owner, repo string) ([]gitlabDiscussion, error) {
	path := "/projects/" + projectPath(owner, repo) + "/merge_requests/" + strconv.Itoa(prNumber) + "/discussions"

	return paginateSCM(ctx, a.client, a.log, path, nil, func(body []byte) ([]gitlabDiscussion, error) {
		var batch []gitlabDiscussion
		if err := json.Unmarshal(body, &batch); err != nil {
			return nil, &domain.SCMError{
				Kind:    domain.ErrSCMPayload,
				Message: "failed to parse merge request discussions response",
				Err:     err,
			}
		}
		return batch, nil
	})
}

// versionMoves requires versions newest first, as GitLab lists them.
func versionMoves(versions []gitlabDiffVersion) []scmcore.HeadMove {
	var moves []scmcore.HeadMove
	for i := 1; i < len(versions); i++ {
		replaced := versions[i]
		moves = append(moves, scmcore.HeadMove{
			From: diffAnchor(replaced.BaseCommitSHA, replaced.StartCommitSHA, replaced.HeadCommitSHA),
			At:   scmcore.ParseTimestampOrZero(versions[i-1].CreatedAt),
		})
	}
	return moves
}

// diffAnchor takes all three refs because a target-branch change can
// outdate a thread in a version that keeps the head.
func diffAnchor(baseSHA, startSHA, headSHA string) string {
	return baseSHA + " " + startSHA + " " + headSHA
}
