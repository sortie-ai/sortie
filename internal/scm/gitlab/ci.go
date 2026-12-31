package gitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/httpkit"
	"github.com/sortie-ai/sortie/internal/registry"
	"github.com/sortie-ai/sortie/internal/scm/cilog"
	"github.com/sortie-ai/sortie/internal/scm/scmcore"
	"github.com/sortie-ai/sortie/internal/typeutil"
)

func init() {
	registry.CIProviders.Register("gitlab", NewGitLabCIProvider)
}

// Compile-time interface satisfaction check.
var _ domain.CIStatusProvider = (*GitLabCIProvider)(nil)

const readAPIScope = "read_api"

// runnerPrefixPattern matches the timestamp and stream-token prefix a
// GitLab runner writes at the start of every trace line, including the
// continuation form that ends in "+" with no trailing space.
var runnerPrefixPattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d+Z \d{2}[OE]\+? ?`)

// gitlabResolvedCommit is the commit-resolution response. These fields are
// consumed: the canonical full SHA, its parents, and the id of the pipeline
// the platform reports as the commit's current one.
type gitlabResolvedCommit struct {
	ID           string                `json:"id"`
	ParentIDs    []string              `json:"parent_ids"`
	LastPipeline *gitlabCommitPipeline `json:"last_pipeline"`
}

// gitlabCommitPipeline is the last_pipeline sub-object. Only the id is
// consumed; the pipeline's own status is not, because the aggregate is
// computed from the normalized run set and never from a platform
// aggregate.
type gitlabCommitPipeline struct {
	ID int64 `json:"id"`
}

// gitlabPipelineJob is one entry of the pipeline-jobs list, read only to
// decide whether a failing commit-status entry is a job whose trace can
// be fetched.
type gitlabPipelineJob struct {
	ID int64 `json:"id"`
}

// GitLabCIProvider implements [domain.CIStatusProvider] for GitLab CI
// over the commit-status route. All fields are set once at construction
// and never mutated, so the provider is safe for concurrent use.
type GitLabCIProvider struct {
	client      *httpkit.Client
	maxLogLines int
	log         *slog.Logger
}

// NewGitLabCIProvider creates a [GitLabCIProvider] from the CI log-line
// budget and the merged adapter config. maxLogLines caps the
// failing-check log excerpt; a value of zero or less disables log
// fetching.
//
// Required config key: "api_key" (access token). Any "project" key is
// ignored, because every read names its project by owner and repo.
// "endpoint" defaults to
// "https://gitlab.com", is trimmed of trailing slashes, and is suffixed
// with "/api/v4" unless already present; a value that does not parse as
// an absolute http or https URL with a host returns a [*domain.CIError]
// of kind [domain.ErrCIPayload]. "user_agent" defaults to "sortie/dev".
// A missing or empty "api_key" returns a [*domain.CIError] of kind
// [domain.ErrCIAuth]. Construction performs no network request.
func NewGitLabCIProvider(maxLogLines int, adapterConfig map[string]any) (domain.CIStatusProvider, error) {
	apiKey, fault := typeutil.StringField(adapterConfig, "api_key")
	if fault != nil {
		return nil, &domain.CIError{Kind: domain.ErrCIPayload, Message: fault.Error()}
	}
	if apiKey == "" {
		return nil, &domain.CIError{
			Kind:    domain.ErrCIAuth,
			Message: "missing required config key: api_key",
		}
	}

	endpointRaw, fault := typeutil.StringField(adapterConfig, "endpoint")
	if fault != nil {
		return nil, &domain.CIError{Kind: domain.ErrCIPayload, Message: fault.Error()}
	}
	parsedEndpoint, ok := httpkit.ResolveEndpoint(endpointRaw, defaultEndpoint)
	if !ok {
		return nil, &domain.CIError{
			Kind:    domain.ErrCIPayload,
			Message: fmt.Sprintf("gitlab: endpoint %q is not a valid absolute http(s) url", parsedEndpoint.Redacted),
		}
	}
	baseURL := parsedEndpoint.Base
	if !strings.HasSuffix(baseURL, "/api/v4") {
		baseURL += "/api/v4"
	}

	userAgent, fault := typeutil.StringField(adapterConfig, "user_agent")
	if fault != nil {
		return nil, &domain.CIError{Kind: domain.ErrCIPayload, Message: fault.Error()}
	}
	if userAgent == "" {
		userAgent = "sortie/dev"
	}

	return &GitLabCIProvider{
		client:      newGitLabClient(baseURL, apiKey, userAgent),
		maxLogLines: maxLogLines,
		log:         slog.Default(),
	}, nil
}

// resolveCommit resolves ref to the full commit SHA the status read
// addresses and the id of the pipeline the commit response names as
// current. pipelineID is zero when the commit carries no pipeline. An
// empty ref, a decode failure, or a commit response carrying no id
// returns a [*domain.CIError] of kind [domain.ErrCIPayload] without
// issuing a request in the empty-ref case. Any other error from the
// commit-resolution request is returned unconverted; the caller applies
// [scmcore.ToCIError].
func (p *GitLabCIProvider) resolveCommit(ctx context.Context, project, ref string) (string, int64, error) {
	if ref == "" {
		return "", 0, &domain.CIError{
			Kind:    domain.ErrCIPayload,
			Message: "ci ref is empty",
		}
	}

	path := "/projects/" + project + "/repository/commits/" + url.PathEscape(ref)
	body, _, err := p.client.Get(ctx, path, nil)
	if err != nil {
		return "", 0, err
	}

	var commit gitlabResolvedCommit
	if err := json.Unmarshal(body, &commit); err != nil {
		return "", 0, &domain.CIError{
			Kind:    domain.ErrCIPayload,
			Message: "failed to parse commit response",
			Err:     err,
		}
	}
	if commit.ID == "" {
		return "", 0, &domain.CIError{
			Kind:    domain.ErrCIPayload,
			Message: "commit response carried no id",
		}
	}

	var pipelineID int64
	if commit.LastPipeline != nil {
		pipelineID = commit.LastPipeline.ID
	}
	return commit.ID, pipelineID, nil
}

func (p *GitLabCIProvider) hasParent(ctx context.Context, project, sha, parent string) (bool, error) {
	body, _, err := p.client.Get(ctx, "/projects/"+project+"/repository/commits/"+url.PathEscape(sha), nil)
	if err != nil {
		return false, err
	}
	var commit gitlabResolvedCommit
	if err := json.Unmarshal(body, &commit); err != nil {
		return false, &domain.CIError{Kind: domain.ErrCIPayload, Message: "failed to parse commit response", Err: err}
	}
	return slices.ContainsFunc(commit.ParentIDs, func(id string) bool { return strings.EqualFold(id, parent) }), nil
}

// fetchCommitStatuses walks every page of the commit-status route for sha
// through [httpkit.NewLinkPaginator], scoped to pipelineID both on the
// wire, via the pipeline_id query parameter, and again after decoding, by
// discarding any entry whose own pipeline_id differs. The post-decode
// filter is what keeps the scope safe against a deployment that ignores
// the query parameter. A JSON decode failure on any page returns a
// [*domain.CIError] of kind [domain.ErrCIPayload]; any other error the
// walk returns is passed through unconverted for the caller to apply
// [scmcore.ToCIError].
func (p *GitLabCIProvider) fetchCommitStatuses(ctx context.Context, project, sha string, pipelineID int64) ([]gitlabCommitStatus, error) {
	path := commitStatusesPath(project, sha)
	params := url.Values{
		"per_page":    {"100"},
		"pipeline_id": {strconv.FormatInt(pipelineID, 10)},
	}

	paginator := httpkit.NewLinkPaginator(p.client, path, params, func(body []byte) ([]gitlabCommitStatus, error) {
		var page []gitlabCommitStatus
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, &domain.CIError{
				Kind:    domain.ErrCIPayload,
				Message: "failed to parse commit statuses response",
				Err:     err,
			}
		}
		return page, nil
	}, httpkit.PaginatorOptions{
		MaxPages: maxPages,
		OnLimitReached: func(limit int) {
			p.log.Warn("pagination limit reached",
				slog.String("endpoint", path),
				slog.Int("max_pages", limit))
		},
	})

	all, err := paginator.All(ctx)
	if err != nil {
		return nil, err
	}

	return scopeToPipeline(all, pipelineID), nil
}

// fetchPipelineJobIDs walks every page of the pipeline-jobs route for
// pipelineID through [httpkit.NewLinkPaginator] and returns the set of job
// ids. Job membership decided from this set, rather than by probing the
// trace route, is what keeps a speculative 404 off an external status
// that shares the commit-status identifier space with runner jobs.
func (p *GitLabCIProvider) fetchPipelineJobIDs(ctx context.Context, project string, pipelineID int64) (map[int64]struct{}, error) {
	path := "/projects/" + project + "/pipelines/" + strconv.FormatInt(pipelineID, 10) + "/jobs"
	params := url.Values{"per_page": {"100"}}

	paginator := httpkit.NewLinkPaginator(p.client, path, params, func(body []byte) ([]gitlabPipelineJob, error) {
		var page []gitlabPipelineJob
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, &domain.CIError{
				Kind:    domain.ErrCIPayload,
				Message: "failed to parse pipeline jobs response",
				Err:     err,
			}
		}
		return page, nil
	}, httpkit.PaginatorOptions{
		MaxPages: maxPages,
		OnLimitReached: func(limit int) {
			p.log.Warn("pagination limit reached",
				slog.String("endpoint", path),
				slog.Int("max_pages", limit))
		},
	})

	jobs, err := paginator.All(ctx)
	if err != nil {
		return nil, err
	}

	ids := make(map[int64]struct{}, len(jobs))
	for _, job := range jobs {
		ids[job.ID] = struct{}{}
	}
	return ids, nil
}

// logExcerpt selects the first failing entry of statuses that is a member
// of pipelineID's job set and returns an excerpt of its trace: the output of
// the runner stage in which the job stopped, or the end of the trace when
// that stage cannot be located, opened by a note line saying which.
// statuses and runs MUST be index-aligned. It returns the empty string,
// never a non-nil error, whenever the job set cannot be resolved, no
// failing entry is a job, or the trace read fails; a log-path failure
// MUST NOT change the verdict [GitLabCIProvider.FetchCIStatus] returns.
func (p *GitLabCIProvider) logExcerpt(ctx context.Context, project string, statuses []gitlabCommitStatus, runs []domain.CheckRun, pipelineID int64) string {
	jobIDs, err := p.fetchPipelineJobIDs(ctx, project, pipelineID)
	if err != nil {
		p.log.Warn("failed to resolve pipeline jobs for log excerpt", slog.Any("error", err))
		return ""
	}

	idx := -1
	for _, i := range scmcore.LogCandidates(runs) {
		if _, ok := jobIDs[statuses[i].ID]; !ok {
			continue
		}
		idx = i
		break
	}
	if idx < 0 {
		p.log.Debug("no failing check has a job trace")
		return ""
	}

	jobID := statuses[idx].ID
	builder := cilog.NewBuilder(p.maxLogLines)
	scanner := newTraceScanner(builder)

	var (
		complete bool
		scanErr  error
	)
	path := "/projects/" + project + "/jobs/" + strconv.FormatInt(jobID, 10) + "/trace"
	err = p.client.GetStream(ctx, path, func(body io.Reader) error {
		complete, scanErr = cilog.Scan(body, scanner.line)
		return nil
	})
	if err != nil {
		p.log.Warn("failed to fetch job trace", slog.Any("error", err))
		return ""
	}
	if scanErr != nil {
		if ctx.Err() != nil {
			p.log.Warn("failed to fetch job trace", slog.Any("error", scanErr))
			return ""
		}
		p.log.Warn("job trace read ended early",
			slog.Int64("job_id", jobID),
			slog.Any("error", scanErr))
	}

	text, fallback := builder.Excerpt(complete)
	if fallback != cilog.NoFallback {
		p.log.Debug("log excerpt fell back to the job tail",
			slog.Int64("job_id", jobID),
			slog.String("reason", string(fallback)))
	}
	return text
}

// FetchCIStatus returns the aggregate CI status for ref in the project at
// the owner/repo namespace path by resolving ref to a commit SHA and its
// current pipeline, reading that pipeline's commit
// statuses to exhaustion, and normalizing each entry to a
// [domain.CheckRun]. CheckRuns is a non-nil slice, empty when the commit
// carries no pipeline or the pipeline carries no statuses. Status and
// FailingCount come from [scmcore.AggregateCIStatus] and
// [scmcore.FailingCount]; Ref echoes the caller's ref verbatim, never the
// resolved SHA. Entries whose name is in ignore are left out. On a failing
// verdict with log fetching enabled, LogExcerpt
// carries an excerpt of the first failing job's trace anchored on the runner
// stage in which the job stopped, or the empty string when no failing entry
// is a job or the trace could not be read. A
// failure returns a [*domain.CIError]; a context cancellation or deadline
// error is returned without conversion to one, so a caller can still
// match it with [errors.Is].
func (p *GitLabCIProvider) FetchCIStatus(ctx context.Context, owner, repo, ref string, ignore ...string) (domain.CIResult, error) {
	project := projectPath(owner, repo)
	sha, pipelineID, err := p.resolveCommit(ctx, project, ref)
	if err != nil {
		return domain.CIResult{}, scmcore.ToCIError(err)
	}

	var statuses []gitlabCommitStatus
	if pipelineID != 0 {
		statuses, err = p.fetchCommitStatuses(ctx, project, sha, pipelineID)
		if err != nil {
			return domain.CIResult{}, scmcore.ToCIError(err)
		}
	}

	statuses, _ = scmcore.SplitIgnored(statuses, ignore, func(s gitlabCommitStatus) string { return s.Name })
	runs := p.checkRuns(statuses)
	status := scmcore.AggregateCIStatus(runs)

	var excerpt string
	if status == domain.CIStatusFailing && p.maxLogLines > 0 {
		excerpt = p.logExcerpt(ctx, project, statuses, runs, pipelineID)
	}

	return domain.CIResult{
		Status:       status,
		CheckRuns:    runs,
		LogExcerpt:   excerpt,
		FailingCount: scmcore.FailingCount(runs),
		Ref:          ref,
	}, nil
}

// FetchPullRequestChecks returns the head pipeline's jobs and external statuses,
// required unless allowed to fail. A failed head pipeline without any is one
// failed check named "pipeline". A head pipeline of another commit is one
// unfinished check of that name, or no check when the head has no pipeline of
// its own. Context errors are returned unconverted.
func (p *GitLabCIProvider) FetchPullRequestChecks(ctx context.Context, query domain.PullRequestChecksQuery) (domain.PullRequestChecks, error) {
	project := projectPath(query.Owner, query.Repo)
	statuses, pipelineID, err := p.headPipelineStatuses(ctx, project, query)
	if err != nil {
		return domain.PullRequestChecks{}, scmcore.ToCIError(scmcore.NamePermission(err, readAPIScope))
	}

	runs := p.checkRuns(statuses)
	reported := make([]scmcore.ReportedCheck[gitlabCommitStatus], len(statuses))
	for i := range statuses {
		runs[i].Required = !statuses[i].AllowFailure
		// A blocking manual job waits for a person, so it has not finished.
		if runs[i].Required && statuses[i].Status == "manual" {
			runs[i].Status, runs[i].Conclusion = domain.CheckRunStatusQueued, domain.CheckConclusionPending
		}
		reported[i] = scmcore.ReportedCheck[gitlabCommitStatus]{CheckRun: runs[i], Source: statuses[i]}
	}
	checks, kept, _ := scmcore.AssembleChecks(query, reported, nil, nil)
	// The merge gate stays pending while the merge request names an older
	// pipeline, so it must not be asked about a head without one.
	if pipelineID == 0 {
		checks.Total = domain.ChecksTotalEmpty
	}

	if checks.Result.FailingCount > 0 && p.maxLogLines > 0 {
		checks.Result.LogExcerpt = p.logExcerpt(ctx, project, kept, checks.Result.CheckRuns, pipelineID)
	}
	return checks, nil
}

func (p *GitLabCIProvider) headPipelineStatuses(ctx context.Context, project string, query domain.PullRequestChecksQuery) ([]gitlabCommitStatus, int64, error) {
	body, _, err := p.client.Get(ctx, "/projects/"+project+"/merge_requests/"+strconv.Itoa(query.PRNumber), nil)
	if err != nil {
		return nil, 0, err
	}
	var mr gitlabMergeRequest
	if err := json.Unmarshal(body, &mr); err != nil {
		return nil, 0, &domain.CIError{
			Kind:    domain.ErrCIPayload,
			Message: "failed to parse merge request response",
			Err:     err,
		}
	}

	pipeline := mr.HeadPipeline
	if pipeline == nil {
		return nil, 0, nil
	}
	describedSHA := pipeline.SHA
	generated := isGeneratedMergeRefPipeline(pipeline, query.PRNumber)
	// A pipeline generated for the merge request runs on a commit of its own,
	// so it stands for the merge request's head.
	if generated {
		describedSHA = mr.SHA
		// GitLab moves the head before it replaces the head pipeline. A merge
		// train commit can leave the head out of its parents.
		if strings.HasSuffix(pipeline.Ref, "/merge") {
			merged, err := p.hasParent(ctx, project, pipeline.SHA, mr.SHA)
			if err != nil {
				return nil, 0, err
			}
			if !merged {
				describedSHA = pipeline.SHA
			}
		}
	}
	if !strings.EqualFold(describedSHA, query.HeadSHA) {
		// A generated pipeline never runs on the head itself, so the head
		// commit cannot tell whether its successor is still coming.
		if !generated {
			_, own, err := p.resolveCommit(ctx, project, query.HeadSHA)
			if err != nil || own == 0 {
				return nil, 0, err
			}
		}
		return []gitlabCommitStatus{{Name: "pipeline", Status: "running"}}, pipeline.ID, nil
	}
	if pipeline.SHA == "" || pipeline.ID == 0 {
		return nil, 0, &domain.CIError{
			Kind:    domain.ErrCIPayload,
			Message: "head pipeline missing sha or id",
		}
	}

	statuses, err := p.fetchCommitStatuses(ctx, project, pipeline.SHA, pipeline.ID)
	// A pipeline can fail before it has a job, as an invalid CI file makes it.
	if err == nil && len(statuses) == 0 && pipeline.Status == "failed" {
		statuses = []gitlabCommitStatus{{Name: "pipeline", Status: "failed"}}
	}
	return statuses, pipeline.ID, err
}

func (p *GitLabCIProvider) checkRuns(statuses []gitlabCommitStatus) []domain.CheckRun {
	runs, unknownExample, unknownCount := normalizeCommitStatuses(statuses)
	if unknownCount > 0 {
		p.log.Warn("unrecognized gitlab job status",
			slog.String("status", unknownExample),
			slog.Int("count", unknownCount))
	}
	return runs
}
