package github

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"slices"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/httpkit"
	"github.com/sortie-ai/sortie/internal/scm/scmcore"
)

const githubActionsApp = "github-actions"

const (
	commitStatusesPermission = "Commit statuses: read"
	actionsPermission        = "Actions: read"
)

const commitRollupQuery = `query($owner: String!, $repo: String!, $oid: GitObjectID!) {
  repository(owner: $owner, name: $repo) {
    object(oid: $oid) {
      ... on Commit {
        statusCheckRollup {
          state
        }
      }
    }
  }
}`

type commitRollupData struct {
	Repository struct {
		Object *struct {
			StatusCheckRollup *struct {
				State string `json:"state"`
			} `json:"statusCheckRollup"`
		} `json:"object"`
	} `json:"repository"`
}

type workflowRunsResponse struct {
	WorkflowRuns []workflowRun `json:"workflow_runs"`
}

type workflowRun struct {
	ID           int64   `json:"id"`
	Name         string  `json:"name"`
	Event        string  `json:"event"`
	Status       string  `json:"status"`
	Conclusion   *string `json:"conclusion"`
	HTMLURL      string  `json:"html_url"`
	WorkflowID   int64   `json:"workflow_id"`
	CheckSuiteID int64   `json:"check_suite_id"`
}

type workflowJobsResponse struct {
	Jobs []githubCheckRun `json:"jobs"`
}

type branchRule struct {
	Type       string `json:"type"`
	Parameters struct {
		RequiredStatusChecks []requiredStatusCheck `json:"required_status_checks"`
	} `json:"parameters"`
}

type requiredStatusCheck struct {
	Context string `json:"context"`
}

type branchResponse struct {
	Protection struct {
		RequiredStatusChecks struct {
			Contexts []string              `json:"contexts"`
			Checks   []requiredStatusCheck `json:"checks"`
		} `json:"required_status_checks"`
	} `json:"protection"`
}

// headCheck's source is the id of the GitHub Actions job that holds the log,
// zero when the check has none.
type headCheck = scmcore.ReportedCheck[int64]

type checkSources struct {
	checks []headCheck

	coveredSuites map[int64]bool

	singleChecksRefused bool
}

// FetchPullRequestChecks returns every check of query.HeadSHA: check runs,
// commit statuses, and the workflow runs that no check run speaks for, each
// marked required when the base branch requires its name. When the token
// cannot read check runs, names and results come from workflow jobs and
// commit statuses, and Total carries the commit's aggregate state. It only
// reads. It fails with a [*domain.CIError], whose Permission names the
// missing right when the forge refuses commit statuses or workflow runs; a
// context cancellation or deadline error is returned unconverted.
func (p *GitHubCIProvider) FetchPullRequestChecks(ctx context.Context, query domain.PullRequestChecksQuery) (domain.PullRequestChecks, error) {
	checks, err := p.readPullRequestChecks(ctx, query)
	if err != nil {
		return domain.PullRequestChecks{}, scmcore.ToCIError(fmt.Errorf("fetching checks of pull request %d: %w", query.PRNumber, err))
	}
	return checks, nil
}

func (p *GitHubCIProvider) readPullRequestChecks(ctx context.Context, query domain.PullRequestChecksQuery) (domain.PullRequestChecks, error) {
	repoPath := fmt.Sprintf("/repos/%s/%s", url.PathEscape(query.Owner), url.PathEscape(query.Repo))

	// Workflow runs are read before their checks: a run seen as completed
	// here has all of its check runs by the time they are read.
	kept, replacedSuites, err := p.fetchWorkflowRuns(ctx, repoPath, query.HeadSHA)
	if err != nil {
		return domain.PullRequestChecks{}, err
	}
	sources, err := p.fetchRunChecks(ctx, repoPath, query, kept, replacedSuites)
	if err != nil {
		return domain.PullRequestChecks{}, err
	}
	statuses, err := p.fetchStatusChecks(ctx, repoPath, query.HeadSHA)
	if err != nil {
		return domain.PullRequestChecks{}, err
	}

	reported := slices.Concat(sources.checks, statuses)
	for _, run := range kept {
		if check, ok := workflowCheck(run, sources.coveredSuites[run.CheckSuiteID]); ok {
			reported = append(reported, check)
		}
	}

	var total domain.ChecksTotal
	if sources.singleChecksRefused {
		total, err = p.fetchChecksTotal(ctx, query)
		if err != nil {
			return domain.PullRequestChecks{}, err
		}
	}

	required, unread, err := scmcore.ReadRequiredList(query.BaseBranch, func() ([]string, error) {
		return p.fetchRequiredChecks(ctx, repoPath, query.BaseBranch)
	})
	if err != nil {
		return domain.PullRequestChecks{}, err
	}

	checks, jobIDs, ignored := scmcore.AssembleChecks(query, reported, required,
		func(entry, name string) bool { return entry == name })
	checks.RequiredUnread = unread

	// The aggregate also counts the ignored checks, so it says nothing about
	// the others once one of those has not passed.
	tally := scmcore.TallyCheckRuns(ignored)
	if tally.Failing+tally.Pending > 0 && (total == domain.ChecksTotalRunning || total == domain.ChecksTotalFailed) {
		total = domain.ChecksTotalRefused
	}
	checks.Total = total
	checks.Result.LogExcerpt = p.headLogExcerpt(ctx, query, checks.Result.CheckRuns, jobIDs)
	return checks, nil
}

