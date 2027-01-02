package server

import (
	"net/http"
	"reflect"
	"slices"

	"github.com/sortie-ai/sortie/internal/runstats"
)

type apiRoute struct {
	pattern     string
	tag         string
	summary     string
	description string
	method      string
	requestBody reflect.Type
	query       []string
	headers     []string
	params      map[string]apiParam // keyed by query parameter or request header name
	responses   []apiResponse
	unstable    bool
	deprecated  bool
}

type apiParam struct {
	required    bool
	deprecated  bool
	description string
	schema      map[string]any
}

type apiResponse struct {
	status      int
	description string       // replaces the status text when set
	body        reflect.Type // the application/json body; nil for a stream or an empty response
	events      []apiEvent   // the text/event-stream frames; nil for a JSON body
}

type apiEvent struct {
	name string
	data reflect.Type // nil for a bare JSON object
}

var (
	textParam    = apiParam{schema: map[string]any{"type": "string"}}
	instantParam = apiParam{schema: map[string]any{"type": "string", "format": "date-time"}}
	boundParam   = apiParam{
		description: "An RFC 3339 timestamp, a YYYY-MM-DD date read as midnight UTC, or a positive duration such as 24h read as that long before now.",
		schema:      textParam.schema,
	}
)

func limitParam(upper int) apiParam {
	return apiParam{schema: map[string]any{"type": "integer", "minimum": 1, "maximum": upper}}
}

var runsQuery = map[string]apiParam{
	"issue":       textParam,
	"issue_id":    textParam,
	"rule":        textParam,
	"status":      textParam,
	"stage":       textParam,
	"cursor":      textParam,
	"since":       instantParam,
	"until":       instantParam,
	"ended_since": instantParam,
	"ended_until": instantParam,
	"limit":       limitParam(maxRunsLimit),
}

var issueGroupsQuery = map[string]apiParam{
	"issue":  textParam,
	"q":      textParam,
	"rule":   textParam,
	"status": textParam,
	"stage":  textParam,
	"cursor": textParam,
	"limit":  limitParam(maxIssueGroupsLimit),
}

var statsQuery = map[string]apiParam{
	"since":  boundParam,
	"until":  boundParam,
	"period": {schema: map[string]any{"type": "string", "enum": spendPeriodValues()}},
}

var spanQuery = map[string]apiParam{
	"since": {required: true, description: boundParam.description, schema: boundParam.schema},
	"until": boundParam,
}

var eventsQuery = map[string]apiParam{
	"run": {schema: map[string]any{
		"type":     "array",
		"items":    textParam.schema,
		"maxItems": maxRunSubscriptions,
	}},
	"Last-Event-ID": {
		description: "The id of the last frame received. It holds the state revision, then a semicolon and dispatch_id:sequence for each subscribed run. A sequence given here replaces the one the run parameter gives for the same run.",
		schema:      textParam.schema,
	},
}

func jsonResponses(body reflect.Type, statuses ...int) []apiResponse {
	out := make([]apiResponse, len(statuses))
	for i, status := range statuses {
		out[i] = apiResponse{status: status, body: body}
	}
	return out
}

func errorResponses(statuses ...int) []apiResponse {
	return jsonResponses(reflect.TypeFor[errorResponse](), statuses...)
}

const (
	tagState   = "State"
	tagRuns    = "Run history"
	tagUsage   = "Statistics and prices"
	tagActions = "Operator actions"
	tagSignIn  = "Sign-in"
	tagTokens  = "Personal API tokens"
	tagUsers   = "Users"
	tagService = "Service accounts"
	tagHealth  = "Health probes"
)

// apiTags lists the groups in the order a viewer shows them.
var apiTags = []string{tagState, tagRuns, tagUsage, tagActions, tagSignIn, tagTokens, tagUsers, tagService, tagHealth}

