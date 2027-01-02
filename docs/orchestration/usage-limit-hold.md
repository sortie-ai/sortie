# Provider usage limits and the usage-limit hold

An agent provider can refuse a turn because an allowance of the account is used up, for example a five-hour or weekly window of a subscription. Sortie then waits for the reset instead of spending sessions on further refusals: the refused issue retries at the reset, and a hold stops new sessions of the same agent kind or model until then.

The limit belongs to the provider. The operator's own limits are [spend ceilings](spend-ceilings.md).

## How a refusal is recognized

The agent adapter recognizes the refusal and ends the turn with the error kind `usage_limit`. The error carries the reset time, if the runtime reported one, and whether the exhausted allowance covers only the model that the run used. A refusal during the [credential check](../agents/credential-verification.md) counts as well. Which signal of a runtime is a refusal is in the notes of that runtime, for example [Claude Code](../claude-code-adapter-notes.md), [Codex](../codex-adapter-notes.md), and the [protocol runtimes](../agent-client-protocol-adapter-notes.md).

A protocol runtime is recognized by structured members that the runtime itself produces, never by message text, a status code, or a body that the provider wrote. Its refusal outranks a token limit. A turn that ended as `cancelled` stays canceled. A refusal in a form without such a member keeps its ordinary error, and the run is retried with backoff.

## When the limit resets

