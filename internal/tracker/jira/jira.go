// Package jira implements [domain.TrackerAdapter] for Atlassian Jira.
// It targets the Cloud REST API v3 by default and the Server / Data
// Center REST API v2 when api_version is "2". Issues are fetched via
// JQL search and normalized to domain types: labels lowercased,
// integer-only priority (non-integers become nil), and blocker refs
// extracted from inward "Blocks" issuelinks. Descriptions and comment
// bodies are flattened from ADF on v3 and preserved as raw wiki markup
// on v2. Registered under kind "jira" via an init function.
package jira

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/httpkit"
	"github.com/sortie-ai/sortie/internal/issuekit"
	"github.com/sortie-ai/sortie/internal/registry"
	"github.com/sortie-ai/sortie/internal/trackermetrics"
	"github.com/sortie-ai/sortie/internal/typeutil"
)

func init() {
	registry.Trackers.RegisterWithMeta("jira", NewJiraAdapter, registry.TrackerMeta{
		RequiresProject:       true,
		RequiresAPIKey:        true,
		ValidateTrackerConfig: validateConfig,
		BlockerSource:         registry.BlockersFromCandidates,
		IssueFields: registry.DeclareIssueFields(
			registry.IssueFieldPriorityNumber,
			registry.IssueFieldPriorityName,
			registry.IssueFieldPriorityRank,
			registry.IssueFieldIssueType,
		),
	})
}

// Compile-time interface satisfaction check.
var (
	_ domain.TrackerAdapter      = (*JiraAdapter)(nil)
	_ domain.CommentChangeReader = (*JiraAdapter)(nil)
	_ domain.ProjectLinker       = (*JiraAdapter)(nil)
)

// searchFields is the comma-separated list of Jira fields requested
// in search and issue-detail operations.
const searchFields = "summary,status,priority,labels,assignee,issuetype,parent,issuelinks,created,updated,description"

// maxSearchResults is the page size for cursor-based search pagination.
const maxSearchResults = "50"

// maxCommentResults is the page size for offset-based comment pagination.
const maxCommentResults = 50

// batchSize is the maximum number of issue keys per JQL IN clause
// to keep GET URLs within safe URI length limits.
const batchSize = 40

// JiraAdapter implements [domain.TrackerAdapter] against Atlassian
// Jira. The selected API version and the base path derived from it are
// immutable after construction. Safe for concurrent use.
type JiraAdapter struct {
	*issuekit.StateSource
	client      *httpkit.Client
	project     string
	endpoint    string
	queryFilter string
	apiVersion  string
	basePath    string
	metrics     domain.Metrics // nil-safe: check before calling
}

