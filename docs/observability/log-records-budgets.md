# Log records of budgets and spend ceilings

These log records tell which ceiling held or stopped work, and on which figures: the budget of an issue, a ceiling during a run, and the spend ceilings of the instance. What a ceiling does is in [Spend ceilings](../orchestration/spend-ceilings.md).

"Level" is D, I, W, or E for `debug`, `info`, `warn`, or `error`. Which records are listed, and which fields the tables leave out, is in [Logging](logging.md#which-records-are-documented).

## Budget of an issue

Token figures in these records are uncached tokens, so reads from the prompt cache are not in them. Dollar figures are [estimates](pricing.md).

| Message | Level | When | Attributes |
| --- | --- | --- | --- |
| `candidate held by budget ceiling` | W | The poll tick found a ceiling reached. Once per hold and reason. | `reason`, `used_sessions`, `budget_sessions`, `used_tokens`, `budget_tokens`, `used_usd`, `budget_usd`, `ceiling_setting` |
| `effort budget exhausted, blocking re-dispatch` | W | A retry found the session ceiling reached. | `reason`, `count`, `max_sessions` |
| `token budget exhausted, blocking re-dispatch` | W | A retry found the token ceiling reached. | `reason`, `used_tokens`, `budget_tokens`, `used_sessions`, `budget_sessions` |
| `money budget exhausted, blocking re-dispatch` | W | A retry found the money ceiling reached. | `reason`, `used_usd`, `budget_usd`, `used_sessions`, `budget_sessions` |
| `token budget cannot be fully evaluated, allowing dispatch` | W | The known spend is below the ceiling, but some is unknown. | `used_tokens`, `budget_tokens`, `unmeasured_sessions`, `unaccounted_turns` |
| `money budget cannot be fully evaluated, allowing dispatch` | W | The same for the cost. | `used_usd`, `budget_usd`, `unmeasured_sessions`, `unaccounted_turns`, `partial_sessions`, `unpriced_sessions` |
| `token budget exhaustion query failed, retaining previous set`, `money budget exhaustion query failed, retaining previous set` | W | The spend could not be read. The holds stay as they were. | `error` |
| `budget hold notice failed` | W | That comment failed. | `error` |

- `candidate held by budget ceiling` carries the token pair and the money pair only when that ceiling was evaluated for the issue. A retry writes its own record instead of this one.
- Both "cannot be fully evaluated" records come once per issue while the poll tick keeps finding the gap, and at each evaluation of a retry.

## Ceilings during a run

| Message | Level | When | Attributes |
| --- | --- | --- | --- |
| `run stopped by token ceiling` | W | The run ended because it reached the token ceiling. | `reason`, `used_tokens`, `budget_tokens`, `issue_tokens_completed`, `session_tokens`, `sum_source`, `ceiling_setting` |
| `run stopped by money ceiling` | W | The run ended because it reached the money ceiling. | `reason`, `used_usd`, `budget_usd`, `issue_cost_completed`, `session_cost_usd`, `cost_complete`, `sum_source`, `ceiling_setting` |
| `token warning threshold reached` | W | The issue reached `agent.token_warning_percent`. Once per run. | `used_tokens`, `warning_tokens`, `budget_tokens`, `issue_tokens_completed`, `session_tokens`, `ceiling_setting`, `warning_setting` |
| `token ceiling cannot bound this run` | W | At the dispatch: no source of this agent kind counts tokens. | `agent_kind`, `usage_arrival`, `budget_tokens`, `error` |
| `prior token spend unknown, token ceiling bounds this session only` | W | At the dispatch: earlier spend could not be read. | `error`, `budget_tokens` |
| `prior spend unknown, money ceiling bounds this session only` | W | The same for the money ceiling. | `budget_usd` |
| `in-flight token ceiling check failed, run continues` | W | The ceiling seems reached, and the read that confirms it failed. Once per run. | `error`, `budget_tokens` |
| `in-flight money ceiling check failed, run continues` | W | The same for the money ceiling. | `error`, `budget_usd` |
| `run reported no token usage, token ceiling could not bound it` | W | At the end: the kind can count tokens, but the run reported none. | `agent_kind`, `usage_arrival`, `budget_tokens` |

The figures of a stop and of the warning are those of the moment when Sortie decided. `sum_source` is `confirmed_read` when a read of the history established the earlier spend, and `session_spend_alone` when the session reached the ceiling by itself. With `confirmed_read`, `unmeasured_sessions` and `unaccounted_turns` are present too.

A dispatch writes at most one of `token ceiling cannot bound this run` and `prior token spend unknown, token ceiling bounds this session only`. When both apply, it is the first, with the failed read in `error`.

## Spend ceilings of the instance

These records carry no issue. `window` is `daily`, `weekly`, or `monthly`.

| Message | Level | When | Attributes |
| --- | --- | --- | --- |
| `spend ceiling reached, holding dispatch` | W | The ceiling of a window holds every new start. Once per hold. | `window`, `used_usd`, `used_usd_complete`, `budget_usd`, `ceiling_setting`, `resets_at` |
| `spend ceiling hold ended` | I | The window reset, the ceiling was raised or turned off, or the estimate fell. Once per hold. | `window`, `budget_usd`, `used_usd`, `ceiling_setting`, `dispatch_held` |
| `spend ceiling cannot be fully evaluated, allowing dispatch` | W | The known spend is below the ceiling, but some is unknown. | `window`, `used_usd`, `budget_usd`, `unmeasured_sessions`, `unaccounted_turns`, `partial_sessions`, `unpriced_sessions` |
| `spend ceiling check failed, keeping the last result` | W | The spend could not be read. | `window`, `error` |

`dispatch_held` is true while another window still holds. A ceiling that was turned off has a `budget_usd` of `0` and no `used_usd`. The record of an incomplete figure comes once per window, and again after the figure was complete or the window held.
