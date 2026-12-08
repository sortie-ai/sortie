// Package gitlab implements [domain.TrackerAdapter] for the GitLab REST API
// v4. It talks to GitLab.com or a self-managed instance over the shared
// HTTP transport with no third-party GitLab client library, normalizing
// issue responses to domain types: IDs derived from the project-scoped iid
// rather than the instance-global id, labels lowercased, priority always
// nil (GitLab issues carry no priority field), parent always nil (GitLab
// exposes no sub-issue relationship on this route), state derived from
// labels against the configured active, terminal, and handoff lists, and
// blocked_by always a non-nil empty slice (GitLab Community Edition has no
// blocks relation type).
//
// The constructor runs a preflight of an advisory token introspection, an
// authoritative project check, and, when any state label is configured, a
// paginated project label catalog read that resolves the canonical stored
// casing of every configured state label, so a write never attaches a
// case variant of a label the project already holds. An invalid
// tracker.query_filter, a failed project check, or a failed preflight
// catalog read fails construction, so a misconfiguration surfaces at
// startup rather than on the first poll. A configured query_filter naming
// a label triggers a second, diagnostic catalog read whose failure is
// logged and does not fail construction. Registered under kind "gitlab"
// via an init function.
//
// The package also implements the read half of [domain.SCMAdapter] for
// GitLab merge requests: FetchPendingReviews, FetchBotReviewComments,
// GetReviewDecision, GetMergeability, GetCIStatus, and ListLabelEvents.
// These reads share the tracker transport, normalize every response to
// the domain review, mergeability, and label-event types, and classify a
// bot review or comment author through a cached per-user lookup.
//
// The package also implements [domain.CIStatusProvider], registered under
// kind "gitlab". Every ref is resolved to a full commit SHA and its
// current pipeline id through the commit-resolution route before any
// status is read, and the status read is scoped to that one pipeline, so
// a superseded pipeline's entries cannot hold a green commit at failing.
// Each entry of that pipeline maps to one check run, with allow_failure
// folded into the conclusion. A failing check's log excerpt is a real job
// trace, fetched under a byte cap and sanitized of timestamps, stream
// tokens, ANSI escapes, and section markers.
package gitlab

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/httpkit"
	"github.com/sortie-ai/sortie/internal/issuekit"
	"github.com/sortie-ai/sortie/internal/registry"
	"github.com/sortie-ai/sortie/internal/scm/scmcore"
	"github.com/sortie-ai/sortie/internal/trackermetrics"
	"github.com/sortie-ai/sortie/internal/typeutil"
)

func init() {
	registry.Trackers.RegisterWithMeta("gitlab", NewGitLabAdapter, registry.TrackerMeta{
		RequiresProject:        true,
		RequiresAPIKey:         true,
		RequiresTerminalStates: true,
		ValidateTrackerConfig:  validateConfig,
		BlockerSource:          registry.BlockersUnsupported,
	})
}

// Compile-time interface satisfaction check.
var _ domain.TrackerAdapter = (*GitLabAdapter)(nil)
var _ domain.CommentChangeReader = (*GitLabAdapter)(nil)
var _ domain.CommentAuthorKindReader = (*GitLabAdapter)(nil)
var _ domain.CommentAuthorAccessReader = (*GitLabAdapter)(nil)
var _ domain.ProjectLinker = (*GitLabAdapter)(nil)

// maxPages is the upper bound on paginated fetches. At 100 items per page
// this allows up to 20,000 results before the adapter stops and returns
// what it has.
const maxPages = 200

// stateBatchSize is the number of distinct iids requested per iids[] batch
// in the state-reconciliation routes. It is chosen to sit far below any
// plausible front-end request-line limit rather than close to a measured
// one.
const stateBatchSize = 50

// GitLabAdapter implements [domain.TrackerAdapter] against the GitLab REST
// API v4. All fields except metrics are set once at construction and never
// mutated, and the embedded state source and the bot lookup are safe for
// concurrent use, so the adapter is safe for concurrent use.
type GitLabAdapter struct {
	*issuekit.StateSource

	client      *httpkit.Client
	project     string
	projectPath string
	projectURL  string
	model       *issuekit.LabelStateModel
	log         *slog.Logger
	metrics     domain.Metrics
	bots        *botFlags
	kinds       *authorKinds
	access      *scmcore.WriteAccessCache

	// queryFilter holds the validated tracker.query_filter parameters, or
	// nil when the key is unset. Never mutated after construction.
	queryFilter url.Values

	// issueTypes holds the validated tracker.issue_types, only "issue" when
	// the key is unset. Never mutated after construction.
	issueTypes issueTypes

	// stateLabelCasing maps the lowercased form of each configured state
	// label to the casing stored in the project, so a write never attaches a
	// case variant of an existing label. A configured name absent from the
	// project has no entry and is sent as configured, which creates it.
	stateLabelCasing map[string]string
}

// knownIssueTypes are the values GitLab's issue_type field takes, in the
// order an error message lists them.
var knownIssueTypes = []string{"issue", "incident", "test_case", "task"}

// issueTypes is the set of GitLab issue types the adapter serves. Every
// other type does not exist for the caller: it is never a candidate and a
// read by iid returns [domain.ErrTrackerNotFound]. An entity whose
// issue_type is empty is served, as before the field existed.
type issueTypes map[string]struct{}

func (t issueTypes) serves(issueType string) bool {
	if issueType == "" {
		return true
	}
	_, ok := t[issueType]
	return ok
}

// ordered returns the served types in [knownIssueTypes] order, so the
// listings for several types are always requested in the same order.
func (t issueTypes) ordered() []string {
	out := make([]string, 0, len(t))
	for _, issueType := range knownIssueTypes {
		if _, ok := t[issueType]; ok {
			out = append(out, issueType)
		}
	}
	return out
}

// parseIssueTypes validates tracker.issue_types. An unset or empty list
// serves "issue" only: the issue-list route also returns tasks, incidents
// and test cases, and an operator opts into each of them by name.
func parseIssueTypes(raw []string) (issueTypes, error) {
	types := issueTypes{}
	for _, value := range raw {
		name := strings.ToLower(strings.TrimSpace(value))
		if !slices.Contains(knownIssueTypes, name) {
			return nil, &domain.TrackerError{
				Kind: domain.ErrTrackerPayload,
				Message: fmt.Sprintf("gitlab: tracker.issue_types value %q is not one of %s",
					value, strings.Join(knownIssueTypes, ", ")),
			}
		}
		types[name] = struct{}{}
	}
	if len(types) == 0 {
		types["issue"] = struct{}{}
	}
	return types, nil
}

// reservedFilterKeys are the issue-list parameters this adapter owns. An
// operator override changes correctness rather than scope, so the presence
// of any of these fails construction. Iterated in this fixed slice order so
// a fragment naming several of them always reports the same one.
var reservedFilterKeys = []string{
	"state", "issue_type", "order_by", "sort",
	"page", "per_page", "pagination", "with_labels_details",
}