// NewJiraAdapter creates a [JiraAdapter] from adapter configuration.
// Required config keys: "endpoint", "api_key", "project". Optional:
// "active_states" (an empty list dispatches nothing), "query_filter"
// (raw JQL fragment), "api_version" ("2" or "3", default "3").
//
// On version "3" the api_key must be email:token and authenticates
// with Basic. On version "2" a colon-free api_key is a Personal Access
// Token and authenticates with Bearer, while a user:password api_key
// authenticates with Basic. An api_version other than "2" or "3", a
// malformed api_key, or a Cloud endpoint combined with api_version "2"
// returns a [*domain.TrackerError] and blocks construction.
func NewJiraAdapter(config map[string]any) (domain.TrackerAdapter, error) {
	endpoint, fault := typeutil.StringField(config, "endpoint")
	if fault != nil {
		return nil, &domain.TrackerError{Kind: domain.ErrTrackerPayload, Message: fault.Error()}
	}
	if endpoint == "" {
		return nil, &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: "missing required config key: endpoint",
		}
	}
	endpoint = strings.TrimRight(endpoint, "/")
	if strings.Contains(endpoint, "/rest/api/") {
		return nil, &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: `endpoint must be the Jira base URL without "/rest/api/..." path`,
		}
	}

	apiVersion, err := normalizeAPIVersion(config["api_version"])
	if err != nil {
		return nil, err
	}

	if err := checkHostVersion(endpoint, apiVersion); err != nil {
		return nil, err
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

	authHeader, err := resolveAuth(apiVersion, apiKey)
	if err != nil {
		return nil, err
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

	queryFilter, fault := typeutil.StringField(config, "query_filter")
	if fault != nil {
		return nil, &domain.TrackerError{Kind: domain.ErrTrackerPayload, Message: fault.Error()}
	}

	userAgent, fault := typeutil.StringField(config, "user_agent")
	if fault != nil {
		return nil, &domain.TrackerError{Kind: domain.ErrTrackerPayload, Message: fault.Error()}
	}
	if userAgent == "" {
		userAgent = "sortie/dev"
	}

	return &JiraAdapter{
		StateSource: issuekit.NewStateSource(states),
		client:      newJiraClient(endpoint, authHeader, userAgent),
		project:     project,
		endpoint:    endpoint,
		queryFilter: queryFilter,
		apiVersion:  apiVersion,
		basePath:    basePath(apiVersion),
	}, nil
}

// ProjectURL returns the web address of the configured project, the
// browse page Jira opens for a project key.
func (a *JiraAdapter) ProjectURL() string {
	return a.endpoint + "/browse/" + url.PathEscape(a.project)
}

// normalizeAPIVersion coerces a raw config value to a validated Jira
// REST API version. It accepts a string, an int, or a whole-number
// float64, trims surrounding whitespace, and resolves an absent or
// empty value to "3". A value other than "2" or "3" returns a
// [*domain.TrackerError] of kind [domain.ErrTrackerPayload].
func normalizeAPIVersion(raw any) (string, error) {
	var v string
	switch n := raw.(type) {
	case nil:
		v = ""
	case string:
		v = n
	case int:
		v = strconv.Itoa(n)
	case float64:
		if n != 2 && n != 3 {
			return "", &domain.TrackerError{
				Kind:    domain.ErrTrackerPayload,
				Message: fmt.Sprintf(`tracker.api_version must be "2" or "3", got %v`, raw),
			}
		}
		v = strconv.Itoa(int(n))
	default:
		return "", &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: fmt.Sprintf(`tracker.api_version must be "2" or "3", got %v`, raw),
		}
	}

	v = strings.TrimSpace(v)
	switch v {
	case "":
		return "3", nil
	case "2", "3":
		return v, nil
	default:
		return "", &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: fmt.Sprintf(`tracker.api_version must be "2" or "3", got %q`, v),
		}
	}
}

// basePath returns the Jira REST API base path for the given version.
func basePath(apiVersion string) string {
	return "/rest/api/" + apiVersion
}

// resolveAuth selects the Authorization header value from the API
// version and api_key. A key containing a colon is parsed as
// user:secret and produces a Basic header on both versions; an empty
// user or empty secret returns [domain.ErrTrackerAuth]. A colon-free
// key produces a Bearer header on version "2" and returns
// [domain.ErrTrackerAuth] on version "3". The api_key is never empty:
// the caller rejects an empty value earlier.
func resolveAuth(apiVersion, apiKey string) (string, error) {
	idx := strings.Index(apiKey, ":")
	if idx >= 0 {
		if idx < 1 || idx == len(apiKey)-1 {
			return "", authFormatError(apiVersion)
		}
		return "Basic " + base64.StdEncoding.EncodeToString([]byte(apiKey)), nil
	}

	if apiVersion == "2" {
		return "Bearer " + apiKey, nil
	}

	return "", authFormatError(apiVersion)
}

// authFormatError reports an invalid api_key shape for the given API
// version. Version 2 accepts a personal access token or user:password
// Basic credentials; version 3 requires email:token Basic credentials.
func authFormatError(apiVersion string) error {
	if apiVersion == "2" {
		return &domain.TrackerError{
			Kind:    domain.ErrTrackerAuth,
			Message: "api_key for api_version 2 must be a personal access token or in user:password format",
		}
	}
	return &domain.TrackerError{
		Kind:    domain.ErrTrackerAuth,
		Message: "api_key for api_version 3 must be in email:token format",
	}
}

// jiraHost parses a trailing-slash-trimmed endpoint once and returns
// both facts its callers need. host is the lowercased URL host, empty
// when the value does not parse as a URL at all. ok reports whether the
// value parses as a URL carrying both a scheme and a host, which is the
// rule the endpoint check applies. jiraHost performs no logging.
func jiraHost(endpoint string) (host string, ok bool) {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return "", false
	}
	host = strings.ToLower(parsed.Hostname())
	ok = parsed.Scheme != "" && parsed.Host != ""
	return host, ok
}

