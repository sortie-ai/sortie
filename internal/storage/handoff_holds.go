package storage

import (
	"context"
)

// HandoffHold is one stored handoff hold: a handoff kept back until a
// condition on the issue's pull request is met. An issue has at most one hold
// per Condition. StartedAt and ClockStartedAt are RFC 3339 in UTC.
type HandoffHold struct {
	IssueID        string
	Condition      string
	Target         string
	Identifier     string
	DisplayID      string // empty when the tracker needs no qualified form
	IssueTitle     string
	IssueURL       string
	HeldState      string // empty when the tracker state was not read
	PRNumber       int
	PROwner        string
	PRRepo         string
	PRBranch       string
	PushedSHA      string
	PreviousHead   string
	StartedAt      string
	ClockStartedAt string
	FixesUsed      int
	RuleName       string
	StagePrevious  string
	EndReason      string
	Announced      bool
}

// HandoffHoldStore records the handoff holds. SaveHandoffHold replaces the
// hold of the same issue and condition. Deleting an absent hold succeeds.
type HandoffHoldStore interface {
	ListHandoffHolds(ctx context.Context) ([]HandoffHold, error)
	SaveHandoffHold(ctx context.Context, hold HandoffHold) error
	DeleteHandoffHold(ctx context.Context, issueID, condition string) error
}