// allowedFilterKeys are the issue-list filter parameters the compatibility
// floor declares and honors. A key outside this set is refused, because
// GitLab silently ignores an unrecognized parameter.
var allowedFilterKeys = map[string]struct{}{
	"assignee_id": {}, "assignee_username": {}, "author_id": {},
	"author_username": {}, "confidential": {}, "created_after": {},
	"created_before": {}, "due_date": {}, "iids": {}, "in": {},
	"labels": {}, "milestone": {}, "milestone_id": {},
	"my_reaction_emoji": {}, "scope": {}, "search": {},
	"updated_after": {}, "updated_before": {},
}

// negatableFilterKeys are the sub-keys the not[...] negation hash honors.
// It is a strict subset of allowedFilterKeys: the excluded members parse
// without error and then have no effect.
var negatableFilterKeys = map[string]struct{}{
	"assignee_id": {}, "assignee_username": {}, "author_id": {},
	"author_username": {}, "iids": {}, "labels": {},
	"milestone": {}, "milestone_id": {},
}

// filterIdentity identifies one query_filter parameter regardless of which
// spelling named it, so labels and not[labels] are distinct identities
// while labels and labels[] collide.
type filterIdentity struct {
	canonical string
	negated   bool
}

// classifyFilterKey classifies one parsed query_filter key. canonical is
// the name the key sets are looked up by; negated reports whether the key
// arrived inside the not[...] hash.
//
// canonical is key with one optional trailing "[]" suffix removed and,
// when what remains both starts with "not[" and ends with "]", the inner
// name between them; negated is true in that case and false otherwise. ok
// is false when key is empty, when what remains after stripping a
// trailing "[]" starts with "not[" but does not end with "]", when the
// inner name is empty, or when the inner name itself contains a "[" or
// "]". That last case rejects a key such as "not[labels[]]": GitLab's
// Rack-based query parser does not fold a bracket nested inside the
// not[...] hash into the enclosed name the way it folds the array marker
// on "not[labels][]", so the two spellings are not equivalent and must
// not canonicalize to the same identity. A key that merely contains a
// bracket without an opening "not[", for example "or[label_name][]",
// returns ok true with canonical "or[label_name]" and negated false,
// leaving the allowlist to refuse it.
func classifyFilterKey(key string) (canonical string, negated bool, ok bool) {
	if key == "" {
		return "", false, false
	}

	stripped := strings.TrimSuffix(key, "[]")
	if !strings.HasPrefix(stripped, "not[") {
		return stripped, false, true
	}
	if !strings.HasSuffix(stripped, "]") {
		return "", false, false
	}

	inner := stripped[len("not[") : len(stripped)-1]
	if inner == "" || strings.ContainsAny(inner, "[]") {
		return "", false, false
	}
	return inner, true, true
}

// filterValueSegments returns every comma-separated segment of every
// string in values, in order, each trimmed of surrounding whitespace. An
// empty segment is preserved rather than dropped, because an empty
// segment is what parseQueryFilter refuses and what
// warnUnresolvedFilterLabels never sees past that refusal.
func filterValueSegments(values []string) []string {
	segments := make([]string, 0, len(values))
	for _, value := range values {
		for part := range strings.SplitSeq(value, ",") {
			segments = append(segments, strings.TrimSpace(part))
		}
	}
	return segments
}

// parseQueryFilter parses the operator tracker.query_filter into
// url.Values. It returns (nil, nil) when raw is empty or whitespace only.
//
// It returns a *domain.TrackerError of kind domain.ErrTrackerPayload when
// raw does not parse as a URL query, names a key this adapter owns, names
// a key GitLab does not honor on the issue-list route, carries a value
// with an empty comma-separated segment, repeats a key whose name does
// not end in "[]", or names one parameter under two spellings. It issues
// no request and reads no package state beyond the key sets, so it is
// safe to call from an offline configuration check.
func parseQueryFilter(raw string) (url.Values, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}

	values, err := url.ParseQuery(raw)
	if err != nil {
		return nil, &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: "gitlab: tracker.query_filter is not a valid url query fragment",
			Err:     err,
		}
	}

	sortedKeys := slices.Sorted(maps.Keys(values))

	for _, reserved := range reservedFilterKeys {
		for _, key := range sortedKeys {
			canonical, negated, ok := classifyFilterKey(key)
			if ok && !negated && canonical == reserved {
				return nil, &domain.TrackerError{
					Kind: domain.ErrTrackerPayload,
					Message: fmt.Sprintf(
						"gitlab: tracker.query_filter key %q is owned by the adapter and cannot be overridden", key),
				}
			}
		}
	}

	unknownKeyMessage := func(key string) error {
		return &domain.TrackerError{
			Kind: domain.ErrTrackerPayload,
			Message: fmt.Sprintf(
				"gitlab: tracker.query_filter key %q is not a parameter gitlab's issue-list route honors; an unrecognized key is silently ignored rather than applied", key),
		}
	}
	for _, key := range sortedKeys {
		canonical, negated, ok := classifyFilterKey(key)
		if !ok {
			return nil, unknownKeyMessage(key)
		}
		if negated {
			if _, allowed := negatableFilterKeys[canonical]; !allowed {
				return nil, unknownKeyMessage(key)
			}
			continue
		}
		if _, allowed := allowedFilterKeys[canonical]; !allowed {
			return nil, unknownKeyMessage(key)
		}
	}

	claimed := make(map[filterIdentity]string, len(sortedKeys))
	for _, key := range sortedKeys {
		if slices.Contains(filterValueSegments(values[key]), "") {
			return nil, &domain.TrackerError{
				Kind: domain.ErrTrackerPayload,
				Message: fmt.Sprintf(
					"gitlab: tracker.query_filter key %q carries a value with an empty comma-separated segment", key),
			}
		}

		if !strings.HasSuffix(key, "[]") && len(values[key]) > 1 {
			return nil, &domain.TrackerError{
				Kind: domain.ErrTrackerPayload,
				Message: fmt.Sprintf(
					"gitlab: tracker.query_filter key %q repeats a non-array parameter; repeat semantics are not portable across gitlab versions, so exactly one value is required", key),
			}
		}

		canonical, negated, _ := classifyFilterKey(key)
		identity := filterIdentity{canonical: canonical, negated: negated}
		if first, seen := claimed[identity]; seen {
			return nil, &domain.TrackerError{
				Kind: domain.ErrTrackerPayload,
				Message: fmt.Sprintf(
					"gitlab: tracker.query_filter keys %q and %q name the same parameter under different spellings", first, key),
			}
		}
		claimed[identity] = key
	}

	return values, nil
}

