package gitea

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/httpkit"
	"github.com/sortie-ai/sortie/internal/registry"
	"github.com/sortie-ai/sortie/internal/scm/cilog"
	"github.com/sortie-ai/sortie/internal/scm/scmcore"
	"github.com/sortie-ai/sortie/internal/typeutil"
)

func init() {
	registry.CIProviders.Register("gitea", NewGiteaCIProvider)
}

// Compile-time interface satisfaction check.
var _ domain.CIStatusProvider = (*GiteaCIProvider)(nil)

const repositoryScope = "read:repository"

// scmMaxPages caps the number of pages fetched for a single combined-status
// walk, whether the reader is the CI provider or the source-control merge
// gate. At 50 entries per page this bounds a read at 2500 entries, generous
// for the short-lived, low-traffic pull requests Sortie manages.
const scmMaxPages = 50

// GiteaCIProvider implements [domain.CIStatusProvider] for Gitea over the
// combined commit-status route. All fields are set once at construction and
// never mutated, so the provider is safe for concurrent use.
type GiteaCIProvider struct {
	client      *httpkit.Client
	maxLogLines int
}

// NewGiteaCIProvider creates a [GiteaCIProvider] from the CI log-line budget and
// the merged adapter config. maxLogLines caps the failing-status log excerpt; a
// value of zero or less disables it.
//
// Required config keys: "api_key" (access token) and "endpoint" (instance base
// URL). Any "project" key is ignored, because every read names its repository.
// "endpoint" is required because Gitea has no default host; it must parse as an
// absolute http(s) URL with a host, and is right-trimmed of slashes and suffixed
// with "/api/v1" unless it already ends in it. "user_agent" defaults to
// "sortie/dev". A missing "api_key" returns a [*domain.CIError] of kind
// [domain.ErrCIAuth]; a missing "endpoint", or an "endpoint" that does not
// parse, returns one of kind [domain.ErrCIPayload]. Construction performs no
// network I/O. The token travels only in the Authorization header set by the
// shared client and is never logged.
func NewGiteaCIProvider(maxLogLines int, adapterConfig map[string]any) (domain.CIStatusProvider, error) {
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
	if endpointRaw == "" {
		return nil, &domain.CIError{
			Kind:    domain.ErrCIPayload,
			Message: "missing required config key: endpoint",
		}
	}
	parsedEndpoint, ok := httpkit.ParseEndpoint(endpointRaw)
	if !ok {
		return nil, &domain.CIError{
			Kind:    domain.ErrCIPayload,
			Message: fmt.Sprintf("gitea: endpoint %q is not a valid absolute http(s) url", parsedEndpoint.Redacted),
		}
	}
	endpoint := parsedEndpoint.Base
	if !strings.HasSuffix(endpoint, "/api/v1") {
		endpoint += "/api/v1"
	}

	userAgent, fault := typeutil.StringField(adapterConfig, "user_agent")
	if fault != nil {
		return nil, &domain.CIError{Kind: domain.ErrCIPayload, Message: fault.Error()}
	}
	if userAgent == "" {
		userAgent = "sortie/dev"
	}

	return &GiteaCIProvider{
		client:      newGiteaClient(endpoint, apiKey, userAgent),
		maxLogLines: maxLogLines,
	}, nil
}

// FetchCIStatus returns the aggregate CI status for the given git ref by reading
// every page of Gitea's combined commit status and normalizing it to a
// [domain.CIResult]. Statuses whose context is named by ignore are left out.
//
// The owner, repo and ref are percent-encoded into
// GET /repos/{owner}/{repo}/commits/{ref}/status
// and read directly, so no PR fetch or SHA resolution occurs. The aggregate is
// computed from the per-status entries, never the top-level state, which Gitea
// reports as pending for a commit with no CI. CheckRuns is a non-nil slice, empty
// when the ref has no statuses. A failure maps to a [*domain.CIError]; a
// context cancellation or deadline error is returned without conversion to one,
// so a caller can still match it with [errors.Is].
func (p *GiteaCIProvider) FetchCIStatus(ctx context.Context, owner, repo, ref string, ignore ...string) (domain.CIResult, error) {
	statuses, err := p.fetchStatuses(ctx, owner, repo, ref)
	if err != nil {
		return domain.CIResult{}, scmcore.ToCIError(err)
	}
	statuses, _ = scmcore.SplitIgnored(statuses, ignore, statusContext)

	runs := giteaCheckRuns(statuses)
	status := scmcore.AggregateCIStatus(runs)

	var logExcerpt string
	if status == domain.CIStatusFailing {
		logExcerpt = buildLogExcerpt(statuses, p.maxLogLines)
	}

	return domain.CIResult{
		Status:       status,
		CheckRuns:    runs,
		LogExcerpt:   logExcerpt,
		FailingCount: scmcore.FailingCount(runs),
		Ref:          ref,
	}, nil
}

