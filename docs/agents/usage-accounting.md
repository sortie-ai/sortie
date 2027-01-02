# Token usage: counters, sources, and completeness

Sortie counts the tokens each agent run spends. The figures feed the [spend ceilings](../orchestration/spend-ceilings.md), the [cost of a run](../observability/pricing.md), metrics, and every report. Runtimes report usage in different shapes, and some report nothing for a turn that was cut short. So Sortie records how complete each figure is, beside the figure.

An unknown amount is never presented as a measured zero. A figure that can leave something out is marked as a lower bound.

An adapter parses the reports of its runtime. One shared usage component turns them into run totals, and the orchestrator adds those up. The events that carry usage are in [Agent events](events.md). The figures of one turn are in [Turn records](turn-records.md), and provider quotas in [Usage windows](usage-windows.md).

## Token counters

| Counter | Meaning |
| --- | --- |
| `input_tokens` | Every token sent to the model, including prompt-cache reads and writes. |
| `output_tokens` | Every token the model generated, including reasoning tokens. |
| `cache_read_tokens` | The part of `input_tokens` served from the prompt cache. |
| `cache_write_tokens` | The part of `input_tokens` written to the prompt cache. It never overlaps with cache reads. |
| `total_tokens` | `input_tokens` plus `output_tokens`. |