// NewGitLabAdapter creates a [GitLabAdapter] from adapter configuration and
// runs a construction-time preflight against the instance.
//
// Required config keys: "api_key" (a GitLab access token) and "project" (a
// numeric project ID or a namespace path such as "group/project").
// Optional: "endpoint" (instance base URL, defaulting to
// "https://gitlab.com"), "active_states", "terminal_states",
// "handoff_state" (label names, lowercased), "user_agent",
// "query_filter" (a URL query fragment merged into opened-issue
// listings), and "issue_types" (the GitLab issue types served, "issue"
// when unset). A non-empty "query_filter" is parsed and validated against
// the adapter's reserved and allowed key sets before any network call; a
// value that fails validation blocks construction, as does an
// "issue_types" value GitLab does not define. A missing or malformed
// key, or a preflight failure (invalid token or an unreachable project),
// returns a [*domain.TrackerError] and blocks construction.
func NewGitLabAdapter(config map[string]any) (domain.TrackerAdapter, error) {
	apiKey, fault := typeutil.StringField(config, "api_key")
	if fault != nil {
		return nil, &domain.TrackerError{Kind: domain.ErrTrackerPayload, Message: fault.Error()}
	}
	if apiKey == "" {
		return nil, &domain.TrackerError{
			Kind:    domain.ErrMissingTrackerAPIKey,
			Message: "missing required config key: api_key",
		}
	}

	projectRaw, fault := typeutil.StringField(config, "project")
	if fault != nil {
		return nil, &domain.TrackerError{Kind: domain.ErrTrackerPayload, Message: fault.Error()}
	}
	project := strings.TrimSpace(projectRaw)
	if project == "" {
		return nil, &domain.TrackerError{
			Kind:    domain.ErrMissingTrackerProject,
			Message: "missing required config key: project",
		}
	}

	queryFilterRaw, fault := typeutil.StringField(config, "query_filter")
	if fault != nil {
		return nil, &domain.TrackerError{Kind: domain.ErrTrackerPayload, Message: fault.Error()}
	}
	queryFilter, err := parseQueryFilter(queryFilterRaw)
	if err != nil {
		return nil, err
	}

	types, err := parseIssueTypes(typeutil.ExtractStringSlice(config["issue_types"]))
	if err != nil {
		return nil, err
	}

	endpointRaw, fault := typeutil.StringField(config, "endpoint")
	if fault != nil {
		return nil, &domain.TrackerError{Kind: domain.ErrTrackerPayload, Message: fault.Error()}
	}
	parsedEndpoint, ok := httpkit.ResolveEndpoint(endpointRaw, defaultEndpoint)
	if !ok {
		return nil, &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: fmt.Sprintf("gitlab: tracker.endpoint %q is not a valid absolute http(s) url", parsedEndpoint.Redacted),
		}
	}
	baseURL := parsedEndpoint.Base
	if !strings.HasSuffix(baseURL, "/api/v4") {
		baseURL += "/api/v4"
	}

	initialStates, err := issuekit.TrackerStatesFromConfig(config)
	if err != nil {
		return nil, err
	}

	userAgent, fault := typeutil.StringField(config, "user_agent")
	if fault != nil {
		return nil, &domain.TrackerError{Kind: domain.ErrTrackerPayload, Message: fault.Error()}
	}
	if userAgent == "" {
		userAgent = "sortie/dev"
	}

	projectPath := url.PathEscape(project)
	client := newGitLabClient(baseURL, apiKey, userAgent)
	log := slog.Default()

	source := issuekit.NewStateSource(initialStates)
	model := issuekit.NewLabelStateModel(source, log)
	constructed := model.Snapshot()
	configuredStates := configuredStateNames(constructed.Active, constructed.Terminal, constructed.Handoff)
	stateLabelCasing, err := runPreflight(context.Background(), client, projectPath, configuredStates, log)
	if err != nil {
		return nil, err
	}

	adapter := &GitLabAdapter{
		StateSource:      source,
		client:           client,
		project:          project,
		projectPath:      projectPath,
		projectURL:       projectWebURL(parsedEndpoint.Base, project),
		model:            model,
		log:              log,
		bots:             newBotFlags(client),
		kinds:            newAuthorKinds(),
		queryFilter:      queryFilter,
		issueTypes:       types,
		stateLabelCasing: stateLabelCasing,
	}
	adapter.access = scmcore.NewWriteAccessCache(adapter.lookupWriteAccess)
	adapter.warnUnresolvedFilterLabels(context.Background())
	return adapter, nil
}

// ProjectURL returns the web address of the configured project.
func (a *GitLabAdapter) ProjectURL() string {
	return a.projectURL
}

// projectWebURL returns the project's page under the instance's web base. A
// numeric project id has no path to name, so it uses the instance's
// /projects/<id> route, which GitLab resolves to the project's page.
func projectWebURL(endpointBase, project string) string {
	webBase := strings.TrimSuffix(endpointBase, "/api/v4")
	if isAllASCIIDigits(project) {
		return webBase + "/projects/" + project
	}
	return webBase + "/" + project
}

// configuredStateNames returns the union of activeStates, terminalStates,
// and a non-empty handoffState, in that order, for the preflight's
// label-catalog resolution. Callers already lowercase every element.
func configuredStateNames(activeStates, terminalStates []string, handoffState string) []string {
	names := make([]string, 0, len(activeStates)+len(terminalStates)+1)
	names = append(names, activeStates...)
	names = append(names, terminalStates...)
	if handoffState != "" {
		names = append(names, handoffState)
	}
	return names
}

// storedStateLabel returns the casing the project stores for the lowercased
// state label. A label the construction-time casing map lacks, such as one a
// reload added, is resolved against a fresh catalog read.
func (a *GitLabAdapter) storedStateLabel(ctx context.Context, lowered string) string {
	if casing, ok := a.stateLabelCasing[lowered]; ok {
		return casing
	}
	return catalogCasing(ctx, a.client, a.projectPath, a.log, lowered)
}

func (a *GitLabAdapter) readProjectLabelNames(ctx context.Context) ([]string, error) {
	catalog, err := fetchProjectLabels(ctx, a.client, a.projectPath, a.log)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(catalog))
	for i, label := range catalog {
		names[i] = label.Name
	}
	return names, nil
}

// warnUnresolvedFilterLabels warns once for each distinct label name in
// the configured query_filter that no project or group label matches by
// exact, case-sensitive comparison. GitLab reserves "none" and "any" as
// wildcards on the non-negated labels parameter, so a segment naming one
// of those is skipped there and compared under not[labels], where GitLab
// treats it as a literal name. A name repeated across several segments,
// for example a comma-separated duplicate or an array key carrying the
// same value twice, still produces exactly one WARN; the negated and
// non-negated forms are distinct names for this purpose, so the same
// text under labels and under not[labels] each warn once, distinguished
// in the log record by a "negated" attribute.
//
// It returns without reading the label catalog when the filter names no
// label, and never fails construction: a catalog read failure is logged
// at WARN and the method returns.
func (a *GitLabAdapter) warnUnresolvedFilterLabels(ctx context.Context) {
	type labelsKey struct {
		raw     string
		negated bool
	}
	var keys []labelsKey
	for key := range a.queryFilter {
		canonical, negated, ok := classifyFilterKey(key)
		if ok && canonical == "labels" {
			keys = append(keys, labelsKey{raw: key, negated: negated})
		}
	}
	if len(keys) == 0 {
		return
	}

	catalog, err := fetchProjectLabels(ctx, a.client, a.projectPath, a.log)
	if err != nil {
		a.log.Warn("gitlab query_filter labels catalog unavailable; label names were not validated",
			slog.Any("error", err))
		return
	}
	known := make(map[string]struct{}, len(catalog))
	for _, l := range catalog {
		known[l.Name] = struct{}{}
	}

	type warnedName struct {
		name    string
		negated bool
	}
	warned := make(map[warnedName]struct{})
	for _, k := range keys {
		for _, segment := range filterValueSegments(a.queryFilter[k.raw]) {
			if !k.negated {
				switch strings.ToLower(segment) {
				case "none", "any":
					continue
				}
			}
			if _, ok := known[segment]; ok {
				continue
			}
			name := warnedName{name: segment, negated: k.negated}
			if _, ok := warned[name]; ok {
				continue
			}
			warned[name] = struct{}{}
			a.log.Warn("gitlab query_filter names a label absent from the project catalog",
				slog.String("label", segment), slog.Bool("negated", k.negated))
		}
	}
}

