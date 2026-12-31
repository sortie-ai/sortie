package sqlite

import (
	"context"
	"fmt"

	"github.com/sortie-ai/sortie/internal/storage"
)

var _ storage.HandoffHoldStore = (*Store)(nil)

const handoffHoldColumns = `issue_id, condition, target, identifier, display_id, issue_title, issue_url,
	held_state, pr_number, pr_owner, pr_repo, pr_branch, pushed_sha, previous_head, started_at,
	clock_started_at, fixes_used, rule_name, stage_previous, end_reason, announced`

// ListHandoffHolds returns every stored hold ordered by issue and condition.
// It returns an empty non-nil slice when none exist.
func (s *Store) ListHandoffHolds(ctx context.Context) ([]storage.HandoffHold, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+handoffHoldColumns+`
		FROM handoff_holds
		ORDER BY issue_id, condition`)
	if err != nil {
		return nil, fmt.Errorf("list handoff holds: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only query; close error is non-actionable

	holds := []storage.HandoffHold{}
	for rows.Next() {
		var h storage.HandoffHold
		if err := rows.Scan(
			&h.IssueID, &h.Condition, &h.Target, &h.Identifier, &h.DisplayID, &h.IssueTitle, &h.IssueURL,
			&h.HeldState, &h.PRNumber, &h.PROwner, &h.PRRepo, &h.PRBranch, &h.PushedSHA, &h.PreviousHead, &h.StartedAt,
			&h.ClockStartedAt, &h.FixesUsed, &h.RuleName, &h.StagePrevious, &h.EndReason, &h.Announced,
		); err != nil {
			return nil, fmt.Errorf("scan handoff hold: %w", err)
		}
		holds = append(holds, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list handoff holds: %w", err)
	}
	return holds, nil
}

// SaveHandoffHold inserts hold or replaces the hold of the same issue and
// condition.
func (s *Store) SaveHandoffHold(ctx context.Context, hold storage.HandoffHold) error {
	return saveHandoffHold(ctx, s.db, hold)
}

func saveHandoffHold(ctx context.Context, ex statementExecer, hold storage.HandoffHold) error {
	_, err := ex.ExecContext(ctx, `
		INSERT OR REPLACE INTO handoff_holds (`+handoffHoldColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		hold.IssueID, hold.Condition, hold.Target, hold.Identifier, hold.DisplayID, hold.IssueTitle, hold.IssueURL,
		hold.HeldState, hold.PRNumber, hold.PROwner, hold.PRRepo, hold.PRBranch, hold.PushedSHA, hold.PreviousHead, hold.StartedAt,
		hold.ClockStartedAt, hold.FixesUsed, hold.RuleName, hold.StagePrevious, hold.EndReason, hold.Announced,
	)
	if err != nil {
		return fmt.Errorf("save handoff hold %q: %w", hold.IssueID, err)
	}
	return nil
}

// DeleteHandoffHold removes the hold of the given issue and condition. It is
// a no-op, not an error, when no such hold exists.
func (s *Store) DeleteHandoffHold(ctx context.Context, issueID, condition string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM handoff_holds WHERE issue_id = ? AND condition = ?`,
		issueID, condition)
	if err != nil {
		return fmt.Errorf("delete handoff hold %q: %w", issueID, err)
	}
	return nil
}
