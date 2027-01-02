# Jira adapter notes

Working notes for whoever changes the Jira tracker adapter (`tracker.kind: jira`): where Jira differs from Sortie's model, and the failures that are hard to recognize. What every tracker adapter must do is in the [tracker contract](trackers/tracker-contract.md), and the order and confirmation of writes in [tracker-writes.md](trackers/tracker-writes.md).

## Two products behind one adapter

`tracker.api_version` selects the product: `"3"`, the default, is Jira Cloud, and `"2"` is Jira Server or Data Center. Any other value is a configuration error. The choice reaches almost every layer, so treat a change to a read as two changes until both versions are checked.

| | Version 3, Cloud | Version 2, Server and Data Center |
| --- | --- | --- |
| Search route | `/rest/api/3/search/jql` | `/rest/api/2/search` |
| Paging of a search | Cursor | Offset |
| Description and comment text | Atlassian Document Format | Wiki markup |
| `tracker.api_key` | `email:token` | Personal access token, or `user:password` |

### Version and host must agree

The adapter compares the version with the host of `tracker.endpoint` before it sends anything. A host that ends in `.atlassian.net` is Cloud.

- Version 2 on a Cloud host is refused.
- Version 3 on any other host logs a warning that starts with `api_version 3 against non-cloud endpoint will return 404` and goes on, because hosted Jira can have other names too. `localhost` and loopback addresses draw no warning, since they are test servers.