// SetMetrics configures the metrics recorder for tracker API call
// instrumentation. When not called or called with nil, the adapter
// operates without recording metrics. Safe to call before any adapter
// operations. Not safe to call concurrently with adapter operations.
func (a *GitLabAdapter) SetMetrics(m domain.Metrics) {
	a.metrics = m
}

// paginateIssues fetches every page of an issue-array route through the
// Link-header paginator and returns the accumulated raw issues. An absent
// Link header, or a final page carrying no rel="next", is the normal end
// of results, never a missing-cursor error, because GitLab exposes no
// cursor the adapter carries itself.
//
// A decode failure returns [domain.ErrTrackerPayload].
func (a *GitLabAdapter) paginateIssues(ctx context.Context, path string, params url.Values) ([]gitlabIssue, error) {
	paginator := httpkit.NewLinkPaginator(a.client, path, params, func(body []byte) ([]gitlabIssue, error) {
		var raw []gitlabIssue
		if err := json.Unmarshal(body, &raw); err != nil {
			return nil, &domain.TrackerError{
				Kind:    domain.ErrTrackerPayload,
				Message: "failed to parse issues response",
				Err:     err,
			}
		}
		return raw, nil
	}, httpkit.PaginatorOptions{
		MaxPages: maxPages,
		OnLimitReached: func(limit int) {
			a.log.Warn("pagination limit reached",
				slog.Int("max_pages", limit),
				slog.String("endpoint", path))
		},
	})

	return paginator.All(ctx)
}

// paginateNotes fetches every page of a notes-array route through the
// Link-header paginator and returns the accumulated raw notes. Unlike the
// Gitea comments route, the GitLab notes route paginates and must be
// routed through the paginator.
//
// A non-nil stop ends the walk after the first page it returns true for,
// that page's notes included. A decode failure returns
// [domain.ErrTrackerPayload].
func (a *GitLabAdapter) paginateNotes(ctx context.Context, path string, params url.Values, stop func(page []gitlabNote) bool) ([]gitlabNote, error) {
	paginator := httpkit.NewLinkPaginator(a.client, path, params, func(body []byte) ([]gitlabNote, error) {
		var raw []gitlabNote
		if err := json.Unmarshal(body, &raw); err != nil {
			return nil, &domain.TrackerError{
				Kind:    domain.ErrTrackerPayload,
				Message: "failed to parse notes response",
				Err:     err,
			}
		}
		return raw, nil
	}, httpkit.PaginatorOptions{
		MaxPages: maxPages,
		OnLimitReached: func(limit int) {
			a.log.Warn("pagination limit reached",
				slog.Int("max_pages", limit),
				slog.String("endpoint", path))
		},
	})
	paginator.StopWhen(stop)

	return paginator.All(ctx)
}