func (p *GitHubCIProvider) fetchWorkflowRuns(ctx context.Context, repoPath, sha string) ([]workflowRun, map[int64]bool, error) {
	runs, err := readCIPages(ctx, p.client, repoPath+"/actions/runs",
		url.Values{"head_sha": {sha}, "per_page": {"100"}},
		func(page workflowRunsResponse) []workflowRun { return page.WorkflowRuns })
	if domain.IsNotFound(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, scmcore.NamePermission(err, actionsPermission)
	}

	type workflowEvent struct {
		workflowID int64
		event      string
	}
	newest := make(map[workflowEvent]int64, len(runs))
	for _, run := range runs {
		key := workflowEvent{run.WorkflowID, run.Event}
		newest[key] = max(newest[key], run.ID)
	}

	var kept []workflowRun
	replacedSuites := make(map[int64]bool)
	for _, run := range runs {
		switch {
		case run.ID != newest[workflowEvent{run.WorkflowID, run.Event}]:
			replacedSuites[run.CheckSuiteID] = true
		case run.Event == "push" || run.Event == "pull_request":
			kept = append(kept, run)
		}
	}
	return kept, replacedSuites, nil
}

func (p *GitHubCIProvider) fetchRunChecks(ctx context.Context, repoPath string, query domain.PullRequestChecksQuery, kept []workflowRun, replacedSuites map[int64]bool) (checkSources, error) {
	// filter=latest leaves out the earlier tries of a re-run job.
	raw, err := p.fetchAllCheckRuns(ctx, query.Owner, query.Repo, query.HeadSHA,
		url.Values{"filter": {"latest"}, "per_page": {"100"}})
	if scmcore.IsRefused(err) {
		return p.fetchJobChecks(ctx, repoPath, kept)
	}
	if err != nil {
		return checkSources{}, err
	}

	// Apps other than GitHub Actions report a re-run as another check run
	// of the same name.
	type appCheck struct{ app, name string }
	newest := make(map[appCheck]int64)
	for _, run := range raw {
		key := appCheck{run.appSlug(), run.Name}
		newest[key] = max(newest[key], run.ID)
	}

	sources := checkSources{coveredSuites: make(map[int64]bool)}
	for _, run := range raw {
		sources.coveredSuites[run.CheckSuite.ID] = true
		superseded := run.appSlug() != githubActionsApp && run.ID != newest[appCheck{run.appSlug(), run.Name}]
		if superseded || replacedSuites[run.CheckSuite.ID] {
			continue
		}
		check := headCheck{CheckRun: toCheckRun(run)}
		if run.appSlug() == githubActionsApp {
			check.Source = run.ID
		}
		sources.checks = append(sources.checks, check)
	}
	return sources, nil
}

func (p *GitHubCIProvider) fetchJobChecks(ctx context.Context, repoPath string, kept []workflowRun) (checkSources, error) {
	sources := checkSources{coveredSuites: make(map[int64]bool), singleChecksRefused: true}
	for _, run := range kept {
		jobs, err := readCIPages(ctx, p.client, fmt.Sprintf("%s/actions/runs/%d/jobs", repoPath, run.ID),
			url.Values{"per_page": {"100"}},
			func(page workflowJobsResponse) []githubCheckRun { return page.Jobs })
		if err != nil {
			return checkSources{}, scmcore.NamePermission(err, actionsPermission)
		}
		sources.coveredSuites[run.CheckSuiteID] = len(jobs) > 0
		for _, job := range jobs {
			sources.checks = append(sources.checks, headCheck{CheckRun: toCheckRun(job), Source: job.ID})
		}
	}
	return sources, nil
}

// A status description is left out because its free text must not reach a
// prompt.
func (p *GitHubCIProvider) fetchStatusChecks(ctx context.Context, repoPath, sha string) ([]headCheck, error) {
	statuses, err := readCIPages(ctx, p.client, repoPath+"/commits/"+url.PathEscape(sha)+"/status",
		url.Values{"per_page": {"100"}},
		func(page combinedStatusResponse) []combinedStatusRun { return page.Statuses })
	if err != nil {
		return nil, scmcore.NamePermission(err, commitStatusesPermission)
	}

	checks := make([]headCheck, len(statuses))
	for i, status := range statuses {
		run := mapCombinedStatusRun(status.State)
		run.Name = status.Context
		run.DetailsURL = status.TargetURL
		checks[i] = headCheck{CheckRun: run}
	}
	return checks, nil
}

