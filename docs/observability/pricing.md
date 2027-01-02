# Pricing: `token_rates` and `price_table`

Sortie estimates in US dollars what each run cost, from its tokens per model and a rate per million tokens. It records the estimate with the run, and the dashboard, the JSON API, `sortie stats`, and the money ceilings all use that figure. This page holds the settings of the rates, the order in which sources of rates apply, and the rules of the estimate.

Without any setting, Sortie downloads a public price table and carries a copy of one in its binary. What a ceiling does with a cost is in [Spend ceilings](../orchestration/spend-ceilings.md), and how tokens are counted is in [Usage accounting](../agents/usage-accounting.md).

```yaml
token_rates:
  claude-sonnet-4-5:
    input_per_mtok: 2.70
  my-local-model:
    input_per_mtok: 0.50
    output_per_mtok: 1.50
    cache_read_per_mtok: 0.05
    cache_write_per_mtok: 0.60
price_table:
  fetch: false
```

The first entry changes one rate of a model that the price tables list. The second prices a model that no table lists.

## Settings of `token_rates`

`token_rates` is a map. A key that names a registered agent kind, such as `claude-code`, makes a [kind entry](#kind-entries). Any other key names a model and makes a [model entry](#model-entries).

Each rate is a number in US dollars per million tokens, `0` or more. None has a default or an environment variable. Changes apply on [reload](#reload).

| Key of an entry | Price of | When it is not set |
| --- | --- | --- |
| `input_per_mtok` | Fresh input: input without cache reads and cache writes | Kind entry: the entry prices nothing. Model entry: the rate of the price table. |
| `output_per_mtok` | Output | As for `input_per_mtok` |
| `cache_read_per_mtok` | Input read from the prompt cache | Kind entry: `input_per_mtok`. Model entry: the rate of the price table. |
| `cache_write_per_mtok` | Input written to the prompt cache | As for `cache_read_per_mtok` |

A rate of `0` is valid and prices its tokens at $0.00. `null` counts as not set.

### Faults in `token_rates`

A fault in `token_rates` never stops a start and never fails a load. It is a warning in `sortie validate`, without an effect on the exit code, and a `warn` record in the log of the service and of a dry run.

| Check | Cause | Effect at a start |
| --- | --- | --- |
| `token_rates` | The value is not a map. | No entry is in force. |
| `token_rates` | An entry is not a map. | The entry sets no rate. |
| `token_rates` | A rate is not a number, is negative, or is not finite. A number in quotes is not a number. | The rate counts as not set. |
| `token_rates` | An entry has an unknown key. | The key is ignored. |
| `token_rates` | The key of an entry is the empty string. | The entry is dropped. |
| `token_rates` | A kind entry lacks the input or the output rate. | The entry prices nothing. |
| `token_rates.per_kind` | A kind entry exists. | Pricing per model is off for that kind. |
| `token_rates.model_incomplete` | No price table lists the model of a model entry, and a rate is missing. | The entry prices only the classes it sets. |

`token_rates.model_incomplete` looks at the table of `price_table.replace_file`, else at the embedded table while that is on. It ignores downloaded tables, so that `sortie validate` and the service agree.

A complete kind entry for an agent that can report no tokens has no effect. `sortie validate` says so under the check `agent.kind.no_cost_estimate`.

## Settings of `price_table`

`price_table` is a map. Changes apply on [reload](#reload).

| Key | Type | Default | Environment variable | Effect |
| --- | --- | --- | --- | --- |
| `embedded` | boolean | `true` | none | `false` leaves out the table in the binary. |
| `fetch` | boolean | `true` | `SORTIE_PRICE_TABLE_FETCH` | `false` turns the download of the shared table off. |
| `fetch_url` | string | the [published LiteLLM table](https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json) | none | Address of the shared table. |
| `replace_file` | path | not set | none | File with a table of your own, used instead of the shared and the embedded table. |
| `replace_url` | string | not set | none | Address of a table of your own, used instead of both once it is downloaded. |

- `replace_file` and `replace_url` exclude each other.
- `fetch`, in the file or in the environment, governs only the download from `fetch_url`. `replace_url` is downloaded whenever it is set.
- The shared table is downloaded while `fetch` is on, also when a table of your own is in force.
- `$VAR` is resolved in the three string keys. In `replace_file`, `~` is expanded too, and a relative path starts at the directory of `WORKFLOW.md`.
- An empty `fetch_url` written as such takes the default address.

### Errors in `price_table`

Unlike a fault in `token_rates`, an error here stops a start, fails `sortie validate`, and makes a reload keep the previous configuration. Sortie never falls back to another table. A start prints the message after `sortie: config:`.

| Message | Cause |
| --- | --- |
| `price_table: expected map, got <type>` | The value is not a map. |
| `price_table.<key>: expected boolean, got <type>` | `embedded` or `fetch` is not `true` or `false`. |
| `price_table.<key>: expected string, got <type>` | `fetch_url`, `replace_file`, or `replace_url` is not a string. |
| `price_table.<key>: resolved to empty (check environment variable)` | One of these three keys is a `$VAR` that is unset or empty. For `fetch_url`, this also applies while `fetch` is off. |
| `price_table: replace_file and replace_url are mutually exclusive` | Both are set. The check is `price_table.replace_conflict`. |
| `price_table.replace_file: <file>: <reason>` | The file cannot be read or is not a [valid table](#format-of-a-price-table). |

The load does not check whether an address can be requested. An address that cannot fails each try with the log record `price table download failed`.

## Where a rate comes from

Sortie splits the tokens of a run into one share per model. Each share takes its rates from the first of these sources that knows the model:

1. `token_rates`: the kind entry for the agent kind of the run, else a model entry.
2. The shared table, once a download of it was accepted and while `price_table.fetch` is on.
3. The embedded table, while `price_table.embedded` is on.

A table of your own takes the place of the second and the third source. With `replace_file` that is so from the start. With `replace_url` it begins when a download was accepted or a kept copy of it exists, and until then the second and the third source price. Entries in `token_rates` apply over a table of your own too.

The first table that lists the model supplies all of its rates. A rate missing there is not taken from a later table.

A share that no source prices has one more chance: the [amount the agent reported](#amounts-an-agent-reports).

While nothing is available, neither an entry nor a table, each measured run that spent tokens is `unpriced` unless its agent reported an amount in US dollars. A measured run that spent nothing still costs `0`.

### Kind entries

A kind entry prices every model of its agent kind alike, before every model entry and every table. It needs both the input and the output rate. It prices all shares of a run together, on their summed tokens.

An incomplete kind entry blocks the other sources too: the runs of its kind are `unpriced`, unless the agent reported an amount.

### Model entries

A model entry applies to the models that match its key, by the first of these steps that finds one:

1. The name equals the key.
2. The name and the key [map to the same entry](#matching-of-model-names) of the table that lists the model.
3. No table lists the model, and the name equals the key apart from letter case and a dot or hyphen between two digits.

When two entries match at the second or the third step, neither applies. A name that is only the beginning of a key never matches.

An entry for a model that a table lists may set any of the rates and takes the others from that table. An entry for an unlisted model SHOULD set all of them.

## Matching of model names

Runtimes and tables write the same model in different ways. One rule maps the name from every agent kind, and the key of a model entry, to a key of a table:

1. The key that equals the name.
2. The one key that equals it apart from letter case and a dot or hyphen between two digits: `claude-opus-4.6` finds `claude-opus-4-6`. If two keys do, the name matches nothing.
3. For a name `provider/model`, the one entry that the table lists for that model under that provider: `anthropic/claude-sonnet-4-5` finds `claude-sonnet-4-5`. The rule knows other names of some providers, so `google/gemini-2.5-pro` finds `gemini/gemini-2.5-pro`. If two entries fit, the name matches nothing.

Matching never guesses. `claude-sonnet-4` never gets the rates of `claude-sonnet-4-5`, and a provider that the rule does not know stays unmatched, because a reseller can charge many times the list price. A name in angle brackets is not a model: runtimes put it on messages they write themselves.

A model without a match leaves its share without a price. One model entry in `token_rates` fixes that.

## How a share is priced

- Fresh input, cache reads, cache writes, and output are each priced once at their own rate. Fresh input is the input less both cache counts, and never below zero.
- Only a kind entry uses the input rate for a missing cache rate. Without `cache_read_per_mtok` it therefore overstates the cost of cache reads, which money ceilings count too. Set that rate, or use a model entry. In every other case, a class of tokens without a rate adds nothing to the cost.
- The cost of a run is the sum of its shares. Under a complete kind entry it is the price of the summed tokens, and the shares, which are also recorded, need not add up to it.

### Status of a cost

| Status | Meaning |
| --- | --- |
| `estimated` | Everything the run spent has a price. |
| `partial` | The cost is a lower bound. |
| `unpriced` | The run spent tokens, and none of them has a price. |
| `unmeasured` | The agent reported no token usage. |

A cost is `partial` in these cases:

- A share, or a class of its tokens, has no price while another has one.
- An amount that priced a share is itself a lower bound.
- A turn of the ended run spent tokens that the agent did not report.

A run that reported a total without classes is `unpriced`. A measured run that spent nothing costs `0` and is `estimated`, or `partial` when it has such an unreported turn.

### Amounts an agent reports

Some agents report what they spent. Sortie records each amount in the unit the agent used, and uses it as a price only for a share that no rate prices, and only when it is in US dollars.

- An amount that names a model belongs to the share of that model.
- An amount that names none belongs to the run's share only when the run used a single model and no amount in US dollars names one.
- The share is `estimated` at the amount, or `partial` when the amount is a lower bound.
- An amount never replaces or completes a price that the rates give.

An amount in another unit, such as credits, prices nothing and counts toward no limit. The JSON API and the dashboard show such amounts in their own unit, and `sortie stats` shows none.

## The cost is recorded with the run

When a run ends, Sortie prices it under the rates in force and stores the cost in the write that stores the run. Every surface reads that figure. A new rate, a reload, a restart, an upgrade, or a new price table never changes a recorded cost.

For each share, Sortie records its cost, its status, the classes without a rate, and where the price came from:

| Source | Rates from | Recorded version |
| --- | --- | --- |
| `operator` | `token_rates` | A digest of `token_rates`. If some rates came from a table, a `+` and the version of that table follow. |
| `operator` | A table of your own | A digest of its content |
| `fetched` | The shared table | A digest of its content |
| `embedded` | The table in the binary | Its upstream revision |
| `agent` | The amount the agent reported | none |

The digest of `token_rates` covers the values only. Comments, order, and the spelling of a number do not change it.

**Running sessions.** The cost of a running session is a live estimate under the rates in force, by the same rules with two exceptions. Turns that the agent did not report do not make it `partial`. Before its first tokens it is `unpriced` when nothing prices its model, where an ended run costs `0`. Such a session has spent nothing, so it does not make the cost of its issue `partial`. The write at the end of the run fixes the cost.

**Runs from before costs were recorded.** The first start that can record costs prices them once, under the rates in force at that start, by the tokens per model or else under the model the agent reported or the configured one. If that fails, the start goes on and logs `failed to record costs of earlier runs`. The runs read as `unpriced` until a later start prices them. The rule for each kind of row is in [Rows priced at a start](../storage/tables-runs.md#rows-priced-at-a-start).

One component holds every rule on this page, and only the orchestrator prices runs. The `cost_budget` tool, the HTTP server, and `sortie stats` MUST use the recorded or live figure and never price on their own.

`GET /api/v1/state` serves costs unrounded, also those of a budget hold and of a spend window.

`GET /api/v1/prices` serves the state of each source and the rates in force for each model that a recorded run used or that the workflow file names for an agent kind it can reach: through `agent.kind`, `dispatch.default`, or a dispatch rule. The Prices screen shows them. A rate that comes from a price table is rounded to 10 significant digits there.

A reload that fails because of `price_table.replace_file` shows there as a failing source, but only while the configuration in effect names a `replace_file`. A reload that adds the key with an unusable file, or that fails for another reason, shows in the [health checks](health-checks.md#workflow-check) and not there.

## Download of a price table

Sortie downloads the shared table, and the table of `replace_url` if it is set, when it starts and 24 hours after each success. Downloads never block or fail a start, a dispatch, or a reload.

- **Retry.** After a failure Sortie tries again after 1 minute. The wait doubles with each further failure, up to 1 hour. An address that always fails gets at most 29 requests in the first 24 hours, and 24 a day after that.
- **Start.** Each start tries at once, whatever the age of the kept copy.
- **Bounds.** A try fails after 2 minutes, above 32 MiB, and on any status other than `200`.
- **Log.** A success logs `price table downloaded`, a failure `price table download failed`.

A new table affects running sessions and runs that end later.

### Format of a price table

A table is a JSON object in the format of the LiteLLM file `model_prices_and_context_window.json`. Sortie reads the provider and four rates per token of each entry: `input_cost_per_token`, `output_cost_per_token`, `cache_read_input_token_cost`, and `cache_creation_input_token_cost`.

A table is valid when it parses, each rate is a finite number of `0` or more, and at least one entry has a rate. This applies to a downloaded table and to the file of `replace_file`.

### Checks against the previous table

A downloaded table is compared with the last table accepted from the same address, so that a damaged answer does not replace good prices:

- It is refused when fewer than half as many entries have a rate.
- An entry with a rate that fell to zero keeps its previous rates.

The first shared table is compared with the embedded one, even when `embedded` is `false`. The first table from `replace_url` and the file of `replace_file` are compared with nothing. Your own table is never compared with the shared one.

### Kept copies

Each accepted download is kept in a file beside the database. Its name is the path of the database followed by `.price-table-shared.json` or, for `replace_url`, `.price-table-operator.json`. A start loads the copy, so prices survive a restart without a network.

A copy prices only while its download is configured with the address it came from. So with `fetch: false`, a copy from earlier does not price. A copy that cannot be read is ignored with the record `stored price table ignored`.

The time of the next try and the count of failures are in memory only, and a restart drops them.

### What the request sends, and what Sortie trusts

The download of the shared table is the only request Sortie makes that belongs to no configured integration. To prevent it, set `price_table.fetch: false` or `SORTIE_PRICE_TABLE_FETCH=false`. Without `replace_url`, Sortie then makes no request on its own account.

- The request carries no data about runs, no configuration, and no text of the operator except the address.
- It follows `HTTPS_PROXY`, `HTTP_PROXY`, and `NO_PROXY`.
- A redirect from an `https` address to one without `https` fails the try. An `http` address is requested as written.
- Log records and `GET /api/v1/prices` show scheme, host, and path of an address, never a user name, password, or query. The kept copy holds only a digest of the address.

Sortie checks the form of a table, not its truth. With `https` it knows the host that answered, but not who wrote the content. Money ceilings use the estimate, so a forged lower rate lets spending pass a ceiling. For reviewed prices, point `fetch_url` at a fixed revision or an internal mirror, use `replace_file`, or turn the download off.

### The embedded table

The binary carries a snapshot of the LiteLLM table at one upstream revision, with the copyright and license notice of its source. It keeps every model entry with its provider and the four rates, so it prices each name as the full file would. The date of its rates is the date of the upstream commit.

`make price-table` refreshes the snapshot to the newest upstream commit that changed the file, and a scheduled workflow opens a pull request with the result. A refresh MUST pass the check of a downloaded table against the snapshot it replaces. A release embeds the snapshot in its source.

## Reload

`token_rates` and `price_table` change with a reload of `WORKFLOW.md`, and the file of `replace_file` is read again on every load. New rates apply to running sessions and to each run that ends later.

A reload that fails keeps all previous rates. In a reload that succeeds, a fault in `token_rates` keeps what was in force:

- If `token_rates` is not a map, every entry stays.
- If an entry is not a map or holds an invalid rate, the whole entry keeps its previous rates. An entry that is new in this reload is read as at a start.
- Every other entry applies.

## An estimate, not a bill

The estimate can differ from the invoice of the provider. The four rates do not express:

- higher prices for a long context, and the price of one-hour cache writes;
- batch, flex, and priority tiers, and surcharges for data residency;
- negotiated discounts and subscriptions;
- fees for tools such as web search.