`tracker.project` is the project key, such as `PROJ`. `tracker.endpoint` is the base address of the site, and it is required. An address that contains `/rest/api/` is refused. Jira does not use the [shared address parser](trackers/forge-adapters.md#the-endpoint-address): it needs only a scheme and a host.

## Credentials

One key holds both ways to sign in. A value with a colon is `user:secret` and is sent as Basic. A value without a colon is a personal access token and is sent as Bearer. A colon as the first or last character is always an error.

The version decides which form is allowed, not the host. Version 3 accepts only the form with a colon. So a self-hosted Jira with a personal access token fails as long as `tracker.api_version` is left at its default. The remedy is either version `"2"` or a key of the form `email:token`, and the error from `sortie validate` names both.

### Scopes for writes

An Atlassian token with scopes needs write access as soon as Sortie writes to an issue. The classic scope `write:jira-work` covers every write. With granular scopes, a state needs `write:issue:jira` and `write:issue.property:jira`, a label needs `write:issue:jira`, and a comment needs `write:comment:jira` beside several read scopes, which Atlassian's REST API reference lists for the route. Which settings make Sortie write is in [tracker-writes.md](trackers/tracker-writes.md#where-each-write-is-described).

### No OAuth

OAuth is not supported and SHOULD NOT be added: Sortie is a background service without a page for a person to sign in.

### Sign-in blocked by a CAPTCHA

After repeated failed logins Jira can ask for a login in the browser, and until then it refuses a token that is correct. It says so in the header `X-Seraph-LoginReason: AUTHENTICATION_DENIED`. The error is an ordinary auth error, and its message adds `CAPTCHA challenge triggered`. A person who has replaced the token and still gets 401 must log in once in the browser.

## Offline checks

`sortie validate` gives the verdict of the constructor, by calling the constructor's own helpers.

| Check | Severity |
| --- | --- |
| `tracker.endpoint.missing`, `tracker.endpoint.api_suffix`, `tracker.endpoint.invalid` | error |
| `tracker.api_version.invalid`, `tracker.api_version.cloud_conflict` | error |
| `tracker.api_key.jira_format`, `tracker.api_key.jira_cloud_format`, `tracker.api_key.jira_v3_format` | error |
| `tracker.active_states.untrimmed_element`, `tracker.terminal_states.untrimmed_element` | warning |
| `tracker.states.overlap` | warning |

An invalid version suppresses the check for the conflict with the host, because the constructor never gets that far either. Keep this when you change the order.

## Identifiers

Jira gives an issue a numeric id and a key such as `PROJ-123`, and a query matches them through different fields. Sortie's `id` is the number, and its `identifier` is the key.

**A key in place of an id gives no error.** The read of states by id drops every value that is not all digits, and sends nothing when none is left. The issue is then absent from the result, as if it did not exist. When reconciliation stops noticing changes, check the form of the ids first.

Both state reads ask for at most 40 issues in one request. They are GET requests, and a long list would exceed the URL limit of the server. The number is a safety margin, not a measured limit.

The link of an issue is its page under `tracker.endpoint`, without user name and password. A credential written into the address therefore never reaches the API or the dashboard.

## Queries

The adapter removes double quotes from every project key, state name, and issue key before it puts them into a query. It does not try to escape them: a quote ends the text in the query, and removing it is the only protection.

### `query_filter` is JQL

`tracker.query_filter` is a piece of JQL. The adapter neither parses nor checks it, so a mistake shows up only as a failed listing. It is joined with `AND` to the candidate query and to the query by states. As on every tracker, [reads by id or key leave it out](trackers/tracker-contract.md#the-query-filter).

**Keep the parentheses around the filter.** A filter with `OR` at its top level would otherwise widen the query beyond the project and the states. Nothing else contains it.

## Fields

### Priority

`priority` is the id of the priority, and only when it is an integer. `priority_name` is its name, which is the better condition in a dispatch rule or in the candidate order: an id says nothing about urgency once an administrator adds or reorders priorities. The adapter does not read the site's list of priorities, so a name that Jira does not have draws no warning.

`priority_rank` comes from the listing. The candidate query sorts by priority, most urgent first, and then by creation time. The adapter numbers the priority ids in the order of their first appearance over all pages, so a site's own priority ranks where Jira puts it. An issue without a priority gets no rank, because Data Center lists such issues first and Cloud lists them last. The agent's `search_issues` uses the same listing.

### Times, branch, and comment authors

- **Times** are kept as Jira sends them, with milliseconds and an offset without a colon. A reader that accepts only RFC 3339 fails on them.
- **The branch name** is always empty, because the issue does not carry it. Jira has the data only under `/rest/dev-status/`, outside the documented REST API, and only when a source-control tool is connected. Treat a use of it as a new integration, not as one more field.
- **The author of a comment** is shown with the display name. The identity, `author_id`, is the account id on Cloud and the user name on Data Center. Which kinds of author each product reports is in [comment-feed.md](orchestration/comment-feed.md#bots-apps-and-external-people).

Comments never come with a search result. The direct read of an issue sends at least one more request for them.

## Blockers depend on the name of a link type

A blocker is a link whose type is named exactly `Blocks` and that has an inward issue. That inward issue is the blocker. A link with only an outward issue is skipped, so an issue that waits for this one is not taken for a blocker.

**A renamed link type makes all blockers disappear.** The name is compared exactly and is not configurable. After a rename, blocked issues are dispatched as if nothing blocked them, without an error or a warning. When Sortie starts a blocked issue, check the name of the link type first, and then on which side of the link the site puts the blocking issue.

## Text

On Cloud, descriptions and comments are document trees in the Atlassian Document Format. The adapter reduces them to text, since otherwise raw JSON would reach the prompt.

**Content can be lost without a sign.** The adapter keeps `text` nodes and adds a line break after block nodes. A node that holds its content in another way, such as a mention, an emoji, or an inline card, adds nothing. When an agent seems to miss part of a description, compare the text it got with the issue in the browser.

On version 2 the fields are plain strings with wiki markup, and the agent sees the markup as it is. Translating it is not the adapter's task, and the adapter does not ask Jira for the rendered HTML.

A comment is written in the same form. On Cloud, each line becomes a paragraph of its own, because Jira does not show a line break inside one text node.

## Transitions

A move asks the issue for its available transitions and [takes one of them](trackers/tracker-writes.md#state-transitions). Which transitions exist depends on the project's workflow and the issue's current status. So read them from the issue's own transitions route before you rely on a list of states.

## Label writes

A label edit answers 204 without a body, so the [confirming read](trackers/tracker-writes.md#a-success-is-confirmed-never-assumed) is never saved. A removal is one request with an entry for each matching spelling.

The adapter works with either answer to what is unknown about Jira here:

- Whether a removal ignores letter case. The request therefore names only spellings read from the issue.
- What a removal of an absent label returns. The adapter never sends one knowingly, and a rejection is settled by the confirming read.

Atlassian documents delayed visibility for its search only. The live tests read an issue directly after each write, without a wait. The state reads by id are searches and can trail a write.

## Paging

Comments use an offset on both versions, unlike [searches](#two-products-behind-one-adapter). A change to paging usually touches more than one loop.

**A lost cursor looks like the end.** The cursor loop ends when the response has no cursor, and nothing reports a missing one. A cut-off result therefore cannot be told from a complete one. Linear raises `tracker_missing_end_cursor` in this case, and Jira does not.

The change read of comments goes from the newest page backward and stops at the first page with a comment it knows, as [comment-feed.md](orchestration/comment-feed.md#cost-of-the-reads) describes. It tests for any known comment on the page, not for the oldest: with that test, one deleted comment would make every later read go to the last page.

## Errors and rate limits

A 404 on the read of an issue or its comments names the issue key instead of the route. At most 512 bytes of a response go into an error message.

No quota of Jira is in the code. A 429 becomes an API error, and its `Retry-After` survives only in the message. Look up quotas and headers in Atlassian's documentation for the product in question.

## Testing a change

The live suite runs with `SORTIE_JIRA_TEST=1` and is skipped without it. It needs `SORTIE_JIRA_ENDPOINT`, `SORTIE_JIRA_API_KEY`, and `SORTIE_JIRA_PROJECT`. `SORTIE_JIRA_ACTIVE_STATES` and `SORTIE_JIRA_QUERY_FILTER` are optional. The credential must be able to move, comment on, and label an issue of the project.

- **Version 2 has no live test.** The suite sets no version and so always tests Cloud. After a change to the version 2 path, try it against a Data Center server yourself.
- **The unit test data is written by hand.** It shows what somebody believed Jira returns, so it is no evidence about Jira.

For routes, JQL, document nodes, and scopes, read Atlassian's REST API reference for the version in question.
