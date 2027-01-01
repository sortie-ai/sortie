package file

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/sortie-ai/sortie/internal/adaptertest"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/registry"
)

func fixture(name string) string {
	return filepath.Join("testdata", name)
}

func newAdapter(t *testing.T, path string, activeStates []any) *FileAdapter {
	t.Helper()
	if activeStates == nil {
		activeStates = []any{"to do", "in progress", "done", "open"}
	}
	config := map[string]any{"path": path, "active_states": activeStates}
	a, err := NewFileAdapter(config)
	if err != nil {
		t.Fatalf("NewFileAdapter: %v", err)
	}
	return a.(*FileAdapter)
}

func requireTrackerError(t *testing.T, err error) {
	t.Helper()
	var te *domain.TrackerError
	if !errors.As(err, &te) {
		t.Fatalf("error type = %T, want *domain.TrackerError", err)
	}
	if te.Kind != domain.ErrTrackerPayload {
		t.Fatalf("TrackerError.Kind = %q, want %q", te.Kind, domain.ErrTrackerPayload)
	}
}

func requireTrackerErrorKind(t *testing.T, err error, kind domain.TrackerErrorKind) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with kind %q, got nil", kind)
	}
	adaptertest.AssertTrackerErrorKind(t, err, kind)
}

func TestNewFileAdapter(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		config  map[string]any
		wantErr bool
	}{
		{
			name:   "valid path",
			config: map[string]any{"path": fixture("basic.json")},
		},
		{
			name:    "missing path key",
			config:  map[string]any{},
			wantErr: true,
		},
		{
			name:    "empty path value",
			config:  map[string]any{"path": ""},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			a, err := NewFileAdapter(tt.config)
			if tt.wantErr {
				requireTrackerError(t, err)
				if a != nil {
					t.Error("adapter should be nil on error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if a == nil {
				t.Fatal("adapter is nil")
			}
		})
	}
}

// TestNewFileAdapter_TypeFaultVsAbsentKey covers the distinction between a
// wrong-typed path and an absent one: both report
// domain.ErrTrackerPayload, but the type fault carries the typed-fault
// message while the absent key keeps its existing "missing required
// config key" message.
func TestNewFileAdapter_TypeFaultVsAbsentKey(t *testing.T) {
	t.Parallel()

	t.Run("path wrong type", func(t *testing.T) {
		t.Parallel()

		_, err := NewFileAdapter(map[string]any{"path": 4242})

		requireTrackerError(t, err)
		var te *domain.TrackerError
		if !errors.As(err, &te) {
			t.Fatalf("error type = %T, want *domain.TrackerError", err)
		}
		if te.Message != "path: expected string, got integer" {
			t.Errorf("TrackerError.Message = %q, want %q", te.Message, "path: expected string, got integer")
		}
	})

	t.Run("path absent", func(t *testing.T) {
		t.Parallel()

		_, err := NewFileAdapter(map[string]any{})

		requireTrackerError(t, err)
		var te *domain.TrackerError
		if !errors.As(err, &te) {
			t.Fatalf("error type = %T, want *domain.TrackerError", err)
		}
		if te.Message != "missing required config key: path" {
			t.Errorf("TrackerError.Message = %q, want %q", te.Message, "missing required config key: path")
		}
	})
}

func TestFetchCandidateIssues(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	t.Run("filters by active states", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, fixture("basic.json"), []any{"to do", "in progress"})
		issues, err := a.FetchCandidateIssues(ctx)
		if err != nil {
			t.Fatalf("FetchCandidateIssues: %v", err)
		}
		if len(issues) != 2 {
			t.Fatalf("got %d issues, want 2", len(issues))
		}
		ids := map[string]bool{}
		byIdentifier := map[string]domain.Issue{}
		for _, iss := range issues {
			ids[iss.Identifier] = true
			byIdentifier[iss.Identifier] = iss
		}
		if !ids["PROJ-1"] || !ids["PROJ-2"] {
			t.Errorf("unexpected issues: %v", ids)
		}

		// The file adapter declares BlockersFromCandidates: a fixture
		// entry carrying a real blocker must produce it on the
		// candidate path too, not only through FetchIssueByID.
		proj1 := byIdentifier["PROJ-1"]
		if len(proj1.BlockedBy) != 1 || proj1.BlockedBy[0].ID != "10002" {
			t.Errorf("PROJ-1.BlockedBy = %v, want one blocker with ID 10002", proj1.BlockedBy)
		}
		adaptertest.AssertCandidateBlockerSource(t, registry.BlockersFromCandidates, proj1, 1)
		adaptertest.AssertCandidatePriority(t, "file", issues, []string{"PROJ-2", "PROJ-1"})
	})

	t.Run("no active states returns none", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, fixture("basic.json"), []any{})
		issues, err := a.FetchCandidateIssues(ctx)
		if err != nil {
			t.Fatalf("FetchCandidateIssues: %v", err)
		}
		if len(issues) != 0 {
			t.Fatalf("got %d issues, want 0", len(issues))
		}
	})

	t.Run("empty file", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, fixture("empty.json"), nil)
		issues, err := a.FetchCandidateIssues(ctx)
		if err != nil {
			t.Fatalf("FetchCandidateIssues: %v", err)
		}
		if issues == nil {
			t.Fatal("issues is nil, want non-nil empty slice")
		}
		if len(issues) != 0 {
			t.Fatalf("got %d issues, want 0", len(issues))
		}
	})

	t.Run("malformed json", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, fixture("malformed.json"), nil)
		_, err := a.FetchCandidateIssues(ctx)
		requireTrackerError(t, err)
	})

	t.Run("nonexistent file", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, "testdata/does_not_exist.json", nil)
		_, err := a.FetchCandidateIssues(ctx)
		requireTrackerError(t, err)
	})

	t.Run("comments are nil", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, fixture("basic.json"), nil)
		issues, err := a.FetchCandidateIssues(ctx)
		if err != nil {
			t.Fatalf("FetchCandidateIssues: %v", err)
		}
		for _, iss := range issues {
			if iss.Comments != nil {
				t.Errorf("issue %s: Comments = %v, want nil", iss.Identifier, iss.Comments)
			}
		}
	})

	t.Run("case-insensitive state filtering", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, fixture("basic.json"), []any{"TO DO"})
		issues, err := a.FetchCandidateIssues(ctx)
		if err != nil {
			t.Fatalf("FetchCandidateIssues: %v", err)
		}
		if len(issues) != 1 {
			t.Fatalf("got %d issues, want 1", len(issues))
		}
		if issues[0].Identifier != "PROJ-1" {
			t.Errorf("got %s, want PROJ-1", issues[0].Identifier)
		}
	})
}