// isCloudHost reports whether a lowercased host is an Atlassian Cloud
// host. An empty host is not a Cloud host.
func isCloudHost(host string) bool {
	return host != "" && strings.HasSuffix(host, ".atlassian.net")
}

// cloudVersionConflict returns the error a Cloud host configured with
// api_version "2" produces. It owns that message text for both the
// constructor and the validate hook.
func cloudVersionConflict(host string) *domain.TrackerError {
	return &domain.TrackerError{
		Kind:    domain.ErrTrackerPayload,
		Message: fmt.Sprintf("tracker.api_version 2 targets Jira Server / Data Center; endpoint %s is Jira Cloud, which requires api_version 3", host),
	}
}

// checkHostVersion runs a static consistency check between the endpoint
// host and the API version. It also rejects an endpoint that is not a URL
// with a scheme and host. It performs no network I/O. A Cloud host
// (one ending in .atlassian.net) combined with version "2" returns a
// [*domain.TrackerError] of kind [domain.ErrTrackerPayload]. A
// non-Cloud host combined with version "3" logs a warning and returns
// nil so construction proceeds, except for a loopback or localhost host,
// which is a test or local-dev endpoint and never a real Server / Data
// Center instance, so it is not warned. All other combinations return
// nil.
func checkHostVersion(endpoint, apiVersion string) error {
	host, ok := jiraHost(endpoint)
	if !ok {
		return &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: fmt.Sprintf("endpoint %q must be a URL with a scheme and host", httpkit.RedactURLUserinfo(endpoint)),
		}
	}
	isCloud := isCloudHost(host)

	if isCloud && apiVersion == "2" {
		return cloudVersionConflict(host)
	}

	if !isCloud && apiVersion == "3" && !isLocalEndpoint(host) {
		slog.Warn("api_version 3 against non-cloud endpoint will return 404; set tracker.api_version 2 for jira server or data center",
			slog.String("host", host))
	}

	return nil
}

