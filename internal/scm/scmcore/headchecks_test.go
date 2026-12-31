package scmcore_test

import (
	"reflect"
	"testing"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/scm/scmcore"
)

func TestFoldChecks(t *testing.T) {
	t.Parallel()

	optional := func(name string, conclusion domain.CheckConclusion) domain.CheckRun {
		status := domain.CheckRunStatusCompleted
		if conclusion == domain.CheckConclusionPending {
			status = domain.CheckRunStatusInProgress
		}
		return domain.CheckRun{Name: name, Status: status, Conclusion: conclusion}
	}
	required := func(name string, conclusion domain.CheckConclusion) domain.CheckRun {
		run := optional(name, conclusion)
		run.Required = true
		return run
	}
	type verdict = scmcore.ChecksVerdict
	type names = []string
	const (
		green    = domain.CheckConclusionSuccess
		red      = domain.CheckConclusionFailure
		timedOut = domain.CheckConclusionTimedOut
		canceled = domain.CheckConclusionCancelled
		busy     = domain.CheckConclusionPending

		failing = domain.CIStatusFailing
		passing = domain.CIStatusPassing
		pending = domain.CIStatusPending
	)

	tests := []struct {
		name       string
		runs       []domain.CheckRun
		missing    names
		unread     bool
		ignoredReq bool
		total      domain.ChecksTotal
		want       verdict
		wantStatus domain.CIStatus
	}{
		{name: "required failed", runs: []domain.CheckRun{required("build", red)},
			want: verdict{Outcome: scmcore.ChecksOutcomeFailed, RequiredFailed: names{"build"}}, wantStatus: failing},
		{name: "optional timed out beside a green required", runs: []domain.CheckRun{required("build", green), optional("lint", timedOut)},
			want: verdict{Outcome: scmcore.ChecksOutcomeFailed, RequiredPassed: true, OptionalFailed: names{"lint"}}, wantStatus: passing},
		{name: "checks sharing a name all count", runs: []domain.CheckRun{required("build", green), required("build", red), required("build", red)},
			want: verdict{Outcome: scmcore.ChecksOutcomeFailed, RequiredFailed: names{"build"}}, wantStatus: failing},
		{name: "nothing marked makes every check required", runs: []domain.CheckRun{optional("lint", red)},
			want: verdict{Outcome: scmcore.ChecksOutcomeFailed, RequiredFailed: names{"lint"}}, wantStatus: failing},
		{name: "an ignored required check leaves the others optional", ignoredReq: true, runs: []domain.CheckRun{optional("lint", red)},
			want: verdict{Outcome: scmcore.ChecksOutcomeFailed, RequiredPassed: true, OptionalFailed: names{"lint"}}, wantStatus: passing},
		{name: "unread list makes every check required", unread: true, runs: []domain.CheckRun{required("build", green), optional("lint", canceled)},
			want: verdict{Outcome: scmcore.ChecksOutcomeRunning, RequiredUnfinished: names{"lint"}}, wantStatus: pending},
		{name: "canceled required is unfinished", runs: []domain.CheckRun{required("build", canceled)},
			want: verdict{Outcome: scmcore.ChecksOutcomeRunning, RequiredUnfinished: names{"build"}}, wantStatus: pending},
		{name: "canceled optional is finished", runs: []domain.CheckRun{required("build", green), optional("lint", canceled)},
			want: verdict{Outcome: scmcore.ChecksOutcomePassed, RequiredPassed: true}, wantStatus: passing},
		{name: "optional running beside a green required", runs: []domain.CheckRun{required("build", green), optional("lint", busy)},
			want: verdict{Outcome: scmcore.ChecksOutcomeRunning, RequiredPassed: true, OptionalUnfinished: names{"lint"}}, wantStatus: passing},
		{name: "missing required name", missing: names{"build"}, runs: []domain.CheckRun{optional("lint", red)},
			want: verdict{Outcome: scmcore.ChecksOutcomeFailed, RequiredMissing: names{"build"}, OptionalFailed: names{"lint"}}, wantStatus: pending},
		{name: "missing required name beside a green required", missing: names{"test"}, runs: []domain.CheckRun{required("build", green)},
			want: verdict{Outcome: scmcore.ChecksOutcomeRunning, RequiredMissing: names{"test"}}, wantStatus: pending},
		{name: "missing required name with an empty total", missing: names{"build"}, total: domain.ChecksTotalEmpty,
			want: verdict{Outcome: scmcore.ChecksOutcomeRunning, RequiredMissing: names{"build"}}, wantStatus: pending},
		{name: "missing required name with a refused total", missing: names{"build"}, total: domain.ChecksTotalRefused, runs: []domain.CheckRun{optional("lint", green)},
			want: verdict{Outcome: scmcore.ChecksOutcomeOtherAppsUnreadable, RequiredMissing: names{"build"}}, wantStatus: pending},
		{name: "nothing reported", want: verdict{Outcome: scmcore.ChecksOutcomeNone}, wantStatus: pending},
		{name: "empty total", total: domain.ChecksTotalEmpty, want: verdict{Outcome: scmcore.ChecksOutcomeNone}, wantStatus: pending},
		{name: "refused total and nothing reported", total: domain.ChecksTotalRefused, want: verdict{Outcome: scmcore.ChecksOutcomeNone}, wantStatus: pending},
		{name: "refused total beside green checks", total: domain.ChecksTotalRefused, runs: []domain.CheckRun{optional("lint", green)},
			want: verdict{Outcome: scmcore.ChecksOutcomeOtherAppsUnreadable}, wantStatus: pending},
		{name: "passed total", total: domain.ChecksTotalPassed,
			want: verdict{Outcome: scmcore.ChecksOutcomePassed, RequiredPassed: true}, wantStatus: passing},
		{name: "running total beside green checks", total: domain.ChecksTotalRunning, runs: []domain.CheckRun{optional("lint", green)},
			want: verdict{Outcome: scmcore.ChecksOutcomeRunning}, wantStatus: pending},
		{name: "failed total beside green checks", total: domain.ChecksTotalFailed, runs: []domain.CheckRun{optional("lint", green)},
			want: verdict{Outcome: scmcore.ChecksOutcomeOtherAppFailed}, wantStatus: pending},
		{name: "failed total beside a running check", total: domain.ChecksTotalFailed, runs: []domain.CheckRun{optional("lint", busy)},
			want: verdict{Outcome: scmcore.ChecksOutcomeRunning, RequiredUnfinished: names{"lint"}}, wantStatus: pending},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			checks := domain.PullRequestChecks{
				Result:          domain.CIResult{CheckRuns: tt.runs},
				MissingRequired: tt.missing,
				RequiredUnread:  tt.unread,
				RequiredIgnored: tt.ignoredReq,
				Total:           tt.total,
			}

			got := scmcore.FoldChecks(checks)

			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("FoldChecks(%+v) = %+v, want %+v", checks, got, tt.want)
			}
			if status := got.ReactionStatus(); status != tt.wantStatus {
				t.Errorf("FoldChecks(%+v).ReactionStatus() = %q, want %q", checks, status, tt.wantStatus)
			}
		})
	}
}