// parseIID parses raw as the shared identifier guard used identically by
// the single-fetch, comment-fetch, and batch paths. It trims surrounding
// whitespace, then accepts only a base-10, unsigned, non-fractional,
// non-zero-padded positive integer; a bare "0" is rejected as well,
// because no issue has iid 0. It issues no request; callers must check ok
// before building a request path.
func parseIID(raw string) (int, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	if trimmed[0] == '0' && len(trimmed) > 1 {
		return 0, false
	}
	for _, r := range trimmed {
		if r < '0' || r > '9' {
			return 0, false
		}
	}

	n, err := strconv.Atoi(trimmed)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// listIssues paginates the issue-list route for the given native state and
// returns every issue with its state derived under s, the states that read
// no state included. Comments is nil on every returned issue.
//
// The route filters by one issue_type value only, so each served type is
// listed on its own, filtered server-side, and several listings are merged
// oldest-first. Filtering several types client-side out of one unfiltered
// listing would let unserved items fill the page cap and hide newer served
// ones behind it.
//
// State filtering stays client-side: the configured state labels are
// never pushed into the labels query parameter, whose AND semantics and
// lack of an OR filter make it unusable for correctness-critical
// filtering. When applyFilter is true and a tracker.query_filter is
// configured, its parameters replace the adapter's own value for any
// matching key before the request is issued; when applyFilter is false
// the request carries only the adapter-owned parameters.
func (a *GitLabAdapter) listIssues(ctx context.Context, s issuekit.LabelStates, nativeState string, applyFilter bool) ([]domain.Issue, error) {
	path := "/projects/" + a.projectPath + "/issues"
	types := a.issueTypes.ordered()
	var out []domain.Issue
	for _, issueType := range types {
		params := url.Values{
			"state":      {nativeState},
			"issue_type": {issueType},
			"scope":      {"all"},
			"per_page":   {"100"},
			"order_by":   {"created_at"},
			"sort":       {"asc"},
		}
		if applyFilter && len(a.queryFilter) > 0 {
			for key, vals := range a.queryFilter {
				params[key] = slices.Clone(vals)
			}
		}

		raw, err := a.paginateIssues(ctx, path, params)
		if err != nil {
			return nil, err
		}
		for _, gi := range raw {
			if !a.issueTypes.serves(gi.IssueType) {
				continue
			}
			out = append(out, normalizeIssue(gi, a.project, a.model, s))
		}
	}
	if out == nil {
		out = []domain.Issue{}
	}
	if len(types) > 1 {
		slices.SortStableFunc(out, compareCreated)
	}
	return out, nil
}

// compareCreated orders two issues oldest-first by their created_at
// timestamps, falling back to the text when either fails to parse.
func compareCreated(x, y domain.Issue) int {
	tx, errX := time.Parse(time.RFC3339Nano, x.CreatedAt)
	ty, errY := time.Parse(time.RFC3339Nano, y.CreatedAt)
	if errX != nil || errY != nil {
		return cmp.Compare(x.CreatedAt, y.CreatedAt)
	}
	return tx.Compare(ty)
}

func keepStates(issues []domain.Issue, states map[string]bool) []domain.Issue {
	kept := make([]domain.Issue, 0, len(issues))
	for _, issue := range issues {
		if issue.State != "" && states[issue.State] {
			kept = append(kept, issue)
		}
	}
	return kept
}

// FetchCandidateIssues returns opened issues whose derived state is in the
// configured active states, oldest-first as ordered by the server, with
// Comments nil on every returned issue. An opened issue carrying no state
// label is not a candidate. It returns an empty slice with no request when
// the active states are empty.
func (a *GitLabAdapter) FetchCandidateIssues(ctx context.Context) ([]domain.Issue, error) {
	issues := make([]domain.Issue, 0)
	err := trackermetrics.Track(a.metrics, "fetch_candidates", func() error {
		states := a.model.Snapshot()
		if len(states.Active) == 0 {
			return nil
		}
		a.model.CheckActiveLabels(ctx, states, a.readProjectLabelNames)

		open, fetchErr := a.listIssues(ctx, states, "opened", true)
		if fetchErr != nil {
			return fetchErr
		}
		issues = a.model.Candidates(states, open)
		return nil
	})
	return issues, err
}

// FetchIssuesByStates returns issues whose derived state is in the
// requested set. It returns an empty slice with no request when states is
// empty.
//
// The requested states are partitioned by whether they are terminal: the
// opened listing runs when any requested state is non-terminal, and the
// closed listing runs when any requested state is terminal. Every opened
// result precedes every closed result, and no merge sort is applied. This
// method has no production caller; it exists to satisfy
// [domain.TrackerAdapter].
func (a *GitLabAdapter) FetchIssuesByStates(ctx context.Context, states []string) ([]domain.Issue, error) {
	if len(states) == 0 {
		return []domain.Issue{}, nil
	}

	requested := make(map[string]bool, len(states))
	for _, s := range states {
		requested[strings.ToLower(s)] = true
	}

	snapshot := a.model.Snapshot()
	terminalSet := make(map[string]bool, len(snapshot.Terminal))
	for _, s := range snapshot.Terminal {
		terminalSet[s] = true
	}

	needOpened := false
	needClosed := false
	for s := range requested {
		if terminalSet[s] {
			needClosed = true
		} else {
			needOpened = true
		}
	}

	issues := make([]domain.Issue, 0)
	err := trackermetrics.Track(a.metrics, "fetch_by_states", func() error {
		result := make([]domain.Issue, 0)

		if needOpened {
			opened, fetchErr := a.listIssues(ctx, snapshot, "opened", true)
			if fetchErr != nil {
				return fetchErr
			}
			result = append(result, keepStates(opened, requested)...)
		}

		if needClosed {
			closed, fetchErr := a.listIssues(ctx, snapshot, "closed", false)
			if fetchErr != nil {
				return fetchErr
			}
			result = append(result, keepStates(closed, requested)...)
		}

		issues = result
		return nil
	})
	return issues, err
}

// fetchComments returns comments for the issue identified by issueID,
// which is guarded through [parseIID] before any request is issued. A
// rejected issueID, or a 404 from the notes route, returns
// [domain.ErrTrackerNotFound].
func (a *GitLabAdapter) fetchComments(ctx context.Context, issueID string) ([]domain.Comment, error) {
	n, ok := parseIID(issueID)
	if !ok {
		return nil, &domain.TrackerError{
			Kind:    domain.ErrTrackerNotFound,
			Message: fmt.Sprintf("issue not found: %s", issueID),
		}
	}

	path := "/projects/" + a.projectPath + "/issues/" + strconv.Itoa(n) + "/notes"
	params := url.Values{
		"activity_filter": {"only_comments"},
		"sort":            {"asc"},
		"per_page":        {"100"},
	}

	raw, err := a.paginateNotes(ctx, path, params, nil)
	if err != nil {
		return nil, err
	}
	return normalizeComments(raw), nil
}

// FetchIssueCommentChanges reads the issue's comments through the notes
// route newest first by update time, down to the first page that reaches a
// note updated before since, and fills each comment's author kind through
// the per-user route.
//
// The point is the newest update time the read saw. Notes updated exactly
// at the point are returned again, so the result may hold notes that did
// not change. A note whose author has no positive id reports
// [domain.CommentAuthorUnknown]. The route's 304 answer is charged against
// the rate limit, so no conditional request is sent.
func (a *GitLabAdapter) FetchIssueCommentChanges(ctx context.Context, issueID string, since domain.CommentReadPoint) (domain.CommentChanges, error) {
	var changes domain.CommentChanges
	err := trackermetrics.Track(a.metrics, "fetch_comments", func() error {
		read, readErr := a.readCommentChanges(ctx, issueID, since)
		if readErr != nil {
			return readErr
		}
		changes = read
		return nil
	})
	return changes, err
}

func (a *GitLabAdapter) readCommentChanges(ctx context.Context, issueID string, since domain.CommentReadPoint) (domain.CommentChanges, error) {
	n, ok := parseIID(issueID)
	if !ok {
		return domain.CommentChanges{}, &domain.TrackerError{
			Kind:    domain.ErrTrackerNotFound,
			Message: fmt.Sprintf("issue not found: %s", issueID),
		}
	}

	path := "/projects/" + a.projectPath + "/issues/" + strconv.Itoa(n) + "/notes"
	params := url.Values{
		"activity_filter": {"only_comments"},
		"order_by":        {"updated_at"},
		"sort":            {"desc"},
		"per_page":        {"100"},
	}
	point := decodeCommentPoint(since)

	var stopErr error
	walked, err := a.paginateNotes(ctx, path, params, func(page []gitlabNote) bool {
		reached, err := pageReachesBefore(page, point)
		stopErr = err
		return reached || err != nil
	})
	if err != nil {
		return domain.CommentChanges{}, err
	}
	if stopErr != nil {
		return domain.CommentChanges{}, stopErr
	}

	kept, newest, err := changedNotes(walked, point)
	if err != nil {
		return domain.CommentChanges{}, err
	}
	kinds, err := a.noteAuthorKinds(ctx, kept)
	if err != nil {
		return domain.CommentChanges{}, err
	}

	// kept holds no system note, so normalizeComments maps it one to one.
	comments := normalizeComments(kept)
	for i, note := range kept {
		comments[i].AuthorKind = kinds[note.Author.ID]
	}

	next := domain.CommentReadPoint("")
	if !newest.IsZero() {
		next = domain.CommentReadPoint(newest.UTC().Format(time.RFC3339Nano))
	}
	return domain.CommentChanges{Comments: comments, Next: next}, nil
}

// decodeCommentPoint returns the instant a point names, or the zero time
// for an empty point or one this adapter did not return.
func decodeCommentPoint(since domain.CommentReadPoint) time.Time {
	point, err := time.Parse(time.RFC3339Nano, string(since))
	if err != nil {
		return time.Time{}
	}
	return point
}

// parseNoteTime accepts the forms [domain.Comment] documents for its
// timestamps, so a passed-through UpdatedAt always parses for the caller.
func parseNoteTime(text string) (time.Time, error) {
	return domain.Comment{CreatedAt: text}.CreatedTime()
}

func notePayloadError(field string, err error) error {
	return &domain.TrackerError{
		Kind:    domain.ErrTrackerPayload,
		Message: "failed to parse note " + field,
		Err:     err,
	}
}

// pageReachesBefore reports whether the page's last note, the oldest of a
// newest-first page, was updated before point. It is never true for a zero
// point.
func pageReachesBefore(page []gitlabNote, point time.Time) (bool, error) {
	if point.IsZero() || len(page) == 0 {
		return false, nil
	}
	updated, err := parseNoteTime(page[len(page)-1].UpdatedAt)
	if err != nil {
		return false, notePayloadError("updated_at", err)
	}
	return updated.Before(point), nil
}

// datedNote is a note with its parsed creation time, for ordering.
type datedNote struct {
	gitlabNote
	created time.Time
}

// changedNotes returns the walked notes updated at or after point, system
// notes excluded and each note id kept once, oldest created first with ties
// by ascending id, together with the newest update time of point and every
// walked note.
func changedNotes(walked []gitlabNote, point time.Time) ([]gitlabNote, time.Time, error) {
	newest := point
	seen := make(map[int64]struct{}, len(walked))
	dated := make([]datedNote, 0, len(walked))
	for _, note := range walked {
		updated, err := parseNoteTime(note.UpdatedAt)
		if err != nil {
			return nil, time.Time{}, notePayloadError("updated_at", err)
		}
		if updated.After(newest) {
			newest = updated
		}
		if updated.Before(point) || note.System {
			continue
		}
		if _, dup := seen[note.ID]; dup {
			continue
		}
		seen[note.ID] = struct{}{}

		created, err := parseNoteTime(note.CreatedAt)
		if err != nil {
			return nil, time.Time{}, notePayloadError("created_at", err)
		}
		dated = append(dated, datedNote{gitlabNote: note, created: created})
	}

	slices.SortFunc(dated, func(a, b datedNote) int {
		return cmp.Or(a.created.Compare(b.created), cmp.Compare(a.ID, b.ID))
	})
	kept := make([]gitlabNote, len(dated))
	for i, note := range dated {
		kept[i] = note.gitlabNote
	}
	return kept, newest, nil
}

// noteAuthorKinds resolves the kind of each distinct author with a
// positive id, in order of first appearance. A lookup failure fails the
// whole call.
func (a *GitLabAdapter) noteAuthorKinds(ctx context.Context, notes []gitlabNote) (map[int64]domain.CommentAuthorKind, error) {
	kinds := make(map[int64]domain.CommentAuthorKind)
	for _, note := range notes {
		id := note.Author.ID
		if _, done := kinds[id]; done || id <= 0 {
			continue
		}
		bot, err := a.bots.lookup(ctx, id)
		if err != nil {
			return nil, err
		}
		kinds[id] = domain.CommentAuthorPerson
		if bot {
			kinds[id] = domain.CommentAuthorBot
		}
	}
	return kinds, nil
}

// FetchIssueByID returns a fully populated issue including comments.
// issueID is the issue iid as a decimal string, guarded through
// [parseIID] before any request is issued. A rejected issueID, a missing
// iid, or an entity whose issue_type is set and not served (tracker.issue_types) returns
// [domain.ErrTrackerNotFound].
//
// Parent is always nil and BlockedBy a non-nil empty slice; no parent or
// links request is issued.
func (a *GitLabAdapter) FetchIssueByID(ctx context.Context, issueID string) (domain.Issue, error) {
	var issue domain.Issue
	err := trackermetrics.Track(a.metrics, "fetch_issue", func() error {
		n, ok := parseIID(issueID)
		if !ok {
			return &domain.TrackerError{
				Kind:    domain.ErrTrackerNotFound,
				Message: fmt.Sprintf("issue not found: %s", issueID),
			}
		}
		decimal := strconv.Itoa(n)

		path := "/projects/" + a.projectPath + "/issues/" + decimal
		body, _, getErr := a.client.Get(ctx, path, nil)
		if getErr != nil {
			if domain.IsNotFound(getErr) {
				return &domain.TrackerError{
					Kind:    domain.ErrTrackerNotFound,
					Message: fmt.Sprintf("issue not found: %s", issueID),
				}
			}
			return getErr
		}

		var gi gitlabIssue
		if err := json.Unmarshal(body, &gi); err != nil {
			return &domain.TrackerError{
				Kind:    domain.ErrTrackerPayload,
				Message: "failed to parse issue response",
				Err:     err,
			}
		}
		if !a.issueTypes.serves(gi.IssueType) {
			return &domain.TrackerError{
				Kind:    domain.ErrTrackerNotFound,
				Message: fmt.Sprintf("not an issue: %s", issueID),
			}
		}

		fetched := normalizeIssue(gi, a.project, a.model, a.model.Snapshot())

		comments, commentsErr := a.fetchComments(ctx, decimal)
		if commentsErr != nil {
			return commentsErr
		}
		fetched.Comments = comments

		issue = fetched
		return nil
	})
	return issue, err
}

// FetchIssueComments returns comments for the issue identified by
// issueID, oldest-first with system notes excluded. It returns a non-nil
// empty slice when the issue has none, and [domain.ErrTrackerNotFound]
// when issueID fails the identifier guard or the issue does not exist.
func (a *GitLabAdapter) FetchIssueComments(ctx context.Context, issueID string) ([]domain.Comment, error) {
	comments := make([]domain.Comment, 0)
	err := trackermetrics.Track(a.metrics, "fetch_comments", func() error {
		fetched, fetchErr := a.fetchComments(ctx, issueID)
		if fetchErr != nil {
			return fetchErr
		}
		comments = fetched
		return nil
	})
	return comments, err
}

// fetchStatesByIIDs returns the derived state and labels for each requested iid
// string, keyed by the requested value. It returns an empty non-nil map
// with no request when requested is empty or when every value is empty or
// unparseable.
//
// Distinct positive integers are batched into chunks of [stateBatchSize]
// through the iids[] filter. A 404 on this route signals a lost project
// and is returned rather than swallowed; an absent iid simply omits its
// key from the result.
func (a *GitLabAdapter) fetchStatesByIIDs(ctx context.Context, requested []string) (map[string]domain.IssueStateAndLabels, error) {
	if len(requested) == 0 {
		return map[string]domain.IssueStateAndLabels{}, nil
	}

	order := make([]int, 0, len(requested))
	wanted := make(map[int][]string, len(requested))
	for _, value := range requested {
		n, ok := parseIID(value)
		if !ok {
			continue
		}
		if _, seen := wanted[n]; !seen {
			order = append(order, n)
		}
		wanted[n] = append(wanted[n], value)
	}
	if len(order) == 0 {
		return map[string]domain.IssueStateAndLabels{}, nil
	}

	snapshot := a.model.Snapshot()
	reads := make(map[string]domain.IssueStateAndLabels, len(requested))
	for chunkStart := 0; chunkStart < len(order); chunkStart += stateBatchSize {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		chunk := order[chunkStart:min(chunkStart+stateBatchSize, len(order))]

		params := url.Values{
			"state":    {"all"},
			"scope":    {"all"},
			"per_page": {"100"},
		}
		for _, n := range chunk {
			params.Add("iids[]", strconv.Itoa(n))
		}

		raw, err := a.paginateIssues(ctx, "/projects/"+a.projectPath+"/issues", params)
		if err != nil {
			return nil, err
		}

		for _, gi := range raw {
			if !a.issueTypes.serves(gi.IssueType) {
				continue
			}
			keys, ok := wanted[gi.IID]
			if !ok {
				continue
			}
			read := domain.IssueStateAndLabels{
				State:  a.model.Derive(snapshot, strconv.Itoa(gi.IID), gi.Labels, gi.isClosed()),
				Labels: issuekit.NormalizeLabels(gi.Labels),
			}
			for _, key := range keys {
				reads[key] = read
			}
		}
	}

	return reads, nil
}

// FetchIssueStatesByIDs returns the derived state for each requested iid,
// keyed by the requested string. ID and Identifier are both the iid, so
// this delegates to [GitLabAdapter.fetchStatesByIIDs].
func (a *GitLabAdapter) FetchIssueStatesByIDs(ctx context.Context, issueIDs []string) (map[string]string, error) {
	var states map[string]string
	err := trackermetrics.Track(a.metrics, "fetch_states_by_ids", func() error {
		fetched, fetchErr := a.fetchStatesByIIDs(ctx, issueIDs)
		if fetchErr != nil {
			return fetchErr
		}
		states = issuekit.StatesOf(fetched)
		return nil
	})
	return states, err
}

// FetchIssueStatesAndLabelsByIDs returns the derived state and labels for
// each requested iid, keyed by the requested string. The query filter is
// not applied.
func (a *GitLabAdapter) FetchIssueStatesAndLabelsByIDs(ctx context.Context, issueIDs []string) (map[string]domain.IssueStateAndLabels, error) {
	var reads map[string]domain.IssueStateAndLabels
	err := trackermetrics.Track(a.metrics, "fetch_states_by_ids", func() error {
		fetched, fetchErr := a.fetchStatesByIIDs(ctx, issueIDs)
		if fetchErr != nil {
			return fetchErr
		}
		reads = fetched
		return nil
	})
	return reads, err
}

// FetchIssueStatesByIdentifiers returns the derived state for each
// requested iid, keyed by the requested string. ID and Identifier are
// both the iid, so this delegates to [GitLabAdapter.fetchStatesByIIDs].
func (a *GitLabAdapter) FetchIssueStatesByIdentifiers(ctx context.Context, identifiers []string) (map[string]string, error) {
	var states map[string]string
	err := trackermetrics.Track(a.metrics, "fetch_states_by_identifiers", func() error {
		fetched, fetchErr := a.fetchStatesByIIDs(ctx, identifiers)
		if fetchErr != nil {
			return fetchErr
		}
		states = issuekit.StatesOf(fetched)
		return nil
	})
	return states, err
}

// gitlabIssueUpdate is the JSON body of the one issue-update route a
// transition and a label attach both use. A zero field is omitted, which
// is what lets [GitLabAdapter.TransitionIssue] send only the fields a
// given transition actually changes. The field order matches the wire
// examples this adapter's tests assert against.
type gitlabIssueUpdate struct {
	StateEvent   string   `json:"state_event,omitempty"`
	AddLabels    []string `json:"add_labels,omitempty"`
	RemoveLabels []string `json:"remove_labels,omitempty"`
}

// TransitionIssue moves an issue to targetState by planning the label and
// open/closed writes with [issuekit.LabelStates.PlanTransition] and applying
// them in order. targetState is compared case-insensitively against the
// configured active, terminal, and handoff states; a value matching none of
// them, an empty string, or a handoff target on a closed issue returns
// [domain.ErrTrackerPayload]. issueID is guarded through [parseIID] before
// the GET; a rejected value, a missing iid, or an entity whose issue_type is
// set and not served (tracker.issue_types) returns [domain.ErrTrackerNotFound].
//
// The state labels change in one update request that adds the target and
// removes every case variant of each label being replaced, so a project
// already holding a case-duplicate label does not accumulate state labels on
// every transition; the response must carry the target and none of the stale
// labels. A close or reopen is a request of its own, because GitLab applies
// a state_event before the labels of the same request. A transition that is
// already converged issues no PUT and returns nil.
func (a *GitLabAdapter) TransitionIssue(ctx context.Context, issueID, targetState string) error {
	return trackermetrics.Track(a.metrics, "transition", func() error {
		n, ok := parseIID(issueID)
		if !ok {
			return &domain.TrackerError{
				Kind:    domain.ErrTrackerNotFound,
				Message: fmt.Sprintf("issue not found: %s", issueID),
			}
		}
		path := "/projects/" + a.projectPath + "/issues/" + strconv.Itoa(n)

		body, _, err := a.client.Get(ctx, path, nil)
		if err != nil {
			if domain.IsNotFound(err) {
				return &domain.TrackerError{
					Kind:    domain.ErrTrackerNotFound,
					Message: fmt.Sprintf("issue not found: %s", issueID),
				}
			}
			return err
		}

		var gi gitlabIssue
		if err := json.Unmarshal(body, &gi); err != nil {
			return &domain.TrackerError{
				Kind:    domain.ErrTrackerPayload,
				Message: "failed to parse issue response",
				Err:     err,
			}
		}
		if !a.issueTypes.serves(gi.IssueType) {
			return &domain.TrackerError{
				Kind:    domain.ErrTrackerNotFound,
				Message: fmt.Sprintf("not an issue: %s", issueID),
			}
		}

		plan, err := a.model.Snapshot().PlanTransition(targetState, gi.Labels, gi.isClosed())
		if err != nil {
			return err
		}
		return issuekit.ApplyTransition(ctx, plan, issuekit.TransitionOps{
			Swap:      a.swapStateLabels(path, gi.Labels, strings.ToLower(targetState)),
			SetClosed: a.setClosed(path),
		})
	})
}

// swapStateLabels returns the one label request of a transition to target.
// stored holds the labels the issue carried when it was read, which supply
// every spelling that remove_labels must name because GitLab matches names
// exactly.
func (a *GitLabAdapter) swapStateLabels(path string, stored []string, target string) func(ctx context.Context, add string, remove []string) error {
	return func(ctx context.Context, add string, remove []string) error {
		canonical := a.storedStateLabel(ctx, target)
		var update gitlabIssueUpdate
		if add != "" {
			update.AddLabels = []string{canonical}
		}
		for _, state := range remove {
			update.RemoveLabels = append(update.RemoveLabels, issuekit.LabelVariants(stored, state)...)
		}
		if slices.Contains(stored, canonical) {
			for _, variant := range issuekit.LabelVariants(stored, target) {
				if variant != canonical {
					update.RemoveLabels = append(update.RemoveLabels, variant)
				}
			}
		}

		write, err := putLabels(ctx, a.client, path, update)
		if err != nil {
			return err
		}
		after := write.After
		if !write.Reported {
			if after, err = a.readIssueLabels(ctx, path); err != nil {
				return err
			}
		}
		return confirmSwap(after, target, remove)
	}
}

func (a *GitLabAdapter) readIssueLabels(ctx context.Context, path string) ([]string, error) {
	read, err := gitlabLabelOps(a.client, a.log, a.projectPath, path, a.issueTypes).Read(ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(read))
	for i, label := range read {
		names[i] = label.Name
	}
	return names, nil
}

// confirmSwap returns [domain.ErrTrackerPayload] unless after carries target
// and none of the stale states: GitLab answers a label edit the token may not
// make with success.
func confirmSwap(after []string, target string, stale []string) error {
	if len(issuekit.LabelVariants(after, target)) == 0 {
		return &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: fmt.Sprintf("tracker accepted label %q and the issue does not carry it", target),
		}
	}
	for _, state := range stale {
		if len(issuekit.LabelVariants(after, state)) > 0 {
			return &domain.TrackerError{
				Kind:    domain.ErrTrackerPayload,
				Message: fmt.Sprintf("tracker accepted removal of label %q and the issue still carries it", state),
			}
		}
	}
	return nil
}

