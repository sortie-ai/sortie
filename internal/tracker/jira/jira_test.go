package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/sortie-ai/sortie/internal/adaptertest"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/registry"
)

func validConfig(endpoint string) map[string]any {
	return map[string]any{
		"endpoint":      endpoint,
		"api_key":       "user@test.com:api_token_123",
		"project":       "PROJ",
		"active_states": []any{"To Do", "In Progress"},
	}
}

func mustAdapter(t *testing.T, config map[string]any) *JiraAdapter {
	t.Helper()
	a, err := NewJiraAdapter(config)
	if err != nil {
		t.Fatalf("NewJiraAdapter: %v", err)
	}
	return a.(*JiraAdapter)
}

func assertTrackerErrorKind(t *testing.T, err error, want domain.TrackerErrorKind) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with kind %q, got nil", want)
	}
	adaptertest.AssertTrackerErrorKind(t, err, want)
}

func loadFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("reading fixture %s: %v", name, err)
	}
	return data
}

func TestNewJiraAdapter(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		config   map[string]any
		wantErr  bool
		wantKind domain.TrackerErrorKind
	}{
		{
			name:   "valid config",
			config: validConfig("https://test.atlassian.net"),
		},
		{
			name:     "missing endpoint",
			config:   map[string]any{"api_key": "u@t.com:tok", "project": "P"},
			wantErr:  true,
			wantKind: domain.ErrTrackerPayload,
		},
		{
			name:     "empty endpoint",
			config:   map[string]any{"endpoint": "", "api_key": "u@t.com:tok", "project": "P"},
			wantErr:  true,
			wantKind: domain.ErrTrackerPayload,
		},
		{
			name:     "missing api_key",
			config:   map[string]any{"endpoint": "https://x.atlassian.net", "project": "P"},
			wantErr:  true,
			wantKind: domain.ErrMissingTrackerAPIKey,
		},
		{
			name:     "api_key without colon",
			config:   map[string]any{"endpoint": "https://x.atlassian.net", "api_key": "noatsign", "project": "P"},
			wantErr:  true,
			wantKind: domain.ErrTrackerAuth,
		},
		{
			name:     "api_key with only colon at start",
			config:   map[string]any{"endpoint": "https://x.atlassian.net", "api_key": ":token", "project": "P"},
			wantErr:  true,
			wantKind: domain.ErrTrackerAuth,
		},
		{
			name:     "api_key with trailing colon (empty token)",
			config:   map[string]any{"endpoint": "https://x.atlassian.net", "api_key": "email:", "project": "P"},
			wantErr:  true,
			wantKind: domain.ErrTrackerAuth,
		},
		{
			name:     "missing project",
			config:   map[string]any{"endpoint": "https://x.atlassian.net", "api_key": "u@t.com:tok"},
			wantErr:  true,
			wantKind: domain.ErrMissingTrackerProject,
		},
		{
			name:     "endpoint contains REST API path",
			config:   map[string]any{"endpoint": "https://x.atlassian.net/rest/api/3", "api_key": "u@t.com:tok", "project": "P"},
			wantErr:  true,
			wantKind: domain.ErrTrackerPayload,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			a, err := NewJiraAdapter(tt.config)
			if tt.wantErr {
				assertTrackerErrorKind(t, err, tt.wantKind)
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

func TestNewJiraAdapter_QueryFilter(t *testing.T) {
	t.Parallel()

	config := validConfig("https://x.atlassian.net")
	config["query_filter"] = "component = 'api'"
	a := mustAdapter(t, config)
	if a.queryFilter != "component = 'api'" {
		t.Errorf("queryFilter = %q, want %q", a.queryFilter, "component = 'api'")
	}
}

func TestNewJiraAdapter_QueryFilter_Absent(t *testing.T) {
	t.Parallel()

	a := mustAdapter(t, validConfig("https://x.atlassian.net"))
	if a.queryFilter != "" {
		t.Errorf("queryFilter = %q, want empty", a.queryFilter)
	}
}

func TestNewJiraAdapter_EndpointTrailingSlash(t *testing.T) {
	t.Parallel()

	config := validConfig("https://x.atlassian.net/")
	a := mustAdapter(t, config)
	if a.endpoint != "https://x.atlassian.net" {
		t.Errorf("endpoint = %q, want trailing slash stripped", a.endpoint)
	}
}

// TestNewJiraAdapter_TypeFaultVsAbsentKey covers the distinction between a
// wrong-typed config key and an absent one: both report
// domain.ErrTrackerPayload, but the type fault carries the typed-fault
// message while the absent key keeps its existing "missing required
// config key" message.
func TestNewJiraAdapter_TypeFaultVsAbsentKey(t *testing.T) {
	t.Parallel()

	t.Run("endpoint wrong type", func(t *testing.T) {
		t.Parallel()

		config := validConfig("https://x.atlassian.net")
		config["endpoint"] = 4242

		_, err := NewJiraAdapter(config)

		var te *domain.TrackerError
		if !errors.As(err, &te) {
			t.Fatalf("error type = %T, want *domain.TrackerError", err)
		}
		if te.Kind != domain.ErrTrackerPayload {
			t.Errorf("TrackerError.Kind = %q, want %q", te.Kind, domain.ErrTrackerPayload)
		}
		if te.Message != "endpoint: expected string, got integer" {
			t.Errorf("TrackerError.Message = %q, want %q", te.Message, "endpoint: expected string, got integer")
		}
	})

	t.Run("endpoint absent", func(t *testing.T) {
		t.Parallel()

		config := validConfig("https://x.atlassian.net")
		delete(config, "endpoint")

		_, err := NewJiraAdapter(config)

		var te *domain.TrackerError
		if !errors.As(err, &te) {
			t.Fatalf("error type = %T, want *domain.TrackerError", err)
		}
		if te.Kind != domain.ErrTrackerPayload {
			t.Errorf("TrackerError.Kind = %q, want %q", te.Kind, domain.ErrTrackerPayload)
		}
		if te.Message != "missing required config key: endpoint" {
			t.Errorf("TrackerError.Message = %q, want %q", te.Message, "missing required config key: endpoint")
		}
	})
}

func TestRegistration(t *testing.T) {
	t.Parallel()

	ctor, err := registry.Trackers.Get("jira")
	if err != nil {
		t.Fatalf("registry.Trackers.Get(jira): %v", err)
	}
	if ctor == nil {
		t.Fatal("constructor is nil")
	}
}

func TestFetchCandidateIssues_SinglePage(t *testing.T) {
	t.Parallel()

	fixture := loadFixture(t, "search_single_page.json")
	var receivedJQL string
	var requestCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount.Add(1)
		receivedJQL = r.URL.Query().Get("jql")
		w.WriteHeader(http.StatusOK)
		w.Write(fixture) //nolint:errcheck // test helper
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	issues, err := a.FetchCandidateIssues(context.Background())
	if err != nil {
		t.Fatalf("FetchCandidateIssues: %v", err)
	}
	if len(issues) != 2 {
		t.Fatalf("len = %d, want 2", len(issues))
	}

	// searchFields already names issuelinks, so a single-page candidate
	// fetch costs exactly one HTTP request with no per-issue blocker
	// fan-out.
	if got := requestCount.Load(); got != 1 {
		t.Errorf("HTTP request count = %d, want 1 (no per-issue blocker fan-out)", got)
	}

	if issues[0].Identifier != "PROJ-1" {
		t.Errorf("issues[0].Identifier = %q", issues[0].Identifier)
	}
	if issues[0].Labels[0] != "feature" || issues[0].Labels[1] != "auth" {
		t.Errorf("labels not lowercased: %v", issues[0].Labels)
	}
	if issues[0].Comments != nil {
		t.Error("Comments should be nil for search results")
	}

	if issues[1].Identifier != "PROJ-2" {
		t.Errorf("issues[1].Identifier = %q", issues[1].Identifier)
	}
	if issues[1].Comments != nil {
		t.Error("Comments should be nil for search results")
	}

	adaptertest.AssertIssueNormalized(t, issues[0])
	adaptertest.AssertIssueNormalized(t, issues[1])

	if !strings.Contains(receivedJQL, "ORDER BY priority DESC, created ASC") {
		t.Errorf("JQL missing ORDER BY: %q", receivedJQL)
	}
}

func TestFetchCandidateIssues_PriorityOrder(t *testing.T) {
	t.Parallel()

	fixture := loadFixture(t, "search_priority_order.json")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write(fixture) //nolint:errcheck // test helper
	}))
	defer srv.Close()

	issues, err := mustAdapter(t, validConfig(srv.URL)).FetchCandidateIssues(context.Background())
	if err != nil {
		t.Fatalf("FetchCandidateIssues: %v", err)
	}

	adaptertest.AssertCandidatePriority(t, "jira", issues, []string{"PROJ-2", "PROJ-3", "PROJ-4"})
}

