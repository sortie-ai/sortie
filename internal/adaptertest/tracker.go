// Package adaptertest provides shared conformance assertions for tracker
// and source-control adapter test suites. Each assertion pins one clause
// of the [domain.TrackerAdapter] or [domain.SCMAdapter] contract that
// otherwise lives only in prose, so a per-adapter suite can call it
// instead of re-deriving the check. No assertion constructs an adapter,
// starts a server, or reads a fixture; the calling suite owns those.
package adaptertest

import (
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/registry"
)

// AssertIssueNormalized pins the normalization clause every tracker
// adapter's candidate-issue output must satisfy: a stable ID and a
// human-readable Identifier are both set, and Labels is a non-nil slice
// whose entries are already lowercased.
func AssertIssueNormalized(t *testing.T, issue domain.Issue) {
	t.Helper()

	if issue.ID == "" {
		t.Error("AssertIssueNormalized: issue.ID is empty, want a stable tracker-internal identifier")
	}
	if issue.Identifier == "" {
		t.Error("AssertIssueNormalized: issue.Identifier is empty, want a human-readable ticket key")
	}
	if issue.Labels == nil {
		t.Error("AssertIssueNormalized: issue.Labels is nil, want a non-nil slice even when the issue carries no labels")
	}
	for _, label := range issue.Labels {
		if lower := strings.ToLower(label); lower != label {
			t.Errorf("AssertIssueNormalized: label %q is not lowercased, want %q", label, lower)
		}
	}
}

// AssertCommentsAscending pins the ordering clause a fetched comment list
// must satisfy: every CreatedAt parses through [domain.Comment.CreatedTime]
// and the instants are sorted oldest first.
func AssertCommentsAscending(t *testing.T, comments []domain.Comment) {
	t.Helper()

	var prev time.Time
	for i, c := range comments {
		created, err := c.CreatedTime()
		if err != nil {
			t.Errorf("AssertCommentsAscending: comment[%d].CreatedAt %q does not parse: %v", i, c.CreatedAt, err)
			return
		}
		if i > 0 && created.Before(prev) {
			t.Errorf("AssertCommentsAscending: comment[%d].CreatedAt %q is before comment[%d].CreatedAt %q, want oldest first",
				i, c.CreatedAt, i-1, comments[i-1].CreatedAt)
		}
		prev = created
	}
}

// AssertPostedCommentListed pins the [domain.TrackerAdapter.CommentIssue]
// clause that a nil-error call returns a non-empty identity equal to the
// Comment.ID the tracker's read path reports for the created comment.
// commentID is the value CommentIssue returned and comments is the list
// fetched afterwards; exactly one entry must carry that ID.
func AssertPostedCommentListed(t *testing.T, commentID string, comments []domain.Comment) {
	t.Helper()

	ids := make([]string, len(comments))
	n := 0
	for i, c := range comments {
		ids[i] = c.ID
		if c.ID == commentID {
			n++
		}
	}
	if commentID == "" {
		t.Errorf("AssertPostedCommentListed: CommentIssue returned an empty identity, want non-empty (listed IDs %q)", ids)
		return
	}
	if n != 1 {
		t.Errorf("AssertPostedCommentListed: identity %q appears %d times among listed IDs %q, want exactly 1", commentID, n, ids)
	}
}

// AssertEmptyNonNil pins the clause that an operation returning no
// results MUST return a non-nil empty slice rather than nil, so a
// template or caller iterating the result never distinguishes "no
// results" from "not fetched" by a nil check. op names the operation
// under test for the failure message.
func AssertEmptyNonNil[T any](t *testing.T, got []T, op string) {
	t.Helper()

	if got == nil {
		t.Errorf("AssertEmptyNonNil: %s returned a nil slice, want a non-nil empty slice", op)
	}
	if len(got) != 0 {
		t.Errorf("AssertEmptyNonNil: %s returned %d elements, want zero", op, len(got))
	}
}

// AssertStateMapOmitsMissing pins the clause that a state-batch operation
// omits an unresolvable id from its returned map rather than including it
// with a placeholder value: every key in got must have been present in
// requested, and every value must be non-empty.
func AssertStateMapOmitsMissing(t *testing.T, requested []string, got map[string]string) {
	t.Helper()

	for id, state := range got {
		if !slices.Contains(requested, id) {
			t.Errorf("AssertStateMapOmitsMissing: got map carries key %q, which was not in requested", id)
		}
		if state == "" {
			t.Errorf("AssertStateMapOmitsMissing: got map carries an empty state for key %q, want the key omitted instead", id)
		}
	}
}

