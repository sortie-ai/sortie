# GitHub adapter notes

Working notes for whoever changes the GitHub adapter (`github` as `tracker.kind` or as the `provider` of a reaction), and the meaning of the `tracker` keys for this kind. The adapter uses the REST API and, for a few facts, GraphQL. Rules that Gitea and GitLab share are in [forge-adapters.md](trackers/forge-adapters.md), and how labels become a state is in [label-states.md](trackers/label-states.md).

## GitHub Enterprise Server is untested

Nothing about the routes, the version header, the dependency routes, or the priority field has been tried on an Enterprise Server. The adapter does find GraphQL there, which lies beside the REST base path and not under it. Treat every other statement about such a server as unverified.

One risk is known. The adapter declares once, for every endpoint, that it can read blockers per issue. If a server answered "not found" for an issue without dependencies, each such issue would count as a failed read.

## Settings

The keys are those of every tracker, described in [tracker-settings.md](configuration/tracker-settings.md). For GitHub they mean:

| Key | Meaning |
| --- | --- |
| `endpoint` | `https://api.github.com` when unset. For an Enterprise Server, the REST address, for example `https://github.example.com/api/v3`. |
| `api_key` | A token, sent as `Authorization: Bearer`. |
| `project` | The repository as `owner/repo`, with exactly one slash. |
| State keys | Names of labels. Create them before the start, see [Labels](#labels). |
| `query_filter` | Search qualifiers, see [Query filter](#query-filter). |

The top-level `github` block has one key for the tracker:

| Key | Type | Default | Effect |
| --- | --- | --- | --- |
| `etag_cache_size` | integer | `1000` | Number of issues whose last state read is kept for [conditional requests](#conditional-requests). `0` turns all conditional requests off, those of the comment read included. |

A change needs a restart. A negative or fractional value is ignored without a message, and the default applies.

As the `provider` of a reaction, GitHub needs only `api_key`, from [the sources every forge has](trackers/forge-contract.md#registration-and-configuration). `endpoint` has the same default as above, and `project` is ignored.

### Query filter

A `query_filter` is added to the search `repo:<project> type:issue state:open`. It takes GitHub's search qualifiers.

- **Without a filter, candidates come from the issue list and not from the search.** The search has a much smaller rate limit of its own, and candidate polling should not use it up.
- A filter that contains `field.` is sent with `advanced_search=true`. Without the flag it matches nothing. Other filters do not get it, because it changes how several `repo`, `org`, or `user` qualifiers combine.
- GitHub returns at most 1,000 results for a search. Above that, the adapter logs `github search truncated at its result limit`, once until a listing stays within the limit. The newest issues are the ones missing.
- A search that GitHub marks as incomplete is used as it is, with the warning `github search returned incomplete results`.

`sortie validate` does not check the filter.

### Checks of `sortie validate`

| Check | Severity | Reported when |
| --- | --- | --- |
| `tracker.endpoint.invalid` | error | Not an absolute `http` or `https` address with a host |
| `tracker.project.format` | error | Not `owner/repo`, or white space in it |
| `tracker.api_key.github_token_hint`, `tracker.api_key.github_token_missing` | warning | The key is empty; the check looks for the variable `GITHUB_TOKEN` |
| `tracker.active_states.untrimmed_element`, `tracker.terminal_states.untrimmed_element` | warning | White space stands around a label name, which then never matches |
| `tracker.states.overlap` | warning | One name is in both lists |

**The start checks neither the token nor the repository.** A start that succeeds and a first poll that fails is the normal picture of a wrong token here, unlike on Gitea and GitLab.

## The version header fixes the form of the data

Every request names one version of the REST API. The version is set in one place and cannot be configured, so that the data changes only when somebody decides it.

**Raising the version is a change of the data, not of a number.** A new version can drop a field that the adapter reads, and a dropped field is a missing key and not an error. To find out, send each request the adapter makes twice, with the old and the new version, and compare the **keys** of the answers. Do this for an object in each state, because a field can be null in one and absent in another: an open and a merged pull request, an issue with and without a parent.

One field is gone in the version in use: a pull request does not name its merge commit. The adapter reads it through GraphQL, and only for a pull request that is merged. It asks for `mergeCommit` and never for the potential merge commit, which GitHub makes only to test for conflicts. Unit tests compare the text of the query for this reason.

## Fields of an issue

- **Priority** is the option chosen in the single-select issue field named `Priority`, ignoring letter case. It comes with the issue and costs no request. It is a name without a number. A field with another name, or one the token cannot see, gives no priority. Priority labels are labels like any other.
- **The order of the priorities** comes from the definition of the field, through GraphQL. The adapter reads it after a listing, and only when an issue has a priority. The `priority` of an option decides, not its place in the list, and an option without one has no rank. When the read fails, the listing still succeeds with the last known order, and `priority field order not read` is logged once until a read succeeds.
- **The issue type** is optional in every repository. An issue without one has an empty type.
- **The parent** has a route of its own, where 404 means that there is none.
- **The assignee** is the first of the issue's assignees.

Sortie ignores GitHub's own issue statuses. It does not read or write them.

### Blockers

Blockers come from `/issues/{number}/dependencies/blocked_by`, [for one candidate at a time](orchestration/blockers.md#the-read-budget-of-a-pass). The direct read of an issue always reads this route itself, so its list is complete, and a failure fails the read. A summary in the listing says how many dependencies an issue has. An issue with none needs no read, so a repository without dependencies pays nothing.

- **Use the total of the summary, not the number of open ones.** A closed blocker still needs a read, because its labels decide the terminal state it has.
- **A 404 on this route is a failure.** The route returns a list, and a list says "none" with an empty answer. On the parent route, which returns one object, the 404 means "none". Mixing the two up starts blocked issues without a sign.
- On a pull request the summary is null. Pull requests are dropped before it is read.

### A deleted issue answers 410

When one issue is read, by its direct read or by a state read, 410 counts as "not found". As an ordinary error it would fail the state read of all running issues. Reads of comments and writes report it as an API error.

## Comments

- The identity of a comment is its decimal `id`, as [tracker-writes.md](trackers/tracker-writes.md#comment-identity) explains.
- The kind of an author is only as exact as the account. Somebody's personal token posts as that person, so automation behind it reads as `person`. An app that acts for a person reads as `app`, and an app's own account, of the type `Bot`, as `bot`. No user, or another type such as `Organization`, is unknown.
- **Write access** is read from the field `permission` of `/collaborators/{login}/permission`. Which values grant it is in [comment-feed.md](orchestration/comment-feed.md#the-access-lookup-on-a-forge). Do not use `role_name` beside it: `permission` already maps a maintainer to `write` and a triager to `read`. A person without a role gets `read`, a bot such as `dependabot[bot]` gets `none`, and an unknown login gives 404. All of them are refusals.
- Without push access of the token, that route answers 403 for every login, and this is an error and not a refusal.

Comments of a pull request, and when one is outdated, are described in [review-comments.md](reactions/review-comments.md) and [outdated-comments.md](reactions/outdated-comments.md#github-reading-the-change-time).

## Labels

The adapter never creates a label in a step of its own. It sends the name to the route that adds labels to an issue, and the confirmation shows whether the issue has it. Creating labels needs more rights and writes into names that belong to the repository. Create the state labels before the start. A missing active label is [reported](trackers/label-states.md#the-check-for-missing-labels).

A removal reads the labels of the issue and deletes each matching spelling by name, one request each. The last answer lists the labels that are left and confirms the result. Otherwise the labels are read again. The tracker and the label commands of a pull request use the same code.

- **A 404 of the deletion** does not say whether the label is gone or the issue is missing or not visible, so the [confirming read](trackers/tracker-writes.md#a-success-is-confirmed-never-assumed) decides.
- **The confirming read follows all pages.** A label on a later page would otherwise look absent.
- The adapter works with either answer to what is unknown here: whether the deletion ignores letter case, and whether the answers to a write list all labels of an issue with very many.

A close by a transition sets the reason `completed`.

### The journal of label events

Label commands read `/issues/{number}/events`, which pull requests have as well. The list begins with the oldest event and cannot be filtered by time, while a command is among the newest. So the adapter starts at the last page, which the `Link` header names, and goes backward for at most 20 pages of 100 events. At that limit it logs `label events response truncated at page limit` with the pull request. What a command is made of is in [label-commands.md](reactions/label-commands.md#from-a-label-to-a-run).

## Checks

GitHub has commit statuses and check runs, with different words for the same results. Each is translated on its own, and the reads below combine them.

| Check run | Result |
| --- | --- |
| `action_required` | Failed, because the agent cannot do what is asked for |
| `stale`, unknown | The conclusion `pending` |

Only a completed check run has a conclusion. One that is not completed holds the verdict at pending. That the conclusion `pending` does not is explained in [forge-adapters.md](trackers/forge-adapters.md#the-verdict-comes-from-the-checks).

In a commit status, `error` is a failure. In a check run the word does not exist.

These reads use the sources:

| Read | Sources | `filter` of the check runs |
| --- | --- | --- |
| The merge gate | Statuses and check runs | Not sent, so GitHub's default applies |
| The CI status | Check runs | Not sent |
| The checks of a pull request | All sources below | `latest` |

So a commit whose only failure is a commit status passes as the CI status and fails in the other two reads.

Before you change one of the first two, find out on a commit with repeated checks what the default does.

### The checks of a pull request

| Source | Route | What counts |
| --- | --- | --- |
| Workflow runs | `actions/runs?head_sha=` | The newest run per workflow and event; of other events than `push` and `pull_request`, none |
| Check runs | `commits/{sha}/check-runs?filter=latest` | All, except those of a replaced workflow run; for apps other than GitHub Actions, the newest per app and name |
| Statuses | `commits/{sha}/status` | One check per context |
| Required checks | `rules/branches/{base}` and `branches/{base}` | The names from rulesets and classic protection together |

- **`filter=latest`** leaves out earlier tries of a repeated job. It keeps jobs with the same name, also in one suite. This was measured in public repositories.
- **Workflow runs are read first.** A run that is complete at that time has all its check runs when they are read.
- **The description of a status is never read.** It is free text that anybody with the right to set a status can write, and it must not reach a prompt.

**A workflow run can stand for checks that do not exist yet.** A run that is not complete, or that waits for approval (`action_required`), is one unfinished check with the workflow's name. A complete run counts only when its suite has no check run. Then a failure, a timeout, or a failed start is a failed check, a canceled run a canceled one, and everything else counts for nothing.

A 404 for workflow runs means that there are none. A refused read of statuses or workflow runs fails the whole read and names the missing right. Which rights these are is in [handoff-hold-checks.md](orchestration/handoff-hold-checks.md#token-rights-for-reading-checks).

### When the token cannot read check runs

A fine-grained personal token cannot read the check runs of a private repository. GitHub has no permission for it, and answers 403. The adapter then takes names, results, links, and logs from the jobs of the workflow runs (a run without a job counts itself), and adds the statuses. Checks of other apps are missing from these.

The `statusCheckRollup` of the commit, read through GraphQL, tells the sum of all checks without their names:

| Rollup | Meaning |
| --- | --- |
| `SUCCESS` | All passed |
| `PENDING`, `EXPECTED` | Still running |
| `FAILURE`, `ERROR` | Something failed |
| `null`, without an error | There are no checks |
| An error at this field | The token cannot read it |

The sum includes checks that `ignore_checks` names. What follows from that is in [handoff-hold-checks.md](orchestration/handoff-hold-checks.md#token-rights-for-reading-checks).

## The failing step in a job log

GitHub Actions makes one check run per job with the same id, so the id of a check run leads to the job's log. A check of another app has no log here. The log is one stream, and no line names its step. The adapter finds the step by time and by the lines the runner writes.

It takes the first failing step, or the first canceled one when none failed. A job that ran into its timeout can have only a canceled step, and that is where the time went. A failure under `continue-on-error` is reported as a success and is never chosen. When no step can be found, the excerpt is the end of the log.

- **Times of steps are whole seconds, those of lines are not.** Neighboring steps share a second. The window goes from the start of the step to one second after its end, and the runner's lines decide inside the shared seconds.
- **The line `##[group]Run` does not hold the name of the step.** It shows the action or the first line of the script. So count these lines: the steps that started in the same second as the failing one, and ended in it, come first. The first executed step and the setup step print no such line.
- **Other steps begin with other lines.** A cleanup step begins with `Post job cleanup.`, and steps that wait for background steps have single-line forms. Counting only `##[group]Run` opens the step too late.
- **The last `##[error]` line ends the step.** What follows in the same second belongs to later steps.
- **Background and `parallel:` steps mix their lines** with those of other steps. Such a step begins at the start of the window, has no opening lines, and says so in the note. A step that waits for the failing one fails too and has a larger number, so the first failing step is the right one.
- **The route for the log of one step answers 404** on every job tried, although it is documented.
- The log can begin with a byte order mark, and Windows runners end lines with CRLF. Remove both before you read a time.

## The merge

- **Merging twice is no error.** GitHub answers success with the existing merge commit, and does not even compare the head. Do not add a check in front of the call.
- **A merge by somebody else in between** is refused, in words that do not say so. The [second read](trackers/forge-adapters.md#errors-of-a-source-control-call) tells.
- **The expected head closes the gap between reading and merging.** When the head has moved, GitHub refuses with 409. The review decision and the checks have no such protection. The next pass sees their changes.
- **Mergeability is computed after a push.** A read that comes too early gives `unknown`, which is a reason to wait and not a failure.
- A refused deletion of a protected or default branch comes with one of two statuses. Auto-merge never aims at the default branch, so this is a mistake in the setup.

The review decision is GitHub's own `reviewDecision`, read through GraphQL. An empty one means that no review is required. A value the adapter does not know counts the same, so auto-merge does not wait for a review. The only sign is the warning `graphql review decision returned unknown value`.

The startup check of the token can read the scopes of classic tokens only, see [auto-merge.md](reactions/auto-merge.md#tokens-whose-scopes-cannot-be-read).

## Rate limits

REST, search, and GraphQL have separate budgets. This shapes the reads:

- Candidates use the search only with a [query filter](#query-filter).
- GraphQL is asked for the review decision at each read, for the merge commit of a merged pull request, for the order of priorities after a listing that has any (that of the agent's `search_issues` too), and for the sum of the checks when check runs are refused.
- The checks of a pull request take one request per route in [the table](#the-checks-of-a-pull-request) when every answer fits on one page, and two more for the log of a failed job. Without access to check runs, each workflow run costs one more, and the sum another.
- The reading of a pull request that waits for an approval is described in [review-comments.md](reactions/review-comments.md#waiting-for-a-required-approval).

**403 has two meanings.** It is a rate limit when the header for remaining requests says `0`, or else when the text mentions a rate limit. Otherwise it is a missing right. Check in this order, because the two lead to different error kinds: one is tried again and the other is not.

### Conditional requests

A request with a known `ETag` that gets 304 does not count against the limit. These reads use it:

- **The state of an issue.** The adapter keeps the labels and the closed flag per issue, and derives the state again on a 304, with the lists in force.
- **New comments.** The read keeps one `ETag` per page of 100 comments in its own read point. It sends no `since`, because that would change the address each time. The `ETag` depends only on the content of the page, so a full last page keeps it when a new comment opens the next one. This is why the page after a full page is always requested. A reaction changes its page too, and the page is then read again although no comment changed.

## Testing a change

The live suite runs with `SORTIE_GITHUB_TEST=1` and is skipped without it. It needs `SORTIE_GITHUB_TOKEN` and `SORTIE_GITHUB_PROJECT`.

For what an endpoint needs, GitHub's answer is more exact than its documentation: a response header names the accepted permissions. For GraphQL, ask the schema by introspection before you rely on a list of values.
