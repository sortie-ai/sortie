# GitLab adapter notes

Working notes for whoever changes the GitLab adapter (`gitlab` as `tracker.kind` or as the `provider` of a reaction), and the meaning of the `tracker` keys for this kind. The adapter uses the REST API v4 only. Rules that GitHub and Gitea share are in [forge-adapters.md](trackers/forge-adapters.md), and how labels become a state is in [label-states.md](trackers/label-states.md).

## Three products with one API

- **Community Edition**, self-managed, is the least the adapter can rely on. It uses nothing else for its normal work.
- **Enterprise Edition**, self-managed, adds features by license.
- **GitLab.com** runs the Enterprise code, with features by plan. A free namespace there is **not** Community Edition, so a test that passes on GitLab.com proves nothing about the Community Edition.

One missing feature fails in different ways. A blocking link between issues is an invalid parameter on the Community Edition, and a refused permission in a free namespace. An adapter that took the second for a bad token would send the operator the wrong way.

A Community lab cannot produce answers that need a license. Say so about a claim you could not test. Its own schema is no proof either: it lists Enterprise types, too.

## Settings

The keys are those of every tracker, described in [tracker-settings.md](configuration/tracker-settings.md). For GitLab they mean:

| Key | Meaning |
| --- | --- |
| `endpoint` | The address of the instance, `https://gitlab.com` when unset. The adapter appends `/api/v4` and accepts an address that already ends in it. |
| `api_key` | A personal, project, or group access token, sent in the header `PRIVATE-TOKEN`. |
| `project` | The full path, such as `group/subgroup/project`, or the numeric id in quotes. |
| State keys | Names of project or group labels. |
| `query_filter` | Parameters of the issue list, see [Query filter](#query-filter). |
| `issue_types` | The types of issues Sortie serves, see [Issue types](#issue-types). |

`SORTIE_GITLAB_TOKEN` is only the variable name that `sortie validate` suggests and no setting of its own.

As the `provider` of a reaction, GitLab needs only `api_key`, from [the sources every forge has](trackers/forge-contract.md#registration-and-configuration). `endpoint` has the same default as above, and `project` is ignored.

```markdown
---
tracker:
  kind: gitlab
  endpoint: https://gitlab.example.com
  api_key: $SORTIE_GITLAB_TOKEN
  project: group/project
  active_states: [backlog, in-progress]
  terminal_states: [done, wontfix]
  handoff_state: review
---

Fix {{ .issue.identifier }}: {{ .issue.title }}
```

### Token

The token needs the scope `api`, the only classic scope that allows writing to issues. `read_api` is enough only when Sortie never moves, comments on, or labels an issue.

Prefer a project access token, because GitLab itself limits it to one project. Self-managed instances offer it with every license. GitLab.com requires a Premium or Ultimate plan for it, so a free namespace uses a personal token. A project token acts as a generated bot user, and that user name is the one to put into filters and allowlists.

- **Do not check the form of a token.** An administrator can change its prefix, so a check would refuse valid tokens.
- A fine-grained token does not report its rights in a form the adapter can read, so nothing can be said about it before a write fails.
- The header `PRIVATE-TOKEN` takes access tokens only, while `Authorization: Bearer` is also used for OAuth. That is why the adapter uses the first.

### Project path

A path can have any number of slashes. Write it without encoding, and the adapter encodes it once.

- Never split the path at a slash and never treat the part before the last slash as one name. The check for `owner/repo` that GitHub and Gitea share is wrong here.
- Join owner and repository first and encode the result once. Separate encoding leaves slashes inside the owner.

The answers tell the two mistakes apart. A path that is not encoded matches no route, and one that is encoded twice matches the route and finds no project.

### Query filter

`query_filter` holds URL parameters for the project's issue list, joined with `&`. Which reads they narrow is in the [tracker contract](trackers/tracker-contract.md#the-query-filter).

```yaml
tracker:
  kind: gitlab
  # Assigned to the automation account and without the label "blocked".
  query_filter: "assignee_username=hermes-bot&not[labels]=blocked"
```

**GitLab ignores a parameter it does not know.** A misspelled key would return every open issue without a sign. So the adapter accepts only known keys and refuses all others, at the start and in `sortie validate`. Gitea's adapter only warns. A wrong value of a known key needs no such care, because GitLab rejects it.

| Keys | Rule |
| --- | --- |
| `state`, `issue_type`, `order_by`, `sort`, `page`, `per_page`, `pagination`, `with_labels_details` | Refused, because the adapter sets them |
| `assignee_id`, `assignee_username`, `author_id`, `author_username`, `confidential`, `created_after`, `created_before`, `due_date`, `iids`, `in`, `labels`, `milestone`, `milestone_id`, `my_reaction_emoji`, `scope`, `search`, `updated_after`, `updated_before` | Accepted |
| `not[...]` with `assignee_id`, `assignee_username`, `author_id`, `author_username`, `iids`, `labels`, `milestone`, `milestone_id` | Accepted; GitLab ignores other keys there, so they are refused |

- A key that is repeated needs `[]` at its end, as in `iids[]=3&iids[]=4`. A repeated key without it is refused.
- One parameter in two spellings, such as `labels` and `labels[]`, is refused. `labels` and `not[labels]` are two parameters.
- An empty part in a list, as in `labels=ready,,urgent`, is refused.
- `scope` replaces the adapter's own `scope=all`.
- `labels` requires every named label, with exact letter case. An unknown name gives an empty result. At the start the adapter logs `gitlab query_filter names a label absent from the project catalog` once for each name and goes on. `none` and `any` in `labels` are wildcards and not checked.

A label filter with "or" appears in GitLab's interface, but the route does not have it and ignores it.

### Issue types

GitLab lists tasks, incidents, and test cases together with issues. `tracker.issue_types` names the types Sortie serves: `issue`, `incident`, `test_case`, and `task`, in any letter case. Unset or empty, it is `issue` alone, so that no item of a checklist is dispatched by accident. Another value is a configuration error.

```yaml
tracker:
  kind: gitlab
  issue_types: [issue, task]
```

- The route takes one type, so there is one listing for each. Do not replace them by one listing that is sorted out afterward: items of other types would fill the pages up to the limit.
- For the direct read, the state reads, a transition, and the removal of a label, an item of another type does not exist. Comments and the addition of a label do not check the type.

### Checks of `sortie validate`

| Check | Severity | Reported when |
| --- | --- | --- |
| `tracker.endpoint.invalid` | error | Not an absolute `http` or `https` address with a host |
| `tracker.endpoint.insecure` | warning | The address uses `http`, so the token travels unencrypted |
| `tracker.endpoint.api_suffix` | warning | The address already ends in `/api/v4` |
| `tracker.project.format` | error | White space, an encoded slash, an empty part, or a single name without a slash that is no number |
| `tracker.api_key.sortie_gitlab_token_hint`, `tracker.api_key.sortie_gitlab_token_missing` | warning | The key is empty |
| `tracker.api_key.gitlab_whitespace` | warning | White space stands around the key |
| `tracker.active_states.untrimmed_element`, `tracker.terminal_states.untrimmed_element` | warning | White space stands around a label name, which then never matches |
| `tracker.states.overlap` | warning | One name is in both lists |
| `tracker.query_filter.invalid`, `tracker.issue_types.invalid` | error | A value is refused by the rules above |

### Checks at the start

1. The token is read through `/personal_access_tokens/self`. The result never stops the start. It only improves the message of the next step, and a revoked or inactive token draws a warning.
2. The project is read. A failure stops the start. Without this step, a wrong project would give "not found" on every poll.
3. The labels are read, when a state is configured, to learn [their spelling](#label-spelling). A failure stops the start.

## "Not found" can mean "not allowed"

GitLab hides a private project. A project that does not exist, one the account may not see, and a request without a token all get the same 404. An invalid token gets 401. So a 404 never rules out a missing right. The message of the start therefore says whether the token itself was accepted.

## Fields of an issue

- The number in the project (`iid`) is the id and the identifier. Ordinary members cannot even use the global id. **In the first project of a new instance both numbers are equal**, so a test with one project does not notice a mix-up.
- Priority, parent, and branch name are always empty. GitLab has no priority of an issue, only an order of labels. The route of an issue shows no parent, and a branch name is made in the interface and not stored.
- Blockers are always empty. The Community Edition has only the link "relates to", which has no direction. **Do not read it as a blocker**: issues that only mention each other would never start. To add the Enterprise link types, change first what the adapter [declares about blockers](orchestration/blockers.md#which-trackers-report-blockers).
- The assignee is the first of the issue's assignees.
- The displayed id is the reference GitLab gives, and `<project>#<number>` when it gives none.

**The list must ask for open issues.** Its default is every state, and the word is `opened` and not `open`.

**State reads take many issues at once**, which GitHub and Gitea cannot do. Up to 50 numbers go into one request. They travel in the address, and the web server in front of GitLab limits its length (status 414). The request asks for every state, so an issue that was just closed is reported.

## Comments

Comments are notes. The route also returns GitLab's own entries about label and state changes. The adapter asks for comments only, and drops entries marked as `system` as well. Otherwise such an entry would reach the prompt as the word of a person. Internal notes are comments of people and pass.

- The route returns the newest first, so the adapter asks for ascending order. It has pages, unlike Gitea's.
- **The read of changes** goes by update time from the newest and stops at the page that reaches the last point. Notes at exactly that time are read again. GitLab also moves the time of a note when a thread is resolved.
- **Do not use the update time of the issue** to detect a new comment. GitLab skips it for a note within a minute of another change.
- **Do not send a conditional request.** GitLab counts a 304 against the limit.

### A comment can run commands

GitLab runs a line that begins with a slash command, such as `/close`, as a quick action. The adapter posts the text as it is. When the whole text was commands, no note exists, and the adapter returns `tracker_payload_error`. Executed commands are logged as `gitlab executed quick actions in a comment body`, with their names and without the text.

### Bots

A note does not say whether its author is a bot. Only the route of a single user does, and an ordinary token may read it. The adapter asks once per author and remembers the answer. A deleted user counts as a person.

- The read of changes uses this for every author, and an error fails the read. Full reads leave the kind empty.
- GitLab.com limits the user route for each account, and a refused lookup fails the read. Look up the number in GitLab's documentation.
- The names GitLab gives to token users follow a pattern. Use it only as a hint: a review bot with a personal token has an ordinary name.

### Who can write

The route for a membership takes a numeric id, while a comment has the user name. So the adapter searches the user by name, accepts only an equal name ignoring letter case, and then reads the membership. A person the search does not find is refused. The name is looked up every time, so that the answer is about the account that has the name at that moment.

**Read `members/all`, not `members`.** Only the first includes memberships through groups, and the direct one gives 404 for the owner of a group. The access level Developer is the number 30. A 404 means "not a member". The two requests count as one tracker operation.

## Labels

### Label spelling

Label names compare letter case, and attaching a name that does not exist creates a label. Together they damage a project silently. With a label `Review` in the project, the configured name `review` would create a second one. The state would still look right, because Sortie compares in lower case, and the removal of one spelling would leave the other.

**Every write MUST use the spelling the project has.**

- At the start the adapter learns the spelling of each state label, those of parent groups included. A state label that came with a reload is looked up when it is written.
- `add_label` looks the spelling up each time, because an escalation label is not known at the start. If the lookup fails, it logs a warning and sends the name as configured. A missing escalation would be worse than a second label.
- A removal names every spelling that the issue has.

A configured name that matches no label is a new label, which the first write creates. A label with white space at its ends is attached without it, and then fails the confirmation, which compares the name as given.

### A transition takes two requests

One request adds the target label and removes all others of configured states, in every spelling. When the issue already carries the target label in the project's spelling, the request also removes every other spelling of it, so that duplicates do not pile up. Opening or closing is a second request, because GitLab applies a state change before the labels of the same request. Their order is that of [every transition](trackers/label-states.md#how-a-transition-changes-the-labels). The adapter fails when the answer lacks the target or still has an old state. An issue that is already right gets no write.

- **Never send the parameter `labels`.** It replaces all labels. Use `add_labels` and `remove_labels`. When both name a label, the removal wins.
- **Scoped labels (`key::value`) do not exclude each other on the Community Edition.** They are ordinary names there, so the adapter always removes the old state itself.
- **GitLab does not protect against two writers.** Opposite changes at the same time both succeed, in any order. Do not run two Sorties on one project.

### The journal of label events

Label commands read `/merge_requests/{iid}/resource_label_events`. An event whose label was deleted from the project has no name and is skipped. The adapter reads from the first page and sorts the events itself. At the page limit it keeps the oldest events and warns. GitHub's adapter keeps the newest. An event without a readable time fails every read for as long as it is in the journal.

## Merge requests

### Mergeability names one reason at a time

`detailed_merge_status` holds the first failing check, and GitLab computes it again after each change. An approval can turn `mergeable` into `checking` for a moment.

| Value | Mergeability |
| --- | --- |
| `mergeable` | `clean` |
| `conflict` | `dirty` |
| `unchecked`, `checking`, `preparing`, `approvals_syncing` | `unknown` |
| `need_rebase`, `not_approved`, `locked_paths`, `security_policy_pipeline_check`, with `has_conflicts` | `dirty` |
| Any other | `blocked`, with a warning when GitLab does not document the value |

- **A value proves that the merge is blocked, and nothing about the other reasons.** Never conclude "no conflict" from a missing approval.
- **`has_conflicts` is trusted only behind the values that the table names with it.** GitLab also sets it for a missing source branch or a merge request without commits. Their checks run after the one that excludes both. In a project that merges by rebase or fast-forward, the rebase check hides a conflict, and the flag shows it. When GitLab changes the order of its checks, look at this list.
- **An unknown value is `blocked`.** Instances do send values that the documentation lacks, and most are reasons and not computing states.
- **A computing value MUST NOT become `clean`.** The merge would rest on an old result.
- **Take the names from the REST documentation and the server's check services, not from GraphQL.** The GraphQL names differ for several values.
- `unstable` never occurs. A pipeline whose only failed job may fail counts as a success.

The merge call checks everything again on the server.

### Review decision

The facts come from the reviewers' route and the approvals, and the [shared rule](trackers/forge-adapters.md#decisions-no-adapter-makes-itself) decides:

1. A reviewer in the state `requested_changes` blocks. A later approval by somebody else does not lift this, and a bot's request counts too.
2. `approvals_left` above zero means that a required approval is missing. A negative value means none, and a value that is no integer fails the read.
3. `approved` means approved.
4. An assigned reviewer means that a review was asked for. Auto-merge waits.
5. Otherwise no review is required.

**On the Community Edition no review can be required.** It has no approval rules and no `approvals_left`. A merge request without a reviewer goes on to the merge. Whoever wants a review there has to assign a reviewer.

- Two fields of the approvals describe the token that asks and not the merge request. Ignore them. On Enterprise, `approved` is also true when there is no rule.
- **Two fields are called `state`.** In the merge request, a reviewer's `state` is that of the account. In the reviewers' route, the outer `state` is that of the review, and the account's is nested in the user.
- The state of a review cannot be set through the API. A test can only approve and withdraw.

How comments are selected and when one is outdated is in [review-comments.md](reactions/review-comments.md#which-comments-are-actionable) and [outdated-comments.md](reactions/outdated-comments.md#gitlab-reading-the-change-time).

### The merge call

- **Always send the head commit.** An instance can require it. A head that moved is refused clearly, and no second read is needed to understand it.
- **All other refusals look alike.** Already merged, draft, and conflict give the same text, so the [second read](trackers/forge-adapters.md#errors-of-a-source-control-call) decides.
- **A 401 here often means a protected branch** and not a bad token. The message names both causes.
- **The project decides how it merges.** The call cannot ask for a rebase. With `strategy: rebase` the adapter makes the normal call and logs `gitlab rebase strategy is governed by the project merge method`. A project set to fast-forward or semi-linear history then does what is wanted, and another gets a merge commit. The separate rebase route does not merge and is not used.
- GitLab takes one message, so title and text are joined with an empty line.
- **GitLab can delete the source branch itself** a moment after the merge. The deletion must accept a branch that is there and one that is gone. A test that checks the deletion needs a merge request with this switched off.

## Checks

### The head pipeline can belong to an older commit

GitLab does not check that `head_pipeline` fits the current head. After a push that starts no pipeline, the field shows the old one with its old result. After a push that does, this lasts about a second. So compare the commits before you use the result, and read jobs by the commit and the id of the **pipeline**. A mismatch means pending.

Merged-results and merge-train pipelines run on a commit of their own and are exempt from the comparison. The adapter recognizes them by `source: merge_request_event` together with the exact ref of this merge request. The ref alone is not enough, because a branch can have such a name. Both need a license.

The list of merge requests always has `null` here. Only the route of one merge request fills the field. A list would say "no CI" for each of them.

### The merge gate reads the pipeline state

GitLab adds external statuses to the pipeline and counts them in its state, so this state already is the sum, and it comes with a read that happens anyway.

| Pipeline state | Gate |
| --- | --- |
| No pipeline | No gate |
| `success`, `skipped` | Success |
| `failed` | Failing |
| `manual` | Decided by the jobs |
| Running states, `canceled`, unknown values | Pending |

**`manual` can hide a failure.** GitLab tests for a blocking manual job before it reports a failed one. So the adapter reads the jobs and external statuses of the pipeline in this case, and the [shared verdict](trackers/forge-adapters.md#decisions-no-adapter-makes-itself) decides. Without that, a commit with a failed job could be merged. A manual job that nobody started does not hold the gate by itself, but jobs that wait behind it do, until they have run. When the list of jobs is empty, the gate stays pending: a shortened commit or a wrong pipeline id gives an empty list and not an error.

To keep GitLab itself from merging on a pipeline that did not succeed, use the project setting "Pipelines must succeed".

Always name the pipeline in the request for its jobs, because a commit can have several.

### The CI status of a commit

The adapter first resolves the ref to a full commit, and the same answer names the commit's latest pipeline. Only the jobs and external statuses of that pipeline count, so an old failed one does not hold a commit that is green. The adapter filters by the pipeline once more after the read. A finished pipeline without jobs is pending here, while the merge gate takes its state.

A failed job with `allow_failure` becomes "neutral". The shared verdict then agrees with GitLab, and a rule of its own in the count would only drift apart.

### The checks of a merge request

These are the jobs and external statuses of the head pipeline. Each without `allow_failure` is required, and a blocking manual job is unfinished.

Which check stands for a pipeline that failed without a job, or that belongs to another commit, is in [handoff-hold-checks.md](orchestration/handoff-hold-checks.md#which-checks-count). Without a head pipeline there are no checks.

A merged-results pipeline counts for the head only when the head is a parent of its commit, because GitLab moves the head before it replaces the pipeline. A merge-train pipeline is not tested for this: its commit can leave the head out of its parents.

A refused read names the scope `read_api`.

### The job log

An entry among the statuses can be a job or an external status, and its fields do not say which. Only a job has a log. The adapter reads the jobs of the pipeline and takes the first failing entry that is one. Without such a job the excerpt is empty.

Each line has a time, a marker for the stream, color codes, and section markers. All of them are removed before the text goes to an agent. The section markers show the stages of the runner, so read them first.

The excerpt is the last stage that began before the closing stages (`after_script`, caches, artifacts, cleanup). Sections that the script writes itself do not count. Without markers it is the end of the log. One case is not found: when a failing `after_script` is set to fail the job, the excerpt shows the script, which succeeded.

## Errors

Errors come in several forms: a `message` as text, a `message` as an object, an `error`, and an `error` with an `error_description`. Read all of them. The text of a 429 can be changed by an administrator and may be no JSON at all.

An answer with `error` often means that no **route** matched, and one with `message` that an **object** does not exist. Use this to understand a log, not to decide in code.

The error kinds are in the [tracker contract](trackers/tracker-contract.md#http-statuses).

## Paging and rate limits

**Follow the `next` link, never a number of pages.** Large lists leave out the totals, and a loop that counts would end too early. The links are absolute. Whether a self-managed instance behind a proxy builds them from the request or from its configured address is not known.

Paging by key would be safer for a list that changes while it is read. The adapter does not use it, because its listing is filtered and sorted by creation time.

**A self-managed instance has no general limit by default** and sends no headers about it. Limits on single actions are on, among them one for new comments. GitLab.com has a general limit, and allows far fewer new comments. Treat each such header as optional. Their names have no `X-`, unlike GitHub's.

## Testing a change

The live suite runs with `SORTIE_GITLAB_TEST=1` and is skipped without it. `scripts/gitlab-integration-provision.sh` starts a Community Edition in a container and fills it. A second job runs the suite against GitLab.com, to notice new versions early.

**Waiting for the container** has its own traps:

- Refused connections and gateway errors are normal for minutes. A time limit from a smaller container is too short.
- The container reports "healthy" too early, and its health routes answer only on the loopback address. Ask the API for its version from outside. Any answer that is no gateway error means ready, a 401 included.
- Stop waiting when the container has stopped. A wrong configuration key ends it within seconds.
- The first token must be made inside the container.

**The test data** needs these properties:

- Two projects, the other one first, so that global and project numbers differ. The second also shows what a token without access gets.
- An account that is no administrator for every test.
- A label of the group, an issue with comments on more than one page, and a task.

GraphQL is useful to ask an instance which values a field can have. It is not a source for the words that REST uses. An instance does not serve a description of its REST API, and the published one lacks most routes used here. Whether a feature belongs to an edition can only be seen in GitLab's source.