func TestFetchCandidateIssues_MultiPage(t *testing.T) {
	t.Parallel()

	page1 := loadFixture(t, "search_multi_page_1.json")
	page2 := loadFixture(t, "search_multi_page_2.json")

	var callCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := callCount.Add(1)
		if n == 1 {
			w.Write(page1) //nolint:errcheck // test helper
		} else {
			if r.URL.Query().Get("nextPageToken") != "cursor_abc" {
				t.Errorf("expected nextPageToken=cursor_abc, got %q", r.URL.Query().Get("nextPageToken"))
			}
			w.Write(page2) //nolint:errcheck // test helper
		}
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	issues, err := a.FetchCandidateIssues(context.Background())
	if err != nil {
		t.Fatalf("FetchCandidateIssues: %v", err)
	}
	if len(issues) != 2 {
		t.Fatalf("len = %d, want 2 across 2 pages", len(issues))
	}
	if issues[0].Identifier != "PROJ-3" {
		t.Errorf("issues[0].Identifier = %q, want PROJ-3", issues[0].Identifier)
	}
	if issues[1].Identifier != "PROJ-4" {
		t.Errorf("issues[1].Identifier = %q, want PROJ-4", issues[1].Identifier)
	}
}

func TestFetchCandidateIssues_Empty(t *testing.T) {
	t.Parallel()

	fixture := loadFixture(t, "search_empty.json")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(fixture) //nolint:errcheck // test helper
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	issues, err := a.FetchCandidateIssues(context.Background())
	if err != nil {
		t.Fatalf("FetchCandidateIssues: %v", err)
	}
	if issues == nil {
		t.Fatal("issues is nil, want non-nil empty slice")
	}
	if len(issues) != 0 {
		t.Errorf("len = %d, want 0", len(issues))
	}
}

func TestFetchCandidateIssues_EmptyActiveStatesSendsNoRequest(t *testing.T) {
	t.Parallel()

	var requestCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount.Add(1)
	}))
	defer srv.Close()

	config := validConfig(srv.URL)
	config["active_states"] = []any{}
	a := mustAdapter(t, config)
	issues, err := a.FetchCandidateIssues(context.Background())
	if err != nil {
		t.Fatalf("FetchCandidateIssues: %v", err)
	}

	if issues == nil || len(issues) != 0 {
		t.Errorf("FetchCandidateIssues(empty active) = %v, want non-nil empty slice", issues)
	}
	if got := requestCount.Load(); got != 0 {
		t.Errorf("HTTP request count = %d, want 0", got)
	}
}

func TestFetchCandidateIssues_AuthError(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	_, err := a.FetchCandidateIssues(context.Background())
	assertTrackerErrorKind(t, err, domain.ErrTrackerAuth)
}

func TestFetchCandidateIssues_ServerError(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	_, err := a.FetchCandidateIssues(context.Background())
	assertTrackerErrorKind(t, err, domain.ErrTrackerTransport)
}

func TestFetchCandidateIssues_JQLSanitization(t *testing.T) {
	t.Parallel()

	var receivedJQL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedJQL = r.URL.Query().Get("jql")
		w.Write(loadFixture(t, "search_empty.json")) //nolint:errcheck // test helper
	}))
	defer srv.Close()

	config := validConfig(srv.URL)
	config["active_states"] = []any{`To "Do`}
	a := mustAdapter(t, config)
	_, err := a.FetchCandidateIssues(context.Background())
	if err != nil {
		t.Fatalf("FetchCandidateIssues: %v", err)
	}
	// Embedded " should be stripped
	if strings.Contains(receivedJQL, `To "Do`) {
		t.Errorf("JQL contains unsanitized state: %q", receivedJQL)
	}
	if !strings.Contains(receivedJQL, `"To Do"`) {
		t.Errorf("JQL missing sanitized state: %q", receivedJQL)
	}
}

func TestFetchCandidateIssues_StringSliceActiveStates(t *testing.T) {
	t.Parallel()

	// Regression: config layer passes []string; the adapter must use those states in the JQL query.
	var receivedJQL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedJQL = r.URL.Query().Get("jql")
		w.Write(loadFixture(t, "search_empty.json")) //nolint:errcheck // test helper
	}))
	defer srv.Close()

	config := validConfig(srv.URL)
	config["active_states"] = []string{"To Do", "Code Review"}
	a := mustAdapter(t, config)
	_, err := a.FetchCandidateIssues(context.Background())
	if err != nil {
		t.Fatalf("FetchCandidateIssues: %v", err)
	}
	if !strings.Contains(receivedJQL, `"To Do"`) {
		t.Errorf("JQL missing 'To Do' state: %q", receivedJQL)
	}
	if !strings.Contains(receivedJQL, `"Code Review"`) {
		t.Errorf("JQL missing 'Code Review' state: %q", receivedJQL)
	}
}

func TestFetchCandidateIssues_QueryFilter(t *testing.T) {
	t.Parallel()

	var receivedJQL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedJQL = r.URL.Query().Get("jql")
		w.Write(loadFixture(t, "search_empty.json")) //nolint:errcheck // test helper
	}))
	defer srv.Close()

	config := validConfig(srv.URL)
	config["query_filter"] = "component = 'api' OR component = 'web'"
	a := mustAdapter(t, config)
	_, err := a.FetchCandidateIssues(context.Background())
	if err != nil {
		t.Fatalf("FetchCandidateIssues: %v", err)
	}
	if !strings.Contains(receivedJQL, "AND (component = 'api' OR component = 'web')") {
		t.Errorf("JQL missing queryFilter: %q", receivedJQL)
	}
}

func TestFetchCandidateIssues_NoQueryFilter(t *testing.T) {
	t.Parallel()

	var receivedJQL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedJQL = r.URL.Query().Get("jql")
		w.Write(loadFixture(t, "search_empty.json")) //nolint:errcheck // test helper
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	_, err := a.FetchCandidateIssues(context.Background())
	if err != nil {
		t.Fatalf("FetchCandidateIssues: %v", err)
	}
	// Should not have dangling AND before ORDER BY
	before0, _, ok := strings.Cut(receivedJQL, "ORDER BY")
	if !ok {
		t.Fatalf("JQL missing ORDER BY: %q", receivedJQL)
	}
	before := before0
	if strings.HasSuffix(strings.TrimSpace(before), "AND") {
		t.Errorf("JQL has trailing AND before ORDER BY: %q", receivedJQL)
	}
}

func TestFetchIssueByID_WithComments(t *testing.T) {
	t.Parallel()

	issueData := loadFixture(t, "issue_detail.json")
	commentsData := loadFixture(t, "comments.json")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/comment"):
			w.Write(commentsData) //nolint:errcheck // test helper
		default:
			w.Write(issueData) //nolint:errcheck // test helper
		}
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	issue, err := a.FetchIssueByID(context.Background(), "PROJ-5")
	if err != nil {
		t.Fatalf("FetchIssueByID: %v", err)
	}

	if issue.Identifier != "PROJ-5" {
		t.Errorf("Identifier = %q", issue.Identifier)
	}
	if issue.Title != "Refactor database layer" {
		t.Errorf("Title = %q", issue.Title)
	}
	// ADF description flattened
	if !strings.Contains(issue.Description, "Refactor the persistence layer:") {
		t.Errorf("Description = %q, should contain flattened text", issue.Description)
	}
	// Comments populated
	if issue.Comments == nil {
		t.Fatal("Comments is nil")
	}
	if len(issue.Comments) != 2 {
		t.Fatalf("len(Comments) = %d, want 2", len(issue.Comments))
	}
	if issue.Comments[0].Author != "Alice Smith" {
		t.Errorf("Comments[0].Author = %q", issue.Comments[0].Author)
	}
	if issue.Comments[0].Body != "Looks good, please proceed." {
		t.Errorf("Comments[0].Body = %q", issue.Comments[0].Body)
	}
	// Second comment has nil author
	if issue.Comments[1].Author != "" {
		t.Errorf("Comments[1].Author = %q, want empty for nil author", issue.Comments[1].Author)
	}
}

func TestFetchIssueByID_NoComments(t *testing.T) {
	t.Parallel()

	issueData := loadFixture(t, "issue_detail.json")
	emptyComments := loadFixture(t, "comments_empty.json")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/comment") {
			w.Write(emptyComments) //nolint:errcheck // test helper
		} else {
			w.Write(issueData) //nolint:errcheck // test helper
		}
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	issue, err := a.FetchIssueByID(context.Background(), "PROJ-5")
	if err != nil {
		t.Fatalf("FetchIssueByID: %v", err)
	}
	if issue.Comments == nil {
		t.Fatal("Comments is nil, want non-nil empty slice")
	}
	if len(issue.Comments) != 0 {
		t.Errorf("len(Comments) = %d, want 0", len(issue.Comments))
	}
}

func TestFetchIssueByID_NotFound(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	_, err := a.FetchIssueByID(context.Background(), "PROJ-999")
	assertTrackerErrorKind(t, err, domain.ErrTrackerNotFound)

	var te *domain.TrackerError
	errors.As(err, &te)
	if !strings.Contains(te.Message, "PROJ-999") {
		t.Errorf("error message = %q, should contain issue ID", te.Message)
	}
}

