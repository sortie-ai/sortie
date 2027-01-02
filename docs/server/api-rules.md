# JSON API rules

The JSON API under `/api/v1/` serves the running state, the run history, and the operator actions of one Sortie process. The dashboard reads the same routes as any script. This page holds the rules that connect several routes, rows, or requests.

The meaning of one parameter, member, or status code is in [openapi.json](../openapi.json). Look it up by the operation (`GET /api/v1/runs`) or the schema name (`RunResponse`) with the `jq` commands in [the index](../README.md). That file is generated, and its member texts come from `internal/server/testdata/api_descriptions.json`, not from Go comments. When a change gives a member another meaning, edit the text there, not this page.

Within `v1`, a stable route is only added to, except through a deprecation or an acknowledged break. So a client MUST ignore members, listed values, and stream event names that it does not know, and treat an unknown error code by its status. Which changes count as compatible, and how long a deprecation lasts, is decided in [ADR-0043](../decisions/0043-keep-stable-routes-of-the-json-api-backward-compatible-within-v1.md).

Which status an issue has, and what `pr_loop` describes, is in [issue-status.md](issue-status.md). `GET /api/v1/events` is described in [event-stream.md](event-stream.md).

## Requests

### Query parameters

`GET /api/v1/runs`, `GET /api/v1/runs/issues`, `GET /api/v1/stats`, and `GET /api/v1/stats/span` check every parameter before they read anything:

- A parameter that the route does not define, a parameter given more than once, and a value that breaks its rule answer `400` with `invalid_parameter`. The message names the parameter and the rule. Without this check, a typing error would serve unfiltered rows as filtered ones.
- An empty value is the same as an absent parameter, because a form's "any" option sends `rule=`.
- Filters combine with AND and match exactly, case included. The search parameters `q` and `text` of `GET /api/v1/runs/issues` are the exceptions, and [their descriptions](../openapi.json) say what they match.
- A start bound MUST be before its end bound: `since` before `until`, and `ended_since` before `ended_until`.
- The time filters of `GET /api/v1/runs` take an RFC 3339 timestamp only, with any offset, and fractions of a second are allowed. The statistics routes take the wider range bounds of `sortie stats`, which are described in [run-statistics.md](../observability/run-statistics.md).

`GET /api/v1/events` checks its `run` parameter and ignores every other one. All other routes ignore the query string, so a credential placed there is never read.

### Request bodies

The sign-in, exchange, user, service account, and token routes that take a body take one JSON object whose members are strings. Sortie checks the body before it acts on it, in this order:

1. The media type is `application/json`. Parameters such as `charset` are ignored.
2. The body is at most 8 KiB.
3. The body is valid UTF-8 and holds one JSON object, with no unknown member and nothing after it. A `null` or any other value that is not a string is refused.

An absent member reads as an empty string, which the rule of a required field refuses. An invite or a reset link takes no `name`, so there an absent one is right. `role` and `expires_at` of a token request are optional: absent means no limit and no expiry, and an empty string is refused. A client leaves an optional member out.

The text of the JSON decoder's error goes to neither the client nor the log. It quotes member names, and a client that swaps a name and a value puts the password there.

The operator actions and the other routes ignore a body that is sent.

### Paths

- A value in a path is one segment. A client percent-encodes it, and Sortie matches it exactly.
- The routes of users, accounts, and tokens take the random `id` of a principal or a token in the path. Names and tokens never stand in a path or a query, because a proxy may keep the address of a request.
- A route of its own hides an issue of the same name from `GET /api/v1/{identifier}`. An issue whose identifier is exactly `state`, `runs`, `stats`, `prices`, `refresh`, `events`, `users`, or `service-accounts` cannot be read there. A wrong method on such a route answers `405` and never falls through to the issue route.

## Errors

An error of an API route has the body `{"error": {"code": "...", "message": "..."}}` (schema `ErrorResponse`). The one exception is a shutdown `409` of an operator action, which carries the usual body of that action. A client decides by `code` and status, never by `message`.

