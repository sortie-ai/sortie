# Dashboard rules

The dashboard is the web application that Sortie serves under `/ui/`. It shows an operator what Sortie does, what needs a person, and what the work cost. Administrators also manage people and service accounts there. This page holds the rules that a change to the dashboard must keep and that nobody can see by looking at a screen: where a figure comes from, how an unknown figure reads, when data is fetched again, who may act, and what survives a reload. Who gets in, what a request says about a session, and how `/ui/` is served are described in [dashboard-access.md](dashboard-access.md).

Layout, colors, and the order of elements are left to the code of the dashboard.

## The server decides status, order, and wording

The dashboard draws from the JSON API and its change stream alone, and never from `/metrics`. The server decides the status of an issue, the order of `active`, `attention`, and `held`, and the completeness of a figure. The rules for these are in [issue-status.md](issue-status.md), [attention.md](../observability/attention.md), and [api-rules.md](api-rules.md).

- **Sentences come from the server.** Status, stall, hold, attention, and event texts are shown as served, so a new reason for a hold needs no change in the dashboard. The dashboard words only fixed labels and short values, such as the status of a run, and the refusals of the dialogs that manage access, which it tells apart by error code. A refusal whose code it has no words for reads as the server's text. In the events of a session, a completed turn whose number is known reads "Turn {n} completed" in place of its sentence, and a tool result shows its [`tool_line`](../observability/event-retention.md#wording-of-text-and-tool_line) and its duration.
- **A value it has no word for reads as served.** This holds for run statuses, rule names, retry triggers, and price sources. A cost status it does not know reads `unknown`.
- **Served text renders as text, never as markup.** Text between backticks becomes inline code.
- **A served link opens only with the scheme `http:` or `https:`.** The URLs come from trackers and forges, and a `javascript:` URL would run in the page.
- **No stage, dispatch rule, or reaction is assumed.** A workflow without them renders without those parts, breakdowns and filters included.
- **Secrets are masked by the server alone.** The dashboard masks nothing, so a text that reaches it unmasked is shown unmasked.

## When data is fetched again

The [change stream](event-stream.md) tells the dashboard that something changed, and the dashboard then fetches what it shows. It does not poll. A signal makes all fetched data stale, and then:

| Data | Fetched on a change signal |
| --- | --- |
| State answer | At once, also in a hidden tab, because the tab title and icon show it |
| Issue detail, the runs of today on Overview and Pipeline, and the tally of today on Overview | At once, in a visible tab |
| History, older runs of an issue or session, issue search of the command palette, people, service accounts, and their tokens | At most once per 5 seconds, in a visible tab |
| Analytics report and the report of a selected span | At most once per 30 seconds, in a visible tab |
| Analytics reports of earlier spans, used for comparison | Never |
| Prices | Never |

Only what is on screen is fetched, except the state answer. The limits exist because of what a fetch costs: History reads every loaded page again through the one database connection of the orchestrator, and an Analytics report scans every run in its range.