func TestFetchIssueByID_MultiPageComments(t *testing.T) {
	t.Parallel()

	issueData := loadFixture(t, "issue_detail.json")
	commentsPage1 := loadFixture(t, "comments_multi_page_1.json")
	commentsPage2 := loadFixture(t, "comments_multi_page_2.json")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/comment") {
			startAt := r.URL.Query().Get("startAt")
			if startAt == "0" || startAt == "" {
				w.Write(commentsPage1) //nolint:errcheck // test helper
			} else {
				w.Write(commentsPage2) //nolint:errcheck // test helper
			}
		} else {
			w.Write(issueData) //nolint:errcheck // test helper
		}
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	issue, err := a.FetchIssueByID(context.Background(), "PROJ-5")
	if err != nil {
		t.Fatalf("FetchIssueByID: %v", err)
	}
	if len(issue.Comments) != 3 {
		t.Fatalf("len(Comments) = %d, want 3", len(issue.Comments))
	}
	if issue.Comments[0].ID != "30001" {
		t.Errorf("Comments[0].ID = %q, want 30001", issue.Comments[0].ID)
	}
	if issue.Comments[2].ID != "30003" {
		t.Errorf("Comments[2].ID = %q, want 30003", issue.Comments[2].ID)
	}
}

func TestFetchIssuesByStates_EmptyStates(t *testing.T) {
	t.Parallel()

	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	issues, err := a.FetchIssuesByStates(context.Background(), []string{})
	if err != nil {
		t.Fatalf("FetchIssuesByStates: %v", err)
	}
	if issues == nil {
		t.Fatal("issues is nil, want non-nil empty slice")
	}
	if len(issues) != 0 {
		t.Errorf("len = %d, want 0", len(issues))
	}
	adaptertest.AssertNoRequestOnEmptyInput(t, calls, "FetchIssuesByStates")
}

func TestFetchIssuesByStates_SingleState(t *testing.T) {
	t.Parallel()

	var receivedJQL string
	fixture := loadFixture(t, "search_single_page.json")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedJQL = r.URL.Query().Get("jql")
		w.Write(fixture) //nolint:errcheck // test helper
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	issues, err := a.FetchIssuesByStates(context.Background(), []string{"Done"})
	if err != nil {
		t.Fatalf("FetchIssuesByStates: %v", err)
	}
	if len(issues) != 2 {
		t.Fatalf("len = %d, want 2", len(issues))
	}
	if !strings.Contains(receivedJQL, `status IN ("Done")`) {
		t.Errorf("JQL = %q, should contain status IN (\"Done\")", receivedJQL)
	}
	if !strings.Contains(receivedJQL, "ORDER BY created ASC") {
		t.Errorf("JQL = %q, should contain ORDER BY created ASC", receivedJQL)
	}
}

func TestFetchIssuesByStates_QueryFilter(t *testing.T) {
	t.Parallel()

	var receivedJQL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedJQL = r.URL.Query().Get("jql")
		w.Write(loadFixture(t, "search_empty.json")) //nolint:errcheck // test helper
	}))
	defer srv.Close()

	config := validConfig(srv.URL)
	config["query_filter"] = "label = 'critical'"
	a := mustAdapter(t, config)
	_, err := a.FetchIssuesByStates(context.Background(), []string{"Done"})
	if err != nil {
		t.Fatalf("FetchIssuesByStates: %v", err)
	}
	if !strings.Contains(receivedJQL, "AND (label = 'critical')") {
		t.Errorf("JQL = %q, should contain query filter", receivedJQL)
	}
}

func TestFetchIssueStatesByIDs_Empty(t *testing.T) {
	t.Parallel()

	var called bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	result, err := a.FetchIssueStatesByIDs(context.Background(), []string{})
	if err != nil {
		t.Fatalf("FetchIssueStatesByIDs: %v", err)
	}
	if result == nil {
		t.Fatal("result is nil")
	}
	if len(result) != 0 {
		t.Errorf("len = %d, want 0", len(result))
	}
	if called {
		t.Error("server was called, but empty IDs should return immediately")
	}
}

func TestFetchIssueStatesByIDs_SingleBatch(t *testing.T) {
	t.Parallel()

	var receivedJQL string
	resp := searchResponse{
		Issues: []jiraIssue{
			{ID: "1", Key: "PROJ-1", Fields: jiraFields{Status: &jiraStatus{Name: "To Do"}}},
			{ID: "2", Key: "PROJ-2", Fields: jiraFields{Status: &jiraStatus{Name: "Done"}}},
		},
	}
	respBytes, _ := json.Marshal(resp)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedJQL = r.URL.Query().Get("jql")
		w.Write(respBytes) //nolint:errcheck // test helper
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	result, err := a.FetchIssueStatesByIDs(context.Background(), []string{"1", "2", "3"})
	if err != nil {
		t.Fatalf("FetchIssueStatesByIDs: %v", err)
	}

	// ID "3" is missing from response; omitted from map
	if len(result) != 2 {
		t.Fatalf("len = %d, want 2", len(result))
	}
	if result["1"] != "To Do" {
		t.Errorf("result[\"1\"] = %q, want To Do", result["1"])
	}
	if result["2"] != "Done" {
		t.Errorf("result[\"2\"] = %q, want Done", result["2"])
	}
	if _, exists := result["3"]; exists {
		t.Error("ID \"3\" should be absent from result")
	}
	adaptertest.AssertStateMapOmitsMissing(t, []string{"1", "2", "3"}, result)

	// Verify JQL uses id IN (numeric IDs), not key IN
	if !strings.Contains(receivedJQL, "id IN") {
		t.Errorf("JQL = %q, should use id IN", receivedJQL)
	}
	if strings.Contains(receivedJQL, "key IN") {
		t.Errorf("JQL = %q, should NOT use key IN", receivedJQL)
	}
}

func TestFetchIssueStatesByIDs_MultiBatch(t *testing.T) {
	t.Parallel()

	var requestCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount.Add(1)
		jql := r.URL.Query().Get("jql")
		if !strings.Contains(jql, "id IN") {
			t.Errorf("JQL = %q, should use id IN", jql)
		}

		// Verify the batch does not exceed 40 IDs.
		if _, after, ok := strings.Cut(jql, "id IN ("); ok {
			inner := after
			if before, _, ok := strings.Cut(inner, ")"); ok {
				idCount := len(strings.Split(strings.TrimSpace(before), ","))
				if idCount > 40 {
					t.Errorf("batch has %d IDs, max allowed 40", idCount)
				}
			}
		}

		// Return one issue per batch
		resp := searchResponse{
			Issues: []jiraIssue{
				{ID: "1", Key: "PROJ-1", Fields: jiraFields{Status: &jiraStatus{Name: "Open"}}},
			},
		}
		data, _ := json.Marshal(resp)
		w.Write(data) //nolint:errcheck // test helper
	}))
	defer srv.Close()

	// Create 45 numeric IDs to force 2 batches (40 + 5)
	ids := make([]string, 45)
	for i := range ids {
		ids[i] = fmt.Sprintf("%d", i+1)
	}

	a := mustAdapter(t, validConfig(srv.URL))
	_, err := a.FetchIssueStatesByIDs(context.Background(), ids)
	if err != nil {
		t.Fatalf("FetchIssueStatesByIDs: %v", err)
	}

	if got := requestCount.Load(); got != 2 {
		t.Errorf("request count = %d, want 2 batches", got)
	}
}

func TestFetchIssueStatesByIDs_NoQueryFilter(t *testing.T) {
	t.Parallel()

	var receivedJQL string
	resp := searchResponse{
		Issues: []jiraIssue{
			{ID: "10001", Key: "PROJ-1", Fields: jiraFields{Status: &jiraStatus{Name: "Open"}}},
		},
	}
	respBytes, _ := json.Marshal(resp)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedJQL = r.URL.Query().Get("jql")
		w.Write(respBytes) //nolint:errcheck // test helper
	}))
	defer srv.Close()

	config := validConfig(srv.URL)
	config["query_filter"] = "component = 'api'"
	a := mustAdapter(t, config)
	_, err := a.FetchIssueStatesByIDs(context.Background(), []string{"10001"})
	if err != nil {
		t.Fatalf("FetchIssueStatesByIDs: %v", err)
	}
	// queryFilter must NOT be in the JQL for state-by-IDs
	if strings.Contains(receivedJQL, "component") {
		t.Errorf("JQL = %q, should NOT contain queryFilter", receivedJQL)
	}
	// Must use id IN, not key IN
	if !strings.Contains(receivedJQL, "id IN") {
		t.Errorf("JQL = %q, should use id IN", receivedJQL)
	}
}

// TestFetchIssueStatesByIDs_ResultKeyedByID verifies the regression fix:
// results must be keyed by numeric ID (iss.ID), not by Jira key
// (iss.Identifier). Callers (reconciliation, worker state refresh)
// look up by issue.ID which is the numeric internal Jira ID.
func TestFetchIssueStatesByIDs_ResultKeyedByID(t *testing.T) {
	t.Parallel()

	resp := searchResponse{
		Issues: []jiraIssue{
			{ID: "10037", Key: "ST-5", Fields: jiraFields{Status: &jiraStatus{Name: "Done"}}},
		},
	}
	respBytes, _ := json.Marshal(resp)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write(respBytes) //nolint:errcheck // test helper
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	result, err := a.FetchIssueStatesByIDs(context.Background(), []string{"10037"})
	if err != nil {
		t.Fatalf("FetchIssueStatesByIDs: %v", err)
	}

	// Must be keyed by numeric ID, not by Jira key
	if result["10037"] != "Done" {
		t.Errorf("result[\"10037\"] = %q, want \"Done\"", result["10037"])
	}
	if _, exists := result["ST-5"]; exists {
		t.Error("result should NOT be keyed by Jira key \"ST-5\"")
	}
}

