# Notification template rules

A notification template replaces the text that one destination sends for one event, so an operator can use their own wording, language, and mentions. Templates stand under `templates` in an entry of the [`notifications` list](notifications.md). An event without a template sends Sortie's [built-in text](notifications.md#the-built-in-text).

A template is Go `text/template` source limited to a small set of constructs. The limits let Sortie check a template fully when the configuration loads, so a mistake shows at once and not when the first failure has to be reported.

The names of all values, the cases, and the functions are in the generated [notification templates reference](../notification-templates.md).

```yaml
notifications:
  - kind: slack
    webhook_url: $SORTIE_SLACK_WEBHOOK_URL
    events: [session.failed, session.completed]
    templates:
      session.failed: '<!here> {{ template "sortie.default" $ }}'
      session.completed: '{{ .issue }} done in {{ duration .elapsed_seconds }}, {{ .turns }} {{ plural .turns "one" "turn" "other" "turns" }}'
  - kind: tracker_comment
    events: [session.completed]
    locale: ru
    templates:
      session.completed: 'Готово за {{ duration .elapsed_seconds }}, {{ .turns }} {{ plural .turns "one" "ход" "few" "хода" "many" "ходов" "other" "хода" }}.'
```

## Attach a template to an event

`templates` is a map from event type to template. The entry MUST receive the event: it lists it in `events`, or receives `agent.message` because it has no `events` key.

`slack`, `telegram`, `discord`, and `tracker_comment` accept templates. `webhook` sends structured data and rejects both `templates` and `locale`.

A template replaces the whole message. There is no separate title, so the severity and the title line appear only if the template writes them.

`$VAR` references are not resolved in `templates` or `locale`. An unset variable would silently delete part of the text.

### Events with cases

Some events report different facts in different situations, such as `escalation.ci_failure` after used-up fixes or at the end of a handoff hold. Each situation is a case. Such an event accepts a map from case name to template:

An excerpt of an entry that lists `escalation.ci_failure`:

```yaml
templates:
  escalation.ci_failure:
    exhausted: '{{ .issue }}: CI still fails on {{ .ref }} after {{ .attempts }} {{ plural .attempts "one" "try" "other" "tries" }}'
    triage: '{{ .issue }}: CI failed on {{ .ref }}'
```

A case without a template sends the built-in text. A plain string applies to every case, and can use only the values that all cases share, plus `case`.

## What a template can see

A template reads a flat set of values, called the view, and never the raw event.

- Every name of the event is present on every message. A text with nothing to say is empty, and a number with nothing to say is `0`.
- Where the reference lists a true-or-false value for a number, such as `has_attempt` or `used_tokens_known`, test it first. `has_failing_checks` says only that the count is above zero, not that the checks were read.
- A name ends with its unit: `_seconds`, `_usd`, or `_tokens`. A name that ends in `_at` is a time in RFC 3339, UTC.
- Error text is in no event, so no template can print it.
- The issue title, the issue URL, the tracker's internal issue id, and the notification id are not offered.

### The operator view

Templates on `slack`, `telegram`, and `discord` also see `run`, which identifies the run, the agent, and the Sortie instance.

### The public view

A template on `tracker_comment` does not see `run`, because a comment can be public. It cannot print a session or dispatch identifier, the agent kind, or the host name, and the check rejects a template that names them.

