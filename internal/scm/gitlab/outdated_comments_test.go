package gitlab

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/adaptertest"
	"github.com/sortie-ai/sortie/internal/domain"
)

func versionsRoutingHandler(t *testing.T, versionsStatus int, versionsBody []byte) http.HandlerFunc {
	t.Helper()
	discussions := loadFixture(t, "mr_discussions.json")
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/merge_requests/6/discussions"):
			_, _ = w.Write(discussions)
		case strings.HasSuffix(r.URL.Path, "/merge_requests/6/versions"):
			w.WriteHeader(versionsStatus)
			_, _ = w.Write(versionsBody)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

func TestFetchOutdatedCommentFacts(t *testing.T) {
	t.Parallel()

	t.Run("each note is dated by the version that replaced all three of its refs", func(t *testing.T) {
		t.Parallel()

		srv := httptest.NewServer(versionsRoutingHandler(t, http.StatusOK, loadFixture(t, "mr_versions.json")))
		defer srv.Close()
		ids := []string{"9301", "9302", "9303", "9304", "9999"}

		got, err := mustSCMAdapter(t, srv.URL).FetchOutdatedCommentFacts(context.Background(), testPRNumber, scmOwner, scmRepo, ids)

		if err != nil {
			t.Fatalf("FetchOutdatedCommentFacts(%q) unexpected error: %v", ids, err)
		}
		pushed := time.Date(2026, 8, 10, 9, 0, 0, 0, time.UTC)
		retargeted := time.Date(2026, 8, 10, 11, 0, 0, 0, time.UTC)
		want := map[string]domain.OutdatedCommentFacts{
			"9301": {CodeChangedAt: pushed},
			"9302": {Reply: true, CodeChangedAt: pushed},
			"9303": {CodeChangedAt: retargeted},
			"9304": {},
		}
		if !maps.Equal(got, want) {
			t.Errorf("FetchOutdatedCommentFacts(%q) = %v, want %v", ids, got, want)
		}
	})

	t.Run("a failed versions read is an SCM error", func(t *testing.T) {
		t.Parallel()

		srv := httptest.NewServer(versionsRoutingHandler(t, http.StatusInternalServerError, loadFixture(t, "error_500.json")))
		defer srv.Close()

		_, err := mustSCMAdapter(t, srv.URL).FetchOutdatedCommentFacts(context.Background(), testPRNumber, scmOwner, scmRepo, []string{"9301"})

		adaptertest.AssertSCMErrorKind(t, err, domain.ErrSCMTransport)
	})
}
