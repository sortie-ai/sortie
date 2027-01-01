# GitHub adapter notes

What to know before you change `internal/scm/github`: the design decisions behind it, the places GitHub's model does not line up with ours, and the traps that cost someone a day.

Last updated: 2027-01-01

## Shape of the package

One package registers three kinds under the name `github`: the tracker, the SCM adapter, and the CI status provider. The `internal/scm/` boundary rules apply unchanged: no cross-adapter imports, no importing the orchestrator, and every external response normalized to a domain type before it leaves the package. The orchestrator and `cmd/sortie` reach all three through `internal/registry` and never call into this package directly.

There is no GitHub client library in the dependency set and there should not be one; the zero-runtime-dependency model is the reason. Transport, the link-header paginator, and the page-number paginator come from `internal/httpkit`; label-state derivation and normalization from `internal/issuekit`; and the decisions every SCM adapter shares (tracker-to-SCM error conversion, merge-conflict promotion, the already-merged marker, bot classification, sortable event ids, the CI aggregate and the merge gate) from `internal/scm/scmcore`.

Two HTTP clients live side by side: one for REST, one for GraphQL. The GraphQL base path is derived from the configured endpoint rather than hardcoded, because a GitHub Enterprise Server endpoint puts GraphQL at a sibling path of the REST root rather than under it.

## The pinned REST API version is a payload contract

The adapter sets a REST API version header on every request, in one place in the client constructor, and no configuration key overrides it. That pin is deliberate: it makes the payload shapes the normalizers depend on stable, and it makes a payload change an explicit decision rather than something that arrives one morning.

The corollary is that **bumping the pin is a payload-shape change, not a version bump**. A new version can remove a field the adapter reads, and a removal announced for one payload is not always confined to it.

To find out, probe. Because the pin lives in one place, the probe is a single header change: issue the same request twice against the same live resource, varying only the version header between the outgoing value and the incoming one, and **diff the JSON key sets rather than the values**. A removal surfaces as a missing key and never as an error, so a comparison that looks at values will not see it. Run that across every route the adapter reads, not only the one a release note mentions, and against a resource in each state the adapter cares about: a field can be present-but-null in one state and absent in another, so a merged pull request and an open one are two separate probes, as are an issue with a parent and one without.

One consequence: the pull request payload under the current pin carries no merge commit identifier, so `GetMergeability` sources it from a second, gated GraphQL call when the REST read reports the pull request merged. Two details of that call matter. It asks only for the real merge commit and never for the potential (test) merge commit, so GitHub's speculative merge commit is structurally unreachable through this path. And the merged gate bounds the cost: an open, draft, or closed-unmerged pull request costs no GraphQL call at all.

## Where GitHub's model does not match ours

**Workflow state comes from labels, not from issue statuses.** GitHub has issue statuses, in public preview, and the adapter does not read or write them. It derives workflow state from repository labels and couples that to the native open or closed flag: a terminal target closes the issue, an active target on a closed issue reopens it. An open issue with no state label is in no state and is never dispatched: labeling an issue is how an operator hands it to Sortie. A closed issue reads terminal whatever its labels, as the terminal label it carries or else as the first configured terminal state, so a workflow names at least one terminal state. This is the same convention the Gitea adapter uses, deliberately, so operator configuration is uniform across the open/closed trackers.

**The adapter creates no labels.** The repository is expected to carry the state labels before Sortie starts. Creating them would need broader permissions and would write into a namespace the repository's own conventions own. This is the opposite of the Gitea adapter's choice, and the difference is not arbitrary: GitHub's label-add route fails loudly on a name it will not accept, so an operator sees the failure. Gitea's does not, which is why that adapter creates on demand instead.

**GitHub's own priority is the option of the `Priority` issue field.** The value is in `issue_field_values` on the issue payloads the adapter already reads, so it costs no request. It counts when the field name is `Priority`, ignoring letter case, and the data type is `single_select`. A renamed field is not found, and a field the token cannot see reads as no priority. The numeric priority stays unset, and priority labels reach the domain through the label list like any other label.

**The level order comes from the field's definition, never from the code.** The candidate fetch reads it through GraphQL (`repository.issueFields`) after either listing route, and only when a candidate has a value, so a repository that does not use the field pays nothing. A level's position is the option's `priority`, not its place in the array, and an option without one has no rank. A failed read never fails the listing. The adapter keeps the last order read, which is empty before the first success, and warns once until a read succeeds.