// A run that has not finished or waits for approval can still add jobs, so it
// counts even when its suite has reported checks.
func workflowCheck(run workflowRun, covered bool) (headCheck, bool) {
	check := domain.CheckRun{
		Name:       run.Name,
		Status:     domain.CheckRunStatusCompleted,
		Conclusion: domain.CheckConclusionPending,
		DetailsURL: run.HTMLURL,
	}
	var conclusion string
	if run.Conclusion != nil {
		conclusion = *run.Conclusion
	}

	switch {
	case run.Status != "completed":
		check.Status = mapCheckRunStatus(run.Status)
	case conclusion == "action_required":
		check.Status = domain.CheckRunStatusQueued
	case covered:
		return headCheck{}, false
	case conclusion == "failure", conclusion == "startup_failure":
		check.Conclusion = domain.CheckConclusionFailure
	case conclusion == "timed_out":
		check.Conclusion = domain.CheckConclusionTimedOut
	case conclusion == "cancelled":
		check.Conclusion = domain.CheckConclusionCancelled
	default:
		return headCheck{}, false
	}
	return headCheck{CheckRun: check}, true
}

// A token that cannot read check runs may still be allowed to see the commit's
// aggregate check state.
func (p *GitHubCIProvider) fetchChecksTotal(ctx context.Context, query domain.PullRequestChecksQuery) (domain.ChecksTotal, error) {
	variables := map[string]any{"owner": query.Owner, "repo": query.Repo, "oid": query.HeadSHA}
	var envelope graphqlResponseEnvelope[commitRollupData]
	if err := sendGraphQL(ctx, p.graphqlClient, commitRollupQuery, variables, &envelope); err != nil {
		return "", err
	}

	if len(envelope.Errors) > 0 {
		elsewhere := slices.ContainsFunc(envelope.Errors, func(e graphqlErrorObj) bool {
			return !slices.Contains(e.Path, any("statusCheckRollup"))
		})
		if elsewhere {
			return "", &domain.CIError{
				Kind:    domain.ErrCIAPI,
				Message: "graphql query returned errors: " + joinErrorMessages(envelope.Errors),
			}
		}
		return domain.ChecksTotalRefused, nil
	}

	commit := envelope.Data.Repository.Object
	if commit == nil {
		return "", &domain.CIError{Kind: domain.ErrCIPayload, Message: "graphql response missing commit"}
	}
	if commit.StatusCheckRollup == nil {
		return domain.ChecksTotalEmpty, nil
	}
	switch state := commit.StatusCheckRollup.State; state {
	case "SUCCESS":
		return domain.ChecksTotalPassed, nil
	case "PENDING", "EXPECTED":
		return domain.ChecksTotalRunning, nil
	case "FAILURE", "ERROR":
		return domain.ChecksTotalFailed, nil
	default:
		return "", &domain.CIError{Kind: domain.ErrCIPayload, Message: fmt.Sprintf("unknown check rollup state %q", state)}
	}
}

func (p *GitHubCIProvider) fetchRequiredChecks(ctx context.Context, repoPath, base string) ([]string, error) {
	rules, err := readCIPages(ctx, p.client, repoPath+"/rules/branches/"+url.PathEscape(base),
		url.Values{"per_page": {"100"}},
		func(page []branchRule) []branchRule { return page })
	if err != nil {
		return nil, err
	}
	var names []string
	for _, rule := range rules {
		if rule.Type != "required_status_checks" {
			continue
		}
		for _, check := range rule.Parameters.RequiredStatusChecks {
			names = append(names, check.Context)
		}
	}

	body, _, err := p.client.Get(ctx, repoPath+"/branches/"+url.PathEscape(base), nil)
	if err != nil {
		return nil, err
	}
	var branch branchResponse
	if err := json.Unmarshal(body, &branch); err != nil {
		return nil, &domain.CIError{Kind: domain.ErrCIPayload, Message: "failed to parse branch response", Err: err}
	}
	classic := branch.Protection.RequiredStatusChecks
	names = append(names, classic.Contexts...)
	for _, check := range classic.Checks {
		names = append(names, check.Context)
	}

	slices.Sort(names)
	return slices.Compact(names), nil
}

func (p *GitHubCIProvider) headLogExcerpt(ctx context.Context, query domain.PullRequestChecksQuery, runs []domain.CheckRun, jobIDs []int64) string {
	for _, i := range scmcore.LogCandidates(runs) {
		if jobIDs[i] == 0 {
			continue
		}
		return p.fetchLogExcerpt(ctx, query.Owner, query.Repo, githubCheckRun{
			ID:  jobIDs[i],
			App: &checkRunApp{Slug: githubActionsApp},
		})
	}
	return ""
}

func readCIPages[P, T any](ctx context.Context, client *httpkit.Client, path string, params url.Values, items func(P) []T) ([]T, error) {
	decode := func(body []byte) ([]T, error) {
		var page P
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, &domain.TrackerError{
				Kind:    domain.ErrTrackerPayload,
				Message: "failed to parse response of " + path,
				Err:     err,
			}
		}
		return items(page), nil
	}
	return httpkit.NewLinkPaginator(client, path, params, decode, httpkit.PaginatorOptions{
		MaxPages: maxCIPages,
		OnLimitReached: func(limit int) {
			slog.WarnContext(ctx, "response truncated at page limit",
				slog.String("path", path),
				slog.Int("max_pages", limit))
		},
	}).All(ctx)
}