// isLocalEndpoint reports whether host is a test or local-dev endpoint:
// the literal "localhost" or a loopback IP address. Private IPs and
// internal FQDNs are not local, since real Server / Data Center
// instances commonly live on those.
func isLocalEndpoint(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// FetchCandidateIssues returns issues in configured active states
// for the configured project. Comments are set to nil on all returned
// issues. Results are ordered by priority, most urgent first, then by
// creation time, and each issue's PriorityRank follows that order. An
// empty active list returns no issue and sends no request.
func (a *JiraAdapter) FetchCandidateIssues(ctx context.Context) ([]domain.Issue, error) {
	active := a.TrackerStates().Active
	if len(active) == 0 {
		return []domain.Issue{}, nil
	}

	issues := make([]domain.Issue, 0)
	err := trackermetrics.Track(a.metrics, "fetch_candidates", func() error {
		var fetchErr error
		jql := buildCandidateJQL(a.project, active, a.queryFilter)
		issues, fetchErr = a.paginatedSearch(ctx, jql, searchFields)
		rankByListingOrder(issues)
		return fetchErr
	})
	return issues, err
}

// rankByListingOrder sets each PriorityRank from the order in which the
// priorities first appear in issues, which must be sorted by priority.
func rankByListingOrder(issues []domain.Issue) {
	// A priority id says nothing about its place: an admin can add and
	// reorder priorities. Data Center also lists unset issues first and
	// Cloud lists them last, so they take no rank.
	ranks := make(map[int]int)
	for i := range issues {
		if issues[i].Priority == nil {
			continue
		}
		rank, seen := ranks[*issues[i].Priority]
		if !seen {
			rank = len(ranks) + 1
			ranks[*issues[i].Priority] = rank
		}
		issues[i].PriorityRank = &rank
	}
}

// FetchIssueByID returns a fully populated issue including comments.
// The issueID is the Jira issue key (e.g. "PROJ-123").
func (a *JiraAdapter) FetchIssueByID(ctx context.Context, issueID string) (domain.Issue, error) {
	var issue domain.Issue
	err := trackermetrics.Track(a.metrics, "fetch_issue", func() error {
		params := url.Values{"fields": {searchFields}}
		body, _, err := a.client.Get(ctx, a.basePath+"/issue/"+url.PathEscape(issueID), params)
		if err != nil {
			if domain.IsNotFound(err) {
				return &domain.TrackerError{
					Kind:    domain.ErrTrackerNotFound,
					Message: fmt.Sprintf("issue not found: %s", issueID),
				}
			}
			return err
		}

		var ji jiraIssue
		if err := json.Unmarshal(body, &ji); err != nil {
			return &domain.TrackerError{
				Kind:    domain.ErrTrackerPayload,
				Message: "failed to parse issue response",
				Err:     err,
			}
		}

		fetchedIssue := normalizeSearchIssue(a.apiVersion, a.endpoint, ji)

		comments, err := a.fetchComments(ctx, issueID)
		if err != nil {
			return err
		}
		fetchedIssue.Comments = comments
		issue = fetchedIssue
		return nil
	})
	return issue, err
}

// FetchIssuesByStates returns issues in the specified states. Used
// for startup terminal cleanup. Returns immediately when states is
// empty.
func (a *JiraAdapter) FetchIssuesByStates(ctx context.Context, states []string) ([]domain.Issue, error) {
	if len(states) == 0 {
		return []domain.Issue{}, nil
	}

	issues := make([]domain.Issue, 0)
	err := trackermetrics.Track(a.metrics, "fetch_by_states", func() error {
		var fetchErr error
		jql := buildStatesFetchJQL(a.project, states, a.queryFilter)
		issues, fetchErr = a.paginatedSearch(ctx, jql, searchFields)
		return fetchErr
	})
	return issues, err
}

// FetchIssueStatesByIDs returns the current state for each requested
// issue ID (Jira internal numeric ID). Issues not found are omitted
// from the result map. Batches IDs into groups of 40 to stay within
// URI length limits. The queryFilter is intentionally not applied.
func (a *JiraAdapter) FetchIssueStatesByIDs(ctx context.Context, issueIDs []string) (map[string]string, error) {
	if len(issueIDs) == 0 {
		return map[string]string{}, nil
	}

	var statesByID map[string]string
	err := trackermetrics.Track(a.metrics, "fetch_states_by_ids", func() error {
		reads, fetchErr := a.fetchStatesByIDs(ctx, issueIDs, "status")
		if fetchErr != nil {
			return fetchErr
		}
		statesByID = issuekit.StatesOf(reads)
		return nil
	})
	return statesByID, err
}

// FetchIssueStatesAndLabelsByIDs returns the current state and labels for
// each requested issue ID (Jira internal numeric ID). Issues not found are
// omitted from the result map. Sends the same batched requests as
// FetchIssueStatesByIDs, with the labels field added. The queryFilter is
// intentionally not applied.
func (a *JiraAdapter) FetchIssueStatesAndLabelsByIDs(ctx context.Context, issueIDs []string) (map[string]domain.IssueStateAndLabels, error) {
	if len(issueIDs) == 0 {
		return map[string]domain.IssueStateAndLabels{}, nil
	}

	var reads map[string]domain.IssueStateAndLabels
	err := trackermetrics.Track(a.metrics, "fetch_states_by_ids", func() error {
		var fetchErr error
		reads, fetchErr = a.fetchStatesByIDs(ctx, issueIDs, "status,labels")
		return fetchErr
	})
	if err != nil {
		return nil, err
	}
	return reads, nil
}

// fetchStatesByIDs reads the requested fields of each issue ID in batches of
// batchSize and reports the state and labels the response carries.
func (a *JiraAdapter) fetchStatesByIDs(ctx context.Context, issueIDs []string, fields string) (map[string]domain.IssueStateAndLabels, error) {
	reads := make(map[string]domain.IssueStateAndLabels, len(issueIDs))
	for start := 0; start < len(issueIDs); start += batchSize {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		end := min(start+batchSize, len(issueIDs))
		jql := buildIDINJQL(issueIDs[start:end])
		if jql == "" {
			continue
		}

		issues, err := a.paginatedSearch(ctx, jql, fields)
		if err != nil {
			return nil, err
		}
		for _, iss := range issues {
			reads[iss.ID] = domain.IssueStateAndLabels{State: iss.State, Labels: iss.Labels}
		}
	}
	return reads, nil
}

// FetchIssueStatesByIdentifiers returns the current state for each
// requested issue identifier (key). Batches identifiers into groups
// of 40 to stay within URI length limits. Issues not found are
// omitted from the result map. The queryFilter is intentionally not
// applied.
func (a *JiraAdapter) FetchIssueStatesByIdentifiers(ctx context.Context, identifiers []string) (map[string]string, error) {
	if len(identifiers) == 0 {
		return map[string]string{}, nil
	}

	var statesByKey map[string]string
	err := trackermetrics.Track(a.metrics, "fetch_states_by_identifiers", func() error {
		fetchedStates := make(map[string]string, len(identifiers))
		for start := 0; start < len(identifiers); start += batchSize {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			end := min(start+batchSize, len(identifiers))
			batch := identifiers[start:end]

			jql := buildKeyINJQL(batch)
			issues, err := a.paginatedSearch(ctx, jql, "status")
			if err != nil {
				return err
			}
			for _, iss := range issues {
				fetchedStates[iss.Identifier] = iss.State
			}
		}
		statesByKey = fetchedStates
		return nil
	})
	return statesByKey, err
}

// FetchIssueComments returns comments for the specified issue.
// Returns an empty non-nil slice when no comments exist.
func (a *JiraAdapter) FetchIssueComments(ctx context.Context, issueID string) ([]domain.Comment, error) {
	comments := make([]domain.Comment, 0)
	err := trackermetrics.Track(a.metrics, "fetch_comments", func() error {
		var fetchErr error
		comments, fetchErr = a.fetchComments(ctx, issueID)
		return fetchErr
	})
	return comments, err
}

// TransitionIssue moves an issue to the specified target state by
// finding and executing the matching Jira workflow transition.
// Available transitions are fetched via GET, matched by target status
// name (case-insensitive, first match), then executed via POST.
func (a *JiraAdapter) TransitionIssue(ctx context.Context, issueID string, targetState string) error {
	return trackermetrics.Track(a.metrics, "transition", func() error {
		path := a.basePath + "/issue/" + url.PathEscape(issueID) + "/transitions"

		body, _, err := a.client.Get(ctx, path, nil)
		if err != nil {
			return err
		}

		var resp transitionsResponse
		if err := json.Unmarshal(body, &resp); err != nil {
			return &domain.TrackerError{
				Kind:    domain.ErrTrackerPayload,
				Message: fmt.Sprintf("failed to parse transitions response for issue %s", issueID),
				Err:     err,
			}
		}

		var matchID string
		for _, t := range resp.Transitions {
			if strings.EqualFold(t.To.Name, targetState) {
				matchID = t.ID
				break
			}
		}

		if matchID == "" {
			return &domain.TrackerError{
				Kind:    domain.ErrTrackerPayload,
				Message: fmt.Sprintf("no transition to state %q available for issue %s", targetState, issueID),
			}
		}

		postBody, err := json.Marshal(struct {
			Transition struct {
				ID string `json:"id"`
			} `json:"transition"`
		}{
			Transition: struct {
				ID string `json:"id"`
			}{ID: matchID},
		})
		if err != nil {
			return &domain.TrackerError{
				Kind:    domain.ErrTrackerPayload,
				Message: "failed to marshal transition request",
				Err:     err,
			}
		}

		_, err = a.client.Send(ctx, "POST", path, bytes.NewReader(postBody))
		return err
	})
}

// CommentIssue posts a comment on the specified Jira issue and returns the
// created comment's identity. On version "3" the text is split by newlines
// into ADF paragraph nodes. On version "2" the text is sent verbatim as a raw
// wiki-markup body.
func (a *JiraAdapter) CommentIssue(ctx context.Context, issueID string, text string) (string, error) {
	var commentID string
	err := trackermetrics.Track(a.metrics, "comment", func() error {
		id, err := a.postComment(ctx, issueID, commentPayload(a.apiVersion, text))
		commentID = id
		return err
	})
	if err != nil {
		return "", err
	}
	return commentID, nil
}

func (a *JiraAdapter) postComment(ctx context.Context, issueID string, body any) (string, error) {
	path := a.basePath + "/issue/" + url.PathEscape(issueID) + "/comment"

	payload, err := json.Marshal(body)
	if err != nil {
		return "", &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: "failed to marshal comment request",
			Err:     err,
		}
	}

	resp, err := a.client.Send(ctx, "POST", path, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}

	var created jiraComment
	if err := json.Unmarshal(resp, &created); err != nil {
		return "", &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: "failed to parse comment create response",
			Err:     err,
		}
	}
	if created.ID == "" {
		return "", &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: "comment create response carries no comment id",
		}
	}
	return created.ID, nil
}