**The issue type is optional.** Organization and personal repositories both support issue types, but an issue nobody has given a type returns `null`, and the field normalizes to empty. Do not build anything that assumes it is populated.

**Issues are addressed by repository-scoped number, not by the global id.** Both the domain ID and the domain identifier are that number; the global id is never read. `DisplayID` is qualified to `owner/repo#N` so a bare number is never ambiguous across repositories, and the qualifier does not overwrite a value already present.

**A comment's identity is its decimal `id`, never its `node_id`.** A comment carries a numeric `id` and a `node_id` in the create response and in every read. `CommentIssue` returns the decimal `id`, and every read reports the same value as the comment's identity, because Sortie recognizes its own comments by exact match with the identity it recorded when it posted them.

**A comment's author kind is only as precise as the account type.** A personal access token posts as its owner, whose type is `User`, so the kind cannot tell automation running on a personal token from the person. An app acting for a person posts as that person's `User` account with the app attached to the comment, and reads as `app`. An app's own account has type `Bot` and reads as `bot` whether or not the comment names an app. A comment with no user, or a user of any other type such as `Organization`, reads as unknown.

**Mergeability is computed asynchronously.** GitHub recomputes it after a push, so a read taken too soon returns a value that maps to unknown. Callers treat unknown as a deferral condition and re-read on the next tick; it is not a failure and must not be turned into one.

**A deleted issue answers `410`, not `404`.** The issue reads treat both as not found: `FetchIssueByID` reports a missing issue, and the batch state read leaves that issue out. Read as an API error, one deleted issue fails the whole batch.

## Blocker resolution, and the pre-filter that pays for it

`FetchCandidateIssues` never reads the dependencies route. Every candidate comes back with its blockers unresolved, and a shared resolution layer between the registry and the orchestrator calls `FetchIssueBlockers` per candidate afterwards, after the cheaper eligibility and capacity gates have already discarded most of them, bounded by a per-pass read budget. `FetchIssueByID` reads the route directly and clears the flag itself.

What makes that affordable on GitHub is a per-issue dependency summary that both candidate routes already carry on the payload. A candidate whose summary proves it has no dependencies at all skips the extra read entirely, so an operator who has created no dependencies pays nothing. The Gitea adapter has no equivalent because its candidate payload carries no dependency field, and that asymmetry is a difference in wire format rather than in mechanism.

Two traps in that summary:

- It carries both a total dependency count and a count of the ones GitHub still considers open, and **the two diverge**. The pre-filter reads the total. The dispatch gate's question is "does this issue have any dependency at all", not "does it have an open one": a closed dependency still needs a read to confirm its state maps to a configured terminal label rather than being assumed terminal from its native closed status.
- It is null on a pull request, which the issues route co-mingles with issues. The pull-request filter runs before normalization reaches the field, and a null summary is read the same as an absent one regardless, so the flag stays set and the issue gets its read.

**A not-found from the blockers route is a failure, not an empty list.** That route addresses a list resource, and a list resource spells "none" as a 200 with an empty array. A 404 there means the issue is gone or the route is absent, neither of which the adapter is entitled to read as "no blockers". Contrast the parent route, a single-resource route where a 404 legitimately means there is no parent and is mapped to a nil parent. Getting these two backwards is easy and the failure is silent in one direction.

## Two candidate paths, and why the default is the boring one

With no operator query filter set, candidates come from the plain issues list route with client-side state filtering. With one set, they come from the search route, which accepts the full qualifier syntax.

The reason the plain route is the default is the rate-limit budget, not the expressiveness: search carries its own, far stricter per-minute budget separate from the primary hourly one. Routing candidate polling through search when nothing requires it spends the wrong budget.

The search route also caps total results and reports whether a result set is incomplete. The adapter keeps the partial page and warns; it does not treat an incomplete result as a failure. A total over 1,000 draws its own warning, once until a listing stays within the limit, and the newest issues are the ones missing.

A query filter that contains `field.` is sent with `advanced_search=true`, without which it matches nothing. No other filter gets the flag, because it changes how several `repo`, `org`, or `user` qualifiers combine.

One deliberate asymmetry: when `FetchIssuesByStates` looks up terminal states through search, the operator's query filter is **not** appended. An operator filter must not be able to hide a terminal issue from that lookup.

## Two CI vocabularies, one gate