func TestFetchIssueStatesAndLabelsByIDs_RequestsAndReturnsLabels(t *testing.T) {
	t.Parallel()

	respBytes, _ := json.Marshal(searchResponse{Issues: []jiraIssue{
		{ID: "10001", Key: "PROJ-1", Fields: jiraFields{Status: &jiraStatus{Name: "Parked"}, Labels: []string{"Needs-Review", "backend"}}},
	}})
	var gotFields atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotFields.Store(r.URL.Query().Get("fields"))
		w.Write(respBytes) //nolint:errcheck // test helper
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	got, err := a.FetchIssueStatesAndLabelsByIDs(context.Background(), []string{"10001"})
	if err != nil {
		t.Fatalf("FetchIssueStatesAndLabelsByIDs: %v", err)
	}

	if fields, _ := gotFields.Load().(string); fields != "status,labels" {
		t.Errorf("search fields = %q, want %q", fields, "status,labels")
	}
	if labels, want := got["10001"].Labels, []string{"needs-review", "backend"}; !slices.Equal(labels, want) {
		t.Errorf("FetchIssueStatesAndLabelsByIDs labels = %v, want %v", labels, want)
	}
}

func TestFetchIssueStatesByIdentifiers_Empty(t *testing.T) {
	t.Parallel()

	var called bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	result, err := a.FetchIssueStatesByIdentifiers(context.Background(), []string{})
	if err != nil {
		t.Fatalf("FetchIssueStatesByIdentifiers: %v", err)
	}
	if result == nil {
		t.Fatal("result is nil")
	}
	if len(result) != 0 {
		t.Errorf("len = %d, want 0", len(result))
	}
	if called {
		t.Error("server was called, but empty identifiers should return immediately")
	}
}

func TestFetchIssueStatesByIdentifiers_SingleBatch(t *testing.T) {
	t.Parallel()

	var receivedJQL string
	resp := searchResponse{
		Issues: []jiraIssue{
			{ID: "1", Key: "PROJ-1", Fields: jiraFields{Status: &jiraStatus{Name: "To Do"}}},
			{ID: "2", Key: "PROJ-2", Fields: jiraFields{Status: &jiraStatus{Name: "Done"}}},
		},
	}
	respBytes, _ := json.Marshal(resp)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedJQL = r.URL.Query().Get("jql")
		w.Write(respBytes) //nolint:errcheck // test helper
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	result, err := a.FetchIssueStatesByIdentifiers(context.Background(), []string{"PROJ-1", "PROJ-2", "PROJ-3"})
	if err != nil {
		t.Fatalf("FetchIssueStatesByIdentifiers: %v", err)
	}

	// PROJ-3 is missing from response; omitted from map.
	if len(result) != 2 {
		t.Fatalf("len = %d, want 2", len(result))
	}
	if result["PROJ-1"] != "To Do" {
		t.Errorf("PROJ-1 = %q, want To Do", result["PROJ-1"])
	}
	if result["PROJ-2"] != "Done" {
		t.Errorf("PROJ-2 = %q, want Done", result["PROJ-2"])
	}
	if _, exists := result["PROJ-3"]; exists {
		t.Error("PROJ-3 should be absent from result")
	}

	if !strings.Contains(receivedJQL, "key IN") {
		t.Errorf("JQL = %q, should use key IN", receivedJQL)
	}
}

func TestFetchIssueStatesByIdentifiers_MultiBatch(t *testing.T) {
	t.Parallel()

	var requestCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount.Add(1)
		jql := r.URL.Query().Get("jql")
		keyCount := strings.Count(jql, `"PROJ-`)
		if keyCount > batchSize {
			t.Errorf("batch has %d keys, max allowed %d", keyCount, batchSize)
		}

		resp := searchResponse{
			Issues: []jiraIssue{
				{ID: "1", Key: "PROJ-1", Fields: jiraFields{Status: &jiraStatus{Name: "Open"}}},
			},
		}
		data, _ := json.Marshal(resp)
		w.Write(data) //nolint:errcheck // test helper
	}))
	defer srv.Close()

	ids := make([]string, 45)
	for i := range ids {
		ids[i] = fmt.Sprintf("PROJ-%d", i+1)
	}

	a := mustAdapter(t, validConfig(srv.URL))
	_, err := a.FetchIssueStatesByIdentifiers(context.Background(), ids)
	if err != nil {
		t.Fatalf("FetchIssueStatesByIdentifiers: %v", err)
	}

	if got := requestCount.Load(); got != 2 {
		t.Errorf("request count = %d, want 2 batches", got)
	}
}

func TestFetchIssueStatesByIdentifiers_NoQueryFilter(t *testing.T) {
	t.Parallel()

	var receivedJQL string
	resp := searchResponse{
		Issues: []jiraIssue{
			{ID: "1", Key: "PROJ-1", Fields: jiraFields{Status: &jiraStatus{Name: "Open"}}},
		},
	}
	respBytes, _ := json.Marshal(resp)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedJQL = r.URL.Query().Get("jql")
		w.Write(respBytes) //nolint:errcheck // test helper
	}))
	defer srv.Close()

	config := validConfig(srv.URL)
	config["query_filter"] = "component = 'api'"
	a := mustAdapter(t, config)
	_, err := a.FetchIssueStatesByIdentifiers(context.Background(), []string{"PROJ-1"})
	if err != nil {
		t.Fatalf("FetchIssueStatesByIdentifiers: %v", err)
	}
	if strings.Contains(receivedJQL, "component") {
		t.Errorf("JQL = %q, should NOT contain queryFilter", receivedJQL)
	}
}

func serveCommentPages(t *testing.T, pages map[string][]byte) (*JiraAdapter, func() []string) {
	t.Helper()

	var mu sync.Mutex
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		mu.Unlock()

		page, ok := pages[r.URL.Query().Get("startAt")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Write(page) //nolint:errcheck // test helper
	}))
	t.Cleanup(srv.Close)

	return mustAdapter(t, validConfig(srv.URL)), func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(requests)
	}
}

func commentsRequest(orderBy string, startAt int) string {
	return fmt.Sprintf("GET /rest/api/3/issue/PROJ-1/comment?maxResults=50&orderBy=%s&startAt=%d", orderBy, startAt)
}

func idPoint(from, to int) domain.CommentReadPoint {
	ids := make([]string, 0, to-from+1)
	for id := from; id <= to; id++ {
		ids = append(ids, strconv.Itoa(id))
	}
	encoded, _ := json.Marshal(ids)
	return domain.CommentReadPoint(encoded)
}

func TestFetchIssueComments_MultiPage(t *testing.T) {
	t.Parallel()

	a, requests := serveCommentPages(t, map[string][]byte{
		"0": loadFixture(t, "comments_multi_page_1.json"),
		"2": loadFixture(t, "comments_multi_page_2.json"),
	})

	comments, err := a.FetchIssueComments(context.Background(), "PROJ-1")
	if err != nil {
		t.Fatalf("FetchIssueComments: %v", err)
	}
	if len(comments) != 3 {
		t.Fatalf("len = %d, want 3", len(comments))
	}
	if comments[0].Body != "First comment." {
		t.Errorf("comments[0].Body = %q", comments[0].Body)
	}
	if comments[2].Body != "Third comment." {
		t.Errorf("comments[2].Body = %q", comments[2].Body)
	}
	adaptertest.AssertCommentsAscending(t, comments)

	want := []string{commentsRequest("created", 0), commentsRequest("created", 2)}
	if got := requests(); !slices.Equal(got, want) {
		t.Errorf("FetchIssueComments requests = %q, want %q", got, want)
	}
}