Sortie accepts a reported reset only when it lies in the future, and waits at most 7 days from the refusal. Without an accepted reset the issue takes the ordinary [backoff](retry-and-backoff.md#delay-before-a-retry), and no hold begins.

The reset follows the clock of the host where the runtime ran. On an [SSH worker](../agents/ssh-workers.md), a difference between the two clocks shifts it.

When a runtime reports usage windows instead of a time, the reset is the latest one among the exhausted windows that gate the request, because a request passes only when each of them has room. Windows that name another model than the configured one do not count; without a configured model, every window does. If a gating window is exhausted and its next reset is unknown, no reset is known.

For a protocol runtime the reset comes from the first of these sources that supplies one:

1. The retry delay in the runtime's own record of the failure, counted from the time of the failure. It is used only when the record names the same error as the refusal.
2. The delay in the refusal itself, counted from its arrival.
3. The exhausted windows that Sortie reads at the end of the turn, for refusals that concern such a window.

A source that fails, times out, or finds nothing supplies no reset.

### Resets of each protocol runtime

| Runtime | What supplies the reset |
| --- | --- |
| OpenCode | The delay the provider sent. For allowances that the OpenCode console meters, also the console's windows, which belong to the workspace and name no model. `provider.quota` takes no console window, because any provider can send it. |
| Copilot CLI | The quota windows, for a refusal of type `quota`. A `rate_limit` has none, because no quota report shows it. |
| Gemini CLI | The model's bucket. With `agent-client-protocol.model` set, only that bucket counts; without it, every bucket does, because the runtime may use another model than it shows. Sessions on an API key or Vertex have no bucket. |
| Kiro CLI | The credit window, which resets on the billing date at 00:00 UTC. |

- Gemini refuses only after its own silent retries, which can take several minutes. With `agent-client-protocol.model` set, a `429` that came from a limit per minute finds the bucket not exhausted and gets no reset.
- Kiro's credit window can outlast a daily or hourly refusal of an account with overage enabled. Whether Kiro reports credits above the limit for such an account is not established. The 7 days bound the wait.
- Copilot reports a refusal only to a client that subscribed to it. Sortie subscribes when `agent.command` names `copilot` or `@github/copilot`. Behind a wrapper script with another name, the refused turn ends as successful. The same happens when the runtime drops the event because its queue is full.

### Refusals that stay unrecognized

These arrive without a structured member, or look like something else, and keep their ordinary outcome:

- An overage of Kiro's default engine, which arrives as a bare `-32603`.
- A throttle or capacity shortage of Kiro's default engine, which a `retry_warning` precedes. A usage limit that the service answers with HTTP 429 looks the same, and so does a refusal after a throttle in the same turn.
- A Gemini quota error during chat compression, which arrives as code `500`.
- A Copilot refusal on a launch without the subscription.

If Copilot switches to another model by itself after a refusal and finishes the turn, the turn reads as refused. No capture has shown such a switch.

## The retry of the refused issue

The retry is due at the reset of the hold, or after the ordinary backoff if that is later. The backoff sets the pace when a provider keeps refusing and names a near reset each time. The attempt number counts up as after any error. The log record is `worker run refused by usage limit, retrying at reset`, at `Warn`.

If another retry already waits for the issue, that one stays and the hold is recorded all the same.

## The hold

A hold stops new sessions. A running session goes on, with all of its turns.

**What it covers.** A refusal that covers only the model of the run holds the agent kind on that run's configured model. Any other refusal holds the kind on every model. Each spelling of a model in the configuration is a model of its own, and a run without a configured model counts as its own entry too.

**How it begins and grows.** The first refusal begins the hold. A later reset under an active hold moves the end and keeps the start. An earlier or equal one changes nothing. After its reset a hold has no effect, and the next refusal begins a new one. Sortie logs `agent kind held by usage limit` at `Info` when a hold begins or moves.

**Who waits, and until when.** A dispatch meets the hold of its kind and the hold of its model, and waits for the later of the two.

| Dispatch | May start |
| --- | --- |
| The refused issue's own retry | At the reset |
| A candidate of a poll, or any other retry | One `polling.interval_ms` after the reset |
| A retry that an operator [requested](retry-and-backoff.md#retry-on-request) | At once, as the one way to test the limit before its reset |
| A candidate or retry on another agent kind, or on another model when one model is held | Not affected |

The refused issue thus tests the provider first. Without the extra interval, a provider that refuses again would refuse all waiting issues at once.

A candidate that waits takes no slot, and the poll goes on to the next one. It appears among the held issues with the reason `usage_limit` and the reset ([held issues](polling-and-selection.md#held-issues)). A waiting retry fires again when the hold ends for it, with its attempt number.

**How it ends early.** A run that started after the hold began and exits normally proves that the allowance is open. It lifts the hold of its agent kind and the hold of its configured model (`usage limit hold cleared`). A run that started before the hold proves nothing about the window after it, and a run on another model proves nothing about a hold on one model.

**Restart.** Holds are stored and loaded at the start, and the retry keeps its due time. If a hold cannot be stored, it still applies until the process ends.

## Under `--once`

A refusal with a reset records the hold, releases the claim, and schedules no retry (`worker run refused by usage limit, releasing claim`). The next run finds the stored hold.

A retry that an earlier process stored for the reset is different: the run [waits until it is due](once-mode.md#what-the-run-waits-for).

## When a refused run does not count

A refused run that did no work is recorded as `usage_limited`, and [`agent.max_sessions`](spend-ceilings.md) does not count it. All of these must hold:

- The refusal has an accepted reset.
- No turn of the run made a model request that no figure covers.
- The run counted no output token.
- The run's token figure is measured, or the runtime is known to show every model request it makes in a turn, its own requests included.

Every other refused run is recorded as `failed` and counts. A missing token figure alone is not read as zero, because a runtime can make requests that it does not show. Such a run still retries at the reset and begins the hold.

| Protocol runtime | A refused run without a token figure |
| --- | --- |
| OpenCode | Does not count under the conditions above, because the runtime shows each request. It counts in a session whose figures are a lower bound, for example with title generation on. |
| Copilot CLI | Counts. No figure covers the runtime's compaction request, and the error text marks the turn. |
| Gemini CLI | Counts. No source records the runtime's own requests, such as model choice and compression. |
| Kiro CLI | Counts. It reports no token figure, and nothing shows what a failed turn spent. |

A new adapter claims this exemption by setting `ShowsRequests` on the limit that it reports. The protocol transport clears it in a session whose live figures are a lower bound.

Runs that do not count meet no session ceiling. A provider that keeps refusing is therefore asked again at the pace of the backoff, for as long as the issue stays active.

## One notification per refusal episode

An episode is a row of refusals of one issue without another result between them, with or without a reset. Only the first refusal publishes `session.failed`. The retries inside the episode publish no `session.started`, and a repeated refusal publishes no second `session.failed`.

The episode ends with the first exit that is not a refusal, or when the issue is left without a retry. Sortie marks the retry with it, also a retry that was already waiting when the refused run ended. The mark is stored with the retry, so a restart does not begin a new episode. The mark says that the event was routed, not that it was delivered.
