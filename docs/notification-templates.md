# Notification templates reference

This page is generated from the contract table of the notification renderer. It lists every name a notification template can use, and the order of the entries follows the table.

The view version is 1. Plural rules follow CLDR version 32.

## Entry keys

An entry of a `notifications` list takes `templates`, a map from event type to a template, and `locale`, a BCP 47 language tag that selects the plural rules.

## Common values

Every event offers these in the operator view and the public view.

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `event` | string |  |  | The event type |
| `severity` | string | `info`, `warning`, `critical` |  | The severity of the event |
| `issue` | string |  |  | The display form of the issue identifier |

An event whose facts take variant shapes also offers `case`, whose closed set is the case names of the event.

## Operator-only values

The operator view of `slack`, `telegram`, and `discord` adds the object `run`. The public view of `tracker_comment` never holds it.

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `run` | object |  |  | The run that produced the event |
| `run.session_id` | string |  | yes | The session identifier, empty until one is accepted and on an event no dispatch produced |
| `run.dispatch_id` | string |  | yes | The dispatch identifier, empty on an event no dispatch produced |
| `run.attempt` | int |  |  | The retry or continuation attempt, 0 on the first run and on an event no dispatch produced |
| `run.has_attempt` | bool |  |  | Whether the notification carries an attempt, false on the first run and on an event no dispatch produced |
| `run.agent` | string |  | yes | The dispatch-frozen agent kind, empty when none is resolved and on an event no dispatch produced |
| `run.source` | string |  | yes | The Sortie instance, the host name by default, empty when the host name is unknown |
| `run.sent_at` | string |  |  | The send time |
| `run.chain_id` | string |  | yes | The stage chain identifier, empty except on a stage event |

No dispatch produces an escalation event, `auto_merge.merged`, `budget.held`, or `handoff.held`.

## Events

### `session.started`

The event offers no values beyond the common ones.

### `session.completed`

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `elapsed_seconds` | float (seconds) |  |  | Run time |
| `turns` | int |  |  | Turns taken |
| `retry_scheduled` | bool |  |  | The issue is re-queued |

### `session.stopped`

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `elapsed_seconds` | float (seconds) |  |  | Run time |
| `turns` | int |  |  | Turns taken |
| `stop_reason` | string | `blocked`, `needs-human-review`, `no-change-needed` |  | The soft stop the agent signaled |
| `agent_text` | string |  | yes | The agent's statement, masked of registered secrets, empty when the agent gave none |

### `session.failed`

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `elapsed_seconds` | float (seconds) |  |  | Run time |
| `retry_scheduled` | bool |  |  | A retry is scheduled |
| `next_attempt` | int |  |  | The scheduled attempt, 0 when no retry is scheduled |

### `escalation.ci_failure`

#### Case `exhausted`

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `ref` | string |  |  | The commit under test |
| `attempts` | int |  |  | CI-fix continuations run |
| `failing_count` | int |  |  | Failing checks |
| `has_failing_checks` | bool |  |  | failing_count is above zero |
| `checks` | list of object |  |  | Every check run, in result order |
| `checks.name` | string |  |  | The check name |
| `checks.conclusion` | string |  |  | The conclusion the forge reports, an open set |
| `checks.details_url` | string |  | yes | The details link, empty when none |
| `checks.failing` | bool |  |  | Whether the check failed |
| `failing_check_names` | list of string |  |  | The names of the failing checks |

#### Case `triage`

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `ref` | string |  |  | The commit under test |

#### Case `handoff`

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `ref` | string |  |  | The commit under test, or the branch when no commit is known |
| `attempts` | int |  |  | CI-fix continuations run |
| `failing_count` | int |  |  | Failing checks |
| `has_failing_checks` | bool |  |  | failing_count is above zero |
| `checks` | list of object |  |  | Every check run, in result order |
| `checks.name` | string |  |  | The check name |
| `checks.conclusion` | string |  |  | The conclusion the forge reports, an open set |
| `checks.details_url` | string |  | yes | The details link, empty when none |
| `checks.failing` | bool |  |  | Whether the check failed |
| `failing_check_names` | list of string |  |  | The names of the failing checks |
| `reason` | string | `limit_reached`, `fixes_used_up`, `fix_refused`, `triage`, `merge_conflict`, `checks_unreadable`, `other_app_failed`, `commit_missing`, `pull_request_closed`, `write_refused` |  | Why the handoff needs a person |

### `escalation.review_comments`

#### Case `exhausted`

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `pr_number` | int |  |  | The pull request |
| `branch` | string |  |  | The pull request branch |
| `turns` | int |  |  | Continuation turns run |

#### Case `triage`

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `pr_number` | int |  |  | The pull request |

### `escalation.bot_review`

#### Case `exhausted`

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `pr_number` | int |  |  | The pull request |
| `turns` | int |  |  | Continuation turns run |

#### Case `triage`

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `pr_number` | int |  |  | The pull request |

### `escalation.merge_conflicts`

#### Case `exhausted`

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `pr_number` | int |  |  | The pull request |
| `attempts` | int |  |  | Conflict observations that counted against the budget |
| `dispatched_turns` | int |  |  | Resolution turns actually dispatched, attempts less one |