// commentPayload builds the comment-create request body for the given
// API version. On version "2" it returns a {"body": <text>} object whose
// body field carries the raw wiki-markup string; on any other version it
// returns an ADF document.
func commentPayload(apiVersion, text string) any {
	if apiVersion == "2" {
		return map[string]any{"body": text}
	}
	return buildADFComment(text)
}

// SetMetrics configures the metrics recorder for tracker API call
// instrumentation. When not called or called with nil, the adapter
// operates without recording metrics. Safe to call before any
// adapter operations. Not safe to call concurrently with adapter
// operations.
func (a *JiraAdapter) SetMetrics(m domain.Metrics) {
	a.metrics = m
}

// AddLabel adds a label to the specified issue and confirms it with a
// read of the issue. Returns [domain.ErrTrackerPayload] when the label is
// blank or the issue does not carry it afterwards.
func (a *JiraAdapter) AddLabel(ctx context.Context, issueID string, label string) error {
	return trackermetrics.Track(a.metrics, "add_label", func() error {
		return issuekit.AddIssueLabel(ctx, label, a.labelOps(issueID))
	})
}

// RemoveLabel removes every label of the issue that names label, ignoring
// letter case, and confirms the removal with a read of the issue. An issue
// that carries none receives no write. Returns [domain.ErrTrackerPayload]
// when the label is blank or the issue still carries it afterwards.
func (a *JiraAdapter) RemoveLabel(ctx context.Context, issueID string, label string) error {
	return trackermetrics.Track(a.metrics, "remove_label", func() error {
		return issuekit.RemoveIssueLabel(ctx, label, a.labelOps(issueID))
	})
}

