# Turn records: tokens, cost, and tool calls per turn

Each turn of a run has a record: its position from 1, the time it ended, its tokens per model, its cost in total and per token class, its tool calls, and its errors. The orchestrator makes the record when it applies an event that [ends a turn](events.md#event-types). The session view shows these records. How tokens are counted is in [Token usage](usage-accounting.md).

- **Tokens** are the increase of the run's totals per model since the previous record, with the usage of the ending event included. A model that spent nothing is left out.
- **Tool calls** are the `tool_result` events since the previous record. **Errors** are those that returned an error, plus one when the turn ended in `turn_failed` or `turn_ended_with_error`.
- **Spend before the first ending event**, the credential check included, belongs to the first record.
- **A lost ending event** folds its turn into the next record, so the records still add up to the run.

At the exit, usage and tool calls that arrive after the last ending belong to the last record. If a turn was started and its ending was never applied, or a run has spend or tool calls and no record, one record is made at the exit, with the run's completion time. It counts no error for its own end. A run with no turn, spend, or tool call has no record.

An unmeasured turn keeps its time, tool calls, and errors, and has no token or cost figure. The unmeasured turns of a run come before its first measured one. A record stores no completeness: it reads the run's, so a turn never looks complete while its run does not.

## Cost of a turn

The cost of a run is divided over its turns, and the parts add up to it within $0.000001:

1. The cost of each priced model is spread over the turns that used the model, weighted by the tokens of each class and the rate that priced it. Fresh input is the input class.
2. A model priced by an amount the agent reported has no rates, so its cost is spread by token counts.
3. The results are scaled to the cost of the run. This changes something only where the model costs do not add up to it, as under a [rate per agent kind](../observability/pricing.md).

A class without a rate costs nothing. A turn that used only an unpriced model costs 0 in a run that has a cost. An unmeasured turn has no cost, and neither has any turn of a run that is `unpriced` or `unmeasured`.

## Where turn records live

The records of a running session are in memory. They are published at each turn end, and when the count of turns with [unaccounted spend](usage-accounting.md#turns-with-unaccounted-spend) changes after the first record. Each publication is priced as if the run ended then, and a change of rates alone republishes nothing. A reader gets a copy and never delays the orchestrator.

At the exit the records are priced with the run, written once in the transaction of the run's row, and only then released from memory. If that write fails, they are lost with the row, and a crash loses them with the run. Nothing changes or reprices a stored record. They are kept as long as the row, and event pruning does not delete them. No ceiling reads them. A recorded CI failure and a run older than turn records have none.
