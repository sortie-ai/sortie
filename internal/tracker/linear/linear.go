// Package linear implements [domain.TrackerAdapter] for Linear over its single
// GraphQL endpoint. Issues are fetched with cursor pagination and normalized to
// domain types: labels lowercased, priority 0 mapped to nil and 1..4 to a
// pointer, state names preserved with original casing, branch names treated as
// opaque, and blocker refs extracted from inverse relations of type "blocks".
//
// Application errors arrive inside HTTP 200 bodies, so the adapter classifies a
// response by its errors array before the HTTP status. The constructor runs a
// credential check and a team-states preflight that validates configured state
// names and caches their canonical casing for the case-sensitive state filter.
// Registered under kind "linear" via an init function.
package linear

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/issuekit"
	"github.com/sortie-ai/sortie/internal/registry"
	"github.com/sortie-ai/sortie/internal/trackermetrics"
	"github.com/sortie-ai/sortie/internal/typeutil"
)

func init() {
	registry.Trackers.RegisterWithMeta("linear", NewLinearAdapter, registry.TrackerMeta{
		RequiresProject:       true,
		RequiresAPIKey:        true,
		ValidateTrackerConfig: validateConfig,
		BlockerSource:         registry.BlockersFromCandidates,
		IssueFields: registry.DeclareIssueFields(
			registry.IssueFieldPriorityNumber,
			registry.IssueFieldPriorityName,
			registry.IssueFieldPriorityRank,
		),
	})
}

// Compile-time interface satisfaction check.
var _ domain.TrackerAdapter = (*LinearAdapter)(nil)
var _ domain.CommentChangeReader = (*LinearAdapter)(nil)
var _ domain.ProjectLinker = (*LinearAdapter)(nil)
var _ domain.PriorityNameReader = (*LinearAdapter)(nil)

// defaultEndpoint is the Linear GraphQL endpoint used when the config omits it.
const defaultEndpoint = "https://api.linear.app/graphql"

// topLevelPageSize is the page size for top-level issue connections.
const topLevelPageSize = 50

// commentUpdateLookback is how far before a read point the change read starts
// its update-time filter. Linear stamps updatedAt before the comment is
// committed, so a comment stamped before the point can still commit after the
// read that produced it.
const commentUpdateLookback = 30 * time.Second

// stateBatchChunkSize is the maximum number of ids or numbers per state-batch
// request.
const stateBatchChunkSize = 50

// LinearAdapter implements [domain.TrackerAdapter] against Linear. All fields
// except metrics and the state source are set once at construction and never
// mutated, so the adapter is safe for concurrent use.
type LinearAdapter struct {
	*issuekit.StateSource
	client      graphQLClient
	project     string
	projectURL  string // team page from the preflight; "" when absent
	queryFilter map[string]any
	casingCache map[string]string
	log         *slog.Logger
	metrics     domain.Metrics
}

// NewLinearAdapter creates a [LinearAdapter] from adapter configuration.
//
// Required config keys: "api_key" and "project" (the Linear team key).
// Optional: "endpoint" (defaults to the Linear GraphQL URL; a present value
// that does not parse to an absolute http(s) URL with a host returns a
// [*domain.TrackerError] of kind [domain.ErrTrackerPayload]), "active_states",
// "terminal_states", and "handoff_state". The constructor runs a credential
// check and a team-states preflight; a missing key or project, an invalid key,
// an unknown team, or a configured state name absent from the team returns a
// [*domain.TrackerError] and blocks construction.
func NewLinearAdapter(config map[string]any) (domain.TrackerAdapter, error) {
	endpointRaw, fault := typeutil.StringField(config, "endpoint")
	if fault != nil {
		return nil, &domain.TrackerError{Kind: domain.ErrTrackerPayload, Message: fault.Error()}
	}
	endpoint, redactedEndpoint, endpointOK := resolveEndpoint(endpointRaw)
	if !endpointOK {
		return nil, &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: fmt.Sprintf("linear: endpoint %q is not a valid absolute http(s) url", redactedEndpoint),
		}
	}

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

	project, fault := typeutil.StringField(config, "project")
	if fault != nil {
		return nil, &domain.TrackerError{Kind: domain.ErrTrackerPayload, Message: fault.Error()}
	}
	if project == "" {
		return nil, &domain.TrackerError{
			Kind:    domain.ErrMissingTrackerProject,
			Message: "missing required config key: project",
		}
	}

	states, err := issuekit.TrackerStatesFromConfig(config)
	if err != nil {
		return nil, err
	}

	rawQueryFilter, fault := typeutil.StringField(config, "query_filter")
	if fault != nil {
		return nil, &domain.TrackerError{Kind: domain.ErrTrackerPayload, Message: fault.Error()}
	}
	queryFilter, err := parseQueryFilter(rawQueryFilter)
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

	client := newLinearClient(endpoint, apiKey, userAgent)
	return newAdapter(client, project, states, queryFilter, slog.Default())
}