#### Case `triage`

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `pr_number` | int |  |  | The pull request |

### `escalation.auto_merge`

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `pr_number` | int |  |  | The pull request |
| `turns` | int |  |  | Merge tries made |

### `escalation.merge_completion`

#### Case `transition_failed`

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `owner` | string |  |  | The repository owner |
| `repo` | string |  |  | The repository name |
| `pr_number` | int |  |  | The pull request |
| `target_state` | string |  |  | The tracker state the transition targeted |
| `attempts` | int |  |  | Transition calls made |

#### Case `missing_sha`

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `owner` | string |  |  | The repository owner |
| `repo` | string |  |  | The repository name |
| `pr_number` | int |  |  | The pull request |
| `target_state` | string |  |  | The tracker state the transition targeted |
| `waited_seconds` | float (seconds) |  |  | Time waited for the merge commit |

### `auto_merge.merged`

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `owner` | string |  |  | The repository owner |
| `repo` | string |  |  | The repository name |
| `pr_number` | int |  |  | The pull request |
| `strategy` | string | `merge`, `squash`, `rebase` |  | The merge strategy |
| `sha` | string |  | yes | The merge commit, empty when none was reported |

### `budget.held`

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `reason` | string | `money_budget`, `token_budget`, `session_budget` |  | What bounded the issue |
| `ceiling_setting` | string |  | yes | The setting that bounds reason, empty when none is known |
| `exhausted_at` | string |  |  | When the hold was recorded |
| `used_sessions` | int |  |  | Sessions used |
| `budget_sessions` | int |  |  | The session ceiling |
| `has_session_budget` | bool |  |  | budget_sessions is above zero |
| `used_tokens` | int |  |  | Tokens used |
| `budget_tokens` | int |  |  | The token ceiling |
| `has_token_figure` | bool |  |  | The token ceiling is above zero and a token total was recorded |
| `used_tokens_complete` | bool |  |  | The token total is exact |
| `used_tokens_known` | bool |  |  | The token total is exact or a lower bound above zero |
| `used_usd` | float (usd) |  |  | Estimated cost |
| `budget_usd` | float (usd) |  |  | The cost ceiling |
| `has_money_figure` | bool |  |  | The cost ceiling is above zero and a cost was recorded |
| `used_usd_complete` | bool |  |  | The cost is exact |
| `used_usd_known` | bool |  |  | The cost is exact or a lower bound above zero |
| `stopped_in_flight` | int |  |  | Sessions stopped in flight |
| `has_stopped_in_flight` | bool |  |  | stopped_in_flight is above zero |

### `handoff.held`

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `ref` | string |  | yes | The pushed commit, empty when it is not known |
| `pr_number` | int |  |  | The pull request |
| `limit_seconds` | float (seconds) |  |  | The longest the handoff waits |

### `stage.advanced`

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `from_stage` | string |  |  | The source stage rule |
| `to_stage` | string |  |  | The target stage rule |
| `hop_count` | int |  |  | The hop count |
| `stage_reason` | string | `failed`, `ceiling` | yes | Always empty on this event |

### `stage.not_advanced`

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `from_stage` | string |  |  | The source stage rule |
| `to_stage` | string |  |  | The target stage rule |
| `hop_count` | int |  |  | The hop count |
| `stage_reason` | string | `failed`, `ceiling` | yes | Why the issue was not advanced: the next label could not be added, or the hop ceiling was reached |

### `agent.message`

| Name | Kind | Values | May be empty | Meaning |
| --- | --- | --- | --- | --- |
| `title` | string |  |  | The agent's title, operator view only |
| `body` | string |  |  | The agent's body, operator view only |
| `category` | string | `decision_needed`, `progress`, `blocked`, `completed`, `other` | yes | The agent's category, empty when none, operator view only |

## Functions

| Function | Meaning |
| --- | --- |
| `duration <float seconds>` | Prints a seconds value truncated to whole seconds in Go duration notation: 0s, 59s, 1m0s, 1h2m3s. Hours do not roll into days. |
| `usd <float usd>` | Prints a usd value rounded to whole cents with a dollar sign, comma-grouped thousands, and two decimals: $3.20, $1,234.50. |
| `join <list of string> <string literal>` | Prints the elements of a list of strings in order with the separator between them, and nothing for an empty list. |
| `plural <int> (<category literal> <form>)...` | Prints the form of the CLDR cardinal category the entry's locale selects for the count. The category other is mandatory, every category the locale selects for the integers 0 through 1000 is required, and a count whose category has no form prints the other form. |
| `select <string> (<key literal> <form>)... "other" <form>` | Prints the form of the key equal to the value by code-point comparison without case folding, else the other form. The last key is always other and is the catch-all. |

Each function is total, so a checked call cannot fail.

## Constructs

A template is accepted when it uses only these constructs: `and`, `break`, `comment`, `continue`, `else`, `field`, `if`, `not`, `or`, `range`, `root`, `template`, `text`, `trim`, `with`.

## Named templates

`sortie.default` inserts the built-in text of the destination for the event and case, as written and unescaped. The only call a template can make is `template "sortie.default" $`.