func (a *GitLabAdapter) setClosed(path string) func(ctx context.Context, closed bool) error {
	return func(ctx context.Context, closed bool) error {
		event := "reopen"
		if closed {
			event = "close"
		}
		payload, err := json.Marshal(gitlabIssueUpdate{StateEvent: event})
		if err != nil {
			return &domain.TrackerError{
				Kind:    domain.ErrTrackerPayload,
				Message: "failed to marshal transition payload",
				Err:     err,
			}
		}
		_, err = a.client.Send(ctx, http.MethodPut, path, bytes.NewReader(payload))
		return err
	}
}

// CommentIssue posts text verbatim as a new issue note and returns the
// created note's identity, the decimal form of its numeric id. No Markdown
// conversion, no escaping, and no truncation are applied. issueID is
// guarded through [parseIID] before any request; a rejected value or a
// missing iid returns [domain.ErrTrackerNotFound].
//
// GitLab executes a recognized slash command found at the start of a
// line in the note body as a quick action. When the body was consumed
// entirely as quick actions, GitLab creates no note and this method
// returns [domain.ErrTrackerPayload] rather than reporting a false
// success. Whenever GitLab executed one or more quick actions, whether or
// not a note was also created, the executed command keys are logged at
// WARN; the note text itself is never logged.
func (a *GitLabAdapter) CommentIssue(ctx context.Context, issueID, text string) (string, error) {
	var commentID string
	err := trackermetrics.Track(a.metrics, "comment", func() error {
		var postErr error
		commentID, postErr = a.postComment(ctx, issueID, text)
		return postErr
	})
	if err != nil {
		return "", err
	}
	return commentID, nil
}