- **Running fetches.** For data with a limit, a signal never cancels a fetch in progress. It causes one more fetch, 5 or 30 seconds after the running one ends, because the running one can have read the state before the change. For the other data, the signal cancels the running fetch and starts a new one.
- **Return to the tab.** When a tab becomes visible or the network returns, stale data on screen is fetched at once, without the limit.
- **Comparison reports** are read once per span. No turn ends in a past span later, so a second read would only repeat the scan. The previous range of an unzoomed report moves with each new report, so it is read once after each.
- **Prices** are requested each time the screen opens and when its tab becomes visible. A signal is ignored, because every poll tick would otherwise repeat the history read behind the route.
- **People, service accounts, and tokens** are also read each time a screen that shows them opens, and after a change that the person made there, because a change of accounts [sends no signal of its own](event-stream.md#change-signals).
- **Failed fetches** are repeated up to 3 times, except an answer `401` or `403` with an error code.

### Silence sends no signal

A running session gets its stall sentence once `generated_at` has reached `quiet_at`, and passing time sends no signal. The dashboard therefore treats the moment `quiet_at` of a running row as a change signal. It measures that moment on its own clock, corrected by the difference to `generated_at` of the last state answer. It does this once per session and `quiet_at`. Otherwise a row still served without the sentence would be fetched in a loop.

The issue page and the session view show the sentence, and lists do not. With stall detection off, only the session view says so, with `stall_off_text`.

## One stream per browser

A browser allows six HTTP/1.1 connections to one address over all tabs, and a stream holds one of them. The tabs therefore share one stream, which a shared worker owns. In a browser without shared workers, each tab opens its own.

- **Runs on the stream.** Only the session view subscribes to a run. The stream names each run that a visible tab shows, once, and at most 16. A further run waits until another one leaves. A change of this set reopens the stream.
- **Merging.** A tab merges events by `seq`, so a replay never shows an event twice. It holds at most 1,000 events of a run.
- **Gaps.** Events that the server no longer keeps, and events beyond the 1,000, show as a gap with their number, never as continuity. A run without kept events says so.
- **Stopping.** A tab that leaves the dashboard after a sign-out or a `401` stops the stream for all tabs. The held events are dropped, and the set of watched runs stays. The other tabs then check their access, and one that is still served starts the stream again.
- **After an upgrade of Sortie**, an open page keeps its old code. When the state answer carries another `version` than the first one, the dashboard asks the person to reload.

## Pausing, and holding still

**Pause.** An operator or a viewer can pause live updates. A signal that arrives meanwhile is remembered and acted on at resume. Clocks and the events of a session stand still, while the tab goes on collecting events. A pause does not stop the access check of a [broken stream](dashboard-access.md#which-screen-a-caller-sees), and the state is still fetched after an answer to Retry now or Check now, after a successful Acknowledge, and after a change of access.

**Holding.** While the peek, the drawer with an issue's details, is open over Overview or Pipeline, the screen beneath keeps the data it had, so that a row does not move while the person reads. The peek itself follows every signal.

## What survives a reload

| Kept in | What | Effect |
| --- | --- | --- |
| Browser storage | Theme, choice of Tokens or Cost, read items, dismissal of the exposure banner | Holds for every later load in this browser |
| Address | Filters, sorting of the Analytics and Prices tables, Analytics range, zoom and selection, open peek, `units`, and the search, status, sorting, and page of the tables of people, service accounts, and tokens | A reload or a shared link opens the same view |
| Memory of the page | Pause, selected row, opened groups and folds, following, search text on Prices | Lost on reload |

- **Storage can be refused.** The dashboard works without it, and the choice then lasts for the open page.
- **Nothing read is stored on the server.** Acknowledging is different: it is an action on the server and is the same for everyone.
- **Read items.** Opening an issue or its peek marks its attention items and its ending of today as read. A later ending of the same issue is unread again. Overview removes stored entries that belong to no present attention item and no ending of today.
- **`units`.** A `units` value in the address wins over the stored choice and does not change it. Links inside the dashboard carry it on. The default is Cost. Without a source of rates, History and Analytics show tokens and offer no choice.
- **Position.** A screen opens at its top when a person goes to it, and at its old position on a return by the browser's history, the breadcrumb, or `Esc`. A change of the query alone keeps the position.

## Unknown, missing, and partial figures

These rules hold on every screen:

- **A figure that Sortie does not know never reads as zero.** An unset limit or rate also reads as unset.
- **A cost is an estimate, and its label says so.** The exceptions are the meters of the spend ceilings and of an issue's money budget.
- **The dashboard derives no bound for a served total.** It reads the completeness flags, which [api-rules.md](api-rules.md#lower-bounds) lists. The exception is a [share of an issue's spend](#an-issue), which the server does not send.
- **A lower bound is cut, never rounded up**, so that it does not read above the spend it bounds. A cost keeps two fraction digits, and below one cent its first digit that is not zero (`$0.004`). Tokens are cut in their short form (`902K`, `1.69M`), and an amount in another unit to two fraction digits.
- **A lower bound has a note** that says why the real figure is higher. A figure of tokens or cost never reads "at least" in front of its number. A sentence from the server can, such as the one of a budget hold.
- **A small cost does not read as free.** An estimated cost above zero and below one cent reads "under $0.01", and `$0.00` means zero.

Analytics has exceptions. These figures are rounded also when they are lower bounds: the hover of a bucket, the average and peak of the chart, the tokens, average, and cost parts of a selection, and the previous figure in the hover of a change. The averages, the peak, and the previous figure have no note either.

| Served | Reads |
| --- | --- |
| Cost status `estimated` | The amount |
| Cost status `partial` | The amount, cut, with a note |
| Cost status `unpriced` | `unpriced` |
| No token figure, or cost status `unmeasured`, for a finished run, a total in History, or a group in Analytics | `N/A`, with the cause in a note where one is known |
| No token figure, or cost status `unmeasured`, for a running session or issue, whose figure can still arrive | `not measured` |
| No figure for a bucket or a selected span that has runs | Tokens `not measured`, cost unknown |
| No cost for a group in Analytics that holds only recorded CI results | `none` |
| No figure for a share of an issue | `not measured` |
| No token figure of an issue | `not reported` on its page, `not measured` in the peek |
| A figure this database never recorded, such as at `schema_tier` `base` | `not recorded` |

### Notes on figures

A note says only what belongs to its own figure. So the total of an issue whose runs lack figures for different reasons says that there is more than one reason, and a cause that describes one run is left out there. A complete figure needs no note, except one that explains its parts or its source.

The note of a `partial` cost names the model and the token classes without a price. When some turns were not fully counted, or no such model is known, it says that instead. When an amount that the agent reported priced part of a finished run's cost, the note names that part. On an `estimated` cost it then gives the exact total too.

A note MUST NOT promise a correction that never comes. Recorded prices do not change, so the note on a missing price says that a price added later counts for future runs only. The note on a finished run that was not fully counted says that the figure will not be corrected.

### Amounts in other units

An amount that an agent reports in a unit other than US dollars, such as credits, is never converted. It is not added to tokens, to money, or to another unit. Amounts of one run in the same unit are summed over its models. What these amounts are is described in [usage-accounting.md](../agents/usage-accounting.md).

In History, a run whose cost reads `N/A` shows its amounts in the cost column. Any other run keeps its cost text, `unpriced` included, and names the amounts in the note.

### Tokens and cache reads

Tokens in the dashboard are the [uncached figure](../agents/usage-accounting.md), and that page says into which parts it divides. The dashboard shows the parts in the Analytics chart and breakdowns, on the issue page, in the session view (the chart of tokens per turn, the usage, and the cost per model), and in the notes of token figures in History and on run cards. Cache reads stand beside the figure and are never part of it. The Analytics chart and the chart of tokens per turn draw them on a scale of their own. A cache read of zero shows no cache hit rate, because it can also mean an agent that reports no cache data.

## Where figures come from

### An issue

| Issue | Used tokens, sessions, and cost | Limits |
| --- | --- | --- |
| Running | Running row, which includes the finished runs | Running row |
| Held by a budget | Sessions from the row in `budget_exhausted`, tokens from it when a token budget is set, and else `history.totals`. The peek always takes the tokens from `history.totals`. Cost from `history.totals` | The same row |
| Any other | `history.totals` | `agent` in `config` |

- **Shares.** The split of tokens and cost into stage runs, or work of other kinds, and pull request fixes is summed by the dashboard from the runs in the issue detail. That is one page of the newest runs, so for an issue with more runs the shares add up to less than the total.
- **Run numbers** follow the start time, so the oldest run is Run 1, also when older runs are not loaded. They do not follow `attempt`, which counts retries and which reaction runs copy. A running session has the next number and keeps it when it ends.
- **A declared outcome** (`blocked`, `needs-human-review`, or `no-change-needed`) replaces the status of a run only when the run succeeded. A run whose handoff was withheld still reads as failed.
- **Issue without a run.** A held issue that never ran is unknown to the issue route, which answers `404`. Its page at `/ui/issues/{identifier}` is built from its row in `held`.
- **Reason of a failed handoff.** While an attention card gives the reason of an escalation, the page's headline gives the sentence of the ending instead, so the reason is not said twice.

### Today, and the spend windows

"Today" on Overview and Pipeline starts at midnight in the time zone of the browser. The daily, weekly, and monthly [spend windows](../orchestration/spend-ceilings.md) start at midnight UTC. Off UTC, the tally of today and the daily window therefore cover different spans.

The tally counts the runs that finished today. The list beside it holds only issues that ended today and that no list of the state answer names, so an issue that Sortie still watches after its handoff is not in it.

### Usage of plans and budgets

- **A plan window is shown in its own unit** and never converted to money. One with neither an amount nor a share shows its status in words.
- **A window disappears when its reset time has passed**, on the corrected clock and without a fetch.
- **"Estimated at API prices"** is said beside the ceilings only while a plan window shows. The agent is then on a subscription, and its dollars are not a bill.

### Analytics

Every figure is a field of the [statistics report](../observability/run-statistics.md) and equals the output of `sortie stats --format json` for the same bounds. The chart is the exception while a session runs, because the route adds its ended turns. The dashboard computes only:

- the share of an outcome or a part, and the cache hit rate of one report object;
- the change of a figure against the previous span;
- the average of the chart's buckets;
- the average per period of a selection, and its multiple of the average before it.

Rules for these:

- **Previous span.** It has the same length and ends where the shown one starts. There is no change to show for all time without a zoom, for a previous span without runs, for a missing figure, and for a percentage over zero.
- **Average and peak** leave out the bucket in progress. An empty bucket, and one whose figure is unknown, count as zero in the average.
- **A selection asks the server** for a report of its span and never sums buckets, so that its figures and its list of sessions describe the same window.
- **A bucket with runs and no known figure** is drawn, so that it never looks like a period without spend. A bucket recorded before Sortie kept turns shows one cost without its kinds.
- **A zoom changes the bounds of the whole report.** The dashboard repeats the server's rule for the [period of a bucket](../observability/run-statistics.md#which-period-a-bucket-has) to know whether a zoom would change the chart, so both change together.
- **The chart is in UTC**, whatever the time zone of the browser.

### Session view

The address names a run by its `dispatch_id`, never by `attempt`, because several runs can share an attempt.

- **Turn figures.** A turn's tokens are the difference between two turn ends. The number, the tokens, and their kinds show only when no event they count is missing, and the kinds only when none of them shrank. A figure is never spread over a gap.
- **Tool calls.** Consecutive calls fold into one line, except skill calls, which each stay visible. Agent messages and requests for input never fold.
- **Only after the end.** The source of the figures, reported amounts, and the cost per model show for a finished session, because Sortie knows them when the session ends.

### Pipeline

- **Stations follow the configuration alone**, so they are the same for every issue. A stage is never a station. Its place on the chain is shown as text at the agent station.
- **The end station** exists once a reaction is configured. It names the target of `merge_completion`. Without one, it names the only terminal state, if there is exactly one and `auto_merge` is not configured. Otherwise it reads `varies`, because an issue can also close without a merge. In that case, and with several terminal states, the lane of an issue that ended there names the state it reached, or `merged`.
- **A reaction station** reads the pending reaction of its kind first: escalated, waiting for an approval, or waiting. Without one, it reads what [`pr_loop`](issue-status.md#reaction-history-of-a-pass-pr_loop) recorded in the pass. A pending reaction with `last_check.handled` true and no escalation does not hold its station, because its work there is done. An issue whose deciding reaction is such a row stands at the handoff station, or at the agent station when there is none.
- **During a [handoff hold](../orchestration/handoff-hold.md)**, the handoff and CI stations read waiting, whatever the reaction recorded, unless the issue stands there or is parked.
- **List and Pipeline share the filters for phase and rule.** The phase "ended today" exists only on Pipeline.

### One word for where an issue stands

Overview, Pipeline, History, and the command palette use the same word and mark for an issue. An attention item that nobody has acknowledged comes first (Attention), then an acknowledged one (Held), then the issue's own state: Running, Retry, Approval, or Waiting. An ended issue reads the tracker state it reached as the workflow spells it, Merged, or Ended.

Issues in `held` have no such word. They are not active and count in no figure about active issues or attention.

### Health, Workflow, and Prices

- **Health.** A check that has not run never reads as passing. The mark follows the served `status` and `checked_at`, never the error text. What each check measures is in [health-checks.md](../observability/health-checks.md#what-each-health-check-measures).
- **Workflow** shows the members of `config` and nothing else. After an edit that failed to load, these are the values of the last good load.
- **Prices** shows the rates in force at the moment of reading. Layers, rates, and source states MUST come from `GET /api/v1/prices`, so that the screen and the recorded cost cannot differ. It states the age of the table and has no threshold or warning for it. A source that is off never reads as failing. How prices are chosen is in [pricing.md](../observability/pricing.md).

## Roles and actions

Acknowledge, Retry now, Check now, and Refresh now need the role `operator` or `admin`. The dashboard shows them only once the state answer names such a role. For a `viewer`, they are absent from the screens, the command palette, and the list of shortcuts, and their keys do nothing. The server refuses the request in any case, see [authentication.md](authentication.md).

- **Retry now and Check now state their effect before they run**, in a hint that a screen reader reads too, and ask for no confirmation.
- **The answer is shown in the server's words.** While a request for the same target runs, a second press sends nothing.

What the server does for each action is described in [api-rules.md](api-rules.md#operator-actions).

The screens People and Service accounts, and the page of a service account, need the role `admin`. For anyone else they are absent like the operator actions, from the rail, the command palette, the list of shortcuts, and the keys, and their addresses say who can open them.

## Accessibility

- **A status mark never stands for itself.** It has a word beside it, or one for screen readers.
- **A note on a figure opens by hover, by touch, and from the keyboard.** It is a popover, because touch devices never open a tooltip.
- **Charts.** Each slot of the Analytics chart and each turn of the token chart is a keyboard stop that opens the same note as the pointer. In the Analytics chart, a bucket can be selected with `Enter` or `Space`, and a stretch with `Shift` and the arrow keys.
- **Live events are not announced**, because a busy session would speak without end.