- The two cache counters MUST NOT be added to another counter, because `input_tokens` already holds them.
- The adapter computes `total_tokens`. It MUST NOT pass a vendor's total through.
- An adapter MUST report `0` for a counter that its runtime does not expose, such as cache writes. This is a statement about one counter inside a measurement. It does not allow a zero for a [missing measurement](#measured-and-unmeasured-runs).

### Uncached tokens and fresh input

The **uncached figure** is `total_tokens` less `cache_read_tokens`, floored at zero. It keeps cache writes. `agent.max_tokens` is compared with it, and every token figure of the dashboard is the uncached figure.

An issue's uncached figure is the sum over its runs, each floored on its own. So one run's excess of cache reads cannot cancel the spend of another.

**Fresh input** is `input_tokens` less both cache counters, floored at zero. The uncached figure is used for comparison instead, because an agent kind that reports no cache writes counts its newly cached input as uncached. The uncached figure therefore compares across kinds.

Where the dashboard splits a token figure, the parts are fresh input, output, and cache write, which add up to the uncached figure. Cache reads stand beside them as a kind of their own. The cache hit rate is cache reads divided by the whole input (fresh input, cache writes, and cache reads), and it is shown while cache reads are above 0.

The report and the JSON API serve the uncached figure beside its counters. `uncached` plus `cache_read` equals `total`, unless a run reported more cache reads than total tokens. Then the sum exceeds `total`.

## Measured and unmeasured runs

A run is **measured** when one of these holds:

- The runtime reported at least one usage figure, and the adapter carried it into the counters. A figure of zero counts: it is a measured zero.
- The run sent no request to the agent. It spent exactly zero.

A run is **unmeasured** when a request to the agent began and no usage figure arrived. Its recorded counters are zero, and that zero carries no information. An unmeasured run adds nothing to any token counter or metric and gets no cost.

A session whose [usage arrival](#when-a-figure-arrives-and-what-it-names) is `none` accepts no figure. If its runtime reports one anyway, Sortie discards it from every token counter and logs the warning `token usage discarded: agent kind attaches no source that counts tokens` once per run. Reported amounts are kept.

### Why a run has no figure

A surface reads the cause from the recorded run and does not guess. The first row that applies decides:

| Cause | Condition |
| --- | --- |
| `unknown` | The run was recorded before Sortie kept the source of a figure. |
| `amounts_only` | The run reported an [amount](#amounts-in-other-units) in any unit, US dollars included. The units are listed with the cause. |
| `ended_early` | The run did not succeed. |
| `no_usage` | Any other unmeasured run. |

An aggregate shows the cause its unmeasured runs share, units included, and `mixed` when they differ. A US-dollar amount of an unmeasured run stays out of every token and money figure, so only the cause shows that the agent reported something.

## How an adapter reports usage

**Scope.** Every reported value is cumulative over the run: from the start of the agent session Sortie opened, across all its turns. Usage that a resumed session held before that is left out. The values of one run never decrease, in any counter.

**Events.** An adapter SHOULD emit one `token_usage` event per model API request when it can see where requests begin and end. It MUST NOT emit more than one per observed request. It MUST NOT emit the event when the runtime supplied no figure, because the event asserts a measurement. A `token_usage` event with zeros asserts a measured zero.

**End of a turn.** The event that ends a turn MAY carry the same cumulative figures. The orchestrator adds them without counting an API request. The result of a turn MUST carry the figures of the last value the turn emitted.

The result of a turn also carries these statements:

| Statement | Meaning |
| --- | --- |
| measured | The session has had at least one usage figure by the end of this turn. Once true, it MUST stay true for the session. |
| [spend unaccounted](#turns-with-unaccounted-spend) | This turn spent tokens that no figure was proven to cover in full. |
| [spend coverable](#when-a-later-figure-closes-the-gap) | A later session total would cover the gap of this turn. |
| [covers session](#when-a-later-figure-closes-the-gap) | This turn's figure holds what every earlier completed turn of the session spent. |
| [provenance](#provenance-and-completeness) | The sources that settled the turn's figure. |
| [reported amounts](#amounts-in-other-units) | Spend in the runtime's own units. |

A runtime whose ability to measure depends on the run is reported as measured or not for each run, not as a fixed property of the adapter.

## Usage sources

Every agent kind registers the sources it reads usage from, and so does every runtime declaration of the `agent-client-protocol` kind:

- A **live source** is required. It is the runtime's own output or its protocol messages. It can count tokens, report amounts, or both.
- A **records source** is optional. It is the runtime's own session records on its host, with one entry per model request. It MUST count tokens.

Registration fails at program start, naming the kind and the defect, when the live source is missing or reports no spend, when the records source counts no tokens, or when an amount is [declared wrongly](../contributing/adding-an-agent-adapter.md). A runtime declaration is also refused when it declares a live amount and has no reader for it, or has a reader of session updates for amounts and declares no live amount. No stated reason replaces a live source. A kind MUST register the source whose code path always runs, not one that a runtime release can leave without data.

A remote session has the same sources as a local one. Its live source arrives over the session's standard streams. Its records are read on the remote host, over a new SSH connection built like the session's own launch. No kind and no runtime is exempt from measurement because its session is remote.

### When a figure arrives and what it names

The usage arrival and the usage attribution are derived from the sources. They are known at dispatch, and neither the settings of a kind nor a remote launch changes them.

| Usage arrival | Meaning |
| --- | --- |
| `incremental` | The live source counts tokens after each model request, while the turn runs. |
| `turn_end` | At most one figure settles per turn, after the turn's work and before the event that ends it. |
| `none` | No source counts tokens. |

| Usage attribution | Meaning |
| --- | --- |
| `per_model` | At least one usage event of the session names the model that produced it. |
| `session_total` | No model name is guaranteed, though a figure can still name one. |
| `none` | There is no figure to attribute. |

They follow from the sources in this order:

1. The live source counts tokens. The arrival is `incremental` if it reports after each request, else `turn_end`. The attribution is `per_model` if it or a records source names the serving model, else `session_total`.
2. Only the records source counts tokens. The arrival is `turn_end`. The attribution is `per_model` if that source names the model, else `session_total`.
3. Neither counts tokens. Both are `none`, whatever amounts a source declares. `none` is only ever derived.

The `agent-client-protocol` kind has `turn_end` and `session_total` for every session, because its default declaration reads the prompt result at the end of a turn and names no model. A split by model that a records source makes still reaches the figure. A runtime of this kind that reports only credits, such as Kiro CLI, leaves its runs unmeasured under the same values.

A kind with the arrival `turn_end` reports each settled figure as exactly one `token_usage` event, without an API duration. The shared adapter layer emits that event, and the kind MUST NOT emit one of its own.

### Warnings for a kind without token figures

When the arrival of a configured kind is `none`, `sortie validate` warns about settings that cannot work: [token and money ceilings](../orchestration/spend-ceilings.md#checks-and-warnings) and [rates for the kind](../observability/pricing.md). No built-in kind has the arrival `none`. A kind that can carry a figure draws none of these warnings, and neither does a Kiro CLI session.

## How each kind counts

| Kind | Live source | Records source |
| --- | --- | --- |
| `claude-code` | Streamed messages while the turn runs, then the figures per model of the `result` events | The session journal |
| `codex` | The running total of the thread in `thread/tokenUsage/updated` | The rollout file of the thread |
| `agent-client-protocol` | The usage a prompt result carries, as the runtime's declaration reads it | The session records, for a runtime whose declaration names them |
| `mock` | Figures from its configuration | none |

- **`claude-code`.** The streamed figures are provisional until the `result` events settle the turn. A turn without those settles from the journal. A resumed process reports only its own requests. Each model entry of a `result` also has a cost in US dollars for the turn, which counts as that model's reported amount. The journal has no cost, so a turn it settles leaves the amount a lower bound.
- **`codex`.** A new thread counts from zero. On a resumed thread the runtime repeats its last total once, which is the starting point and counts nothing. A turn that was interrupted or ended without `turn/completed` settles from the rollout file. The reported model comes from the answer that opened the thread, and a `model/rerouted` notice replaces it.
- **`agent-client-protocol`.** The declaration is chosen once, from the name the runtime gives in its handshake. None reads the runtime's version to decide how spend is counted. Without a declaration of its own, a runtime runs under the default one, whose token figures are lower bounds. The default one also reads the cost in a `usage_update` as a [reported amount](#amounts-in-other-units), a running total over the session in the currency or unit that the update names. A declaration can also recognize, from the answer that opens a session, a session whose runtime makes requests that no source records. Each turn of such a session that reached the model is then a lower bound. Details are in the [protocol notes](../agent-client-protocol-adapter-notes.md).

Whether a run that a usage limit refused counts as a session when it has no token figure is in [When a refused run does not count](../orchestration/usage-limit-hold.md#when-a-refused-run-does-not-count).

## Turns with unaccounted spend

A turn has **unaccounted spend** when it reached the model and no figure was proven to cover the whole turn, or when its figure rests on an estimated starting point. What is missing is unknown, and Sortie does not estimate it. A turn with a partial figure still reports it. A turn without any figure adds no number and emits no `token_usage` event.

This is independent of "measured". A session can be measured and have such turns. One shared rule sets the mark, and each adapter supplies only the evidence:

| Shows that the turn reached the model | Does not show it |
| --- | --- |
| A message or a delta of one | Text the runtime writes itself, such as a cancellation notice |
| A reasoning item | A request-start announcement |
| A tool call | The user's own message, or a replayed one |
| A task event of a sub-agent | Session setup |
| A usage figure with tokens of this turn | A usage figure without tokens, such as a marker for a full context window |
| A compaction the runtime announces, if the declaration reads it | |

A figure covers the whole turn only when the runtime's completion signal for the turn implies it. So every turn that reached the model and was cut short has unaccounted spend, including one that ended to wait for a person's answer. A turn that ends at a token limit keeps the mark its earlier requests earned, and a prompt rejected with nothing before it has none. The token count of a sub-agent event is evidence only and never feeds a figure.

### When a later figure closes the gap

A completed turn without a covering figure is **coverable**, unless its starting point is estimated. Only a completed turn is: after a stop or a failure, the request in flight is missing from the runtime's saved totals.

A later turn **covers the session** when its covering figure is the runtime's running session total, or the complete total of its session records. It never does so in these cases:

- The session's starting point is estimated.
- An earlier turn left the records of a [child session](#child-sessions) uncounted.
- The live source reports per turn or per request, and the history of a resumed session was fixed only at the end of a turn.

The run keeps a count of turns with unaccounted spend, folded in order:

```text
for each turn result of the run:
  if its session differs from the previous result's session: coverable = 0
  if spend is unaccounted:
    unaccounted += 1
    if the turn is coverable: coverable += 1
    else: coverable = 0
  if the turn covers the session:
    unaccounted -= coverable
    coverable = 0
```

A count above zero in a run makes the total of the run and of its issue a lower bound, as an unmeasured run does for the issue.

## How a turn settles

The usage component counts each model request once, whichever source reports it. A turn that completed normally settles from the live source. It settles from the records instead when the live reading is missing or unusable, or when the records also hold requests that an earlier interrupted turn left uncounted.

The records are read for that, and also to split a figure by model and to fix the starting point when it is not known. A completed turn that needs none of this reads no records.

Each read of the records is bounded by the agent read timeout, a size of 64 MiB, and, for records read line by line, a line of 10 MiB. A read that is cut, dropped, or too slow is a failed read, never a complete one. A failed read leaves the live figure as it is, without the split.

### Turns that were cancelled or cut short

- **The records hold an amount for the turn.** It replaces the live figure of the turn, and the two are never added. The turn still has unaccounted spend, because the request in flight is in no figure.
- **The records hold nothing for the turn**, because the read failed, no starting point is known, or no record is new. The live figure stands as a lower bound. Without a live figure, the spend occurred and its amount is unknown.
- **The turn was cancelled before the runtime served output.** The live source settles it as usual.

A records source declares whether the runtime writes a record when a request completes or only when the turn ends. Late records can be missing after a kill. When such a runtime answers a cancellation, its live figure shows spend, and the records hold none of it yet, Sortie repeats the read until they do or the read timeout ends. Copilot CLI with a custom model provider is such a case: it writes its journal in one piece at the end of a turn, and a killed process can leave none.

A live source that reports each request under its own identity holds the greatest reading per identity, and the sum is the live figure. Only the report of the request that ended the turn settles it. Without that report the records replace the held readings. With nothing new there, the held readings stand as a lower bound. Such a source never covers the session.

### Missing and malformed counts

A count that is absent, `null`, negative, or not an integer makes the reading unknown, never zero. A runtime declaration may state that its runtime omits a counter that is zero. A reading that adds no input and no output tokens, on a turn that reached the model, is no figure.

### Resumed sessions and counter restarts

Some runtimes count over the whole session or process, so a resumed session can start with usage that is not this run's spend. Sortie subtracts the starting point from every reading:

- A session that the runtime created starts from nothing, and no records are read for it.
- For a counter over the session, the starting point is the figure the live source repeats on resume, else the total of the records the session already holds.
- The requests that the records of a continued session hold at the start are history. A later read never counts them as this run's spend. If that first read fails, the requests of the first turn cannot be told from history, so the turn settles only from the live source.

When no starting point is known, a counter over the session estimates it as the first reading less the request's own usage, or as all of the reading when the runtime names no such part. The turn then has unaccounted spend, unless the estimate is zero, which is exact. A session with an estimated starting point reports no later figure as covering it.

A reading below the previous one means that the counter restarted. The figure so far is kept. A counter over the session estimates its starting point again, by the same rule. A counter over the process counts the new reading in full, and that turn is not complete. No record counts after that until a later complete turn fixes a new starting point. A source that reports per turn has no restarts: a lower reading is a smaller turn. A reading of all zeros changes nothing for a session counter.

### Child sessions

A runtime can run part of a turn in a child session, for example for a sub-agent, and leave its requests out of the live figure. Where the declaration reads them, the child's own records count once, in the turn that ran it. The turn is complete only when every child completed, named its session, and had its records read.

## Provenance and completeness

The **provenance** of a figure is the list of sources that settled it, each with the way its reports arrived. The run records the union over its turns, the [credential check](#the-credential-check) included.

| Source | Meaning |
| --- | --- |
| `protocol` | The agent protocol's own messages on the session's standard streams. |
| `output` | The runtime's own output on those streams. |
| `journal` | The runtime's session records on its host. |

The way is `live`, `records`, or `pull`. No token figure settles by `pull`, which serves [usage windows](usage-windows.md). A live figure that includes child-session records lists both sources. The list is empty when no figure settled. It says where a figure came from, not how complete it is.

The **completeness** of a run is one stored value:

| Value | Condition |
| --- | --- |
| `unmeasured` | The run is unmeasured. |
| `lower_bound` | The run is measured and has at least one turn with unaccounted spend. |
| `complete` | Any other run. |

Every surface reads the stored value. For a run recorded before provenance was kept, the value is derived by the same rule from its stored columns, and its provenance and amounts read as unknown, never as an empty list. A database without these columns reads each of its runs that way, with no error and no warning. An aggregate is a lower bound when it includes a run that is `lower_bound` or `unmeasured`.

## Split by model

Runs are priced per model. An adapter whose runtime splits usage by model MUST carry the split through and MUST NOT put the sum under one model name. The split covers at most the figure's totals, counter by counter.

The orchestrator credits each usage figure once:

1. Each named model gets what its count adds to what the run already credited it, up to the increase of the whole figure.
2. The rest goes to the current model: the model of the `token_usage` event, else the model the run's events named last, else the configured model.

The parts add up to the run's totals. The same credits feed the token metric. An adapter reports model names in the runtime's own spelling, and only [pricing](../observability/pricing.md) maps them to price-table names.

A run stores its configured model and its reported model. They differ when a runtime resolves an alias or falls back to another model. A reported name never overwrites the configured one, and nothing compares the two.

## Counting in the orchestrator

The orchestrator keeps the highest value it has seen for each counter and adds only the increase. It does so for any event with a non-zero usage payload, not only for `token_usage`. The worker keeps the same figures on its own from every event it relays, self-review turns included.

### The credential check

The [credential check](credential-verification.md) before a run is a model request like any other. Its tokens, request count, unaccounted spend, amounts, and cost belong to the run. The working session counts from its own start, so the worker adds the check's figures to every later figure that is not zero.

The events of the check reach the orchestrator only as `token_usage` or `notification`, with the message `verifying the agent credential` and without a session identifier, a process identifier, tool fields, or usage windows. A run that skips the check because a fresh proof exists has no such spend and no such events.

### API requests and pending figures

The request count rises by one per `token_usage` event, and by nothing else. It is a measurement only when the arrival is `incremental` and either a figure has arrived or no turn has begun. Otherwise it is reported as unmeasured, not as zero. A `turn_end` kind counts turns, not requests.

`tokens_pending` is true when the arrival is `turn_end`, the session is measured, and the last event did not end a turn. The shown figure then leaves out the turn in progress.

## Writing the figures of a run

### While the run is active

The session's row in the session metadata table receives the token counters, the live cost estimate, and the count of turns with unaccounted spend. The [`cost_budget` tool](tools.md#cost_budget) reads them there. The row is written with a usage figure, at most once per issue every 2 seconds. These writes do not wait:

- The write with the figure that reaches the [token warning threshold](../orchestration/spend-ceilings.md), once per run.
- The write after the count of turns with unaccounted spend changes. It updates an existing row only.

So the row with the running dispatch's ID exists exactly when the session has reported a measurement that Sortie accepts. That is why the table has no "measured" column for tokens. It does have one for the request count, because a `turn_end` kind also creates the row and counts no requests.

### When the run ends

The run's row in the run history, its parts per model, and its [turn records](turn-records.md) are written together. Before that, the orchestrator reconciles its totals, model name, and request count with the worker's own. An event dropped on its way therefore cannot lower the recorded figures.

The exit first clears the dispatch ID in the session metadata and then writes the run's row, so that a reader does not count the run twice.

An unmeasured run is stored with zero in every token column. The reverse does not hold, because a measured run can have spent zero. How the "measured" flag is stored is in [Tokens](../storage/tables-runs.md#tokens).

## Amounts in other units

Some runtimes report spend in US dollars, another currency, or a unit of their own, such as credits or premium requests. Sortie keeps such an amount beside the token figure, in its own unit. It is never converted, and never added to a token count or to an amount in another unit.

An amount has a unit, the model it belongs to (empty when the source names none), a value that is cumulative over the run, and a lower-bound flag. The source declares whether it reports the amount per request, per turn, or as a running total over the runtime's session. A running total counts as its increase over what the session already counted for that unit and model from any source. So a request counts once.

- A value that is absent, `null`, not a number, or negative is unknown, never zero.
- Zero US dollars beside spent tokens is no amount, because a runtime that bills nothing for a request reports the same zero as one that does not report.
- For a continued session without a known starting amount, the first reading of a running total counts nothing.
- A child session's own amount is not counted.
- An amount that arrives outside a turn is not counted.

The flag is set when the run spent something that the amount leaves out: tokens of a model without an amount, tokens of no named model, a reading that is unknown, a running total that fell or started from an unknown point, or the tokens of a child session.

A run that reports only amounts stays unmeasured, adds nothing to a token or money total, and keeps its amounts. The orchestrator never lowers an amount or clears a flag, so a lost event does no harm. Only pricing reads an amount, and only one in US dollars, for a model that no price covers. No ceiling reads an amount in another unit.