func TestFetchIssueByID(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	a := newAdapter(t, fixture("basic.json"), nil)

	t.Run("fully populated issue", func(t *testing.T) {
		t.Parallel()

		iss, err := a.FetchIssueByID(ctx, "10001")
		if err != nil {
			t.Fatalf("FetchIssueByID: %v", err)
		}

		if iss.ID != "10001" {
			t.Errorf("ID = %q, want %q", iss.ID, "10001")
		}
		if iss.Identifier != "PROJ-1" {
			t.Errorf("Identifier = %q, want %q", iss.Identifier, "PROJ-1")
		}
		if iss.Title != "Implement login" {
			t.Errorf("Title = %q", iss.Title)
		}
		if iss.Description != "Add OAuth2 login flow." {
			t.Errorf("Description = %q", iss.Description)
		}
		if iss.Priority == nil || *iss.Priority != 2 {
			t.Errorf("Priority = %v, want 2", iss.Priority)
		}
		if iss.State != "To Do" {
			t.Errorf("State = %q, want %q", iss.State, "To Do")
		}
		if iss.BranchName != "feature/PROJ-1" {
			t.Errorf("BranchName = %q", iss.BranchName)
		}
		if iss.URL != "https://tracker.example.com/PROJ-1" {
			t.Errorf("URL = %q", iss.URL)
		}
		if iss.Assignee != "alice" {
			t.Errorf("Assignee = %q", iss.Assignee)
		}
		if iss.IssueType != "Story" {
			t.Errorf("IssueType = %q", iss.IssueType)
		}
		if iss.CreatedAt != "2026-02-28T09:00:00Z" {
			t.Errorf("CreatedAt = %q", iss.CreatedAt)
		}
		if iss.UpdatedAt != "2026-03-01T12:00:00Z" {
			t.Errorf("UpdatedAt = %q", iss.UpdatedAt)
		}

		// Labels lowercased.
		if len(iss.Labels) != 2 || iss.Labels[0] != "feature" || iss.Labels[1] != "auth" {
			t.Errorf("Labels = %v, want [feature auth]", iss.Labels)
		}

		// Parent populated.
		if iss.Parent == nil || iss.Parent.ID != "10000" || iss.Parent.Identifier != "PROJ-0" {
			t.Errorf("Parent = %v", iss.Parent)
		}

		// Comments non-nil and populated.
		if iss.Comments == nil {
			t.Fatal("Comments is nil, want non-nil")
		}
		if len(iss.Comments) != 1 {
			t.Fatalf("len(Comments) = %d, want 1", len(iss.Comments))
		}
		if iss.Comments[0].Author != "bob" {
			t.Errorf("Comments[0].Author = %q, want %q", iss.Comments[0].Author, "bob")
		}

		// BlockedBy populated.
		if len(iss.BlockedBy) != 1 || iss.BlockedBy[0].ID != "10002" {
			t.Errorf("BlockedBy = %v", iss.BlockedBy)
		}

		adaptertest.AssertIssueNormalized(t, iss)
		adaptertest.AssertBlockerRefsNormalized(t, iss.BlockedBy)
		adaptertest.AssertBlockerIdentifiersMatchIssue(t, iss, iss.BlockedBy)
	})

	t.Run("not found", func(t *testing.T) {
		t.Parallel()

		_, err := a.FetchIssueByID(ctx, "99999")
		requireTrackerErrorKind(t, err, domain.ErrTrackerNotFound)
	})

	t.Run("empty comments array", func(t *testing.T) {
		t.Parallel()

		iss, err := a.FetchIssueByID(ctx, "10002")
		if err != nil {
			t.Fatalf("FetchIssueByID: %v", err)
		}
		if iss.Comments == nil {
			t.Fatal("Comments is nil, want non-nil empty slice")
		}
		if len(iss.Comments) != 0 {
			t.Errorf("len(Comments) = %d, want 0", len(iss.Comments))
		}
	})
}

func TestFetchIssuesByStates(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	a := newAdapter(t, fixture("basic.json"), nil)

	t.Run("match by original case", func(t *testing.T) {
		t.Parallel()

		issues, err := a.FetchIssuesByStates(ctx, []string{"Done"})
		if err != nil {
			t.Fatalf("FetchIssuesByStates: %v", err)
		}
		if len(issues) != 1 {
			t.Fatalf("got %d issues, want 1", len(issues))
		}
		if issues[0].Identifier != "PROJ-3" {
			t.Errorf("got %s, want PROJ-3", issues[0].Identifier)
		}
	})

	t.Run("case-insensitive matching", func(t *testing.T) {
		t.Parallel()

		issues, err := a.FetchIssuesByStates(ctx, []string{"done"})
		if err != nil {
			t.Fatalf("FetchIssuesByStates: %v", err)
		}
		if len(issues) != 1 {
			t.Fatalf("got %d issues, want 1", len(issues))
		}
	})

	t.Run("empty states slice", func(t *testing.T) {
		t.Parallel()

		issues, err := a.FetchIssuesByStates(ctx, []string{})
		if err != nil {
			t.Fatalf("FetchIssuesByStates: %v", err)
		}
		if issues == nil {
			t.Fatal("issues is nil, want non-nil empty slice")
		}
		if len(issues) != 0 {
			t.Fatalf("got %d issues, want 0", len(issues))
		}
	})

	t.Run("no matching states", func(t *testing.T) {
		t.Parallel()

		issues, err := a.FetchIssuesByStates(ctx, []string{"Nonexistent"})
		if err != nil {
			t.Fatalf("FetchIssuesByStates: %v", err)
		}
		if len(issues) != 0 {
			t.Fatalf("got %d issues, want 0", len(issues))
		}
	})
}