// labelOps returns the Jira calls behind the shared label drivers. Jira
// answers a label edit with an empty body, so neither write reports the
// label set and every outcome is confirmed by a read.
func (a *JiraAdapter) labelOps(issueID string) issuekit.IssueLabelOps {
	path := a.basePath + "/issue/" + url.PathEscape(issueID)
	return issuekit.IssueLabelOps{
		Read: func(ctx context.Context) ([]issuekit.IssueLabel, error) {
			return a.readLabels(ctx, path)
		},
		Add: func(ctx context.Context, label string) (issuekit.LabelWrite, error) {
			return issuekit.LabelWrite{}, a.editLabels(ctx, path, []map[string]any{{"add": label}})
		},
		Remove: func(ctx context.Context, labels []issuekit.IssueLabel) (issuekit.LabelWrite, error) {
			edits := make([]map[string]any, len(labels))
			for i, l := range labels {
				edits[i] = map[string]any{"remove": l.Name}
			}
			return issuekit.LabelWrite{}, a.editLabels(ctx, path, edits)
		},
	}
}

func (a *JiraAdapter) readLabels(ctx context.Context, path string) ([]issuekit.IssueLabel, error) {
	body, _, err := a.client.Get(ctx, path, url.Values{"fields": {"labels"}})
	if err != nil {
		return nil, err
	}

	var ji jiraIssue
	if err := json.Unmarshal(body, &ji); err != nil {
		return nil, &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: "failed to parse issue labels response",
			Err:     err,
		}
	}

	labels := make([]issuekit.IssueLabel, len(ji.Fields.Labels))
	for i, name := range ji.Fields.Labels {
		labels[i] = issuekit.IssueLabel{Name: name}
	}
	return labels, nil
}

// editLabels sends one delta edit of the issue's labels. The replace form
// fields.labels is never used, because it drops a label a person adds
// between the read and the write.
func (a *JiraAdapter) editLabels(ctx context.Context, path string, edits []map[string]any) error {
	payload, err := json.Marshal(map[string]any{
		"update": map[string]any{"labels": edits},
	})
	if err != nil {
		return &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: "failed to marshal label payload",
			Err:     err,
		}
	}

	_, err = a.client.Send(ctx, "PUT", path, bytes.NewReader(payload))
	return err
}