It does see `agent_text`, the [agent's statement](notifications.md#the-agents-statement-on-sessionstopped), on `session.stopped`. Only known secrets are masked in that text.

`sortie.default` inserts the built-in comment, which can hold a value that the public view does not offer, such as the chain identifier of a stage event.

## Allowed syntax

A template may use only these constructs:

- literal text, comments, and trim markers;
- a value, such as `.issue`, `.run.agent`, or `$.issue`, where `$` is the whole view;
- `if`, `else if`, `else`, and `with`;
- `range` over a list, with `else`, `break`, and `continue`. Inside it the dot is the item, and `$` is still the whole view;
- `and`, `or`, and `not`, only inside a condition;
- `template "sortie.default" $`;
- the functions `duration`, `usd`, `join`, `plural`, and `select`.

An action prints a string, a whole number, or the result of a function. A number with a decimal part needs `duration` or `usd`. A true-or-false value, a list, and an object cannot be printed.

### Conditions

- `if`, `else if`, and `with` test a true-or-false value, a string for "not empty", or a list for "not empty". A number cannot be tested.
- `with` sets the dot to the tested value.
- `and`, `or`, and `not` take true-or-false values. `not` takes one, the others at least one. Parentheses are allowed only around these functions.
- A function call is not a condition.

Two values cannot be compared, so "mention only after three tries" cannot be written.

### Refused constructs

- comparisons: `eq`, `ne`, `lt`, `le`, `gt`, `ge`;
- `len`, `index`, `slice`, `printf`, `print`, `println`, `call`, `html`, `js`, `urlquery`;
- number literals, `true`, `false`, and `nil`;
- variables and the pipe operator;
- `define`, `block`, and every template name except `sortie.default`;
- method calls, arguments to a value, a member of an expression in parentheses, such as `(.run).agent`, and `$` alone anywhere but after `template "sortie.default"`.

### Arguments of functions

What each function prints is in the [reference](../notification-templates.md#functions). The check also applies these rules:

- The first argument is a value from the view, never a literal. The separator of `join` is a string in quotes.
- In `plural` and `select`, pairs follow the first argument. The first half of a pair is a string in quotes. The second half, the form, is a string in quotes or a string value.
- A category appears once, and so does every `select` key except `"other"`.
- Every `select` key before the last MUST be a known value when the value has a closed set. For an open set, any key is accepted.
- The last `select` key is always `"other"` and catches the rest. An earlier `"other"` is an ordinary key, which the `category` of `agent.message` needs.

## `locale` and plural forms

`locale` is a BCP 47 language tag such as `de`, `ru`, or `pt-BR`. It selects the plural rules for `plural` and nothing else. Built-in text stays in English, also in an entry that translates only some events.

A `plural` call MUST have a form for `other` and for every category the locale uses for the numbers 0 to 1000. Russian needs `one`, `few`, `many`, and `other`, and the check names what is missing. A language without plural distinctions, such as `ja`, needs only `other`. A category the locale never uses in that range is allowed.

## `sortie.default`

`{{ template "sortie.default" $ }}` inserts the text the destination would send without a template. On `slack`, `telegram`, and `discord` that includes the severity and title line.

Wrap it to keep following Sortie's wording, which can change between releases. Replace it to keep your own. It is inserted as written and never escaped.

## Escaping on Slack

On `slack`, the output of every action has `&`, `<`, and `>` replaced by their entities. Literal text is left alone. So `<!here>` and `<@U012AB3CD>` work when written in the template, and a value cannot open or close such a sequence.

This covers the output of functions too, including a `plural` or `select` form and a `join` separator. Write markup in the literal text, outside an action.

The protection has limits, and all of them are accepted:

- Slack turns a bare URL in a value into a link.
- A value inside brackets that the template writes, as in `<{{ .body }}>`, becomes the content of that sequence.
- `*`, `_`, `~`, and backticks in a value can style it.
- `sortie.default` is not escaped, so the agent's text inside it reaches Slack as written.

A bare `@here` in a value notifies nobody, because Sortie does not set Slack's `link_names`. On `telegram`, `discord`, and `tracker_comment`, values are inserted as written.

## Mentions

A mention is literal text in the syntax of the destination.

On `discord`, no mention pings anyone unless the entry has `allowed_mentions`. Then only the listed users and roles can ping. `@everyone` and `@here` never do.

An entry of the list, as an excerpt:

```yaml
- kind: discord
  webhook_url: $SORTIE_DISCORD_WEBHOOK_URL
  events: [session.failed]
  allowed_mentions:
    users: ["123456789012345678"]
    roles: ["987654321098765432"]
  templates:
    session.failed: '<@123456789012345678> <@&987654321098765432> {{ template "sortie.default" $ }}'
```

Values are not escaped on Discord, so a listed id pings wherever it appears, also in the agent's own text. With lists, the request holds them and no `parse` key, because Discord refuses the two together. Without them, it holds an empty `parse` list. An id written as an integer is sent as a string.

On `telegram` and `tracker_comment` a mention is plain text. Whether the tracker notifies the person is up to the tracker.

## Length

The output of a template is cut at 16,384 bytes of UTF-8, `sortie.default` included, without a marker and without splitting a character. The [limit of the destination](notification-delivery.md#message-length) applies after that.

## The check at load

Sortie checks the templates at startup, on every reload, and in `sortie validate`. The first error stops the start, or [rejects the reload](notification-delivery.md#when-a-configuration-change-applies), which also holds back waiting issues. `sortie validate` prints it and exits 1. The check makes no network call.

The check covers every entry with `templates` or `locale`, also one that receives only `agent.message`. It runs these steps for an entry:

1. Reject `templates` or `locale` on a kind that sends no text.
2. Reject a `locale` that is not a language tag.
3. Reject an event that is unknown or that the entry does not receive, a case the event does not have, and a template that is not a string.
4. Parse each template, and check every construct, name, and function call against the values of its event and case.
5. Render the template with sample values, and reject an error or a result that is only white space.

The sample values below find a template that would print nothing in a situation its author did not think of:

| Sample | Values |
| --- | --- |
| Full | Everything true, above zero, and filled; two items in every list |
| Bare | Everything false, zero, and empty. A string is empty only if the reference marks it so |
| Unknown | Like full, but each value with a closed set holds one that Sortie does not define; not `case` in a template for one case |

The unknown sample stands for a value that a later release adds. A plain string on an event with cases is rendered for each case with the full and the bare sample.

### Reading an error

```text
error: config.notifications[0].templates[session.failed]: line 1, column 17, unknown name "sesion_id"; names on offer are event, severity, issue, elapsed_seconds, retry_scheduled, next_attempt, and run
```

The error names the entry, the event, and the case if there is one, as in `templates[escalation.ci_failure][exhausted]`. An unknown name lists the names on offer. A mistake at a place in the text has a line and a column. A syntax error has only the line, because the parser reports no column. An error about the whole template, such as an empty result, has neither.

### Warnings

A warning changes neither the verdict nor the exit status. One is drawn by a `session.stopped` template that prints neither `agent_text` nor `sortie.default`, because the agent's statement is then never shown. Another is drawn by a [deprecated name](#removing-something).

## Preview with `sortie validate --render`

`sortie validate --render EVENT[:CASE]` prints what each template for the event sends, with the full and with the bare sample values. `sortie.default` shows as `[sortie.default]`. For a workflow with only the `slack` entry of the first example:

```text
$ sortie validate --render session.completed WORKFLOW.md
notifications[0].templates[session.completed] slack full
PROJ-123 done in 1h2m3s, 3 turns

notifications[0].templates[session.completed] slack bare
PROJ-123 done in 0s, 0 turns
```

For an event with cases the header names the case, and `EVENT:CASE` prints one case only. Errors and warnings go to standard error. Nothing is rendered when the workflow has an error, and rendering never changes the verdict or the exit status.

With `--format json`, the report has a list `renders`. Each item holds the destination, kind, event, case, profile, and text.

## When a template fails at run time

A template that passed the check can still render only white space, for a mix of values that no sample holds. It can fail with an error only through a defect in Sortie, or after a Go upgrade that adds an error the check does not know. A declared value that the code fails to supply is such an error, so a message never shows `<no value>`.

In both cases the destination sends the built-in text, never part of a text and never an error. A template can therefore not suppress a message, and it never makes a delivery fail.

The warning `notification template fell back to built-in text` names the destination and the event. For `agent.message`, each tool server writes it at most once per template, to [its own output](notification-delivery.md#a-wrong-entry-that-receives-only-agentmessage).

For an event Sortie creates, it is in Sortie's log, once per template for each loaded configuration. It can appear again after `WORKFLOW.md` changes and loads, even if the `notifications` list did not change. A rejected edit or a second read of the same file does not repeat it.

### In the tool server

The tool server behind `notify_operator` reads `WORKFLOW.md` when it starts, so it can meet a template that the main process rejected. It checks only the `agent.message` templates and ignores the others. If one fails, it logs one warning and sends the built-in text. A template mistake MUST NOT cost the agent its tools.

For the same reason the check is not part of parsing the configuration, which the tool server also runs, nor of a backend's constructor.

## Compatibility across releases

A template that works keeps working on later releases. This promise covers:

- the names of values, their types, their meanings, and their closed sets;
- the cases, the functions and what they print, and the allowed constructs;
- the name `sortie.default` and the entry keys `templates` and `locale`.

It does not cover the text of `sortie.default`, the wording of errors, the order of values in the reference, or the examples.

**Additions are compatible**: a value, an event, a case, a member of a closed set or of `run`, a function, a construct, an entry key. These conditions keep a plain string working on an event with cases. A new case MUST offer every value that the existing cases share. An event that gets its first cases MUST offer all its current values in each of them.

**Everything else is a break**: a removal, a rename, a change of type or meaning, or a narrower syntax. So is an update of the plural data that changes a form or the categories required for 0 to 1000, and the listing records the version of that data.

### Removing something

A break goes through deprecation:

1. A rename keeps the old name as an alias with the same value. The warning for the old name gives the new one.
2. The element stays unchanged for at least 60 days after the release that marks it deprecated.
3. The release that removes it has one `deprecated:` line in `accepted-template-changes.txt` for each difference the comparison prints, so a name can take one line per case.

Only a fix for a security or correctness defect in the contract itself skips the wait. It takes `defect:` lines instead, and the release notes announce it as a breaking change.

### The listing and its comparison

One table in the code drives the check, the sample values, the [reference page](../notification-templates.md), and the listing `docs/notification-templates.json`. After a change to the table, regenerate both files:

```sh
go test ./internal/notify/render -run TestNotificationContract -update
```

`make template-compat` compares the listing with the one at the latest release tag and fails on a break that is not acknowledged. CI runs it on every pull request. Each release carries the listing, for example at `https://github.com/sortie-ai/sortie/releases/latest/download/notification-templates.json`.

### Rules for a new value

- A name is lowercase ASCII in snake case. It does not repeat a common name or `run`, and it does not follow the name of a Go field.
- A condition that the built-in text tests is offered as a true-or-false value about the facts, never about the wording. A figure that the built-in text computes is offered as a value, because a template has no arithmetic.
- A list holds strings or flat objects, and an object holds only single values.
- A case follows the type of the facts, never the wording.
- A string with a closed set lists all its members. `event` has no closed set, because within one template it has one value.