GitHub reports CI through two different surfaces with two different value vocabularies for the same underlying gate: the older combined commit status and the newer check runs. The adapter reads both, normalizes each with its own mapping into the domain check-run type, and then reduces the union through the shared merge gate. Neither the top-level aggregate state on the combined-status payload nor the total count on the check-runs payload is read; both are computed from the arrays instead.

Two mapping decisions worth keeping:

- A check run asking for a manual UI action is a **failure**, because the agent cannot perform that action.
- A superseded check run is **pending**, because the run that superseded it carries the authoritative conclusion.

Anything unrecognized, including the empty string, folds to pending rather than to a passing verdict. Keep that direction if you extend the mapping.

The empty string is the gate's "no required checks exist" answer, and the auto-merge loop treats it as a satisfied CI precondition when CI is not explicitly required. It is not the same as "everything passed".

The CI status provider reads the same check-runs route through the same normalization helpers but reduces it with the plain aggregate rather than the merge gate, and additionally locates the failing step of the first failing GitHub Actions check and cuts its output out of the job log, falling back to the end of the log when it cannot. That log read works because GitHub Actions creates check runs one-to-one with workflow jobs, so the check run id doubles as the job id. That coupling is a GitHub Actions property, not a check-runs property: a third-party check has no job log behind it.

Neither the merge gate nor `FetchCIStatus` sends the `filter` parameter on the check-runs route, so GitHub's default decides there whether a superseded run still contributes. If you touch those readers, settle what the default is against a commit whose checks were re-run before assuming. Only `FetchPullRequestChecks` sends `filter=latest`.

## The checks of a pull request head

`FetchPullRequestChecks` answers a wider question than the two readers above, so it reads more routes under `/repos/{owner}/{repo}`:

| Read | Route | What it contributes |
| --- | --- | --- |
| Check runs | `commits/{sha}/check-runs?filter=latest` | Every run, except one whose check suite belongs to a replaced workflow run. For an app other than GitHub Actions, the newest run per app and name. |
| Commit statuses | `commits/{sha}/status` | One check per context, with its name and link. The free-text description is not read, so it cannot enter a prompt. |
| Workflow runs | `actions/runs?head_sha={sha}` | A newer run replaces an older one of the same workflow and event. Of the rest, only `push` and `pull_request` runs are kept. |
| Required list | `rules/branches/{base}` and `branches/{base}` | The names from rulesets and classic protection together, compared by name. |

`filter=latest` leaves out the earlier tries of a re-run job. It keeps every check suite and all jobs that share a name, also inside one suite (measured in public repositories).

**A workflow run can stand for checks that do not exist yet.** A kept run that is not completed, or concluded `action_required`, is one unfinished check with the workflow's name. A finished run counts only when its check suite reported no check run (in the fallback below, when it has no job): failed, timed out, and failed to start are a failed check, `cancelled` is a canceled one, and every other conclusion adds nothing. Workflow runs are read before check runs, so a run seen as completed has all of its check runs by the time they are read.

**Absence and refusal differ per route.** A `404` on workflow runs means there are none. A refusal or a `404` on either required-list read, or an empty base branch, marks the required list as unread. Every other failure is an ordinary error, so an outage is never read as a branch that requires nothing. A refused read of statuses or workflow runs fails the whole read and names the missing right.

**Fine-grained personal access tokens cannot read check runs of a private repository.** GitHub offers no Checks permission for them, and the route answers `403`. A public repository needs no permission. The rights the other reads need are `Commit statuses: read` (statuses and the GraphQL rollup), `Actions: read` (runs, jobs, and job logs), and `Metadata: read` with `Contents: read` for the required list.

A refused check-runs read starts a fallback. Names, results, links, and logs come from `actions/runs/{id}/jobs` of the kept runs and from the commit statuses, which misses every check run of another app. The GraphQL `statusCheckRollup.state` of the commit covers those, without naming them: `SUCCESS` is passed, `PENDING` and `EXPECTED` are running, `FAILURE` and `ERROR` are failed, `null` without an error is empty, and an error at the rollup's path means the token cannot read it. The rollup also counts checks that `ignore_checks` leaves out, so once one of those has not passed, a running or failed state says nothing about the others and reads as refused.

## Locating the failing step in a job log

The job log is one stream. Nothing in a line names its step, so the step has to be cut out by time and by the runner's own marker lines. The job object lists each step with a start and a completion time, and those are the only locator.

**Step times are whole seconds, log stamps are not.** Every log line carries a 100 ns timestamp, and consecutive steps share their boundary second. The window therefore runs from the step's start to one second past its completion, and the runner's header and error lines decide the edges inside the shared seconds.