// paginatedSearch executes a paginated JQL search and returns all
// normalized issues. Comments are set to nil. Version "2" uses an
// offset loop; any other version uses cursor pagination.
func (a *JiraAdapter) paginatedSearch(ctx context.Context, jql, fields string) ([]domain.Issue, error) {
	if a.apiVersion == "2" {
		return a.paginatedSearchV2(ctx, jql, fields)
	}

	params := url.Values{
		"jql":        {jql},
		"fields":     {fields},
		"maxResults": {maxSearchResults},
	}

	paginator := httpkit.NewTokenPaginator(a.client, a.basePath+"/search/jql", params, "nextPageToken", func(body []byte) ([]domain.Issue, string, error) {
		var sr searchResponse
		if err := json.Unmarshal(body, &sr); err != nil {
			return nil, "", &domain.TrackerError{
				Kind:    domain.ErrTrackerPayload,
				Message: "failed to parse search response",
				Err:     err,
			}
		}

		issues := make([]domain.Issue, 0, len(sr.Issues))
		for _, ji := range sr.Issues {
			issue := normalizeSearchIssue(a.apiVersion, a.endpoint, ji)
			issue.Comments = nil
			issues = append(issues, issue)
		}
		return issues, sr.NextPageToken, nil
	}, httpkit.PaginatorOptions{})

	return paginator.All(ctx)
}

// paginatedSearchV2 executes an offset-paginated JQL search against the
// v2 search endpoint and returns all normalized issues. Comments are
// set to nil. The loop terminates on an empty page or when the cursor
// reaches the reported total, mirroring the comment-pagination loop.
func (a *JiraAdapter) paginatedSearchV2(ctx context.Context, jql, fields string) ([]domain.Issue, error) {
	issues := make([]domain.Issue, 0)
	startAt := 0

	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		params := url.Values{
			"jql":        {jql},
			"fields":     {fields},
			"maxResults": {maxSearchResults},
			"startAt":    {strconv.Itoa(startAt)},
		}

		body, _, err := a.client.Get(ctx, a.basePath+"/search", params)
		if err != nil {
			return nil, err
		}

		var sr searchResponseV2
		if err := json.Unmarshal(body, &sr); err != nil {
			return nil, &domain.TrackerError{
				Kind:    domain.ErrTrackerPayload,
				Message: "failed to parse search response",
				Err:     err,
			}
		}

		for _, ji := range sr.Issues {
			issue := normalizeSearchIssue(a.apiVersion, a.endpoint, ji)
			issue.Comments = nil
			issues = append(issues, issue)
		}

		if len(sr.Issues) == 0 || startAt+len(sr.Issues) >= sr.Total {
			break
		}
		startAt += len(sr.Issues)
	}

	return issues, nil
}

// fetchComments retrieves all comments for an issue using offset-based
// pagination. Returns an empty non-nil slice when no comments exist.
func (a *JiraAdapter) fetchComments(ctx context.Context, issueID string) ([]domain.Comment, error) {
	var allComments []jiraComment
	startAt := 0

	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		cr, err := a.fetchCommentPage(ctx, issueID, "created", startAt)
		if err != nil {
			return nil, err
		}

		allComments = append(allComments, cr.Comments...)

		if len(cr.Comments) == 0 || startAt+len(cr.Comments) >= cr.Total {
			break
		}
		startAt += len(cr.Comments)
	}

	if len(allComments) == 0 {
		return []domain.Comment{}, nil
	}
	return normalizeComments(a.apiVersion, allComments), nil
}

// fetchCommentPage requests one page of an issue's comments, ordered by
// orderBy, starting at startAt.
func (a *JiraAdapter) fetchCommentPage(ctx context.Context, issueID, orderBy string, startAt int) (commentResponse, error) {
	params := url.Values{
		"orderBy":    {orderBy},
		"maxResults": {fmt.Sprintf("%d", maxCommentResults)},
		"startAt":    {fmt.Sprintf("%d", startAt)},
	}

	body, _, err := a.client.Get(ctx, a.basePath+"/issue/"+url.PathEscape(issueID)+"/comment", params)
	if err != nil {
		if domain.IsNotFound(err) {
			return commentResponse{}, &domain.TrackerError{
				Kind:    domain.ErrTrackerNotFound,
				Message: fmt.Sprintf("issue not found: %s", issueID),
			}
		}
		return commentResponse{}, err
	}

	var cr commentResponse
	if err := json.Unmarshal(body, &cr); err != nil {
		return commentResponse{}, &domain.TrackerError{
			Kind:    domain.ErrTrackerPayload,
			Message: "failed to parse comment response",
			Err:     err,
		}
	}
	return cr, nil
}