func TestFetchIssueStatesByIDs(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	a := newAdapter(t, fixture("basic.json"), nil)

	t.Run("multiple found", func(t *testing.T) {
		t.Parallel()

		m, err := a.FetchIssueStatesByIDs(ctx, []string{"10001", "10002"})
		if err != nil {
			t.Fatalf("FetchIssueStatesByIDs: %v", err)
		}
		if len(m) != 2 {
			t.Fatalf("got %d entries, want 2", len(m))
		}
		if m["10001"] != "To Do" {
			t.Errorf("10001 state = %q, want %q", m["10001"], "To Do")
		}
		if m["10002"] != "In Progress" {
			t.Errorf("10002 state = %q, want %q", m["10002"], "In Progress")
		}
	})

	t.Run("missing ID omitted", func(t *testing.T) {
		t.Parallel()

		m, err := a.FetchIssueStatesByIDs(ctx, []string{"10001", "99999"})
		if err != nil {
			t.Fatalf("FetchIssueStatesByIDs: %v", err)
		}
		if len(m) != 1 {
			t.Fatalf("got %d entries, want 1", len(m))
		}
		if _, ok := m["99999"]; ok {
			t.Error("missing ID should be omitted from result")
		}
		adaptertest.AssertStateMapOmitsMissing(t, []string{"10001", "99999"}, m)
	})

	t.Run("empty IDs", func(t *testing.T) {
		t.Parallel()

		m, err := a.FetchIssueStatesByIDs(ctx, []string{})
		if err != nil {
			t.Fatalf("FetchIssueStatesByIDs: %v", err)
		}
		if m == nil {
			t.Fatal("map is nil, want non-nil")
		}
		if len(m) != 0 {
			t.Fatalf("got %d entries, want 0", len(m))
		}
	})
}

func TestFetchIssueStatesByIdentifiers(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	a := newAdapter(t, fixture("basic.json"), nil)

	t.Run("multiple found by identifier", func(t *testing.T) {
		t.Parallel()

		m, err := a.FetchIssueStatesByIdentifiers(ctx, []string{"PROJ-1", "PROJ-2"})
		if err != nil {
			t.Fatalf("FetchIssueStatesByIdentifiers: %v", err)
		}
		if len(m) != 2 {
			t.Fatalf("got %d entries, want 2", len(m))
		}
		if m["PROJ-1"] != "To Do" {
			t.Errorf("PROJ-1 state = %q, want %q", m["PROJ-1"], "To Do")
		}
		if m["PROJ-2"] != "In Progress" {
			t.Errorf("PROJ-2 state = %q, want %q", m["PROJ-2"], "In Progress")
		}
	})

	t.Run("missing identifier omitted", func(t *testing.T) {
		t.Parallel()

		m, err := a.FetchIssueStatesByIdentifiers(ctx, []string{"PROJ-1", "NONEXISTENT"})
		if err != nil {
			t.Fatalf("FetchIssueStatesByIdentifiers: %v", err)
		}
		if len(m) != 1 {
			t.Fatalf("got %d entries, want 1", len(m))
		}
		if _, ok := m["NONEXISTENT"]; ok {
			t.Error("missing identifier should be omitted from result")
		}
	})

	t.Run("empty identifiers", func(t *testing.T) {
		t.Parallel()

		m, err := a.FetchIssueStatesByIdentifiers(ctx, []string{})
		if err != nil {
			t.Fatalf("FetchIssueStatesByIdentifiers: %v", err)
		}
		if m == nil {
			t.Fatal("map is nil, want non-nil")
		}
		if len(m) != 0 {
			t.Fatalf("got %d entries, want 0", len(m))
		}
	})
}

func TestFetchIssueComments(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	a := newAdapter(t, fixture("basic.json"), nil)

	t.Run("issue with comments", func(t *testing.T) {
		t.Parallel()

		comments, err := a.FetchIssueComments(ctx, "10001")
		if err != nil {
			t.Fatalf("FetchIssueComments: %v", err)
		}
		if len(comments) != 1 {
			t.Fatalf("got %d comments, want 1", len(comments))
		}
		c := comments[0]
		if c.ID != "c1" {
			t.Errorf("ID = %q, want %q", c.ID, "c1")
		}
		if c.Author != "bob" {
			t.Errorf("Author = %q, want %q", c.Author, "bob")
		}
		if c.Body != "Needs SSO support." {
			t.Errorf("Body = %q", c.Body)
		}
		if c.CreatedAt != "2026-03-01T10:00:00Z" {
			t.Errorf("CreatedAt = %q", c.CreatedAt)
		}
		adaptertest.AssertCommentsAscending(t, comments)
	})

	t.Run("empty comments array", func(t *testing.T) {
		t.Parallel()

		comments, err := a.FetchIssueComments(ctx, "10002")
		if err != nil {
			t.Fatalf("FetchIssueComments: %v", err)
		}
		adaptertest.AssertEmptyNonNil(t, comments, "FetchIssueComments")
	})

	t.Run("null comments coerced to empty", func(t *testing.T) {
		t.Parallel()

		comments, err := a.FetchIssueComments(ctx, "10003")
		if err != nil {
			t.Fatalf("FetchIssueComments: %v", err)
		}
		if comments == nil {
			t.Fatal("comments is nil, want non-nil empty slice")
		}
		if len(comments) != 0 {
			t.Fatalf("got %d comments, want 0", len(comments))
		}
	})

	t.Run("not found", func(t *testing.T) {
		t.Parallel()

		_, err := a.FetchIssueComments(ctx, "99999")
		requireTrackerErrorKind(t, err, domain.ErrTrackerNotFound)
	})
}

func TestFetchIssueComments_DerivedIdentity(t *testing.T) {
	t.Parallel()

	a := newAdapter(t, fixture("comments_without_id.json"), nil)

	comments, err := a.FetchIssueComments(context.Background(), "20001")
	if err != nil {
		t.Fatalf("FetchIssueComments: %v", err)
	}

	wantIDs := []string{
		"f7a151bb6f7abd57a1b3277e26bfca0b6dc0d21b0193d62a51c5ef02779aa627",
		"7d1a19ffbf94f2e9f69b266cecfbab410573b7465f4a8fc4bb44072c5ce71fbb",
		"07542c7211c17a66799180b75041dd752d5e97cf77aaa1e3cc8a1a6cf0ee0ab5",
		"c9",
	}
	gotIDs := make([]string, len(comments))
	for i, c := range comments {
		gotIDs[i] = c.ID
		if c.AuthorID != c.Author || c.AuthorKind != domain.CommentAuthorPerson {
			t.Errorf("comment[%d] (AuthorID, AuthorKind) = (%q, %q), want (%q, %q)",
				i, c.AuthorID, c.AuthorKind, c.Author, domain.CommentAuthorPerson)
		}
	}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Errorf("FetchIssueComments IDs = %q, want %q", gotIDs, wantIDs)
	}
}