func TestFetchIssueCommentChanges(t *testing.T) {
	t.Parallel()

	const (
		page1 = "comment_changes_page_1.json"
		page2 = "comment_changes_page_2.json"
	)
	tests := []struct {
		name         string
		since        domain.CommentReadPoint
		pages        map[string]string
		wantRequests []string
		wantCount    int
		wantNewest   domain.Comment
		wantBodies   map[string]string
		wantNextSame bool
		wantKind     domain.TrackerErrorKind
	}{
		{
			name:         "new comment above the known page costs one request",
			since:        idPoint(20070, 20119),
			pages:        map[string]string{"0": page1},
			wantRequests: []string{commentsRequest("-created", 0)},
			wantCount:    50,
			wantNewest:   domain.Comment{ID: "20120", AuthorID: "5b10ac8d82e05b22cc7d4ef5", AuthorKind: domain.CommentAuthorPerson, UpdatedAt: "2025-03-03T11:30:00.000+0000"},
		},
		{
			name:         "unchanged issue with an edit below an unchanged comment",
			since:        idPoint(20071, 20120),
			pages:        map[string]string{"0": page1},
			wantRequests: []string{commentsRequest("-created", 0)},
			wantCount:    50,
			wantBodies:   map[string]string{"20090": "Deployment verified on staging (edited)."},
			wantNextSame: true,
		},
		{
			name:         "deleted oldest known comment still stops on page one",
			since:        `["20001","20100"]`,
			pages:        map[string]string{"0": page1},
			wantRequests: []string{commentsRequest("-created", 0)},
			wantCount:    50,
		},
		{
			name:         "no known comment on page one walks to page two and stops",
			since:        idPoint(20022, 20069),
			pages:        map[string]string{"0": page1, "50": page2},
			wantRequests: []string{commentsRequest("-created", 0), commentsRequest("-created", 50)},
			wantCount:    99,
		},
		{
			name:         "undecodable point reads the full list ascending",
			since:        "x",
			pages:        map[string]string{"0": "comments.json"},
			wantRequests: []string{commentsRequest("created", 0)},
			wantCount:    2,
		},
		{
			name:     "unparseable created time is a payload error",
			since:    `["1"]`,
			pages:    map[string]string{"0": "comment_changes_bad_created.json"},
			wantKind: domain.ErrTrackerPayload,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fixtures := make(map[string][]byte, len(tt.pages))
			for startAt, name := range tt.pages {
				fixtures[startAt] = loadFixture(t, name)
			}
			a, requests := serveCommentPages(t, fixtures)

			got, err := a.FetchIssueCommentChanges(context.Background(), "PROJ-1", tt.since)

			if tt.wantKind != "" {
				assertTrackerErrorKind(t, err, tt.wantKind)
				return
			}
			if err != nil {
				t.Fatalf("FetchIssueCommentChanges(%q): %v", tt.since, err)
			}
			if gotRequests := requests(); !slices.Equal(gotRequests, tt.wantRequests) {
				t.Errorf("FetchIssueCommentChanges(%q) requests = %q, want %q", tt.since, gotRequests, tt.wantRequests)
			}
			if len(got.Comments) != tt.wantCount {
				t.Fatalf("FetchIssueCommentChanges(%q) returned %d comments, want %d", tt.since, len(got.Comments), tt.wantCount)
			}
			adaptertest.AssertCommentsAscending(t, got.Comments)

			seen := make(map[string]bool, len(got.Comments))
			for _, c := range got.Comments {
				if seen[c.ID] {
					t.Errorf("FetchIssueCommentChanges(%q) returned comment %q twice", tt.since, c.ID)
				}
				seen[c.ID] = true
				if want, ok := tt.wantBodies[c.ID]; ok && c.Body != want {
					t.Errorf("comment %q Body = %q, want %q", c.ID, c.Body, want)
				}
			}
			if newest := got.Comments[len(got.Comments)-1]; tt.wantNewest.ID != "" &&
				(newest.ID != tt.wantNewest.ID || newest.AuthorID != tt.wantNewest.AuthorID || newest.AuthorKind != tt.wantNewest.AuthorKind || newest.UpdatedAt != tt.wantNewest.UpdatedAt) {
				t.Errorf("newest comment = %+v, want ID, AuthorID, AuthorKind, UpdatedAt of %+v", newest, tt.wantNewest)
			}
			if tt.wantNextSame && got.Next != tt.since {
				t.Errorf("FetchIssueCommentChanges(%q) Next = %q, want the given point", tt.since, got.Next)
			}
		})
	}
}

func TestFetchIssueComments_Empty(t *testing.T) {
	t.Parallel()

	fixture := loadFixture(t, "comments_empty.json")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(fixture) //nolint:errcheck // test helper
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	comments, err := a.FetchIssueComments(context.Background(), "PROJ-1")
	if err != nil {
		t.Fatalf("FetchIssueComments: %v", err)
	}
	adaptertest.AssertEmptyNonNil(t, comments, "FetchIssueComments")
}

func TestFetchIssueComments_NotFound(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	_, err := a.FetchIssueComments(context.Background(), "PROJ-999")
	assertTrackerErrorKind(t, err, domain.ErrTrackerNotFound)
}

func TestAdapterLifecycle(t *testing.T) {
	t.Parallel()

	searchFixture := loadFixture(t, "search_single_page.json")
	issueFixture := loadFixture(t, "issue_detail.json")
	commentsFixture := loadFixture(t, "comments.json")
	emptyComments := loadFixture(t, "comments_empty.json")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case path == "/rest/api/3/search/jql":
			jql := r.URL.Query().Get("jql")
			if strings.Contains(jql, "id IN") {
				// FetchIssueStatesByIDs: return minimal status keyed by numeric ID
				resp := searchResponse{
					Issues: []jiraIssue{
						{ID: "10001", Key: "PROJ-1", Fields: jiraFields{Status: &jiraStatus{Name: "To Do"}}},
						{ID: "10002", Key: "PROJ-2", Fields: jiraFields{Status: &jiraStatus{Name: "In Progress"}}},
					},
				}
				data, _ := json.Marshal(resp)
				w.Write(data) //nolint:errcheck // test helper
			} else {
				w.Write(searchFixture) //nolint:errcheck // test helper
			}
		case strings.HasSuffix(path, "/comment"):
			// Select comments or empty based on issue key.
			if strings.Contains(path, "PROJ-5") {
				w.Write(commentsFixture) //nolint:errcheck // test helper
			} else {
				w.Write(emptyComments) //nolint:errcheck // test helper
			}
		case strings.Contains(path, "/rest/api/3/issue/"):
			w.Write(issueFixture) //nolint:errcheck // test helper
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	config := validConfig(srv.URL)
	config["active_states"] = []any{"To Do", "In Progress"}
	a := mustAdapter(t, config)

	ctx := context.Background()

	// FetchCandidateIssues
	candidates, err := a.FetchCandidateIssues(ctx)
	if err != nil {
		t.Fatalf("FetchCandidateIssues: %v", err)
	}
	if len(candidates) != 2 {
		t.Fatalf("candidates len = %d, want 2", len(candidates))
	}
	for _, c := range candidates {
		if c.Labels == nil {
			t.Errorf("issue %s: Labels is nil", c.Identifier)
		}
		if c.BlockedBy == nil {
			t.Errorf("issue %s: BlockedBy is nil", c.Identifier)
		}
		if c.Comments != nil {
			t.Errorf("issue %s: Comments should be nil", c.Identifier)
		}
		if c.URL == "" {
			t.Errorf("issue %s: URL is empty", c.Identifier)
		}
	}
	if candidates[0].Labels[0] != "feature" {
		t.Errorf("label not lowercased: %v", candidates[0].Labels)
	}
	// BlockedBy includes only inward "Blocks" links.
	if len(candidates[0].BlockedBy) != 1 {
		t.Errorf("BlockedBy len = %d, want 1", len(candidates[0].BlockedBy))
	}

	// FetchIssueByID
	detail, err := a.FetchIssueByID(ctx, "PROJ-5")
	if err != nil {
		t.Fatalf("FetchIssueByID: %v", err)
	}
	if detail.Comments == nil || len(detail.Comments) != 2 {
		t.Errorf("detail.Comments len = %d, want 2", len(detail.Comments))
	}
	if detail.Description == "" {
		t.Error("detail.Description is empty, want flattened ADF text")
	}

	// FetchIssuesByStates
	terminal, err := a.FetchIssuesByStates(ctx, []string{"Done"})
	if err != nil {
		t.Fatalf("FetchIssuesByStates: %v", err)
	}
	if len(terminal) != 2 {
		t.Errorf("terminal len = %d, want 2", len(terminal))
	}

	// FetchIssueStatesByIDs: uses numeric IDs, results keyed by ID
	stateMap, err := a.FetchIssueStatesByIDs(ctx, []string{"10001", "10002"})
	if err != nil {
		t.Fatalf("FetchIssueStatesByIDs: %v", err)
	}
	if stateMap["10001"] != "To Do" {
		t.Errorf("stateMap[\"10001\"] = %q, want To Do", stateMap["10001"])
	}
	if stateMap["10002"] != "In Progress" {
		t.Errorf("stateMap[\"10002\"] = %q, want In Progress", stateMap["10002"])
	}

	// FetchIssueComments
	comments, err := a.FetchIssueComments(ctx, "PROJ-5")
	if err != nil {
		t.Fatalf("FetchIssueComments: %v", err)
	}
	if len(comments) != 2 {
		t.Fatalf("comments len = %d, want 2", len(comments))
	}
	if comments[0].Body != "Looks good, please proceed." {
		t.Errorf("comments[0].Body = %q", comments[0].Body)
	}
}

func TestTransitionIssue_Success(t *testing.T) {
	t.Parallel()

	var postBody []byte
	var postPath string
	var getPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			getPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			w.Write(loadFixture(t, "transitions.json")) //nolint:errcheck // test helper
		case "POST":
			postPath = r.URL.Path
			postBody, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	err := a.TransitionIssue(context.Background(), "PROJ-123", "Human Review")
	if err != nil {
		t.Fatalf("TransitionIssue() unexpected error: %v", err)
	}

	var req struct {
		Transition struct {
			ID string `json:"id"`
		} `json:"transition"`
	}
	if err := json.Unmarshal(postBody, &req); err != nil {
		t.Fatalf("unmarshal POST body: %v", err)
	}
	if req.Transition.ID != "31" {
		t.Errorf("POST transition.id = %q, want %q", req.Transition.ID, "31")
	}

	wantPath := "/rest/api/3/issue/PROJ-123/transitions"
	if getPath != wantPath {
		t.Errorf("GET path = %q, want %q", getPath, wantPath)
	}
	if postPath != wantPath {
		t.Errorf("POST path = %q, want %q", postPath, wantPath)
	}
}