// FetchIssueCommentChanges reads the issue's comments newest first, down to
// the first page holding a comment the previous read returned.
//
// The point lists the IDs of the newest comments the read returned. Jira
// has no update-time filter, so an edit to a comment older than every
// comment the read returns is not seen.
func (a *JiraAdapter) FetchIssueCommentChanges(ctx context.Context, issueID string, since domain.CommentReadPoint) (domain.CommentChanges, error) {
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

func (a *JiraAdapter) readCommentChanges(ctx context.Context, issueID string, since domain.CommentReadPoint) (domain.CommentChanges, error) {
	var comments []domain.Comment
	var err error
	if known := decodeCommentPoint(since); len(known) == 0 {
		comments, err = a.fetchComments(ctx, issueID)
	} else {
		comments, err = a.fetchCommentsUntilKnown(ctx, issueID, known)
	}
	if err != nil {
		return domain.CommentChanges{}, err
	}
	return domain.CommentChanges{Comments: comments, Next: encodeCommentPoint(comments)}, nil
}

// fetchCommentsUntilKnown walks the comment pages newest first and returns
// the comments it read, oldest created first, each ID once.
func (a *JiraAdapter) fetchCommentsUntilKnown(ctx context.Context, issueID string, known map[string]struct{}) ([]domain.Comment, error) {
	var held []jiraComment
	startAt := 0

	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		page, err := a.fetchCommentPage(ctx, issueID, "-created", startAt)
		if err != nil {
			return nil, err
		}

		held = append(held, page.Comments...)

		if len(page.Comments) == 0 || startAt+len(page.Comments) >= page.Total || pageHoldsKnown(page.Comments, known) {
			break
		}
		startAt += len(page.Comments)
	}

	return orderComments(normalizeComments(a.apiVersion, held))
}

// pageHoldsKnown reports whether any comment on the page is known. The
// page's oldest comment is not the test: once a known comment is deleted,
// that test walks to the last page on every read.
func pageHoldsKnown(page []jiraComment, known map[string]struct{}) bool {
	for _, c := range page {
		if _, ok := known[c.ID]; ok {
			return true
		}
	}
	return false
}

// orderComments keeps the first occurrence of each ID and sorts oldest
// created first, ties by ID. A comment created between two page requests
// shifts the offsets, so one comment can arrive on both pages.
func orderComments(comments []domain.Comment) ([]domain.Comment, error) {
	type datedComment struct {
		domain.Comment
		created time.Time
	}

	seen := make(map[string]struct{}, len(comments))
	dated := make([]datedComment, 0, len(comments))
	for _, c := range comments {
		if _, dup := seen[c.ID]; dup {
			continue
		}
		seen[c.ID] = struct{}{}

		created, err := c.CreatedTime()
		if err != nil {
			return nil, &domain.TrackerError{
				Kind:    domain.ErrTrackerPayload,
				Message: "failed to parse comment created time",
				Err:     err,
			}
		}
		dated = append(dated, datedComment{Comment: c, created: created})
	}

	slices.SortFunc(dated, func(x, y datedComment) int {
		return cmp.Or(x.created.Compare(y.created), compareCommentIDs(x.ID, y.ID))
	})
	ordered := make([]domain.Comment, len(dated))
	for i, d := range dated {
		ordered[i] = d.Comment
	}
	return ordered, nil
}

// compareCommentIDs orders numeric IDs by value without parsing them:
// shorter first, then byte-wise.
func compareCommentIDs(x, y string) int {
	return cmp.Or(cmp.Compare(len(x), len(y)), strings.Compare(x, y))
}

// encodeCommentPoint returns the point listing the IDs of the last
// maxCommentResults comments, one page of known IDs being all the stop
// test needs.
func encodeCommentPoint(comments []domain.Comment) domain.CommentReadPoint {
	newest := comments[max(0, len(comments)-maxCommentResults):]
	ids := make([]string, len(newest))
	for i, c := range newest {
		ids[i] = c.ID
	}
	slices.SortFunc(ids, compareCommentIDs)
	encoded, _ := json.Marshal(ids)
	return domain.CommentReadPoint(encoded)
}

// decodeCommentPoint returns the IDs a point lists, or nil for an empty
// point or one this adapter did not return.
func decodeCommentPoint(since domain.CommentReadPoint) map[string]struct{} {
	var ids []string
	if err := json.Unmarshal([]byte(since), &ids); err != nil {
		return nil
	}
	known := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		known[id] = struct{}{}
	}
	return known
}
