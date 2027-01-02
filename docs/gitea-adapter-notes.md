# Gitea adapter notes

Working notes for whoever changes the Gitea adapter (`gitea` as `tracker.kind` or as the `provider` of a reaction), and the meaning of the `tracker` keys for this kind. Gitea is self-hosted, and the adapter uses its REST API v1 only, because Gitea has no GraphQL. Rules that GitHub and GitLab share are in [forge-adapters.md](trackers/forge-adapters.md), and how labels become a state is in [label-states.md](trackers/label-states.md).

## Forgejo and Codeberg

Forgejo and Codeberg come from the same code and use the same base path, header, and paging. The adapter keeps to routes that both have: issues, comments, labels by id, and paging by `Link`. So they should work with this kind, but **no test runs against them**. The projects have diverged, at least in the label routes. Treat a Forgejo server as untested until the live suite has run on it.

## Settings

The keys are those of every tracker, described in [tracker-settings.md](configuration/tracker-settings.md). For Gitea they mean:

| Key | Meaning |
| --- | --- |
| `endpoint` | The address of the server, for example `https://gitea.example.com`. Required, because there is no public default. |
| `api_key` | An access token, sent as `Authorization: token <key>`. |
| `project` | The repository as `owner/repo`, with exactly one slash. |
| State keys | Names of labels. A missing label is [created on demand](#missing-labels-are-created). |
| `query_filter` | Parameters of the issue list, see [Query filter](#query-filter). |

The adapter appends `/api/v1` to the address and accepts an address that already ends in it. `SORTIE_GITEA_TOKEN` is only the variable name that `sortie validate` suggests and no setting of its own.

As the `provider` of a reaction, Gitea needs `api_key` and `endpoint`, from [the sources every forge has](trackers/forge-contract.md#registration-and-configuration). `project` is optional there and serves only the [startup check for auto-merge](#token-scopes).

```markdown
---
tracker:
  kind: gitea
  endpoint: https://gitea.example.com
  api_key: $SORTIE_GITEA_TOKEN
  project: sortie-ai/sortie
  active_states: [backlog, in-progress]
  terminal_states: [done, wontfix]
  handoff_state: review
---

Fix {{ .issue.identifier }}: {{ .issue.title }}
```

### Query filter

`query_filter` holds URL parameters for the repository's issue list, joined with `&`. Which reads they narrow is in the [tracker contract](trackers/tracker-contract.md#the-query-filter).

```yaml
tracker:
  kind: gitea
  # Only issues assigned to the automation account.
  query_filter: "assigned_by=hermes-bot"
```

- `state`, `type`, `page`, and `limit` belong to the adapter. A filter with one of them is a configuration error, at the start and in `sortie validate`.
- Gitea knows `labels`, `q`, `milestones`, `since`, `before`, `created_by`, `assigned_by`, and `mentioned_by`. Any other key is passed on with the warning `query_filter contains an unrecognized key`. Gitea ignores it and returns every open issue, so a typing error widens the selection.
- `labels` requires all named labels, with their exact letter case. **One name that matches no label switches the whole filter off.** At the start the adapter logs `query_filter label does not resolve against repository labels` for each such name and goes on, since the label may still be created. For these reasons the adapter never uses this parameter to [select by state](trackers/label-states.md#candidates).
- `mentioned_by` does not match an issue whose author mentions themselves. This was seen on the tested version and is not documented.

### Checks of `sortie validate`

| Check | Severity | Reported when |
| --- | --- | --- |
| `tracker.endpoint.missing`, `tracker.endpoint.invalid` | error | No address, or not an absolute `http` or `https` address with a host |
| `tracker.endpoint.insecure` | warning | The address uses `http`, so the token travels unencrypted |
| `tracker.endpoint.api_suffix` | warning | The address already ends in `/api/v1` |
| `tracker.project.format` | error | Not `owner/repo`, or white space in it |
| `tracker.api_key.sortie_gitea_token_hint`, `tracker.api_key.sortie_gitea_token_missing` | warning | The key is empty |
| `tracker.api_key.gitea_whitespace` | warning | White space stands around the key, which then fails |
| `tracker.active_states.untrimmed_element`, `tracker.terminal_states.untrimmed_element` | warning | White space stands around a label name, which then never matches |
| `tracker.states.overlap` | warning | One name is in both lists |
| `tracker.query_filter.invalid` | error | The filter does not parse or uses a reserved key |

### Checks at the start

The tracker adapter reads the user of the token and then the repository. Without the second read, a wrong `project` would show up as "not found" on every later call, and Gitea's answer does not say whether the repository or the issue is missing. The retries are those of [every checked start](trackers/tracker-contract.md#checks-at-construction).

## Token scopes

A token needs these scopes:

| Scope | Used for |
| --- | --- |
| `write:issue` | Everything the tracker does, creating a label included |
| `write:repository` | Merging and deleting a branch; Gitea has no finer scopes for the two |
| `read:user` | The check of the token at the start |
| `read:organization` | Optional: [labels of an organization](#organization-labels-need-a-scope) |

A write scope includes the read. A token that may not read the user or the repository fails at the start. A missing `write:issue` shows only at the first call that needs it.

**Gitea does not tell a token's scopes.** They appear only in the text of a refused write. The `permissions` of a repository describe the user and not the token: a read-only token of an administrator still shows `push`. The startup check for auto-merge can therefore test only the user's right, see [auto-merge.md](reactions/auto-merge.md#tokens-whose-scopes-cannot-be-read). When a merge or the deletion of a branch is refused for its scope, the adapter rewrites the message so that it names `write:repository`.

## Fields of an issue

- Priority, issue type, and parent do not exist in Gitea and stay empty. Do not derive them from something else.
- `branch_name` is the issue's `ref`, passed on unchanged.
- The assignee is the first of the issue's assignees.
- The list comes newest first and has no sort parameter, so the adapter sorts candidates by creation time.
- Blockers come from `/issues/{index}/dependencies`. The listing does not carry them, so they are read [for one candidate at a time](orchestration/blockers.md#the-read-budget-of-a-pass).

**Use the index, never the global id**, as on [every forge](trackers/forge-adapters.md#pull-requests-among-issues). The global id even differs when the same pull request is read as an issue.

### The type of a user is not always there

Newer Gitea gives the type of a comment's author. `User` is a person and `Bot` a bot. Forgejo and older Gitea give none, and any other value is unknown as well. The kind is then empty and never "person". No pattern in the name takes its place.

Reviews do not use the type. For the author of a review, only `bot_usernames` tells a bot from a person, see [bot-review.md](reactions/bot-review.md#who-counts-as-a-bot).

## Labels

### An unknown name attaches nothing and succeeds

Gitea answers success when a label is attached by a name that does not exist, and the issue stays as it was. A state change would silently not happen. So the adapter looks up the id of each label and attaches by id. An error in the lookup is then visible.

### Labels are removed by id

The route does not take a name, and the status of its refusal changes between versions. The id comes from the issue's own labels and not from the labels of the repository, because a label of the organization is on the issue but not in the repository's list.

The deletion answers 204 without the labels, and a label that vanished in between gives 404 or 422, depending on the version. The [confirming read](trackers/tracker-writes.md#a-success-is-confirmed-never-assumed) settles each case.

### Missing labels are created

The adapter creates a label that it needs and that the repository lacks, in lower case and with a fixed gray color. Gitea refuses a label without a color. GitHub needs no such step in its adapter, because there a name is passed on as it is.

Read all pages of the repository's labels first. A label on a later page would otherwise be created a second time.

### Organization labels need a scope

The [check for missing labels](trackers/label-states.md#the-check-for-missing-labels) also reads the labels of the organization that owns the repository.

- A token without `read:organization` gets a 403, even when the owner is a person, because Gitea checks the scope before the owner. The adapter then checks the labels of the repository alone. Only when one of the checked names is missing there does it log the warning `organization labels not readable, checking configured labels against repository labels only`.
- With the scope, a person's repository gives 404, which means "no organization labels".
- A 401 or any other failure ends the check with a warning.

## Comments and write access

**Comments.** The route returns all comments of an issue in one answer and ignores a page size. Its `since` filter works on the update time in whole seconds and includes the second it names. The change read therefore cuts its point to the second and reads that second again.

**Who can write.** The adapter reads the repository's list of assignees and looks for the author's login, ignoring letter case. The other routes do not answer the question:

- The route for a collaborator's permission answers only for administrators and for the account itself. Everybody else gets 403, whatever the scope. It also leaves out rights that a team has on one part of the repository.
- The list of collaborators gives no level, and teams can be read only by an owner of the organization.
- `/assignees/{assignee}` also accepts accounts that may only read pull requests.

The list holds accounts with write access and the person who owns the repository. In an organization it also holds members of teams that may read issues or pull requests without writing, so the answer is too generous there. A site administrator without a role in the repository is missing. The behavior in an organization was read from Gitea's source, because the lab has no organization.

A 404 means that the repository is not readable. It is an error and never a refusal of the author.

## Reviews

### The review decision is composed

Gitea has no summary of the reviews. The adapter builds the facts from several reads, and the [shared rule](trackers/forge-adapters.md#decisions-no-adapter-makes-itself) decides:

- The latest approval or change request of each reviewer counts. Gitea calls the latter `REQUEST_CHANGES`. Dismissed reviews and plain comments are left out. The comments of a dismissed review are not passed on either.
- The branch route gives `required_approvals` of the base branch. The rule is not met while fewer reviewers than that have an official approval as their latest review. A 404 means that no approval is required. Any other failure fails the read, and so does a value that is not an integer.
- A requested reviewer counts only when nothing above applies. It means "review requested", which is no wait for a required approval.

An outdated approval counts, as it does for Gitea itself. Gitea has a setting to ignore it, but only administrators can read that setting.

**A review with an unreadable time fails the read**, if it could change the decision. The order of reviews depends on the time. A substitute value could let an old approval win over the change request that replaced it.

### Positions of a comment are line numbers

A review comment has a `position` and an `original_position`. Both are line numbers in the file and not offsets in the diff. The first belongs to the new side, the second to the old side, and the side without the comment has `0`. The adapter takes the new side when it is above zero, then the old side, then zero. Comments without a position, or outside the diff, exist and are kept.

**A new side of zero does not mean "outdated".** Every comment on the old side has it from the start.

### Nothing shows that a comment is outdated

Gitea knows it internally but does not send it, so the adapter never marks a comment as outdated. These fields look like a substitute and are none:

- The commit of a comment. On the new side it is the commit that last changed the line, and on the old side the head at the time of writing. Neither follows a push.
- `stale` of a review. Any push sets it, whatever the push changed.
- The update time. It moves for an edit of the text too.

Each of them would drop comments that are still valid.

## Mergeability is one boolean

`mergeable` is true or false, without a reason and without "still computing". A draft is `blocked`, a mergeable pull request is `clean`, and everything else is `unknown`. A conflict and a check that is still running look the same, and no other field separates them.

So [auto-merge](reactions/auto-merge.md) waits on a conflict, and the [merge conflict reaction](reactions/merge-conflict.md#when-a-conflict-is-known) never starts a run on Gitea.

## The merge call

- A successful merge answers without a body, so the result has no commit.
- The head commit that Sortie saw is sent along, and a pull request that moved is refused with 409. An already merged one is refused with 405.
- Sortie deletes the branch and waits for checks itself. Gitea's own options for both stay unused.
- Branch names are encoded, slashes included.

## Commit statuses

Gitea has no check runs. The commit status is the only source for checks, for the CI reactions and for the merge alike.

- **`state` at the top is wrong for a commit without CI.** It says `pending` although nothing ran. The adapter counts the statuses itself.
- **`total_count` is the length of the page**, not the total. Only a header has the total.
- **Read every page.** A failure on a later page would otherwise read as passing.
- **The field of one status is `status`**, while the one at the top is `state`. They are easy to confuse.

| Gitea's status | Check |
| --- | --- |
| `success` | Passed |
| `failure`, `error` | Failed |
| `warning` | Finished, does not fail |
| `skipped` | Finished, skipped |
| `pending`, anything else | Not finished |

The log excerpt is made from the description and the link of the status. The adapter never opens the link, because it leads to a server that Sortie has no reason to trust.

### Required checks

The branch route also carries the patterns of the required checks. Which patterns the adapter understands is in [handoff-hold-checks.md](orchestration/handoff-hold-checks.md#which-checks-count). One with `[`, `]`, `{`, `}`, or a backslash marks the [list as unread](trackers/forge-adapters.md#a-refusal-is-not-an-outage), unless `ignore_checks` names exactly this pattern.

A pattern counts as reported when any status matches it, one in `ignore_checks` included. An entry of `ignore_checks` that equals a pattern removes the pattern. A refused read of the statuses names `read:repository`.

## Paging differs between routes

| Routes | Paging |
| --- | --- |
| Issues, labels of the repository, dependencies | `Link` header |
| Reviews, review comments, timeline, commit statuses, labels of an issue | By page number. Most send **no** `Link` header, and a loop that follows it stops after the first page. |
| Comments of an issue | None, everything in one answer |

The server can lower the page size, so do not expect the size you asked for.

The timeline holds the label events of a pull request and is read from the oldest entry. At the page limit the newest entries are missing, and a label command is one of them. The adapter warns when this happens.

## Errors and limits

Gitea answers with `{"message", "url"}`, and only the message is used. A 423 means a locked or archived repository. The error kinds are in the [tracker contract](trackers/tracker-contract.md#http-statuses).

Gitea has no rate limit of its own. A 429 comes from a proxy in front of it. Gitea sends no `ETag` either, so the conditional requests of the GitHub adapter have nothing to work with here.

## Testing a change

The live suite runs with `SORTIE_GITEA_TEST=1` and is skipped without it. `scripts/gitea-integration-provision.sh` starts a container, fills it, and prints the variables, so no stored credential is needed. A test whose data is missing is skipped with a message.

A token made by hand needs the [scopes above](#token-scopes). When every test fails in the same way at the start, the token may not read the user or the repository.

These properties of the test data are easy to lose:

- A user made by an administrator must change the password before a token can be made. The create command has to switch this off.
- Gitea refuses a change request on one's own pull request. The reviewer and the bot are therefore accounts of their own.
- One commit needs more statuses than fit on a page.

**What the lab does not show.** Without a CI system it produces only some of the status values. The others are covered by unit tests. It has no organization.

For routes, fields, and values, ask the OpenAPI description of the server itself. It fits the version in front of you. Where a request shows something else, as with the `labels` filter, the request is right.