// AssertTrackerErrorKind pins the clause that a tracker adapter failure
// unwraps to a [*domain.TrackerError] of the expected normalized kind.
func AssertTrackerErrorKind(t *testing.T, err error, want domain.TrackerErrorKind) {
	t.Helper()

	var trackerErr *domain.TrackerError
	if !errors.As(err, &trackerErr) {
		t.Errorf("AssertTrackerErrorKind: error %v does not unwrap to *domain.TrackerError, want kind %q", err, want)
		return
	}
	if trackerErr.Kind != want {
		t.Errorf("AssertTrackerErrorKind: kind = %q, want %q", trackerErr.Kind, want)
	}
}

// AssertNoRequestOnEmptyInput pins the clause that a batch operation
// given an empty input issues no request to the tracker. calls is the
// number of requests the caller's fake recorded; op names the operation
// under test for the failure message.
func AssertNoRequestOnEmptyInput(t *testing.T, calls int, op string) {
	t.Helper()

	if calls != 0 {
		t.Errorf("AssertNoRequestOnEmptyInput: %s issued %d request(s) for empty input, want zero", op, calls)
	}
}

// AssertLabelAddIsAdditive pins the clause that AddLabel only adds: every
// label present before the call is still present after, and added is
// present after.
func AssertLabelAddIsAdditive(t *testing.T, before, after []string, added string) {
	t.Helper()

	for _, label := range before {
		if !slices.Contains(after, label) {
			t.Errorf("AssertLabelAddIsAdditive: pre-existing label %q is missing after AddLabel", label)
		}
	}
	if !slices.ContainsFunc(after, func(label string) bool { return strings.EqualFold(label, added) }) {
		t.Errorf("AssertLabelAddIsAdditive: added label %q is missing after AddLabel", added)
	}
}

// AssertLabelVisible pins the visibility clause of a label write: issue,
// as FetchIssueByID returned it, carries label exactly when present is
// true, and so does the element of candidates with the same ID. The label
// is compared exactly, not ignoring case, because adapters normalize it to
// lowercase. The assertion fails when candidates holds no element for the
// issue, since that listing asserts nothing.
func AssertLabelVisible(t *testing.T, label string, present bool, issue domain.Issue, candidates []domain.Issue) {
	t.Helper()

	if got := slices.Contains(issue.Labels, label); got != present {
		t.Errorf("AssertLabelVisible: issue %q labels %v: label %q present = %t, want %t", issue.ID, issue.Labels, label, got, present)
	}

	idx := slices.IndexFunc(candidates, func(c domain.Issue) bool { return c.ID == issue.ID })
	if idx < 0 {
		t.Errorf("AssertLabelVisible: candidates hold no issue with ID %q, want the issue in the listing", issue.ID)
		return
	}
	if got := slices.Contains(candidates[idx].Labels, label); got != present {
		t.Errorf("AssertLabelVisible: candidate %q labels %v: label %q present = %t, want %t", issue.ID, candidates[idx].Labels, label, got, present)
	}
}

// AssertCandidateBlockerSource pins the clause that a candidate issue's
// blocker fields agree with the blocker source its adapter declared.
// wantBlockers is the number of blockers the caller's fixture defines
// for that issue.
//
// For a per-issue source the caller must pass a candidate whose own
// payload does not prove the issue has no dependencies, because that is
// the only candidate whose unresolved marking the assertion can check;
// the assertion fails when such a candidate is not marked. A caller
// whose fixture carries no such candidate is asserting nothing, so the
// assertion says that in its failure message rather than passing.
func AssertCandidateBlockerSource(t *testing.T, source registry.BlockerSource, issue domain.Issue, wantBlockers int) {
	t.Helper()

	switch source {
	case registry.BlockersFromCandidates, registry.BlockersUnsupported:
		if issue.BlockersUnresolved {
			t.Errorf("AssertCandidateBlockerSource: issue.BlockersUnresolved is true for blocker source %q, want false", source)
		}
		if len(issue.BlockedBy) != wantBlockers {
			t.Errorf("AssertCandidateBlockerSource: len(issue.BlockedBy) = %d, want %d", len(issue.BlockedBy), wantBlockers)
		}
	case registry.BlockersPerIssue:
		if wantBlockers == 0 && !issue.BlockersUnresolved {
			if len(issue.BlockedBy) != 0 {
				t.Errorf("AssertCandidateBlockerSource: len(issue.BlockedBy) = %d, want 0 for a cheaply-answered no-dependency candidate", len(issue.BlockedBy))
			}
			return
		}
		if !issue.BlockersUnresolved {
			t.Error("AssertCandidateBlockerSource: issue.BlockersUnresolved is false for a per_issue candidate the caller's fixture did not prove dependency-free; the fixture asserts nothing about the unresolved-marking clause")
		}
	default:
		t.Errorf("AssertCandidateBlockerSource: unrecognized blocker source %q", source)
	}
}