// newAdapter runs the preflight through client and assembles the adapter with
// the team-state casing cache. It is the seam shared by the production
// constructor and offline tests.
func newAdapter(client graphQLClient, project string, states domain.TrackerStates, queryFilter map[string]any, log *slog.Logger) (domain.TrackerAdapter, error) {
	casingCache, projectURL, err := runPreflight(context.Background(), client, project, states.Active, states.Terminal, states.Handoff, log)
	if err != nil {
		return nil, err
	}

	return &LinearAdapter{
		StateSource: issuekit.NewStateSource(states),
		client:      client,
		project:     project,
		projectURL:  projectURL,
		queryFilter: queryFilter,
		casingCache: casingCache,
		log:         log,
	}, nil
}

// ProjectURL returns the web address of the configured team, or "" when the
// team response names no workspace.
func (a *LinearAdapter) ProjectURL() string {
	return a.projectURL
}

// parseQueryFilter decodes the operator-supplied query_filter into an
// IssueFilter fragment. It returns nil with a nil error when raw is empty.
//
// A value that does not parse as JSON, parses as a non-object, or carries a
// top-level reserved key returns a [*domain.TrackerError] of kind
// [domain.ErrTrackerPayload]. The reserved-key check inspects "team" before
// "state" so a fragment naming both always reports "team", keeping the error
// message stable. The returned map is stored and merged into the fetch filter,
// so the value travels in the GraphQL variables object, never the query text.
func parseQueryFilter(raw string) (map[string]any, error) {
	if raw == "" {
		return nil, nil
	}

	var decoded any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return nil, &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: fmt.Sprintf("linear: tracker.query_filter is not valid json: %v", err),
		}
	}

	filter, ok := decoded.(map[string]any)
	if !ok {
		return nil, &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: "linear: tracker.query_filter must be a json object",
		}
	}

	for _, reserved := range []string{"team", "state"} {
		if _, present := filter[reserved]; present {
			return nil, &domain.TrackerError{
				Kind:    domain.ErrTrackerPayload,
				Message: fmt.Sprintf("linear: tracker.query_filter must not contain a reserved key %q", reserved),
			}
		}
	}

	return filter, nil
}

// canonicalize maps each configured name to its canonical casing from the
// preflight cache. Names absent from the cache pass through unchanged; the
// preflight has already rejected such configurations.
func canonicalize(names []string, casingCache map[string]string) []string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = canonicalOne(name, casingCache)
	}
	return out
}

// canonicalOne returns the canonical casing of name, or name unchanged when it
// is empty or absent from the cache.
func canonicalOne(name string, casingCache map[string]string) string {
	if name == "" {
		return ""
	}
	if canonical, ok := casingCache[strings.ToLower(name)]; ok {
		return canonical
	}
	return name
}

// SetMetrics configures the metrics recorder for tracker API call
// instrumentation. When not called or called with nil, the adapter operates
// without recording metrics. Not safe to call concurrently with adapter
// operations.
func (a *LinearAdapter) SetMetrics(m domain.Metrics) {
	a.metrics = m
}

// FetchCandidateIssues returns issues in the configured active states for the
// configured team, paginated to exhaustion in server order. Comments are nil on
// every returned issue. An empty active list returns no issue and sends no
// request.
func (a *LinearAdapter) FetchCandidateIssues(ctx context.Context) ([]domain.Issue, error) {
	active := a.TrackerStates().Active
	if len(active) == 0 {
		return []domain.Issue{}, nil
	}

	issues := make([]domain.Issue, 0)
	err := trackermetrics.Track(a.metrics, "fetch_candidates", func() error {
		fetched, fetchErr := a.fetchIssues(ctx, queryCandidateIssues, canonicalize(active, a.casingCache))
		if fetchErr != nil {
			return fetchErr
		}
		issues = fetched
		return nil
	})
	return issues, err
}

// PriorityNames returns Linear's fixed priority names, most urgent first.
func (a *LinearAdapter) PriorityNames(_ context.Context) ([]string, error) {
	return slices.Clone(priorityNames), nil
}

// FetchIssuesByStates returns issues in the specified states for the configured
// team. It returns immediately with an empty slice when states is empty. State
// names are canonical-cased through the preflight cache.
func (a *LinearAdapter) FetchIssuesByStates(ctx context.Context, states []string) ([]domain.Issue, error) {
	if len(states) == 0 {
		return []domain.Issue{}, nil
	}

	issues := make([]domain.Issue, 0)
	err := trackermetrics.Track(a.metrics, "fetch_by_states", func() error {
		fetched, fetchErr := a.fetchIssues(ctx, queryIssuesByStates, canonicalize(states, a.casingCache))
		if fetchErr != nil {
			return fetchErr
		}
		issues = fetched
		return nil
	})
	return issues, err
}

// buildFetchFilter constructs the IssueFilter object for a single fetch from the
// configured team, the supplied states, and the operator filter.
//
// It allocates a fresh map on every call and never writes into operatorFilter,
// so concurrent fetches do not share or rewrite the stored fragment. The team
// and state constraints are always set by the adapter; the reserved-key guard in
// [parseQueryFilter] guarantees operatorFilter cannot overwrite them, and the
// shallow copy leaves nested operator objects intact because Linear ANDs sibling
// IssueFilter fields.
func buildFetchFilter(teamKey string, states []string, operatorFilter map[string]any) map[string]any {
	filter := map[string]any{
		"team":  map[string]any{"key": map[string]any{"eq": teamKey}},
		"state": map[string]any{"name": map[string]any{"in": states}},
	}
	maps.Copy(filter, operatorFilter)
	return filter
}