func TestTransitionIssue_CaseInsensitive(t *testing.T) {
	t.Parallel()

	// Fixture has "Human Review" but we pass "human review"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			w.Write(loadFixture(t, "transitions.json")) //nolint:errcheck // test helper
		case "POST":
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	err := a.TransitionIssue(context.Background(), "PROJ-123", "human review")
	if err != nil {
		t.Fatalf("TransitionIssue() unexpected error: %v", err)
	}
}

func TestTransitionIssue_DuplicateTarget_FirstMatch(t *testing.T) {
	t.Parallel()

	var postBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			w.Write(loadFixture(t, "transitions_duplicate_target.json")) //nolint:errcheck // test helper
		case "POST":
			postBody, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	err := a.TransitionIssue(context.Background(), "PROJ-123", "Human Review")
	if err != nil {
		t.Fatalf("TransitionIssue() unexpected error: %v", err)
	}

	// Must use first match (id "31"), not second (id "51")
	var req struct {
		Transition struct {
			ID string `json:"id"`
		} `json:"transition"`
	}
	if err := json.Unmarshal(postBody, &req); err != nil {
		t.Fatalf("unmarshal POST body: %v", err)
	}
	if req.Transition.ID != "31" {
		t.Errorf("POST transition.id = %q, want %q (first match)", req.Transition.ID, "31")
	}
}

func TestTransitionIssue_ErrorCases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		handler  http.HandlerFunc
		wantKind domain.TrackerErrorKind
	}{
		{
			name: "target state not found",
			handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				w.Write(loadFixture(t, "transitions_no_match.json")) //nolint:errcheck // test helper
			}),
			wantKind: domain.ErrTrackerPayload,
		},
		{
			name: "empty transitions list",
			handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				w.Write(loadFixture(t, "transitions_empty.json")) //nolint:errcheck // test helper
			}),
			wantKind: domain.ErrTrackerPayload,
		},
		{
			name: "issue not found GET 404",
			handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNotFound)
			}),
			wantKind: domain.ErrTrackerNotFound,
		},
		{
			name: "auth error GET 401",
			handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
			}),
			wantKind: domain.ErrTrackerAuth,
		},
		{
			name: "transport error GET 500",
			handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			}),
			wantKind: domain.ErrTrackerTransport,
		},
		{
			name: "GET OK POST 400",
			handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case "GET":
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusOK)
					w.Write(loadFixture(t, "transitions.json")) //nolint:errcheck // test helper
				case "POST":
					w.WriteHeader(http.StatusBadRequest)
					w.Write([]byte("workflow error")) //nolint:errcheck // test helper
				}
			}),
			wantKind: domain.ErrTrackerPayload,
		},
		{
			name: "GET OK POST 500",
			handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case "GET":
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusOK)
					w.Write(loadFixture(t, "transitions.json")) //nolint:errcheck // test helper
				case "POST":
					w.WriteHeader(http.StatusInternalServerError)
				}
			}),
			wantKind: domain.ErrTrackerTransport,
		},
		{
			name: "malformed JSON from GET",
			handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				w.Write([]byte(`{invalid json`)) //nolint:errcheck // test helper
			}),
			wantKind: domain.ErrTrackerPayload,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(tt.handler)
			defer srv.Close()

			a := mustAdapter(t, validConfig(srv.URL))
			err := a.TransitionIssue(context.Background(), "PROJ-123", "Human Review")
			assertTrackerErrorKind(t, err, tt.wantKind)
		})
	}
}

func TestTransitionIssue_TargetStateNotFound_MessageContainsState(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write(loadFixture(t, "transitions_no_match.json")) //nolint:errcheck // test helper
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	err := a.TransitionIssue(context.Background(), "PROJ-123", "Human Review")
	if err == nil {
		t.Fatal("TransitionIssue() expected error, got nil")
	}

	var te *domain.TrackerError
	if !errors.As(err, &te) {
		t.Fatalf("error type = %T, want *domain.TrackerError", err)
	}
	if !strings.Contains(te.Message, "Human Review") {
		t.Errorf("TrackerError.Message = %q, should contain target state %q", te.Message, "Human Review")
	}
}

