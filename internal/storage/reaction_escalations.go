package storage

import (
	"context"
	"time"
)

// ReactionEscalation is the durable record of one reaction kind's
// escalation on an issue. EscalatedAt is nil once the escalation ended;
// the row then keeps Subject so a later escalation of the same subject
// applies no second action. HoldLabel is the label that the end of a
// handoff hold put on the issue, empty when none.
type ReactionEscalation struct {
	IssueID     string
	Kind        string
	Subject     string
	EscalatedAt *time.Time
	Trigger     string
	Attempts    int
	PRNumber    int
	PROwner     string
	PRRepo      string
	PRBranch    string
	HoldLabel   string
}

// ReactionEscalationStore records the reaction escalations of each issue.
// Only SetReactionEscalationHoldLabel writes HoldLabel: saving or ending an
// escalation keeps the stored one. Setting it on an issue and kind without a
// record creates one whose escalation does not stand.
type ReactionEscalationStore interface {
	GetReactionEscalation(ctx context.Context, issueID, kind string) (ReactionEscalation, bool, error)
	SaveReactionEscalation(ctx context.Context, rec ReactionEscalation) error
	EndReactionEscalation(ctx context.Context, issueID, kind string) error
	SetReactionEscalationHoldLabel(ctx context.Context, issueID, kind, label string) error
	DeleteReactionEscalations(ctx context.Context, issueID string) error
	ListStandingReactionEscalations(ctx context.Context) ([]ReactionEscalation, error)
}
