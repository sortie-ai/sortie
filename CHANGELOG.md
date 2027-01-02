# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Your `after_create`, `before_run`, and `after_run` hooks can now do different work for each dispatch rule or stage, such as opening a pull request after coding but not after planning, with the new `SORTIE_RULE_NAME` and `SORTIE_STAGE` variables. ([#1796](https://github.com/sortie-ai/sortie/issues/1796))
- Decide which waiting issues start first, by label, state, priority, or dispatch rule, with the new `dispatch.candidate_order` list. On GitHub, issues with a value in the Priority field now start before the others even without the list, including those marked Low. ([#1628](https://github.com/sortie-ai/sortie/issues/1628), [#1666](https://github.com/sortie-ai/sortie/issues/1666))
- Scripts can act in your name, with at most your role, through personal API tokens that you create in the API or with `sortie admin personal-token` on the machine that runs Sortie. ([#1759](https://github.com/sortie-ai/sortie/issues/1759))
- Service accounts and their API tokens can be part of a Helm, Terraform, or GitOps deployment, declared under `access` in the workflow file with the secrets kept in environment variables or files. A replaced secret takes effect at the next restart. ([#1761](https://github.com/sortie-ai/sortie/issues/1761))
- The lists of API tokens, in the API, in `sortie admin`, and in the dashboard, now show when each token was created, so you can find the ones that are due for replacement. ([#1805](https://github.com/sortie-ai/sortie/issues/1805))
- Administrators can now manage people, service accounts, and the API tokens of service accounts in the dashboard. ([#1760](https://github.com/sortie-ai/sortie/issues/1760))

### Changed

- Disabling the last administrator with a password, or lowering their role, is now refused until another administrator has set one, so a team no longer locks itself out while the new administrator is only invited. ([#1760](https://github.com/sortie-ai/sortie/issues/1760))
- `sortie admin user list` now shows `invited` for a person who has not joined yet. ([#1760](https://github.com/sortie-ai/sortie/issues/1760))
- Searches with `q` in `GET /api/v1/runs/issues` are now fuzzy, so `lgn` finds `login`. To search for a whole phrase as before, use the new `text` parameter. ([#1810](https://github.com/sortie-ai/sortie/issues/1810))

### Fixed

- On Jira sites with custom priorities, waiting issues now start in the order of importance that Jira shows, instead of sometimes leaving the most urgent ones for last. ([#1628](https://github.com/sortie-ai/sortie/issues/1628))
- A label with capital letters in `match.labels`, such as `Bug`, now works in a dispatch rule, instead of never matching. After the upgrade, such a rule can send issues to a different agent. ([#1628](https://github.com/sortie-ai/sortie/issues/1628))

## [1.34.0] - 2027-01-01

### Added

- People can now sign in to Sortie with a user name and a password, as a viewer, an operator, or an administrator. ([#1757](https://github.com/sortie-ai/sortie/issues/1757))
- On a new installation, you create the first administrator account with a one-time setup code, which a script can choose in advance through `SORTIE_SETUP_TOKEN`. ([#1504](https://github.com/sortie-ai/sortie/issues/1504))
- The new `sortie admin` command manages users, turns sign-in on or off, and restores access when an administrator is locked out. ([#1504](https://github.com/sortie-ai/sortie/issues/1504))
- Scripts, CI jobs, and monitoring tools can now use Sortie with their own API tokens, which an administrator can limit to a role and revoke at any time. ([#1505](https://github.com/sortie-ai/sortie/issues/1505))
- Sortie can now serve HTTPS itself with the certificate in `server.tls`, or accept sign-in through an HTTPS proxy listed in `server.trusted_proxies`. ([#1506](https://github.com/sortie-ai/sortie/issues/1506))
- With `server.metrics_anonymous`, Prometheus can collect metrics without an API token even when sign-in is on. ([#1507](https://github.com/sortie-ai/sortie/issues/1507))
- Sortie now warns at start and in the dashboard when other computers can use it without signing in. ([#1758](https://github.com/sortie-ai/sortie/issues/1758))
- On GitLab and GitHub, prompt templates can now tell that a review comment refers to an older version of the file, through its new `outdated` key. ([#1731](https://github.com/sortie-ai/sortie/issues/1731))
- Sortie can now wait until the tests and other checks on a pull request have finished before it passes the issue to a person: turn this on with `reactions.ci_failure.hold_handoff`, and list checks it should not wait for in `reactions.ci_failure.ignore_checks`. ([#1670](https://github.com/sortie-ai/sortie/issues/1670))

### Changed

- A new installation now requires an administrator account, and scripts need an API token, unless you set `server.trust_network: true`. Existing installations stay open until you turn sign-in on, but a container that does not keep its database counts as new at every start. ([#1756](https://github.com/sortie-ai/sortie/issues/1756))
- A new installation without sign-in now answers API and metrics requests only under `localhost`, an IP address, or a host name set in `server.allowed_hosts` or `server.public_url`. ([#1756](https://github.com/sortie-ai/sortie/issues/1756))
- `Retry now` and `Check now` now fail with an error when Sortie cannot write to its database. ([#1756](https://github.com/sortie-ai/sortie/issues/1756))
- On Linux and macOS, only the account that runs Sortie can now read a new database file, and Sortie warns at start when other accounts can read an existing one. ([#1756](https://github.com/sortie-ai/sortie/issues/1756))
- Sortie no longer starts on a database that another running copy uses, so each project now needs its own database. ([#1504](https://github.com/sortie-ai/sortie/issues/1504))
- The usage meters on Overview now turn the warning color when you are near a limit, not only when a meter is full. ([#1758](https://github.com/sortie-ai/sortie/issues/1758))
- While an issue is parked, which means set aside until a person acts, Sortie no longer starts runs for failing checks, review comments, or merge conflicts on its pull request. ([#1689](https://github.com/sortie-ai/sortie/issues/1689))
- The Overview page of the dashboard now groups everything that needs your attention by the kind of problem, with the most serious problems first. ([#1670](https://github.com/sortie-ai/sortie/issues/1670))
- On the dashboard, an issue that Sortie has passed to a person now has an arrow as its mark, so you can tell it apart from one that is still waiting. ([#1670](https://github.com/sortie-ai/sortie/issues/1670))

### Removed

- The `copilot-cli` and `opencode` agent kinds, which 1.33.0 still converted with a warning, no longer work, and a workflow that names one fails at start. Their replacement is `agent-client-protocol`, and settings from the old block, tool permissions included, do not carry over. ([#1603](https://github.com/sortie-ai/sortie/issues/1603))

### Fixed

- An issue whose agent reaches the model's context or output limit is now parked when Sortie recognizes the limit, instead of running again and spending quota. ([#1625](https://github.com/sortie-ai/sortie/issues/1625))
- On Jira and other trackers that show recent changes with a delay, a parked issue no longer starts again by itself. ([#1625](https://github.com/sortie-ai/sortie/issues/1625))
- When an OpenCode Go plan runs out, Sortie now waits for the reset OpenCode reports, instead of using up `agent.max_sessions` on runs that do no work. ([#1677](https://github.com/sortie-ai/sortie/issues/1677))
- The number of used sessions shown to agents and on running issues now matches the count that `agent.max_sessions` limits. ([#1751](https://github.com/sortie-ai/sortie/pull/1751))
- On GitLab and GitHub, code review replies written after the commented line changed, and comments written while the agent was working on it, now reach the agent instead of being silently ignored. ([#1731](https://github.com/sortie-ai/sortie/issues/1731))
- `sortie stats` and the agent tools that read run history now open the right database when its path contains `#`, `%`, or `?`, or starts with `//`. ([#1756](https://github.com/sortie-ai/sortie/issues/1756))
- `sortie stats` now says whether the database is missing or your account may not read it, instead of printing `unable to open database file` in both cases.
- `sortie validate` now reports a wrong `server.port` or `server.host`, instead of passing a workflow that Sortie then refuses to start with.
- After a run for failing checks, review comments, or a merge conflict, Sortie now keeps watching the pull request, instead of missing new problems until a restart. ([#1689](https://github.com/sortie-ai/sortie/issues/1689))
- On Gitea and Forgejo, a skipped check no longer keeps a pull request from being merged automatically. ([#1670](https://github.com/sortie-ai/sortie/issues/1670))
- Deleting an issue on GitHub no longer stops Sortie from noticing changes to your other issues. ([#1670](https://github.com/sortie-ai/sortie/issues/1670))
- Sortie no longer starts an extra agent run for a problem that the agent has just fixed, which cost money and took the issue away from the person reviewing it. ([#1670](https://github.com/sortie-ai/sortie/issues/1670))
- On phones and in narrow windows, the labels under the progress steps of an issue no longer overlap. ([#1670](https://github.com/sortie-ai/sortie/issues/1670))
- When the agent refuses an issue, asks for input, or stops for an unclear reason, the issue is now parked instead of being started again and again. ([#1773](https://github.com/sortie-ai/sortie/issues/1773))
- When Sortie cannot start the agent, for example because it is not installed, it now tries again less and less often, and work continues by itself once you fix the problem. ([#1773](https://github.com/sortie-ai/sortie/issues/1773))
- With `reactions.merge_completion`, an issue no longer stays open after its pull request is merged because the tracker was slow to show recent changes. ([#1670](https://github.com/sortie-ai/sortie/issues/1670))
- With `tracker.handoff_state` set, automatic merging now waits until the agent has finished working on the pull request, so the agent's latest changes are no longer left out. ([#1670](https://github.com/sortie-ai/sortie/issues/1670))
- A label that asks for a fix or a review now stays on an issue that has used up its budget, and the work starts once you raise the budget. ([#1670](https://github.com/sortie-ai/sortie/issues/1670))
- When Sortie is stopped or restarted while the agent is fixing a failed check, a merge conflict, or a review comment, the fix now starts again instead of being forgotten. ([#1688](https://github.com/sortie-ai/sortie/issues/1688))

### Security

- The `sortie` binary and container image are now built with Go 1.26.12, which fixes the known Go standard library vulnerabilities that security scanners report in earlier Sortie releases. ([#1678](https://github.com/sortie-ai/sortie/issues/1678))

## [1.33.0] - 2026-12-17

### Added

- Every GitHub release now carries the OpenAPI description of the JSON API as `openapi.json`, so a client can fetch the description of the newest release from `https://github.com/sortie-ai/sortie/releases/latest/download/openapi.json` and that of any release from `https://github.com/sortie-ai/sortie/releases/download/<tag>/openapi.json`. ([#1669](https://github.com/sortie-ai/sortie/issues/1669))
- Dashboard: History run rows and the session view's Details now show the reasoning effort a run was configured with, and every History run with an agent names its model under the agent, `agent default` when the run has neither a configured nor a reported model. ([#1651](https://github.com/sortie-ai/sortie/issues/1651))
- Dashboard: on a Pipeline with more than 24 issues, the issue keys listed on each collapsed group are links to the issue pages, so an issue opens with one click or in a new tab, and a click elsewhere on the group still opens or closes it. ([#1649](https://github.com/sortie-ai/sortie/issues/1649))
- A dispatch rule on `agent-client-protocol` can now run its own model and its own launch switches, such as tool rules, through `agent-client-protocol.model` and the new `agent-client-protocol.args`, locally and on SSH workers. ([#1711](https://github.com/sortie-ai/sortie/issues/1711))
- `sortie validate` flags an `agent-client-protocol.args` that is not a list of text values or holds an empty one. ([#1711](https://github.com/sortie-ai/sortie/issues/1711))
- GitLab: a workflow can now dispatch tasks, incidents, or test cases as well as issues by listing their types in `tracker.issue_types`. ([#1717](https://github.com/sortie-ai/sortie/issues/1717))
- Stable routes of the JSON API now stay backward compatible from one release to the next, and anything due for removal is marked `deprecated` in `openapi.json` at least 60 days before it goes. Only a fix for a security or correctness defect in the API skips that notice, and the release notes announce it as a breaking change. A route marked `x-stability-level` is not yet stable and may change in any release. ([#1494](https://github.com/sortie-ai/sortie/issues/1494))
- A `slack`, `telegram`, `discord`, or `tracker_comment` destination can now send its own text for an event through `templates` on its `notifications` entry, in any language with `locale`, and an event without a template keeps Sortie's text. ([#1497](https://github.com/sortie-ai/sortie/issues/1497))
- `sortie validate` checks every notification template and names the entry, the event, and the line of a mistake in the template text, with the column except for a syntax error, and `sortie validate --render EVENT[:CASE]` shows what each template sends. A template that fails the check stops startup, and on a reload the previous configuration stays in force. ([#1497](https://github.com/sortie-ai/sortie/issues/1497))
- A `discord` destination can now let the users and roles listed under `allowed_mentions` be pinged by its messages. ([#1497](https://github.com/sortie-ai/sortie/issues/1497))
- Every release now carries `notification-templates.json`, the listing of what a notification template can use, and a template keeps working on later releases, with anything due for removal marked deprecated at least 60 days before it goes. Only a fix for a security or correctness defect skips that notice, and the release notes announce it as a breaking change. ([#1497](https://github.com/sortie-ai/sortie/issues/1497))

### Changed

- Every route of the JSON API and the health endpoints, with its parameters, status codes, and response bodies, is now described in `docs/openapi.json`, an OpenAPI 3.2 document that replaces the JSON Schema file of response bodies. ([#1493](https://github.com/sortie-ai/sortie/issues/1493))
- `agent-client-protocol.model` now selects the model on an agent that lists a model choice, so a model that agent does not offer, or refuses, fails the session start with an error saying so, where it was previously ignored for selection. An agent that lists no model choice keeps the model its launch selects and logs a warning. ([#1711](https://github.com/sortie-ai/sortie/issues/1711))

### Removed

- The `opencode` agent kind is removed, and OpenCode runs only as `opencode acp` through `agent-client-protocol`. A workflow naming `opencode` keeps running, converted, with one warning that names what to write instead, and the conversion is temporary. Converted runs are recorded under `agent-client-protocol` in run history and `sortie stats`, a reasoning level the model lacks runs at the model's own level with a warning instead of failing the turn, no OpenCode version is refused, the host's own `OPENCODE_AUTO_SHARE`, `OPENCODE_DISABLE_AUTOCOMPACT` and `OPENCODE_DISABLE_LSP_DOWNLOAD` reach OpenCode, and a `variant` key in an `agent-client-protocol` block draws no warning. ([#1601](https://github.com/sortie-ai/sortie/issues/1601))
- The `copilot-cli` agent kind is removed, and Copilot CLI runs only as `copilot --acp` through `agent-client-protocol`. A workflow naming `copilot-cli` keeps running, converted, with one warning that names what to write instead, and the conversion is temporary. Converted runs are recorded under `agent-client-protocol` in run history and `sortie stats`, a tool call outside `allowed_tools` ends its turn and the next turn carries on, `agent.max_turns` takes the place of `max_autopilot_continues` so an agent that stops early gets another turn instead of a failed one, `no_custom_instructions` withholds no instruction files on the protocol route until Copilot CLI honors the switch there, and the credential check leaves its conversation in Copilot's session store. ([#1600](https://github.com/sortie-ai/sortie/issues/1600))

### Fixed

- The status instructions Sortie adds to the first prompt of a run now open with their own `## Report your status` heading, so they no longer read as part of the last Sortie tool listed or of the workflow template's last section. ([#1647](https://github.com/sortie-ai/sortie/issues/1647))
- Dashboard: the Terminal station of the Pipeline header and the issue lane reads `varies` on its second line when Sortie cannot name the state a merged issue ends in, instead of staying blank, and the lane of an issue that ended there names the state it reached, or merged. ([#1648](https://github.com/sortie-ai/sortie/issues/1648))
- Dashboard: below the width at which the Pipeline panel drops its filter chips, every lane sets its key and agent line under its title, instead of the lanes with a short title keeping it beside the title. ([#1650](https://github.com/sortie-ai/sortie/issues/1650))
- Dashboard: clicking the Issue or PR button of a needs-attention item on Overview, with or without Cmd or Ctrl held, now opens one tab instead of two. ([#1684](https://github.com/sortie-ai/sortie/issues/1684))
- When adding the parking label to a parked issue fails, Sortie now adds it again on later polls, waiting longer between tries up to an hour, until the label shows on the issue, instead of holding the issue out of dispatch with no label to say why or to remove. ([#1697](https://github.com/sortie-ai/sortie/pull/1697))
- When the tracker read that puts pull requests in the handoff state back under their watches fails at startup, Sortie now tries it again on later polls, waiting longer between tries up to five minutes, until it succeeds, instead of leaving those pull requests unwatched until the next restart. ([#1691](https://github.com/sortie-ai/sortie/issues/1691))
- A Copilot turn cancelled over the Agent Client Protocol now takes its token count from Copilot's saved session files, waiting briefly for Copilot to write them, instead of sometimes settling on the figure Copilot sends with the cancellation. ([#1702](https://github.com/sortie-ai/sortie/pull/1702))
- A retry that finds every agent slot or SSH host busy now checks again at the next poll at the same attempt, and starts as soon as a running session ends, instead of backing off toward `agent.max_retry_backoff_ms` with a higher attempt each time and leaving a freed slot idle for up to that long. ([#1690](https://github.com/sortie-ai/sortie/issues/1690))
- Dashboard: while an issue runs, the model on the issue page and in the peek, and the reasoning effort on the issue page, are the running session's, never the previous run's. ([#1651](https://github.com/sortie-ai/sortie/issues/1651))
- With issues tracked in one repository and pull requests opened in another, the `ci_failure` reaction now reads CI checks from the pull request's repository on GitHub, Gitea, and GitLab, instead of failing every check read against the tracker project and never starting a fix. ([#1679](https://github.com/sortie-ai/sortie/issues/1679))
- A Gitea or Forgejo token without the `read:organization` scope no longer skips the check that warns about a misspelled active label. Sortie checks the repository's labels, and when an active label is missing from them it also warns that it could not read the organization's. ([#1683](https://github.com/sortie-ai/sortie/issues/1683))
- GitLab: a merge request with conflicts now starts the `merge_conflicts` reaction even when GitLab names another blocker first, such as a needed rebase or a missing approval. ([#1732](https://github.com/sortie-ai/sortie/issues/1732))
- A skill Copilot CLI loads during a run on `agent-client-protocol` now appears in the run's skills, the Skills panel, and `sortie stats`, instead of going unrecorded. ([#1724](https://github.com/sortie-ai/sortie/issues/1724))

## [1.32.0] - 2026-11-09

### Added

- Agents now get the issue comments they have not seen yet before every turn, including comments written during a run, from people with write access to the project only. It is on by default and changes agent prompts after upgrade; set `comment_feed.enabled: false` to turn it off, or place the comments yourself with the new `comment_feed` template variable. ([#1585](https://github.com/sortie-ai/sortie/issues/1585), [#1586](https://github.com/sortie-ai/sortie/issues/1586))
- `sortie validate` now checks the `comment_feed` setting and flags a misspelled field of the `comment_feed` template variable. ([#1585](https://github.com/sortie-ai/sortie/issues/1585), [#1586](https://github.com/sortie-ai/sortie/issues/1586))
- `agent-client-protocol` workflows can pass environment variables to the agent with `agent-client-protocol.env`, locally and on SSH workers. ([#1595](https://github.com/sortie-ai/sortie/issues/1595))
- `agent-client-protocol.permissions: approve-all` now approves a request to allow a single tool call; every other permission request is still refused. ([#1595](https://github.com/sortie-ai/sortie/issues/1595))
- The state API reports the web address of the tracked project as `config.tracker.project_url` for GitHub, GitLab, Gitea, Linear, and Jira. ([#1630](https://github.com/sortie-ai/sortie/pull/1630))
- Dashboard: long code blocks and JSON in messages fold to one line and expand on a click. ([#1630](https://github.com/sortie-ai/sortie/pull/1630))
- Dashboard: issue titles in Overview, Pipeline, and History are links, so an issue page opens in a new tab or from the keyboard. ([#1630](https://github.com/sortie-ai/sortie/pull/1630))
- Dashboard: the command palette's search field has a clear button. ([#1630](https://github.com/sortie-ai/sortie/pull/1630))
- Agents on `agent-client-protocol` can now be given a reasoning level with `agent-client-protocol.effort`. If an agent doesn't offer the requested level, it keeps its own and Sortie logs a warning. ([#1636](https://github.com/sortie-ai/sortie/issues/1636))
- `sortie validate` flags an `agent-client-protocol.effort` value that isn't text, and warns that `agent-client-protocol.variant` has no effect. ([#1636](https://github.com/sortie-ai/sortie/issues/1636))
- Agents on `agent-client-protocol` can now be set to one of their own session options with `agent-client-protocol.config_options`, for example a named Copilot CLI agent with `agent: <name>`. If the session doesn't offer the option or the value, the agent keeps its own and Sortie logs a warning. ([#1635](https://github.com/sortie-ai/sortie/issues/1635))
- `sortie validate` flags an `agent-client-protocol.config_options` value that isn't a mapping of text values. ([#1635](https://github.com/sortie-ai/sortie/issues/1635))
- `sortie stats --format json` and the stats API now report the input, output, cache-read, and cache-write tokens spent in each time period, whether or not the runs have a price, and every token figure of the report also gives the input tokens that were neither read from nor written to the prompt cache. ([#1610](https://github.com/sortie-ai/sortie/issues/1610))
- Dashboard: History and Analytics show tokens or cost, one at a time; Cost is the default. In Tokens, Analytics charts each period's tokens as input, output, and cache write, with cache reads apart, and splits each breakdown row's tokens the same way; the issue page splits an issue's tokens by stage runs and pull request fixes. The choice is kept in the browser, `?units=tokens` or `?units=cost` opens a page in either, and without a price source both screens show tokens. ([#1611](https://github.com/sortie-ai/sortie/issues/1611))
- Dashboard: token figures now show how they split into input, output, cache write, and cache read, and how much of the input was read from the prompt cache. In Tokens, Analytics adds Cache write, Cache read, and Cache hit rate figures and a Cache hit rate column to every breakdown, and History and the issue page show the split when you point at a run's or an issue's tokens; the issue page's budget adds a split bar and the cache hit rate. The session view lists the token kinds with the cache hit rate, splits each bar of Tokens per turn the same way, and shows Cost per model only for a session that used more than one model. ([#1616](https://github.com/sortie-ai/sortie/issues/1616))
- `sortie stats --format json`, the stats API, and the Analytics chart now place spend at the time each agent turn ended instead of when its run finished, so a long run spreads over the hours it worked. Buckets follow the range from 5 minutes up to a month, so the 7-day chart now shows hours, and each bucket reports its turns, tool calls, errors, and cost by token kind, which pointing at a Cost bar shows. The stats API and the chart also count a running session's turns as they end, while `sortie stats` counts them once the session finishes, and `GET /api/v1/stats/span` lists the sessions behind any stretch of the chart with their share of its cost and tokens. Runs recorded before this release keep counting at the time they finished. ([#1617](https://github.com/sortie-ai/sortie/issues/1617), [#1618](https://github.com/sortie-ai/sortie/issues/1618))
- Dashboard: each Analytics summary figure now shows its change from the previous range of the same length, such as +18%, 2.7x, or +3 pts for the success rate and the cache hit rate. ([#1619](https://github.com/sortie-ai/sortie/issues/1619))
- Dashboard: the Analytics chart now shows on every range, Last 24 hours included, in bars of 15 minutes, hours, days, or months that split each period's cost by token kind, mark the period still under way, and show the average and the peak. Select a bar or a stretch of bars to read its cost, its change from the stretch before, its turns, tool calls, and errors, and the sessions behind it, then zoom in down to 5-minute bars; the address keeps the selection and the zoom. ([#1620](https://github.com/sortie-ai/sortie/issues/1620))

### Changed

- File tracker: a comment in an issue file no longer needs an `id`; Sortie gives it a stable one. ([#1579](https://github.com/sortie-ai/sortie/issues/1579))
- When an agent can't continue its earlier session, every agent kind now starts a new session and logs a warning. ([#1584](https://github.com/sortie-ai/sortie/issues/1584))
- With the comment feed on, the `.park.comments` template variable lists only the comments the agent has not seen yet. ([#1586](https://github.com/sortie-ai/sortie/issues/1586))
- OpenCode on `agent-client-protocol`: the credential check keeps its reduced, tool-free context when the workflow supplies its own OpenCode configuration, on SSH workers too. ([#1595](https://github.com/sortie-ai/sortie/issues/1595))
- Dashboard and API: attention and next-step messages now say "bot review comments" everywhere. ([#1630](https://github.com/sortie-ai/sortie/pull/1630))
- Dashboard: costs show two decimals at every amount, including $100 and more. ([#1630](https://github.com/sortie-ai/sortie/pull/1630))
- Dashboard: every page, the issue and session pages included, opens with the same header (a title and a one-line summary) and groups its content into titled panels. ([#1630](https://github.com/sortie-ai/sortie/pull/1630))
- Dashboard: the side rail, status card, and top bar are redesigned, and the project name links to the project's page when the tracker has one. On a phone, the top bar shows only the logo, the status, and the menu. ([#1630](https://github.com/sortie-ai/sortie/pull/1630))
- Dashboard: the Pipeline runs its stations in the order CI, bot review, human review, shows how many issues stand at each station, and shows an issue's progress through its stage chain as text instead of a bar. ([#1630](https://github.com/sortie-ai/sortie/pull/1630))

### Deprecated

- The `copilot-cli` agent kind is deprecated. Copilot CLI now runs through the `agent-client-protocol` kind with `copilot --acp --allow-all`. Workflows naming `copilot-cli` keep working; each run and `sortie validate` warn once, naming `agent-client-protocol`. On that route a named agent goes in `agent-client-protocol.config_options` as `agent: <name>`, and the repository's instruction files always load, so a workflow relying on the `no_custom_instructions` setting should keep `copilot-cli` for now. A later release removes the kind.
  ([#1488](https://github.com/sortie-ai/sortie/issues/1488))
- The `opencode` agent kind is deprecated. OpenCode now runs through the `agent-client-protocol` kind with `opencode acp` and `permissions: approve-all`. Workflows naming `opencode` keep working; each run and `sortie validate` warn once, naming `agent-client-protocol`. Move an `effort` or `variant` setting to `agent-client-protocol.effort`. A later release removes the kind.
  ([#1489](https://github.com/sortie-ai/sortie/issues/1489))

### Removed

- Dashboard: the side rail's screen filter; the command palette finds screens. ([#1630](https://github.com/sortie-ai/sortie/pull/1630))
- Dashboard: Overview's List and Pipeline switch and the Pipeline's link to Overview; press `L` or use the side rail to switch between them. ([#1630](https://github.com/sortie-ai/sortie/pull/1630))

### Fixed

- After a person releases a parked issue, the agent's first prompt no longer repeats its own stop statement, and it includes comments written during the parked run's last turn. ([#1582](https://github.com/sortie-ai/sortie/issues/1582))
- Claude Code and Copilot CLI runs no longer fail on every retry when the agent's earlier session was deleted or expired; the agent starts a new session instead. ([#1584](https://github.com/sortie-ai/sortie/issues/1584))
- With `opencode.dangerously_skip_permissions: false`, the `opencode` agent now refuses every tool call that `opencode.allowed_tools` does not allow, as documented. ([#1593](https://github.com/sortie-ai/sortie/issues/1593))
- OpenCode on `agent-client-protocol` no longer spends an extra, uncounted model request on a session title when its configuration defines a title agent. ([#1595](https://github.com/sortie-ai/sortie/issues/1595))
- On SSH workers, an `agent-client-protocol` workflow whose `agent.command` is a list now launches the same way as one given as a string. ([#1595](https://github.com/sortie-ai/sortie/issues/1595))
- `agent-client-protocol`: a turn still running when Sortie stops the session is reported as failed even when the agent answers it as finished, as Copilot CLI does. ([#1653](https://github.com/sortie-ai/sortie/issues/1653))
- `agent-client-protocol`: a turn cancelled before the model answered is no longer counted as spend of an unknown amount when the agent announces the cancellation in text, as Copilot CLI does. ([#1653](https://github.com/sortie-ai/sortie/issues/1653))
- The JSON API and the dashboard no longer fail with `503 snapshot_unavailable` while a poll tick waits on a slow tracker or source-control host; they answer at once with the state as of the latest change. ([#1655](https://github.com/sortie-ai/sortie/issues/1655))
- A session that keeps emitting agent events while the orchestrator is busy with a long workspace hook is no longer stopped as stalled. ([#1655](https://github.com/sortie-ai/sortie/issues/1655))

## [1.31.0] - 2026-10-31

### Added

- The dashboard Overview page lists the issues Sortie holds back from dispatch and why each one waits. The JSON API serves them as `held`. ([#1387](https://github.com/sortie-ai/sortie/issues/1387))
- A released parked issue continues the agent's earlier session where the agent supports it, and prompt templates can include the stop reason and the person's reply. ([#1394](https://github.com/sortie-ai/sortie/issues/1394))
- Agents on SSH worker hosts can use Sortie's tools and the HTTP tool servers configured under `mcp_config`. ([#1485](https://github.com/sortie-ai/sortie/issues/1485))
- When an agent's provider usage limit runs out, Sortie waits for the limit to reset instead of retrying, and keeps dispatching work to other agents and models meanwhile. ([#1523](https://github.com/sortie-ai/sortie/issues/1523), [#1524](https://github.com/sortie-ai/sortie/issues/1524))
- The dashboard Overview page shows each agent's plan usage limits, how much of each is used, and when each resets. The JSON API serves them as `rate_limits`. ([#1388](https://github.com/sortie-ai/sortie/issues/1388), [#1547](https://github.com/sortie-ai/sortie/issues/1547))
- Sortie counts token usage and cost for every agent kind on local and SSH worker runs, including cancelled, killed, and resumed turns, so `agent.max_tokens` and the cost limits apply to all of them except Kiro CLI runs, whose spend is recorded in credits, which no token or cost limit counts; usage Sortie cannot determine is reported as unknown or a lower bound, never as zero. ([#1483](https://github.com/sortie-ai/sortie/issues/1483), [#1484](https://github.com/sortie-ai/sortie/issues/1484), [#1534](https://github.com/sortie-ai/sortie/issues/1534), [#1535](https://github.com/sortie-ai/sortie/issues/1535), [#1536](https://github.com/sortie-ai/sortie/issues/1536), [#1537](https://github.com/sortie-ai/sortie/issues/1537), [#1538](https://github.com/sortie-ai/sortie/issues/1538), [#1539](https://github.com/sortie-ai/sortie/issues/1539), [#1540](https://github.com/sortie-ai/sortie/issues/1540), [#1541](https://github.com/sortie-ai/sortie/issues/1541), [#1542](https://github.com/sortie-ai/sortie/issues/1542))
- The dashboard, the JSON API, and `sortie stats` show where each run's token figure came from, whether it is complete, which part of its cost is an amount the agent reported, and any amount reported in the agent's own unit, such as credits. Every total that includes a run Sortie could not fully measure is marked as a lower bound. ([#1545](https://github.com/sortie-ai/sortie/issues/1545))

### Changed

- The agent credential check costs less: Sortie skips it when the same agent setup passed it within the last 15 minutes, sends a smaller request, and counts its cost toward the run. ([#1514](https://github.com/sortie-ai/sortie/issues/1514))
- Header and environment values of tool servers configured under `mcp_config` no longer appear on agents' command lines, in their configuration files, or in the process list. ([#1485](https://github.com/sortie-ai/sortie/issues/1485))
- A tool server marked disabled is left out for every agent, and local (stdio) tool servers are not offered to agents on SSH worker hosts. ([#1485](https://github.com/sortie-ai/sortie/issues/1485))
- Sortie's tool server supports MCP 2026-07-28. ([#1485](https://github.com/sortie-ai/sortie/issues/1485))
- When Copilot CLI fails to start, the error includes the runtime's own output and the issue is retried with backoff. ([#1485](https://github.com/sortie-ai/sortie/issues/1485))
- The dashboard labels a run that stopped while its agent waited for an answer as 'Needed input', and a run whose agent asked for a person as 'Action required'.
- An agent that identifies itself as a different runtime than its configured command is measured as the runtime it identifies as, and Sortie logs a warning. ([#1534](https://github.com/sortie-ai/sortie/issues/1534))
- The JSON API reports `usage_attribution` `session_total` for ACP sessions, and a running Copilot CLI session on an SSH worker reports its `usage_arrival` instead of `none`. ([#1534](https://github.com/sortie-ai/sortie/issues/1534), [#1539](https://github.com/sortie-ai/sortie/issues/1539))
- Sortie no longer reuses an SSH connection kept open by `ControlMaster`.
- Sortie no longer turns on Gemini CLI's telemetry. A Gemini CLI run that leaves the model choice to Gemini CLI now reports its token usage as a lower bound, and requests Gemini CLI makes outside the conversation, such as web search, subagents, and history compression, are no longer counted. ([#1541](https://github.com/sortie-ai/sortie/issues/1541))
- A run on a model no price table lists gets its cost from the US dollar amount the agent reported for that model, when it reported one, and the cost limits count it. ([#1544](https://github.com/sortie-ai/sortie/issues/1544))
- The dashboard marks a lower-bound figure with a dotted underline that explains it on hover instead of writing "at least", shows N/A with the reason where a run has no figure, and writes a duration under one second as `< 1s`. ([#1545](https://github.com/sortie-ai/sortie/issues/1545))
- Run entries of the JSON API no longer carry `tokens_measured` or `unaccounted_turns`; `usage_completeness` takes their place and reads `complete`, `lower_bound`, or `unmeasured`. ([#1545](https://github.com/sortie-ai/sortie/issues/1545))

### Removed

- Copilot CLI runs no longer log the `copilot turn completed` record with the turn's premium requests. ([#1544](https://github.com/sortie-ai/sortie/issues/1544))

### Fixed

- The OpenCode credential check no longer calls tools or writes into the issue workspace. ([#1514](https://github.com/sortie-ai/sortie/issues/1514))
- A credential that Claude Code, Codex, or an agent on the ACP agent kind refuses during a turn is reported as `credential_unverified`, as it is at session start. ([#1514](https://github.com/sortie-ai/sortie/issues/1514))
- A Codex turn that fails on a connection error keeps its error message. ([#1514](https://github.com/sortie-ai/sortie/issues/1514))
- Claude Code and Copilot CLI on an SSH worker host no longer exit at startup when the workspace is not on storage shared with the host. ([#1485](https://github.com/sortie-ai/sortie/issues/1485))
- A Codex session no longer fails to start when a tool server under `mcp_config` sets headers. ([#1485](https://github.com/sortie-ai/sortie/issues/1485))
- Copilot CLI and other ACP agents that accept only HTTP tool servers can use Sortie's tools. ([#1485](https://github.com/sortie-ai/sortie/issues/1485))
- An agent on an SSH worker host stops when Sortie cancels its turn or stops its session, instead of running and spending until stopped by hand.
- Codex token counts and cost estimates include prompt-cache writes. ([#1525](https://github.com/sortie-ai/sortie/issues/1525))
- The dashboard Session page says once, in plain words, how a run ended and what happens next, and run failures read as plain sentences everywhere they appear.
- A run stopped on an SSH worker host no longer hangs instead of ending. ([#1486](https://github.com/sortie-ai/sortie/issues/1486))
- On the ACP agent kind, a Copilot CLI usage-limit refusal no longer ends the turn as successful, and a Kiro CLI usage-limit refusal is no longer reported as a rejected credential. ([#1524](https://github.com/sortie-ai/sortie/issues/1524))
- An OpenCode turn that hands work to a subagent includes the subagent's tokens and cost in the run's usage. ([#1540](https://github.com/sortie-ai/sortie/issues/1540))
- An ACP agent without runtime-specific usage support in Sortie that reports its session cost in a unit other than a currency, such as credits, has that amount recorded with the run. ([#1229](https://github.com/sortie-ai/sortie/issues/1229))

## [1.30.0] - 2026-10-23

### Added

- When a pull request has passed its checks and waits only for the approval your branch rules require, the dashboard now says it is waiting on approval, and the issue stays on the Pipeline until someone approves, merges, or closes it. The state API marks it with `awaiting_approval`. ([#1444](https://github.com/sortie-ai/sortie/issues/1444))

- The dashboard now shows the project or repository a Sortie instance tracks under the Sortie name, in the browser tab title, and on the Workflow screen. The state API reports it too, so a page that links several instances can name each one. ([#1442](https://github.com/sortie-ai/sortie/issues/1442))

- `sortie --once` finishes the issues that are ready when it starts and then exits, with status `0` when each issue's last run succeeded or nothing was ready, `1` when startup or the first poll failed, and `2` when an issue's last run did not succeed or a signal stopped the work; an issue in a stage chain moves one stage forward per run, and `--once-result <path>` writes the outcome of each issue's last run to a JSON file. ([#1470](https://github.com/sortie-ai/sortie/issues/1470))

- `after_run` hooks now receive `SORTIE_RUN_OUTCOME` (`succeeded`, `stopped`, `failed`, `cancelled`), so a hook that commits and pushes can skip an attempt that did not succeed. ([#1470](https://github.com/sortie-ai/sortie/issues/1470))

- Agent events now name the skill an agent ran. When a Claude Code, Copilot CLI, or OpenCode agent calls a skill, the event log, the live event stream, and the session view show which one, and a Skills panel in the session view lists every skill call of the run in order and marks each one that failed, while the run is live and after it ends. The state and run history APIs serve the same list. ([#1438](https://github.com/sortie-ai/sortie/issues/1438))

- History now lists each run's skill calls in order with failed calls marked, and Analytics adds a By skill table that counts, for the chosen range, the runs that called each skill, its calls, and its failed calls; `sortie stats --format json` reports the same counts. Runs recorded before this release have no skill calls on record, so Analytics shows its skill counts as "at least" while a range holds such runs. ([#1473](https://github.com/sortie-ai/sortie/issues/1473))

- `agent.max_weekly_cost_usd` (or `SORTIE_AGENT_MAX_WEEKLY_COST_USD`) caps what the whole instance spends in estimated cost in a UTC week, from Monday 00:00 UTC to the next Monday, the way the daily and monthly limits cap a day and a month: once the week's spend reaches it, Sortie starts no new agent session until the week resets or you raise the limit, and sessions already running finish. You can set it alone or with the other limits; while more than one is reached, Sortie starts nothing until every one of them clears. Overview shows the week's spend against the limit and when it resets. ([#1453](https://github.com/sortie-ai/sortie/issues/1453))

- Sortie can now post its notifications to a Telegram chat or channel: add a `telegram` entry to `notifications` with the bot's token in `bot_token` (for example `$SORTIE_TELEGRAM_BOT_TOKEN`) and the chat in `chat_id`, either its numeric id or a public channel's `@username`. Each message carries the same text as a Slack message, and a message longer than Telegram's 4096-character limit is cut to fit. ([#1454](https://github.com/sortie-ai/sortie/issues/1454))

- Sortie can now post its notifications to a Discord channel: add a `discord` entry to `notifications` with the channel's webhook URL in `webhook_url` (for example `$SORTIE_DISCORD_WEBHOOK_URL`). Each message carries the same text as a Slack message, a message longer than Discord's 2000-character limit is cut to fit, and no message pings a user, a role, or `@everyone`. ([#1455](https://github.com/sortie-ai/sortie/issues/1455))

### Changed

- The dashboard shows an issue's status as one word with the same mark on every screen.

- Overview's Agents running tile now says how many agents are idle, or that all of them are running, instead of showing the running count against the agent limit.

- Tool lines in the session view now show what each call ran: an icon for its kind, then the command of a shell call, the tool and path of a file call, the tool and skill of a skill call, or the name of any other tool, with MCP tools named as `server.tool`, such as `github.get_issue`. A long line is cut at the pane's width and shows in full on hover, and a folded group of calls reads as counts such as `3 commands, 2 file reads`. The event log and the live event stream carry the same line with secrets masked, and the `tool` label of the tool call metric names MCP tools the same way. ([#1438](https://github.com/sortie-ai/sortie/issues/1438))

- An OpenCode CLI turn whose output Sortie cannot read now fails with error kind `port_exit` instead of `response_error`, and one whose runtime exits with status 127 after writing output fails with `agent_not_found`, which is not retried, instead of `port_exit`.

- The reason an agent gives when it stops on `blocked`, `needs-human-review`, or `no-change-needed` now appears as plain text after the rest of the message: Sortie's issue comment no longer puts it in a code block, and Slack no longer escapes `&`, `<`, and `>` in it. Secrets Sortie knows are still masked. ([#1454](https://github.com/sortie-ai/sortie/issues/1454))

### Fixed

- When a bot review's triage command answers `handled`, the issue page, the Pipeline, and the status sentence now say the bot review was handled, also after Sortie restarts, instead of showing comments to answer or waiting on the bot review; a bot review's `last_check` in the state API gains `handled`. ([#1439](https://github.com/sortie-ai/sortie/issues/1439))

- The issue page no longer says that a review or bot review has comments to answer after a fix run was given those comments and the pull request still shows them; it reads waiting until new comments arrive. ([#1439](https://github.com/sortie-ai/sortie/issues/1439))

- The issue page and the peek of an ended issue now give its ending the time it happened instead of the current time.

- In a workflow with more than one terminal state, Overview's Ended today counts the issues that reached a terminal state as closed instead of done, so a cancelled issue no longer reads as done, and the end station of an ended issue's lane names the state the issue reached, or Merged, instead of End. ([#1440](https://github.com/sortie-ai/sortie/issues/1440))

- The dashboard's status card and the browser tab title no longer read All clear, and Overview no longer reads Nothing needs attention, while an attention item you acknowledged still stands, such as a parked issue; they say it is waiting on a person until the item clears. ([#1441](https://github.com/sortie-ai/sortie/issues/1441))

- A running issue's state and labels now follow the tracker on the dashboard and in the state API: they refresh right after Sortie moves the issue to in progress and on every poll, instead of showing the labels from dispatch for the whole run. ([#1446](https://github.com/sortie-ai/sortie/issues/1446))

- The run history API now says when an agent ended a run with `blocked`, `needs-human-review`, or `no-change-needed` and serves the reason it wrote, so such a run no longer reads as an ordinary success; runs recorded before this release carry neither. ([#1456](https://github.com/sortie-ai/sortie/issues/1456))

- A run whose agent stopped to ask for help, asked for a human review, or found that no change was needed no longer reads Succeeded on the issue page, the peek, the session view, History, and the command palette. Those places now name that outcome, and the issue page, the session view, and History show what the agent wrote beside it, or on hover in History. ([#1457](https://github.com/sortie-ai/sortie/issues/1457))

- On Gitea, auto-merge now waits for the approvals the target branch requires instead of trying to merge before they arrive. ([#1444](https://github.com/sortie-ai/sortie/issues/1444))

- After an edit of the workflow file changed the tracker kind, Sortie showed the new kind while it kept polling the tracker it started with. It now shows the tracker it polls, and the workflow reference says a change of tracker kind, project, address, API key, query filter, or Jira API version takes effect at the next restart. ([#1442](https://github.com/sortie-ai/sortie/issues/1442))

- A Codex run no longer shows shell commands with secrets unmasked in the event log and debug logs, its tool calls no longer give the tool call metric a new series for every distinct command, and its MCP tool calls show the tool they called. ([#1438](https://github.com/sortie-ai/sortie/issues/1438))

- OpenCode CLI turns now follow the Claude Code and Copilot CLI lifecycle: a turn cancelled before it starts is reported as cancelled, a turn that fails to start keeps the token usage already measured, a stop is no longer overridden by a failure the runtime reported, and every turn, over SSH too, reports its process ID. Copilot CLI now also reports token usage for cancelled and failed turns when the runtime recorded it.

- `sortie stats` and the Analytics screen now name every part of the report an older database leaves out, not only the first one. ([#1473](https://github.com/sortie-ai/sortie/issues/1473))

## [1.29.0] - 2026-10-20

### Added

- Sortie now prices runs from a price table built into the binary when `token_rates` is absent, accepts `token_rates` entries for single models that override some or all of a model's rates, and can price from a table of your own with `price_table.replace_file` or drop the built-in table with `price_table.embedded: false`; entries for an agent kind price as before, and `config.token_rates` in `GET /api/v1/state` gains `per_kind` to tell the two kinds of entry apart. ([#1413](https://github.com/sortie-ai/sortie/issues/1413))

- `sortie validate` now warns when a `token_rates` entry for an agent kind turns off per-model pricing (`token_rates.per_kind`) or an entry for a model no price table lists leaves a rate unset (`token_rates.model_incomplete`), and fails with an error when `price_table.replace_file` cannot be loaded (`price_table.replace_file`) or is set together with `price_table.replace_url` (`price_table.replace_conflict`). ([#1413](https://github.com/sortie-ai/sortie/issues/1413))

- Sortie now keeps model prices current by downloading an updated price list at startup and once a day, so runs on models released after your Sortie version are priced; `price_table.fetch: false` or `SORTIE_PRICE_TABLE_FETCH=false` turns this off. `price_table.replace_url` now prices runs from a price list you host. ([#1414](https://github.com/sortie-ai/sortie/issues/1414))

- `agent.max_cost_usd` (or `SORTIE_AGENT_MAX_COST_USD`) caps an issue's estimated cost in US dollars: once its runs reach the limit, Sortie stops dispatching the issue, posts the budget-hold comment, and stops a run in progress as soon as the run's reported usage carries the issue there. The figure is the estimated cost the dashboard shows, priced per model; a run Sortie cannot fully price counts only what it priced, and Sortie logs that the figure is incomplete. A run can pass the limit by what the agent spends before its next usage report, so leave headroom. The issue page shows a cost meter against the limit, the peek shows the cost against the limit, `GET /api/v1/state` serves `budget_usd` and, on held issues, `used_usd`, and the agent's `cost_budget` tool reports `used_usd`, `budget_usd`, `remaining_usd`, and `used_usd_complete`. ([#1392](https://github.com/sortie-ai/sortie/issues/1392))

- `sortie validate` and the service now warn when `agent.max_cost_usd` is set and an agent kind the workflow dispatches reports no token usage (`agent.max_cost_usd.no_usage_reporting`), or when no price source is configured (`agent.max_cost_usd.no_rate_source`); the limit cannot hold an issue under either configuration, and Sortie keeps dispatching. ([#1392](https://github.com/sortie-ai/sortie/issues/1392))

- `agent.max_daily_cost_usd` and `agent.max_monthly_cost_usd` (or `SORTIE_AGENT_MAX_DAILY_COST_USD` and `SORTIE_AGENT_MAX_MONTHLY_COST_USD`) cap what the whole instance spends in estimated cost in a UTC calendar day and a UTC calendar month. Once the runs that ended in the window and the sessions still running reach a limit, Sortie starts no new agent session, retries and pull request follow-ups included, until the window resets or you raise the limit. Sessions already running finish, so the total can pass the limit by what they spend. A run Sortie cannot fully price counts only what it priced, and Sortie logs that the total is incomplete. Overview shows each window's spend against its limit and when it resets, the attention list shows the hold, and `GET /api/v1/state` serves both windows under `spend_ceiling`. The windows start at midnight UTC, while the dashboard's "today" starts at midnight in your browser's time zone. ([#1393](https://github.com/sortie-ai/sortie/issues/1393))

- `sortie validate` and the service now warn when `agent.max_daily_cost_usd` or `agent.max_monthly_cost_usd` is set and an agent kind the workflow dispatches reports no token usage, or when no price source is configured; Sortie keeps dispatching. ([#1393](https://github.com/sortie-ai/sortie/issues/1393))

- The session view of a finished run now lists the run's cost per model, naming the token classes that had no rate for a model Sortie could not fully price, and run rows of the JSON API carry the same per-model spend as `model_usage`. `GET /api/v1/stats` and `sortie stats --format json` also count the runs recorded with a lower-bound cost as `cost_partial_runs`, in the summary and in every breakdown entry. ([#1421](https://github.com/sortie-ai/sortie/issues/1421))

- Analytics now charts the estimated spend per UTC day for the 7, 30, and 90 day ranges and per UTC month for all time, so you can see which day a cost jumped and compare it with the days and months `agent.max_daily_cost_usd` and `agent.max_monthly_cost_usd` count. A day or month that leaves out runs Sortie could not price or measure is drawn with a diagonal hatch. The summary and every breakdown with a cost column also show the cost per succeeded run. `sortie stats --format json` and `GET /api/v1/stats` serve the same spend as `spend`. ([#1422](https://github.com/sortie-ai/sortie/issues/1422))

- The dashboard's new Prices screen shows, for every model your runs used and every model your workflow configures, the rates in force for it, whether each rate comes from a `token_rates` entry, your own price table, the downloaded table, or the table built into Sortie. It also shows each price source: your `token_rates` entries, your own table, whether the download is on and when it last succeeded or why it is failing, the built-in table's upstream revision and its date, and how many days old the prices in force are. `GET /api/v1/prices` serves the same data. ([#1419](https://github.com/sortie-ai/sortie/issues/1419))

### Changed

- `sortie_tokens_total`, `sortie_agent_runtime_seconds_total`, and `sortie_worker_exits_total` now carry a `model` label, so a dashboard can show token use, agent runtime, and run outcomes per model: the model the agent reported, else the configured `model`, else `<none>`. A query that sums one of these metrics returns what it did before, but a panel or alert on raw series now gets one series per model, and the example Grafana dashboard's Agent Runtime panel plots one line per model. After each restart these metrics report `0` for every configured model and every model an earlier run reported; a query filtered to any other model returns no data until a run reports that model, so an alert on it needs `or vector(0)`. On a default Prometheus, `rate()` and `increase()` miss the first sample of a model sortie has never run before; Prometheus's experimental `created-timestamp-zero-ingestion` feature flag counts it. ([#1343](https://github.com/sortie-ai/sortie/issues/1343))

- A pull request reaction whose branch is missing from the workflow prompt now gets Sortie's built-in instructions on every turn of the run, a branch you write still takes precedence, and a continuation switch outside the branch now gets Sortie's continuation text. The example workflows now keep each reaction's instructions apart from the work prompt. ([#1357](https://github.com/sortie-ai/sortie/issues/1357))

- `agent.max_tokens` no longer counts prompt cache reads, on every agent kind, so the limit follows the work an issue did rather than how long its agent's conversation has grown. With the same setting, issues are held and runs stopped much later than before (on one reported history, at about 37 times the spend), and an issue already held at the limit runs again once its count without cache reads is below it. `agent.token_warning_percent`, the dashboard's budget meter and messages, the JSON API, and the agent's `cost_budget` tool use the same count, and the dashboard labels it tokens again instead of tokens and cache reads. ([#1381](https://github.com/sortie-ai/sortie/issues/1381))

- Each run's estimated cost is now recorded when the run finishes, with the source and version of the rates that priced it, and is never priced again: editing `token_rates` or restarting no longer changes the cost of past runs on the dashboard, in the JSON API, in `sortie stats`, or in `GET /api/v1/stats`, and the command and the route report the same cost for the same range. Runs recorded before you upgrade are priced once, at the first start after the upgrade, under the rates in force then. `sortie stats` and `GET /api/v1/stats` now count as unpriced every run that used tokens without a price, and only those, even when the workflow sets no `token_rates`, and show no cost rather than `$0.00` for a range in which no run that used tokens was priced. They no longer list `token_rates` warnings, which `sortie validate` and the service log still report. ([#1410](https://github.com/sortie-ai/sortie/issues/1410))

- `token_rates` now reloads with the rest of WORKFLOW.md: an edit applies to the runs that finish after it and to the estimates of running sessions without a restart, and `config.token_rates` in `GET /api/v1/state` serves the rates in force. An edit that gives an entry an invalid rate keeps that entry's previous rates. ([#1410](https://github.com/sortie-ai/sortie/issues/1410))

- The dashboard now marks a cost that is only a lower bound with the words "at least" before the amount (Analytics underlines the amount with dots and says so on hover), writes a cost above zero and under one cent as "under $0.01" instead of "$0.00", and shows the exact amount of a cost on hover on every screen but Analytics. `GET /api/v1/stats` and `sortie stats --format json` no longer round `cost_usd` to cents. ([#1421](https://github.com/sortie-ai/sortie/issues/1421))

- The breakdown by model in `sortie stats`, `GET /api/v1/stats`, and Analytics now counts a run under every model it spent tokens on, with that model's tokens and cost, so a run that used two models appears in both rows and the rows' run counts can add up to more than the runs. `cost_per_succeeded_run_usd` is no longer rounded to cents. ([#1422](https://github.com/sortie-ai/sortie/issues/1422))

### Removed

- Running entries in the JSON API no longer carry `issue_uncached_tokens`; `used_tokens` now reports the same figure. ([#1381](https://github.com/sortie-ai/sortie/issues/1381))

### Fixed

- `claude-code` runs of more than one turn, and runs that continue an earlier session, no longer record a multiple of their token use, which overstated cost and reached `agent.max_tokens` early. Each turn now counts once and a continuing run counts only its own turns; runs already recorded keep their figures. ([#1399](https://github.com/sortie-ai/sortie/issues/1399))

- A `claude-code` run that continues a session whose previous run ended mid-turn, or was recorded before this release, now marks its first turn's spend as partial. ([#1399](https://github.com/sortie-ai/sortie/issues/1399))

- A continuing `copilot-cli` run is no longer charged the previous run's last turn when its own first turn ends without the CLI saving usage. ([#1399](https://github.com/sortie-ai/sortie/issues/1399))

- A turn that ends before the agent reports its final token use (a stop, a crash, a dropped connection, or a pause for a person's answer), or whose report Sortie could not read with no later turn's report covering it, now marks the run's tokens and cost as partial, and a `codex` run that continues a session recorded before this release marks its first turn partial, as `claude-code` does. ([#1363](https://github.com/sortie-ai/sortie/issues/1363))

- When a person or the forge merges a pull request just before the auto-merge reaction's own merge call, Sortie now sends the `auto_merge.merged` notification, merge comment included, and deletes the head branch when `delete_branch` is `true`, as it does after a merge it made itself. ([#1328](https://github.com/sortie-ai/sortie/issues/1328))

- On Gitea, the `auto_merge.merged` notification, merge comment included, no longer ends with an empty `Merge commit: .` line. ([#1328](https://github.com/sortie-ai/sortie/issues/1328))

- Sortie no longer warns that a workflow is missing a `label_review` or `label_fix` branch, a warning that was wrong for prompts that test those keys with `{{ if .label_review }}` or `{{ if .label_fix }}`. ([#1357](https://github.com/sortie-ai/sortie/issues/1357))

- The dashboard's budget panel no longer says tokens were not reported for an issue that `agent.max_sessions` holds while `agent.max_tokens` is `0`. ([#1381](https://github.com/sortie-ai/sortie/issues/1381))

- `sortie validate` reports `agent.kind.no_cost_estimate` only for a `token_rates` entry that sets both `input_per_mtok` and `output_per_mtok`, and no longer for an entry missing either rate, which prices nothing. ([#1408](https://github.com/sortie-ai/sortie/issues/1408))

- Removing the parking label from a parked issue now releases it on the next poll even when `tracker.query_filter` excludes issues that carry the label; before, only moving the issue to another state did. An issue whose label was removed before you upgrade stays parked until you move it to another state, or add the label back, wait for the next poll, and remove it again. ([#1406](https://github.com/sortie-ai/sortie/issues/1406))

- `sortie_tokens_total` now counts a run's tokens under each model the run used instead of counting all of them under one model. ([#1409](https://github.com/sortie-ai/sortie/issues/1409))

- On a local launch with Claude Code 2.1.304 or later, a `claude-code` agent again sees Sortie's own tools from the start of every turn instead of having to look them up before it can call them.

- The budget panel of an issue no longer shows a cost share as "not measured" when one of its runs was measured but could not be priced: the share now reads "unpriced", or "at least" the priced amount when other runs in it were priced.

- When a `price_table.replace_file` table fails to load, the error names the file as the setting gives it, not the full path Sortie built from it, so the Health screen no longer shows the directory on the host it was read from. ([#1419](https://github.com/sortie-ai/sortie/issues/1419))
- With a GitHub or Gitea tracker, Sortie reads issue states up to 8 at a time instead of one by one, so a start after many recent runs no longer keeps the dashboard unreachable for tens of seconds. ([#1419](https://github.com/sortie-ai/sortie/issues/1419))

## [1.28.1] - 2026-10-18

### Security

- A page served from another origin can no longer start a retry, run a reaction check, acknowledge an attention item, or force a refresh through Sortie's HTTP server. A reverse proxy in front of Sortie must pass on the browser's Host header unchanged, including its port. ([GHSA-hrwv-5v9g-qv57](https://github.com/sortie-ai/sortie/security/advisories/GHSA-hrwv-5v9g-qv57))

## [1.28.0] - 2026-10-11

### Added

- The JSON API (`/api/v1/state` and `/api/v1/{identifier}`) now describes every active issue in full: its title and tracker link, type, labels, and state, its dispatch rule, stage, agent, and model, its spend against its budgets, why it waits, the pull request reactions it waits on and what each did, when its agent last sent an event, a plain English sentence on what it is doing, and what Sortie will do next. `/api/v1/state` also lists every active issue once in the order Sortie picked it up, and `/api/v1/{identifier}` now answers for parked, waiting, and finished issues. ([#1286](https://github.com/sortie-ai/sortie/issues/1286), [#1071](https://github.com/sortie-ai/sortie/issues/1071), [#1287](https://github.com/sortie-ai/sortie/issues/1287), [#1288](https://github.com/sortie-ai/sortie/issues/1288), [#1311](https://github.com/sortie-ai/sortie/issues/1311), [#1310](https://github.com/sortie-ai/sortie/issues/1310), [#1321](https://github.com/sortie-ai/sortie/issues/1321), [#1312](https://github.com/sortie-ai/sortie/issues/1312), [#1348](https://github.com/sortie-ai/sortie/issues/1348), [#1375](https://github.com/sortie-ai/sortie/issues/1375))

- The JSON API (`/api/v1/state`) now reports Sortie's own health, including a WORKFLOW.md edit that failed to load and a failing tracker poll, and the workflow configuration in effect. ([#1289](https://github.com/sortie-ai/sortie/issues/1289), [#1290](https://github.com/sortie-ai/sortie/issues/1290), [#1300](https://github.com/sortie-ai/sortie/issues/1300))

- The JSON API (`/api/v1/state`) now lists what needs a person, such as parked issues, budget holds, and escalated pull request reactions, each with why and what clears it. ([#1302](https://github.com/sortie-ai/sortie/issues/1302))

- The JSON API now serves run history at `/api/v1/runs` and grouped by issue at `/api/v1/runs/issues`, with how each issue ended. ([#1291](https://github.com/sortie-ai/sortie/issues/1291), [#1313](https://github.com/sortie-ai/sortie/issues/1313), [#1299](https://github.com/sortie-ai/sortie/issues/1299))

- The JSON API now serves the `sortie stats` report at `/api/v1/stats`. ([#1293](https://github.com/sortie-ai/sortie/issues/1293))

- Sortie now keeps each agent run's events for at least 365 days and serves them at `/api/v1/runs/{dispatch_id}/events`. ([#1307](https://github.com/sortie-ai/sortie/issues/1307))

- `/api/v1/events` streams change notices and a running agent's events as server-sent events, so a client refreshes only when something changed. ([#1294](https://github.com/sortie-ai/sortie/issues/1294), [#1308](https://github.com/sortie-ai/sortie/issues/1308))

- The JSON API can now run a scheduled retry right away, check a pull request reaction right away, and acknowledge an item that needs a person. Sortie's HTTP server has no authentication, so a deployment others can reach must sit behind an authenticating reverse proxy or a VPN. ([#1304](https://github.com/sortie-ai/sortie/issues/1304), [#1305](https://github.com/sortie-ai/sortie/issues/1305), [#1303](https://github.com/sortie-ai/sortie/issues/1303))

- `sortie stats` now breaks runs down by what started them, such as a poll dispatch, a retry, or a pull request reaction. ([#1336](https://github.com/sortie-ai/sortie/issues/1336))

- `sortie stats --format json` now counts failed, stopped, and cancelled runs beside successful ones. ([#1296](https://github.com/sortie-ai/sortie/issues/1296))

- `sortie stats` now shows a funnel for each stage chain: how many passes reached each stage, advanced, or stopped there. ([#1360](https://github.com/sortie-ai/sortie/issues/1360))

### Changed

- The built-in dashboard is now a live application at `/ui/`, and `/` redirects there. It shows what needs a person, every active issue, each issue's path through its pull request reactions, an issue page, a live view of each agent session, run history, analytics, Sortie's health, and the workflow in effect, and can retry an issue, check a pull request, or acknowledge an alert. ([#1296](https://github.com/sortie-ai/sortie/issues/1296), [#1297](https://github.com/sortie-ai/sortie/issues/1297), [#1298](https://github.com/sortie-ai/sortie/issues/1298), [#1299](https://github.com/sortie-ai/sortie/issues/1299), [#1300](https://github.com/sortie-ai/sortie/issues/1300), [#1309](https://github.com/sortie-ai/sortie/issues/1309), [#1375](https://github.com/sortie-ai/sortie/issues/1375))

- Token figures on the dashboard and in the JSON API now leave out prompt cache reads, which are shown on their own; `agent.max_tokens` still counts them. ([#1361](https://github.com/sortie-ai/sortie/issues/1361))

- The JSON API now reports a budget-held issue's unset limits and unmeasured token count as `null` instead of `0`, and the budget-hold comment and its notifications say "not measured" instead of `0`. ([#1315](https://github.com/sortie-ai/sortie/issues/1315))

- Run and retry errors in the JSON API now read as plain sentences, for example "Sortie stopped the session before the agent finished turn 1.", instead of internal error text.

- `sortie stats` now groups runs by the model the agent reported, falling back to the configured model only when the agent reported none.

- `sortie stats` now stops with the diagnostics `sortie validate` prints when the workflow's dispatch rules do not load. ([#1360](https://github.com/sortie-ai/sortie/issues/1360))

- The `tick completed` poll summary now logs at INFO only when it changes, so an idle Sortie no longer repeats it every poll; `--log-level debug` still shows every poll. ([#1350](https://github.com/sortie-ai/sortie/issues/1350))

- Agent tool calls now log at debug level instead of info, and a failed call keeps only the first line of its error.

### Fixed

- Jira issue links no longer include a user name and password written into `tracker.endpoint`. ([#1286](https://github.com/sortie-ai/sortie/issues/1286))

- A token ceiling turned on while a session is running now stops that session once the issue's total spend reaches `agent.max_tokens`, instead of letting the session spend up to the ceiling on its own. ([#1071](https://github.com/sortie-ai/sortie/issues/1071))

- `sortie stats` no longer counts CI failures as runs without a price. ([#1071](https://github.com/sortie-ai/sortie/issues/1071))

- A retry that came due but could not start now says why, instead of repeating an earlier run's error. ([#1287](https://github.com/sortie-ai/sortie/issues/1287))

- The CI escalation message no longer reports one more CI fix than Sortie ran. ([#1288](https://github.com/sortie-ai/sortie/issues/1288))

- Rechecking an escalated CI failure no longer uses up the issue's `agent.max_sessions` budget. ([#1288](https://github.com/sortie-ai/sortie/issues/1288))

- Sortie no longer escalates review comments when `reactions.review_comments` is not configured. ([#1288](https://github.com/sortie-ai/sortie/issues/1288))

- A CI or review comment escalation that fires while a fix is running no longer stops Sortie from watching that pull request. ([#1288](https://github.com/sortie-ai/sortie/issues/1288))

- `cost_budget` no longer calls the token count complete while the running session has unreported spend. ([#1315](https://github.com/sortie-ai/sortie/issues/1315))

- Auto-merge now stops watching a pull request that was merged without it, and the issue's next handoff gets a watch for its new pull request. ([#1313](https://github.com/sortie-ai/sortie/issues/1313))

- A fix or review label added to a pull request during another Sortie run for its issue now starts its command once that run ends, instead of being ignored. ([#1312](https://github.com/sortie-ai/sortie/issues/1312))

- An escalated pull request reaction now stays escalated across a restart and beyond `watch_window_ms` until its cause is resolved or a person moves the issue on, so Sortie no longer runs a second round of fixes after a restart. ([#1302](https://github.com/sortie-ai/sortie/issues/1302))

- A passing re-run of a pull request's checks now ends its CI escalation. ([#1302](https://github.com/sortie-ai/sortie/issues/1302))

- The last message shown for a running `agent-client-protocol` agent is now its whole latest message instead of its last streamed fragment. ([#1353](https://github.com/sortie-ai/sortie/issues/1353))

- The user name in a tracker or tool server URL is now masked in logs and in the JSON API. ([#1300](https://github.com/sortie-ai/sortie/issues/1300))

- Sortie again watches a pull request's CI and bot reviews after a fix command session pushes to it. ([#1368](https://github.com/sortie-ai/sortie/issues/1368))

- A Claude Code run that ends on a message Claude Code writes itself, such as an API error notice, now records the model that did the work instead of `<synthetic>`.

- A running agent's latest message no longer shows agent protocol markers such as `rate_limit_event` or `[tool: Bash]`.

### Migrations

- The upgrade migrates the state database on first start, which takes longer on a long run history. Runs, retries, and parked issues recorded before the upgrade show no title, link, trigger, session, SSH worker, pick-up time, or agent events, an issue that ended before it shows no outcome, and a pull request escalation standing at the upgrade is not restored. ([#1286](https://github.com/sortie-ai/sortie/issues/1286), [#1287](https://github.com/sortie-ai/sortie/issues/1287), [#1291](https://github.com/sortie-ai/sortie/issues/1291), [#1311](https://github.com/sortie-ai/sortie/issues/1311), [#1313](https://github.com/sortie-ai/sortie/issues/1313), [#1299](https://github.com/sortie-ai/sortie/issues/1299), [#1302](https://github.com/sortie-ai/sortie/issues/1302), [#1307](https://github.com/sortie-ai/sortie/issues/1307))

## [1.27.0] - 2026-10-11

### Added

- A dispatch rule can now carry a `stage` label in place of a `match` block: an issue that carries the label runs on that rule wherever it sits in the list, so one label puts an issue on a stage, and an issue with several stage labels runs on the first such rule and logs a warning. `sortie validate` rejects a stage label that two rules share, that names a tracker state, or that is a label Sortie adds itself, such as `needs-human`. ([#1256](https://github.com/sortie-ai/sortie/issues/1256))

- A dispatch rule can now name the rule that follows it with `next`: after a successful run Sortie moves the issue to that rule's stage label instead of writing `tracker.handoff_state`, so a chain such as specify then implement runs without a person moving the issue between stages, and the last stage still ends on the handoff state. Prompt templates see the current and the previous stage in `stage`, and `dispatch.max_consecutive_hops` limits how many times in a row Sortie moves one issue. ([#1257](https://github.com/sortie-ai/sortie/issues/1257))

- `sortie validate` now rejects a stage chain Sortie cannot run, such as a `next` that names a missing rule, a loop of `next` links, or `next` without `tracker.handoff_state`, and warns when `agent.max_sessions` would stop an issue before its chain ends. ([#1257](https://github.com/sortie-ai/sortie/issues/1257))

- `sortie stats` now groups runs by stage chain, and the dashboard's run history shows the rule, chain, and stage of each run on either side of a stage move, so the path an issue took through its stages, and where it stopped, stays visible. ([#1258](https://github.com/sortie-ai/sortie/issues/1258))

- Notification destinations can now subscribe to `stage.advanced`, sent when Sortie moves an issue to its next stage, and `stage.not_advanced`, sent with the reason when a due move is not made. ([#1258](https://github.com/sortie-ai/sortie/issues/1258))

- A workflow can now share prompt text between its templates: files listed under `dispatch.partials` hold named blocks that the Markdown body, the default template, and every rule template call with `{{ template "name" . }}`, so a shared instruction is edited in one place. ([#1219](https://github.com/sortie-ai/sortie/issues/1219))

- `sortie validate` now checks the templates of dispatch rules and the shared blocks they call, names the file and line of each template warning, and warns about a shared block that no template calls. ([#1219](https://github.com/sortie-ai/sortie/issues/1219))

- The Windows `sortie.exe` now shows its product name and version under Properties -> Details.

- GitHub, Gitea, and GitLab trackers now log how many open issues Sortie skipped for carrying no state label, `sortie --dry-run` included. ([#1278](https://github.com/sortie-ai/sortie/issues/1278))

- GitHub, Gitea, and GitLab trackers now warn about each label in `tracker.active_states` that the tracker does not have, so a mistyped label shows up at the first poll. ([#1278](https://github.com/sortie-ai/sortie/issues/1278))

- `sortie validate` now warns when `tracker.active_states` is empty, because no issue is dispatched. ([#1278](https://github.com/sortie-ai/sortie/issues/1278))

### Changed

- A template that calls a block nothing defines now stops the workflow from loading, instead of failing the run that reaches the call, so correct such a call before upgrading. ([#1219](https://github.com/sortie-ai/sortie/issues/1219))

- An `opencode` turn on an SSH worker now applies `opencode.allowed_tools`, `opencode.denied_tools`, and `opencode.disable_autocompact` and keeps session sharing off, as a local turn does; these settings were silently ignored on SSH workers until now. A workflow that needs OpenCode's automatic compaction on SSH workers sets `opencode.disable_autocompact: false`. ([#1210](https://github.com/sortie-ai/sortie/issues/1210))

- On GitHub, Gitea, and GitLab, an open issue is now worked on only when it carries a label from `tracker.active_states`; an open issue with none is left alone instead of being dispatched as the first active state, and work already under way on one stops with its workspace kept, so label the open issues Sortie should work on before upgrading. ([#1278](https://github.com/sortie-ai/sortie/issues/1278))

- No tracker supplies built-in state lists any more, and an empty `tracker.active_states` dispatches nothing on every tracker, the `file` tracker included, so before upgrading list in the workflow any state you relied on the defaults for: `backlog`, `in-progress`, `review`, `done`, and `wontfix` on GitHub, Gitea, and GitLab, `Backlog`, `Selected for Development`, and `In Progress` on Jira, and `Backlog`, `Todo`, `In Progress`, `Done`, `Canceled`, and `Duplicate` on Linear. ([#1278](https://github.com/sortie-ai/sortie/issues/1278))

- A running issue whose state label is removed now stops at the second consecutive poll that sees no state label, and its workspace stays; a queued retry and a stage move wait for a second such poll in the same way. ([#1278](https://github.com/sortie-ai/sortie/issues/1278))

- GitHub, Gitea, and GitLab now require `tracker.terminal_states` to name at least one state, because a closed issue reads as its first entry: startup and `sortie validate` refuse an empty list and a reload that empties it keeps the previous configuration, so list the terminal labels, such as `done`, before upgrading. ([#1278](https://github.com/sortie-ai/sortie/issues/1278))

- An empty entry in `tracker.active_states` or `tracker.terminal_states` now fails startup and `sortie validate` on every tracker, and a reload that adds one keeps the previous configuration. ([#1278](https://github.com/sortie-ai/sortie/issues/1278))

### Removed

- A workflow that names the `kiro` agent kind is no longer converted to `agent-client-protocol`: it fails to start and fails `sortie validate`, like any unknown agent kind, so name `agent-client-protocol` for Kiro CLI instead. ([#1170](https://github.com/sortie-ai/sortie/issues/1170))

- The `opencode` agent kind runs OpenCode 2.x only: a session on 1.x fails at start, naming the installed version and asking for OpenCode 2.x (`@opencode/cli`). A session with `opencode.pure: true` fails at start with an error naming the setting, and `opencode.effort` or `opencode.variant` needs `opencode.model`. ([#1179](https://github.com/sortie-ai/sortie/issues/1179))

### Fixed

- Stopping or finishing an agent session, a hook, or a command Sortie runs can no longer terminate unrelated processes that received the same process ID after the command exited, and on Windows the finished command's own leftover processes no longer survive in that case. ([#1095](https://github.com/sortie-ai/sortie/issues/1095))

- Review comment and bot review reactions no longer escalate right after the last allowed continuation turn when that turn resolved the comments; they escalate only when a new comment arrives that no turn was given, and for bot reviews only a comment on the code counts, so findings a bot posts only in its review summary after the last turn stay on the pull request. ([#1238](https://github.com/sortie-ai/sortie/issues/1238))

- Hooks, the reaction triage command, self-review verification commands, and agent runtimes that exit on their own, including by a crash or by a signal they send themselves, are now reported by their own exit status instead of as cancelled or timed out; on Windows, a hook or agent turn whose process cannot be resumed is now reported as a failed start. ([#1097](https://github.com/sortie-ai/sortie/issues/1097))

- Review comment and bot review reactions no longer start a turn that only repeats comments an earlier run was given, such as after a fix outdates some of them, also across restarts; a comment left unaddressed comes back with the next new comment. A new run of an issue that already has a pull request, such as after a reopen, now receives the review comments no run was given through the same template variables continuation turns use, so no later turn repeats them. ([#1249](https://github.com/sortie-ai/sortie/issues/1249))

- Dispatch rules and prompt templates now see every label of a Linear issue, not only the first 25. ([#1255](https://github.com/sortie-ai/sortie/issues/1255))

- The `file` tracker now keeps every label Sortie adds to an issue instead of only the most recent one. ([#1255](https://github.com/sortie-ai/sortie/issues/1255))

- A label Sortie applies is now checked on the issue afterwards, so a label the tracker accepts without adding, such as on GitLab with a token that cannot edit labels, is logged as a failed write instead of passing as applied. On Gitea a state change also removes a previous state label that is an organization label, and on Linear a label from a single-select label group replaces the group's other label on the issue. ([#1255](https://github.com/sortie-ai/sortie/issues/1255))

- An `opencode` turn on an SSH worker no longer spends tokens on a session title, so the token usage reported for it covers every model request it makes. ([#1210](https://github.com/sortie-ai/sortie/issues/1210))

- On Windows, a command or agent runtime that is cancelled or times out while Sortie is still starting it is now stopped before it runs, instead of running for up to the stop grace period. ([#1100](https://github.com/sortie-ai/sortie/issues/1100))

- A `codex`, `opencode`, `copilot-cli`, or `agent-client-protocol` session that is cancelled before its agent runtime starts running is now reported as cancelled, instead of as a failed start or, for `copilot-cli`, as a runtime that does not work, and a self-review verification command that times out before its process starts as timed out, instead of as a failed start. ([#1100](https://github.com/sortie-ai/sortie/issues/1100))

- On Windows, when Sortie could not place a command in a Job Object and cannot check one of the command's processes afterwards, it now logs `subprocess tree did not settle`, and that warning no longer lists processes that belong to other programs. A process in the Job Object of a command or agent session that Sortie cannot check no longer counts as gone: Sortie keeps terminating the job for up to 2 seconds, then logs `subprocess group termination failed after the launch returned`. ([#1098](https://github.com/sortie-ai/sortie/issues/1098))

- A `codex` agent can now call Sortie's tools, which the agent runtime refused on every call before, and a tool from a server in its `mcp_config` is no longer refused for want of an approval nobody can give. ([#1262](https://github.com/sortie-ai/sortie/issues/1262))

- A `codex` tool call that fails or is refused is now reported as a tool error instead of as a successful call. ([#1262](https://github.com/sortie-ai/sortie/issues/1262))

- An `opencode` run no longer fails when the model takes more than five seconds to start answering: the wait for a turn's first output and for the start-up credential check is now at least 60 seconds, whatever `agent.read_timeout_ms` is set to. ([#1239](https://github.com/sortie-ai/sortie/issues/1239))

- The `sortie validate` warning for `opencode.dangerously_skip_permissions: false` now says only that the runtime refuses every permissioned tool call, no longer that an `opencode` turn ends at the first refusal, which it does not. ([#1215](https://github.com/sortie-ai/sortie/issues/1215))

- On GitHub, Gitea, and GitLab, closing an issue now stops any run on it and cleans up its workspace whatever labels it carries. ([#1278](https://github.com/sortie-ai/sortie/issues/1278))

- On GitHub, Gitea, and GitLab, a terminal or handoff label now outranks an active one, so adding `done` to an issue that still carries `backlog` keeps it from dispatch. ([#1278](https://github.com/sortie-ai/sortie/issues/1278))

- A state change on GitHub, Gitea, and GitLab now leaves the issue with the labels of exactly one state, adding the new label before removing the old ones, so a poll in between never sees an issue with no state; a label change that GitLab accepts without applying is reported as a failed transition, and a handoff on an issue that is already closed is refused. ([#1278](https://github.com/sortie-ai/sortie/issues/1278))

- A reload of the state lists in `WORKFLOW.md` now applies to the next tracker request on every tracker, instead of the lists the tracker started with. ([#1278](https://github.com/sortie-ai/sortie/issues/1278))

- An issue that carries labels of more than one state now logs one warning for each distinct set of labels instead of one for every poll. ([#1278](https://github.com/sortie-ai/sortie/issues/1278))

- With `opencode.dangerously_skip_permissions: false`, the `opencode` agent no longer reads or writes files outside the session workspace; it is refused and reported like any other refused tool call. To allow it, add `external_directory` to `opencode.allowed_tools`. An `external_directory` rule in your own OpenCode configuration no longer applies in this mode. ([#1281](https://github.com/sortie-ai/sortie/issues/1281))

### Migrations

- Add the `reaction_handoffs` table, recording the review comments each issue's runs were given. An upgrade starts with it empty, so a comment given before the upgrade can be given once more.

- Add the `stage_hops` table, keeping each issue's count of consecutive automatic stage moves, and add `stage_previous` and `stage_previous_outcome` to `run_history` and `retry_entries`. An upgrade starts with no moves counted, and a run or retry recorded before the upgrade reads back with no previous stage. ([#1257](https://github.com/sortie-ai/sortie/issues/1257))

- Add `chain_id`, `stage_target`, and `stage_result` to `run_history`, and `chain_id` to `retry_entries` and `stage_hops`. A run recorded before the upgrade reads back with no chain and is left out of the grouping by stage chain. ([#1258](https://github.com/sortie-ai/sortie/issues/1258))

## [1.26.0] - 2026-10-01

### Added

- The command that starts your agent (`agent.command`) can now also be written as a list with one part per line, so a program path or an agent name that contains a space reaches the agent intact. ([#1168](https://github.com/sortie-ai/sortie/issues/1168))

- The `copilot-cli` and `opencode` agent kinds now take an `effort` setting that sets the agent's reasoning level on every turn, as `claude-code` and `codex` already do, and an unset `effort` leaves the agent's default level. ([#1182](https://github.com/sortie-ai/sortie/issues/1182))

- `sortie validate` and the run log now warn when `effort` is set for an agent kind that passes no reasoning level on, such as `agent-client-protocol`, whose users write the agent's own reasoning option in `agent.command`. ([#1182](https://github.com/sortie-ai/sortie/issues/1182))

- A dispatch rule can now carry a settings block for the agent kind it runs, such as a `model` and `effort` for routine issues and another pair for hard ones, laid over that kind's top-level settings. Run history records the configured and the reported model of every run, the dashboard shows them for a running session, and `sortie stats` breaks runs down by configured model. ([#1191](https://github.com/sortie-ai/sortie/issues/1191))

- `sortie validate` now checks a dispatch rule's settings as it checks the agent kind's own block, and warns when a rule changes the model but keeps an `effort` level inherited from the top-level settings. ([#1191](https://github.com/sortie-ai/sortie/issues/1191))

- A dispatch rule can now route an issue by a phrase in its title, such as `[docs]` or `WIP:`, with `match.title`. ([#1195](https://github.com/sortie-ai/sortie/issues/1195))

- Slack and webhook entries in `notifications` can now receive Sortie's own events, such as a failed session or a reaction escalation, each entry naming the events it wants in `events`, and a new `tracker_comment` entry chooses which events Sortie comments on in the issue, with `escalation: none` turning off a reaction's label. ([#1201](https://github.com/sortie-ai/sortie/issues/1201))

- When an agent stops on `blocked`, `needs-human-review`, or `no-change-needed`, the reason it writes on the lines after the status in `.sortie/status` now appears in Sortie's comment on the issue as literal text, with secrets Sortie knows masked, and in Slack and webhook notifications of the stop; agents are now asked to give one. ([#1201](https://github.com/sortie-ai/sortie/issues/1201))

### Changed

- The command that starts your agent (`agent.command`) now defaults to the agent's standard program, such as `claude` for `claude-code`, so it can be left out for every agent kind except `agent-client-protocol`. ([#1168](https://github.com/sortie-ai/sortie/issues/1168))

- A set `claude-code.effort` now takes precedence over a `CLAUDE_CODE_EFFORT_LEVEL` variable in Sortie's environment or on an SSH worker host, that variable keeps its effect while `effort` is unset, and a level Claude Code does not recognize now logs a warning. ([#1182](https://github.com/sortie-ai/sortie/issues/1182))

- An edit to an agent kind's settings block, such as `claude-code` or `opencode`, now applies from the next attempt without a restart, while a running session keeps the settings it started with. ([#1191](https://github.com/sortie-ai/sortie/issues/1191))

### Deprecated

- Running the `opencode` agent kind on OpenCode 1.x is deprecated, and a later release removes it: runs on 1.x keep working and each logs a warning naming the installed version. OpenCode 2.x is published on npm as `@opencode/cli`, while `opencode-ai` ships only 1.x, so uninstall `opencode-ai` before installing `@opencode/cli`, and before switching remove `opencode.pure` and give any `opencode.effort` or `opencode.variant` an `opencode.model` without a `#` suffix, or 2.x refuses the session. The OpenCode Docker example now installs 2.x. ([#1178](https://github.com/sortie-ai/sortie/issues/1178))
- `tracker.comments` and the environment variables that set it, a reaction's `escalation: comment`, and a `notifications` entry without `events` are deprecated, as is relying on the auto-merge success and budget-hold comments while no `tracker_comment` entry exists: each keeps working and logs a deprecation warning, also shown by `sortie validate`, that names its replacement. ([#1201](https://github.com/sortie-ai/sortie/issues/1201))

### Removed

- The `kiro` agent kind is removed, and Kiro CLI now runs only through the `agent-client-protocol` kind. A workflow that still names `kiro` and trusts every tool, which is the default, keeps running without an edit: it is converted when loaded, and `sortie validate` and each run warn once with the `kiro-cli acp -a` invocation to write in `agent.command` under `agent-client-protocol`, which ends the warning; the conversion is temporary and a later release removes it. A workflow that limits which tools Kiro may use, with `kiro.trust_all_tools: false` or a `kiro.trust_tools` list, fails to load until it is moved to `agent-client-protocol`, and the error says how. Sessions now start `kiro-cli acp -a` instead of `kiro-cli chat` and receive Sortie's tools on a local launch under a stored login, but not under `KIRO_API_KEY` or on `worker.ssh_hosts`, `kiro.mcp_config` is not carried over, and new runs are recorded under `agent-client-protocol` in run history, the dashboard, and `sortie stats` while earlier `kiro` rows stay. ([#1169](https://github.com/sortie-ai/sortie/issues/1169))
- The deprecated `ci_feedback` section of `WORKFLOW.md` is removed, and the CI feedback loop is configured only under `reactions.ci_failure`. A workflow that still contains `ci_feedback`, even an empty one, no longer starts and fails `sortie validate`, while a running Sortie keeps its current settings until the file is fixed. Move the section under `reactions` as `ci_failure` with `kind` renamed `provider`, or delete `ci_feedback` if `reactions.ci_failure` is already set. ([#1183](https://github.com/sortie-ai/sortie/issues/1183))

### Fixed

- Workflows that run Gemini CLI through the `agent-client-protocol` agent kind now report token usage on current Gemini CLI releases, not only on 0.59.0, so `agent.max_tokens` applies to them and their spend counts in the token and cost totals. Token usage for these workflows needs Gemini CLI 0.59.0 or later. ([#1189](https://github.com/sortie-ai/sortie/issues/1189))
- Workflows that run an agent other than Gemini CLI through the `agent-client-protocol` agent kind no longer start with Gemini CLI's telemetry settings in their environment or an unused temporary directory left behind. An agent whose command line does not show which runtime it starts, or names Gemini CLI while starting a different runtime, is now started a second time before its session begins, so a Gemini CLI started through a wrapper script still reports token usage. ([#1198](https://github.com/sortie-ai/sortie/issues/1198))
- An agent kind selected by a dispatch rule now starts its own program instead of the `agent.command` written for the default agent kind, and `sortie validate` now refuses a route to a kind that needs a program to start but has none. ([#1168](https://github.com/sortie-ai/sortie/issues/1168))
- A retry that is waiting when the workflow changes now continues on the agent kind and prompt the workflow selects afterwards, instead of starting another agent kind's command, failing on a prompt that was removed, or being dropped. ([#1168](https://github.com/sortie-ai/sortie/issues/1168))
- A notification from an agent that never reached you no longer counts toward the limit on how many notifications an agent can send, so its later notifications still get through. ([#1163](https://github.com/sortie-ai/sortie/issues/1163))
- A `copilot-cli` turn that fails on an error from its model provider now reports the provider's message as the failure reason, instead of a generic non-zero exit message. ([#1205](https://github.com/sortie-ai/sortie/issues/1205))
- A local `opencode` turn no longer spends tokens on a session title, so the token usage reported for it covers every model request the turn makes. ([#1205](https://github.com/sortie-ai/sortie/issues/1205))
- On GitHub and GitLab, the CI log the agent receives after a failed check now shows the step that failed, from the command it ran to its error, instead of the last lines of the whole job, which artifact uploads and cleanup steps could fill. When that step cannot be found the excerpt is still the end of the job log and its first line says so, and logs up to 16 MiB are now read in full instead of only their first 1 MiB. On Gitea, the CI failure excerpt built from the commit status description now drops blank lines and control characters and cuts very long lines. ([#1221](https://github.com/sortie-ai/sortie/issues/1221))

- A scheduled retry no longer waits for a later recovery pass when the process pauses while arming its timer. ([#1231](https://github.com/sortie-ai/sortie/pull/1231))

## [1.25.0] - 2026-09-27

### Added

- A run on the `agent-client-protocol` kind now reports token usage when its runtime is a Gemini CLI started on the machine running Sortie, so `agent.max_tokens` applies to it, its spend joins the token and cost totals, and it is no longer counted among the sessions whose usage was never recorded. Sortie reads the counts from the usage records Gemini CLI writes to disk rather than from the protocol, and falls back to the runtime's session journal when those records are unavailable; the figures cover input tokens, output tokens including reasoning, and cache reads. A turn whose spend was never fully reported, a cancelled turn above all, is now recorded as spend of an unknown amount: whatever figure did arrive still counts toward the totals, what that figure leaves out does not, and `used_tokens_complete` in the `cost_budget` tool reads `false`, so the issue's spend reads as a lower bound instead of passing for the whole of it as it did before. A session on a Gemini CLI build other than `0.59.0`, and a runtime started on a remote host through `worker.ssh_hosts`, stay unmeasured with `agent.max_tokens` inactive, because a figure is reported only for a build it was measured against.
  ([#1057](https://github.com/sortie-ai/sortie/issues/1057))

- Sortie now verifies the agent's credential before it starts work on an issue, on every agent kind, locally and on `worker.ssh_hosts`. A credential the agent cannot use stops the run before any work with an error naming the credential, and the run is retried. Stored logins now pass on `kiro` and `copilot-cli`, which previously required an API key or token variable. The check costs one short model request per run.
  ([#1047](https://github.com/sortie-ai/sortie/issues/1047))

- A new `agent.token_warning_percent` setting warns before `agent.max_tokens` stops a run: set it to a percentage of the ceiling, and a run that reaches it logs one warning and reports the condition through the `cost_budget` tool, so the agent can wrap up or hand off and the operator can raise the ceiling before the run is stopped. Leaving it unset changes nothing.
  ([#1070](https://github.com/sortie-ai/sortie/issues/1070))

- The `opencode` agent kind now works with OpenCode 2.x as well as 1.x: Sortie reads the installed version at the start of each session and drives whichever one is configured, stopping the run with an error naming the version when it is neither. On OpenCode 2.x, `opencode.pure` and an `opencode.variant` set without an `opencode.model` are refused the same way.
  ([#960](https://github.com/sortie-ai/sortie/issues/960))

- Tokens that `claude-code`, `copilot-cli`, and `opencode` write to the prompt cache now show separately on the dashboard, in the JSON API, in `sortie stats`, and in metrics, and can be priced with the new `token_rates` rate `cache_write_per_mtok`. ([#1181](https://github.com/sortie-ai/sortie/issues/1181))

### Changed

- Workflows that use the `copilot-cli` agent kind now need GitHub Copilot CLI 1.0.51 or later.
  ([#1047](https://github.com/sortie-ai/sortie/issues/1047))

- The comment posted when a session starts (`tracker.comments.on_dispatch`) now reads only "Sortie session started.", without the session and workspace lines that always read `pending`, the agent kind, or the attempt count. The comments posted when a session ends (`tracker.comments.on_completion`, `tracker.comments.on_failure`) no longer show the agent's session identifier, and the failure comment no longer quotes the error; it gives the duration and whether the issue will be retried, and the cause stays available in the log, the run history, and the dashboard.
  ([#1125](https://github.com/sortie-ai/sortie/issues/1125))

- A `token_rates` entry now needs both `input_per_mtok` and `output_per_mtok`: an agent whose entry lacks either one gets no cost estimate, and `sortie validate` warns about such an entry and about any rate name it does not recognize. ([#1181](https://github.com/sortie-ai/sortie/issues/1181))

### Deprecated

- The `kiro` agent kind is deprecated. Kiro CLI now runs through the `agent-client-protocol` kind with `kiro-cli acp -a`, which delivers Sortie's tools under a stored login. Workflows naming `kiro` keep working; each run and `sortie validate` warn once, naming `agent-client-protocol`. A later release removes the kind.
  ([#1126](https://github.com/sortie-ai/sortie/issues/1126))

### Fixed

- A run that ends having reported no token usage, while `agent.max_tokens` is set, now says so in the log, naming the agent kind and the ceiling the run could not be held to. Before this, only an agent kind that declares up front that it never reports token usage drew a warning, so a kind that declares figures do arrive while the runtime it starts reports none left the ceiling doing nothing and said nothing about it. The dashboard no longer describes such a session as not having reported its tokens yet: once the point its agent reports at has passed with nothing counted, the session's Tokens row reads "not reported", and the footer counts the session among those running an agent that reports no token usage rather than among those still to report.
  ([#1112](https://github.com/sortie-ai/sortie/issues/1112))

- A `copilot-cli` session could resume another issue's conversation on the same host; it now always continues its own.
  ([#1047](https://github.com/sortie-ai/sortie/issues/1047))

- Kiro CLI on the `agent-client-protocol` kind no longer times out at startup when it signs in with an API key.
  ([#1047](https://github.com/sortie-ai/sortie/issues/1047))

- Runs that the `agent.max_tokens` ceiling did not stop are no longer reported as stopped by it. A run that finished, failed, stalled, or was cancelled by a tracker state change or shutdown keeps its real outcome in the run history, the `sortie_runs_stopped_by_budget_total` counter, the log, and the budget hold notice. A run whose final turn reaches the ceiling finishes normally, but if the ceiling cuts its self-review short or keeps it from starting, the run is recorded as stopped by the ceiling and its issue does not move to the handoff state.
  ([#1101](https://github.com/sortie-ai/sortie/issues/1101))

- Memory use of a long-running Sortie process no longer grows with every completed run.
  ([#1158](https://github.com/sortie-ai/sortie/issues/1158))

- During the self-review phase the `sortie_status` tool now includes the tokens the review and fix turns spend, where it previously kept reporting the last coding turn's figures, below the session's recorded total.
  ([#1103](https://github.com/sortie-ai/sortie/issues/1103))

- `notify_operator`'s `max_per_session` cap now limits a whole agent run on every agent kind; on `claude-code`, `copilot-cli`, and `opencode` it used to reset with every turn. A notification that reached at least one configured channel now counts against the limit even when another channel failed to receive it. When Sortie cannot keep the count, `notify_operator` now sends nothing and tells the agent so, instead of sending anyway; this also covers a `sortie mcp-server` started by hand, outside a Sortie run.
  ([#1118](https://github.com/sortie-ai/sortie/issues/1118))

- When the agent runtime reports a session ID other than the one a run started with, a continuation now resumes under the ID the runtime reported last, where it previously used the earlier one and could fail to rejoin the conversation the previous run left off in. The session ID recorded for the run and shown in its tracker comments now matches the one its operator notifications carry.
  ([#1120](https://github.com/sortie-ai/sortie/issues/1120))

- A workspace directory replaced by a symbolic link no longer redirects Sortie's workspace files, hooks, or agent launches to the link's target; the affected step now fails instead. A workspace directory removed before the agent starts now fails that dispatch attempt instead of being recreated empty.
  ([#1121](https://github.com/sortie-ai/sortie/issues/1121))

- A coding agent that exits before it responds, such as on a misspelled switch in `agent.command`, now fails with its exit status and the end of what it printed to standard error, instead of a lost connection, a bare exit code, or a credential problem. This covers every agent kind, both in the check Sortie runs before work starts and on every working turn. An agent that rejects its credential only by printing a message and exiting, as `copilot-cli` and `kiro` do, is now reported the same way, carrying that message, rather than as a credential problem. An agent whose program cannot start, such as a script whose interpreter is missing, is reported the same way too, except where the `copilot-cli` version check catches it first, and now waits out the retry backoff between runs instead of running again on every poll. Update an alert that matches on an exit code or on "produced no output" for a run that fails this way.
  ([#1125](https://github.com/sortie-ai/sortie/issues/1125))

- Credentials no longer appear in the log, the run history, the retry list, or the dashboard when an agent, a hook, or a verification command prints them. Every value Sortie knows to be a credential, from its environment, its configuration including the `.env` file, and the tool servers it hands an agent, now shows as `[redacted]`; one too short to hide is instead named in a warning.
  ([#1125](https://github.com/sortie-ai/sortie/issues/1125))

- On OpenCode's free models, a run whose `opencode.allowed_tools` or `opencode.denied_tools` denies the tools that tier requires was refused every time; the error now names the denied tool instead of carrying only the free tier's own message.
  ([#960](https://github.com/sortie-ai/sortie/issues/960))

- A tool call the `opencode` runtime refuses because `opencode.dangerously_skip_permissions` is `false` is now reported, where it previously went unnoticed.
  ([#960](https://github.com/sortie-ai/sortie/issues/960))

- An agent that prints only text Sortie cannot read on standard output, such as its usage text, before it exits is now reported like one that exits before it responds, with its exit status and the end of what it printed to standard error. This covers `claude-code`, `copilot-cli`, and `opencode`.
  ([#960](https://github.com/sortie-ai/sortie/issues/960))

- Configuration warnings (a deprecated `ci_feedback` section, a `label_commands` prompt template missing its branch or a poll interval below its minimum, a missing env file, an environment override replacing a section that is not a mapping) now appear once when they first apply instead of on every poll. `sortie validate` reports them as warnings instead of printing log lines. `sortie stats` and `sortie mcp-server` no longer print them.
  ([#1126](https://github.com/sortie-ai/sortie/issues/1126))

- Estimated costs on the dashboard, in the JSON API, and in `sortie stats` no longer charge tokens read from the prompt cache twice, which made them several times too high for sessions that use the cache heavily. `sortie stats` shows the corrected cost for past runs as well. ([#1181](https://github.com/sortie-ai/sortie/issues/1181))

### Migrations

- Add `unaccounted_turns INTEGER NOT NULL DEFAULT 0` to `run_history`, counting the run's turns that spent tokens no figure was proven to account for, whether no figure arrived at all or the one that did fell short of the turn. A pre-migration row reads back zero and so presents as fully accounted, but nothing measured it: before the upgrade a turn that spent tokens without reporting a figure was indistinguishable from one that cost nothing, and because `run_history` is an append-only record no later run can correct, that zero stays. A historical run's spend therefore reads as complete because nothing can now establish otherwise, not because it was verified.
  ([#1057](https://github.com/sortie-ai/sortie/issues/1057))

- Add `cache_write_tokens INTEGER NOT NULL DEFAULT 0` to `run_history`, `session_metadata`, and `aggregate_metrics`. ([#1181](https://github.com/sortie-ai/sortie/issues/1181))

## [1.24.1] - 2026-09-17

### Added

- The dashboard and `GET /api/v1/state` now disclose, by reason, how many sessions the token and cost totals leave out: `running_unreported` for a running session that has not reported usage yet, `running_non_reporting` for a running session whose agent reports no usage at all, `unmeasured_sessions` for an already-ended session whose usage was never recorded, and `cost_unpriced_running` for a running session left out of `Est. Cost` because no rate is configured for its agent. The dashboard's footer note for each reason now reads correctly for a single session instead of always using the plural. The already-ended count survives a restart and, after the upgrade, also includes earlier sessions that ended without recorded usage, back to v1.19.0.
  ([#1066](https://github.com/sortie-ai/sortie/issues/1066))

- Agents that Sortie starts on a remote host through `worker.ssh_hosts` can now receive environment variables from Sortie's own environment: list their names under the new `worker.ssh_pass_env` setting. A variable named under the new `worker.ssh_disallow_pass_env` setting is one Sortie never sends, so the value or login the remote host holds stays in effect; an `ssh_config` of your own that lists the variable under `SendEnv` still forwards it, which Sortie cannot suppress. Both settings take variable names literally: an entry written as a `$VAR` reference is ignored, and the warning that reports it gives the entry's position, never its value.
  ([#1048](https://github.com/sortie-ai/sortie/issues/1048))

### Fixed

- A coding-agent subprocess that spawns a descendant inheriting its standard output handle no longer wedges the turn, leaks the process, or loses buffered standard error, across the `claude-code`, `copilot-cli`, `kiro`, and `opencode` agent kinds. The `codex` app-server adapter no longer discards the runtime's last messages when it reaps the subprocess, and now also ends a turn or a session within a bound when the runtime dies while a descendant still holds the output handle. The `agent-client-protocol` adapter takes the same subprocess pipe ownership and releases those pipes as the last step of its teardown, and now also ends a turn or a session within a bound when its runtime exits while a descendant still holds the output handle.
  ([#982](https://github.com/sortie-ai/sortie/issues/982), [#1084](https://github.com/sortie-ai/sortie/issues/1084), [#1081](https://github.com/sortie-ai/sortie/issues/1081))

- The `codex` agent kind now reports what the agent runtime wrote to its standard error, so a session that fails during the handshake, or a turn that ends because the runtime stopped producing output, carries the runtime's own error message rather than an exit status alone. Wherever an agent kind reports a local runtime's standard error, output captured before collection has to be cut short now survives alongside the notice that it is incomplete, instead of being replaced by it.
  ([#1083](https://github.com/sortie-ai/sortie/issues/1083))

- A `codex` or `agent-client-protocol` session no longer stalls, fails, or leaves the agent without a reply when the agent sends a burst of output or stops reading its input. A burst no longer holds a `codex` turn until `agent.stall_timeout_ms` or `agent.turn_timeout_ms` ends it, fails `codex` authentication, or times out the start of an `agent-client-protocol` turn or resumed session. An agent that stops reading no longer holds a turn past `agent.turn_timeout_ms` or a stop past its graceful period, and a `codex` session start gives up on an unanswered request after `agent.read_timeout_ms`. A `codex` session also logs an MCP server that fails to start while the session is starting and answers every request the agent sends, and stopping an `agent-client-protocol` session answers the agent's open permission requests before closing its input, so the agent can exit within the graceful period instead of being force-terminated.
  ([#1087](https://github.com/sortie-ai/sortie/issues/1087))

- The `kiro`, `copilot-cli`, and `opencode` agent kinds, workspace hooks, the reaction triage command, and the self-review phase no longer wait indefinitely, or misreport a successful exit as a failure, when a process the command started outlives it and holds its output open. The handoff-evidence check no longer waits indefinitely for such a process either; one that escapes the command's process group entirely still leaves the check without the command's full output, and the check reports the inspection as failed. On Windows, a process the `claude-code`, `copilot-cli`, `kiro`, `opencode`, `codex`, or `agent-client-protocol` runtime starts no longer survives the session or turn that started it. A Windows launch Sortie cannot place under process-group containment still runs, the failure is logged, and only the command's own process is terminated when it ends.
  ([#1080](https://github.com/sortie-ai/sortie/issues/1080))

- Sessions that end while Sortie is under load no longer undercount the tokens spent during self-review. A session that starts on an issue right after the previous one ended no longer inherits that session's token usage or self-review progress, which counted the same tokens twice against `agent.max_tokens` and could stop work on the issue before its budget was spent.
  ([#1077](https://github.com/sortie-ai/sortie/issues/1077))

- The `cost_budget` agent tool now counts the tokens the running session has already spent, so `used_tokens` and `remaining_tokens` reflect that spend against `agent.max_tokens` while the session is still working, and `used_tokens_complete` stays `false` until that spend has been recorded. Previously the running session was left out, so the first session on an issue read zero spend throughout.
  ([#1074](https://github.com/sortie-ai/sortie/issues/1074))

- If an agent runtime reports token usage for a session shown as reporting no token usage, Sortie now ignores it instead of adding it to the dashboard's token and cost totals, the JSON API's totals, and `sortie stats`, and counting it against `agent.max_tokens`. Sortie logs one warning per run naming the agent kind when it ignores such a report.
  ([#1066](https://github.com/sortie-ai/sortie/issues/1066))

- An `opencode` turn that is cancelled, stopped by `agent.read_timeout_ms`, or fails while reading the agent's output now records the token usage the agent reports, so that spend counts in the token and cost totals and against `agent.max_tokens`. An `opencode` session whose model reports zero tokens is now recorded as having spent nothing, instead of being counted among sessions whose usage was never recorded.
  ([#1078](https://github.com/sortie-ai/sortie/issues/1078))

- The dashboard's Turns column and `turn_count` in `GET /api/v1/state` now advance with every turn of a `codex`, `opencode`, or `kiro` session, self-review turns included. They previously stayed at `1` for `codex` and `opencode`, and at `0` for `kiro`, however many turns the session ran.
  ([#1065](https://github.com/sortie-ai/sortie/issues/1065))

- An integer setting in `WORKFLOW.md`, or its `SORTIE_*` override, set to a number too large or too small for Sortie to hold, such as `agent.turn_timeout_ms: 99999999999999999999`, is now rejected with a message naming the setting and the range an integer setting accepts. Previously the message named an unrelated fault, such as the value having to be greater than 0, or the setting silently took a different value, so a very large `agent.max_turns` could limit every session to one turn. A workflow that loaded with such a value, including one in `hooks.timeout_ms` or `agent.max_concurrent_agents_by_state`, now fails to load until the value is within range.
  ([#1038](https://github.com/sortie-ai/sortie/issues/1038))

- The `KIRO_API_KEY` of a remote `kiro` agent and the `CODEX_API_KEY` of a remote `codex` agent no longer appear in the process list of the machine running Sortie or of the remote host. A remote `codex` agent no longer finds `CODEX_API_KEY` in its environment; Sortie still signs the agent in with that key, as it does on a local launch.
  ([#1048](https://github.com/sortie-ai/sortie/issues/1048))

- A workflow that sets `worker.ssh_hosts` no longer warns at startup that `worker.max_concurrent_agents_per_host`, `worker.ssh_pass_env`, or `worker.ssh_disallow_pass_env` has no effect. Those settings took effect from the first poll onward; only the startup message was wrong.
  ([#1048](https://github.com/sortie-ai/sortie/issues/1048))

- An agent Sortie starts on a remote host now runs only after it has entered the workspace directory and delivered the environment variables the launch carries. An `agent.command` containing a shell operator such as `||` or `;` could previously run part of itself even when neither of those steps succeeded, starting the agent in the wrong directory or without the variables it was to receive. An `agent.command` that ends in `;` or `&`, and one written as a `command: |` block, now also receive the arguments Sortie passes the agent; the remote shell previously ran the first of those arguments as a command of its own, and the launch failed without ever starting the agent properly. Sortie waits for the agent it starts and talks to it, so a command ending in `&` detaches the agent and the session cannot work.
  ([#1048](https://github.com/sortie-ai/sortie/issues/1048))

- A retry that came due while Sortie was stopped now starts on one of the hosts `worker.ssh_hosts` names and carries the variables `worker.ssh_pass_env` names, even when it is the first work Sortie dispatches after the restart. Such a retry could previously start on the machine running Sortie, or start remotely without those variables, because it could be dispatched before Sortie had read the `worker` settings for the first time.
  ([#1048](https://github.com/sortie-ai/sortie/issues/1048))

- Cancelling a local agent process now terminates every process still in its process group when graceful shutdown expires, instead of leaving descendants running against the workspace.
  ([#1035](https://github.com/sortie-ai/sortie/issues/1035))

- `webhook` notifications now carry a `dispatch_id`, identifying the agent run that sent them, and `session_id` now carries the agent's own session ID once the agent reports one, instead of staying empty for the whole run.
  ([#1104](https://github.com/sortie-ai/sortie/issues/1104))

- Sortie no longer writes through a symbolic link placed in a workspace's `.sortie` directory, and a run whose `.sortie` directory is itself a symbolic link now fails before the agent starts.
  ([#1104](https://github.com/sortie-ai/sortie/issues/1104))

### Changed

- On Linux and macOS, a process that a workspace hook, the reaction triage command, or a self-review verification command leaves running is now terminated when the command exits, matching what Windows hooks already did; a verification command's leftover processes on Windows are now terminated too. A service meant to outlive the command now has to start through a supervisor, which the workflow reference documents per platform, and hooks and the reaction triage command now receive `XDG_RUNTIME_DIR` and `DBUS_SESSION_BUS_ADDRESS` so they can reach the user's service manager. Two log messages are new: `leftover processes terminated after the command exited`, logged when that termination reached a process the command left behind, and `subprocess group termination failed after the launch returned`, logged whenever Sortie cannot confirm that a command's or an agent session's processes are gone. On Windows, the warnings `hook process tree did not settle`, `hook job object creation failed; child tree may survive timeout`, and `hook process resume failed` are renamed `subprocess tree did not settle`, `process group assignment failed`, and `process resume failed` and now cover launches other than hooks, while `hook job termination after wait failed; drain may not settle`, `hook job accounting query failed; drain skipped`, and `hook job processes still active after drain deadline` are no longer logged; an alert built on any of the old text stops matching.
  ([#1080](https://github.com/sortie-ai/sortie/issues/1080), [#1099](https://github.com/sortie-ai/sortie/issues/1099))

- A remote `claude-code` or `copilot-cli` agent now receives the credential variables its agent kind reads when Sortie's environment sets them: `ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_API_KEY`, and `CLAUDE_CODE_OAUTH_TOKEN` for `claude-code`, and `COPILOT_GITHUB_TOKEN`, `GH_TOKEN`, and `GITHUB_TOKEN` for `copilot-cli`. Such a variable takes precedence over a login stored on the remote host, so if Sortie's environment sets one for another purpose, `GITHUB_TOKEN` for the tracker for example, while your hosts sign in on their own, name it under `worker.ssh_disallow_pass_env`. A remote host now needs the standard `dd` utility for any launch that sends a variable, which includes every remote `opencode` launch; a launch on a host without it fails and logs a message saying so.
  ([#1048](https://github.com/sortie-ai/sortie/issues/1048))

### Migrations

- Add `dispatch_id TEXT NOT NULL DEFAULT ''` to `session_metadata`, naming the dispatch whose running session last recorded the row; it is empty once that session has ended. A pre-migration row reads back empty, so `cost_budget` never counts it as a running session's spend.
  ([#1074](https://github.com/sortie-ai/sortie/issues/1074))

## [1.24.0] - 2026-09-11

### Added

- The new `agent-client-protocol` agent kind runs Agent Client Protocol-compatible runtimes over stdio and resumes previous sessions when supported by the runtime. Locally launched runtimes can use workflow-configured MCP servers, while requests requiring human input are refused or end the attempt rather than waiting indefinitely. Token-based budgets do not apply because the protocol does not report token usage; when the runtime itself ends a turn at its own token limit the claim is released rather than retried into the same limit, while a turn that exhausts the runtime's request or turn budget is retried on a fresh session. Stopping a session closes it through the protocol when the runtime advertised that capability at handshake. A runtime running over SSH gets no other clean close, because the termination signal reaches the local relay rather than the runtime itself. Gemini CLI is the first runtime published on this route, with a ready-to-copy sample workflow at `examples/WORKFLOW.agent-client-protocol.md`; the sample sets the runtime's own workspace-trust and tool-approval switches, which an unattended run needs and which the sample states the cost of.
  ([#976](https://github.com/sortie-ai/sortie/issues/976),
  [#1010](https://github.com/sortie-ai/sortie/issues/1010),
  [#1012](https://github.com/sortie-ai/sortie/issues/1012),
  [#1023](https://github.com/sortie-ai/sortie/issues/1023))

- A new `agent.stop_grace_ms` field, default `5000`, sets the period an adapter waits for an agent to exit on its own before it force-terminates the process group, and now reaches every adapter kind that has such a period instead of leaving it fixed at a five-second built-in constant. The orchestrator's per-session stop deadline no longer follows `agent.read_timeout_ms` at all: it derives from `agent.stop_grace_ms` alone. The shutdown-drain ceiling now derives from the same field, which lengthens the worker drain at the default configuration from 30 s to 50 s. A stop against an agent that ignores its termination signal now runs the full teardown before force-termination, so at the default configuration it can hold a worker or a shutdown for up to 20 s where the previous release gave it 5.
  ([#1006](https://github.com/sortie-ai/sortie/issues/1006),
  [#1014](https://github.com/sortie-ai/sortie/issues/1014))

- The install scripts for macOS, Linux, and Windows now warn when the `sortie` command still resolves to a different copy than the one just installed, naming that path. An older binary earlier in `PATH`, left by an install run as root or by the Homebrew cask, previously kept winning while the installer reported success. The macOS and Linux script also gains `-f`, `--force`, which reinstalls a release already present in the target directory instead of skipping it.
  ([PR #1046](https://github.com/sortie-ai/sortie/pull/1046))

- Kiro CLI is now published on the `agent-client-protocol` route, with a ready-to-copy sample workflow at `examples/WORKFLOW.agent-client-protocol.kiro.md`. This route delivers Sortie's own tool servers and session continuation, neither of which the native `kiro` kind delivers; both kinds stay available and neither retires the other. The runtime spells workspace trust and tool-approval posture with a single switch, `-a`, which the sample sets and states the cost of. One credential caveat decides whether the route is worth taking at all: with `KIRO_API_KEY` the runtime's backend refuses it a governance profile and the runtime then disables tool servers for the session, silently and with no error Sortie can see, so a stored device login on the machine running Sortie is what makes Sortie's tools reach the agent.
  ([#989](https://github.com/sortie-ai/sortie/issues/989))

- The dashboard's running-session panel now states whether a session's token figures arrive during each turn, only when a turn ends, or never, and whether they attribute to a model or to the session as a whole. A new `Usage reporting` row says it once, and the Model, API Requests, Tokens, and Est. Cost rows below no longer show a zero for a request count nobody measured or a token total that silently omits the turn still running. `kiro` and `agent-client-protocol` sessions report no token usage at all, and `copilot-cli` reports none when it runs over SSH. `sortie validate` gains two warnings for that case, `agent.kind.no_usage_reporting` and `agent.kind.no_cost_estimate`, raised when `agent.max_tokens` or a `token_rates` entry is configured against a kind whose sessions report nothing. Each running entry in the JSON API carries the same facts in four new fields: `usage_arrival`, `usage_attribution`, `tokens_pending`, and `api_requests_measured`. The JSON API and the persisted session metadata row now carry the same distinction for the request count, the JSON API and the `sortie_status` tool carry it for the token figures, and the dashboard also catches a session whose runtime declared per-request figures and then stopped delivering them, which the declaration alone could not see.
  ([#1059](https://github.com/sortie-ai/sortie/issues/1059),
  [#1061](https://github.com/sortie-ai/sortie/issues/1061))

- A running session's token spend is now checked against `agent.max_tokens` as usage arrives, not only at the next dispatch decision, so a run that crosses the ceiling mid-turn is stopped in flight instead of running to completion before the ceiling ever gets a chance to hold it. A run stopped this way records `budget_stopped` in the run history and increments a new `sortie_runs_stopped_by_budget_total{reason}` counter; the existing budget-hold tracker comment now also states when a hold followed a session stopped this way.
  ([#1062](https://github.com/sortie-ai/sortie/issues/1062))

### Fixed

- A string-typed adapter configuration key whose value carries another YAML type, such as `tracker.endpoint: 123`, `agent.kind: 123`, or a mistyped `claude-code.model`, is now rejected with a diagnostic naming the key and the type found, instead of being silently coerced to the empty string and then treated as absent or defaulted to the adapter's own default. A workflow that previously started with such a value now fails at config load, at adapter construction, or offline through `sortie validate`, whichever reads the key first; the fix is to quote the value or remove the key.
  ([#911](https://github.com/sortie-ai/sortie/issues/911))

- A turn whose output handle is held open by a surviving descendant process no longer leaks its process group and no longer withholds its outcome: the wait for that output is now bounded, and the turn's reap, process-group cleanup, and result publication all still run once that bound expires. On `kiro`, such a turn is reported as a failure, because its success evidence lives on that output and could not be read.
  ([#918](https://github.com/sortie-ai/sortie/issues/918))

- `copilot-cli` and `codex` runs now report `model_name` and a per-model request count, carried on the `token_usage` events each adapter already emits, instead of leaving both fields blank for every run on those two adapter kinds. `kiro`'s inability to report an effective model is now documented rather than left as an unexplained blank.
  ([#972](https://github.com/sortie-ai/sortie/issues/972))

- Cancelling a `codex` run now shuts down the whole process tree the agent started, instead of force-killing the agent alone and leaving its child processes running against the workspace. The agent first receives a catchable termination signal and a bounded grace period to exit on its own, so a runtime that flushes state on a clean exit reaches that path. Stopping a run already behaved this way; cancelling one did not.
  ([#1013](https://github.com/sortie-ai/sortie/issues/1013))

- A self-review verification command now stops the process it started when the command exceeds `self_review.verification_timeout_ms` or the run is cancelled. Previously only the shell wrapping the command was killed, so a build or test suite kept running against the workspace after the run had moved on, and a run cancelled rather than timed out left it running with nothing to stop it.
  ([PR #1020](https://github.com/sortie-ai/sortie/pull/1020))

- Stopping a `codex` session now honors the caller's deadline, as every other agent kind already did. `StopSession` ignored the deadline it was given, so a stop asked to finish sooner than the configured stop grace waited out the whole grace anyway and then reported success. It now ends the graceful phase when the deadline expires, force-terminates the process group, and reports the deadline back to its caller.
  ([#1014](https://github.com/sortie-ai/sortie/issues/1014))

- A `brew` command that loads the sortie tap no longer prints Homebrew's deprecation warning for the `verified` parameter in the cask's `url` stanza. Homebrew does not honor that parameter and verifies cask download URLs through its own default behavior instead.
  ([#1036](https://github.com/sortie-ai/sortie/issues/1036))

- `copilot-cli` and `claude-code` no longer report `turn_failed` for a turn that produced assistant output or completed tool activity but carried no per-message output-token count or terminal result event; work evidence now comes from a shared observer reading model-authored content and tool-call activity on each adapter's own turn stream, rather than a runtime-specific token count. On `kiro`, a non-blank stdout line is now, alongside the credits trailer, a positive success signal, so a zero exit with an authentication marker on stderr and a non-blank stdout line now reports `turn_completed` instead of `turn_failed`.
  ([#1060](https://github.com/sortie-ai/sortie/issues/1060))

- A locally launched `copilot-cli` session now reports the model behind its token figures, because each turn's recovered usage figure arrives as one usage report naming it. `model_name` now appears in the JSON API and the persisted session record for such a run, `usage_attribution` now reads `per_model`, and the dashboard Model row now names the model instead of saying the figures are not attributed to one. A run over SSH reads no session journal, so it reports no token figure and no model, as before.
  ([#1073](https://github.com/sortie-ai/sortie/issues/1073))

### Changed

- A second interrupt (Ctrl-C) during shutdown now ends every remaining shutdown wait at once, instead of being silently discarded until shutdown finishes on its own. Each abandoned wait logs a warning naming what was given up.
  ([#1014](https://github.com/sortie-ai/sortie/issues/1014))

- The macOS and Linux install script now checks for the commands it needs to download and verify a release, `uname`, `tar`, `curl` or `wget`, and `sha256sum` or `shasum`, before it fetches anything, and names every missing one in a single message. A missing `sha256sum` or `shasum` previously surfaced only after the release archive had already been downloaded.
  ([PR #1046](https://github.com/sortie-ai/sortie/pull/1046))

- A protocol session that fails to start now reports the runtime's own standard error at `Warn`, where it previously reached `Debug` only. A runtime that exits before answering the handshake, which is what a missing or rejected credential looks like on this route, reported just `agent connection ended before responding` and discarded the runtime's own explanation of why.
  ([#989](https://github.com/sortie-ai/sortie/issues/989))

- On `/api/v1/state` and `/api/v1/{identifier}`, a running row's `api_request_count` and the four members of its `tokens` object are now `null` when no measurement produced them, where each was previously an integer reading `0`; `requests_by_model` is absent on the same condition. The `sortie_status` tool nulls its own four token figures on that condition too and gains a `tokens_measured` field beside them, so an agent prompt that parses that response may need revising. A session with a turn still in flight keeps reporting the figures it has.
  ([#1061](https://github.com/sortie-ai/sortie/issues/1061))

### Migrations

- Add `api_requests_measured INTEGER NOT NULL DEFAULT 0` to `session_metadata`; a pre-migration row reads back as unmeasured, because its request count was recorded before anything qualified it, and the row self-heals the next time that issue runs. The default is the opposite of `run_history.tokens_measured`'s, which reads back as measured, because `run_history` is an append-only record no later run can correct.
  ([#1061](https://github.com/sortie-ai/sortie/issues/1061))

## [1.23.0] - 2026-08-31

### Added

- An agent can now write `no-change-needed` to `.sortie/status` to declare that the requested outcome already held and it changed nothing. Such a run is recorded as a success rather than a failure, schedules no retry, and does not count toward `agent.max_consecutive_absences`, so an issue that repeatedly needs no change is no longer parked for it. A new `tracker.no_change_state`, also settable as `SORTIE_TRACKER_NO_CHANGE_STATE`, names the state the issue moves to; unset, it is `tracker.handoff_state`. It is the one state field allowed to name a member of `tracker.terminal_states`, for a board where a handoff carrying no pull request and no diff would put nothing in front of a reviewer. Where self-review runs, the declaration stands only where that phase confirms it: a failing verification command, or a run that needed a fix turn, withdraws the declaration and the run continues on the ordinary path. A run that produces nothing and declares nothing is still an absence of work and keeps every outcome it had.
  ([#889](https://github.com/sortie-ai/sortie/issues/889))

- `sortie validate` now reports a new error, `dispatch.agent.missing_block`, for a kind named by `dispatch.default.agent` or `dispatch.rules[*].agent` that differs from the top-level `agent.kind` and carries no top-level settings block of its own; `agent.kind` itself is never affected. An empty block, or a bare key with nothing following, satisfies the requirement. A deployment whose `WORKFLOW.md` already routes a dispatch rule or `dispatch.default` to such a kind will refuse to start until the block is added.
  ([#929](https://github.com/sortie-ai/sortie/issues/929))

- `reactions.ci_failure`, `reactions.review_comments`, `reactions.bot_review`, and `reactions.merge_conflicts` now accept an optional `triage` block, naming a `script` to run in the issue workspace when the reaction fires and before any agent starts, plus an optional `timeout_ms` (default `60000`, maximum `600000`). The script learns which reaction fired from `SORTIE_REACTION_KIND`, reads the details from the JSON file named by `SORTIE_REACTION_INPUT`, and writes `handled`, `dispatch-agent`, or `escalate` to the file named by `SORTIE_REACTION_RESULT`. `handled` closes the reaction without starting an agent, so deterministic work such as a clean rebase or a re-run of a known-flaky job costs no agent session, no continuation attempt, and no tokens; `escalate` applies the kind's configured `escalation` right away; `dispatch-agent` starts the agent exactly as before. A timeout, a non-zero exit, a malformed answer, or a missing workspace logs one warning and falls back to `dispatch-agent`, so a broken script cannot strand the work. The block is a configuration error under any other reaction key, and a workflow that sets no `triage` block is unaffected.
  ([#959](https://github.com/sortie-ai/sortie/issues/959))

### Fixed

- `reactions.ci_failure.watch_window_ms` now rejects a value above `9223372036854` (about 292 years) instead of converting it to a window of a fraction of a millisecond or to no bound at all. `0` still means no time limit. A deployment currently carrying a larger value is refused at startup and by `sortie validate` until the value is lowered.
  ([#956](https://github.com/sortie-ai/sortie/issues/956))

- On Windows, a hook's background child no longer escapes the timeout's process-tree kill by starting before the hook process joined the Job Object that the kill targets. The hook subprocess is now created suspended and only allowed to run once it is a member, closing the window in which such a child survived termination and kept the workspace directory locked. A hook whose Job Object cannot be created still runs, as it did before, and the failure is logged.
  ([#883](https://github.com/sortie-ai/sortie/issues/883))

- A `codex` turn that Sortie already cancelled is now recorded as cancelled, not as a success, when the runtime's completion notification for that turn arrives afterward, whatever status the runtime reports. The turn no longer counts toward the run's completed turns.
  ([#916](https://github.com/sortie-ai/sortie/issues/916))

- A `copilot-cli` workflow that set only `denied_tools`, `available_tools`, or `excluded_tools` no longer loses the blanket approval grant. Previously any one of those three keys, like `allowed_tools`, dropped `--allow-all` from the launch, so every permissioned call was denied without a prompt while the process still exited 0 and the turn was recorded as a success that changed nothing. The three keys now compose with the grant instead, so a workflow setting one of them again runs with file-path verification and URL approval disabled, the posture an unscoped `copilot-cli` workflow already has. `allowed_tools` still replaces the grant, because it is an approval allow-list the grant would otherwise subsume and defeat. The validation check for this is renamed from `copilot-cli.tool_scoping.interactive` to `copilot-cli.allowed_tools.auto_deny` and now fires only when `allowed_tools` is set.
  ([#934](https://github.com/sortie-ai/sortie/issues/934))

- A `copilot-cli` turn that the CLI ends without reporting the task complete, which is what reaching `copilot-cli.max_autopilot_continues` produces, is now recorded as a failed turn with the new `turn_incomplete` error kind instead of as a success. The attempt ends there and the scheduled retry resumes the same session, so the work continues rather than being lost. The turn no longer counts toward the run's completed turns.
  ([#935](https://github.com/sortie-ai/sortie/issues/935))

- `copilot-cli` runs record token counts and API-request counts again. A newer CLI release moved the per-message output-token count to a different place in its output, so the count was silently going unread and every such run reported zero spend and, in some cases, a turn that succeeded as failed for producing no measurable output.

### Changed

- `reactions.review_comments`, `reactions.bot_review`, `reactions.merge_conflicts`, and `reactions.auto_merge` now bound a pending entry's age with a per-reaction `watch_window_ms` key instead of a hardcoded thirty-minute constant. The default stays `1800000` (thirty minutes), so a deployment that sets nothing behaves exactly as before; setting `0` removes the bound entirely. A workflow with no `auto_merge`, where a person reviews and merges, will normally want a larger value than the default. The four expiry log records changed their message text and renamed their `ttl_ms` attribute to `window_ms`.
  ([#953](https://github.com/sortie-ai/sortie/issues/953))

## [1.22.0] - 2026-08-25

### Added

- A `sortie_candidate_holds_total` counter reports how many issues the scheduler held back and why, separating an unfinished blocker from a blocker list that could not be read, one the tracker reported as incomplete, and one left unread because the poll had already spent its budget of dependency lookups. `sortie --dry-run` names the same reason for each issue it would not start, so an issue held by a dependency is no longer indistinguishable from one held by a full slot.
  ([#920](https://github.com/sortie-ai/sortie/issues/920))

- `sortie validate` now reports a warning when an agent block sets `mcp_config` for an agent kind that never receives the generated MCP configuration file. `claude-code`, `codex`, `copilot-cli` and `opencode` receive it; `kiro` does not, so an `mcp_config` value in a `kiro` block had no effect and nothing said so. The reference documentation now states which kinds consume the file. It is a warning and not an error: such a configuration stays valid, the run proceeds, and the exit code is unchanged.
  ([#928](https://github.com/sortie-ai/sortie/issues/928))

- An issue that Sortie has stopped dispatching because it reached its `agent.max_sessions` or `agent.max_tokens` ceiling now says so. Previously such an issue stayed in an active tracker state and was simply never picked up again, with no log line at any level, no marker on the tracker, and `GET /api/v1/{identifier}` reporting it as unknown; the only way to explain the stall was to count the issue's rows in the run history against the ceiling configured in `WORKFLOW.md`. The orchestrator now logs a warning naming the issue, which of the two ceilings stopped it, and its usage against that ceiling, once when the hold begins rather than on every poll, and the tick summary reports how many issues are held. `GET /api/v1/state` lists them with the same numbers, the per-issue endpoint answers for a held issue instead of reporting it unknown, and the dashboard shows a card and a table. Two metrics, `sortie_budget_exhaustions_total` and `sortie_budget_exhausted_issues`, report how often a hold begins and how many issues are held right now. What the ceilings count, and when they stop an issue, is unchanged.
  ([#936](https://github.com/sortie-ai/sortie/issues/936))

- The tracker issue itself now carries the reason an issue stopped. When a per-issue session or token ceiling stops dispatch, Sortie posts one comment on the issue naming the ceiling that stopped it and the setting that raises it, so the stall is explained where an operator is already looking rather than only in the log, the API and the dashboard.
  ([#944](https://github.com/sortie-ai/sortie/issues/944))

### Fixed

- A malformed end-of-turn notification from the `codex app-server` no longer leaves the turn outcome reported as the bare word `turn` followed by a trailing space. A payload that fails to parse carries no status word, so the turn now reports the shared failure message instead: the status API's `last_message` field and the recorded run history both read `turn failed`.
  ([#842](https://github.com/sortie-ai/sortie/issues/842))

- A malformed `tracker.endpoint` is now reported by `sortie validate` and rejected at startup by every adapter that accepts one, instead of passing validation and failing later as a network error. The GitHub, Gitea and Linear adapters handed the configured value to the HTTP client without parsing it, and the Gitea CI status provider and SCM adapter accepted an unusable one with no error at all. An IPv6 address written without brackets, `http://fd00::1:3000` instead of `http://[fd00::1]:3000`, is now named as a fault in the endpoint field before any request is made. A username or password embedded in the endpoint is masked in that diagnostic; previously the failure arrived as a transport error quoting the whole endpoint, credential included.
  ([#908](https://github.com/sortie-ai/sortie/issues/908))

- A run no longer stalls when an agent stops to ask for something only a person could give, such as permission to run a command, to change a file, or an answer to a direct question. Where the runtime can be answered, Sortie declines the request and the agent carries on by another route; where it cannot be answered, or where the agent is putting a question to a person, the attempt ends at once and releases its claim on the issue. Previously the turn stayed open until a timeout expired, the attempt was reported as a timeout rather than as a run that needed a person, and the retry that followed could only re-enter the same wait. A run that ended this way is now recorded under its own `needs_person` status instead of being counted among ordinary failures in run reports.
  ([#837](https://github.com/sortie-ai/sortie/issues/837))

- A runtime configuration that would let an agent stop and ask for approval mid-turn (`codex.approval_policy`, `claude-code.permission_mode`) is now refused by `sortie validate`, at startup and on reload, instead of being accepted and surfacing later as a stalled run. Not every such request is governed by an approval setting, so this check reduces how often the situation arises rather than removing it.
  ([#837](https://github.com/sortie-ai/sortie/issues/837))

- A failed OpenCode turn now reports the failure detail OpenCode put on the run stream, instead of its generic `Unexpected server error. Check server logs for details.` placeholder. One failure can produce both reports in either order, and the adapter kept whichever arrived last. Only the unknown-model case was recovered afterwards, by a second `opencode` call; every other cause reached the operator as the placeholder.
  ([#839](https://github.com/sortie-ai/sortie/issues/839))

- On GitHub and Gitea, an issue whose blockers are still open is no longer started. Both trackers reported every candidate issue as having no blockers at all, so a dependency recorded in the tracker had no effect on what ran: work began on issues whose prerequisites were unfinished, holding a slot until the agent discovered for itself that it could not proceed. Jira and Linear were unaffected. An issue is now held until every blocker reaches a terminal state, and where its blocker list cannot be read the issue is held and retried on the next poll rather than started on an unread list. A forge that does not serve issue dependencies at all is now reported as an error instead of read as an empty list, and no issue on it is started while that lasts. Reading dependencies costs GitHub and Gitea up to four extra tracker requests per poll; an issue whose own tracker data already proves it has no dependencies costs none. Workflow templates on those two trackers now receive the real blocker list, which was previously always empty.
  ([#920](https://github.com/sortie-ai/sortie/issues/920))

- An issue routed by a dispatch rule to an agent kind other than the workflow default now runs with the MCP servers configured in its own agent settings block. It was given the default kind's `mcp_config` instead: servers and credentials meant for another agent were loaded, its own were silently dropped, and a stale or malformed path in the default block failed the session at startup and sent it into retry backoff, naming a file the operator had never associated with that agent. A session running on the workflow default was unaffected.
  ([#924](https://github.com/sortie-ai/sortie/issues/924))

- A `codex` or `opencode` session no longer keeps the first-turn "Available Sortie tools" section for tools it has no way to call. Both kinds now translate the worker-generated MCP configuration into their own runtime's configuration form and deliver it on a local launch, so a tool the prompt advertises to them is reachable; an SSH session on either kind gets neither the channel nor the advertisement. `kiro` stops receiving the advertisement entirely, since its runtime disables MCP under API-key authentication and can reach a tool by no other means. `sortie validate` also warns once per reachable kind with no tool execution channel.
  ([#841](https://github.com/sortie-ai/sortie/issues/841))

- A workflow that sets `claude-code.session_persistence: false` is now rejected before the run starts, by `sortie validate` and at startup. The setting prevents Claude Code from resuming a session, so such a run previously failed partway through.
  ([#879](https://github.com/sortie-ai/sortie/issues/879))

- An issue that reached a terminal state during a run no longer receives a session-failure comment, a failed run record, or a retry that is then discarded. Sortie now re-checks the issue's tracker state immediately before recording that kind of failure, and stays silent when the issue is already finished.
  ([#887](https://github.com/sortie-ai/sortie/issues/887))

- An `after_run` hook that inspects `.sortie/status` after a run whose self-review phase ended on `blocked` now finds the file absent, the same as it already found for a phase-ending `needs-human-review`. A run that never enters the self-review phase is unchanged.
  ([#894](https://github.com/sortie-ai/sortie/issues/894))

### Changed

- The consecutive-absence ceiling no longer follows `agent.max_sessions`. It now reads a new field, `agent.max_consecutive_absences`, which defaults to three and rejects `0` as a configuration error; a deployment that wants no absence checking at all sets `tracker.handoff_evidence: off` instead. `agent.max_sessions` itself is unchanged: it remains the total per-issue session budget. A deployment that set `agent.max_sessions` well above three, paired with a workflow whose runs legitimately leave the workspace untouched, now parks such an issue considerably sooner than before; the park is announced and reversible. An operator who chose a low `agent.max_sessions` to bound a loop should revisit that value, because a workflow advancing one issue through several phases needs a session budget sized to those phases rather than to the runaway guard it was previously also serving.
  ([#942](https://github.com/sortie-ai/sortie/issues/942))

## [1.21.0] - 2026-08-20

### Fixed

- A check run cancelled by a newer commit no longer spends a retry from the `reactions.ci_failure` budget. The CI verdict counts only `failure` and `timed_out` as failing; a cancelled check now withholds green instead of asserting failure, holding the verdict at pending, so it dispatches no fix continuation and appends no failure to run history. A required workflow configured to cancel its own in-flight runs when a newer commit lands was spending the whole bounded budget on ordinary pushes, so a commit that genuinely failed later went unremediated. The merge gate answers by the same rule and reports such a head as pending rather than failing, which on GitLab also covers a `canceled` pipeline status. The escalation raised on budget exhaustion now names exactly the checks the verdict counted as failing.
  ([#831](https://github.com/sortie-ai/sortie/issues/831))

- Merge-completion polling no longer retries forever when a forge reports a pull request merged but never supplies its merge commit identifier. The first such response starts a persisted thirty-minute grace period with exponential polling backoff; if the identifier is still absent, Sortie stops without transitioning the issue and sends the configured escalation. Time spent waiting for review does not count toward the grace period, restarts do not reset it, and failed escalation delivery can be retried by a later fresh pending entry without reopening the stopped polling loop. If such a later entry observes a real identifier, it follows the normal exactly-once transition path. A retry can occasionally redeliver the escalation instead of delivering it for the first time, when the tracker write succeeded but the internal marker that records delivery failed to write: a label escalation repeats harmlessly, because reapplying a present label is a no-op, but a comment escalation posts a second comment.
  ([#777](https://github.com/sortie-ai/sortie/issues/777))

- The `ci_failure` reaction now evaluates the pull request's current head on every pass and keeps watching after a passing result, so a commit pushed later that fails CI is observed and receives a fix continuation. Previously the watch retired on the first passing result and the commit it polled never advanced past the one the agent handed off, so a branch could sit on a failing commit with its linked issue stuck in the review state and no escalation raised. A new head restores the attempt budget only when Sortie can establish that the commit is not its own work, so an agent cannot extend its own budget by pushing. The watch ends when the pull request merges or closes, and otherwise after `reactions.ci_failure.watch_window_ms` (default `86400000`, twenty-four hours) with no new commit; `0` removes that bound, and applying the configured fix label re-arms a pull request by hand.
  ([#871](https://github.com/sortie-ai/sortie/issues/871))

- `agent.turn_timeout_ms` is now enforced. A turn that exceeds the configured bound ends, the attempt is recorded as failed with the `turn_timeout` reason, and a retry is scheduled with the usual exponential backoff. The bound covers self-review turns too: a self-review turn that exceeds it fails the attempt rather than completing it, so such a run is retried instead of handed off. Previously the value was parsed and reported by `sortie resolve` but applied nowhere, so nothing bounded a turn whose agent kept producing output; stall detection could not cover the gap, because it measures silence rather than duration.
  ([#834](https://github.com/sortie-ai/sortie/issues/834))

- An agent that writes `blocked` to its status file during a self-review turn now ends the run as a blocked soft stop however the run entered that phase. Previously the signal was honoured only when the agent had signalled completion; a run that entered self-review by exhausting `agent.max_turns` had it discarded and finished as an ordinary completed run, so the issue moved to `tracker.handoff_state` where one is configured, or was dispatched again on a continuation retry, over work the agent had just reported it could not carry further. Such a run now takes no handoff transition and schedules no retry: the claim is released and the issue is parked, held out of dispatch until a human changes its state or removes the parking label. Releasing a parked issue now also clears its consecutive handoff-absence count whatever reason parked it, so a release no longer leaves a count behind that would park the issue again sooner than expected.
  ([#856](https://github.com/sortie-ai/sortie/issues/856))

- A cancelled Codex turn no longer consumes CPU while it waits for the agent to wind down. It previously spun a full core from the moment of cancellation until the turn reached its terminal state, so a shutdown that cancelled several concurrent Codex turns spun one core each. Cancellation reaches this path on shutdown, on stall detection, and when `agent.turn_timeout_ms` expires.
  ([#845](https://github.com/sortie-ai/sortie/issues/845))

### Changed

- `reactions.ci_failure` now resolves the pull request's current head through the same SCM provider every other active SCM-backed reaction uses, so a deployment naming `reactions.ci_failure` with one provider and another active SCM-backed reaction with a different provider now fails at startup instead of running with a currency-blind CI watch. `sortie validate` now reports the same conflict offline, under the `reactions.scm_provider_conflict` check. The previously accepted shape, two providers across the active SCM-backed reactions including `ci_failure`, is no longer valid; name one forge across every active SCM-backed reaction, including `ci_failure`, to start again.
  ([#871](https://github.com/sortie-ai/sortie/issues/871),
  [#890](https://github.com/sortie-ai/sortie/issues/890))

- A non-positive `agent.turn_timeout_ms` is now rejected at startup, by `sortie validate`, and on reload. `0` or a negative number is no longer accepted; `0` did not disable the bound before either, it silently meant one hour. Unlike `agent.stall_timeout_ms`, this bound cannot be disabled.
  ([#834](https://github.com/sortie-ai/sortie/issues/834))

- The `codex.skip_git_repo_check` pass-through key is removed. It never had an effect: the value was parsed and read by no launch path, and the `codex app-server` transport the adapter drives exposes no equivalent protocol field and rejects the equivalent flag, which exists only on `codex exec`. The key also promised something the adapter never needed. A workspace that is not a Git repository is the default and already works, because the refusal the key named lives in the `codex exec` wrapper, above the layer the adapter talks to. Nothing validates unknown keys inside the `codex` block, so a WORKFLOW.md that still sets the key is ignored rather than rejected.
  ([#840](https://github.com/sortie-ai/sortie/issues/840))

## [1.20.0] - 2026-08-18

### Added

- `sortie validate` now checks the numeric settings of the `reactions.review_comments` and `reactions.merge_conflicts` blocks: a `poll_interval_ms` below `30000` on either block, and a negative `debounce_ms` or a `max_continuation_turns` of zero or less on `review_comments`. All four previously passed validation and then stopped the run at startup, after the state database had already been created.
  ([#803](https://github.com/sortie-ai/sortie/issues/803))

- Sortie now withholds the handoff transition from a run that produced no work it could observe. The workspace is compared against a baseline taken immediately before the agent starts, and the issue advances to `tracker.handoff_state` only when the run moved the committed position, changed the working tree, or left a pushed branch or pull request behind - so a session that finished with nothing to show no longer arrives for human review as if it had. Such a run is recorded as failed, names the verdict as its reason, counts on `sortie_handoff_transitions_total{result="withheld"}`, and leaves the issue in its active state for a backoff retry. The new `tracker.handoff_evidence` field selects the policy: `observed`, the default, withholds only where the workspace could be inspected and showed nothing; `strict` also withholds where it could not be inspected at all, such as a workspace that is not a Git tree; `off` computes no verdict and restores the previous behavior. A deployment whose agents leave their result outside the workspace - a tracker comment, say - sees those issues withheld and re-dispatched on every run, and sets the field to `off`.
  ([#768](https://github.com/sortie-ai/sortie/issues/768))

- An issue whose runs keep producing nothing is now parked instead of being dispatched again indefinitely. Sortie counts the consecutive withheld handoffs on each issue and, on reaching the ceiling, attaches the escalation label configured under `reactions.review_comments.escalation_label` (`needs-human` when that block or value is absent), stops the retry sequence, and dispatches the issue no further. The ceiling is `agent.max_sessions` where the deployment sets one and `3` otherwise, which is the first attempt plus two more. Parking is announced with the issue, how many consecutive empty runs were seen, the ceiling, and the label applied, so a parked issue can be told apart from an abandoned one. A run that produces work clears the count at once; a run that ends without an evidence verdict, such as an agent reporting itself blocked, leaves the count where it stood. The count is neither kept nor consulted under `tracker.handoff_evidence: off`, and a review-comment or CI continuation retry is never stopped by this ceiling.
  ([#769](https://github.com/sortie-ai/sortie/issues/769))

### Fixed

- Adapter endpoint validation errors no longer print credentials embedded in the configured `endpoint`. A Jira or GitLab endpoint written as `scheme://user:secret@host` that fails validation is now reported with its user and password masked, so the secret cannot reach the operator log.
  ([#791](https://github.com/sortie-ai/sortie/issues/791))

- GitHub: inline review comments now reach the agent with the lines they were written against. Both human and bot review feedback arrived with no location at all, so the agent had to find the referenced code itself and a prompt template guarded on the start line - including the example published in the reference documentation - never rendered its branch. Comments left on an outdated diff report their original lines; pull-request-level review bodies remain unlocated.
  ([#776](https://github.com/sortie-ai/sortie/issues/776))

- Gitea: review comments anchored to the old side of the diff now reach the agent, carrying the line they were left on, instead of being silently discarded as outdated. A review whose comments were all on the old side dispatched no agent turn and never escalated either, so sortie appeared to ignore the review outright until the pending check expired. Gitea review comments are no longer filtered as outdated at all, because the platform reports no signal for an anchor that a later push has superseded.
  ([#778](https://github.com/sortie-ai/sortie/issues/778))

- A review comment whose author is listed in `reactions.bot_review.bot_usernames` no longer triggers the human `review_comments` reaction. The allowlist previously suppressed an author only from the bot-review loop, so an allowlisted reviewer's `CHANGES_REQUESTED` review also drove the human loop on any provider with a bot-account marker, consuming two independent continuation budgets for the same feedback. On Gitea, which exposes no bot-account marker at all, the allowlist is the only classification signal that exists, so a bot review there drove the human loop unconditionally. The exclusion requires an active `reactions.bot_review` block, because that is where `bot_usernames` lives.
  ([#665](https://github.com/sortie-ai/sortie/issues/665))

- Self-review now runs when the agent reports its work complete, instead of only when the agent exhausts its turn budget. An operator who set `self_review.enabled: true` got the verification commands and the review turn on the one path a finished run never takes, so work reached the handoff state with none of the configured checks having run. A run that ends this way now takes longer, counts its review and fix turns alongside its coding turns, records a review outcome where it previously recorded none, and passes that outcome to the `after_run` hook in place of `disabled`.
  ([#813](https://github.com/sortie-ai/sortie/issues/813))

- An agent that writes `blocked` to `.sortie/status` now holds its issue until a person acts, instead of having it dispatched again on the next poll and on every poll after that. Sortie parks the issue: it attaches the escalation label configured under `reactions.review_comments.escalation_label` (`needs-human` when that block or value is absent), holds the issue out of dispatch and out of the retry lane, keeps it parked across a restart, and counts it on `sortie_issue_parks_total{reason}`. The issue keeps the tracker state it was dispatched in, so the label is what marks it as waiting on a person. Nothing previously outlasted the run, leaving `agent.max_sessions` as the only bound on the repeat and no bound at all where it is unset. A park is released when Sortie observes someone act on the issue: moving it to another tracker state, or removing the parking label. The same release now applies to an issue parked for producing no observable work. Where `tracker.query_filter` excludes the parking label, Sortie never confirms the label is present and removing it releases nothing, so release those issues by moving them instead.
  ([#811](https://github.com/sortie-ai/sortie/issues/811))

- GitLab: a merge request whose pipeline is waiting on a manual job is no longer held out of auto-merge indefinitely. Such a pipeline was reported as still running on every poll, so the auto-merge entry expired on its timeout and the merge fell to a person. The verdict now follows the pipeline's own jobs: one waiting only on manual jobs counts as passing, one that also holds a failed job reports failing instead of looking identical to a healthy one, and one with work still queued stays pending. Reading a pipeline in this state costs one extra API call per poll; every other pipeline state is unchanged.
  ([#827](https://github.com/sortie-ai/sortie/issues/827))

- GitLab: auto-merge no longer acts on a CI verdict belonging to an earlier commit. GitLab reports a merge request's pipeline as stored, not as re-checked against the current commit, so a push that produced no pipeline of its own - removing the CI configuration, or a change the pipeline rules exclude - left the previous commit's result in place. A merge request could merge on a passing result that never covered the commit being merged, and the same staleness held the gate shut the other way. The verdict is now withheld as pending whenever the pipeline on offer describes a commit other than the merge request head. A merge request whose branch never produced a pipeline still reports no verdict and merges where the deployment allows it. Projects using merged results pipelines or merge trains keep the previous behavior, because those pipelines run on a commit that exists in neither branch and never match the head by design.
  ([#828](https://github.com/sortie-ai/sortie/issues/828))

- GitLab: mergeability reads no longer warn about values GitLab documents and the adapter already handles. A draft merge request, one that is no longer open, and one whose pipeline is still running each logged `unrecognized gitlab detailed_merge_status value` at WARN on every poll for as long as the condition held, burying the diagnostic that exists to surface a value a newer GitLab release introduced. The warning is now raised only for a value outside the set GitLab's API documents, and every mergeability verdict is unchanged. Licensed instances stop warning on five further blocking values, among them failing status checks and security policy violations, which the adapter had been matching against the wrong spelling. A merge request held back by a merge check is now reported at DEBUG, naming the value and the merge request it came from.
  ([#829](https://github.com/sortie-ai/sortie/issues/829))

### Migrations

- Add the `handoff_absence_resets` table, recording per issue where its consecutive-absence count was last cleared by an observed piece of work. An issue with no row there has its recorded empty runs counted in full, so an upgrade carries any absences already in the database into the new ceiling.

- Add the `parked_issues` table, holding one row per issue currently held out of dispatch. It records current state rather than history: the row is deleted when the park is released. An upgrade starts with no parked issues, so an issue whose agent reported itself blocked before the upgrade is parked the next time it reports it.

## [1.19.0] - 2026-08-12

### Added

- Install script (macOS and Linux): command-line flags next to the existing environment variables - `--version`, `--install-dir`, `--no-verify`, `--binary`, and `--help` - passed through a pipe with `sh -s --`. A flag overrides the matching variable, and an unrecognized flag now aborts the install instead of being ignored. `--binary` installs a binary already on disk instead of downloading one. Re-running the script no longer re-downloads a release that is already installed in the target directory. On a GitHub Actions runner the install directory is appended to `$GITHUB_PATH`, so later steps find `sortie` without extra wiring. Resolving the latest release no longer consumes the unauthenticated GitHub API quota, which is what made unpinned installs fail on shared CI runners.

- `sortie validate` Jira adapter config validation: emits offline diagnostics for `tracker.kind: jira` covering endpoint presence, endpoint URL shape (a scheme and a host), an endpoint that already contains `/rest/api/`, and `api_key` shape (a colon in the first or last position, and a colon-free key against an Atlassian Cloud host). All four checks are errors that block dispatch.

- `sortie validate` now reports a malformed Gitea `tracker.query_filter` using the same grammar the adapter enforces at startup, and an untrimmed element in `tracker.active_states` or `tracker.terminal_states` on GitHub and Gitea, matching the existing GitLab and Linear diagnostics. The empty-element and untrimmed-element diagnostic wording is now identical across every tracker adapter that reports it.

- `sortie validate` now checks the Jira API version, catching three `tracker.kind: jira` misconfigurations that used to pass validation and then abort the run at startup: a `tracker.api_version` other than `"2"` or `"3"`; `"2"` against an Atlassian Cloud endpoint, which only serves version 3; and a colon-free `tracker.api_key` against a self-hosted endpoint whose effective version is `"3"` - the default when `tracker.api_version` is unset - where a personal access token needs either an `email:token` key or `tracker.api_version: "2"`. All three are errors that block dispatch.
  ([#785](https://github.com/sortie-ai/sortie/issues/785))

- GitLab SCM provider: Sortie's pull-request automation now runs against GitLab.com or a self-managed GitLab instance, at parity with the GitHub and Gitea SCM providers. Set `provider: gitlab` on a `reactions.auto_merge`, `reactions.review_comments`, `reactions.bot_review`, `reactions.merge_conflicts`, `reactions.ci_failure`, or `reactions.label_commands` block to drive it through GitLab: Sortie routes human and bot review feedback on a merge request back into the agent session, reacts to merge conflicts, to a failing pipeline on an agent's merge request (surfacing an excerpt of the failing job's log), and to the `sortie:review` / `sortie:fix` label commands, and, with `reactions.auto_merge`, merges an approved merge request once its approval state, pipeline status, and mergeability satisfy the configured preconditions (sending the expected head SHA so a moved head aborts the merge rather than merging stale work) and deletes the merged branch. Auto-merge on GitLab requires an access token carrying GitLab's `api` scope; a token without it is reported at startup.
  ([#720](https://github.com/sortie-ai/sortie/issues/720),
  [#721](https://github.com/sortie-ai/sortie/issues/721),
  [#722](https://github.com/sortie-ai/sortie/issues/722))

### Fixed

- Follow-up work already queued for an issue is no longer discarded when a second kind of follow-up becomes due for the same issue. Sortie keeps one queued continuation per issue and the last writer won silently, so a queued CI fix, review fix, bot-review fix, post-merge-conflict rebase, or `sortie:review` / `sortie:fix` label command could be dropped and never run, and a dropped continuation could reappear after a restart. The losing side now waits and runs on a later poll once the queued work has been dispatched; a label command keeps its label on the pull request until it actually starts, so an unremoved label means the command is accepted but not yet running; and a worker finishing normally no longer cancels work queued while it was running. Two cases that could otherwise hold the queue indefinitely are now bounded and reported: a reaction for an issue parked outside every configured state is dropped after 30 minutes with a warning naming the reaction kind and the issue state, instead of retrying at the backoff ceiling for the life of the process and blocking that issue's other reactions, and a retry whose timer event was lost under load is re-armed on a later poll instead of stalling.
  ([#743](https://github.com/sortie-ai/sortie/issues/743))

- Token usage recorded for a run was undercounted on every adapter that reports it - `claude-code`, `codex`, `copilot-cli`, and `opencode` - by between one and three orders of magnitude, and was zero on `codex` turns and on `claude-code` sessions whose work ran inside sub-agents. A multi-turn session recorded only its largest single turn rather than the whole session. Recorded figures now match what each runtime reports for the same session, and `total_tokens` means input plus output on every adapter, counting prompt-cache reads once within the input total instead of adding them again. Everything derived from these figures moves with them - `agent.max_tokens` enforcement, the `cost_budget` agent tool, `sortie stats`, dashboard cost estimates, and the Prometheus token counters - so an `agent.max_tokens` ceiling tuned against the previous behavior will bind far sooner and is worth revisiting before upgrading. Rows already written to `run_history` keep their original figures, so a `sortie stats` window spanning the upgrade mixes both. On `copilot-cli` input tokens are recovered from the runtime's session journal after the agent process exits, so they remain unreported when the agent runs over SSH.
  ([#756](https://github.com/sortie-ai/sortie/issues/756))

- A run whose coding agent reported no token usage was stored, summed, priced, and displayed as a run that spent nothing, so an unmeasured run looked identical to a genuinely free one. Each run now records whether its token figures are a measurement, and the surfaces that report spend keep the two apart. `sortie stats` counts tokens and cost over measured runs only, labels them that way, and footnotes how many runs it skipped; `--format json` gains `tokens_unmeasured_runs` overall and per group. The dashboard shows a running session that has reported no usage yet as `not reported`, leaves it out of the active token and cost totals, and says how many it left out; the state API gains `tokens_measured` per running entry. The `cost_budget` agent tool gains `unmeasured_sessions` and `used_tokens_complete` so an agent can tell a lower bound from an exact figure. An unmeasured run still contributes nothing to the `agent.max_tokens` ceiling, but the orchestrator now logs a warning that the ceiling could not be fully evaluated instead of treating the incomplete total as authoritative; the dispatch proceeds either way.
  ([#757](https://github.com/sortie-ai/sortie/issues/757))

- An `opencode` turn that exits cleanly having produced no model output at all - no text, no reasoning, no tool call - is no longer reported as completed. The turn now fails and is retried, instead of counting as work done and letting the run advance the issue on nothing.

- A failed or cancelled turn on `opencode` and `codex` now records why it ended. Both agents reported the outcome with no accompanying error, so the run's `error` column and the dashboard showed a failure with no reason attached; the runtime's own diagnostic now reaches both. On `codex`, a turn that fails before it starts and one whose subprocess output ends early also reach the event stream, so the dashboard's last event no longer stops at the last step that worked.

- The GitHub auto-merge CI gate read only the first page of a commit's combined statuses and check runs, so a commit carrying more than 30 of either could report the wrong merge verdict. Both routes are now paginated to exhaustion.
  ([#784](https://github.com/sortie-ai/sortie/issues/784))

- The Gitea auto-merge CI gate treated a commit status it did not recognize as passing, letting auto-merge proceed on a signal it could not interpret. It now treats an unrecognized or empty status as pending, matching the Gitea CI reaction's own reading of the same value.

- An auto-merge on GitHub that lost the race to a merge performed by someone else no longer retries until it escalates. Sortie recognized that case only when GitHub's rejection wording said the pull request was already merged, which it does not say, so the reaction re-polled a merge that had already landed and eventually asked for a human. Sortie now re-reads the pull request after a rejected merge and treats a confirmed merge as success, closing out the reaction and counting it as merged, which is what Gitea already did.
  ([#786](https://github.com/sortie-ai/sortie/issues/786))

- On GitHub, `reactions.merge_completion` never moved an issue to its terminal state after the pull request merged. The GitHub API version Sortie pins stopped reporting the merge commit the reaction uses to recognize a merge, so the issue stayed in its pre-merge state, its workspace was never cleaned up, and a warning repeated at every poll for the life of the process. Sortie now reads the merge commit from GitHub's GraphQL API and the transition lands on the first poll after the merge. A GitHub token used with `merge_completion` must therefore be able to read the GraphQL API; a token that cannot now fails the read with a logged error and backoff instead of looping silently.
  ([#775](https://github.com/sortie-ai/sortie/issues/775))

- On Gitea, a pull request label event whose timestamp the forge returned in an unreadable form silently skipped the `sortie:review` and `sortie:fix` label commands. The unreadable value was substituted with the epoch, which sorts ahead of every position the detector had already recorded, so the command was passed over and its label left on the pull request. The read now fails with a payload error and backs off, which is what GitHub already did. A review comment's timestamp is still tolerated, because it feeds only the review debounce window. And because Gitea folds its review decision from each review's submission time, a review that can change the verdict and carries an unreadable timestamp now fails the precondition read rather than letting a superseded approval outrank the changes-requested review that supersedes it, so `reactions.auto_merge` defers instead of merging on a misread verdict.
  ([#798](https://github.com/sortie-ai/sortie/issues/798))

### Changed

- `opencode` transport failures - a stdout read error, a session id mismatch, or a timeout waiting for the first response - now report `exit_reason=turn_failed` instead of `turn_ended_with_error`, which no built-in coding agent reports any more. An alert or dashboard filter on the old value must match on the error kind instead, which already drew the same distinction.

- Turn failure text is now the same across every coding agent: a turn that exits successfully having produced nothing reports `agent exited without producing output`, and a non-zero exit reports `exit code N`. An alert matching the previous `kiro` or `opencode` wording needs updating.

- `run_history.turns_completed` no longer counts a turn that ended in failure or cancellation on `opencode` and `codex`, so the column means the same thing on every coding agent. Turn counts and mean turns per run in `sortie stats` and on the dashboard drop for those two agents at this release, with no change in behavior behind the numbers.

- The multi-label state WARN, logged when an issue carries more than one configured active, terminal, or handoff label, now identifies the issue with `issue_identifier` on every forge, replacing `issue_index` on Gitea and `iid` on GitLab. GitHub now logs this WARN as well, matching Gitea and GitLab. An operator's saved log filter on the old attribute name needs updating.

- A source-control failure on GitHub or Gitea that is not a merge no longer reports the `scm_conflict_error` category. A 405 or 409 from a review read, a CI read, a label removal, or a branch delete now reports `scm_api_error`; only a rejected merge reports a conflict. An operator's alert on `scm_conflict_error` now fires on merges only.

- Release tags now carry a `v` prefix (`v1.19.0`). Every earlier version was additionally tagged under its prefixed name against the same commit, so the Go module proxy now publishes the full version list and `go install github.com/sortie-ai/sortie/cmd/sortie@v1.18.0` resolves; it previously published no versions at all, leaving the module installable only at a pseudo-version. The install scripts for macOS, Linux, and Windows take a pinned version with or without the prefix, so an existing `SORTIE_VERSION=1.18.0` or `--version 1.18.0` still selects that release.

### Migrations

- Add `tokens_measured INTEGER NOT NULL DEFAULT 1` to `run_history`; pre-migration rows read back as measured, so a run recorded before the upgrade that reported no token usage still counts as a genuine zero.

## [1.18.0] - 2026-08-09

### Added

- `sortie stats` subcommand: summarizes how past runs went and what they cost, opening the database read-only so it never blocks a running orchestrator. `--format text|json` selects the output; `--since` and `--until` bound the report by when a run finished, accepting an exact timestamp, a `YYYY-MM-DD` date, or an age such as `24h`. The report breaks runs down by outcome, by coding agent, by dispatch rule, and by prompt template, with run counts, success rate, p50/p95/mean duration, mean turns, and token totals for each. When the workflow configures `token_rates`, USD cost is derived through the same formula and renderers the dashboard uses, reported as total spend and as spend per succeeded run; without `token_rates` the report shows token counts and no cost figures rather than zeros. Against a database written by an older binary the command still works: it reports the figures that database can supply and warns which ones are missing, rather than failing outright.
  ([#274](https://github.com/sortie-ai/sortie/issues/274))
- `workspace.retention_days`: an opt-in age bound that removes a swept workspace whose latest recorded activity is older than the configured window, independently of tracker state. Off by default (`0`); the smallest permitted non-zero value is 30 days, matching the window pending-reaction recovery honors after a restart, so a workspace the bound removes is always one recovery would already treat as stale. The periodic sweep now emits one summary record per pass, whether or not it removed anything, reporting how many workspaces were excluded as in-flight, removed as terminal, removed by age, retained inside the window, retained for want of an activity record, or not yet evaluated.
  ([#706](https://github.com/sortie-ai/sortie/issues/706))
- `reactions.merge_completion`: an opt-in, default-off reaction that observes the merge of a Sortie-managed pull request, whether performed by the orchestrator, by a human, or by a forge automation rule, and transitions the linked issue to a single configured terminal state exactly once. Requires `tracker.handoff_state` and a written `tracker.terminal_states` list; `sortie validate` reports a misconfigured target state, an unset prerequisite, or a poll interval below the floor before a run begins.
  ([#707](https://github.com/sortie-ai/sortie/issues/707))

### Fixed

- `reactions.ci_failure` and `reactions.review_comments` escalation now clears only its own kind's pending entry, attempt counter, and fingerprint instead of every reaction on the issue, so an unrelated escalation no longer silently ends `reactions.merge_completion` observation (or any other sibling reaction) for that issue.
  ([#707](https://github.com/sortie-ai/sortie/issues/707))
- An issue reaching a terminal tracker state now stops all of its reaction polling immediately, including for a `sortie:review` or `sortie:fix` label-command entry, which previously kept polling the pull request's label journal for the life of the orchestrator process even after the issue closed. This applies whether or not a worker is still running for the issue, and it releases the issue for a fresh dispatch as soon as it is reopened into an active state, rather than after a pending retry happens to fire.
  ([#741](https://github.com/sortie-ai/sortie/issues/741))
- An issue moved to a state in `tracker.terminal_states` while its worker is finishing its last turn is no longer overwritten with `tracker.handoff_state`. Cancelling a running task by relabelling the issue took effect before only when a reconcile tick observed the new state ahead of the worker exit; otherwise the exit applied the handoff state from the state read at dispatch, leaving a closed, cancelled issue marked as awaiting review. Sortie now decides from the freshest state it has observed and re-reads the issue immediately before the transition, and a terminal state suppresses the handoff transition, the continuation retry, and every pending reaction for that run - so `reactions.auto_merge` can no longer merge the pull request of an issue the operator cancelled. The suppression is logged and counted on `sortie_handoff_transitions_total{result="skipped"}`; a failed pre-transition read proceeds with the handoff as before. The same applies without `tracker.handoff_state` configured, where a terminal state now ends the run instead of scheduling a continuation retry.
  ([#749](https://github.com/sortie-ai/sortie/issues/749))

### Changed

- A terminal issue whose pull request still carries a pending `sortie:review` or `sortie:fix` label-command entry is now cleaned up by the periodic workspace sweep like any other terminal issue, instead of being retained forever. This reaches every deployment on upgrade without an opt-in: previously, a pending label-command entry excluded its workspace from cleanup even after the linked issue reached a terminal tracker state; the label-command detection loop is unaffected by the change, since it reads nothing from the workspace directory.
  ([#706](https://github.com/sortie-ai/sortie/issues/706))

## [1.17.0] - 2026-08-06

### Added

- GitLab tracker adapter: set `tracker.kind: gitlab` to run Sortie against GitLab.com or a self-managed instance, with `tracker.project` the target project as a `group/project` path or numeric project ID, `tracker.api_key` a GitLab access token, and `tracker.endpoint` the instance base URL (optional; defaults to `https://gitlab.com`, and `/api/v4` is appended when absent). It runs the same autonomous workflow as the Jira, GitHub, Linear, and Gitea adapters: candidate polling, handoff transitions, lifecycle comments, and CI-failure escalation labels. State is label-driven through `active_states`, `terminal_states`, and `handoff_state`; a transition to a terminal state closes the issue and a transition back to an active state reopens it, escalation labels are attached without disturbing the issue's other labels, and a state label the project does not yet hold is created on first use. At startup the adapter checks the project and reads its label catalog, so a bad token, a wrong project, or an unreachable instance fails before the first poll. Because GitLab issues carry no priority field and Community Edition has no blocking relationship, `issue.priority` and `issue.blocked_by` are always empty in prompt templates. `tracker.query_filter` takes a GitLab issue-list query fragment (for example `assignee_username=review-bot&labels=ready`, `not[...]` negation included) to scope candidate polling to matching issues; the adapter-owned keys `state`, `issue_type`, `order_by`, `sort`, `page`, `per_page`, `pagination`, and `with_labels_details` are rejected, as is any key GitLab's issue list does not support, so a typo fails at startup instead of being silently ignored.
  ([#676](https://github.com/sortie-ai/sortie/issues/676),
  [#677](https://github.com/sortie-ai/sortie/issues/677),
  [#679](https://github.com/sortie-ai/sortie/issues/679))
- `sortie validate` GitLab adapter config validation: emits offline diagnostics for `tracker.kind: gitlab` covering `tracker.endpoint` URL shape (flagging a cleartext `http` scheme and a base URL that already ends in `/api/v4`), `tracker.project` as a `group/project` path or a numeric project ID, a `$SORTIE_GITLAB_TOKEN` environment-variable hint, `tracker.query_filter` syntax and adapter-owned keys, and empty, untrimmed, or overlapping active/terminal state labels. Errors block dispatch; warnings are advisory.
  ([#678](https://github.com/sortie-ai/sortie/issues/678))

## [1.16.1] - 2026-08-03

### Fixed

- `sortie validate` no longer reports `unknown template variable` for the reaction continuation variables (`ci_failure`, `review_comments`, `bot_review_comments`, `merge_conflict`, `label_review`, `label_fix`). A mistyped sub-field of one of them is now reported as an unknown field with the valid field list, and a reference to one of them from inside a `{{ range }}` or `{{ with }}` body is now reported as dot-context misuse.
  ([#696](https://github.com/sortie-ai/sortie/issues/696))
- `sortie validate` and startup now reject a `tracker.handoff_state` or `tracker.in_progress_state` that collides with the tracker adapter's own fallback state list when the matching workflow list is empty. Leaving `tracker.active_states` or `tracker.terminal_states` out no longer hides the collision, so a workflow that passed validation before this release can now fail: either write the list out or pick a state outside the adapter's fallback.
  ([#695](https://github.com/sortie-ai/sortie/issues/695))

## [1.16.0] - 2026-07-19

### Added

- Gitea SCM provider: Sortie's pull-request automation now runs against a self-hosted Gitea instance (Forgejo and Codeberg included), at parity with the GitHub SCM provider. Set `provider: gitea` on a `reactions.auto_merge`, `reactions.review_comments`, `reactions.bot_review`, `reactions.merge_conflicts`, `reactions.ci_failure`, or `reactions.label_commands` block to drive it through Gitea: Sortie routes human and bot review comments back into the agent session, reacts to merge conflicts, to a failing CI run on an agent's pull request (surfacing an excerpt of the first failing check when available), and to the `sortie:review` / `sortie:fix` label commands, and, with `reactions.auto_merge`, merges an approved pull request once its review decision, CI status, and mergeability satisfy the configured preconditions (sending the expected head SHA so a moved head aborts the merge rather than merging stale work) and deletes the merged branch. Auto-merge on Gitea requires the configured token's user to hold repository write access; a token that cannot push is reported at startup.
  ([#656](https://github.com/sortie-ai/sortie/issues/656),
  [#657](https://github.com/sortie-ai/sortie/issues/657),
  [#658](https://github.com/sortie-ai/sortie/issues/658))
- `sortie validate` reaction and CI feedback checks: before dispatch, `sortie validate` now reports a reaction or `ci_feedback` block that names an SCM or CI provider Sortie does not recognize, active reactions that disagree on the SCM provider, a `bot_review` `bot_usernames` allowlist that is not a list of names, and an `auto_merge` `strategy` that is not `merge`, `squash`, or `rebase`. These faults block dispatch, and apply to every SCM provider including the new Gitea one.
  ([#659](https://github.com/sortie-ai/sortie/issues/659))

## [1.15.0] - 2026-07-16

### Added

- Gitea tracker adapter: set `tracker.kind: gitea` to run Sortie against a self-hosted Gitea instance (Forgejo and Codeberg included), with `tracker.endpoint` the instance URL (required; there is no default host), `tracker.api_key` a Gitea access token, and `tracker.project` the target `owner/repo`. It runs the same autonomous workflow as the Jira, GitHub, and Linear adapters: candidate polling, handoff transitions, lifecycle comments, and CI-failure escalation labels. State is label-driven through `active_states`, `terminal_states`, and `handoff_state`; a terminal transition closes the issue and an active transition reopens it, and any missing state or escalation label is created in the repository on demand. `tracker.query_filter` takes a Gitea issue-list query fragment (for example `assigned_by=review-bot&labels=ready`) to scope candidate polling to matching issues; the adapter-owned keys `state`, `type`, `page`, and `limit` are rejected.
  ([#629](https://github.com/sortie-ai/sortie/issues/629),
  [#630](https://github.com/sortie-ai/sortie/issues/630),
  [#632](https://github.com/sortie-ai/sortie/issues/632))
- `sortie validate` Gitea adapter config validation: emits offline diagnostics for `tracker.kind: gitea` covering `tracker.endpoint` presence and URL shape (required for a self-hosted instance, which has no default host to fall back on), `tracker.project` as `owner/repo`, a `$SORTIE_GITEA_TOKEN` environment-variable hint, empty state labels, and active/terminal state overlap. Errors block dispatch; warnings are advisory.
  ([#631](https://github.com/sortie-ai/sortie/issues/631))

## [1.14.1] - 2026-07-13

### Fixed

- Failing lifecycle hooks (`after_create`, `before_run`, `after_run`, `before_remove`) now log their captured stdout and stderr in a `hook_output` attribute on the failure WARN record, so the output is visible at the default log level without enabling debug; previously the output was discarded and a failed hook, such as a `git clone` in `after_create`, could not be diagnosed from the logs even at `--log-level debug`. A hook that succeeds while printing output logs it at debug level on a `hook completed` record. `hook_output` keeps the last 8 KiB of output and starts with a truncation marker when longer.
  ([#643](https://github.com/sortie-ai/sortie/issues/643))

## [1.14.0] - 2026-07-11

### Added

- Bot-review reaction kind: review-bot comments (linters, static analyzers, security scanners, and AI reviewers) on a Sortie-created pull request are now detected and routed back into the agent session as continuation turns, separately from human review comments. Configure it with a `reactions.bot_review` block in WORKFLOW.md, where `provider` activates the kind, `bot_usernames` allowlists bot logins, and `max_continuation_turns`, `poll_interval_ms`, and `escalation` tune the retry budget, poll cadence, and handoff. A comment is classified as bot-authored by its platform author type or the allowlist, never by its content; bot comments dispatch immediately with no debounce window and own an independent retry budget, fingerprint, and escalation, so the bot-review and human-review kinds never interfere on the same pull request.
  ([#415](https://github.com/sortie-ai/sortie/issues/415))

- Merge-conflict reaction kind: the orchestrator now polls mergeability of each open Sortie-managed pull request per reconcile cycle and, on a no-conflict-to-conflict transition, dispatches a single continuation turn that rebases the PR branch onto its base and resolves the conflicts on the existing workspace. Configure it with a `reactions.merge_conflicts` block in WORKFLOW.md, where `provider` activates the kind and `max_retries`, `poll_interval_ms`, and `escalation` tune the retry budget, poll cadence, and handoff; the retry budget defaults lower than other reaction kinds because conflict resolution rarely succeeds on retry. Tracking is episodic: resolving a conflict resets the budget, so a later independent conflict gets a fresh attempt rather than immediate escalation.
  ([#416](https://github.com/sortie-ai/sortie/issues/416))

- PR label commands: apply a label to a Sortie-managed pull request to trigger an agent action on it. Two commands share a `reactions.label_commands` block in WORKFLOW.md. Applying `sortie:review` (the `review_label`) runs a read-only session that posts review comments and changes no code; applying `sortie:fix` (the `fix_label`) runs a session that checks out the PR branch, addresses the outstanding review comments, pushes the fixes, and posts a summary comment. `provider` activates the feature (for example `provider: github`); both labels default to their `sortie:` names and are active once `provider` is set, so disable either command by setting its label to `""`. `poll_interval_ms` (default 60000, minimum 30000) sets how often the labels are checked. Sortie removes the label once it accepts the command, so re-applying it after the run finishes starts a new one. The operator creates the labels (Sortie never creates them) and adds the matching `{{ if .label_review }}` or `{{ if .label_fix }}` branch to the prompt template.
  ([#584](https://github.com/sortie-ai/sortie/issues/584),
  [#585](https://github.com/sortie-ai/sortie/issues/585))

### Changed

- Homebrew installs now use `brew install --cask sortie-ai/tap/sortie`. The tap distributes a Homebrew cask covering both macOS and Linux, replacing the previous formula.
  ([#613](https://github.com/sortie-ai/sortie/issues/613))

## [1.13.0] - 2026-06-15

### Added

- Linear tracker adapter: configure with `tracker.kind: linear` and `tracker.project` set to a Linear team key (the prefix in identifiers such as `ABC-123`). The adapter speaks Linear's GraphQL API over a single endpoint and authenticates with a personal API key, validating the key against the workspace at construction time. It implements the full `TrackerAdapter` interface: cursor-paginated candidate fetch, issue and comment retrieval, and state reconciliation on the read path; `TransitionIssue`, `CommentIssue`, and `AddLabel` on the write path, so a Linear-backed deployment performs handoff transitions, posts lifecycle comments, and attaches escalation labels on par with the Jira and GitHub adapters. Workflow states are mapped by display name, matched case-insensitively and verified against the team at startup, rather than by Linear's immutable state `type`. `tracker.query_filter` accepts a Linear `IssueFilter` JSON fragment merged with the adapter-owned team and state constraints; a top-level `team` or `state` key is reserved and rejected. Linear returns application errors inside HTTP 200 bodies, so the adapter classifies the response body before any HTTP-status check; the request rate limit is read from response headers rather than hardcoded. Ships with an `examples/WORKFLOW.linear.md` sample workflow.
  ([#237](https://github.com/sortie-ai/sortie/issues/237),
  [#589](https://github.com/sortie-ai/sortie/issues/589),
  [#599](https://github.com/sortie-ai/sortie/issues/599),
  [#593](https://github.com/sortie-ai/sortie/issues/593))
- `sortie validate` Linear adapter config validation: emits offline diagnostics for `tracker.kind: linear` covering `tracker.project` as a Linear team key, a `$SORTIE_LINEAR_API_KEY` environment-variable hint, empty state labels, and active/terminal state overlap, matching the checks already provided for the Jira and GitHub adapters. Errors block dispatch; warnings are advisory.
  ([#590](https://github.com/sortie-ai/sortie/issues/590))

## [1.12.0] - 2026-06-12

### Added

- `cost_budget` agent tool with per-issue token budget enforcement: a new Tier 1 MCP tool reports cumulative token spend and remaining budget for the current issue so an agent can adjust strategy - skip expensive work, return a partial result, or hand off - before hitting a ceiling. It reads cumulative totals from `run_history` in read-only mode and returns the standard `{"success": true, "data": ...}` envelope. A companion hard ceiling, the new optional `agent.max_tokens` field (sibling to `agent.max_sessions`, default `0` for unlimited), blocks dispatch at preflight once an issue's cumulative token spend is exhausted; when the session and token budgets are exceeded on the same evaluation, the token reason takes precedence in the recorded budget-exhaustion state. `cost_budget` calls are counted on `sortie_tool_calls_total`.
  ([#240](https://github.com/sortie-ai/sortie/issues/240))
- `notify_operator` agent tool: a new Tier 2 MCP tool lets an agent send real-time notifications to operator-configured channels during a session - to escalate a decision, report progress on a long-running task, or flag a blocker - without terminating the session. Version 1 ships Slack and generic-webhook backends, configured under a new optional top-level `notifications` block in `WORKFLOW.md`, with per-session volume bounded by `max_per_session`. Backend secrets must use the `$SORTIE_`-prefixed environment indirection or they stay invisible to the sidecar process. Envelope fields (issue, session, attempt, agent kind) are injected by the orchestrator and cannot be forged by the agent, and error paths never echo the endpoint URL or payload. Registration is all-or-nothing: an invalid backend config fails sidecar startup rather than partially registering, so the prompt advertisement and `tools/list` always agree. When no backend is configured the tool is not registered.
  ([#242](https://github.com/sortie-ai/sortie/issues/242))
- Jira adapter: Jira Server and Data Center support via a new optional `tracker.api_version` field. The default `"3"` targets Jira Cloud (REST v3) and leaves existing configurations unchanged; `"2"` targets Server / Data Center (REST v2), switching to `/rest/api/2` endpoints, offset-based search pagination, and raw issue and comment bodies in Jira wiki markup (the v3 ADF-to-text flattening does not run on v2, so descriptions reach prompts as markup rather than plain text). On v2 the `api_key` shape selects authentication: a colon-free value is sent as a Personal Access Token (`Authorization: Bearer`), while a `user:password` value uses HTTP Basic; Cloud v3 continues to use Basic `email:token`. Comment creation posts a raw `{"body": ...}` payload on v2 instead of an ADF document. A construction-time guard rejects inconsistent configuration at startup: a Cloud (`*.atlassian.net`) endpoint combined with `api_version: 2`, or an endpoint that is not a URL with a scheme and host; it also warns when a self-hosted endpoint is left on the default v3. A bare YAML integer (`api_version: 2`) is coerced rather than treated as absent, though `sortie validate` still advises quoting it.
  ([#549](https://github.com/sortie-ai/sortie/issues/549))

### Changed

- Agent tools: the built-in tools now share one uniform result envelope - `{"success": true, "data": <payload>}` on success and `{"success": false, "error": {"kind": "...", "message": "..."}}` on a domain failure. For operators upgrading, this changes the result shape of the two pre-existing Tier 1 tools: `sortie_status` and `workspace_history` previously returned a bare success object and a flat `{"error": "message"}` failure, and now nest their payload under `data` and report failures with a closed `error.kind` (`state_unavailable` / `state_malformed` for `sortie_status`, `query_failed` for `workspace_history`). `tracker_api`'s output is unchanged, and the new `cost_budget` and `notify_operator` tools adopt the envelope natively. Agent prompts or downstream consumers that parsed the previous bare or flat shapes must now read the payload under `data` and read failures as `error.kind` and `error.message`.
  ([#567](https://github.com/sortie-ai/sortie/issues/567))

### Fixed

- OpenCode adapter: restore the actionable "model not found" diagnostic on invalid-model turns. OpenCode 1.16.0 replaced its per-run unknown-model error with a generic masked server error, so a turn configured with a model absent from the catalog failed with no actionable detail. The adapter now detects the masked placeholder, queries `opencode models`, and emits a "model not found" turn failure when the configured model is missing - including over SSH, reusing the existing remote-command path.
  ([#562](https://github.com/sortie-ai/sortie/issues/562))
- Agent tool advertisement: the first-turn prompt now lists the same tools the MCP server serves for the session. Previously the prompt advertised only `tracker_api` while the sidecar also served the Tier 1 `sortie_status` and `workspace_history` tools, so an agent that relied on the prompt for tool discovery was never told those tools existed. The orchestrator worker and the MCP sidecar now build the session tool set through a single shared path, keeping the advertised set and the MCP `tools/list` response identical.
  ([#565](https://github.com/sortie-ai/sortie/issues/565))
- Windows: workspace hook cleanup no longer fails with a sharing violation when a hook spawns child processes. `TerminateJobObject` and `KILL_ON_JOB_CLOSE` can return before dying descendants release their handles, so a child still holding the hook working directory open made the caller's cleanup fail. `RunHook` now terminates any survivors and polls the Job Object until its active-process count reaches zero (2-second cap) before returning. ([PR #575](https://github.com/sortie-ai/sortie/pull/575))

### Migrations

- Add token-accounting columns (`input_tokens`, `output_tokens`, `total_tokens`, `cache_read_tokens`) to `run_history` as `NOT NULL DEFAULT 0`; pre-migration rows read back as zero.

## [1.11.0] - 2026-05-29

### Added

- Kiro CLI agent adapter: configure with `agent.kind: kiro` for autonomous issue-to-code workflows using the Kiro CLI via `kiro-cli chat --no-interactive`, following the subprocess-per-turn model of the `claude-code` and `copilot-cli` adapters. Kiro headless mode emits no structured event stream and no token counts, so turn outcome is classified from process exit status and stderr: the `▸ Credits:` cost trailer marks success, an `Authentication failed.` line on a bare exit 0 marks failure, and signal exits map to cancellation. `StartSession` requires `KIRO_API_KEY` and validates it up front to avoid the silent device-login hang an invalid key would otherwise trigger. The model is pinned per turn with `--model`, continuation turns resume the workspace conversation with `--resume`, and a `kiro` passthrough config block exposes the model selector, the tool-trust mode (`--trust-tools` / `--trust-all-tools`), and an optional `--agent` selector. Because the headless path reports no tokens, only time-based budget enforcement applies and no `token_usage` events are emitted; MCP tool injection is unavailable on the `KIRO_API_KEY` path. `sortie validate` accepts `agent.kind: kiro` and flags unknown `kiro` subkeys. Ships with a companion `examples/docker/kiro.Dockerfile` (a glibc Debian base, since `kiro-cli` is dynamically linked) and an `examples/WORKFLOW.kiro.md` sample workflow.
  ([#515](https://github.com/sortie-ai/sortie/issues/515),
  [#517](https://github.com/sortie-ai/sortie/issues/517))
- `install.ps1` PowerShell installer for Windows: install with the one-liner `irm 'https://get.sortie-ai.com/install.ps1' | iex`, mirroring the POSIX `install.sh`. Detects architecture, resolves the release tag (honoring `SORTIE_VERSION` when set), downloads the matching `sortie_<version>_windows_<arch>.zip`, verifies its SHA-256 against `checksums.txt` (skippable with `SORTIE_NO_VERIFY=1`), installs to `%LOCALAPPDATA%\Programs\sortie` by default (override with `SORTIE_INSTALL_DIR`), and appends the install directory to the User-scope `PATH`. Compatible with Windows PowerShell 5.1 and PowerShell 7+, depends only on built-in cmdlets, and forces TLS 1.2.
  ([#541](https://github.com/sortie-ai/sortie/issues/541))
- Authenticode-signed Windows binaries: the release pipeline now signs Windows `.exe` artifacts via SignPath before they are archived, so downloaded binaries are no longer blocked by Microsoft SmartScreen or Smart App Control. Signing runs as a GoReleaser post-build hook and is a no-op for local, snapshot, and pull-request builds. ([PR #548](https://github.com/sortie-ai/sortie/pull/548))

## [1.10.0] - 2026-05-27

### Added

- Auto-merge reaction for Sortie-created PRs: a new opt-in `reactions.auto_merge` block in `WORKFLOW.md` instructs the orchestrator to merge an agent-created pull request directly through the SCM adapter once review decision, CI conclusion, draft state, and mergeability all satisfy the configured preconditions. The reconcile loop polls every `poll_interval_ms` (default 60 s, minimum 30 s), calls `MergePR` with the expected head SHA to close the TOCTOU window, and treats an "already merged" 409 response as success. Merge strategy (`squash` default, also `merge` or `rebase`), `require_ci` (default `true`), `delete_branch` (default `true`), and the standard `max_retries` / `escalation` / `escalation_label` fields are configurable. At startup the orchestrator runs a one-shot scope preflight against the SCM provider; an auth-class failure sets a sticky `auto_merge_preflight_failed` flag that disables merge attempts for the process lifetime, while a transport-class failure schedules a single retry after 5 minutes. `reactions.review_comments` and `reactions.auto_merge` must declare the same SCM provider; a mismatch or an unknown provider fails startup. Workflows without an `auto_merge` block are unaffected. The `SCMAdapter` interface gains five write methods (`GetReviewDecision`, `GetCIStatus`, `GetMergeability`, `MergePR`, `DeleteBranch`) and a new `ErrSCMConflict` error kind; see [ADR-0012](https://github.com/sortie-ai/sortie/blob/main/docs/decisions/0012-auto-merge-reaction.md).
  ([#417](https://github.com/sortie-ai/sortie/issues/417))
- Extension `$VAR` resolution: every string leaf inside top-level front matter keys outside the core schema (for example `github.api_key`, `worker.ssh_hosts[0]`, `server.host`) now resolves `$VAR` and `${VAR}` environment indirection in a single pass during `NewServiceConfig`, after `SORTIE_*` overrides are applied. Nested maps and lists are traversed recursively; non-string leaves (integers, booleans, floats, timestamps, nil) are returned unchanged. `sortie validate` now emits a new advisory `unresolved_extension_var` warning naming the field path and the unset variable name when a referenced variable is absent from the process environment; the variable's resolved value never appears in any warning, log, or error. Exit code remains 0 and `valid` remains `true` when only this advisory warning is present. Operators of cross-platform setups (for example a Jira tracker paired with a GitHub SCM adapter) may now reference secrets such as `$SORTIE_GITHUB_TOKEN` directly inside the adapter extension block without an external `envsubst` step.
  ([#512](https://github.com/sortie-ai/sortie/issues/512))
- Dispatch rule routing: a new optional `dispatch:` block in `WORKFLOW.md` front matter routes each issue to a specific agent kind and prompt template based on issue metadata. Rules match first-wins on `labels`, `issue_type`, `priority`, `identifier`, and `assignee` (AND across keys, OR within a key), with optional `dispatch.default` and a final fallback to the workflow-wide `agent.kind` and body template. Per-rule templates live as Markdown files under the workflow tree and must not carry their own front matter; absolute paths, `~` expansion, and symlink targets that escape the tree are rejected at load time. `sortie validate` reports unknown agent kinds, unreachable catch-all rules, duplicate names, malformed globs and priority predicates, and missing or out-of-tree templates before dispatch. The resolved `(agent_kind, template_id, rule_name)` is frozen at first dispatch and reused across every retry and reaction continuation. Routing outcomes are exposed via the `sortie_dispatch_rule_match_total{layer,rule}` Prometheus counter and new `dispatched_by_rule` / `dispatched_by_default` / `dispatched_by_fallback` fields on the `tick completed` log line. Workflows without a `dispatch:` section are unaffected.
  ([#435](https://github.com/sortie-ai/sortie/issues/435))

### Fixed

- Orchestrator: CI-failure and review-comment retries now continue from the configured `tracker.handoff_state` instead of being dropped when the issue is no longer in an active state. Fresh dispatch remains limited to active states.
  ([#513](https://github.com/sortie-ai/sortie/issues/513))

### Migrations

- Add `rule_name`, `template_id`, and `agent_kind` to `retry_entries` and `rule_name`, `template_id` to `run_history`. Existing rows read back as empty strings and are treated as legacy fallback dispatches.

## [1.9.1] - 2026-05-14

### Fixed

- Orchestrator: CI and PR review pending reactions are now enqueued when `tracker.handoff_state` is configured. Previously, a successful handoff released the claim before `HandleWorkerExit` checked reaction eligibility, so the reconcile loop had no entry to poll - post-run CI failures and review comments on agent-created PRs went unobserved and no continuation turn was dispatched. Eligibility now derives from the exit-time claim state and the handoff path; blocked soft stops remain ineligible and existing review-reaction idempotency is preserved.
  ([#506](https://github.com/sortie-ai/sortie/issues/506))
- Orchestrator: handoff-stage pending review and CI reactions are now reconstructed on startup. `state.PendingReactions` is a runtime-only map, so a restart after a successful handoff previously left the issue with no pending review entry - the tracker issue was no longer active, the dispatch loop did not rediscover it, and human review comments on agent-created PRs went unobserved until an operator manually re-engaged the issue. Startup now rebuilds eligible review and CI pending entries from `run_history`, tracker state, and `.sortie/scm.json`, bounded to the most recent 200 unique issues completed within the last 30 days and gated by a single batched `FetchIssueStatesByIDs` call. Stale candidates age out via a new optional `pushed_at` field in `.sortie/scm.json` (falling back to `run_history.completed_at` when absent), and existing `reaction_fingerprints` continue to suppress duplicate review-fix dispatches.
  ([#507](https://github.com/sortie-ai/sortie/issues/507))

## [1.9.0] - 2026-04-26

### Added

- OpenCode CLI agent adapter: configure with `agent.kind: opencode` for autonomous issue-to-code workflows using the OpenCode CLI via `opencode run --format json`. Supports fork-per-turn execution, JSON event normalization, SSH remote dispatch, permission policy synthesis, token accounting, and companion deployment examples via `examples/docker/opencode.Dockerfile` and `examples/WORKFLOW.opencode.md`.
  ([#476](https://github.com/sortie-ai/sortie/issues/476),
  [#478](https://github.com/sortie-ai/sortie/issues/478),
  [#479](https://github.com/sortie-ai/sortie/issues/479))

### Fixed

- SSH worker command assembly: multi-token remote commands are now appended verbatim instead of shell-quoted as a single word, so remote agent launches such as `codex app-server` and other pre-formed shell fragments no longer fail with `command not found`.
  ([#493](https://github.com/sortie-ai/sortie/issues/493))
- GitHub and Jira tracker adapters no longer return partially populated issues, slices, or state maps when tracked fetch operations fail; the nil-on-error contract is preserved for issue detail and state lookups. ([PR #496](https://github.com/sortie-ai/sortie/pull/496))

## [1.8.0] - 2026-04-17

### Added

- Codex CLI agent adapter: configure with `agent.kind: codex` for autonomous issue-to-code workflows using OpenAI Codex CLI via the `codex app-server` JSON-RPC 2.0 protocol. Supports the same structured lifecycle as Claude Code and Copilot CLI adapters - event normalization, token tracking, timeout enforcement, graceful SIGTERM→SIGKILL shutdown, and session resume via `ResumeSessionID`. Tool calls are serialized through a channel to prevent concurrent stdin corruption. Handshake reads are cancellable via context, preventing stalled subprocesses from hanging the worker indefinitely.
  ([#238](https://github.com/sortie-ai/sortie/issues/238))

## [1.7.1] - 2026-04-15

### Changed

- CLI: `--version` now outputs a single diagnostic line including commit SHA, build date, Go version, and OS/architecture - e.g. `sortie 1.7.0 (commit: a1b2c3d, built: 2026-04-15, go1.26.1, linux/amd64)`. The previous GNU-style copyright/warranty block is removed. Build tooling (`Makefile`, `Dockerfile`, `.goreleaser.yaml`, and the release workflow) now injects `Commit` and `Date` via `-ldflags` at all build sites.

### Fixed

- Orchestrator: `sortie_ci_escalations_total` over-counted during CI escalation. `escalateCIFailure` incremented the metric unconditionally before calling the tracker API, then incremented again on error - producing two increments for one failed operation. It also incremented when `TrackerAdapter` was nil, recording a phantom escalation that was never performed. Both defects are fixed; the metric now increments exactly once per operation outcome, matching the pattern in `escalateReviewFailure`.
  ([#449](https://github.com/sortie-ai/sortie/issues/449))

## [1.7.0] - 2026-04-13

### Added

- Cross-retry session resume: continuation retries now propagate the session ID from the exiting worker through the retry entry so the next worker can resume the agent conversation instead of starting a fresh session. The session ID is persisted to SQLite and restored on startup recovery.
  ([#207](https://github.com/sortie-ai/sortie/issues/207))
- Token usage cost estimation on the dashboard and JSON API: operators configure per-adapter token rates in WORKFLOW.md front matter (`token_rates` block); the dashboard surfaces per-session and aggregate USD cost estimates computed from running sessions. The JSON API includes `active_estimated_cost_usd` when token rates are configured.
  ([#436](https://github.com/sortie-ai/sortie/issues/436))
- Dashboard accordion tables: Running Sessions, Retry Queue, and Run History tables use an expand/collapse accordion pattern. Primary status columns are visible at a glance; secondary detail expands on click. Expansion state survives the 5-second auto-refresh via sessionStorage.
  ([#432](https://github.com/sortie-ai/sortie/issues/432),
  [#444](https://github.com/sortie-ai/sortie/issues/444))
- `StderrCollector` buffer hardening: agent stderr collection now uses a 10 MiB scanner buffer cap and a head/tail ring-buffer retention strategy with a configurable byte budget, preventing silent line truncation and unbounded memory growth during long agent turns.
  ([#387](https://github.com/sortie-ai/sortie/issues/387))

### Changed

- Retry timer tracker validation: `HandleRetryTimer` now calls `FetchIssueByID` instead of scanning all candidate issues via `FetchCandidateIssues`, reducing each retry timer fire from O(pages) tracker API calls to exactly one.
  ([#206](https://github.com/sortie-ai/sortie/issues/206))

### Migrations

- Add nullable `session_id TEXT` column to `retry_entries`

## [1.6.1] - 2026-04-11

### Added

- Runtime terminal workspace sweep: workspace directories for issues that reach a terminal tracker state after their worker has exited are now cleaned up periodically by the event loop. This closes the gap between the startup sweep and in-flight reconciliation, preventing unbounded disk accumulation on long-running instances.
  ([#428](https://github.com/sortie-ai/sortie/issues/428))

### Fixed

- Orchestrator: `needs-human-review` soft-stop now correctly triggers the handoff transition. Previously, the `SoftStop` branch in `HandleWorkerExit` matched all soft-stop reasons before the handoff case was reached, leaving the issue active and causing an infinite re-dispatch loop.
  ([#426](https://github.com/sortie-ai/sortie/issues/426))

## [1.6.0] - 2026-04-10

### Added

- Self-review loop before PR creation: the orchestrator generates a workspace diff, executes configurable verification commands (tests, linters), assembles a structured review prompt, and iterates with the agent up to a configurable cap before proceeding. Opt-in via the `self_review:` block in WORKFLOW.md front matter (`max_iterations`, `verify_commands`, `diff_max_bytes`).
  ([#312](https://github.com/sortie-ai/sortie/issues/312))
- PR review comment routing: when a reviewer requests changes on an agent-created PR, the orchestrator detects `CHANGES_REQUESTED` reviews, extracts the review comments, and dispatches a continuation turn so the agent can address feedback automatically. Configurable via `reactions.review_comments` in WORKFLOW.md (`max_retries`, `debounce_ms`, `escalation`, `escalation_label`). Includes `SCMAdapter` domain interface for PR and review operations with a GitHub Checks/Reviews API implementation.
  ([#305](https://github.com/sortie-ai/sortie/issues/305))
- Unified `reactions` config block in WORKFLOW.md for event-driven continuation triggers. `reactions.ci_failure` replaces the top-level `ci_feedback` key (which remains supported for backward compatibility). Each reaction type shares `provider`, `max_retries`, `escalation`, and `escalation_label` fields.
  ([#418](https://github.com/sortie-ai/sortie/issues/418))
- Windows process lifecycle support for agent adapters and workspace hooks. Agent subprocesses are now placed in Windows Job Objects with `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`, enabling full process tree cleanup on timeout or cancellation. Graceful shutdown sends `CTRL_BREAK_EVENT` to the process group; force-terminate uses `TerminateJobObject`. Workspace hooks execute via `cmd.exe /C` on Windows with their own Job Object for timeout enforcement. The `procutil` package exposes cross-platform functions - `SignalGraceful`, `AssignProcess`, `CleanupProcess`, `SetProcessGroup`, `KillProcessGroup` - and `WasSignaled` is now platform-aware. Adapters no longer reference `syscall.SIGTERM` directly.
  ([#390](https://github.com/sortie-ai/sortie/issues/390),
  [#391](https://github.com/sortie-ai/sortie/issues/391))

### Changed

- CI pending backoff base now derives from the operator-configured `poll_interval` instead of a hardcoded 10 s default. A 30 s poll interval produces a `(60 s, 120 s, 240 s, 300 s…)` backoff schedule. Falls back to 10 s when `poll_interval` is zero or negative.
  ([#385](https://github.com/sortie-ai/sortie/issues/385))

### Deprecated

- `ci_feedback` top-level config key in WORKFLOW.md. Use `reactions.ci_failure` instead. The legacy key continues to work; when both are present, `reactions.ci_failure` takes precedence.
  ([#418](https://github.com/sortie-ai/sortie/issues/418))

### Fixed

- Workflow Manager continued using the pre-reconfiguration logger after `logging.level` was applied from WORKFLOW.md extensions, causing reload diagnostics to use the wrong log level. The Manager now updates its logger after every reconfiguration.
  ([#394](https://github.com/sortie-ai/sortie/issues/394))
- Reaction dispatch fingerprinting: `MarkReactionDispatched` was called at schedule time rather than actual dispatch time. If the process restarted between scheduling and dispatch, the fingerprint was permanently marked dispatched while the retry entry was lost, silencing future CI-fix reactions for that SHA.
  ([#420](https://github.com/sortie-ai/sortie/issues/420))
- Config: non-string YAML values in `reactions` fields (`provider`, `escalation`, `escalation_label`) now produce a `ConfigError` instead of silently coercing to an empty string.
  ([#423](https://github.com/sortie-ai/sortie/issues/423))
- `install.sh`: detect Rosetta 2 on macOS and prefer the native `arm64` binary over `amd64`.
  ([#391](https://github.com/sortie-ai/sortie/issues/391))

### Migrations

- Add nullable `review_metadata TEXT` column to `run_history`
- Add `reaction_fingerprints` table for cross-restart reaction deduplication

## [1.5.1] - 2026-04-08

### Added

- GNU-style CLI help output with grouped sections, column-aligned descriptions, usage examples, and a "Learn more" link. Short aliases `-h` (help) and `-V` (version) are now recognized. Help text prints to stdout instead of stderr. Covers all three commands: `sortie`, `sortie validate`, `sortie mcp-server`.
  ([#398](https://github.com/sortie-ai/sortie/issues/398))

### Fixed

- Copilot CLI adapter: prefix `--additional-mcp-config` file paths with `@` to match the documented Copilot CLI syntax. Bare file paths worked in Copilot CLI ≤1.0.18 via an undocumented fallback that was removed in v1.0.21, causing `Invalid JSON in --additional-mcp-config` on every turn. Operator-provided `copilot-cli.mcp_config` values are now auto-detected: inline JSON is passed unchanged, `@`-prefixed paths are preserved, and bare file paths receive the `@` prefix automatically.
  ([#404](https://github.com/sortie-ai/sortie/issues/404))
- Agent adapters: reclassify exit-code-0 turns with zero output tokens and no `result` event as `turn_failed` instead of `turn_completed`. Previously, when an agent subprocess crashed immediately (e.g., MCP config parse error) but exited 0, all turns were counted as successful, causing the orchestrator to exhaust `max_turns` and trigger a false-positive handoff transition. Failed turns now retry with exponential backoff. Applies to both Claude Code and Copilot CLI adapters.
  ([#404](https://github.com/sortie-ai/sortie/issues/404))

## [1.5.0] - 2026-04-07

### Added

- Always-on HTTP server with default port 7678 (mnemonic: SORT on T9). The server now starts unconditionally; the `--port` flag overrides the default but no longer acts as an activation trigger. Pass `--port=0` to disable. Prometheus metrics, health probes, and dashboard are available out of the box without flags.
- `--host` CLI flag and `server.host` workflow config field for configurable bind address. Default `127.0.0.1`; container deployments override with `--host 0.0.0.0`. Resolution order: CLI flag > config > default.
- `--log-format` CLI flag with values `text` (default) and `json`. JSON format emits one JSON object per log line with `time`, `level`, `msg`, and structured fields (`issue_id`, `session_id`, etc.) for integration with Loki, Datadog, CloudWatch, and ELK.
- Dockerfile: multi-stage build producing a distroless container image with only `/usr/bin/sortie`. Users consume via `COPY --from=ghcr.io/sortie-ai/sortie:latest /usr/bin/sortie /usr/bin/sortie` in their own Dockerfile. Build flags match `.goreleaser.yaml`: `CGO_ENABLED=0`, `-trimpath`, `-s -w`, tags `osusergo,netgo`.
- `.dockerignore` excluding build artifacts, `.git`, test fixtures, and documentation.
- Agent-specific example Dockerfiles: [`docker/claude-code.Dockerfile`](https://github.com/sortie-ai/sortie/blob/1.5.0/examples/docker/claude-code.Dockerfile) and [`docker/copilot.Dockerfile`](https://github.com/sortie-ai/sortie/blob/1.5.0/examples/docker/copilot.Dockerfile) with non-root user, health checks, and volume mounts.
- Kubernetes deployment examples: [`k8s/deployment.yaml`](https://github.com/sortie-ai/sortie/blob/1.5.0/examples/k8s/deployment.yaml) (Recreate strategy, liveness/readiness probes on `/livez` and `/readyz`), [`k8s/configmap.yaml`](https://github.com/sortie-ai/sortie/blob/1.5.0/examples/k8s/configmap.yaml), [`k8s/service.yaml`](https://github.com/sortie-ai/sortie/blob/1.5.0/examples/k8s/service.yaml), [`k8s/pvc.yaml`](https://github.com/sortie-ai/sortie/blob/1.5.0/examples/k8s/pvc.yaml).
- Grafana dashboard template at [`grafana-dashboard.json`](https://github.com/sortie-ai/sortie/blob/1.5.0/examples/grafana-dashboard.json) covering all 22 Prometheus metrics. Panels for `dispatch_transitions_total`, `tracker_comments_total`, `ci_status_checks_total`, and `ci_escalations_total` added in dedicated CI Feedback and Integration rows. Uses `__inputs`/`DS_PROMETHEUS` pattern for portable data source selection.

### Fixed

- Agent stderr is now surfaced at WARN level when a turn fails instead of DEBUG. Both Claude Code and Copilot CLI adapters buffer stderr during a turn and log at WARN on non-zero exit, making startup rejections (e.g., `--dangerously-skip-permissions` under root) visible at default log level. Successful turns continue to log stderr at DEBUG.

## [1.4.0] - 2026-04-04

### Added

- CI feedback loop: when a CI pipeline fails on an agent-created branch, the orchestrator detects the failure, injects the CI failure logs into the next agent turn, and dispatches a continuation session so the agent can diagnose and fix the issue automatically. Controlled by a new `ci_feedback` config section in `WORKFLOW.md` (`kind`, `max_retries`, `max_log_lines`, `escalation`). Feature activation follows kind-based convention: present `ci_feedback.kind` enables, absent disables.
- `CIStatusProvider` domain interface: adapter contract for fetching CI check status from an SCM platform. Returns structured `CIResult` with overall status (pending/passing/failing), individual check runs, and an optional log excerpt from the first failing check.
- GitHub `CIStatusProvider` implementation via the Checks API: fetches check runs for a git ref, computes aggregate status, and retrieves truncated log output from the first failing GitHub Actions job. Log fetching is controlled by `max_log_lines` (0 disables). ANSI escape sequences are stripped from log output.
- CI failure escalation: when `ci_feedback.max_retries` is exceeded, the orchestrator applies a configurable escalation action -- add a label (default `needs-human`) or post a comment on the issue.
- Exponential backoff for CI pending re-enqueue: `reconcileCIStatus` now applies `base * 2^attempts` backoff (capped at 5 minutes) when CI checks remain pending or on transient API errors, reducing GitHub Checks API request volume from ~120 to ~15 per 20-minute CI run per issue. Stale pending entries expire after a 30-minute TTL.
- `TrackerOpsWg` shutdown drain: fire-and-forget tracker API goroutines (comment posting, label adding) are now tracked by a dedicated `sync.WaitGroup` and drained during graceful shutdown with a 35-second timeout, preventing orphaned goroutines on process exit.
- Automatic credential merging: when `ci_feedback.kind` matches `tracker.kind`, the orchestrator merges tracker credentials (`api_key`, `project`, `endpoint`) into the CI provider adapter config at startup, eliminating the need to duplicate credentials in a pass-through block.

## [1.3.0] - 2026-04-03

### Added

- MCP tool execution channel: agents can now call registered tools at runtime via the Model Context Protocol. The worker generates `.sortie/mcp.json` per session and passes it to the agent runtime via `--mcp-config` (Claude Code) or `--additional-mcp-config` (Copilot CLI). The agent runtime spawns `sortie mcp-server` as a stdio sidecar; the orchestrator does not manage the sidecar lifecycle.
- `sortie mcp-server` subcommand: MCP stdio JSON-RPC server that exposes registered `AgentTool` implementations via `tools/list` and `tools/call`. Constructs its own `TrackerAdapter` and `ToolRegistry` by re-reading WORKFLOW.md from an absolute path passed via `--workflow`.
- `sortie_status` MCP tool (Tier 1): returns live session runtime metadata -- current turn number, remaining turns, attempt number, session duration, and cumulative token usage. Reads from `.sortie/state.json`, a worker-written file updated at session start, each turn start, and on token usage events.
- `workspace_history` MCP tool (Tier 1): returns up to 10 most recent completed run attempts for the current issue from the `run_history` SQLite table. Opens the database in read-only mode (`?mode=ro`). Non-fatal on database open failure -- the MCP server continues with other tools available.
- Agent-to-orchestrator file protocol: agents can write `blocked` or `needs-human-review` to `.sortie/status` to suppress continuation retries. The orchestrator reads the file after each turn and before the tracker state refresh. Absent, unrecognized, or unreadable files degrade to normal behavior. Symlinks on either path component are rejected via `Lstat`.
- `RuntimeStatusSuffix` auto-injection: the orchestrator appends A2O protocol instructions to the first-turn prompt so agents know how to signal blocked status without workflow author intervention. Continuation turns omit the suffix.
- Soft-stop exit path in `HandleWorkerExit`: when the worker exits with a recognized status file signal, the orchestrator releases the claim and suppresses continuation retry. The issue re-dispatches only on tracker state change.
- Operator MCP config merging: if `mcp_config` is set in WORKFLOW.md, the worker merges the operator's config with the `sortie-tools` entry. Name collision on `sortie-tools` is a validation error.

### Documentation

- Agent-to-orchestrator file protocol specification (`docs/agent-to-orchestrator-protocol.md`): 9-section normative document covering file format, recognized values, read timing, cleanup lifecycle, symlink rejection, and conformance checklist.
- ADR-0009: MCP stdio sidecar for tool execution -- documents the chosen transport mechanism, process model, credential handling, adapter integration, and alternatives analysis.
- Architecture Section 10.4 rewrite: `AgentTool` interface contract, `ToolRegistry` invariants, tier classification framework, and `tracker_api` tool specification aligned with implementation.

## [1.2.1] - 2026-04-01

### Fixed

- Prevent re-dispatch loop when effort budget (`agent.max_sessions`) is exhausted for an issue; the orchestrator now records a durable budget-exhaustion guard so the dispatch loop does not restart the issue on the next tick
- Persist and display `turns_completed` per run in the dashboard and run history table
- Show fully qualified `owner/repo#N` display identifiers for GitHub issues in the dashboard and API instead of bare issue numbers
- Pass `handoff_state` to `findCurrentStateLabel`, `extractState`, `normalizeIssue`, and `normalizeBlockers` in the GitHub adapter so `TransitionIssue` accepts the handoff state and stale labels are removed during transitions
- Rename dashboard footer cache label from "Cache:" to "Cache Read:" and add explanatory tooltips in the footer and Running Sessions table
- Defer `token_usage` event emission in the Claude adapter when an assistant message carries zero output tokens (tool_use-only messages in Claude Code 2.x `stream-json` format); the adapter now accumulates input tokens and falls back to the result event which carries correct totals

### Migrations

- Add index `idx_run_history_issue_id` on `run_history(issue_id)`
- Add `turns_completed INTEGER NOT NULL DEFAULT 0` to `run_history`
- Add nullable `display_identifier` column to `run_history`

## [1.2.0] - 2026-03-31

### Added

- GitHub Copilot CLI adapter: configure with `agent.kind: copilot` for fully automated issue-to-code workflows using GitHub's headless Copilot CLI. Supports local execution and SSH remote dispatch via `worker.ssh_hosts`. Tool scope is controlled by `allowed_tools`, `denied_tools`, `available_tools`, and `excluded_tools`; `--allow-all` is the default when none are set. Session continuity across turns via `--resume`. Authentication uses token env vars when present, falling back to `gh auth status`.
- `worker.ssh_strict_host_key_checking`: new optional worker config field controlling OpenSSH `StrictHostKeyChecking` for remote SSH agent sessions. Accepts `accept-new` (default, Trust On First Use), `yes` (strict verification, requires a pre-populated `known_hosts`), or `no` (disable host-key checking). Applies to both the Claude Code and Copilot CLI adapters.

## [1.1.0] - 2026-03-30

### Added

- GitHub Issues tracker adapter: configure with `tracker.kind: github` and `tracker.project: OWNER/REPO`. State management is label-based; `TransitionIssue` applies and removes GitHub labels with convergent retry on partial failure.
- GitHub adapter: in-memory ETag cache for reconciliation polls - `If-None-Match` conditional requests return `304 Not Modified` on unchanged issues, reducing GitHub API rate limit consumption during active runs.
- `sortie validate` GitHub adapter config validation: emits diagnostics for `tracker.project` format (`OWNER/REPO`), `GITHUB_TOKEN` environment variable hint, empty state labels, and active/terminal state label overlap. Errors block dispatch; warnings are advisory.

### Fixed

- `install.sh`: checksum verification used substring matching (`grep | awk`) that could accept a checksum entry for the wrong archive entry; now uses exact field matching (`awk '$2 == f'`).

## [1.0.0] - 2026-03-29

### Added

- SPDX JSON Software Bill of Materials (SBOM) included with every release archive, generated via `syft` in the GoReleaser pipeline for supply-chain auditing.

## [0.0.10] - 2026-03-28

### Added

- `sortie validate` template static analysis: three advisory warning classes - `WarnDotContext` (top-level key referenced inside `{{ range }}` or `{{ with }}` where dot is redefined), `WarnUnknownVar` (variable not in the `{issue, attempt, run}` contract), and `WarnUnknownField` (valid top-level key with an unknown sub-field, including depth-4+ field chains on known level-3 scalars). Warnings appear in both text and JSON output without blocking dispatch or changing the exit code.
- `sortie validate` front matter schema validation: detects unknown top-level keys, unknown sub-keys within known sections, type mismatches, and semantic issues (non-positive `hooks.timeout_ms`, non-numeric `max_concurrent_agents_by_state` entries). Field paths are included in every diagnostic so operators can locate the offending key. Warnings are advisory only.
- `SORTIE_*` environment variable config overrides: any workflow front matter key can be overridden via a `SORTIE_`-prefixed environment variable (e.g., `SORTIE_POLLING_INTERVAL_MS=5000`). Non-empty real env vars take precedence over `.env` file values. Raw line content is removed from `.env` parse errors and override values are excluded from debug logs to prevent secret leakage.
- Orchestrator: tracker comments posted at session lifecycle points - session start, successful completion, and failure - with run duration and attempt metadata. Comments fire from a detached goroutine to avoid blocking the event loop.
- Orchestrator: issues are transitioned to the configured `in_progress_state` on dispatch, with a no-op skip when the issue is already in the target state. `sortie_dispatch_transitions_total` Prometheus counter tracks `success`, `error`, and `skipped` outcomes.

## [0.0.9] - 2026-03-27

### Added

- `sortie validate` subcommand for one-shot workflow file validation without starting the orchestrator, opening the database, or spawning a filesystem watcher. Supports `--format text` (stderr diagnostics) and `--format json` (structured stdout output) for CI pipelines and pre-commit hooks. Flag-parse errors are routed through the diagnostics emitter.
- `--dry-run` flag for a single read-only poll cycle that validates the full startup sequence (workflow load, preflight, database, adapter wiring) without dispatching work or persisting state.
- `--log-level` flag and `logging.level` workflow extension key to set the minimum log severity at startup (`debug`, `info`, `warn`, `error`).
- Dashboard: Workflow column in Active Sessions table and a new Run History table showing completed session outcomes, timing, and workflow file. SQL migration 003 adds a nullable `workflow_file` column to `run_history`.
- Workspace root write-permission check in dispatch preflight - surfaces a clear diagnostic instead of failing mid-dispatch.
- Homebrew tap distribution via GoReleaser-managed tap repository (`brew install sortie-ai/tap/sortie`).
- Jira adapter: `User-Agent` header (`sortie/<version>`) sent on every HTTP request.
- Claude Code adapter: per-request `APIDurationMS` on `token_usage` events for API-call-level latency visibility, clamped to a minimum of 1 ms.
- Claude Code adapter: tool error text now included in `EventToolResult.Message`.

### Fixed

- CLI: adapters implementing `io.Closer` are now closed during graceful shutdown, preventing resource leaks.
- Orchestrator: `TurnCount` increments on `session_started` instead of session finalization, correctly reflecting in-progress turns.
- Claude Code adapter: tool error messages stripped of XML markup and tail-truncated to prevent oversized events.

## [0.0.8] - 2026-03-26

### Added

- JSON API server with `GET /api/v1/state`, `GET /api/v1/<identifier>`, and `POST /api/v1/refresh` endpoints for programmatic access to orchestrator state. Enabled via `--port` flag or `server.port` config.
- HTML dashboard at `/` with auto-refreshing view of running sessions, retry queue, token totals, and runtime statistics when the HTTP server is enabled.
- `/livez` and `/readyz` health endpoints following Kubernetes z-pages conventions. `/readyz` checks database accessibility, preflight validation, and workflow loading.
- Prometheus `/metrics` endpoint exposing session gauges, dispatch/worker/retry counters, token counters, tracker request counters, tool call counters, poll and worker duration histograms, and `sortie_build_info`. Uses a dedicated `prometheus.Registry` - compatible with standard Prometheus scrape configs.
- `tracker_api` client-side tool: agents can query the tracker during sessions to fetch issues and comments, scoped to the configured project.
- SSH worker extension via `worker.ssh_hosts` config: dispatch agent runs to remote hosts over SSH with round-robin host selection and per-host concurrency limits (`worker.max_concurrent_agents_per_host`).
- Per-session token breakdown in JSON API and dashboard: `input_tokens`, `output_tokens`, `cache_creation_tokens`, `cache_read_tokens`.
- Per-session timing breakdown in JSON API and dashboard: `elapsed`, `agent_time`, `idle_time`, `agent_pct`.
- Claude Code adapter: `tool_result` events now emitted, making agent tool invocations visible in the dashboard and API.
- Worker failure logging in `HandleWorkerExit`: WARN with `next_attempt` and `delay_ms` for retryable errors, ERROR for non-retryable errors.
- Structured logging: `issue_id`, `issue_identifier`, and `session_id` context fields now present on all orchestrator lifecycle log lines. Agent tool calls logged at INFO level.
- POSIX-compatible install script (`install.sh`) for automated binary installation.

### Changed

- `POST /api/v1/refresh` returns `409 Conflict` during graceful shutdown instead of accepting requests that cannot be fulfilled.

### Fixed

- Claude Code adapter: duplicate `token_usage` events no longer emitted when assistant-level usage is already reported in the result message.
- HTTP server: `405 Method Not Allowed` responses now include the `Allow` header per RFC 9110.
- Jira adapter: `sortie_tracker_requests_total` counter no longer increments on no-op calls with empty ID lists.

## [0.0.7] - 2026-03-24

### Added

- Graceful shutdown: on SIGTERM/SIGINT the orchestrator now drains running workers (up to 30 s), persists final state to SQLite, flushes pending agent events, and cancels retry timers before exiting.
- Issue handoff via `tracker.handoff_state` config field - when an agent session completes normally and the issue is still in an active state, the orchestrator transitions it to the configured handoff state (e.g., "In Review") and skips the continuation retry.
- `TransitionIssue` operation on the `TrackerAdapter` interface - Jira adapter uses the workflow transitions API; file adapter uses an in-memory override map.
- Per-issue effort budget via `agent.max_sessions` - limits total agent sessions dispatched per issue before releasing the claim. Default 0 (unlimited).
- Documentation site at https://docs.sortie-ai.com/ with initial configuration reference.

### Fixed

- Orchestrator: continuation retry attempt counter now increments correctly across sessions instead of resetting to 1 on every normal exit.
- CLI: orchestrator-only fields (`max_turns`, `max_concurrent_agents`, `max_retry_backoff_ms`, `max_concurrent_agents_by_state`) removed from the adapter config map, fixing silent shadowing of adapter extension keys such as `claude-code.max_turns`.
- Jira adapter: `extractStringSlice` now handles `[]string` from the config layer - previously only `[]any` was handled, silently reverting to default states and causing configured `active_states` / `terminal_states` to be ignored.
- Jira adapter: `FetchIssueStatesByIDs` now queries by numeric `id` instead of `key`, and results are keyed by issue ID, fixing reconciliation failures where state changes on running issues were never detected.
- Jira adapter: non-numeric IDs are now rejected instead of silently mangled, and empty ID lists no longer produce invalid `id IN ()` JQL.
- File and Jira adapters now return `ErrTrackerNotFound` for missing issues in `FetchIssueByID` and `FetchIssueComments`.
- Orchestrator: INFO-level tick summary log after each dispatch cycle with candidate, dispatched, running, and retrying counters to distinguish normal operation from a stall.

## [0.0.6] - 2026-03-23

### Added

- Orchestrator engine with state management, concurrency-limited dispatch, worker lifecycle, exponential-backoff retry scheduling, active-run reconciliation, and event-driven poll loop with graceful shutdown.
- Full startup sequence: workflow load, preflight validation, database open, state reconciliation, and poll loop - in that order.
- Dispatch preflight checks that validate adapter availability, required API keys, and agent configuration before dispatching work.
- Adapter metadata via `AdapterMeta` and `RegisterWithMeta` so adapters can declare requirements (e.g., `RequiresAPIKey`) checked during preflight.
- Retry classification on `TrackerErrorKind` and `AgentErrorKind` - errors are now classified as retryable or permanent for dispatch decisions.
- `ErrTrackerNotFound` error kind for HTTP 404 responses from tracker adapters.
- Configurable `db_path` field in workflow configuration with `~` and `$VAR` expansion.
- Workflow validation callback (`ValidateFunc`) that guards config promotion during hot-reload.

### Fixed

- Workspace `CleanupByPath` now rejects non-canonical paths and uses the actual workspace path for pending cleanup instead of reconstructing it from config.
- Startup: preflight checks now run before opening the database, preventing `.sortie.db` creation when configuration is invalid.
- Startup: `.sortie.db` is now created adjacent to WORKFLOW.md instead of in the working directory.

## [0.0.5] - 2026-03-21

### Added

- Workspace manager: safe path computation from issue identifiers with containment validation and symlink rejection.
- Workspace manager: atomic directory creation and reuse with `CreatedNow` flag for hook gating.
- Workspace hook execution with configurable timeout, truncated output capture, and restricted subprocess environment (only `PATH`, `HOME`, `SHELL`, and `SORTIE_*` variables are inherited).
- Workspace lifecycle orchestration: `Prepare`, `Finish`, and `Cleanup` functions that sequence `after_create`, `before_run`, `after_run`, and `before_remove` hooks with appropriate failure semantics (fatal vs best-effort) and `context.WithoutCancel` for teardown hooks.
- Batch workspace cleanup (`CleanupTerminal`) for removing terminal-state issue workspaces with per-identifier error collection and best-effort `before_remove` hook execution.
- `ListWorkspaceKeys` for enumerating workspace directory names under a root, skipping non-directories and symlinks.

## [0.0.4] - 2026-03-20

### Added

- `AgentAdapter` interface and normalized event model: 13 event types, `TokenUsage`, `AgentConfig`, `Session`, `TurnResult`, and `AgentError` with 9 error kinds.
- Agent adapter registry (`registry.Agents`) for registration and lookup by kind.
- Claude Code agent adapter (kind `"claude-code"`) that launches the CLI as a subprocess, reads JSONL events from stdout, and normalizes them to domain event types. Supports graceful SIGTERM→SIGKILL shutdown on context cancellation and session resumption via `ResumeSessionID`.

### Fixed

- Claude Code adapter: double-wait race between `RunTurn` and `StopSession` - `gracefulKill` is now fire-and-forget with timer-based SIGKILL escalation.
- Claude Code adapter: error on missing binary now includes the actual command name instead of a hardcoded string.

## [0.0.3] - 2026-03-20

### Added

- Normalized `Issue` model and `TrackerAdapter` interface for multi-tracker support.
- Typed adapter registry with thread-safe registration and lookup.
- File-based tracker adapter for local JSON task definitions.
- Jira Cloud REST API v3 adapter with cursor-based paginated search, issue detail retrieval, state tracking, and comment fetching.
- BFS flattener for Atlassian Document Format (ADF) descriptions to plain text.
- JQL builder with string escaping and optional `query_filter` clause support.
- `query_filter` field in tracker configuration for custom JQL expressions.
- GoReleaser configuration for reproducible cross-platform binary releases (linux/darwin/windows, amd64/arm64).

### Fixed

- Jira search endpoint migrated from retired `/rest/api/3/search` to `/rest/api/3/search/jql` (Atlassian returns 410 Gone on the old endpoint).
- Infinite loop guard in Jira comment pagination when the API returns inconsistent offsets.

## [0.0.2] - 2026-03-19

### Added

- SQLite persistence layer with WAL mode and single-writer enforcement.
- Schema migration runner with versioned SQL files.
- CRUD operations for retry entries, run history, session metadata, and aggregate metrics.
- Startup recovery loader that resumes incomplete retry entries on restart.

### Fixed

- Deterministic ordering for session metadata queries via `session_id` tie-breaker.

## [0.0.1] - 2026-03-18

### Added

- WORKFLOW.md file loader with YAML front matter and prompt body parsing.
- Typed configuration layer with `$VAR` environment variable resolution and `~` home directory expansion.
- Prompt template engine using Go `text/template` in strict mode (unknown variables and filters cause hard errors).
- Turn-based prompt builder for multi-turn agent conversations.
- Filesystem watcher for live WORKFLOW.md reload via `fsnotify`.
- CLI entry point (`sortie`) with graceful shutdown and signal handling.

### Fixed

- Environment variable expansion now preserves inline `$VAR` references inside URIs instead of silently dropping them.
- Fractional float values no longer silently coerced to integers during config parsing.

## [0.0.0] - 2026-03-18

### Added

- Go module scaffold and project directory structure.
- Structured logging built on `log/slog` with issue-aware and session-aware contextual fields.
- CI pipeline with `golangci-lint`, `gofmt` enforcement, and test execution via GitHub Actions.
- Architecture Decision Records (ADR-0001 through ADR-0005).

[Unreleased]: https://github.com/sortie-ai/sortie/compare/v1.34.0...HEAD
[1.34.0]: https://github.com/sortie-ai/sortie/compare/v1.33.0...v1.34.0
[1.33.0]: https://github.com/sortie-ai/sortie/compare/v1.32.0...v1.33.0
[1.32.0]: https://github.com/sortie-ai/sortie/compare/v1.31.0...v1.32.0
[1.31.0]: https://github.com/sortie-ai/sortie/compare/v1.30.0...v1.31.0
[1.30.0]: https://github.com/sortie-ai/sortie/compare/v1.29.0...v1.30.0
[1.29.0]: https://github.com/sortie-ai/sortie/compare/v1.28.1...v1.29.0
[1.28.1]: https://github.com/sortie-ai/sortie/compare/v1.28.0...v1.28.1
[1.28.0]: https://github.com/sortie-ai/sortie/compare/v1.27.0...v1.28.0
[1.27.0]: https://github.com/sortie-ai/sortie/compare/v1.26.0...v1.27.0
[1.26.0]: https://github.com/sortie-ai/sortie/compare/v1.25.0...v1.26.0
[1.25.0]: https://github.com/sortie-ai/sortie/compare/v1.24.1...v1.25.0
[1.24.1]: https://github.com/sortie-ai/sortie/compare/v1.24.0...v1.24.1
[1.24.0]: https://github.com/sortie-ai/sortie/compare/v1.23.0...v1.24.0
[1.23.0]: https://github.com/sortie-ai/sortie/compare/v1.22.0...v1.23.0
[1.22.0]: https://github.com/sortie-ai/sortie/compare/v1.21.0...v1.22.0
[1.21.0]: https://github.com/sortie-ai/sortie/compare/v1.20.0...v1.21.0
[1.20.0]: https://github.com/sortie-ai/sortie/compare/v1.19.0...v1.20.0
[1.19.0]: https://github.com/sortie-ai/sortie/compare/v1.18.0...v1.19.0
[1.18.0]: https://github.com/sortie-ai/sortie/compare/v1.17.0...v1.18.0
[1.17.0]: https://github.com/sortie-ai/sortie/compare/v1.16.1...v1.17.0
[1.16.1]: https://github.com/sortie-ai/sortie/compare/v1.16.0...v1.16.1
[1.16.0]: https://github.com/sortie-ai/sortie/compare/v1.15.0...v1.16.0
[1.15.0]: https://github.com/sortie-ai/sortie/compare/v1.14.1...v1.15.0
[1.14.1]: https://github.com/sortie-ai/sortie/compare/v1.14.0...v1.14.1
[1.14.0]: https://github.com/sortie-ai/sortie/compare/v1.13.0...v1.14.0
[1.13.0]: https://github.com/sortie-ai/sortie/compare/v1.12.0...v1.13.0
[1.12.0]: https://github.com/sortie-ai/sortie/compare/v1.11.0...v1.12.0
[1.11.0]: https://github.com/sortie-ai/sortie/compare/v1.10.0...v1.11.0
[1.10.0]: https://github.com/sortie-ai/sortie/compare/v1.9.1...v1.10.0
[1.9.1]: https://github.com/sortie-ai/sortie/compare/v1.9.0...v1.9.1
[1.9.0]: https://github.com/sortie-ai/sortie/compare/v1.8.0...v1.9.0
[1.8.0]: https://github.com/sortie-ai/sortie/compare/v1.7.1...v1.8.0
[1.7.1]: https://github.com/sortie-ai/sortie/compare/v1.7.0...v1.7.1
[1.7.0]: https://github.com/sortie-ai/sortie/compare/v1.6.1...v1.7.0
[1.6.1]: https://github.com/sortie-ai/sortie/compare/v1.6.0...v1.6.1
[1.6.0]: https://github.com/sortie-ai/sortie/compare/v1.5.1...v1.6.0
[1.5.1]: https://github.com/sortie-ai/sortie/compare/v1.5.0...v1.5.1
[1.5.0]: https://github.com/sortie-ai/sortie/compare/v1.4.0...v1.5.0
[1.4.0]: https://github.com/sortie-ai/sortie/compare/v1.3.0...v1.4.0
[1.3.0]: https://github.com/sortie-ai/sortie/compare/v1.2.1...v1.3.0
[1.2.1]: https://github.com/sortie-ai/sortie/compare/v1.2.0...v1.2.1
[1.2.0]: https://github.com/sortie-ai/sortie/compare/v1.1.0...v1.2.0
[1.1.0]: https://github.com/sortie-ai/sortie/compare/v1.0.0...v1.1.0
[1.0.0]: https://github.com/sortie-ai/sortie/compare/v0.0.10...v1.0.0
[0.0.10]: https://github.com/sortie-ai/sortie/compare/v0.0.9...v0.0.10
[0.0.9]: https://github.com/sortie-ai/sortie/compare/v0.0.8...v0.0.9
[0.0.8]: https://github.com/sortie-ai/sortie/compare/v0.0.7...v0.0.8
[0.0.7]: https://github.com/sortie-ai/sortie/compare/v0.0.6...v0.0.7
[0.0.6]: https://github.com/sortie-ai/sortie/compare/v0.0.5...v0.0.6
[0.0.5]: https://github.com/sortie-ai/sortie/compare/v0.0.4...v0.0.5
[0.0.4]: https://github.com/sortie-ai/sortie/compare/v0.0.3...v0.0.4
[0.0.3]: https://github.com/sortie-ai/sortie/compare/v0.0.2...v0.0.3
[0.0.2]: https://github.com/sortie-ai/sortie/compare/v0.0.1...v0.0.2
[0.0.1]: https://github.com/sortie-ai/sortie/compare/v0.0.0...v0.0.1
[0.0.0]: https://github.com/sortie-ai/sortie/releases/tag/0.0.0
