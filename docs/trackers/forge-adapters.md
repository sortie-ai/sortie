# What the GitHub, Gitea, and GitLab adapters share

GitHub, Gitea, and GitLab are forges: one service with issues, pull requests, and checks. For a maintainer who changes one of these adapters, or adds another, this document holds the rules they have in common. The operations themselves are in [tracker-contract.md](tracker-contract.md) and [forge-contract.md](forge-contract.md). What is true for one forge only is in its notes: [GitHub](../github-adapter-notes.md), [Gitea](../gitea-adapter-notes.md), [GitLab](../gitlab-adapter-notes.md).

## One package per forge

One package per forge registers everything for that forge under its name: the tracker, the source-control adapter, and the CI status provider. They belong together because they share credential, addressing, paging, error forms, and the label and comment routes of the service. The decision is in [ADR-0016](../decisions/0016-place-forge-integrations-in-one-package-per-forge.md).

- A forge package MUST NOT import another forge package or the orchestrator.
- Every response is translated to Sortie's own types before it leaves the package.
- The orchestrator and the start of the program reach the kinds through the registry and never call the package directly.
- There is no client library of a forge among the dependencies, and none SHOULD be added. Sortie is one binary without runtime dependencies, and the routes it needs are few.

What two forges have in common is transport and decisions, not the form of their data. So HTTP calls, paging, and retries at construction come from a shared HTTP package, labels and states from a shared issue package, and the decisions below from a shared forge package. There is no common base type.

## Decisions no adapter makes itself

An adapter reads and translates. What the facts mean is decided in one shared place, so that two forges cannot answer the same question differently. A new forge adapter MUST use these decisions and MUST NOT restate them.

| Question | Shared answer |
| --- | --- |
| Which conclusions fail a check | Failure and timeout |
| What a canceled check means | No result: it holds the verdict at pending and does not fail it |
| What the checks say together | Failing if one failed, else pending if one is unfinished or canceled, else passing |
| What no checks mean | Pending for the CI verdict, "no gate" for the merge |
| What an unreadable list of required checks means | Every check counts as required |
| Which fact decides the review decision | On Gitea and GitLab, the order in the [forge contract](forge-contract.md#review-decision); GitHub reports a decision of its own |
| Who is a bot | See [bot-review.md](../reactions/bot-review.md#who-counts-as-a-bot) |
| How label events are ordered | By time, then by the numeric id padded to equal width |
| How long an answer about write access is kept | See [the access lookup](../orchestration/comment-feed.md#the-access-lookup-on-a-forge) |

In the [checks of a pull request](forge-contract.md#operations-of-cistatusprovider), a canceled check that the branch does not require counts as finished.

### The verdict comes from the checks

A CI status provider MUST compute the verdict and the number of failures from the list of checks it returns, never from a total that the forge reports. Gitea, for example, reports `pending` for a commit without any CI. A shared test assertion recomputes both values from the returned list.

A total of the forge is used in these cases only:

- GitLab's merge gate reads the state of the pipeline, for the reasons in [its notes](../gitlab-adapter-notes.md#the-merge-gate-reads-the-pipeline-state).
- GitHub's total of a commit is used beside the list of a pull request's checks when the token [cannot read check runs](../github-adapter-notes.md#when-the-token-cannot-read-check-runs).

**An unknown value.** Gitea and GitLab give a check with a state they do not know the status `in_progress`, which holds the verdict at pending. The conclusion `pending` on a completed check does not: such a check counts as passed. GitHub reports a completed check run that is `stale`, or has a conclusion the adapter does not know, in this way, so both count as passed. Ask the service which values a field can take, but do not rely on the list being complete.

### A refusal is not an outage

A 403 that is not a rate limit means that the token may not read a route. A 401 rejects the credential itself and is no refusal in this sense.

A list of required checks that is refused or not found is marked as unread, and so is that of a pull request without a base branch. Any other failure of that read fails the whole read, so an outage is never taken for a branch that requires nothing. A refused read of the checks themselves names the missing right.

## Errors of a source-control call

Each package has one classifier for HTTP errors, and it yields tracker errors. The source-control adapter and the CI provider convert them to their own kinds through shared code. These rules protect the merge:

- **Only the merge call can return a conflict.** The same status from any other route keeps its own kind, and the text of the message never decides.
- **"Already merged" is observed, not read from a message.** After a rejected merge the adapter reads the pull request again, and reports "already merged" only when that read shows it. A reworded rejection therefore changes nothing, and a head that moved is not mistaken for a merge. If the second read fails, the original conflict is returned, which costs at most one more round.

A branch and a label that are already gone [end differently on purpose](forge-contract.md#deleting-a-branch-and-removing-a-label). The adapters recognize an absent branch by the status 404 only.

## No retries and no waiting

An adapter does not repeat a failed request and never sleeps because of a rate limit. It returns the error, and the orchestrator decides about the delay. The server's `Retry-After` reaches a person only as text: GitHub's in the error message, Gitea's and GitLab's in the log message `rate limited`. Only the [check at construction](tracker-contract.md#checks-at-construction) repeats a request.

## The endpoint address

Every constructor of a forge, and the constructor of the Linear adapter, parse the address with the same code. It must be an absolute `http` or `https` address with a host, without a query and without a fragment. White space around it and slashes at its end are removed.

- An IPv6 address without brackets does not parse. This is the form that `ip addr` prints. It stops the start instead of failing the first request.
- The parser's own error text quotes the whole address, which can hold a password. So the message of the adapter shows the address without user name and password, and cut off at a `?` or `#`.

### Issues and pull requests can use two addresses

An `endpoint` in the provider's own block, for example `gitea:`, applies to pull requests and checks, while the tracker keeps using `tracker.endpoint`. Where a constructor takes its settings from is in the [forge contract](forge-contract.md#registration-and-configuration).

`sortie validate` checks `tracker.endpoint` only. This is why each constructor MUST check its own address.

## Pull requests among issues

GitHub and Gitea treat a pull request as an issue with a number from the same series. Their adapters drop pull requests from every listing, and answer "not found" when a read by number finds one. GitLab numbers merge requests separately, but lists tasks, incidents, and test cases as issues, see [its notes](../gitlab-adapter-notes.md#issue-types).

GitHub and Gitea return the state of one issue per request, so their adapters read several issues with at most 8 requests at a time, and the first error ends the whole read. GitLab answers for many issues at once.

An issue is addressed by its number in the repository or project, and this number is both its id and its identifier. Each forge also has an id that is unique in the whole service. The adapters never read it, because the routes of an issue do not accept it. The displayed id, such as `owner/repo#7`, keeps numbers of several repositories apart.

## Checking a claim about a forge

Trust these sources in this order, and add what the notes of the forge say about each:

1. a request to the service, with the token the adapter uses;
2. the description the running service gives of itself, where it has one;
3. the vendor's documentation, for the version in use;
4. the source code of the service, for a mechanism rather than a form.

Pair each claim that something is absent with a request that shows something present. Otherwise "the feature does not exist" and "the test data was wrong" look the same.