**A `##[group]Run` header is not the step name.** The text after it is the action reference or the first script line, so it never matches the name of a named `run:` step. Count headers instead: when the failing step is not concurrent, the steps that started in its start second finished in it, so their headers come first and the failing step's own header follows. The job's first executed step prints no header, and the setup step prints none either.

**Headers come in more than one shape.** A post step opens with `Post job cleanup.`, and the control steps that wait for or cancel background steps print one of three single-line forms. A count of `##[group]Run` lines alone opens the step one header late when a wait step started in the same second, and falls back on a recorded job where that happens.

**The closing `##[error]` line ends the step.** A failing or cancelled step ends with a runner error line. Ending the output at the last one drops the next steps' lines that share the completion second, which in practice are the `if: failure()` upload and the post-job cleanup.

**Background and `parallel:` steps interleave.** They write through the same logger as everything else, so their lines are mixed in line by line, and their headers print out of step order, because a background step waits for a slot before it starts. A concurrent step therefore opens at its window start, has no head, and says so in the note. The job object also lists the `Parallel group` step and the implicit wait for all background steps as ordinary steps, and a waiting step fails with the step it waits for and carries a larger number, so the first failing step by number is the step that failed.

**A timeout marks the running step cancelled.** A `timed_out` check run can hold no failing step; the cancelled one is where the job spent its time. A `continue-on-error` failure reports success and is never chosen.

**The per-step log route answers 404.** The documented `/actions/jobs/{job_id}/steps/{step_number}/logs` route returned not-found on every job probed, and it is absent from GitHub Enterprise Server, so the time window is the only locator.

**The log can start with a byte order mark, and Windows runners end lines with CRLF.** Strip the mark from the first line only and one trailing carriage return from every line before parsing the timestamp.

## Label writes

**Removal is one delete per stored spelling, after a read.** The issue-label delete route removes one label per call and is addressed by name, so the adapter reads the issue's labels first, selects every spelling that names the requested label regardless of letter case, and deletes each by the spelling it read. It then trusts the label list of the last delete response if that list lacks the label, and otherwise re-reads the issue. The same constructor serves the tracker role and the pull request label command, so a pull request's label removal and an issue's use one request path. The replace route (`PUT` on the labels collection) is never sent: it overwrites the whole set and drops a label a person adds between the read and the write.

**The 404 of the delete route is ambiguous.** It answers 404 both when the label is already gone from the issue and when the issue is missing or the token lost access to the repository, and the body does not separate the two reliably. The adapter never reads the body to decide. A 404 is settled by the re-read: the label gone is a successful removal, and a missing issue makes the re-read itself return not-found.

**Two behaviors are unobserved.** Whether the delete route resolves the name case-insensitively was probed only on the labels collection, which is why the adapter sends the stored spelling and not the caller's. Whether the add and delete responses list every label of an issue or stop at a page like the list route is unknown, so a response that satisfies the check is trusted and one that does not triggers a re-read before any failure is reported.

**The list route is paginated.** The confirming read walks the link header at the route's maximum page size, because an issue carrying more labels than one page would otherwise hide the label from the check.

## Comment author write access

**Read `permission`, not `role_name`.** The collaborator permission route, `GET /repos/{owner}/{repo}/collaborators/{login}/permission`, reports the legacy base roles in `permission`: a maintainer reads as `write` and a triager as `read`. The newer role name sits beside it in `role_name`, but the adapter grants on `permission` being `admin` or `write` and treats every other value, the empty string included, as a refusal.

**A non-collaborator and an unknown login both refuse.** A non-collaborator answers `200` with `read`, a bot account such as `dependabot[bot]` answers `200` with `none`, and an unknown login answers `404`. None of them is a failure, so the adapter answers false for each.

**The route needs push access.** A token whose account lacks push access to the repository gets `403` with "Must have push access to view collaborator permission", whatever login it asks about. The client reports a `403` that is not a rate limit as an auth error, and the lookup returns it as a failure, never as a refusal, so the caller can tell a token that cannot ask from an author who was refused. No classic scope or fine-grained permission is documented for the route.

## Outdated review comments

GitHub marks a line comment outdated by no longer reporting its current line, and the replies of the thread carry the same mark, so it does not tell whether a comment is older than the change. Whether an outdated comment still reaches a run is the reaction layer's decision (architecture section 11B.4 step g). The adapter only reports facts about the comments it is asked about:

- A comment is a reply when the pull request's review comments route sets `in_reply_to_id` on it.
- The comment is anchored to its `commit_id`.
- The change time comes from the activity log of the head repository, filtered to the head branch: `GET /repos/{head repository}/activity?ref=refs/heads/{head branch}`. The change time is the `timestamp` of the newest entry whose `before` is the anchor. The head repository is not always the base repository, because a fork's branch logs its pushes in the fork.

The activity log needs read access to the head repository's Contents (`contents=read` for a fine-grained token or a GitHub App). The adapter reports no change time, and the read still succeeds, when the pull request has no head repository, when the log answers with an authentication or not-found error, or when no entry leaves the anchor, as after a base-branch change with no push. An outdated reply then reaches a run even if a person's push settled it, and the first comment of a thread does not, even if a run was live at the change.

**An inline comment's time is its review's `submitted_at`, not its own `created_at`.** `created_at` is when a draft was saved, and a comment in a batched review is published only when the review is submitted. The debounce window and the comparison with the change time both read that time. A missing or malformed time normalizes to zero without failing the read, and an outdated comment with a zero time reaches no run.

## The merge write path

**A repeated merge is not an error.** Merging a pull request that the first call already merged returns success with the existing merge commit. GitHub short-circuits once merged and stops evaluating the head-SHA precondition, so even a stale expected head still succeeds. The reconcile loop records the duplicate as success through its normal path. Do not add an "already merged" guard in front of the call; it would be redundant and would introduce its own race.

**The already-merged race is different and needs a re-read.** When a different actor merges first, GitHub rejects the call, and the rejection body carries no wording saying the pull request was already merged. The adapter therefore re-reads the pull request after a rejection and reports already-merged only when the re-read confirms it. Gating on observed state rather than on message text is what makes this survive a reworded rejection, and it is the same choice the Gitea adapter makes for the same reason.

**Status-based promotion to a merge conflict applies to the merge write call only.** It keys on the recorded HTTP status, never on message text, so an error whose message merely mentions "conflict" passes through unchanged, and the same statuses arriving from the branch-delete route or from a GraphQL read keep their own class.

**The expected head SHA closes the only race the merge call exposes.** Reading mergeability and merging are two separate calls, and the head can move between them. Passing the head SHA observed at read time as a merge precondition makes GitHub reject the merge instead of merging a head nobody approved; the reconcile loop then re-enqueues, re-reads, and either retries against the new head or defers. Review decision and CI conclusion have no equivalent precondition mechanism, so a change in either is caught by the next tick's re-read rather than by the merge call.

**Deleting an already-absent branch is a not-found that the caller treats as a successful no-op**, which is what lets a retry after a partial-failure tail complete the issue rather than block it. A refused delete against a protected or default branch arrives as one of two different statuses depending on the case, so handle both; the auto-merge loop never targets a default branch, making either an operator-configuration error rather than a runtime condition.

## The scope preflight can only verify one token kind

The auto-merge scope preflight reads the scopes header GitHub returns on a rate-limit read. Classic personal access tokens populate that header. Fine-grained tokens and GitHub App installation tokens do not, and there is no substitute surface for them.

So the preflight fails open: an absent or empty header returns the "unable to verify" sentinel, the caller logs and proceeds, and a genuine gap surfaces at runtime as an auth failure on the first write. The legacy broad scope is treated as a superset that satisfies every requirement and short-circuits the check.

Keep the fail-open arm. Turning an unverifiable check into a hard failure would block every fine-grained-token deployment, which is the least-privilege option and the one we recommend.

## Rate limits shape the adapter's reads

The primary hourly budget, the search per-minute budget, and the GraphQL budget are independent, and the adapter's design responds to each:

