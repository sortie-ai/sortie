# Forge contract: source-control adapter and CI status provider

A forge is the service that holds the pull requests: GitHub, Gitea, or GitLab. Sortie reaches it through two interfaces. `SCMAdapter` reads and changes pull requests, and `CIStatusProvider` reads checks. This page states what each operation promises, for a maintainer who changes an adapter or adds a forge.

How a reaction uses the operations is in the [documents of the reactions](../reactions/watch.md). The decisions that all forges share, such as how checks become one verdict, are in [forge-adapters.md](forge-adapters.md). Reads and writes of issues are in [tracker-contract.md](tracker-contract.md).

An adapter has several operations and can write. A provider only reads, and its name says so.

## Rules for every operation

- **The caller names the repository.** Owner, repository, and pull request number come from the pull request, as `.sortie/scm.json` records it, never from the tracker's project. Issues can be tracked in one repository while the pull request is in another. No operation on this page uses a `project` from the configuration.
- **Field names of the forge stay inside the adapter.** Results carry only the types on this page.
- **Operations can run at the same time.** Every implementation MUST be safe for concurrent use.
- **An empty list is not nil.** A list operation that finds nothing returns an empty list.
- **Errors are typed**, as `SCMError` or `CIError`, see [Errors](#errors). None of them stops Sortie.

A wrapper around an adapter or a provider MUST forward every operation, the optional ones included.

## Operations of `SCMAdapter`

| Operation | Result | Reads or writes |
| --- | --- | --- |
| `FetchPendingReviews` | Comments of reviews that request changes | Reads |
| `FetchBotReviewComments` | Comments that bots wrote | Reads |
| `GetReviewDecision` | The [review decision](#review-decision) | Reads |
| `GetCIStatus` | The state of the checks for a merge | Reads |
| `GetMergeability` | The [state of the pull request](#state-of-a-pull-request) | Reads |
| `ListLabelEvents` | The [label journal](#label-journal), oldest first | Reads |
| `MergePR` | The merge commit | Writes |
| `DeleteBranch` | Nothing | Writes |
| `RemoveLabel` | Nothing | Writes |

There is no operation that reads a diff or posts a comment. An agent that reviews a pull request does both with its own tools.

### Review comments and who is a bot

`FetchPendingReviews` returns only comments of reviews that request changes. Approvals and reviews that only comment are left out. On GitLab, which ties no comment to a verdict, it returns the comments of [every reviewer who requests changes](../reactions/review-comments.md#which-comments-are-actionable). `FetchBotReviewComments` returns comments of bots, whether or not the review requests changes. Gitea's adapter leaves out dismissed reviews in both.

A bot is an author that the forge marks as one, or whose name is in the operator's `bot_usernames`, compared without regard to letter case. The work is split:

- `FetchPendingReviews` MUST leave out only authors that the forge marks. It does not know the operator's list. The reaction drops those names itself.
- `FetchBotReviewComments` gets the list, which can be empty, and applies both conditions.

Gitea marks no author of a review, so there `FetchPendingReviews` returns the comments of bots too.

Both operations return comments with these values. None of them says whether the author is a bot, because the adapter decides that before it returns the comment.

| Field | Value |
| --- | --- |
| `ID` | Unique in the pull request. The forge's identifier, or one made from that of the review for the text of the review itself |
| `FilePath` | The file, empty for a comment on the whole pull request |
| `StartLine`, `EndLine` | The lines. `0` for a comment without lines, and `EndLine` is `0` for a single line. Only GitHub reports a range |
| `Reviewer` | The author, also for a bot |
| `Body` | The text |
| `SubmittedAt` | When the reviewer published the comment, in UTC |
| `Outdated` | The forge reports that a push changed the code under this thread |

**`Outdated` is a positive signal only.** `false` means that the forge made no such report, not that the code is unchanged. The mark belongs to the thread, so a reply written after the push has it too. An adapter whose forge has no such signal leaves it `false`. Outdated comments are returned, and the [reaction](../reactions/outdated-comments.md) decides about them.

**`SubmittedAt` is the time of publication.** When a forge dates a comment from its draft, the adapter takes the time of the review. Gitea's adapter does that only for the text of the review. For a comment on a line it takes the time at which the draft was saved. A missing or invalid time becomes the zero time and MUST NOT fail the read. A comment without a time does not extend the debounce, and it is dropped if it is outdated.

### Review decision

`GetReviewDecision` returns the first of these values that holds:

| Value | Meaning |
| --- | --- |
| `CHANGES_REQUESTED` | A request for changes stands |
| `REVIEW_REQUIRED` | An approval rule is not met, counted as the forge's own merge gate counts. A requested reviewer alone never gives this value |
| `APPROVED` | The forge reports approval, or its approval rules are met |
| `REVIEW_REQUESTED` | A requested or assigned reviewer has not approved. Only adapters that read reviewer requests return it (GitLab, Gitea) |
| `NOT_REQUIRED` | None of these |

`APPROVED` does not prove that a person approved. GitLab Enterprise reports approval when no rule applies.

### State of a pull request

`GetMergeability` returns these values from one read of the pull request:

| Field | Value |
| --- | --- |
| `Mergeability` | `clean`, `unstable`, `blocked`, `dirty`, or `unknown` |
| `Draft` | The pull request is a draft |
| `HeadSHA`, `BranchName` | The head commit and its branch |
| `BaseBranch` | The target branch, empty only if the forge omits it |
| `Merged` | It is merged |
| `MergeCommitSHA` | The merge commit, set only when `Merged` is true |
| `Closed` | The forge no longer considers it open |
| `URL` | Its web page as the forge reports it, empty if it reports none |

- `dirty` means a merge conflict. `unstable` means that it can be merged although a check that is not required fails or still runs. `blocked` means that a protection rule prevents the merge.
- `unknown` means that the forge still computes the answer or does not tell. The caller MUST wait and MUST NOT take it for a conflict.
- On some forges a merged pull request is also closed. A caller that means "closed without a merge" tests `Closed` and not `Merged`.
- The type also has fields for the review decision and the checks. This operation leaves them empty, and callers use `GetReviewDecision` and `GetCIStatus`.

### State of the checks for a merge

`GetCIStatus` answers `success`, `pending`, `failing`, or an empty string when the head has no checks. It takes a pull request, while [`FetchCIStatus`](#operations-of-cistatusprovider) takes a commit or branch. The two can differ for the same commit, because they read different sources on [GitHub](../github-adapter-notes.md#checks) and on [GitLab](../gitlab-adapter-notes.md#checks).

### Merging

`MergePR` takes the strategy (`merge`, `squash`, or `rebase`), a title and a message, and the head commit that the caller has checked. An empty title or message selects the default of the forge. The forge MUST refuse the merge when the head has moved.

A refusal with HTTP 405 or 409 is a `scm_conflict_error`. It covers a moved head, a protection rule, and a pull request that someone has merged already. In the last case the message MUST contain `already merged`, in any letter case, and the adapter MUST have [confirmed the merge](forge-adapters.md#errors-of-a-source-control-call) first. The caller treats that as success and everything else as a reason to try later. The result of a successful merge has no field for it.

### Deleting a branch and removing a label

`DeleteBranch` returns `scm_not_found` for a branch that is gone, and the caller treats that as done. `RemoveLabel` returns no error for a label that is gone.

### Label journal

`ListLabelEvents` returns one entry for each time a label was added or removed.

| Field | Value |
| --- | --- |
| `ID` | The identifier of the entry, unique in the pull request |
| `Label` | The name in lower case, so that the caller does not normalize it again |
| `Actor` | The login of the person |
| `Added` | `true` for added, `false` for removed |
| `At` | The time of the entry, in UTC |

The [label commands](../reactions/label-commands.md) store the last position they read as time and identifier. These rules are therefore strict:

- **Identifiers MUST sort as text in the order of the journal** among entries with the same time. Adapters pad a numeric identifier with zeros to 19 digits. An identifier that does not sort, such as a random UUID, needs a substitute that does.
- **A missing or invalid time MUST fail the read** with `scm_payload_error`, and the adapter MUST NOT put another time in its place. The zero time lies before every stored position, so the command would be lost without a trace. Only entries that the adapter keeps are checked. An entry of another type cannot fail the read.

### Optional operations

An adapter can offer more by having one of these operations. The caller tests for it.

| Operation | Purpose | Without it |
| --- | --- | --- |
| `FetchOutdatedCommentFacts` | For outdated comments: whether each is a reply, and when its code changed | Outdated comments are dropped |
| `VerifyAutoMergeScopes` | Which rights the token has and which it lacks for a merge | The [check of the rights](../reactions/auto-merge.md) is skipped with a warning |

`FetchOutdatedCommentFacts` returns facts only for comments the forge still has. `VerifyAutoMergeScopes` returns no rights, no missing rights, and no error when the forge does not tell. The caller then MUST go on as if the rights were there.

## Operations of `CIStatusProvider`

| Operation | Question |
| --- | --- |
| `FetchCIStatus` | What do the checks of this commit or branch say? |
| `FetchPullRequestChecks` | What do the checks of this pull request's head say, and which of them does the base branch require? |

Every provider has both. The second serves the [handoff hold](../orchestration/handoff-hold.md), and the CI reaction while `hold_handoff` is on.

Both take the names in `reactions.ci_failure.ignore_checks`. A check whose name or status context equals one of them exactly is left out of the verdict, the counts, and the log excerpt. `FetchPullRequestChecks` also leaves it out of the required checks.

`FetchCIStatus` takes a branch name or a commit. An adapter whose forge needs a commit MUST look it up itself.

### Result of the checks

| Field | Value |
| --- | --- |
| `Status` | `passing`, `failing`, or `pending` |
| `CheckRuns` | The checks, empty if there are none |
| `FailingCount` | How many of them fail |
| `LogExcerpt` | The output of the failing step of the first failing check, or the end of its log |
| `Ref` | The branch or commit that was asked for |

Each check has a name, a link (`DetailsURL`, empty if there is none), and two states. Its status is `queued`, `in_progress`, or `completed`. Its conclusion counts only when it is completed: `success`, `failure`, `cancelled`, `timed_out`, `neutral`, `skipped`, or `pending` for a conclusion the adapter does not know. Only GitHub and GitLab report `cancelled`.

[Forge adapters](forge-adapters.md) says how the checks become one status. A completed check with the conclusion `pending` does not hold that status back.

`reactions.ci_failure.max_log_lines` limits `LogExcerpt`. An excerpt from a job log opens with a line that says whether it shows the failing step or the end of the log. It is empty when the limit is `0`, when no check fails, and when the log cannot be read. CI logs can contain secrets, so the excerpt MUST NOT be stored in the database or shown in the API.

`FetchPullRequestChecks` marks each required check (`Required`), and takes its log excerpt from a required check first. It adds:

| Field | Value |
| --- | --- |
| `MissingRequired` | Required names that nothing has reported |
| `RequiredUnread` | The list of required checks could not be read |
| `RequiredIgnored` | `ignore_checks` left out a required check |
| `IgnoredSeen` | `ignore_checks` left out a check that was reported |
| `Total` | The forge's own total, when single checks cannot be read: `passed`, `running`, `failed`, `empty`, or `refused`. `empty` is also set when the forge knows that the head has no checks |

## Errors

An error has a kind, a message for the operator, and the error below it.

| Meaning | `SCMError` | `CIError` |
| --- | --- | --- |
| The network, DNS, or TLS failed | `scm_transport_error` | `ci_transport_error` |
| The credential is rejected, or lacks a right | `scm_auth_error` | `ci_auth_error` |
| Another HTTP error, such as a rate limit or a server error | `scm_api_error` | `ci_api_error` |
| The pull request, branch, commit, or repository does not exist | `scm_not_found` | `ci_not_found` |
| The answer is malformed | `scm_payload_error` | `ci_payload_error` |
| The forge refused a merge with 405 or 409 | `scm_conflict_error` | none |

Only `MergePR` returns `scm_conflict_error`.

`CIError` also has `Permission`. When the forge refused a read of `FetchPullRequestChecks`, it names the missing right in the forge's own words. It is empty for every other failure. An expired token is a `ci_auth_error`, but not a refusal.

A failed read that a check needs makes the watch [wait as `backoff`](../reactions/waits.md#when-the-next-check-comes) and logs a warning with the error. Not needed in this sense are the read of the [link](../reactions/waits.md#what-a-watch-knows-about-its-issue-and-pull-request) and the read of the review decision in [`review_comments`](../reactions/review-comments.md#when-a-read-fails). The log is where an operator sees the kind, for example `ci status fetch failed, retrying with backoff`. What a failed write leads to is in [auto-merge.md](../reactions/auto-merge.md).

## Registration and configuration

Each forge package registers its adapter and its provider under the name that `provider` selects: `github`, `gitea`, or `gitlab`. A name without a registration stops the start, and `sortie validate` reports it.

Sortie builds one `SCMAdapter` when at least one reaction is on, `ci_failure` included, and all reactions share it. It builds a `CIStatusProvider` only for `ci_failure`. `label_commands` counts as on when it has a provider and at least one label.

A constructor gets a map of settings, collected in this order. A later source fills only the keys that are still missing:

1. the top-level block named after the provider, such as `gitea:`;
2. `api_key`, `project`, and `endpoint` of the `tracker` block, if `tracker.kind` is the same forge;
3. for the `SCMAdapter` only, the keys of `review_comments`, `auto_merge`, `bot_review`, and `merge_conflicts` that are not [common settings](../reactions/watch.md#common-settings-of-a-reaction-block).

So a reaction can use one forge while the issues live elsewhere, as long as the forge's own block has the credential. Which keys a forge needs is in the notes for [GitHub](../github-adapter-notes.md), [Gitea](../gitea-adapter-notes.md), and [GitLab](../gitlab-adapter-notes.md).

The constructor of a provider also gets `reactions.ci_failure.max_log_lines`. A constructor MUST return an error when a required key is missing, which stops the start.