// FetchPullRequestChecks returns the commit statuses of the query's head
// commit as checks, marking those the protection of the base branch
// requires. A required context pattern that no status matches is listed in
// MissingRequired. RequiredUnread is set when the base branch is empty or
// unreadable, or a pattern uses glob syntax other than "*" and "?". A failure
// is a [*domain.CIError], except that a context cancellation or deadline error
// is returned as it is.
func (p *GiteaCIProvider) FetchPullRequestChecks(ctx context.Context, query domain.PullRequestChecksQuery) (domain.PullRequestChecks, error) {
	statuses, err := p.fetchStatuses(ctx, query.Owner, query.Repo, query.HeadSHA)
	if err != nil {
		return domain.PullRequestChecks{}, scmcore.ToCIError(scmcore.NamePermission(err, repositoryScope))
	}
	contexts, unread, err := scmcore.ReadRequiredList(query.BaseBranch, func() ([]string, error) {
		return p.fetchRequiredContexts(ctx, query.Owner, query.Repo, query.BaseBranch)
	})
	if err != nil {
		return domain.PullRequestChecks{}, scmcore.ToCIError(err)
	}

	// Ignored contexts go first, so that one of them cannot mark the list unread.
	contexts, _ = scmcore.SplitIgnored(contexts, query.Ignore, func(glob string) string { return glob })
	supported := slices.DeleteFunc(slices.Clone(contexts), func(glob string) bool { return strings.ContainsAny(glob, `[]{}\`) })

	runs := giteaCheckRuns(statuses)
	reported := make([]scmcore.ReportedCheck[giteaCommitState], len(statuses))
	for i := range statuses {
		reported[i] = scmcore.ReportedCheck[giteaCommitState]{CheckRun: runs[i], Source: statuses[i]}
	}
	checks, kept, _ := scmcore.AssembleChecks(query, reported, supported, matchesContextGlob)
	checks.RequiredUnread = unread || len(supported) < len(contexts)

	for _, i := range scmcore.LogCandidates(checks.Result.CheckRuns) {
		if excerpt := buildLogExcerpt(kept[i:i+1], p.maxLogLines); excerpt != "" {
			checks.Result.LogExcerpt = excerpt
			break
		}
	}
	return checks, nil
}

// fetchStatuses leaves a failure for the caller to convert with
// [scmcore.ToCIError].
func (p *GiteaCIProvider) fetchStatuses(ctx context.Context, owner, repo, ref string) ([]giteaCommitState, error) {
	path := fmt.Sprintf("/repos/%s/%s/commits/%s/status",
		url.PathEscape(owner), url.PathEscape(repo), url.PathEscape(ref))

	paginator := httpkit.NewPagePaginator(p.client, path, nil, decodeGiteaCombinedStatusForCI, httpkit.PageOptions{
		PageParam: "page",
		SizeParam: "limit",
		PageSize:  50,
		MaxPages:  scmMaxPages,
		OnLimitReached: func(limit int) {
			slog.WarnContext(ctx, "response truncated at page limit",
				slog.String("path", path),
				slog.Int("max_pages", limit))
		},
	})

	statuses, err := paginator.All(ctx)
	if err != nil {
		if ciErr, ok := errors.AsType[*domain.CIError](err); ok {
			return nil, ciErr
		}
		return nil, fmt.Errorf("fetching ci status for ref %q: %w", ref, err)
	}
	return statuses, nil
}

func (p *GiteaCIProvider) fetchRequiredContexts(ctx context.Context, owner, repo, branch string) ([]string, error) {
	body, _, err := p.client.Get(ctx, branchPath(owner, repo, branch), nil)
	if err != nil {
		return nil, err
	}

	var protected giteaBranch
	if jsonErr := json.Unmarshal(body, &protected); jsonErr != nil {
		return nil, &domain.CIError{
			Kind:    domain.ErrCIPayload,
			Message: "failed to parse branch response",
			Err:     jsonErr,
		}
	}
	if !protected.EnableStatusCheck {
		return nil, nil
	}
	return protected.StatusCheckContexts, nil
}

// matchesContextGlob reports whether context matches the required pattern
// glob, in which "*" matches any characters, "/" included, and "?" matches one.
func matchesContextGlob(glob, context string) bool {
	wildcards := strings.NewReplacer(`\*`, `.*`, `\?`, `.`)
	return regexp.MustCompile("^" + wildcards.Replace(regexp.QuoteMeta(glob)) + "$").MatchString(context)
}

func statusContext(s giteaCommitState) string { return s.Context }

func giteaCheckRuns(statuses []giteaCommitState) []domain.CheckRun {
	runs := make([]domain.CheckRun, len(statuses))
	for i, s := range statuses {
		runs[i] = domain.CheckRun{
			Name:       s.Context,
			Status:     mapRunStatus(s.Status),
			Conclusion: mapConclusion(s.Status),
			DetailsURL: s.TargetURL,
		}
	}
	return runs
}

// decodeGiteaCombinedStatusForCI decodes one page of the combined-status
// response for the CI provider boundary. A decode failure is returned as a
// [*domain.CIError] of kind [domain.ErrCIPayload], since the shared
// page-number walk returns whatever the decoder produces unconverted.
func decodeGiteaCombinedStatusForCI(body []byte) ([]giteaCommitState, error) {
	var combined giteaCombinedStatus
	if err := json.Unmarshal(body, &combined); err != nil {
		return nil, &domain.CIError{
			Kind:    domain.ErrCIPayload,
			Message: "failed to parse combined status response",
			Err:     err,
		}
	}
	return combined.Statuses, nil
}

// mapRunStatus maps a Gitea commit-status value to a [domain.CheckRunStatus],
// lowercasing first so a differently-cased value classifies as it does on the
// merge-gate read. A terminal value is completed; pending, unknown, and empty
// defer to in progress rather than counting as passing.
func mapRunStatus(status string) domain.CheckRunStatus {
	switch strings.ToLower(status) {
	case "success", "failure", "error", "warning", "skipped":
		return domain.CheckRunStatusCompleted
	default:
		return domain.CheckRunStatusInProgress
	}
}

// mapConclusion maps a Gitea commit-status value to a [domain.CheckConclusion],
// lowercasing first to match the merge-gate read. error folds to failure and
// warning to neutral; pending, unknown, and empty defer to pending.
func mapConclusion(status string) domain.CheckConclusion {
	switch strings.ToLower(status) {
	case "success":
		return domain.CheckConclusionSuccess
	case "failure", "error":
		return domain.CheckConclusionFailure
	case "warning":
		return domain.CheckConclusionNeutral
	case "skipped":
		return domain.CheckConclusionSkipped
	default:
		return domain.CheckConclusionPending
	}
}

// buildLogExcerpt assembles a truncated excerpt from the first failing commit
// status, drawing only on text already in the authenticated combined-status
// response. It never fetches TargetURL, so an operator-configured or third-party
// run URL cannot expand the request beyond the Gitea API. It returns the empty
// string when log fetching is disabled (maxLogLines is zero or less), no status
// is failing, or the failing status carries neither a description nor a target.
func buildLogExcerpt(statuses []giteaCommitState, maxLogLines int) string {
	if maxLogLines <= 0 {
		return ""
	}

	for _, s := range statuses {
		if mapConclusion(s.Status) != domain.CheckConclusionFailure {
			continue
		}
		excerpt := strings.TrimSpace(s.Description)
		if s.TargetURL != "" {
			if excerpt == "" {
				excerpt = s.TargetURL
			} else {
				excerpt += "\n" + s.TargetURL
			}
		}
		if excerpt == "" {
			return ""
		}
		return cilog.TailLines(excerpt, maxLogLines)
	}
	return ""
}