const linkTerms = "The link works once, expires after 24 hours, and replaces the unused link of that user. Sortie does not send it. `409` means that the user is disabled. " +
	"`link` starts with the scheme and host of `server.public_url`. Without that setting it is a path on the address people use to reach Sortie. " +
	"`{id}` is the `id` of a user from `GET /api/v1/users`."

const serviceAccountID = "`{id}` is the `id` of an account from `GET /api/v1/service-accounts`."

var apiRoutes = []apiRoute{
	{
		pattern:     "GET /livez",
		tag:         tagHealth,
		summary:     "Liveness probe",
		description: "Returns `200` while the process is alive and `503` once it is draining.",
		method:      http.MethodGet,
		responses:   jsonResponses(reflect.TypeFor[healthResponse](), http.StatusOK, http.StatusServiceUnavailable),
	},
	{
		pattern:     "GET /readyz",
		tag:         tagHealth,
		summary:     "Readiness probe",
		description: "Reports whether Sortie is ready to work by checking database connectivity, preflight configuration and workflow loading. Use it for readiness probes and load balancer health checks.",
		method:      http.MethodGet,
		responses:   jsonResponses(reflect.TypeFor[readyResponse](), http.StatusOK, http.StatusServiceUnavailable),
	},
	{
		pattern: "/api/v1/state",
		tag:     tagState,
		summary: "System state",
		description: "Returns a snapshot of the orchestrator. It lists running sessions, the retry queue, issues that are parked, out of budget, waiting on a pull request reaction or between stages, and what needs a person, along with totals, rate limits, the workflow configuration in effect and the health of Sortie's own checks.\n\n" +
			"`caller` says who asks: `role` is the role this request holds, and `user_name` is `null` unless the caller is a signed-in user or sends a personal API token. " +
			"While authentication is off, `sign_in_remedy` says how the host turns it on, and it is `null` otherwise. " +
			"With `setup_link`, run `sortie admin setup-link`. With `auth_on`, run `sortie admin auth on`. With `setup_file`, complete setup with the token in the setup file. " +
			"With `stopped_setup_link` and `stopped_auth_on`, stop Sortie first and then run `sortie admin setup-link` or `sortie admin auth on`. " +
			"`exposure` is `null` unless Sortie serves callers without a credential and listens beyond loopback, has a configured host name, or has served a host name that is not listed. " +
			"`unlisted_hosts` holds those unlisted names. `503` with the code `authentication_unavailable` also means that Sortie could not read the name of the caller.",
		method:    http.MethodGet,
		responses: jsonResponses(reflect.TypeFor[stateResponse](), http.StatusOK),
	},
	{
		pattern:     "/api/v1/runs",
		tag:         tagRuns,
		summary:     "Run history",
		description: "Returns finished runs, newest first, one page at a time. Each filter narrows the result before the page is cut.",
		method:      http.MethodGet,
		query:       runsParams,
		params:      runsQuery,
		responses: slices.Concat(
			jsonResponses(reflect.TypeFor[runsResponse](), http.StatusOK),
			errorResponses(http.StatusBadRequest, http.StatusServiceUnavailable),
		),
	},
	{
		pattern:     "/api/v1/runs/issues",
		tag:         tagRuns,
		summary:     "Run history by issue",
		description: "Returns run history grouped by issue, one page of issues at a time, the issue with the newest matching run first. Each issue carries its newest runs, its totals and a sentence that says what it is doing now or how it ended.",
		method:      http.MethodGet,
		query:       issueGroupsParams,
		params:      issueGroupsQuery,
		responses: slices.Concat(
			jsonResponses(reflect.TypeFor[issueGroupsResponse](), http.StatusOK),
			errorResponses(http.StatusBadRequest, http.StatusServiceUnavailable),
		),
	},
	{
		pattern:     "/api/v1/runs/{dispatch_id}/events",
		tag:         tagRuns,
		summary:     "Run events",
		description: "Returns the agent events Sortie kept for one run, oldest first, each with a plain English sentence. To receive the same events as they arrive, name the run in the `run` parameter of `GET /api/v1/events`.",
		method:      http.MethodGet,
		responses: slices.Concat(
			jsonResponses(reflect.TypeFor[runEventsResponse](), http.StatusOK),
			errorResponses(http.StatusNotFound, http.StatusServiceUnavailable),
		),
	},
	{
		pattern:     "/api/v1/stats",
		tag:         tagUsage,
		summary:     "Run statistics",
		description: "Returns the report that `sortie stats --format json` prints. It covers run and issue counts, success rate, duration percentiles, token sums and estimated cost over the runs completed in a range, with tokens and cost per UTC period and breakdowns such as outcome, coding agent and model.",
		method:      http.MethodGet,
		query:       statsParams,
		params:      statsQuery,
		responses: slices.Concat(
			jsonResponses(reflect.TypeFor[runstats.Report](), http.StatusOK),
			errorResponses(http.StatusBadRequest, http.StatusServiceUnavailable),
		),
	},
	{
		pattern:     "/api/v1/stats/span",
		tag:         tagUsage,
		summary:     "Sessions behind a stretch of spend",
		description: "Returns the totals of a window of time and the sessions that spent in it, each with its share of the window's cost and tokens. Use it to see what is behind a stretch of the `spend` series of `GET /api/v1/stats`.",
		method:      http.MethodGet,
		query:       spanParams,
		params:      spanQuery,
		responses: slices.Concat(
			jsonResponses(reflect.TypeFor[runstats.SpanReport](), http.StatusOK),
			errorResponses(http.StatusBadRequest, http.StatusServiceUnavailable),
		),
	},
	{
		pattern:     "/api/v1/prices",
		tag:         tagUsage,
		summary:     "Prices in force",
		description: "Returns the rates in force when the request is served, per agent kind and model, with the layer each rate comes from and the state of every price source. The route prices no run, because a run keeps the cost recorded when it finished.",
		method:      http.MethodGet,
		responses: slices.Concat(
			jsonResponses(reflect.TypeFor[pricesResponse](), http.StatusOK),
			errorResponses(http.StatusServiceUnavailable),
		),
	},
	{
		pattern:     "/api/v1/refresh",
		tag:         tagActions,
		summary:     "Trigger a poll cycle",
		description: "Queues an immediate poll and reconciliation cycle, so Sortie picks up new issues without waiting for the next poll interval.",
		method:      http.MethodPost,
		responses:   jsonResponses(reflect.TypeFor[refreshResponse](), http.StatusAccepted, http.StatusConflict),
	},
	{
		pattern:     "/api/v1/retries/{identifier}/run",
		tag:         tagActions,
		summary:     "Run a scheduled retry now",
		description: "Makes the scheduled retry of an issue due now, so it runs without waiting out its delay. `{identifier}` is the `issue_identifier` of an entry in the `retrying` list of `GET /api/v1/state`.",
		method:      http.MethodPost,
		responses: slices.Concat(
			jsonResponses(reflect.TypeFor[retryNowResponse](), http.StatusAccepted, http.StatusConflict),
			errorResponses(http.StatusNotFound, http.StatusInternalServerError, http.StatusServiceUnavailable),
		),
	},
	{
		pattern:     "/api/v1/attention/{id}/acknowledge",
		tag:         tagActions,
		summary:     "Acknowledge an attention item",
		description: "Records that a person has seen an item of the `attention` list of `GET /api/v1/state`. `{id}` is the `id` of a current item.",
		method:      http.MethodPost,
		responses: slices.Concat(
			jsonResponses(reflect.TypeFor[acknowledgeResponse](), http.StatusOK, http.StatusConflict),
			errorResponses(http.StatusNotFound, http.StatusInternalServerError, http.StatusServiceUnavailable),
		),
	},
	{
		pattern:     "/api/v1/reactions/{identifier}/{kind}/check",
		tag:         tagActions,
		summary:     "Check a pending reaction now",
		description: "Makes the next check of a pending pull request reaction due now, so it runs on the next poll tick instead of at its scheduled time. `{identifier}` and `{kind}` are the `issue_identifier` and `kind` of a row of `pending_reactions` in `GET /api/v1/state`.",
		method:      http.MethodPost,
		responses: slices.Concat(
			jsonResponses(reflect.TypeFor[checkNowResponse](), http.StatusAccepted, http.StatusConflict),
			errorResponses(http.StatusNotFound, http.StatusInternalServerError, http.StatusServiceUnavailable),
		),
	},
	{
		pattern:     "/api/v1/events",
		tag:         tagState,
		summary:     "Change signals and agent events",
		description: "Streams a signal each time something the API serves changes, so a client can refetch what it shows instead of polling, and streams the agent events of each run named with `run`. The server-sent events stream stays open until the client disconnects, the server shuts down, the caller loses access, or Sortie cannot check that access. The stream does not say why it ended. When access has ended, the next request gets `401` or `403`, and when Sortie could not check, it gets `503`. A change signal carries no data.",
		method:      http.MethodGet,
		query:       []string{"run"},
		headers:     []string{"Last-Event-ID"},
		params:      eventsQuery,
		responses: slices.Concat(
			[]apiResponse{{status: http.StatusOK, events: []apiEvent{
				{name: "change"},
				{name: "heartbeat"},
				{name: "agent_event", data: reflect.TypeFor[agentEventFrame]()},
				{name: "run_ended", data: reflect.TypeFor[runEndedFrame]()},
				{name: "reset", data: reflect.TypeFor[runResetFrame]()},
			}}},
			errorResponses(http.StatusBadRequest),
		),
	},
	{
		pattern:     "/api/v1/auth/sign-in",
		tag:         tagSignIn,
		summary:     "Sign in",
		description: "Starts a session and sets the session cookie. A successful sign-in ends the session the browser already holds. Every refused try gets `401` with one code, `sign_in_refused`, whatever the reason. After several failures in a row, every try for that user is refused for up to 5 minutes. `503` with the code `sign_in_busy` means that too many sign-ins run at once, and `Retry-After` says when to try again.",
		method:      http.MethodPost,
		requestBody: reflect.TypeFor[signInRequest](),
		responses: slices.Concat(
			jsonResponses(nil, http.StatusNoContent),
			errorResponses(http.StatusUnauthorized, http.StatusServiceUnavailable),
		),
	},
	{
		pattern:     "/api/v1/auth/exchange",
		tag:         tagSignIn,
		summary:     "Set a password with a link",
		description: "Spends a setup, invite, or reset link, sets the password of its user, ends that user's earlier sessions, and starts a new one. A link that replaces a password also revokes that user's personal API tokens, and a link that sets the first password revokes none. A setup link creates the first administrator and turns authentication on, so it needs `name`, the name of that administrator. An invite or a reset link refuses `name` with `400`. `token` is the part of the link after `#`. A password has 15 to 256 characters. `401` means that the link was used, was replaced, or has expired. `409` means that the name is taken. The `400` with the code `invalid_password_length` of an unused invite or reset link carries `user_name`, the user of the link, so a request with an empty `password` names that user and spends nothing. After `400`, `409`, or `503` with the code `sign_in_busy` the link still works. `503` with the code `authentication_unavailable` means that Sortie could not use its store, and the password may or may not have been set. After `500` with the code `session_not_started` the password is set, so sign in with it.",
		method:      http.MethodPost,
		requestBody: reflect.TypeFor[exchangeRequest](),
		responses: slices.Concat(
			jsonResponses(nil, http.StatusNoContent),
			errorResponses(http.StatusBadRequest, http.StatusUnauthorized, http.StatusConflict, http.StatusInternalServerError, http.StatusServiceUnavailable),
		),
	},
	{
		pattern:     "/api/v1/auth/sign-out",
		tag:         tagSignIn,
		summary:     "Sign out",
		description: "Ends the session of the cookie sent with the request and clears the cookie. Any caller with a credential may sign out, with or without a role.",
		method:      http.MethodPost,
		responses:   jsonResponses(nil, http.StatusNoContent),
	},
	{
		pattern:     "/api/v1/auth/tokens",
		tag:         tagTokens,
		summary:     "List your API tokens",
		description: "Returns every personal API token of the signed-in user, revoked and expired ones included, ordered by name without regard to letter case. It never returns a token itself. `role` is the most the token may do, `null` without such a limit. `created_at` is `null` when Sortie has no record of the creation, which can happen for a token from an earlier release. A user with any role or none may call this route with the session cookie, and an API token is refused.",
		method:      http.MethodGet,
		responses:   jsonResponses(reflect.TypeFor[apiTokensResponse](), http.StatusOK),
	},
	{
		pattern: "/api/v1/auth/tokens",
		tag:     tagTokens,
		summary: "Create a personal API token",
		description: "Creates a token that acts in the name of the signed-in user. `token` in the answer is served only this once, so store it now. Each request creates another token. `name` is required and follows the rule for user names, and two tokens may share one. " +
			"With `role`, the token gets the lower of that role and the role the user holds at each request. A `role` above the role the user holds now gets `400` with the `code` `invalid_role`, and so does any `role` from a user who holds none. Without `role`, the token gets the role of the user. " +
			"`expires_at` is an RFC 3339 time in the future, such as `2027-06-30T00:00:00Z`. Without it, the token does not expire. " +
			"An empty string is refused, so leave out a member you do not need. `401` also means that the session ended before the token was created, so there is no new token. `409` means that the user is disabled. " +
			"Disabling the user ends the token, and so does using a link that replaces the user's password.",
		method:      http.MethodPost,
		requestBody: reflect.TypeFor[issueAPITokenRequest](),
		responses: slices.Concat(
			jsonResponses(reflect.TypeFor[issuedAPITokenResponse](), http.StatusCreated),
			errorResponses(http.StatusBadRequest, http.StatusConflict),
		),
	},
	{
		pattern:     "/api/v1/auth/tokens/{token_id}/revoke",
		tag:         tagTokens,
		summary:     "Revoke a personal API token",
		description: "Revokes a token of the signed-in user, which is refused from its next request on. Revoking a revoked token changes nothing. `404` means that the user has no token with this identifier, which is also the answer for the token of another user. `{token_id}` is the `id` of a token from `GET /api/v1/auth/tokens`, never the token itself, because a proxy in front of Sortie may keep the path of a request.",
		method:      http.MethodPost,
		responses: slices.Concat(
			jsonResponses(nil, http.StatusNoContent),
			errorResponses(http.StatusNotFound),
		),
	},
	{
		pattern:     "/api/v1/users",
		tag:         tagUsers,
		summary:     "List users",
		description: "Returns every user, disabled ones included, ordered by name without regard to letter case. `role` is `null` for a user who holds none.",
		method:      http.MethodGet,
		responses:   jsonResponses(reflect.TypeFor[usersResponse](), http.StatusOK),
	},
	{
		pattern:     "/api/v1/users",
		tag:         tagUsers,
		summary:     "Create a user",
		description: "Creates a user with a role and no password. Issue an invite link to let the person set one. A name has 1 to 254 characters from `A-Z`, `a-z`, `0-9`, and `._@+-`, starts with a letter or a digit, and is not `host`, `network`, `sortie`, or `system`. `409` means that the name is taken: letter case does not distinguish names, and a disabled user keeps its name. It also means that `role` is `admin` while no administrator exists yet, which only a setup link changes.",
		method:      http.MethodPost,
		requestBody: reflect.TypeFor[createUserRequest](),
		responses: slices.Concat(
			jsonResponses(reflect.TypeFor[userResponse](), http.StatusCreated),
			errorResponses(http.StatusBadRequest, http.StatusConflict),
		),
	},
	{
		pattern:     "/api/v1/users/{id}/role",
		tag:         tagUsers,
		summary:     "Change a user's role",
		description: "Gives the user the role named in `role`, which applies from the user's next request. `409` means that the user is disabled, that the change would leave no administrator, or that `role` is `admin` while no administrator exists yet. `{id}` is the `id` of a user from `GET /api/v1/users`.",
		method:      http.MethodPost,
		requestBody: reflect.TypeFor[changeRoleRequest](),
		responses: slices.Concat(
			jsonResponses(nil, http.StatusNoContent),
			errorResponses(http.StatusBadRequest, http.StatusNotFound, http.StatusConflict),
		),
	},
	{
		pattern:     "/api/v1/users/{id}/invite",
		tag:         tagUsers,
		summary:     "Issue an invite link",
		description: "Returns a link with which the user sets a password. " + linkTerms,
		method:      http.MethodPost,
		responses: slices.Concat(
			jsonResponses(reflect.TypeFor[linkResponse](), http.StatusCreated),
			errorResponses(http.StatusNotFound, http.StatusConflict),
		),
	},
	{
		pattern:     "/api/v1/users/{id}/reset",
		tag:         tagUsers,
		summary:     "Issue a password reset link",
		description: "Returns a link with which the user sets a new password, even while failed sign-ins make the user wait. The old password, the open sessions, and the personal API tokens last until the link is used. Using it ends the sessions and, when it replaces a password, revokes those tokens. " + linkTerms,
		method:      http.MethodPost,
		responses: slices.Concat(
			jsonResponses(reflect.TypeFor[linkResponse](), http.StatusCreated),
			errorResponses(http.StatusNotFound, http.StatusConflict),
		),
	},
	{
		pattern:     "/api/v1/users/{id}/disable",
		tag:         tagUsers,
		summary:     "Disable a user",
		description: "Disables the user for good and ends the user's sessions, links, and personal API tokens. Disabling a disabled user changes nothing. `409` means that the user is the only administrator. `{id}` is the `id` of a user from `GET /api/v1/users`.",
		method:      http.MethodPost,
		responses: slices.Concat(
			jsonResponses(nil, http.StatusNoContent),
			errorResponses(http.StatusNotFound, http.StatusConflict),
		),
	},
	{
		pattern:     "/api/v1/service-accounts",
		tag:         tagService,
		summary:     "List service accounts",
		description: "Returns every service account, disabled ones included, ordered by name without regard to letter case. `role` is `null` for an account that holds none. `last_used_at` is the latest use of any of its tokens, and `null` until the first use. `declared` is `true` for an account that an `access` declaration in the configuration has named, also after the declaration dropped it.",
		method:      http.MethodGet,
		responses:   jsonResponses(reflect.TypeFor[serviceAccountsResponse](), http.StatusOK),
	},
	{
		pattern:     "/api/v1/service-accounts",
		tag:         tagService,
		summary:     "Create a service account",
		description: "Creates an account with a role for a script, a CI job, or a tool. Issue a token to let it use the API. A name has 1 to 254 characters from `A-Z`, `a-z`, `0-9`, and `._@+-`, starts with a letter or a digit, and is not `host`, `network`, `sortie`, or `system`. `409` means that the name is taken: letter case does not distinguish names, and a disabled service account keeps its name. It also means that `role` is `admin` while no administrator exists yet, which only a setup link changes.",
		method:      http.MethodPost,
		requestBody: reflect.TypeFor[createServiceAccountRequest](),
		responses: slices.Concat(
			jsonResponses(reflect.TypeFor[serviceAccountResponse](), http.StatusCreated),
			errorResponses(http.StatusBadRequest, http.StatusConflict),
		),
	},
	{
		pattern:     "/api/v1/service-accounts/{id}/role",
		tag:         tagService,
		summary:     "Change a service account's role",
		description: "Gives the account the role named in `role`, which applies to its tokens from their next request. `409` means that the account is disabled, that it is `declared` and its role changes only in the `access` declaration, that the change would leave no administrator, or that `role` is `admin` while no administrator exists yet. " + serviceAccountID,
		method:      http.MethodPost,
		requestBody: reflect.TypeFor[changeRoleRequest](),
		responses: slices.Concat(
			jsonResponses(nil, http.StatusNoContent),
			errorResponses(http.StatusBadRequest, http.StatusNotFound, http.StatusConflict),
		),
	},
	{
		pattern:     "/api/v1/service-accounts/{id}/disable",
		tag:         tagService,
		summary:     "Disable a service account",
		description: "Disables the account for good, so none of its tokens works anymore. The one exception is an `access` declaration that names the account: a start of Sortie that applies it enables the account again, and the ended tokens stay refused. Disabling a disabled account changes nothing. `409` means that the account is the only administrator, or that it is enabled and `declared`, so only the `access` declaration disables it. " + serviceAccountID,
		method:      http.MethodPost,
		responses: slices.Concat(
			jsonResponses(nil, http.StatusNoContent),
			errorResponses(http.StatusNotFound, http.StatusConflict),
		),
	},
	{
		pattern:     "/api/v1/service-accounts/{id}/tokens",
		tag:         tagService,
		summary:     "List API tokens",
		description: "Returns every token of the account, revoked and expired ones included, ordered by name without regard to letter case. It never returns a token itself. `role` is the most the token may do, `null` without such a limit. `created_at` is `null` when Sortie has no record of the creation, which can happen for a token from an earlier release. `declared` is `true` for a token that an `access` declaration has carried. " + serviceAccountID,
		method:      http.MethodGet,
		responses: slices.Concat(
			jsonResponses(reflect.TypeFor[apiTokensResponse](), http.StatusOK),
			errorResponses(http.StatusNotFound),
		),
	},
	{
		pattern: "/api/v1/service-accounts/{id}/tokens",
		tag:     tagService,
		summary: "Issue an API token",
		description: "Issues a token for the account. `token` in the answer is served only this once, so store it now. `name` is required and follows the rule for account names, and two tokens may share one. " +
			"With `role`, the token gets the lower of that role and the role of the account. Without `role`, it gets the role of the account. " +
			"`expires_at` is an RFC 3339 time in the future, such as `2027-06-30T00:00:00Z`. Without it, the token does not expire. " +
			"An empty string is refused, so leave out a member you do not need. `409` means that the account is disabled, or that it is `declared` and its tokens are added only in the `access` declaration. " + serviceAccountID,
		method:      http.MethodPost,
		requestBody: reflect.TypeFor[issueAPITokenRequest](),
		responses: slices.Concat(
			jsonResponses(reflect.TypeFor[issuedAPITokenResponse](), http.StatusCreated),
			errorResponses(http.StatusBadRequest, http.StatusNotFound, http.StatusConflict),
		),
	},
	{
		pattern: "/api/v1/service-accounts/{id}/tokens/{token_id}/revoke",
		tag:     tagService,
		summary: "Revoke an API token",
		description: "Revokes the token, which is refused from its next request on. Revoking a revoked token changes nothing. A `declared` token is revoked like any other, and the `access` declaration does not bring it back. " + serviceAccountID +
			" `{token_id}` is the `id` of a token from `GET /api/v1/service-accounts/{id}/tokens`, never the token itself, because a proxy in front of Sortie may keep the path of a request.",
		method: http.MethodPost,
		responses: slices.Concat(
			jsonResponses(nil, http.StatusNoContent),
			errorResponses(http.StatusNotFound),
		),
	},
	{
		pattern:     "/api/v1/{identifier}",
		tag:         tagState,
		summary:     "Issue detail",
		description: "Returns runtime and debug details of one issue and its run history. `{identifier}` is the issue identifier, such as `MT-649`, not the internal issue ID. An issue that is no longer active is answered from run history.",
		method:      http.MethodGet,
		responses: slices.Concat(
			jsonResponses(reflect.TypeFor[issueDetailResponse](), http.StatusOK),
			errorResponses(http.StatusNotFound, http.StatusServiceUnavailable),
		),
	},
}