// fetchIssues paginates the issues connection for the given query and states,
// normalizing each node with Comments left nil.
func (a *LinearAdapter) fetchIssues(ctx context.Context, query string, states []string) ([]domain.Issue, error) {
	variables := map[string]any{
		"filter": buildFetchFilter(a.project, states, a.queryFilter),
		"first":  topLevelPageSize,
	}

	nodes, err := paginate(ctx, a.client, query, variables, decodeIssuesPage, a.log)
	if err != nil {
		return nil, err
	}

	issues := make([]domain.Issue, 0, len(nodes))
	for i := range nodes {
		if err := a.completeLabels(ctx, &nodes[i]); err != nil {
			return nil, err
		}
		issue := normalizeIssue(nodes[i], a.log)
		issue.Comments = nil
		issues = append(issues, issue)
	}
	return issues, nil
}

// FetchIssueByID returns a fully populated issue including all comments. The
// issueID is a UUID or human identifier, passed verbatim. A nonexistent issue
// returns a [*domain.TrackerError] of kind [domain.ErrTrackerNotFound].
func (a *LinearAdapter) FetchIssueByID(ctx context.Context, issueID string) (domain.Issue, error) {
	var issue domain.Issue
	err := trackermetrics.Track(a.metrics, "fetch_issue", func() error {
		body, headers, execErr := a.client.Execute(ctx, queryIssueByID, map[string]any{"id": issueID})
		if execErr != nil {
			return execErr
		}
		recordRateLimit(headers, a.log)

		var resp graphQLResponse[issueByIDData]
		if err := unmarshal(body, &resp); err != nil {
			return err
		}
		if classified := classifyGraphQLErrors(resp.Errors); classified != nil {
			return classified
		}
		if resp.Data.Issue == nil {
			return &domain.TrackerError{
				Kind:    domain.ErrTrackerNotFound,
				Message: fmt.Sprintf("issue not found: %s", issueID),
			}
		}

		if labelErr := a.completeLabels(ctx, resp.Data.Issue); labelErr != nil {
			return labelErr
		}
		fetched := normalizeIssue(*resp.Data.Issue, a.log)
		comments, commentErr := a.collectComments(ctx, issueID, resp.Data.Issue.Comments)
		if commentErr != nil {
			return commentErr
		}
		fetched.Comments = comments
		issue = fetched
		return nil
	})
	return issue, err
}

// completeLabels fetches the labels of node beyond the nested first page, so
// the issue carries every label the tracker holds. A next page reported
// without an end cursor returns [domain.ErrTrackerMissingCursor] and sends no
// request.
func (a *LinearAdapter) completeLabels(ctx context.Context, node *linearIssue) error {
	conn := &node.Labels
	if !conn.PageInfo.HasNextPage {
		return nil
	}
	if conn.PageInfo.EndCursor == "" {
		return &domain.TrackerError{
			Kind:    domain.ErrTrackerMissingCursor,
			Message: "linear graphql: next label page reported without an end cursor",
		}
	}

	variables := map[string]any{
		"id":    node.ID,
		"first": topLevelPageSize,
		"after": conn.PageInfo.EndCursor,
	}
	rest, err := paginate(ctx, a.client, queryIssueLabels, variables, decodeIssueLabelsPage, a.log)
	if err != nil {
		return err
	}
	for _, label := range rest {
		conn.Nodes = append(conn.Nodes, linearLabel{Name: label.Name})
	}
	conn.PageInfo = linearPageInfo{}
	return nil
}

// collectComments merges the inline first comment page with all continuation
// pages and returns the merged set sorted ascending by creation time. The
// inline connection is nil when the by-id query did not select comments.
func (a *LinearAdapter) collectComments(ctx context.Context, issueID string, inline *linearCommentConn) ([]domain.Comment, error) {
	nodes := make([]linearComment, 0)
	if inline != nil {
		nodes = append(nodes, inline.Nodes...)
	}

	if inline != nil && inline.PageInfo.HasNextPage {
		if inline.PageInfo.EndCursor == "" {
			return nil, &domain.TrackerError{
				Kind:    domain.ErrTrackerMissingCursor,
				Message: "linear graphql: next comment page reported without an end cursor",
			}
		}
		variables := map[string]any{
			"id":    issueID,
			"first": topLevelPageSize,
			"after": inline.PageInfo.EndCursor,
		}
		rest, err := paginate(ctx, a.client, queryIssueComments, variables, decodeCommentsPage, a.log)
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, rest...)
	}

	comments := normalizeComments(nodes)
	sortCommentsByCreatedAt(comments)
	return comments, nil
}

