package gitlab

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"testing"

	"github.com/sortie-ai/sortie/internal/domain"
)

func TestParseIssueTypes(t *testing.T) {
	t.Parallel()

	t.Run("unset serves issue only", func(t *testing.T) {
		t.Parallel()

		for _, raw := range [][]string{nil, {}} {
			types, err := parseIssueTypes(raw)
			if err != nil {
				t.Fatalf("parseIssueTypes(%v): %v", raw, err)
			}
			if got := types.single(); got != "issue" {
				t.Errorf("parseIssueTypes(%v).single() = %q, want %q", raw, got, "issue")
			}
		}
	})

	t.Run("names are trimmed and lowercased", func(t *testing.T) {
		t.Parallel()

		types, err := parseIssueTypes([]string{" Issue ", "TASK", "task"})
		if err != nil {
			t.Fatalf("parseIssueTypes: %v", err)
		}
		if len(types) != 2 || !types.serves("issue") || !types.serves("task") {
			t.Errorf("parseIssueTypes = %v, want issue and task", types)
		}
		if types.serves("incident") {
			t.Error(`serves("incident") = true, want false`)
		}
		if got := types.single(); got != "" {
			t.Errorf("single() = %q, want empty for two types", got)
		}
	})

	t.Run("an empty issue_type is always served", func(t *testing.T) {
		t.Parallel()

		types, _ := parseIssueTypes([]string{"task"})
		if !types.serves("") {
			t.Error(`serves("") = false, want true`)
		}
	})

	t.Run("an unknown type is rejected", func(t *testing.T) {
		t.Parallel()

		_, err := parseIssueTypes([]string{"issue", "epic"})
		assertTrackerErrorKind(t, err, domain.ErrTrackerPayload)
	})
}

func TestIssueTypesConfig(t *testing.T) {
	t.Parallel()

	candidates := `[{"iid": 1, "state": "opened", "issue_type": "issue", "labels": ["backlog"]},` +
		`{"iid": 2, "state": "opened", "issue_type": "task", "labels": ["backlog"]},` +
		`{"iid": 3, "state": "opened", "issue_type": "incident", "labels": ["backlog"]}]`

	t.Run("several types drop the issue_type parameter and filter client-side", func(t *testing.T) {
		t.Parallel()

		s := newPreflightServer(t)
		var gotQuery url.Values
		s.handle("/api/v4/projects/"+testEscapedProject+"/issues", func(w http.ResponseWriter, r *http.Request) {
			gotQuery = r.URL.Query()
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(candidates)) //nolint:errcheck // test helper
		})
		a := mustAdapterWithConfig(t, s, map[string]any{"issue_types": []string{"issue", "task"}})

		issues, err := a.FetchCandidateIssues(context.Background())
		if err != nil {
			t.Fatalf("FetchCandidateIssues: %v", err)
		}

		assertQueryParams(t, "candidate", gotQuery, map[string]string{
			"state": "opened", "scope": "all", "per_page": "100",
			"order_by": "created_at", "sort": "asc",
		})
		if got := identifiersOf(issues); !slices.Equal(got, []string{"1", "2"}) {
			t.Errorf("identifiers = %v, want [1 2]", got)
		}
	})

	t.Run("a single type is sent as the issue_type parameter", func(t *testing.T) {
		t.Parallel()

		s := newPreflightServer(t)
		var gotQuery url.Values
		s.handle("/api/v4/projects/"+testEscapedProject+"/issues", func(w http.ResponseWriter, r *http.Request) {
			gotQuery = r.URL.Query()
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(candidates)) //nolint:errcheck // test helper
		})
		a := mustAdapterWithConfig(t, s, map[string]any{"issue_types": []string{"task"}})

		issues, err := a.FetchCandidateIssues(context.Background())
		if err != nil {
			t.Fatalf("FetchCandidateIssues: %v", err)
		}

		if got := gotQuery.Get("issue_type"); got != "task" {
			t.Errorf("issue_type = %q, want %q", got, "task")
		}
		if got := identifiersOf(issues); !slices.Equal(got, []string{"2"}) {
			t.Errorf("identifiers = %v, want [2]", got)
		}
	})

	t.Run("a served task is found by iid", func(t *testing.T) {
		t.Parallel()

		s := newPreflightServer(t)
		s.handle("/api/v4/projects/"+testEscapedProject+"/issues/100", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"iid":100,"state":"opened","issue_type":"task","labels":["backlog"]}`)) //nolint:errcheck // test helper
		})
		s.handle("/api/v4/projects/"+testEscapedProject+"/issues/100/notes", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte("[]")) //nolint:errcheck // test helper
		})
		a := mustAdapterWithConfig(t, s, map[string]any{"issue_types": []string{"issue", "task"}})

		issue, err := a.FetchIssueByID(context.Background(), "100")
		if err != nil {
			t.Fatalf("FetchIssueByID: %v", err)
		}
		if issue.IssueType != "task" {
			t.Errorf("IssueType = %q, want %q", issue.IssueType, "task")
		}
	})

	t.Run("a served task keeps its state in the batch lookup", func(t *testing.T) {
		t.Parallel()

		s := newPreflightServer(t)
		s.handle("/api/v4/projects/"+testEscapedProject+"/issues", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(candidates)) //nolint:errcheck // test helper
		})
		a := mustAdapterWithConfig(t, s, map[string]any{"issue_types": []string{"issue", "task"}})

		states, err := a.FetchIssueStatesByIDs(context.Background(), []string{"1", "2", "3"})
		if err != nil {
			t.Fatalf("FetchIssueStatesByIDs: %v", err)
		}
		if _, ok := states["2"]; !ok {
			t.Error(`states["2"] absent, want present (task is served)`)
		}
		if _, ok := states["3"]; ok {
			t.Error(`states["3"] present, want absent (incident is not served)`)
		}
	})

	t.Run("an unserved type stays rejected before any label write", func(t *testing.T) {
		t.Parallel()

		s := newPreflightServer(t)
		s.handle("/api/v4/projects/"+testEscapedProject+"/issues/100", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"iid":100,"state":"opened","issue_type":"incident","labels":["review"]}`)) //nolint:errcheck // test helper
		})
		a := mustAdapterWithConfig(t, s, map[string]any{"issue_types": []string{"issue", "task"}}) // no PUT route registered

		err := a.TransitionIssue(context.Background(), "100", "done")
		assertTrackerErrorKind(t, err, domain.ErrTrackerNotFound)
	})
}