func TestFetchIssueCommentChanges(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	a := newAdapter(t, fixture("comments_without_id.json"), nil)
	if _, err := a.CommentIssue(ctx, "20001", "session dispatched"); err != nil {
		t.Fatalf("CommentIssue: %v", err)
	}

	issue, err := a.FetchIssueByID(ctx, "20001")
	if err != nil {
		t.Fatalf("FetchIssueByID: %v", err)
	}
	listed, err := a.FetchIssueComments(ctx, "20001")
	if err != nil {
		t.Fatalf("FetchIssueComments: %v", err)
	}
	changes, err := a.FetchIssueCommentChanges(ctx, "20001", "2026-03-01T10:05:00Z")
	if err != nil {
		t.Fatalf("FetchIssueCommentChanges: %v", err)
	}

	if len(listed) != 5 || !slices.Equal(issue.Comments, listed) {
		t.Fatalf("FetchIssueByID comments %v, want FetchIssueComments %v (5 comments)", issue.Comments, listed)
	}
	// The two identical 10:05 comments swap: equal creation times order by ID.
	wantOrder := []domain.Comment{listed[0], listed[2], listed[1], listed[3], listed[4]}
	if !slices.Equal(changes.Comments, wantOrder) {
		t.Errorf("FetchIssueCommentChanges comments = %v, want oldest first with ties by ID %v", changes.Comments, wantOrder)
	}
	if changes.Next != "" {
		t.Errorf("FetchIssueCommentChanges Next = %q, want zero point", changes.Next)
	}
}

