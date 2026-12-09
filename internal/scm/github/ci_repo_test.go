package github

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestFetchCIStatusForRepo_ReadsNamedRepository makes sure the check runs are
// read from the repository named in the call, and not only from the project
// the provider was configured with.
func TestFetchCIStatusForRepo_ReadsNamedRepository(t *testing.T) {
	t.Parallel()

	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"total_count":1,"check_runs":[{"name":"ci","status":"completed","conclusion":"success"}]}`))
	}))
	defer srv.Close()

	provider := newTestCIProvider(t, srv.URL, 0)
	if _, err := provider.FetchCIStatusForRepo(context.Background(), "org", "other", "abc123"); err != nil {
		t.Fatalf("FetchCIStatusForRepo: unexpected error: %v", err)
	}
	if _, err := provider.FetchCIStatus(context.Background(), "def456"); err != nil {
		t.Fatalf("FetchCIStatus: unexpected error: %v", err)
	}

	want := []string{"/repos/org/other/commits/abc123/check-runs", "/repos/owner/repo/commits/def456/check-runs"}
	if len(paths) != len(want) {
		t.Fatalf("request paths = %v, want %v", paths, want)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Errorf("request path %d = %q, want %q", i, paths[i], want[i])
		}
	}
}