func TestTransitionIssue_ContextCancellation(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		// Block until the request context is canceled
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	a := mustAdapter(t, validConfig(srv.URL))

	errCh := make(chan error, 1)
	go func() {
		errCh <- a.TransitionIssue(ctx, "PROJ-123", "Human Review")
	}()

	<-started
	cancel()

	err := <-errCh
	if err == nil {
		t.Fatal("TransitionIssue() expected error, got nil")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("TransitionIssue() error = %v, want context.Canceled", err)
	}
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

func mustAdapterWithMetrics(t *testing.T, config map[string]any) (*JiraAdapter, *spyMetrics) {
	t.Helper()
	a := mustAdapter(t, config)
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

func requireNoFetchCommentsCall(t *testing.T, spy *spyMetrics) {
	t.Helper()
	spy.mu.Lock()
	defer spy.mu.Unlock()
	for _, c := range spy.calls {
		if c.operation == "fetch_comments" {
			t.Errorf("unexpected fetch_comments call: %v", c)
		}
	}
}

// Compile-time interface satisfaction for MetricsSetter.
var _ domain.MetricsSetter = (*JiraAdapter)(nil)

func TestJiraAdapterMetrics(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("FetchCandidateIssues/success", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Write(loadFixture(t, "search_single_page.json")) //nolint:errcheck // test helper
		}))
		defer srv.Close()

		a, spy := mustAdapterWithMetrics(t, validConfig(srv.URL))
		_, err := a.FetchCandidateIssues(ctx)
		if err != nil {
			t.Fatalf("FetchCandidateIssues: %v", err)
		}
		requireSingleCall(t, spy, "fetch_candidates", "success")
	})

	t.Run("FetchCandidateIssues/error", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		a, spy := mustAdapterWithMetrics(t, validConfig(srv.URL))
		_, err := a.FetchCandidateIssues(ctx)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		requireSingleCall(t, spy, "fetch_candidates", "error")
	})

	t.Run("FetchIssueByID/success", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/comment") {
				w.Write(loadFixture(t, "comments.json")) //nolint:errcheck // test helper
			} else {
				w.Write(loadFixture(t, "issue_detail.json")) //nolint:errcheck // test helper
			}
		}))
		defer srv.Close()

		a, spy := mustAdapterWithMetrics(t, validConfig(srv.URL))
		_, err := a.FetchIssueByID(ctx, "PROJ-5")
		if err != nil {
			t.Fatalf("FetchIssueByID: %v", err)
		}
		requireSingleCall(t, spy, "fetch_issue", "success")
		requireNoFetchCommentsCall(t, spy)
	})

	t.Run("FetchIssueByID/not_found", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		a, spy := mustAdapterWithMetrics(t, validConfig(srv.URL))
		_, err := a.FetchIssueByID(ctx, "PROJ-999")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		requireSingleCall(t, spy, "fetch_issue", "error")
	})

	t.Run("FetchIssueComments/success", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Write(loadFixture(t, "comments.json")) //nolint:errcheck // test helper
		}))
		defer srv.Close()

		a, spy := mustAdapterWithMetrics(t, validConfig(srv.URL))
		_, err := a.FetchIssueComments(ctx, "PROJ-5")
		if err != nil {
			t.Fatalf("FetchIssueComments: %v", err)
		}
		requireSingleCall(t, spy, "fetch_comments", "success")
	})

	t.Run("FetchIssueComments/not_found", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		a, spy := mustAdapterWithMetrics(t, validConfig(srv.URL))
		_, err := a.FetchIssueComments(ctx, "PROJ-999")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		requireSingleCall(t, spy, "fetch_comments", "error")
	})

	t.Run("FetchIssuesByStates/success", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Write(loadFixture(t, "search_single_page.json")) //nolint:errcheck // test helper
		}))
		defer srv.Close()

		a, spy := mustAdapterWithMetrics(t, validConfig(srv.URL))
		_, err := a.FetchIssuesByStates(ctx, []string{"Done"})
		if err != nil {
			t.Fatalf("FetchIssuesByStates: %v", err)
		}
		requireSingleCall(t, spy, "fetch_by_states", "success")
	})

	t.Run("FetchIssuesByStates/empty_input", func(t *testing.T) {
		t.Parallel()
		a, spy := mustAdapterWithMetrics(t, validConfig("https://unused.test"))
		_, err := a.FetchIssuesByStates(ctx, []string{})
		if err != nil {
			t.Fatalf("FetchIssuesByStates: %v", err)
		}
		requireNoCalls(t, spy)
	})

	t.Run("FetchIssueStatesByIDs/success", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Write(loadFixture(t, "search_single_page.json")) //nolint:errcheck // test helper
		}))
		defer srv.Close()

		a, spy := mustAdapterWithMetrics(t, validConfig(srv.URL))
		_, err := a.FetchIssueStatesByIDs(ctx, []string{"10001"})
		if err != nil {
			t.Fatalf("FetchIssueStatesByIDs: %v", err)
		}
		requireSingleCall(t, spy, "fetch_states_by_ids", "success")
	})

	t.Run("FetchIssueStatesByIDs/empty_input", func(t *testing.T) {
		t.Parallel()
		a, spy := mustAdapterWithMetrics(t, validConfig("https://unused.test"))
		_, err := a.FetchIssueStatesByIDs(ctx, []string{})
		if err != nil {
			t.Fatalf("FetchIssueStatesByIDs: %v", err)
		}
		requireNoCalls(t, spy)
	})

	t.Run("FetchIssueStatesByIdentifiers/success", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Write(loadFixture(t, "search_single_page.json")) //nolint:errcheck // test helper
		}))
		defer srv.Close()

		a, spy := mustAdapterWithMetrics(t, validConfig(srv.URL))
		_, err := a.FetchIssueStatesByIdentifiers(ctx, []string{"PROJ-1"})
		if err != nil {
			t.Fatalf("FetchIssueStatesByIdentifiers: %v", err)
		}
		requireSingleCall(t, spy, "fetch_states_by_identifiers", "success")
	})

	t.Run("FetchIssueStatesByIdentifiers/empty_input", func(t *testing.T) {
		t.Parallel()
		a, spy := mustAdapterWithMetrics(t, validConfig("https://unused.test"))
		_, err := a.FetchIssueStatesByIdentifiers(ctx, []string{})
		if err != nil {
			t.Fatalf("FetchIssueStatesByIdentifiers: %v", err)
		}
		requireNoCalls(t, spy)
	})

	t.Run("TransitionIssue/success", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case "GET":
				w.Write(loadFixture(t, "transitions.json")) //nolint:errcheck // test helper
			case "POST":
				w.WriteHeader(http.StatusNoContent)
			}
		}))
		defer srv.Close()

		a, spy := mustAdapterWithMetrics(t, validConfig(srv.URL))
		err := a.TransitionIssue(ctx, "PROJ-123", "Human Review")
		if err != nil {
			t.Fatalf("TransitionIssue: %v", err)
		}
		requireSingleCall(t, spy, "transition", "success")
	})

	t.Run("TransitionIssue/error", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		a, spy := mustAdapterWithMetrics(t, validConfig(srv.URL))
		err := a.TransitionIssue(ctx, "PROJ-123", "Human Review")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		requireSingleCall(t, spy, "transition", "error")
	})

	t.Run("CommentIssue/success", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeCommentCreated(w, "20001")
		}))
		defer srv.Close()

		a, spy := mustAdapterWithMetrics(t, validConfig(srv.URL))
		if _, err := a.CommentIssue(ctx, "PROJ-5", "test"); err != nil {
			t.Fatalf("CommentIssue: %v", err)
		}
		requireSingleCall(t, spy, "comment", "success")
	})

	t.Run("CommentIssue/error", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		a, spy := mustAdapterWithMetrics(t, validConfig(srv.URL))
		_, err := a.CommentIssue(ctx, "PROJ-5", "test")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		requireSingleCall(t, spy, "comment", "error")
	})

	t.Run("AddLabel/success", func(t *testing.T) {
		t.Parallel()
		a, _ := newLabelFake(t)
		spy := &spyMetrics{}
		a.SetMetrics(spy)

		if err := a.AddLabel(ctx, labelFakeKey, "urgent"); err != nil {
			t.Fatalf("AddLabel: %v", err)
		}
		requireSingleCall(t, spy, "add_label", "success")
	})

	t.Run("AddLabel/error", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		a, spy := mustAdapterWithMetrics(t, validConfig(srv.URL))
		err := a.AddLabel(ctx, "PROJ-123", "urgent")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		requireSingleCall(t, spy, "add_label", "error")
	})

	t.Run("nil_metrics", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/comment"):
				w.Write(loadFixture(t, "comments.json")) //nolint:errcheck // test helper
			case strings.HasSuffix(r.URL.Path, "/transitions"):
				if r.Method == "POST" {
					w.WriteHeader(http.StatusNoContent)
				} else {
					w.Write(loadFixture(t, "transitions.json")) //nolint:errcheck // test helper
				}
			case strings.Contains(r.URL.Path, "/rest/api/3/issue/"):
				w.Write(loadFixture(t, "issue_detail.json")) //nolint:errcheck // test helper
			default:
				w.Write(loadFixture(t, "search_single_page.json")) //nolint:errcheck // test helper
			}
		}))
		defer srv.Close()

		// Adapter without SetMetrics; all methods must not panic.
		a := mustAdapter(t, validConfig(srv.URL))
		a.FetchCandidateIssues(ctx)                              //nolint:errcheck // verifying no panic
		a.FetchIssueByID(ctx, "PROJ-5")                          //nolint:errcheck // verifying no panic
		a.FetchIssuesByStates(ctx, []string{"Done"})             //nolint:errcheck // verifying no panic
		a.FetchIssueStatesByIDs(ctx, []string{"10001"})          //nolint:errcheck // verifying no panic
		a.FetchIssueStatesByIdentifiers(ctx, []string{"PROJ-1"}) //nolint:errcheck // verifying no panic
		a.FetchIssueComments(ctx, "PROJ-5")                      //nolint:errcheck // verifying no panic
		a.TransitionIssue(ctx, "PROJ-123", "Human Review")       //nolint:errcheck // verifying no panic
		a.CommentIssue(ctx, "PROJ-5", "test")                    //nolint:errcheck // verifying no panic
		a.AddLabel(ctx, "PROJ-123", "urgent")                    //nolint:errcheck // verifying no panic
	})
}

func TestCommentIssue_Success(t *testing.T) {
	t.Parallel()

	var (
		receivedMethod string
		receivedPath   string
		receivedBody   []byte
		requests       atomic.Int32
	)
	list := loadFixture(t, "comments.json")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method == http.MethodGet {
			w.Write(list) //nolint:errcheck // test helper
			return
		}
		receivedMethod = r.Method
		receivedPath = r.URL.Path
		receivedBody, _ = io.ReadAll(r.Body)
		writeCommentCreated(w, "20002")
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	id, err := a.CommentIssue(context.Background(), "PROJ-123", "Hello\nWorld")
	if err != nil {
		t.Fatalf("CommentIssue() unexpected error: %v", err)
	}
	if n := requests.Load(); n != 1 {
		t.Errorf("requests during CommentIssue() = %d, want 1", n)
	}
	comments, err := a.FetchIssueComments(context.Background(), "PROJ-123")
	if err != nil {
		t.Fatalf("FetchIssueComments: %v", err)
	}
	adaptertest.AssertPostedCommentListed(t, id, comments)

	wantPath := "/rest/api/3/issue/PROJ-123/comment"
	if receivedMethod != "POST" {
		t.Errorf("method = %q, want POST", receivedMethod)
	}
	if receivedPath != wantPath {
		t.Errorf("path = %q, want %q", receivedPath, wantPath)
	}

	// Verify ADF body: version, type, and one paragraph per line.
	var body struct {
		Body struct {
			Version int    `json:"version"`
			Type    string `json:"type"`
			Content []any  `json:"content"`
		} `json:"body"`
	}
	if err := json.Unmarshal(receivedBody, &body); err != nil {
		t.Fatalf("unmarshal request body: %v", err)
	}
	if body.Body.Version != 1 {
		t.Errorf("body.version = %d, want 1", body.Body.Version)
	}
	if body.Body.Type != "doc" {
		t.Errorf("body.type = %q, want doc", body.Body.Type)
	}
	if len(body.Body.Content) != 2 {
		t.Errorf("body.content paragraphs = %d, want 2 (one per line)", len(body.Body.Content))
	}
}

func writeCommentCreated(w http.ResponseWriter, id string) {
	w.WriteHeader(http.StatusCreated)
	fmt.Fprintf(w, `{"id":%q}`, id) //nolint:errcheck // test helper
}

func TestCommentIssue_IDURLEscaped(t *testing.T) {
	t.Parallel()

	var receivedPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedPath = r.URL.EscapedPath()
		writeCommentCreated(w, "20001")
	}))
	defer srv.Close()

	a := mustAdapter(t, validConfig(srv.URL))
	if _, err := a.CommentIssue(context.Background(), "PROJ 123", "text"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := "/rest/api/3/issue/PROJ%20123/comment"
	if receivedPath != want {
		t.Errorf("path = %q, want %q", receivedPath, want)
	}
}

func TestCommentIssue_ErrorCases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		status   int
		body     string
		wantKind domain.TrackerErrorKind
	}{
		{"not_found", http.StatusNotFound, "", domain.ErrTrackerNotFound},
		{"unauthorized", http.StatusUnauthorized, "", domain.ErrTrackerAuth},
		{"server_error", http.StatusInternalServerError, "", domain.ErrTrackerTransport},
		{"created_with_empty_id", http.StatusCreated, `{"id":""}`, domain.ErrTrackerPayload},
		{"created_with_empty_body", http.StatusCreated, "", domain.ErrTrackerPayload},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				w.Write([]byte(tt.body)) //nolint:errcheck // test helper
			}))
			defer srv.Close()

			a := mustAdapter(t, validConfig(srv.URL))
			id, err := a.CommentIssue(context.Background(), "PROJ-123", "text")

			assertTrackerErrorKind(t, err, tt.wantKind)
			if id != "" {
				t.Errorf("CommentIssue() id = %q on error, want empty", id)
			}
		})
	}
}