func TestFetchIssueCommentChanges_RejectsMalformedComments(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		comments string
	}{
		{"unparseable created_at", `[{"id": "c1", "author": "alice", "body": "hi", "created_at": "yesterday"}]`},
		{"duplicate id", `[{"id": "c1", "author": "alice", "body": "hi", "created_at": "2026-03-01T10:00:00Z"},
			{"id": "c1", "author": "bob", "body": "me too", "created_at": "2026-03-01T10:05:00Z"}]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "issues.json")
			issues := `[{"id": "1", "identifier": "PROJ-1", "title": "t", "state": "To Do", "comments": ` + tt.comments + `}]`
			if err := os.WriteFile(path, []byte(issues), 0o600); err != nil {
				t.Fatal(err)
			}

			_, err := newAdapter(t, path, nil).FetchIssueCommentChanges(context.Background(), "1", "")
			requireTrackerErrorKind(t, err, domain.ErrTrackerPayload)
		})
	}
}

func TestNormalization(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	a := newAdapter(t, fixture("normalization.json"), nil)
	issues, err := a.FetchCandidateIssues(ctx)
	if err != nil {
		t.Fatalf("FetchCandidateIssues: %v", err)
	}

	issueByID := make(map[string]domain.Issue, len(issues))
	for _, iss := range issues {
		issueByID[iss.ID] = iss
	}

	t.Run("labels lowercased", func(t *testing.T) {
		t.Parallel()

		iss := issueByID["n1"]
		want := []string{"bug", "high-priority"}
		if len(iss.Labels) != len(want) {
			t.Fatalf("Labels = %v, want %v", iss.Labels, want)
		}
		for i, w := range want {
			if iss.Labels[i] != w {
				t.Errorf("Labels[%d] = %q, want %q", i, iss.Labels[i], w)
			}
		}
	})

	t.Run("string priority is nil", func(t *testing.T) {
		t.Parallel()

		if issueByID["n2"].Priority != nil {
			t.Errorf("Priority = %v, want nil", *issueByID["n2"].Priority)
		}
	})

	t.Run("float priority is nil", func(t *testing.T) {
		t.Parallel()

		if issueByID["n3"].Priority != nil {
			t.Errorf("Priority = %v, want nil", *issueByID["n3"].Priority)
		}
	})

	t.Run("boolean priority is nil", func(t *testing.T) {
		t.Parallel()

		if issueByID["n4"].Priority != nil {
			t.Errorf("Priority = %v, want nil", *issueByID["n4"].Priority)
		}
	})

	t.Run("integer priority", func(t *testing.T) {
		t.Parallel()

		p := issueByID["n5"].Priority
		if p == nil {
			t.Fatal("Priority is nil, want 1")
			return // unreachable; helps staticcheck SA5011
		}
		if *p != 1 {
			t.Errorf("Priority = %d, want 1", *p)
		}
	})

	t.Run("null priority is nil", func(t *testing.T) {
		t.Parallel()

		if issueByID["n6"].Priority != nil {
			t.Errorf("Priority = %v, want nil", *issueByID["n6"].Priority)
		}
	})

	t.Run("absent priority is nil", func(t *testing.T) {
		t.Parallel()

		if issueByID["n7"].Priority != nil {
			t.Errorf("Priority = %v, want nil", *issueByID["n7"].Priority)
		}
	})

	t.Run("absent labels is non-nil empty", func(t *testing.T) {
		t.Parallel()

		iss := issueByID["n7"]
		if iss.Labels == nil {
			t.Fatal("Labels is nil, want non-nil empty slice")
		}
		if len(iss.Labels) != 0 {
			t.Errorf("len(Labels) = %d, want 0", len(iss.Labels))
		}
	})

	t.Run("absent blocked_by is authoritatively empty, not unread", func(t *testing.T) {
		t.Parallel()

		// n7's own fixture entry carries no blocked_by key, so the
		// empty list here means the input has none; it is not the
		// unresolved-by-default shape GitHub and Gitea produce when
		// their candidate route cannot answer the question at all.
		// The file adapter declares BlockersFromCandidates, so
		// AssertCandidateBlockerSource requires the flag stay clear.
		iss := issueByID["n7"]
		if iss.BlockedBy == nil {
			t.Fatal("BlockedBy is nil, want non-nil empty slice")
		}
		if len(iss.BlockedBy) != 0 {
			t.Errorf("len(BlockedBy) = %d, want 0", len(iss.BlockedBy))
		}
		adaptertest.AssertCandidateBlockerSource(t, registry.BlockersFromCandidates, iss, 0)
	})

	t.Run("absent parent is nil", func(t *testing.T) {
		t.Parallel()

		if issueByID["n7"].Parent != nil {
			t.Errorf("Parent = %v, want nil", issueByID["n7"].Parent)
		}
	})

	t.Run("absent description is empty string", func(t *testing.T) {
		t.Parallel()

		if issueByID["n7"].Description != "" {
			t.Errorf("Description = %q, want empty", issueByID["n7"].Description)
		}
	})
}

func TestRegistryIntegration(t *testing.T) {
	t.Parallel()

	ctor, err := registry.Trackers.Get("file")
	if err != nil {
		t.Fatalf("registry.Trackers.Get(\"file\"): %v", err)
	}

	adapter, err := ctor(map[string]any{"path": fixture("basic.json"), "active_states": []any{"To Do"}})
	if err != nil {
		t.Fatalf("constructor: %v", err)
	}

	issues, err := adapter.FetchCandidateIssues(context.Background())
	if err != nil {
		t.Fatalf("FetchCandidateIssues: %v", err)
	}
	if len(issues) == 0 {
		t.Fatal("expected issues from registry-constructed adapter")
	}
}

func TestTransitionIssue(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	t.Run("successful transition", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, fixture("basic.json"), []any{"to do", "in progress"})
		if err := a.TransitionIssue(ctx, "10001", "Human Review"); err != nil {
			t.Fatalf("TransitionIssue: %v", err)
		}

		iss, err := a.FetchIssueByID(ctx, "10001")
		if err != nil {
			t.Fatalf("FetchIssueByID: %v", err)
		}
		if iss.State != "Human Review" {
			t.Errorf("State = %q, want %q", iss.State, "Human Review")
		}
	})

	t.Run("reflected in FetchCandidateIssues", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, fixture("basic.json"), []any{"to do", "in progress"})
		if err := a.TransitionIssue(ctx, "10001", "Human Review"); err != nil {
			t.Fatalf("TransitionIssue: %v", err)
		}

		issues, err := a.FetchCandidateIssues(ctx)
		if err != nil {
			t.Fatalf("FetchCandidateIssues: %v", err)
		}
		if len(issues) != 1 {
			t.Fatalf("got %d issues, want 1", len(issues))
		}
		if issues[0].Identifier != "PROJ-2" {
			t.Errorf("got %s, want PROJ-2", issues[0].Identifier)
		}
	})

	t.Run("reflected in FetchIssueStatesByIDs", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, fixture("basic.json"), nil)
		if err := a.TransitionIssue(ctx, "10001", "Human Review"); err != nil {
			t.Fatalf("TransitionIssue: %v", err)
		}

		m, err := a.FetchIssueStatesByIDs(ctx, []string{"10001"})
		if err != nil {
			t.Fatalf("FetchIssueStatesByIDs: %v", err)
		}
		if m["10001"] != "Human Review" {
			t.Errorf("state = %q, want %q", m["10001"], "Human Review")
		}
	})

	t.Run("reflected in FetchIssueStatesByIdentifiers", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, fixture("basic.json"), nil)
		if err := a.TransitionIssue(ctx, "10001", "Human Review"); err != nil {
			t.Fatalf("TransitionIssue: %v", err)
		}

		m, err := a.FetchIssueStatesByIdentifiers(ctx, []string{"PROJ-1"})
		if err != nil {
			t.Fatalf("FetchIssueStatesByIdentifiers: %v", err)
		}
		if m["PROJ-1"] != "Human Review" {
			t.Errorf("state = %q, want %q", m["PROJ-1"], "Human Review")
		}
	})

	t.Run("reflected in FetchIssuesByStates", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, fixture("basic.json"), nil)
		if err := a.TransitionIssue(ctx, "10001", "Human Review"); err != nil {
			t.Fatalf("TransitionIssue: %v", err)
		}

		found, err := a.FetchIssuesByStates(ctx, []string{"Human Review"})
		if err != nil {
			t.Fatalf("FetchIssuesByStates(Human Review): %v", err)
		}
		if len(found) != 1 {
			t.Fatalf("got %d issues, want 1", len(found))
		}
		if found[0].ID != "10001" {
			t.Errorf("ID = %q, want %q", found[0].ID, "10001")
		}

		old, err := a.FetchIssuesByStates(ctx, []string{"To Do"})
		if err != nil {
			t.Fatalf("FetchIssuesByStates(To Do): %v", err)
		}
		if len(old) != 0 {
			t.Errorf("got %d issues for old state, want 0", len(old))
		}
	})

	t.Run("issue not found", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, fixture("basic.json"), nil)
		err := a.TransitionIssue(ctx, "99999", "Human Review")
		requireTrackerErrorKind(t, err, domain.ErrTrackerNotFound)
	})

	t.Run("file read error", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, "testdata/does_not_exist.json", nil)
		err := a.TransitionIssue(ctx, "10001", "Human Review")
		requireTrackerErrorKind(t, err, domain.ErrTrackerPayload)
	})

	t.Run("multiple transitions", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, fixture("basic.json"), nil)
		if err := a.TransitionIssue(ctx, "10001", "Review"); err != nil {
			t.Fatalf("TransitionIssue(Review): %v", err)
		}
		if err := a.TransitionIssue(ctx, "10001", "Done"); err != nil {
			t.Fatalf("TransitionIssue(Done): %v", err)
		}

		iss, err := a.FetchIssueByID(ctx, "10001")
		if err != nil {
			t.Fatalf("FetchIssueByID: %v", err)
		}
		if iss.State != "Done" {
			t.Errorf("State = %q, want %q", iss.State, "Done")
		}
	})

	t.Run("transition does not affect other issues", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, fixture("basic.json"), nil)
		if err := a.TransitionIssue(ctx, "10001", "Human Review"); err != nil {
			t.Fatalf("TransitionIssue: %v", err)
		}

		iss, err := a.FetchIssueByID(ctx, "10002")
		if err != nil {
			t.Fatalf("FetchIssueByID: %v", err)
		}
		if iss.State != "In Progress" {
			t.Errorf("State = %q, want %q", iss.State, "In Progress")
		}
	})
}

type trackerRequestCall struct {
	operation string
	result    string
}

type spyMetrics struct {
	domain.NoopMetrics
	mu    sync.Mutex
	calls []trackerRequestCall
}

func (s *spyMetrics) IncTrackerRequests(operation, result string) {
	s.mu.Lock()
	s.calls = append(s.calls, trackerRequestCall{operation, result})
	s.mu.Unlock()
}

func newAdapterWithMetrics(t *testing.T, path string) (*FileAdapter, *spyMetrics) {
	t.Helper()
	a := newAdapter(t, path, nil)
	spy := &spyMetrics{}
	a.SetMetrics(spy)
	return a, spy
}

func requireSingleCall(t *testing.T, spy *spyMetrics, wantOp, wantResult string) {
	t.Helper()
	spy.mu.Lock()
	defer spy.mu.Unlock()
	if len(spy.calls) != 1 {
		t.Fatalf("spy.calls len = %d, want 1; calls = %v", len(spy.calls), spy.calls)
	}
	if spy.calls[0].operation != wantOp {
		t.Errorf("spy.calls[0].operation = %q, want %q", spy.calls[0].operation, wantOp)
	}
	if spy.calls[0].result != wantResult {
		t.Errorf("spy.calls[0].result = %q, want %q", spy.calls[0].result, wantResult)
	}
}

func requireNoCalls(t *testing.T, spy *spyMetrics) {
	t.Helper()
	spy.mu.Lock()
	defer spy.mu.Unlock()
	if len(spy.calls) != 0 {
		t.Fatalf("spy.calls len = %d, want 0; calls = %v", len(spy.calls), spy.calls)
	}
}

// Compile-time interface satisfaction for MetricsSetter.
var _ domain.MetricsSetter = (*FileAdapter)(nil)

func TestFileAdapterMetrics(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("FetchCandidateIssues/success", func(t *testing.T) {
		t.Parallel()
		a, spy := newAdapterWithMetrics(t, fixture("basic.json"))
		_, err := a.FetchCandidateIssues(ctx)
		if err != nil {
			t.Fatalf("FetchCandidateIssues: %v", err)
		}
		requireSingleCall(t, spy, "fetch_candidates", "success")
	})

	t.Run("FetchCandidateIssues/error", func(t *testing.T) {
		t.Parallel()
		a, spy := newAdapterWithMetrics(t, "/nonexistent/path.json")
		_, err := a.FetchCandidateIssues(ctx)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		requireSingleCall(t, spy, "fetch_candidates", "error")
	})

	t.Run("FetchIssueByID/success", func(t *testing.T) {
		t.Parallel()
		a, spy := newAdapterWithMetrics(t, fixture("basic.json"))
		_, err := a.FetchIssueByID(ctx, "10001")
		if err != nil {
			t.Fatalf("FetchIssueByID: %v", err)
		}
		requireSingleCall(t, spy, "fetch_issue", "success")
	})

	t.Run("FetchIssueByID/not_found", func(t *testing.T) {
		t.Parallel()
		a, spy := newAdapterWithMetrics(t, fixture("basic.json"))
		_, err := a.FetchIssueByID(ctx, "nonexistent")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		requireSingleCall(t, spy, "fetch_issue", "error")
	})

	t.Run("FetchIssueComments/success", func(t *testing.T) {
		t.Parallel()
		a, spy := newAdapterWithMetrics(t, fixture("basic.json"))
		_, err := a.FetchIssueComments(ctx, "10001")
		if err != nil {
			t.Fatalf("FetchIssueComments: %v", err)
		}
		requireSingleCall(t, spy, "fetch_comments", "success")
	})

	t.Run("FetchIssueComments/not_found", func(t *testing.T) {
		t.Parallel()
		a, spy := newAdapterWithMetrics(t, fixture("basic.json"))
		_, err := a.FetchIssueComments(ctx, "nonexistent")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		requireSingleCall(t, spy, "fetch_comments", "error")
	})

	t.Run("FetchIssuesByStates/success", func(t *testing.T) {
		t.Parallel()
		a, spy := newAdapterWithMetrics(t, fixture("basic.json"))
		_, err := a.FetchIssuesByStates(ctx, []string{"To Do"})
		if err != nil {
			t.Fatalf("FetchIssuesByStates: %v", err)
		}
		requireSingleCall(t, spy, "fetch_by_states", "success")
	})

	t.Run("FetchIssuesByStates/empty_input", func(t *testing.T) {
		t.Parallel()
		a, spy := newAdapterWithMetrics(t, fixture("basic.json"))
		_, err := a.FetchIssuesByStates(ctx, []string{})
		if err != nil {
			t.Fatalf("FetchIssuesByStates: %v", err)
		}
		requireNoCalls(t, spy)
		adaptertest.AssertNoRequestOnEmptyInput(t, len(spy.calls), "FetchIssuesByStates")
	})

	t.Run("FetchIssueStatesByIDs/success", func(t *testing.T) {
		t.Parallel()
		a, spy := newAdapterWithMetrics(t, fixture("basic.json"))
		_, err := a.FetchIssueStatesByIDs(ctx, []string{"10001"})
		if err != nil {
			t.Fatalf("FetchIssueStatesByIDs: %v", err)
		}
		requireSingleCall(t, spy, "fetch_states_by_ids", "success")
	})

	t.Run("FetchIssueStatesByIDs/empty_input", func(t *testing.T) {
		t.Parallel()
		a, spy := newAdapterWithMetrics(t, fixture("basic.json"))
		_, err := a.FetchIssueStatesByIDs(ctx, []string{})
		if err != nil {
			t.Fatalf("FetchIssueStatesByIDs: %v", err)
		}
		requireNoCalls(t, spy)
	})

	t.Run("FetchIssueStatesByIdentifiers/success", func(t *testing.T) {
		t.Parallel()
		a, spy := newAdapterWithMetrics(t, fixture("basic.json"))
		_, err := a.FetchIssueStatesByIdentifiers(ctx, []string{"PROJ-1"})
		if err != nil {
			t.Fatalf("FetchIssueStatesByIdentifiers: %v", err)
		}
		requireSingleCall(t, spy, "fetch_states_by_identifiers", "success")
	})

	t.Run("FetchIssueStatesByIdentifiers/empty_input", func(t *testing.T) {
		t.Parallel()
		a, spy := newAdapterWithMetrics(t, fixture("basic.json"))
		_, err := a.FetchIssueStatesByIdentifiers(ctx, []string{})
		if err != nil {
			t.Fatalf("FetchIssueStatesByIdentifiers: %v", err)
		}
		requireNoCalls(t, spy)
	})

	t.Run("TransitionIssue/success", func(t *testing.T) {
		t.Parallel()
		a, spy := newAdapterWithMetrics(t, fixture("basic.json"))
		err := a.TransitionIssue(ctx, "10001", "Done")
		if err != nil {
			t.Fatalf("TransitionIssue: %v", err)
		}
		requireSingleCall(t, spy, "transition", "success")
	})

	t.Run("TransitionIssue/not_found", func(t *testing.T) {
		t.Parallel()
		a, spy := newAdapterWithMetrics(t, fixture("basic.json"))
		err := a.TransitionIssue(ctx, "nonexistent", "Done")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		requireSingleCall(t, spy, "transition", "error")
	})

	t.Run("AddLabel/success", func(t *testing.T) {
		t.Parallel()
		a, spy := newAdapterWithMetrics(t, fixture("basic.json"))
		err := a.AddLabel(ctx, "10001", "urgent")
		if err != nil {
			t.Fatalf("AddLabel: %v", err)
		}
		requireSingleCall(t, spy, "add_label", "success")
	})

	t.Run("RemoveLabel/success", func(t *testing.T) {
		t.Parallel()
		a, spy := newAdapterWithMetrics(t, fixture("basic.json"))
		err := a.RemoveLabel(ctx, "10001", "feature")
		if err != nil {
			t.Fatalf("RemoveLabel: %v", err)
		}
		requireSingleCall(t, spy, "remove_label", "success")
	})

	t.Run("nil_metrics", func(t *testing.T) {
		t.Parallel()
		a := newAdapter(t, fixture("basic.json"), nil)
		// All methods must not panic without SetMetrics.
		a.FetchCandidateIssues(ctx)                              //nolint:errcheck // verifying no panic
		a.FetchIssueByID(ctx, "10001")                           //nolint:errcheck // verifying no panic
		a.FetchIssuesByStates(ctx, []string{"To Do"})            //nolint:errcheck // verifying no panic
		a.FetchIssueStatesByIDs(ctx, []string{"10001"})          //nolint:errcheck // verifying no panic
		a.FetchIssueStatesByIdentifiers(ctx, []string{"PROJ-1"}) //nolint:errcheck // verifying no panic
		a.FetchIssueComments(ctx, "10001")                       //nolint:errcheck // verifying no panic
		a.TransitionIssue(ctx, "10001", "Done")                  //nolint:errcheck // verifying no panic
		a.CommentIssue(ctx, "10001", "ping")                     //nolint:errcheck // verifying no panic
		a.AddLabel(ctx, "10001", "urgent")                       //nolint:errcheck // verifying no panic
		a.RemoveLabel(ctx, "10001", "urgent")                    //nolint:errcheck // verifying no panic
	})
}

func fetchIssueAndCandidates(t *testing.T, a *FileAdapter, id string) (domain.Issue, []domain.Issue) {
	t.Helper()

	issue, err := a.FetchIssueByID(context.Background(), id)
	if err != nil {
		t.Fatalf("FetchIssueByID(%q): %v", id, err)
	}
	candidates, err := a.FetchCandidateIssues(context.Background())
	if err != nil {
		t.Fatalf("FetchCandidateIssues: %v", err)
	}
	return issue, candidates
}

func TestLabelWrites_OverlayKeepsEveryLabelAndHidesFixtureLabels(t *testing.T) {
	t.Parallel()

	a := newAdapter(t, fixture("basic.json"), nil)
	ctx := context.Background()

	for _, label := range []string{"needs-human", "urgent"} {
		if err := a.AddLabel(ctx, "10001", label); err != nil {
			t.Fatalf("AddLabel(%q): %v", label, err)
		}
	}
	if err := a.RemoveLabel(ctx, "10001", "feature"); err != nil {
		t.Fatalf("RemoveLabel(%q): %v", "feature", err)
	}
	if err := a.RemoveLabel(ctx, "10001", "needs-human"); err != nil {
		t.Fatalf("RemoveLabel(%q): %v", "needs-human", err)
	}

	issue, candidates := fetchIssueAndCandidates(t, a, "10001")
	adaptertest.AssertLabelVisible(t, "urgent", true, issue, candidates)
	adaptertest.AssertLabelVisible(t, "auth", true, issue, candidates)
	adaptertest.AssertLabelVisible(t, "feature", false, issue, candidates)
	adaptertest.AssertLabelVisible(t, "needs-human", false, issue, candidates)
}

func TestLabelWrites_UnknownIssueIsNotFound(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		write func(*FileAdapter) error
	}{
		{"AddLabel", func(a *FileAdapter) error { return a.AddLabel(context.Background(), "nonexistent", "urgent") }},
		{"RemoveLabel", func(a *FileAdapter) error { return a.RemoveLabel(context.Background(), "nonexistent", "urgent") }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			a := newAdapter(t, fixture("basic.json"), nil)

			err := tt.write(a)

			requireTrackerErrorKind(t, err, domain.ErrTrackerNotFound)
		})
	}
}

func TestCommentIssue(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	t.Run("comment visible via FetchIssueComments", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, fixture("basic.json"), nil)
		id, err := a.CommentIssue(ctx, "10001", "session dispatched")
		if err != nil {
			t.Fatalf("CommentIssue: %v", err)
		}

		comments, err := a.FetchIssueComments(ctx, "10001")
		if err != nil {
			t.Fatalf("FetchIssueComments: %v", err)
		}

		if len(comments) != 2 {
			t.Fatalf("comment count = %d, want 2", len(comments))
		}
		last := comments[len(comments)-1]
		if last.Body != "session dispatched" {
			t.Errorf("last comment body = %q, want %q", last.Body, "session dispatched")
		}
		if last.CreatedAt == "" {
			t.Error("last comment CreatedAt is empty, want RFC3339 timestamp")
		}
		adaptertest.AssertPostedCommentListed(t, id, comments)
		if id == "c1" {
			t.Errorf("CommentIssue identity = %q, equals the fixture comment's id", id)
		}

		issue, err := a.FetchIssueByID(ctx, "10001")
		if err != nil {
			t.Fatalf("FetchIssueByID: %v", err)
		}
		adaptertest.AssertPostedCommentListed(t, id, issue.Comments)
	})

	t.Run("comment appended after existing fixture comments", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, fixture("basic.json"), nil)
		if _, err := a.CommentIssue(ctx, "10001", "new comment"); err != nil {
			t.Fatalf("CommentIssue: %v", err)
		}

		comments, err := a.FetchIssueComments(ctx, "10001")
		if err != nil {
			t.Fatalf("FetchIssueComments: %v", err)
		}

		if comments[0].Body != "Needs SSO support." {
			t.Errorf("comments[0].Body = %q, want %q", comments[0].Body, "Needs SSO support.")
		}
		if comments[len(comments)-1].Body != "new comment" {
			t.Errorf("last comment = %q, want %q", comments[len(comments)-1].Body, "new comment")
		}
	})

	t.Run("multiple comments accumulate in order", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, fixture("basic.json"), nil)

		for _, text := range []string{"first", "second", "third"} {
			if _, err := a.CommentIssue(ctx, "10002", text); err != nil {
				t.Fatalf("CommentIssue(%q): %v", text, err)
			}
		}

		comments, err := a.FetchIssueComments(ctx, "10002")
		if err != nil {
			t.Fatalf("FetchIssueComments: %v", err)
		}

		if len(comments) != 3 {
			t.Fatalf("comment count = %d, want 3", len(comments))
		}
		for i, want := range []string{"first", "second", "third"} {
			if comments[i].Body != want {
				t.Errorf("comments[%d].Body = %q, want %q", i, comments[i].Body, want)
			}
		}
	})

	t.Run("comment does not affect other issues", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, fixture("basic.json"), nil)
		if _, err := a.CommentIssue(ctx, "10001", "isolated"); err != nil {
			t.Fatalf("CommentIssue: %v", err)
		}

		comments, err := a.FetchIssueComments(ctx, "10002")
		if err != nil {
			t.Fatalf("FetchIssueComments: %v", err)
		}
		for _, c := range comments {
			if c.Body == "isolated" {
				t.Error("comment on 10001 appeared in 10002 comments")
			}
		}
	})

	t.Run("issue not found returns ErrTrackerNotFound", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, fixture("basic.json"), nil)
		_, err := a.CommentIssue(ctx, "nonexistent", "text")
		requireTrackerErrorKind(t, err, domain.ErrTrackerNotFound)
	})

	t.Run("file read error propagated", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, "testdata/does_not_exist.json", nil)
		_, err := a.CommentIssue(ctx, "10001", "text")
		requireTrackerErrorKind(t, err, domain.ErrTrackerPayload)
	})

	t.Run("metrics success", func(t *testing.T) {
		t.Parallel()

		a, spy := newAdapterWithMetrics(t, fixture("basic.json"))
		if _, err := a.CommentIssue(ctx, "10001", "track me"); err != nil {
			t.Fatalf("CommentIssue: %v", err)
		}
		requireSingleCall(t, spy, "comment", "success")
	})

	t.Run("metrics error on not found", func(t *testing.T) {
		t.Parallel()

		a, spy := newAdapterWithMetrics(t, fixture("basic.json"))
		_, _ = a.CommentIssue(ctx, "nonexistent", "text")
		requireSingleCall(t, spy, "comment", "error")
	})

	t.Run("metrics error on file read failure", func(t *testing.T) {
		t.Parallel()

		a, spy := newAdapterWithMetrics(t, "testdata/does_not_exist.json")
		_, _ = a.CommentIssue(ctx, "10001", "text")
		requireSingleCall(t, spy, "comment", "error")
	})

	t.Run("concurrent safety", func(t *testing.T) {
		t.Parallel()

		a := newAdapter(t, fixture("basic.json"), nil)
		const goroutines = 20

		var wg sync.WaitGroup
		wg.Add(goroutines)
		for i := range goroutines {
			go func(n int) {
				defer wg.Done()
				_, _ = a.CommentIssue(ctx, "10001", fmt.Sprintf("goroutine %d", n))
			}(i)
		}
		wg.Wait()

		comments, err := a.FetchIssueComments(ctx, "10001")
		if err != nil {
			t.Fatalf("FetchIssueComments: %v", err)
		}
		if len(comments) != 21 {
			t.Errorf("comment count = %d, want 21", len(comments))
		}
	})
}

func TestFetchCandidateIssueByIDEquivalence(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	activeStates := []any{"to do", "in progress"}
	a := newAdapter(t, fixture("basic.json"), activeStates)

	candidates, err := a.FetchCandidateIssues(ctx)
	if err != nil {
		t.Fatalf("FetchCandidateIssues: %v", err)
	}

	candidateSet := make(map[string]bool, len(candidates))
	for _, c := range candidates {
		candidateSet[c.ID] = true
	}

	activeSet := make(map[string]bool, len(activeStates))
	for _, s := range activeStates {
		activeSet[s.(string)] = true
	}

	// Equivalence: issue in candidates iff FetchIssueByID returns it without error
	// and its state is in the configured active states.
	allIDs := []string{"10001", "10002", "10003"}
	for _, id := range allIDs {
		issue, fetchErr := a.FetchIssueByID(ctx, id)
		if fetchErr != nil {
			// FetchIssueByID error means the issue must not be in candidates.
			if candidateSet[id] {
				t.Errorf("issue %s: in candidates but FetchIssueByID returned error: %v", id, fetchErr)
			}
			continue
		}
		inActive := activeSet[strings.ToLower(issue.State)]
		inCandidates := candidateSet[id]
		if inActive != inCandidates {
			t.Errorf("issue %s (state=%q): in candidates=%v, in active states=%v \u2014 must be equal",
				id, issue.State, inCandidates, inActive)
		}
	}

	// Negative: non-existent ID returns ErrTrackerNotFound.
	_, err = a.FetchIssueByID(ctx, "99999")
	requireTrackerErrorKind(t, err, domain.ErrTrackerNotFound)
}