- Candidate polling stays off the search route unless an operator filter requires it, because search draws on the smaller budget.
- The GraphQL reads are each gated: the review decision is one call per read, the merge commit is one call only for a pull request already known to be merged, the commit rollup is one call only for a token that was refused the check runs, and the priority field's definition is one call for each candidate listing in which an issue has a value, which includes the listing behind the agent's `search_issues` tool.
- One `FetchPullRequestChecks` takes six requests on single-page results: the routes under "The checks of a pull request head". The fallback adds one per kept workflow run and the rollup.
- The review watch reads the decision on each pass that finds no actionable comment. A pull request held past the watch window because it waits on a required approval keeps that watch running, so at the default poll interval each held pull request costs 30 GraphQL points and at least 60 REST reads an hour, and keeps its issue's state read running on every reconcile tick, for as long as the approval takes.
- The per-issue state reads used by reconciliation go through a bounded, per-path ETag cache. The cache stores the issue's labels and closed flag rather than a derived state, so a not-modified response is derived again under the state lists in force, and does not charge the primary budget. This matters precisely because reconciliation polls the same issues over and over. The cache size is an operator-tunable extension key that bounds these state reads only, and zero disables every conditional request the adapter sends, the comment change read's included.
- The comment change read keeps its validators in the point it returns, one `ETag` per page, and not in the state-read cache. It sends no `since` parameter, because that parameter changes the URL whenever the time moves and the stored `ETag` would never match. It requests the page after a full last page of 100 comments, because GitHub's `ETag` follows the response body alone: a full last page keeps its `ETag` when a new comment opens the next page, and an empty page after it answers `200` with `[]`. A reaction changes a page's body, so that page answers `200` and its new `ETag` replaces the stored one though no comment was created or edited.

Secondary limits are separate again and are not a quota you can count down; they arrive as a rejection carrying a retry hint. The adapter never sleeps or retries on its own: it classifies, appends the retry hint to the message, and leaves backoff to the orchestrator.

One classification subtlety that is easy to get wrong: the same status code means both "you lack permission" and "you hit a rate limit", and the two map to different error kinds because the orchestrator treats them differently. The adapter disambiguates on the remaining-requests header first and the response body second. Preserve that order.

## Configuration and offline validate parity

The endpoint defaults to the public API host when unset. A non-empty value must parse as an absolute http(s) URL carrying a host and carrying neither query nor fragment, or construction fails. Three things about the parse are load-bearing:

- All three constructors share the one resolver, so an unbracketed IPv6 literal (exactly the form a self-hosted address takes in `ip addr` output) is a configuration fault at startup rather than a transport error on the first request.
- The parser's own error text quotes the whole raw URL, which for an endpoint carrying embedded credentials would republish them. The message carries the redacted form instead.
- The offline `sortie validate` hook calls the same resolver, so the offline verdict cannot drift from the startup verdict. But the CI provider and the SCM adapter read the endpoint from the `github` extensions block first and fall back to the tracker endpoint only when the reaction provider matches the tracker kind. Validate inspects the tracker endpoint alone. That is why the guard lives in each constructor and not in the validate hook.

The project value is `owner/repo` and is rejected if either half is empty or the second half carries another slash. The user agent is not an operator key; `cmd/sortie` sets it and the constructor has a fallback.

**The constructor runs no credential or repository preflight.** A bad token or an inaccessible repository surfaces on the first read, not at startup. This is the opposite of the Gitea adapter's choice and worth knowing when you are debugging a deployment that starts cleanly and then fails on its first poll.

## What to verify, and what is unobserved

**GitHub Enterprise Server is the standing blind spot.** Nothing about the route surface, the version-header behavior, the dependency routes, or the priority field has been observed against a GHES instance. The endpoint handling for GHES is a fact about our adapter, not about a server. This matters most for the blockers route: the adapter fixes its blocker source at registration and cannot vary it per endpoint, so if GHES answered "no dependencies" with a not-found on that list route, it would have to be escalated rather than absorbed. Treat any GHES claim as unverified until someone runs the probes.

The GraphQL query text is pinned by request-shape unit tests rather than by a live probe. Those tests are what stop a well-meaning edit from asking for the speculative merge commit; do not delete them when refactoring.

When you need to settle a behavior, the shape of the check matters more than the answer: pair every absence claim with a positive control on a sibling route or a sibling issue, or you cannot tell "the feature is absent" from "the fixture was wrong".

## Where to get the facts

This document deliberately carries no route tables, parameter lists, enum values, status-code tables, or rate-limit numbers. Those belong to GitHub, and GitHub publishes them better than we can. In order of authority:

1. **GitHub's REST and GraphQL reference**, reachable through Context7. For a question about what an endpoint requires, the response header GitHub returns naming the accepted permissions for that endpoint is more precise than the documentation page.
2. **A live call with the token the adapter carries**, against a scratch repository, with a positive control alongside.
3. **GraphQL introspection** for anything about the GraphQL schema, including which enum values a field can return. Introspect before relying on any list of values, and fold anything unrecognized into the safe verdict rather than enumerating.
