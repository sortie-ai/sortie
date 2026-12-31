package github

import (
	"context"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/domain"
)

func TestFetchOutdatedCommentFacts(t *testing.T) {
	t.Parallel()

	const (
		comments   = `[{"id":100,"commit_id":"aaa111"},{"id":101,"commit_id":"aaa111","in_reply_to_id":100}]`
		forkHead   = `{"head":{"ref":"feature/x","repo":{"full_name":"fork-owner/fork-repo"}}}`
		goneHead   = `{"head":{"ref":"feature/x","repo":null}}`
		branchLog  = `[{"before":"aaa111","timestamp":"2026-04-02T09:00:00Z"}]`
		logRequest = "/repos/fork-owner/fork-repo/activity?ref=refs/heads/feature/x"
	)
	changedAt := time.Date(2026, 4, 2, 9, 0, 0, 0, time.UTC)

	tests := []struct {
		name           string
		pr             string
		logStatus      int
		wantLogRequest string
		wantChangedAt  time.Time
		wantErrKind    domain.SCMErrorKind
	}{
		{name: "dated from the head repository log", pr: forkHead, logStatus: http.StatusOK, wantLogRequest: logRequest, wantChangedAt: changedAt},
		{name: "log not found", pr: forkHead, logStatus: http.StatusNotFound, wantLogRequest: logRequest},
		{name: "no permission on the log", pr: forkHead, logStatus: http.StatusForbidden, wantLogRequest: logRequest},
		{name: "log fails", pr: forkHead, logStatus: http.StatusInternalServerError, wantLogRequest: logRequest, wantErrKind: domain.ErrSCMTransport},
		{name: "fork deleted", pr: goneHead, logStatus: http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var gotLogRequest atomic.Value
			mux := http.NewServeMux()
			mux.HandleFunc("/repos/owner/repo/pulls/1/comments", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, comments)
			})
			mux.HandleFunc("/repos/owner/repo/pulls/1", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, tt.pr)
			})
			mux.HandleFunc("/repos/{owner}/{repo}/activity", func(w http.ResponseWriter, r *http.Request) {
				gotLogRequest.Store(r.URL.Path + "?ref=" + r.URL.Query().Get("ref"))
				w.WriteHeader(tt.logStatus)
				_, _ = io.WriteString(w, branchLog)
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()

			got, err := newTestSCMAdapter(t, srv.URL).FetchOutdatedCommentFacts(context.Background(), 1, "owner", "repo", []string{"100", "101", "999"})

			if request, _ := gotLogRequest.Load().(string); request != tt.wantLogRequest {
				t.Errorf("activity request = %q, want %q", request, tt.wantLogRequest)
			}
			if tt.wantErrKind != "" {
				assertSCMErrorKind(t, err, tt.wantErrKind)
				return
			}
			if err != nil {
				t.Fatalf("FetchOutdatedCommentFacts: %v", err)
			}
			want := map[string]domain.OutdatedCommentFacts{
				"100": {CodeChangedAt: tt.wantChangedAt},
				"101": {Reply: true, CodeChangedAt: tt.wantChangedAt},
			}
			if !maps.Equal(got, want) {
				t.Errorf("FetchOutdatedCommentFacts = %v, want %v", got, want)
			}
		})
	}
}