Access is decided before the route runs, so a caller without the needed role gets `401` or `403`, and never a `404` or `405` that tells which paths exist. The access codes, such as `authentication_required`, `insufficient_role`, `insecure_transport`, `host_not_allowed`, `origin_required`, `session_required`, and `cross_origin_request_rejected`, are described in [authentication.md](authentication.md#refusals). Every `401` carries `WWW-Authenticate`. Sign-in and exchange are open to any caller, so a wrong method there answers `405` to everyone.

A path that no route takes answers `404`, and a wrong method on a health probe answers `405`, both in plain text without the envelope. Both need the role `viewer` first, and a caller without it gets the access error.

### Codes of the read routes

| Status | Code | Cause |
| --- | --- | --- |
| `400` | `invalid_parameter` | A query parameter breaks a rule. Nothing was read. |
| `404` | `issue_not_found` | No live entry and no run knows the identifier. |
| `404` | `run_events_not_retained` | Sortie keeps no events of this run. |
| `405` | `method_not_allowed` | Wrong method. `Allow` lists the right ones. |
| `500` | `internal_error` | The answer could not be encoded. |
| `503` | `history_unavailable` | A read of the run history failed. |
| `503` | `authentication_unavailable` | The caller's name or the authentication state could not be read. |

`history_unavailable` covers every read behind the answer: runs, totals, issue outcomes, retained events, and reaction activity. A failed read is never served as "no runs", as a `null` outcome, or as `404`, because each of those states a fact. The log record is `run history request failed`. When the client of `GET /api/v1/runs/issues`, `GET /api/v1/prices`, or a statistics route disconnects, the read stops, no answer is written, and the log has only a `debug` record. That does not count as a failed read. `GET /api/v1/state` is the exception for reaction activity, see [issue-status.md](issue-status.md#what-it-holds).

### Codes of the operator actions

| Status | Code | Cause |
| --- | --- | --- |
| `404` | `retry_not_found` | No scheduled retry has this identifier. |
| `404` | `reaction_not_found` | The issue has no pending reaction of this kind, or the kind is unknown. |
| `404` | `attention_item_not_found` | No current attention item has this ID. |
| `500` | `retry_not_saved`, `check_not_saved`, `acknowledgement_not_saved` | The store did not save the request. Nothing changed. |
| `503` | `retry_now_unavailable`, `check_now_unavailable`, `acknowledge_unavailable` | The event loop did not take the request. Nothing changed. |

### Codes of the identity routes

| Status | Code | Cause |
| --- | --- | --- |
| `400` | `invalid_body` | The body breaks the form above, or `name` was sent with an invite or reset link. |
| `413` | `body_too_large` | The body is over 8 KiB. |
| `415` | `unsupported_media_type` | The body is not `application/json`. |
| `400` | `invalid_user_name`, `invalid_service_account_name`, `invalid_token_name` | The name breaks the name rule. |
| `400` | `invalid_role` | Unknown role, or a personal token above the role of its user. |
| `400` | `invalid_expiry` | The expiry is not a time in the future. |
| `400` | `invalid_password_length` | The password is too short or too long. |
| `401` | `sign_in_refused` | The sign-in was refused, whatever the reason. |
| `401` | `link_not_valid` | The link was used, was replaced, or has expired. |
| `401` | `authentication_required` | The session ended before the personal token was created. |
| `404` | `user_not_found`, `service_account_not_found`, `token_not_found` | No such object, or the token belongs to another account. |
| `409` | `user_name_taken`, `service_account_name_taken` | The name is in use. |
| `409` | `user_disabled`, `service_account_disabled` | The account is disabled. |
| `409` | `last_administrator` | The change would leave no administrator. |
| `409` | `last_administrator_with_password` | The change would leave no [administrator with a password](authentication.md#administrators). |
| `409` | `setup_required` | The role `admin` was asked for before the first administrator exists. |
| `409` | `declared_service_account` | The `access` declaration manages this account. |
| `500` | `session_not_started` | The password is set, and no session was started. |
| `503` | `sign_in_busy` | Too many sign-ins run at once. `Retry-After` is set. |
| `503` | `authentication_unavailable` | Any failure that no other code names. |

When an identity route itself answers `authentication_unavailable` to a request that changes something, the change may or may not have taken effect, because a commit that fails is reported the same way. When access could not be decided, the same code means that the route did not run, and the message says so. The log record is `failed to serve identity request`. No message of an identity route repeats a value from the request.

The error object carries `setup` only on the `401` of a store that still needs setup. It carries `user_name` only on the `invalid_password_length` of a valid and unused invite or reset link.

## Null, absent, and zero

The state of a figure decides its form, so that a client never computes with a number Sortie does not have:

- **`null` on a limit** (`budget_tokens`, `budget_sessions`, `budget_usd`) means that no limit is set. It is never `0`, which would compute as a ceiling of zero.
- **`null` on a usage figure** means that the value is unknown.
- **A sum of `0` is served as `null` while some spend is unknown.** This holds for the token sums of an issue on running and budget-held rows and in `HistoryTotalsResponse`. A measured zero is served as `0`.
- **An absent tracker fact** on a row (title, link, type, labels, or state) means that Sortie holds no value. Labels have both forms: `[]` is an issue that was read and has no labels, and an absent list is an issue that was not read. What the absence of another member means is in its description.
- **A top-level list of the state answer** is `[]` when it is empty, never `null` or absent.

Headroom is a limit minus its usage, such as `budget_tokens` minus `used_tokens`. It has no value when either is `null`. It can be negative, because a running session is stopped at the first usage figure at or past the limit. The API serves no headroom member.

Each row names its issue in flat members (`issue_id`, `issue_title`, `issue_url`, and so on), never in a nested object. The only nested one is `issue` in the issue detail, which uses the names of the prompt template's `issue` variable.

## Lower bounds

Some figures can be lower than the real spend. For most of them, another member says so, and a client that shows the figure reads that member too:

| Figure | It is a lower bound when |
| --- | --- |
| `used_tokens` of a running row | `used_tokens_complete` is false |
| `issue_estimated_cost_usd` | `issue_cost_status` is `partial` |
| `estimated_cost_usd` of a session, run, model part, or history total | `cost_status` is `partial` |
| Token counts of a finished run | `usage_completeness` is `lower_bound` |
| Token sums in `totals` of an issue | `tokens_complete` is false |
| `used_usd` of a budget hold or a spend window | `used_usd_complete` is false |
| Amounts in other units | `lower_bound` is true |

`used_tokens` of a budget-held row can be a lower bound too, and the row has no member that says so. When the token budget holds the issue, the attention item says it in `evidence.used_tokens_complete`.

On a running row, these relations hold:

- `used_tokens` is `null` only when `issue_cost_status` is `unmeasured`.
- `issue_cost_status` is `estimated` only when `used_tokens_complete` is true.
- `tokens_pending` does not make `used_tokens_complete` false. It tells on its own that a turn in progress is not counted yet.

While Sortie has a source of rates, `active_estimated_cost_usd` in the state answer is the sum of `estimated_cost_usd` over the running rows whose `cost_status` is `estimated` or `partial`, and it is absent when there is none. `cost_unpriced_running` counts the running rows whose `cost_status` is `unpriced`. Without a source of rates, both are absent.

## The moment an answer describes

**Live state.** The orchestrator publishes a snapshot after each change, and a request reads the latest one. The read never waits for the event loop, so it cannot time out or fail. What the answer adds from the store can fail, see [the codes](#codes-of-the-read-routes). While a poll tick waits for the tracker, the forge, or the store, a read returns the state before that change. These values are computed at the read: `generated_at`, `agent_totals.seconds_running`, the current windows in `rate_limits`, and `last_event_at` of a running row with the stall times that count from it. `config` and `health`, with the attention items made from `health`, are read at the request too, so they can be newer than the lists.

**Live state before history.** `GET /api/v1/{identifier}` and `GET /api/v1/runs/issues` read the live state first and the run history second. A run that ends between the two reads can appear as running and as finished. In the opposite order it could be missing from both.

**Configuration.** `config` in the state answer follows the last successful load at once, with the exceptions that its schema `ConfigResponse` names. `config.token_rates` is one more: it follows with the live estimates, at the next poll tick or worker exit. The budget limits on running and budget-held rows follow at the next poll tick, so for up to one poll interval after a reload the row and `config` can differ. A client shows a row with the row's own limits.

**Names on a row.** `rule_name`, `stage_lineage.previous`, and `reaction_config_key` keep the value they had when the run was dispatched or the row was stored. After a reload or a restart with an edited file they can name a rule or reaction that `config` no longer holds, and `rule_name` can be `default` while `dispatch.default` is `null`. A client draws such a row from the row itself.

**Chains in history.** `stage_chain` of a run and `last_stage.chain` of an issue follow the configuration in effect. A reload that edits the chains changes them for old runs too.

**Prices.** `GET /api/v1/prices` reads the rates in effect, so a successful load, or a download that finished or failed, shows on the next request. Live estimates in the state answer take new rates at the next poll tick or worker exit. The prices route shows the result of the same code that prices a run, and MUST NOT compute a rate itself.

## Paging and order of run history

Runs are ordered by descending `run_id`, the order in which Sortie recorded them. A run is recorded when it ends, and a failed CI check when it is found, so this is the order of completion. After the system clock was set back, `completed_at` can be out of order.

`next_cursor` is the `run_id` of the last run served. A client treats it as opaque text and sends it back with the same filters. Sortie does not check that the filters are the same. A `cursor` that is not an integer of 1 or more answers `400`.

- **`GET /api/v1/runs`**: the next page holds smaller run IDs only. A run recorded between two requests moves no row to another page. A client sees it when it reads the first page again.
- **`GET /api/v1/runs/issues`**: a group is an issue with at least one matching run, ordered by its newest matching run, whose `run_id` is the cursor. The next page leaves out every issue that has a matching run at or above the cursor, so a traversal with the same filters serves no issue twice. A run recorded in between moves its issue to the first page. If the issue was not served before, the traversal misses it until the client reads the first page again.

Other cursors also continue on `GET /api/v1/runs`: `history.next_cursor` of the issue detail with `issue_id`, and `next_cursor` of a group with `issue_id` and the group request's `rule`, `status`, and `stage`.

The issue detail holds at most 50 runs and 50 recent events, and a group holds at most 5 runs. These limits are not part of the published contract. The detail is fetched again up to once a second, so it does not carry all retained events. `GET /api/v1/runs/{dispatch_id}/events` does.

A filter that matches few runs reads the history down to its start, with SQLite through the one database connection that the orchestrator uses too. It therefore takes longer than a page of recent runs. A search with `q` or `text` also reads the key and title of every run, once for each page.

## Operator actions

These routes need the role `operator`, take no body, and make no call to the tracker, a forge, or an agent before they answer. The other routes that change something are sign-in, sign-out, the link exchange, and the administration of users, service accounts, and tokens.

| Route | What it changes | Success |
| --- | --- | --- |
| `POST /api/v1/refresh` | Queues a poll tick with its reconciliation | `202` |
| `POST /api/v1/retries/{identifier}/run` | Makes a scheduled retry due now | `202` |
| `POST /api/v1/reactions/{identifier}/{kind}/check` | Makes the next check of a pending reaction due now | `202` |
| `POST /api/v1/attention/{id}/acknowledge` | Marks an attention item as seen | `200` |

Refresh, retry, and check answer `202` because the work follows the answer. An acknowledgement is saved before the answer, so it is `200` and survives a restart.

`outcome_text` states only what the answer confirms, never an effect still to come. Whether a retry starts, or what a check finds, is decided later.

### Refresh

A refresh is best effort. One request can wait at a time, and a request that finds one waiting joins it and answers `202` with `coalesced` true. It records no audit event.

### Retry, check, and acknowledge

The event loop, the one place where the orchestrator changes its state, takes each of these requests, so the check that the target exists and the change happen in one step.

- **The wait has no fixed bound.** The answer comes at once while the loop is idle, else after the iteration in progress, such as a poll tick. The server renews its write deadline after the wait, so a wait longer than the write timeout still gets its answer.
- **A request can be withdrawn.** When the client disconnects or shutdown begins before the loop takes the request, nothing changes.
- **Shutdown answers `409`**, for a request made during shutdown and for one that the loop had not taken when it began. Nothing changed.
- **The save comes first.** Sortie saves the audit event, which names the caller, before it changes the state. If the save fails, the answer is `500`, nothing changed, and the person can ask again. The log record is `failed to record retry request` or `failed to record reaction check request`, and for an acknowledgement the one that [attention.md](../observability/attention.md#acknowledging-an-item) names.
- **A repeat succeeds.** A retry that an earlier request made due, a reaction that is already due, and an item that is already acknowledged answer as a success. A repeat saves nothing, records no audit event, and sends no change signal.
- **A `404` can mean "too late".** The retry may have run, the reaction may have ended or started a fix, or the item may have cleared before the loop took the request. The client fetches the state again.

What happens to a retry that was made due is described with [retry on request](../orchestration/retry-and-backoff.md#retry-on-request). How long an acknowledgement lasts is described in [attention.md](../observability/attention.md).

`{kind}` is the `kind` of the row and not its `config_key`, because `label-review` and `label-fix` share one key. What the check changes in the watch is described with [a check on request](../reactions/waits.md#a-check-on-request).

## What the answers leave out

Sortie masks known secrets in text from a tracker, a forge, or an agent before it serves it. Which texts are masked and which are served as they are is listed in [security.md](../security.md#text-that-the-api-serves).

Everybody with the role `viewer` can read these answers, so these objects leave data out:

- `config` is a list of allowed settings and holds no credential. It has no `endpoint` setting, no key, and no query filter of the tracker, although `project_url` shows the address of the project there. It has no agent command, hook, or triage script, no workspace or database path, no notification destination, no extra key of a reaction, and no settings block of an adapter. A new setting MUST be added to it on purpose, never by serving a configuration type as a whole.
- A row of `pending_reactions` has check names and counts. It never has a log excerpt or the link to a check's details, because a log excerpt is not safe to show.

`GET /api/v1/prices` serves the address of a price table as scheme, host, and path only. It serves `replace_file` as configured, after `$VAR` and before `~` and relative paths are resolved, so no resolved path of the host is shown.