// AssertBlockerRefsNormalized pins the clause that a resolved blocker
// list is a non-nil slice whose entries carry a stable ID and a
// human-readable Identifier. A blocker State may be empty, which the
// dispatch gate reads as non-terminal.
func AssertBlockerRefsNormalized(t *testing.T, blockers []domain.BlockerRef) {
	t.Helper()

	if blockers == nil {
		t.Error("AssertBlockerRefsNormalized: blockers is nil, want a non-nil slice even when the issue carries no blockers")
	}
	for i, b := range blockers {
		if b.ID == "" {
			t.Errorf("AssertBlockerRefsNormalized: blockers[%d].ID is empty, want a stable tracker-internal identifier", i)
		}
		if b.Identifier == "" {
			t.Errorf("AssertBlockerRefsNormalized: blockers[%d].Identifier is empty, want a human-readable key", i)
		}
	}
}

// AssertBlockerIdentifiersMatchIssue pins the clause that a blocker ref
// carries the same identifier shape the adapter gives an issue: an
// unqualified Identifier, and a DisplayID that is either empty on every
// ref or qualified on every ref, matching whether issue.DisplayID is
// itself non-empty. issue is any issue the same adapter normalized.
func AssertBlockerIdentifiersMatchIssue(t *testing.T, issue domain.Issue, blockers []domain.BlockerRef) {
	t.Helper()

	issueQualifies := issue.DisplayID != ""
	for i, b := range blockers {
		if b.Identifier != "" && strings.ContainsAny(b.Identifier, "/#") {
			t.Errorf("AssertBlockerIdentifiersMatchIssue: blockers[%d].Identifier %q looks qualified, want the bare tracker key", i, b.Identifier)
		}
		refQualifies := b.DisplayID != ""
		if refQualifies != issueQualifies {
			t.Errorf("AssertBlockerIdentifiersMatchIssue: blockers[%d].DisplayID qualified = %v, want %v to match issue.DisplayID", i, refQualifies, issueQualifies)
		}
	}
}

// AssertCandidatePriority pins the clause that a tracker adapter fills the
// priority and issue type fields its registration of kind declares and no
// others, and that PriorityRank follows the tracker's priority order.
// mostUrgentFirst holds identifiers from candidates, one per priority level;
// every candidate it does not name must have no priority.
func AssertCandidatePriority(t *testing.T, kind string, candidates []domain.Issue, mostUrgentFirst []string) {
	t.Helper()

	meta, ok := registry.Trackers.Meta(kind)
	if !ok || !meta.IssueFields.Declared() {
		t.Errorf("AssertCandidatePriority: tracker kind %q declares no issue fields", kind)
		return
	}

	hasIssueType := false
	for _, issue := range candidates {
		hasIssueType = hasIssueType || issue.IssueType != ""
		if slices.Contains(mostUrgentFirst, issue.Identifier) {
			continue
		}
		if issue.Priority != nil || issue.PriorityName != "" || issue.PriorityRank != nil {
			t.Errorf("AssertCandidatePriority: issue %q has Priority %v, PriorityName %q, PriorityRank %v, want no priority",
				issue.Identifier, issue.Priority, issue.PriorityName, issue.PriorityRank)
		}
	}
	if want := meta.IssueFields.Has(registry.IssueFieldIssueType); hasIssueType != want {
		t.Errorf("AssertCandidatePriority: some candidate has an IssueType = %t, want %t as tracker kind %q declares", hasIssueType, want, kind)
	}

	previousRank := math.MinInt
	for _, identifier := range mostUrgentFirst {
		i := slices.IndexFunc(candidates, func(c domain.Issue) bool { return c.Identifier == identifier })
		if i < 0 {
			t.Errorf("AssertCandidatePriority: candidates hold no issue %q", identifier)
			continue
		}
		issue := candidates[i]
		for _, f := range []struct {
			field  registry.IssueField
			filled bool
		}{
			{registry.IssueFieldPriorityNumber, issue.Priority != nil},
			{registry.IssueFieldPriorityName, issue.PriorityName != ""},
			{registry.IssueFieldPriorityRank, issue.PriorityRank != nil},
		} {
			if want := meta.IssueFields.Has(f.field); f.filled != want {
				t.Errorf("AssertCandidatePriority: issue %q fills %s = %t, want %t as tracker kind %q declares", identifier, f.field, f.filled, want, kind)
			}
		}
		if issue.PriorityRank == nil {
			t.Errorf("AssertCandidatePriority: issue %q has no PriorityRank, want a rank that rises along %q", identifier, mostUrgentFirst)
			continue
		}
		if *issue.PriorityRank <= previousRank {
			t.Errorf("AssertCandidatePriority: issue %q PriorityRank = %d, want above %d", identifier, *issue.PriorityRank, previousRank)
		}
		previousRank = *issue.PriorityRank
	}
}