func (a *GitLabAdapter) postComment(ctx context.Context, issueID, body string) (string, error) {
	n, ok := parseIID(issueID)
	if !ok {
		return "", &domain.TrackerError{
			Kind:    domain.ErrTrackerNotFound,
			Message: fmt.Sprintf("issue not found: %s", issueID),
		}
	}
	path := "/projects/" + a.projectPath + "/issues/" + strconv.Itoa(n) + "/notes"

	payload, err := json.Marshal(map[string]string{"body": body})
	if err != nil {
		return "", &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: "failed to marshal comment payload",
			Err:     err,
		}
	}

	respBody, err := a.client.Send(ctx, http.MethodPost, path, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}

	var created gitlabNoteCreated
	if err := json.Unmarshal(respBody, &created); err != nil {
		return "", &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: "failed to parse note-creation response",
			Err:     err,
		}
	}

	if len(created.CommandsChanges) > 0 {
		keys := make([]string, 0, len(created.CommandsChanges))
		for key := range created.CommandsChanges {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		a.log.Warn("gitlab executed quick actions in a comment body",
			slog.String("iid", strconv.Itoa(n)),
			slog.Any("commands", keys))
	}

	if created.ID == nil {
		return "", &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: fmt.Sprintf("gitlab created no note for issue %s: the comment body was consumed as quick actions", issueID),
		}
	}
	return strconv.FormatInt(*created.ID, 10), nil
}