type labelFake struct {
	mu       sync.Mutex
	labels   []string
	putBody  []string
	getQuery []string
}

const labelFakeKey = "PROJ-1"

func newLabelFake(t *testing.T, labels ...string) (*JiraAdapter, *labelFake) {
	t.Helper()

	fake := &labelFake{labels: labels}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		switch {
		case r.URL.Path == "/rest/api/3/issue/"+labelFakeKey && r.Method == http.MethodGet:
			fake.getQuery = append(fake.getQuery, r.URL.Query().Get("fields"))
			body, _ := json.Marshal(map[string]any{"id": "10001", "key": labelFakeKey, "fields": map[string]any{"labels": fake.labels}})
			w.Write(body) //nolint:errcheck // test helper
		case r.URL.Path == "/rest/api/3/issue/"+labelFakeKey && r.Method == http.MethodPut:
			raw, _ := io.ReadAll(r.Body)
			fake.putBody = append(fake.putBody, string(raw))
			fake.apply(raw)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	return mustAdapter(t, validConfig(srv.URL)), fake
}

func (f *labelFake) apply(body []byte) {
	var edits struct {
		Update struct {
			Labels []map[string]string `json:"labels"`
		} `json:"update"`
	}
	if err := json.Unmarshal(body, &edits); err != nil {
		return
	}
	for _, edit := range edits.Update.Labels {
		if name, ok := edit["add"]; ok && !slices.Contains(f.labels, name) {
			f.labels = append(f.labels, name)
		}
		if name, ok := edit["remove"]; ok {
			f.labels = slices.DeleteFunc(f.labels, func(l string) bool { return l == name })
		}
	}
}

func TestLabelWrites_SendDeltaEdits(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		seed       []string
		write      func(*JiraAdapter) error
		wantPut    string
		wantLabels []string
	}{
		{
			name:       "add",
			seed:       []string{"bug"},
			write:      func(a *JiraAdapter) error { return a.AddLabel(context.Background(), labelFakeKey, "urgent") },
			wantPut:    `{"update":{"labels":[{"add":"urgent"}]}}`,
			wantLabels: []string{"bug", "urgent"},
		},
		{
			name:       "remove",
			seed:       []string{"bug", "urgent"},
			write:      func(a *JiraAdapter) error { return a.RemoveLabel(context.Background(), labelFakeKey, "urgent") },
			wantPut:    `{"update":{"labels":[{"remove":"urgent"}]}}`,
			wantLabels: []string{"bug"},
		},
		{
			name:       "remove both spellings in one request",
			seed:       []string{"Stage-Plan", "bug", "stage-plan"},
			write:      func(a *JiraAdapter) error { return a.RemoveLabel(context.Background(), labelFakeKey, "stage-plan") },
			wantPut:    `{"update":{"labels":[{"remove":"Stage-Plan"},{"remove":"stage-plan"}]}}`,
			wantLabels: []string{"bug"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			a, fake := newLabelFake(t, tt.seed...)

			if err := tt.write(a); err != nil {
				t.Fatalf("%s: %v", tt.name, err)
			}

			fake.mu.Lock()
			defer fake.mu.Unlock()
			if want := []string{tt.wantPut}; !slices.Equal(fake.putBody, want) {
				t.Errorf("PUT bodies = %v, want %v", fake.putBody, want)
			}
			if !slices.Equal(fake.labels, tt.wantLabels) {
				t.Errorf("labels = %v, want %v", fake.labels, tt.wantLabels)
			}
			if len(fake.getQuery) == 0 || fake.getQuery[0] != "labels" {
				t.Errorf("confirming read fields = %v, want [labels]", fake.getQuery)
			}
		})
	}
}

func TestNewJiraAdapter_UserAgentFromConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		version string // empty means key is omitted
		wantUA  string
	}{
		{"explicit version", "v1.2.3", "sortie/v1.2.3"},
		{"missing version defaults to dev", "", "sortie/dev"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var gotUA string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotUA = r.Header.Get("User-Agent")
				w.Header().Set("Content-Type", "application/json")
				w.Write([]byte(`{"issues":[]}`)) //nolint:errcheck // test helper
			}))
			defer srv.Close()

			cfg := validConfig(srv.URL)
			if tt.version != "" {
				cfg["user_agent"] = "sortie/" + tt.version
			}

			a := mustAdapter(t, cfg)
			_, err := a.FetchCandidateIssues(context.Background())
			if err != nil {
				t.Fatalf("FetchCandidateIssues: %v", err)
			}
			if gotUA != tt.wantUA {
				t.Errorf("User-Agent = %q, want %q", gotUA, tt.wantUA)
			}
		})
	}
}

func TestFetchCandidateIssueByIDEquivalence(t *testing.T) {
	t.Parallel()

	issue1JSON := `{"id":"10001","key":"PROJ-1","fields":{"summary":"Auth feature","status":{"name":"To Do"},"priority":{"id":"2"},"labels":[],"assignee":null,"issuetype":{"name":"Story"},"parent":null,"issuelinks":[],"description":null,"created":"2025-01-01T00:00:00.000+0000","updated":"2025-01-01T00:00:00.000+0000"}}`
	issue2JSON := `{"id":"10002","key":"PROJ-2","fields":{"summary":"Fix bug","status":{"name":"In Progress"},"priority":{"id":"1"},"labels":[],"assignee":null,"issuetype":{"name":"Bug"},"parent":null,"issuelinks":[],"description":null,"created":"2025-01-02T00:00:00.000+0000","updated":"2025-01-02T00:00:00.000+0000"}}`
	searchResp := `{"issues":[` + issue1JSON + `,` + issue2JSON + `]}`
	emptyComments := `{"comments":[],"total":0,"maxResults":50}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/comment"):
			w.Write([]byte(emptyComments)) //nolint:errcheck // test helper
		case strings.HasSuffix(r.URL.Path, "/search/jql"):
			w.Write([]byte(searchResp)) //nolint:errcheck // test helper
		case strings.HasSuffix(r.URL.Path, "/issue/10001"):
			w.Write([]byte(issue1JSON)) //nolint:errcheck // test helper
		case strings.HasSuffix(r.URL.Path, "/issue/10002"):
			w.Write([]byte(issue2JSON)) //nolint:errcheck // test helper
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Configure the adapter with active states matching the test issue states.
	cfg := validConfig(srv.URL)
	cfg["active_states"] = []any{"To Do", "In Progress"}
	a := mustAdapter(t, cfg)
	ctx := context.Background()

	candidates, err := a.FetchCandidateIssues(ctx)
	if err != nil {
		t.Fatalf("FetchCandidateIssues: %v", err)
	}
	if len(candidates) != 2 {
		t.Fatalf("FetchCandidateIssues: got %d issues, want 2", len(candidates))
	}

	activeSet := make(map[string]bool)
	for _, s := range a.TrackerStates().Active {
		activeSet[strings.ToLower(s)] = true
	}

	// Equivalence: every candidate is also returned by FetchIssueByID with consistent state.
	for _, candidate := range candidates {
		issue, fetchErr := a.FetchIssueByID(ctx, candidate.ID)
		if fetchErr != nil {
			t.Errorf("issue %s: FetchIssueByID failed: %v", candidate.ID, fetchErr)
			continue
		}
		if issue.ID != candidate.ID {
			t.Errorf("issue %s: FetchIssueByID.ID = %q, want %q", candidate.ID, issue.ID, candidate.ID)
		}
		if issue.Identifier != candidate.Identifier {
			t.Errorf("issue %s: FetchIssueByID.Identifier = %q, want %q", candidate.ID, issue.Identifier, candidate.Identifier)
		}
		if issue.State != candidate.State {
			t.Errorf("issue %s: FetchIssueByID.State = %q, want %q (search vs detail differ)", candidate.ID, issue.State, candidate.State)
		}
		// Local active-state check must accept every candidate.
		if !activeSet[strings.ToLower(issue.State)] {
			t.Errorf("issue %s (state=%q): FetchCandidateIssues returned it but local active check rejects it", candidate.ID, issue.State)
		}
	}

	// Negative: a 404 response from the server returns ErrTrackerNotFound.
	_, err = a.FetchIssueByID(ctx, "99999")
	assertTrackerErrorKind(t, err, domain.ErrTrackerNotFound)
}

func TestJiraAdapter_ProjectURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		endpoint string
	}{
		{name: "plain endpoint", endpoint: "https://test.atlassian.net/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			adapter, err := NewJiraAdapter(validConfig(tt.endpoint))
			if err != nil {
				t.Fatalf("NewJiraAdapter() error = %v", err)
			}
			linker, ok := adapter.(domain.ProjectLinker)
			if !ok {
				t.Fatal("JiraAdapter does not implement domain.ProjectLinker")
			}
			if got, want := linker.ProjectURL(), "https://test.atlassian.net/browse/PROJ"; got != want {
				t.Errorf("ProjectURL() = %q, want %q", got, want)
			}
		})
	}
}
