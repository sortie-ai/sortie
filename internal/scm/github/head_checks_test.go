package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/scm/scmcore"
)

const headSHA = "4f2c9a1"

type headFake struct {
	workflowRuns []string
	checkRuns    []string
	jobs         map[string][]string
	statuses     []string
	required     string
	rollup       string

	checkRunsRefused bool
	actionsRefused   bool
}

func (f headFake) handler() http.Handler {
	const repo = "GET /repos/owner/repo/"
	reply := func(pattern string, refused bool, body string) (string, http.HandlerFunc) {
		return repo + pattern, func(w http.ResponseWriter, _ *http.Request) {
			if refused {
				http.Error(w, `{"message":"Resource not accessible by personal access token"}`, http.StatusForbidden)
				return
			}
			writeBody(w, []byte(body))
		}
	}
	list := func(items []string) string { return "[" + strings.Join(items, ",") + "]" }

	mux := http.NewServeMux()
	mux.HandleFunc(reply("actions/runs", f.actionsRefused, `{"workflow_runs":`+list(f.workflowRuns)+`}`))
	mux.HandleFunc(reply("commits/"+headSHA+"/check-runs", f.checkRunsRefused, `{"check_runs":`+list(f.checkRuns)+`}`))
	mux.HandleFunc(reply("commits/"+headSHA+"/status", false, `{"statuses":`+list(f.statuses)+`}`))
	mux.HandleFunc(reply("rules/branches/main", false,
		`[{"type":"required_status_checks","parameters":{"required_status_checks":[`+f.required+`]}}]`))
	mux.HandleFunc(reply("branches/main", false, `{"protection":{}}`))
	mux.HandleFunc(repo+"actions/runs/{run}/jobs", func(w http.ResponseWriter, r *http.Request) {
		jobs, ok := f.jobs[r.PathValue("run")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		writeBody(w, []byte(`{"jobs":`+list(jobs)+`}`))
	})
	mux.HandleFunc("POST /graphql", func(w http.ResponseWriter, r *http.Request) {
		var request graphqlRequestBody
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Variables["oid"] != headSHA {
			http.NotFound(w, r)
			return
		}
		writeBody(w, []byte(f.rollup))
	})
	return mux
}

func conclusionJSON(conclusion string) (status, value string) {
	if conclusion == "" {
		return "in_progress", "null"
	}
	return "completed", `"` + conclusion + `"`
}

func workflowRunJSON(id int, name, conclusion string) string {
	status, value := conclusionJSON(conclusion)
	return fmt.Sprintf(`{"id":%d,"workflow_id":%d,"check_suite_id":%d,"event":"pull_request","name":%q,"status":%q,"conclusion":%s}`,
		id, id, id, name, status, value)
}

func checkRunJSON(id, suite int, name, conclusion string) string {
	status, value := conclusionJSON(conclusion)
	return fmt.Sprintf(`{"id":%d,"name":%q,"status":%q,"conclusion":%s,"app":{"slug":"github-actions"},"check_suite":{"id":%d}}`,
		id, name, status, value, suite)
}

func commitStatusJSON(name, state string) string {
	return fmt.Sprintf(`{"context":%q,"state":%q}`, name, state)
}

func rollupJSON(state string) string {
	return `{"data":{"repository":{"object":{"statusCheckRollup":{"state":"` + state + `"}}}}}`
}

const refusedRollupJSON = `{"data":{"repository":{"object":{"statusCheckRollup":null}}},` +
	`"errors":[{"type":"FORBIDDEN","message":"Resource not accessible by personal access token",` +
	`"path":["repository","object","statusCheckRollup"]}]}`

func fineGrainedFake(rollup, required string, jobs []string, statuses ...string) headFake {
	return headFake{
		checkRunsRefused: true,
		workflowRuns:     []string{workflowRunJSON(1, "CI", "success")},
		jobs:             map[string][]string{"1": jobs},
		statuses:         statuses,
		required:         required,
		rollup:           rollup,
	}
}

func TestFetchPullRequestChecks(t *testing.T) {
	t.Parallel()

	const requireTest, requireExternal = `{"context":"test"}`, `{"context":"external"}`
	green := []string{checkRunJSON(101, 1, "test", "success")}
	red := []string{checkRunJSON(101, 1, "test", "failure")}
	flaky := append(slices.Clone(green), checkRunJSON(102, 1, "flaky", "failure"))

	tests := []struct {
		name           string
		fake           headFake
		ignore         []string
		wantOutcome    scmcore.ChecksOutcome
		wantPassed     bool
		wantFailed     []string
		wantUnfinished []string
		wantPermission string
	}{
		{
			name:        "fine-grained: successful aggregate and finished runs pass",
			fake:        fineGrainedFake(rollupJSON("SUCCESS"), requireTest, green),
			wantOutcome: scmcore.ChecksOutcomePassed,
			wantPassed:  true,
		},
		{
			name:        "fine-grained: failed job is named",
			fake:        fineGrainedFake(rollupJSON("FAILURE"), "", red),
			wantOutcome: scmcore.ChecksOutcomeFailed,
			wantFailed:  []string{"test"},
		},
		{
			name:        "fine-grained: failed commit status is named",
			fake:        fineGrainedFake(rollupJSON("FAILURE"), "", green, commitStatusJSON("ci/legacy", "failure")),
			wantOutcome: scmcore.ChecksOutcomeFailed,
			wantFailed:  []string{"ci/legacy"},
		},
		{
			name:        "fine-grained: hidden failure with every required check green",
			fake:        fineGrainedFake(rollupJSON("FAILURE"), requireTest, green),
			wantOutcome: scmcore.ChecksOutcomeOtherAppFailed,
			wantPassed:  true,
		},
		{
			name:        "fine-grained: hidden failure with a required check unseen",
			fake:        fineGrainedFake(rollupJSON("FAILURE"), requireExternal, green),
			wantOutcome: scmcore.ChecksOutcomeOtherAppFailed,
		},
		{
			name:        "fine-grained: hidden failure with nothing required",
			fake:        fineGrainedFake(rollupJSON("FAILURE"), "", green),
			wantOutcome: scmcore.ChecksOutcomeOtherAppFailed,
		},
		{
			name:        "fine-grained: refused aggregate",
			fake:        fineGrainedFake(refusedRollupJSON, "", green),
			wantOutcome: scmcore.ChecksOutcomeOtherAppsUnreadable,
		},
		{
			name:        "fine-grained: ignored failed job does not fail the head",
			fake:        fineGrainedFake(rollupJSON("FAILURE"), requireTest, flaky),
			ignore:      []string{"flaky"},
			wantOutcome: scmcore.ChecksOutcomeOtherAppsUnreadable,
			wantPassed:  true,
		},
		{
			name:        "fine-grained: ignored pending status does not hold the head",
			fake:        fineGrainedFake(rollupJSON("PENDING"), requireTest, green, commitStatusJSON("deploy", "pending")),
			ignore:      []string{"deploy"},
			wantOutcome: scmcore.ChecksOutcomeOtherAppsUnreadable,
			wantPassed:  true,
		},
		{
			name:        "fine-grained: ignored passed status leaves the aggregate's failure",
			fake:        fineGrainedFake(rollupJSON("FAILURE"), "", green, commitStatusJSON("deploy", "success")),
			ignore:      []string{"deploy"},
			wantOutcome: scmcore.ChecksOutcomeOtherAppFailed,
		},
		{
			name:           "fine-grained: Actions refused as well",
			fake:           headFake{checkRunsRefused: true, actionsRefused: true},
			wantPermission: "Actions: read",
		},
		{
			name:        "an ignored required check leaves a red optional one optional",
			fake:        headFake{checkRuns: flaky, required: requireTest},
			ignore:      []string{"test"},
			wantOutcome: scmcore.ChecksOutcomeFailed,
			wantPassed:  true,
		},
		{
			name: "unfinished workflow run beside green checks",
			fake: headFake{
				workflowRuns: []string{workflowRunJSON(1, "CI", "success"), workflowRunJSON(2, "Deploy", "")},
				checkRuns:    green,
			},
			wantOutcome:    scmcore.ChecksOutcomeRunning,
			wantUnfinished: []string{"Deploy"},
		},
		{
			name: "newer green check of another workflow does not hide a red one",
			fake: headFake{
				workflowRuns: []string{workflowRunJSON(1, "CI", "failure"), workflowRunJSON(2, "Nightly", "success")},
				checkRuns:    []string{red[0], checkRunJSON(202, 2, "test", "success")},
			},
			wantOutcome: scmcore.ChecksOutcomeFailed,
			wantFailed:  []string{"test"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(tt.fake.handler())
			t.Cleanup(srv.Close)

			checks, err := newTestCIProvider(t, srv.URL, 0).FetchPullRequestChecks(context.Background(), domain.PullRequestChecksQuery{
				Owner: "owner", Repo: "repo", PRNumber: 7, HeadSHA: headSHA, BaseBranch: "main", Ignore: tt.ignore,
			})

			if tt.wantPermission != "" {
				assertCIErrorKind(t, err, domain.ErrCIAuth)
				if ce, ok := errors.AsType[*domain.CIError](err); ok && ce.Permission != tt.wantPermission {
					t.Errorf("CIError.Permission = %q, want %q", ce.Permission, tt.wantPermission)
				}
				return
			}
			if err != nil {
				t.Fatalf("FetchPullRequestChecks: %v", err)
			}
			got := scmcore.FoldChecks(checks)
			if got.Outcome != tt.wantOutcome || got.RequiredPassed != tt.wantPassed {
				t.Errorf("FoldChecks(%+v) = outcome %q, required passed %t, want %q, %t",
					checks, got.Outcome, got.RequiredPassed, tt.wantOutcome, tt.wantPassed)
			}
			if !slices.Equal(got.RequiredFailed, tt.wantFailed) {
				t.Errorf("RequiredFailed = %q, want %q", got.RequiredFailed, tt.wantFailed)
			}
			if !slices.Equal(got.RequiredUnfinished, tt.wantUnfinished) {
				t.Errorf("RequiredUnfinished = %q, want %q", got.RequiredUnfinished, tt.wantUnfinished)
			}
		})
	}
}