// AddLabel attaches label to the issue, resolving its canonical stored
// casing against the project label catalog first, and confirms it against the
// issue's labels. issueID is guarded through [parseIID] before any request; a
// rejected value or a missing iid returns [domain.ErrTrackerNotFound]. A
// label with no character other than white space returns
// [domain.ErrTrackerPayload] without a request. A label with surrounding
// white space attaches its trimmed spelling and fails the confirmation, which
// compares the label as given.
//
// The catalog is read fresh on every call, never from the
// construction-time casing map, because an escalation label is not a
// tracker-config value the constructor ever saw. A catalog read failure
// does not fail the attach: the adapter logs a WARN and proceeds with the
// label as given, because a missed escalation is worse than a cosmetic
// duplicate. The label is never lowercased: GitLab resolves case
// mismatches through the catalog, and lowercasing here would itself
// create the case-variant duplicate the catalog resolution exists to
// prevent. The attach is additive and may create the label as a
// server-side side effect when it does not already exist. GitLab answers a
// label edit the token may not make with success, so a label the issue does
// not carry afterwards returns [domain.ErrTrackerPayload].
func (a *GitLabAdapter) AddLabel(ctx context.Context, issueID, label string) error {
	return trackermetrics.Track(a.metrics, "add_label", func() error {
		return a.withLabelOps(issueID, func(ops issuekit.IssueLabelOps) error {
			return issuekit.AddIssueLabel(ctx, label, ops)
		})
	})
}

// RemoveLabel removes every label of the issue that names label, ignoring
// letter case, in one request, and confirms the removal against the issue's
// labels. issueID is guarded through [parseIID] before any request; a
// rejected value, a missing iid, or an entity whose issue_type is set and not
// served (tracker.issue_types) returns [domain.ErrTrackerNotFound]. An issue that carries no
// such label receives no write. A label with no character other than white
// space returns [domain.ErrTrackerPayload] without a request, as does a label
// the issue still carries after the write.
func (a *GitLabAdapter) RemoveLabel(ctx context.Context, issueID, label string) error {
	return trackermetrics.Track(a.metrics, "remove_label", func() error {
		return a.withLabelOps(issueID, func(ops issuekit.IssueLabelOps) error {
			return issuekit.RemoveIssueLabel(ctx, label, ops)
		})
	})
}

func (a *GitLabAdapter) withLabelOps(issueID string, run func(issuekit.IssueLabelOps) error) error {
	n, ok := parseIID(issueID)
	if !ok {
		return &domain.TrackerError{
			Kind:    domain.ErrTrackerNotFound,
			Message: fmt.Sprintf("issue not found: %s", issueID),
		}
	}
	path := "/projects/" + a.projectPath + "/issues/" + strconv.Itoa(n)
	return run(gitlabLabelOps(a.client, a.log, a.projectPath, path, a.issueTypes))
}