// FetchIssueComments returns all comments for an issue sorted ascending by
// creation time. It returns an empty non-nil slice when no comments exist and a
// [*domain.TrackerError] of kind [domain.ErrTrackerNotFound] when the issue does
// not exist.
func (a *LinearAdapter) FetchIssueComments(ctx context.Context, issueID string) ([]domain.Comment, error) {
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

// fetchComments walks every comment page and returns the comments sorted
// ascending by creation time.
func (a *LinearAdapter) fetchComments(ctx context.Context, issueID string) ([]domain.Comment, error) {
	variables := map[string]any{
		"id":    issueID,
		"first": topLevelPageSize,
	}
	nodes, err := paginate(ctx, a.client, queryIssueComments, variables, decodeCommentsPage, a.log)
	if err != nil {
		return nil, err
	}
	comments := normalizeComments(nodes)
	sortCommentsByCreatedAt(comments)
	return comments, nil
}

// FetchIssueCommentChanges returns the comments updated at or after the
// instant since names, minus a short lookback, with a point naming the newest
// update time seen. Comments updated at the point's instant are read again;
// an empty or undecodable since reads every comment.
func (a *LinearAdapter) FetchIssueCommentChanges(ctx context.Context, issueID string, since domain.CommentReadPoint) (domain.CommentChanges, error) {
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

func (a *LinearAdapter) readCommentChanges(ctx context.Context, issueID string, since domain.CommentReadPoint) (domain.CommentChanges, error) {
	point := decodeCommentPoint(since)

	var comments []domain.Comment
	var err error
	if point.IsZero() {
		comments, err = a.fetchComments(ctx, issueID)
	} else {
		comments, err = a.fetchCommentsUpdatedSince(ctx, issueID, point.Add(-commentUpdateLookback))
	}
	if err != nil {
		return domain.CommentChanges{}, err
	}

	newest := point
	for _, comment := range comments {
		updated, parseErr := comment.UpdatedTime()
		if parseErr != nil {
			return domain.CommentChanges{}, &domain.TrackerError{
				Kind:    domain.ErrTrackerPayload,
				Message: fmt.Sprintf("linear graphql: comment %s has an unparseable updatedAt", comment.ID),
				Err:     parseErr,
			}
		}
		if updated.After(newest) {
			newest = updated
		}
	}

	next := domain.CommentReadPoint("")
	if !newest.IsZero() {
		next = domain.CommentReadPoint(newest.UTC().Format(time.RFC3339Nano))
	}
	return domain.CommentChanges{Comments: comments, Next: next}, nil
}

// fetchCommentsUpdatedSince walks the comments updated at or after from and
// returns them sorted ascending by creation time.
func (a *LinearAdapter) fetchCommentsUpdatedSince(ctx context.Context, issueID string, from time.Time) ([]domain.Comment, error) {
	variables := map[string]any{
		"id":     issueID,
		"first":  topLevelPageSize,
		"filter": map[string]any{"updatedAt": map[string]any{"gte": from.UTC().Format(time.RFC3339Nano)}},
	}
	nodes, err := paginate(ctx, a.client, queryIssueCommentChanges, variables, decodeCommentsPage, a.log)
	if err != nil {
		return nil, err
	}
	comments := normalizeComments(nodes)
	sortCommentsByCreatedAt(comments)
	return comments, nil
}

// decodeCommentPoint returns the instant a point names, or the zero time when
// the point is empty or not in the form a read produces.
func decodeCommentPoint(since domain.CommentReadPoint) time.Time {
	point, err := time.Parse(time.RFC3339Nano, string(since))
	if err != nil {
		return time.Time{}
	}
	return point
}

// FetchIssueStatesByIDs returns the current state for each requested UUID,
// keyed by id. It returns an empty map with no API call when issueIDs is empty.
// Issues absent from the response are omitted from the result.
func (a *LinearAdapter) FetchIssueStatesByIDs(ctx context.Context, issueIDs []string) (map[string]string, error) {
	if len(issueIDs) == 0 {
		return map[string]string{}, nil
	}

	states := map[string]string{}
	err := trackermetrics.Track(a.metrics, "fetch_states_by_ids", func() error {
		for start := 0; start < len(issueIDs); start += stateBatchChunkSize {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			end := min(start+stateBatchChunkSize, len(issueIDs))
			chunk := issueIDs[start:end]

			nodes, fetchErr := a.fetchStateBatch(ctx, queryIssueStatesByIDs, map[string]any{
				"ids":   chunk,
				"first": len(chunk),
			})
			if fetchErr != nil {
				return fetchErr
			}
			for _, node := range nodes {
				states[node.ID] = node.State.Name
			}
		}
		return nil
	})
	return states, err
}

// FetchIssueStatesAndLabelsByIDs returns the current state and every label for
// each requested UUID, keyed by id. It returns an empty map with no API call
// when issueIDs is empty. Issues absent from the response are omitted. Labels
// beyond the first page cost further requests; a label page reported without
// an end cursor fails the call with [domain.ErrTrackerMissingCursor].
func (a *LinearAdapter) FetchIssueStatesAndLabelsByIDs(ctx context.Context, issueIDs []string) (map[string]domain.IssueStateAndLabels, error) {
	if len(issueIDs) == 0 {
		return map[string]domain.IssueStateAndLabels{}, nil
	}

	reads := map[string]domain.IssueStateAndLabels{}
	err := trackermetrics.Track(a.metrics, "fetch_states_by_ids", func() error {
		for start := 0; start < len(issueIDs); start += stateBatchChunkSize {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			end := min(start+stateBatchChunkSize, len(issueIDs))
			chunk := issueIDs[start:end]

			nodes, fetchErr := a.fetchStateAndLabelBatch(ctx, map[string]any{
				"ids":   chunk,
				"first": len(chunk),
			})
			if fetchErr != nil {
				return fetchErr
			}
			for i := range nodes {
				if labelErr := a.completeLabels(ctx, &nodes[i]); labelErr != nil {
					return labelErr
				}
				labels := make([]string, 0, len(nodes[i].Labels.Nodes))
				for _, label := range nodes[i].Labels.Nodes {
					labels = append(labels, label.Name)
				}
				reads[nodes[i].ID] = domain.IssueStateAndLabels{
					State:  nodes[i].State.Name,
					Labels: issuekit.NormalizeLabels(labels),
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return reads, nil
}

// FetchIssueStatesByIdentifiers returns the current state for each requested
// human identifier, keyed by identifier. It returns an empty map with no API
// call when identifiers is empty. Each identifier is split into its team key
// and number on the last hyphen; an identifier whose trailing part is not an
// integer is skipped. Issues absent from the response are omitted.
func (a *LinearAdapter) FetchIssueStatesByIdentifiers(ctx context.Context, identifiers []string) (map[string]string, error) {
	if len(identifiers) == 0 {
		return map[string]string{}, nil
	}

	numbers := extractNumbers(identifiers)
	if len(numbers) == 0 {
		return map[string]string{}, nil
	}

	states := map[string]string{}
	err := trackermetrics.Track(a.metrics, "fetch_states_by_identifiers", func() error {
		for start := 0; start < len(numbers); start += stateBatchChunkSize {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			end := min(start+stateBatchChunkSize, len(numbers))
			chunk := numbers[start:end]

			nodes, fetchErr := a.fetchStateBatch(ctx, queryIssueStatesByNumbers, map[string]any{
				"teamKey": a.project,
				"numbers": chunk,
				"first":   len(chunk),
			})
			if fetchErr != nil {
				return fetchErr
			}
			for _, node := range nodes {
				states[node.Identifier] = node.State.Name
			}
		}
		return nil
	})
	return states, err
}

// fetchStateBatch runs a single state-batch query and returns its nodes.
func (a *LinearAdapter) fetchStateBatch(ctx context.Context, query string, variables map[string]any) ([]stateBatchIssue, error) {
	body, headers, err := a.client.Execute(ctx, query, variables)
	if err != nil {
		return nil, err
	}
	recordRateLimit(headers, a.log)

	var resp graphQLResponse[stateBatchData]
	if err := unmarshal(body, &resp); err != nil {
		return nil, err
	}
	if classified := classifyGraphQLErrors(resp.Errors); classified != nil {
		return nil, classified
	}
	return resp.Data.Issues.Nodes, nil
}

// fetchStateAndLabelBatch runs a single state-and-label batch query and returns
// its nodes with only the first page of labels.
func (a *LinearAdapter) fetchStateAndLabelBatch(ctx context.Context, variables map[string]any) ([]linearIssue, error) {
	body, headers, err := a.client.Execute(ctx, queryIssueStatesAndLabelsByIDs, variables)
	if err != nil {
		return nil, err
	}
	recordRateLimit(headers, a.log)

	var resp graphQLResponse[issuesData]
	if err := unmarshal(body, &resp); err != nil {
		return nil, err
	}
	if classified := classifyGraphQLErrors(resp.Errors); classified != nil {
		return nil, classified
	}
	return resp.Data.Issues.Nodes, nil
}

// mutationDecoder extracts the errors array and the payload success boolean
// from a mutation response body, returning a payload error only on JSON
// unmarshal failure. It leaves the result policy to [runMutation].
type mutationDecoder func(body []byte) (errs []graphQLError, success bool, err error)

// runMutation submits a mutation and applies the per-mutation result policy. A
// non-empty errors array is a failure regardless of the payload success value;
// an empty errors array with success false maps to [domain.ErrTrackerAPI]. It
// reuses the read-path transport, rate-limit recorder, and classifier, and does
// not record metrics, so a public method that wraps it in
// [trackermetrics.Track] emits one sample per logical write.
func runMutation(ctx context.Context, client graphQLClient, log *slog.Logger, query string, variables map[string]any, decode mutationDecoder) error {
	body, headers, err := client.Execute(ctx, query, variables)
	if err != nil {
		return err
	}
	recordRateLimit(headers, log)

	errs, success, err := decode(body)
	if err != nil {
		return err
	}
	if classified := classifyGraphQLErrors(errs); classified != nil {
		return classified
	}
	if !success {
		return &domain.TrackerError{
			Kind:    domain.ErrTrackerAPI,
			Message: "linear graphql: mutation returned success: false",
		}
	}
	return nil
}

// decodeIssueUpdateSuccess decodes the transition issueUpdate mutation
// response.
func decodeIssueUpdateSuccess(body []byte) ([]graphQLError, bool, error) {
	var resp graphQLResponse[issueUpdateData]
	if err := unmarshal(body, &resp); err != nil {
		return nil, false, err
	}
	return resp.Errors, resp.Data.IssueUpdate.Success, nil
}

// TransitionIssue moves an issue to the workflow state named targetState. It
// resolves the state name to a team-scoped UUID with a case-insensitive filter,
// then applies it; issueID and targetState are passed verbatim.
//
// A missing issue returns [domain.ErrTrackerNotFound]; a name that matches no
// workflow state in the issue's team returns [domain.ErrTrackerPayload].
func (a *LinearAdapter) TransitionIssue(ctx context.Context, issueID, targetState string) error {
	return trackermetrics.Track(a.metrics, "transition", func() error {
		body, headers, execErr := a.client.Execute(ctx, queryResolveStateID, map[string]any{
			"issueId":   issueID,
			"stateName": targetState,
		})
		if execErr != nil {
			return execErr
		}
		recordRateLimit(headers, a.log)

		var resp graphQLResponse[stateResolveData]
		if err := unmarshal(body, &resp); err != nil {
			return err
		}
		if classified := classifyGraphQLErrors(resp.Errors); classified != nil {
			return classified
		}
		if resp.Data.Issue == nil {
			return &domain.TrackerError{
				Kind:    domain.ErrTrackerNotFound,
				Message: fmt.Sprintf("issue not found: %s", issueID),
			}
		}
		nodes := resp.Data.Issue.Team.States.Nodes
		if len(nodes) == 0 {
			return &domain.TrackerError{
				Kind:    domain.ErrTrackerPayload,
				Message: fmt.Sprintf("no workflow state named %q in the team of issue %s", targetState, issueID),
			}
		}

		return runMutation(ctx, a.client, a.log, queryIssueUpdateState, map[string]any{
			"id":      issueID,
			"stateId": nodes[0].ID,
		}, decodeIssueUpdateSuccess)
	})
}

// CommentIssue posts text as a markdown comment on the issue and returns the
// created comment's identity. The body is sent verbatim with no wrapping or
// escaping; issueID is passed verbatim.
//
// The method performs no internal retry because commentCreate is not
// idempotent and the orchestrator owns retry policy.
func (a *LinearAdapter) CommentIssue(ctx context.Context, issueID, text string) (string, error) {
	var commentID string
	err := trackermetrics.Track(a.metrics, "comment", func() error {
		id, err := a.postComment(ctx, issueID, text)
		commentID = id
		return err
	})
	if err != nil {
		return "", err
	}
	return commentID, nil
}

func (a *LinearAdapter) postComment(ctx context.Context, issueID, body string) (string, error) {
	var commentID string
	decode := func(raw []byte) ([]graphQLError, bool, error) {
		errs, success, comment, err := decodeCommentCreate(raw)
		commentID = comment
		return errs, success, err
	}
	if err := runMutation(ctx, a.client, a.log, queryCommentCreate, map[string]any{
		"issueId": issueID,
		"body":    body,
	}, decode); err != nil {
		return "", err
	}
	if commentID == "" {
		return "", &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: "linear graphql: commentCreate reported success but returned no comment id",
		}
	}
	return commentID, nil
}

// AddLabel attaches the named label to the issue, creating the label
// team-scoped when it does not yet exist, and confirms it against the issue's
// labels. The label is appended through addedLabelIds, so the issue's other
// labels are preserved, except that a label in a single-select label group
// replaces the group's other label on the issue; label and issueID are passed
// verbatim.
//
// A label-create forbidden for the key returns [domain.ErrTrackerAuth]. On any
// payload-class create error the method re-resolves once, using a label that a
// concurrent create produced; only a re-resolve that still finds nothing
// surfaces the original create error. A blank label, or a label the issue does
// not carry after the write, returns [domain.ErrTrackerPayload].
func (a *LinearAdapter) AddLabel(ctx context.Context, issueID, label string) error {
	return trackermetrics.Track(a.metrics, "add_label", func() error {
		return issuekit.AddIssueLabel(ctx, label, a.labelOps(issueID))
	})
}

// RemoveLabel detaches every label of the issue that names label, ignoring
// letter case, and confirms the removal against the issue's labels. The
// labels are removed by the ids the issue reports, through removedLabelIds, so
// a team label and a workspace label of one name are both removed and the
// issue's other labels are untouched. An issue that carries none receives no
// write. A blank label, or a label the issue still carries after the write,
// returns [domain.ErrTrackerPayload].
func (a *LinearAdapter) RemoveLabel(ctx context.Context, issueID, label string) error {
	return trackermetrics.Track(a.metrics, "remove_label", func() error {
		return issuekit.RemoveIssueLabel(ctx, label, a.labelOps(issueID))
	})
}

// labelOps returns the Linear calls behind the shared label drivers.
func (a *LinearAdapter) labelOps(issueID string) issuekit.IssueLabelOps {
	return issuekit.IssueLabelOps{
		Read: func(ctx context.Context) ([]issuekit.IssueLabel, error) {
			labels, err := a.readIssueLabels(ctx, issueID)
			if err != nil {
				return nil, err
			}
			stored := make([]issuekit.IssueLabel, len(labels))
			for i, l := range labels {
				stored[i] = issuekit.IssueLabel{Name: l.Name, ID: l.ID}
			}
			return stored, nil
		},
		Add: func(ctx context.Context, label string) (issuekit.LabelWrite, error) {
			return a.addLabel(ctx, issueID, label)
		},
		Remove: func(ctx context.Context, labels []issuekit.IssueLabel) (issuekit.LabelWrite, error) {
			ids := make([]string, len(labels))
			for i, l := range labels {
				ids[i] = l.ID
			}
			return a.updateLabels(ctx, queryIssueRemoveLabels, issueID, ids)
		},
	}
}

// labelTarget is a resolved label: its id and, when it sits in a
// single-select label group, the group's id.
type labelTarget struct {
	id       string
	parentID string
	grouped  bool
}

// addLabel resolves or creates the label and attaches it. When the label sits
// in a single-select group and the plain add leaves it off the issue, whatever
// the outcome of that add, the group's other labels on the issue are removed
// and the label is added again: Linear's handling of a sibling is undocumented,
// so replacement, rejection and silent dropping all end with the label attached.
// A request failing between the removal and the second add leaves the issue
// without the siblings and without the label.
func (a *LinearAdapter) addLabel(ctx context.Context, issueID, label string) (issuekit.LabelWrite, error) {
	target, err := a.resolveOrCreateLabel(ctx, issueID, label)
	if err != nil {
		return issuekit.LabelWrite{}, err
	}

	first, firstErr := a.updateLabels(ctx, queryIssueAddLabel, issueID, []string{target.id})
	if !target.grouped || ctx.Err() != nil {
		return first, firstErr
	}
	if firstErr == nil && first.Reported && carriesLabel(first.After, label) {
		return first, nil
	}

	current, err := a.readIssueLabels(ctx, issueID)
	if err != nil {
		return issuekit.LabelWrite{}, err
	}
	if names := labelNames(current); carriesLabel(names, label) {
		return issuekit.LabelWrite{After: names, Reported: true}, nil
	}

	var siblingIDs []string
	for _, l := range current {
		if l.Parent != nil && l.Parent.ID == target.parentID {
			siblingIDs = append(siblingIDs, l.ID)
		}
	}
	if len(siblingIDs) == 0 {
		return first, firstErr
	}

	if _, err := a.updateLabels(ctx, queryIssueRemoveLabels, issueID, siblingIDs); err != nil && !isRejection(err) {
		return issuekit.LabelWrite{}, err
	}
	return a.updateLabels(ctx, queryIssueAddLabel, issueID, []string{target.id})
}

// resolveOrCreateLabel resolves the label by name and creates it team-scoped
// when none exists. A created label has no parent and is never grouped.
func (a *LinearAdapter) resolveOrCreateLabel(ctx context.Context, issueID, label string) (labelTarget, error) {
	target, found, err := a.resolveLabelID(ctx, label)
	if err != nil {
		return labelTarget{}, err
	}
	if found {
		return target, nil
	}

	teamID, err := a.resolveTeamID(ctx, issueID)
	if err != nil {
		return labelTarget{}, err
	}

	created, createErr := a.createLabel(ctx, teamID, label)
	switch {
	case createErr == nil:
		return labelTarget{id: created}, nil
	case isPayloadError(createErr):
		target, found, err = a.resolveLabelID(ctx, label)
		if err != nil {
			return labelTarget{}, err
		}
		if !found {
			return labelTarget{}, createErr
		}
		return target, nil
	default:
		return labelTarget{}, createErr
	}
}

// updateLabels runs a label issueUpdate mutation with the given label ids and
// reports the issue's label set when the payload carries all of it.
func (a *LinearAdapter) updateLabels(ctx context.Context, query, issueID string, ids []string) (issuekit.LabelWrite, error) {
	var write issuekit.LabelWrite
	decode := func(body []byte) ([]graphQLError, bool, error) {
		var resp graphQLResponse[issueUpdateLabelsData]
		if err := unmarshal(body, &resp); err != nil {
			return nil, false, err
		}
		if issue := resp.Data.IssueUpdate.Issue; issue != nil {
			write = reportedLabels(issue.Labels)
		}
		return resp.Errors, resp.Data.IssueUpdate.Success, nil
	}

	if err := runMutation(ctx, a.client, a.log, query, map[string]any{
		"id":       issueID,
		"labelIds": ids,
	}, decode); err != nil {
		return issuekit.LabelWrite{}, err
	}
	return write, nil
}

// reportedLabels turns a mutation payload's label connection into a reported
// label set. A payload that holds no label list, that does not decode, or that
// reports another page leaves the write unreported.
func reportedLabels(raw json.RawMessage) issuekit.LabelWrite {
	var set labelSetPayload
	if err := json.Unmarshal(raw, &set); err != nil || set.Nodes == nil || set.PageInfo.HasNextPage {
		return issuekit.LabelWrite{}
	}
	names := make([]string, len(set.Nodes))
	for i, l := range set.Nodes {
		names[i] = l.Name
	}
	return issuekit.LabelWrite{After: names, Reported: true}
}

// readIssueLabels returns every label the issue carries, with the ids and
// group parents a removal and a group swap need.
func (a *LinearAdapter) readIssueLabels(ctx context.Context, issueID string) ([]linearIssueLabel, error) {
	variables := map[string]any{
		"id":    issueID,
		"first": topLevelPageSize,
	}
	return paginate(ctx, a.client, queryIssueLabels, variables, decodeIssueLabelsPage, a.log)
}

func labelNames(labels []linearIssueLabel) []string {
	names := make([]string, len(labels))
	for i, l := range labels {
		names[i] = l.Name
	}
	return names
}

func carriesLabel(names []string, label string) bool {
	return len(issuekit.LabelVariants(names, label)) > 0
}

// resolveLabelID resolves a label name to its UUID, preferring a label scoped
// to the configured team over a workspace-scoped label, and reports the group
// the label belongs to. It reports found false with a nil error when no label
// matches. The name is matched case-insensitively and sent verbatim. A label is
// grouped when its parent does not declare multi-select behavior; Linear gives
// a group without a type single-select behavior.
func (a *LinearAdapter) resolveLabelID(ctx context.Context, name string) (labelTarget, bool, error) {
	body, headers, err := a.client.Execute(ctx, queryResolveLabel, map[string]any{"name": name})
	if err != nil {
		return labelTarget{}, false, err
	}
	recordRateLimit(headers, a.log)

	var resp graphQLResponse[labelResolveData]
	if err := unmarshal(body, &resp); err != nil {
		return labelTarget{}, false, err
	}
	if classified := classifyGraphQLErrors(resp.Errors); classified != nil {
		return labelTarget{}, false, classified
	}

	var workspace labelTarget
	var hasWorkspace bool
	for _, node := range resp.Data.IssueLabels.Nodes {
		target := labelTarget{id: node.ID}
		if node.Parent != nil {
			target.parentID = node.Parent.ID
			target.grouped = node.Parent.GroupType != "multiSelect"
		}
		if node.Team != nil {
			if node.Team.Key == a.project {
				return target, true, nil
			}
			continue
		}
		if !hasWorkspace {
			workspace = target
			hasWorkspace = true
		}
	}
	return workspace, hasWorkspace, nil
}

// resolveTeamID resolves the UUID of the team that owns the issue. A missing
// issue returns [domain.ErrTrackerNotFound]. issueID is passed verbatim.
func (a *LinearAdapter) resolveTeamID(ctx context.Context, issueID string) (string, error) {
	body, headers, err := a.client.Execute(ctx, queryResolveIssueTeam, map[string]any{"issueId": issueID})
	if err != nil {
		return "", err
	}
	recordRateLimit(headers, a.log)

	var resp graphQLResponse[teamResolveData]
	if err := unmarshal(body, &resp); err != nil {
		return "", err
	}
	if classified := classifyGraphQLErrors(resp.Errors); classified != nil {
		return "", classified
	}
	if resp.Data.Issue == nil {
		return "", &domain.TrackerError{
			Kind:    domain.ErrTrackerNotFound,
			Message: fmt.Sprintf("issue not found: %s", issueID),
		}
	}
	return resp.Data.Issue.Team.ID, nil
}

// createLabel creates a team-scoped label and returns its UUID. It always
// passes teamId because workspace-scoped label management is more likely to
// require elevated access. The name is sent verbatim. A forbidden create
// surfaces as [domain.ErrTrackerAuth] through the shared classifier.
func (a *LinearAdapter) createLabel(ctx context.Context, teamID, name string) (string, error) {
	var labelID string
	decode := func(body []byte) ([]graphQLError, bool, error) {
		var resp graphQLResponse[labelCreateData]
		if err := unmarshal(body, &resp); err != nil {
			return nil, false, err
		}
		if resp.Data.IssueLabelCreate.IssueLabel != nil {
			labelID = resp.Data.IssueLabelCreate.IssueLabel.ID
		}
		return resp.Errors, resp.Data.IssueLabelCreate.Success, nil
	}

	if err := runMutation(ctx, a.client, a.log, queryLabelCreate, map[string]any{
		"teamId": teamID,
		"name":   name,
	}, decode); err != nil {
		return "", err
	}
	if labelID == "" {
		return "", &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: fmt.Sprintf("linear graphql: issueLabelCreate reported success but returned no label id for %q", name),
		}
	}
	return labelID, nil
}

// decodeCommentCreate decodes a commentCreate mutation response and returns the
// created comment's id, empty when the payload carries no comment.
func decodeCommentCreate(body []byte) (errs []graphQLError, success bool, commentID string, err error) {
	var resp graphQLResponse[commentCreateData]
	if err := unmarshal(body, &resp); err != nil {
		return nil, false, "", err
	}
	if c := resp.Data.CommentCreate.Comment; c != nil {
		commentID = c.ID
	}
	return resp.Errors, resp.Data.CommentCreate.Success, commentID, nil
}

// isRejection reports whether err is the tracker refusing a write as not found
// or invalid, the two kinds a label write's confirming read can settle.
func isRejection(err error) bool {
	return domain.IsNotFound(err) || isPayloadError(err)
}

// isPayloadError reports whether err is a [*domain.TrackerError] of kind
// [domain.ErrTrackerPayload].
func isPayloadError(err error) bool {
	var te *domain.TrackerError
	if !errors.As(err, &te) {
		return false
	}
	return te.Kind == domain.ErrTrackerPayload
}

// extractNumbers splits each identifier on the last hyphen and collects the
// trailing integer parts. Identifiers whose trailing part is not an integer are
// skipped because they cannot match any issue number.
func extractNumbers(identifiers []string) []float64 {
	numbers := make([]float64, 0, len(identifiers))
	for _, identifier := range identifiers {
		idx := strings.LastIndex(identifier, "-")
		if idx < 0 || idx == len(identifier)-1 {
			continue
		}
		n, err := strconv.Atoi(identifier[idx+1:])
		if err != nil {
			continue
		}
		numbers = append(numbers, float64(n))
	}
	return numbers
}

// unmarshal decodes a GraphQL response body, returning a payload error on
// failure.
func unmarshal(body []byte, dest any) error {
	if err := json.Unmarshal(body, dest); err != nil {
		return payloadError(err)
	}
	return nil
}
