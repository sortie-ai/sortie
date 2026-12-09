package gitea

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sortie-ai/sortie/internal/domain"
)

// TestGiteaFetchCIStatusForRepo_ReadsNamedRepository makes sure the combined
// status is read from the repository named in the call, and not only from the
// project the provider was configured with.
func TestGiteaFetchCIStatusForRepo_ReadsNamedRepository(t *testing.T) {
	t.Parallel()

	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"state":"success","statuses":[{"status":"success","context":"ci"}]}`))
	}))
	defer srv.Close()

	provider := mustCIProvider(t, srv.URL, 0)
	result, err := provider.FetchCIStatusForRepo(context.Background(), "org", "other", "abc123")
	if err != nil {
		t.Fatalf("FetchCIStatusForRepo: unexpected error: %v", err)
	}
	if result.Status != domain.CIStatusPassing {
		t.Errorf("Status = %q, want %q", result.Status, domain.CIStatusPassing)
	}
	if _, err := provider.FetchCIStatus(context.Background(), "def456"); err != nil {
		t.Fatalf("FetchCIStatus: unexpected error: %v", err)
	}

	want := []string{"/api/v1/repos/org/other/commits/abc123/status", "/api/v1/repos/acme/widgets/commits/def456/status"}
	if len(paths) != len(want) {
		t.Fatalf("request paths = %v, want %v", paths, want)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Errorf("request path %d = %q, want %q", i, paths[i], want[i])
		}
	}
}
