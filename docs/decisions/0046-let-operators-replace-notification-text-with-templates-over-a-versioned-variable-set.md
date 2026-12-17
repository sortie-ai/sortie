---
status: accepted
date: 2026-12-16
decision-makers: Serghei Iakovlev
---

# Let Operators Replace Notification Text with Templates over a Versioned Variable Set

## Context and Problem Statement

Every notification Sortie sends is worded by one renderer. It takes the normalized notification, an envelope of event type and issue identifiers plus typed facts per event, and returns the text each destination transports. An operator could not change that text. Wording that matches a team's conventions, a language other than English, and mentions that page the right people were out of reach, because the built-in text was the only option.

The earlier decision to route outbound messages through per-destination event subscriptions considered operator-authored templates and rejected them for three reasons: a template over event data turns every data field into a public contract, so a field rename breaks configurations; a template on `tracker_comment` could print a session identifier or error text into a public comment; and rendering with `missingkey=error`, as prompts do, turns a template mistake into a delivery failure at run time unless every template is validated at load. That record also rejected conditional triggers. The reasons were sound for the option as stated, which was a template over raw event data with no further constraint. They do not exclude a template over a curated, versioned view with a restricted syntax and a load-time check.

The built-in text is itself conditional. It words a retry differently from a final failure, lists the failing CI checks, words incomplete spend by how much is known, and agrees a noun with a count. A design that cannot express those branches cannot let an operator write the same message in another language. Whatever is chosen becomes a public contract an operator's configuration depends on, so it must be settled before any code is written, and it must not need re-cutting when coverage grows.

## Decision Drivers

1. **Wording, language, and mentions in the operator's hands.** An operator can write every word of a message, including its branches and lists, in their own language.
2. **A contract that does not get re-cut.** The variable set and the syntax are designed whole now and grow only by addition, so a template written today runs unchanged on later releases.
3. **A public comment that cannot leak.** Which of Sortie's values a `tracker_comment` template can print is decided in one place, in advance, whatever the template says.
4. **A mistake is caught before delivery.** No template mistake reaches a destination as a failed or garbled message, and none costs an agent its tools.
5. **Zero configuration is unchanged.** An entry without templates sends byte-for-byte what it sent before.
6. **Routing stays event subscriptions.** A template shapes text. It never decides whether a message is sent.
7. **Field precedent.** The design follows what long-lived alerting systems with trusted operators converged on, not a new idea.
8. **Small enough to verify completely.** The set of constructs is small enough that a static check can prove a template cannot fail.

## Considered Options

- Keep the fixed renderings and add targeted knobs such as a mention prefix
- Placeholder substitution with named variables and no logic
- A message catalog in which Sortie keeps the layout and operators override lines and choose a locale
- Unrestricted `text/template` over a documented variable set, validated against a synthetic event
- A restricted `text/template` profile over a flat, typed, versioned view, with the built-in text kept in Go behind an opaque default

## Decision Outcome

Chosen option: **a restricted `text/template` profile over a flat, typed, versioned view, with the built-in text kept in Go behind an opaque default**, because it is the only option that lets an operator word every branch of every message in their own language (driver 1) while a kind check at load proves that a template cannot fail at run time (drivers 4 and 8), the view builder alone decides what a public template can print (driver 3), and the contract is the one shape that later steps only add to (driver 2).

### How this revises the earlier rejection

This decision revises the rejection of operator-authored templates. It does not revise the rejection of conditional triggers.

| Earlier reason | Answer |
| --- | --- |
| A template over event data makes every data field a public contract, so a rename breaks configurations | A template never sees event data. It sees a view built at the renderer boundary, with names independent of Go field names and one documented type per name. A rename of a Go field never reaches a template. The view is a public contract on the footing of the JSON API: additive within a version, deprecated before removal. The cost of a contract is accepted deliberately, for a curated set and not for every field |
| A template on `tracker_comment` could print a session identifier or error text into a public comment | The view a public template receives holds no run identity, and error text is not in the data of any event. A name outside the view is a load error, so no template can print a value the view does not hold. What an operator writes as literal text is the operator's |
| `missingkey=error` makes a mistake a delivery failure unless every template is validated at load | Validation at load is the mechanism. A static kind check proves every name, kind, and function call, and a render of every template against synthetic events rejects an empty result. Rendering still keeps `missingkey=error`, as prompts do, so a name the view lacks is a render error and never the text `<no value>`. A render error sends the built-in text, so it never fails a delivery |
| Conditional triggers need an expression language | They stay rejected. Routing is the `events` list. The profile has no comparison operators, and a template that renders empty text is a load error, never a way to suppress a message |
| Fixed renderings keep the public rule enforceable in one place | The view builder is that one place for what a template can print. The built-in public rendering, which a template reaches only through `sortie.default`, keeps the rule it follows today |

The earlier record also said templates need no new dependency. This decision adds one, for plural rules, and records its approval below.

### What a template replaces

A destination sends one text, and a template replaces that whole text.

- On `slack`, `telegram`, and `discord` the template replaces the operator rendering: the severity-tagged title line, the body, and the agent's statement. There is no separate title or body slot to override, so the title line and the severity tag are the operator's to write or drop.
- On `tracker_comment` the template replaces the public rendering: the body and the agent's statement.
- The `webhook` kind keeps its structured payload. It carries data, not prose, and a `templates` key on a `webhook` entry is a load error.

Templates sit on the destination entry under `templates`, keyed by event type. An event whose facts take variant shapes accepts a map keyed by case name instead of a string. An event or case without a template renders the built-in text. An entry may also set `locale`, a language tag that selects plural rules and nothing else.

A template for an event the entry does not receive is a load error. An entry receives the events it lists in `events`, and an entry that omits `events` receives `agent.message` by default.

### How a template reaches the renderer

The routing component compiles each entry's templates when it builds the entry's destination. The main process compiles the templates of the orchestrator events it delivers, and the sidecar compiles only the `agent.message` template of each entry it builds and ignores the rest. For an event the entry has a template for, it asks the renderer for that destination's text and hands the text to the backend beside the notification. A kind that sends text declares so in its registry metadata and implements an optional send that takes the text, and it sends the text it is handed and builds none of its own. A kind that declares no text, such as `webhook`, takes no template, and the destination check rejects `templates` and `locale` on its entry. The notifier constructor, the `domain.Notifier` interface, and the notification itself are unchanged, and an entry without a template for an event takes the path it takes today.

### The variable set

A template receives a flat, typed view, never a Go value.

- **Names.** Lowercase snake_case, ASCII, one name per value, independent of Go field names. A value that is a quantity carries its unit in the name: `_seconds`, `_usd`, `_tokens`. An instant is an RFC 3339 UTC string and the name ends in `_at`.
- **Kinds.** Every name has one kind: string, int, float, bool, list, or object. A list holds either strings or flat objects, and the catalog declares the element kind of each list. An object holds scalars. There is no nesting beyond one object inside the view or one object per list item.
- **No absent keys.** Every name is present on every render. An absent string is the empty string. An absent number has a companion boolean and a value of zero. A key is never nil, because a nil value prints `<no value>`.
- **Declared booleans.** Every condition the built-in text tests is a boolean the view declares, such as `retry_scheduled` or `has_failing_checks`. A boolean is a predicate over facts, never over wording, so it is as stable as the facts. A value the built-in text derives, such as the number of turns actually dispatched, is offered as a value, because the profile has no arithmetic.
- **Closed value sets.** An enumerated string, such as a stop reason or a budget-hold reason, has a documented closed set of values. A new value is an addition.
- **Common values.** Every event offers `event` (the event type), `severity` (`info`, `warning`, or `critical`), and `issue` (the display form of the issue identifier). A reserved top-level name cannot be reused by an event's own values.
- **Variant-shape events.** An event whose facts take variant shapes offers `case`, a string naming the shape. The variant events are `escalation.ci_failure`, `escalation.review_comments`, `escalation.bot_review`, and `escalation.merge_conflicts`, whose cases are `exhausted` and `triage`, and `escalation.merge_completion`, whose cases are `transition_failed` and `missing_sha`. Case names follow the facts types, which are the stable part, and never follow wording. A map under the event's key holds one template per case, and each case template sees the common values and that case's values. A plain string under the key applies to every case and sees only the values common to all of them, plus `case`.
- **The agent's statement.** `agent_text` is offered on `session.stopped` only, and it is already masked of registered secrets. A template places it where it wants it. Sortie does not append it, so a `session.stopped` template that neither references `agent_text` nor includes `sortie.default`, which carries it, draws a warning in `sortie validate`.
- **`agent.message`.** It offers the agent's `title`, `body`, and `category` as values, on operator destinations only.
- **The operator-only object `run`.** Operator destinations receive `run` with `session_id`, `dispatch_id`, `attempt`, `has_attempt`, `agent` (the dispatch-frozen agent kind), `source` (the Sortie instance, the host name by default), `sent_at`, and `chain_id` (the stage chain identifier, empty except on a stage event). The public view never holds `run`.
- **Values no template receives.** The tracker-internal issue id and the notification id are offered to no template, because no reader can act on them. Error text is not offered, because it is not in the data of any event.
- **Message data does not change.** The issue title and URL are not in the notification today, so they are not in the view. Adding either is an addition to message data and then to the view.

The per-event catalog of names, kinds, and closed value sets is part of the architecture specification. This record fixes the rules above, and the catalog applies them.

### The contract and its versioning

The view is a public contract on the same footing as the JSON API, and it follows the same promise as the earlier record on that API, adapted to templates.

- **What is the contract.** The variable names, their kinds and meanings, the closed value sets, the case names, the functions and their semantics, the constructs the profile accepts, the name `sortie.default`, and the entry keys `templates` and `locale`. The contract of a release is a machine-readable listing committed at that release's tag and attached to the release as an asset, and a reference page generated from the same table. One table in Go is the single origin of the reference page, the listing, the kind check, the synthetic events, and the render matrix, so none of them can drift from another.
- **Compatible changes, allowed in any release.** A new variable, event, case, closed-set value, function, entry key, or accepted construct, and a new member of `run`. A new case is compatible only when it offers every value the event's existing cases share, and an event without cases that gains them offers all of its current values in every case, so the values a plain string sees never shrink. The load check also renders each template under the unknown profile described below, so a template that prints nothing for a case or a closed-set value it does not know fails load today rather than after an upgrade. A mix of a new value with other values that no profile holds can still render empty, and the run-time fallback sends the built-in text then.
- **Incompatible changes.** Removing or renaming a name, changing its kind or its meaning under the same name, removing a closed-set value, removing a case, removing a function or changing its semantics, and narrowing the profile. They happen only through deprecation or an acknowledged break. An update of the plural data that changes the form selected for a count, or the categories required for 0 through 1000, changes the semantics of `plural` and is such a change. The listing records the CLDR version, so the comparison sees the update, and the update ships as an acknowledged break, because a CLDR revision corrects a language's grammar.
- **Deprecation.** A rename adds the new name and keeps the old one as an alias that renders the same value and draws a warning in `sortie validate` naming the replacement. A name to be removed is marked deprecated in the listing, the changelog of the release that first carries the mark names it, and it stays unchanged for at least 60 days after that release, the period the JSON API uses. Removal may then ship in any release, is listed in its changelog, and takes one `deprecated:` line per removed element in the acknowledgement file. A template that uses a deprecated element draws a warning in `sortie validate`.
- **Acknowledged break.** An incompatible change that cannot wait for the notice period is reserved for a security or correctness defect in the contract itself and takes one `defect:` line in the acknowledgement file the comparison reads, as for the JSON API.
- **View version.** The version of the view is 1. A redesign that additions and deprecations cannot express ships as version 2 beside version 1, which keeps being served. This record sets no further rules for it.
- **Mechanism.** A pull-request check compares the listing with the copy at the latest release tag and fails on an incompatible difference not named in the acknowledgement file. A new variable or event ships in the release that first carries it, so coverage extends event by event and every extension is an addition.
- **Outside the promise.** The text of the built-in rendering and so the output of `sortie.default`, the wording of validation errors, the order of values, and the examples in the documentation.

### The syntax profile

Templates are `text/template` source restricted by a static check. The parser is the standard library's, so the syntax is the one prompts already use.

Allowed:

- literal text, comments, and trim markers;
- field references on the view and `$` for the root, and no other variable;
- an action that prints a string, an int, or the result of a function;
- `if`, `else if`, `else`, and `with`, testing a bool, a string for non-empty, or a list for non-empty, and never a number or an object;
- `range` over a list declared in the view, with `else`, `break`, and `continue`, where the dot becomes the item and `$` stays the root;
- `and`, `or`, and `not`, over bools, and only inside a condition;
- `template "sortie.default" $`, the one named template; the argument is `$`, the root;
- the functions below, whose arguments are names or string literals.

Banned:

- the comparison functions `eq`, `ne`, `lt`, `le`, `gt`, and `ge`, and `len`;
- number literals and boolean literals, `nil`, variable declaration and assignment, and the pipe operator;
- `index`, `slice`, `printf`, `print`, `println`, `call`, `html`, `js`, and `urlquery`;
- `define`, `block`, and any template name other than `sortie.default`;
- method calls, arguments to a field, and chained access that does not follow the view's own object structure;
- printing a float, a bool, a list, or an object directly. A float prints through `duration` or `usd`.

The functions are part of the contract and total, so none can fail on a checked call.

| Function | Semantics |
| --- | --- |
| `duration seconds` | Takes a `_seconds` float. Truncates to whole seconds and prints hours, minutes, and seconds in Go duration notation, omitting no unit between the largest and the seconds: `0s`, `59s`, `1m0s`, `1h2m3s`. Hours do not roll into days |
| `usd amount` | Takes a `_usd` float. Rounds to whole cents and prints a dollar sign, thousands grouped with commas, and two decimals: `$3.20`, `$1,234.50`. It is the formatting the built-in budget notice uses |
| `join list separator` | Takes a list of strings and a string literal. Prints the elements in list order with the separator between them, and the empty string for an empty list |
| `plural count category form ...` | Takes an int and pairs of a CLDR category and a string form. Prints the form whose category the entry's `locale` selects for the count under the CLDR cardinal rules for whole numbers that `golang.org/x/text` bundles, CLDR 32 at this decision. `other` is mandatory. At load the pairs must include every category the locale selects for the integers 0 through 1000, and any category that is not a CLDR cardinal category name, or a duplicate, is an error. A valid category the locale never selects for 0 through 1000 is accepted and not required, and a count whose category has no form prints the `other` form, so `plural` is total for every count |
| `select value key form ... other form` | Takes a string and pairs of a string-literal key and a form, which is a string literal or a string-kind name. Prints the form of the key equal to the value by code-point comparison, with no case folding, and the `other` form when none is equal. `other` is mandatory, and the last pair is always the catch-all, so a key `other` before it, such as the `category` value `other`, is an ordinary key. A duplicate key is an error, and a key outside a closed value set is an error, while an open set, such as a check conclusion, accepts any key. The `other` form may be the value itself |

`plural` and `select` are the selection primitives of Unicode MessageFormat, and both are total: the mandatory catch-all means no input falls through.

### The built-in text and `sortie.default`

The built-in text stays Go code and is exposed to a template as one opaque named template, `sortie.default`. It renders the text the destination would send for that event and case with no template: the operator rendering on `slack`, `telegram`, and `discord`, and the public rendering on `tracker_comment`. A template wraps it, as in `<!here> {{ template "sortie.default" $ }}`, or replaces it. It is inserted as written and never escaped, so wrapping changes it only when the whole output passes the output ceiling or the destination's transport cut. Zero-config output is byte-identical by construction, because an entry without a template for an event runs the code path it ran before.

### The public `tracker_comment` rule

The public view is the common values, the event's own values, and `agent_text` where the event carries it. It holds no `run`, no tracker-internal id, and no notification id, and no value Sortie derives from its own state holds error text. `agent_text` is the agent's own statement, masked of registered secrets only, and the public view publishes it as the built-in public rendering does. The view builder is the one place that decides what a template can print, and the check enforces it: a `tracker_comment` template that names anything outside the public view fails load. The built-in public rendering, which a template reaches through `sortie.default`, keeps the rule it follows today. A tracker comment may be public and its reader cannot act on a session identifier, a dispatch identifier, an agent kind, or a host name, and publishing them would disclose infrastructure. What an operator writes between actions is the operator's responsibility, as is the choice to omit the agent's statement.

### Escaping, mentions, and limits

- **Escaping.** An action's output is always a value. On `slack` the output has `&`, `<`, and `>` replaced by their entities, which Slack requires of text that is not meant to be parsed, and the template's literal text is untouched, so `<!here>` and `<@U012AB3CD>` written by the operator work while a value can never open or close an angle-bracket sequence. The guarantee covers every action except `template "sortie.default" $`, the dot inside a `range` included. Three cases stay outside it, and all are accepted. Slack turns a bare URL anywhere in the text into a link, a template that writes its own brackets around a value, as in `<{{ .body }}>`, makes the value the content of the sequence the operator wrote, and agent text inside `sortie.default` is not escaped, as below. The payload sets no `link_names`, so a bare `@here` in a value notifies no one. Slack's visual styles (`*`, `_`, `~`, and backticks) have no escape in message text, so a value that contains them can still change how it is styled, and that is accepted. The output of a function is an action's output too, a `select` or `plural` form and a `join` separator included, so markup belongs in literal text outside the action. `sortie.default` is inserted unescaped, so the agent's text inside it reaches Slack as the built-in text sends it today, up to the output ceiling. On `telegram`, which sends no parse mode, on `discord`, and on `tracker_comment` a value is inserted as written, and each tracker adapter keeps its own conversion of the comment.
- **Mentions.** A mention is literal text in the destination's own syntax. On `discord` the entry gains `allowed_mentions` with optional `users` and `roles` lists of at most 100 ids each, the limit Discord sets, where an id is a string or an integer sent as its decimal string. With the key absent the payload keeps its empty `parse` list and no mention pings. With the key present the payload carries exactly those lists and no `parse` key, because Discord documents `parse` as mutually exclusive with `users` and `roles`, so only the listed ids ping and `@everyone` never does. A value is not escaped on `discord`, so a listed id pings wherever it appears, in literal text or in a value, the agent's own text included. On `tracker_comment` a mention is plain text, and whether the tracker notifies the person is the tracker's behavior.
- **Output ceiling.** Template output is bounded at 16,384 bytes of UTF-8. The writer stops at the ceiling on a rune boundary, with no marker and no error. The ceiling applies to the template's whole output, `sortie.default` included, and it is below the 40,000 characters at which Slack truncates a message.
- **Per-destination limits.** The existing transport cuts apply after the ceiling and stay as they are: 4096 UTF-16 code units on `telegram` and 2000 on `discord`. `slack` and `tracker_comment` have no transport cut, so the ceiling is their only bound.

### Validation

The template check lives in the route layer's destination check, which startup, hot reload, and `sortie validate` already call. It covers every entry that carries `templates` or `locale`, including an entry that receives only `agent.message`, which the main process never builds for delivery. It does not live in the notifier constructor the `sortie mcp-server` sidecar shares, and it does not live in configuration construction, which the sidecar also runs. The configuration parser lets `templates` and `locale` through on every kind and reads neither, including on `tracker_comment`, which rejected every key but `kind` and `events`.

At load each entry is checked in this order, and the first failure aborts the load with an error that names the entry, the event, and the case, gives the line inside the template for a mistake at a place in the template text, with the column for every such mistake but a syntax error, because the standard parser reports a syntax error by line alone, and that lists the names on offer:

1. The entry, event, case, and `locale` rules hold. They run before any template is parsed, because the kind check resolves names against the view of one event and case.
2. The source of each template parses, and every construct is allowed.
3. The kind check walks the tree carrying the kind of the dot: names exist in the current context, field steps apply only to objects, `range` ranges over lists, conditions test a bool, string, or list, `and`, `or`, and `not` take bools, every function call has the right arity and argument kinds, every action prints a printable kind, and a template for `tracker_comment` uses the public view only.
4. Each template renders against synthetic events built from the contract table, for every case, under the full profile, the bare profile, and the unknown profile. In the full profile every boolean is true, every number is above zero, every string is non-empty, a closed-set string holds a member of its set, and every list holds two items. In the bare profile every boolean is false, every number is zero, every list is empty, and every string the catalog describes as possibly empty is empty, while a string that is never empty, such as `issue` or the agent's `body`, keeps its full-profile value. In every profile `sortie.default` renders a fixed non-empty placeholder, because the built-in text is non-empty for every event and case. The unknown profile is the full profile with every closed-set string, and `case` under a plain string, set to a value outside its set, which stands for a value a later release adds. An error or an empty result fails the load, and a result is empty when it holds only white space, so an empty template can never suppress a message. The profiles do not cover every mix of values, so a template can still render empty on a mix neither holds, and the run-time fallback covers that case.

A hot reload runs the same check, and a failure keeps the previous configuration and reports through the load error, as for any invalid configuration. `sortie validate` runs it offline and, with `--render <event>[:<case>]`, prints, for each subscribed destination whose entry has a template for the event, the template's output for the synthetic event under the full and bare profiles, with `sortie.default` shown as its placeholder, so an operator sees the wording before a real event does. Warnings never change validity: a `session.stopped` template with neither `agent_text` nor `sortie.default`, an alias in use, and a deprecated element in use.

### Run-time behavior

A template that passed the check cannot fail unless the checker has a bug, the view builder omits a name the contract table declares, or a Go upgrade adds an error site the check does not know. Rendering uses `missingkey=error`, so an omitted name is an error and never prints `<no value>`. In each of those cases, and when a render at run time produces an empty result, the destination sends the built-in text for that rendering, never partial text and never error text, and logs one warning record per template per loaded configuration. A test replays the checker's rule table against the evaluator's known error sites on each Go upgrade.

### The `mcp-server` sidecar

The sidecar never fails on a template. It reads `WORKFLOW.md` from disk each time a tool server process starts, so it can meet a template the main process rejected, and a wording mistake must not cost an agent its tools. It never checks templates for orchestrator events, because it never renders them. It runs the full check on the `agent.message` template of each entry it builds and ignores the entry's other templates. A template that fails any step makes that destination send the built-in text for `agent.message`, with one warning record, and is never fatal. The main process stays the place that rejects the template, at load, so the operator sees the error before delivery. The sidecar's existing exit on any workflow load error is outside this decision.

### Localization and the dependency

The operator writes in their own language. `locale` is a BCP 47 language tag, `en` by default, and a value that does not parse as one fails load. It drives `plural` only, and a language whose CLDR rules make no distinction, such as `ja`, selects `other` for every count. The built-in text stays English, so an operator who writes templates for some events and not others gets English for the rest, which `sortie validate` does not warn about. Translating the built-in text is not part of this decision, and doing it later is an addition behind `sortie.default`.

`golang.org/x/text`, from the Go project, is approved as a new dependency for the CLDR plural rules through its `feature/plural` and `language` packages. It is pure Go, so it keeps the binary static and free of CGo, and a minimal static program grew by roughly 280 KB when it was linked. Without it `plural` could not be correct for languages such as Russian, Polish, or Arabic, and a two-form `plural` would be wrong permanently, because a function is part of the contract.

### Considered Options in Detail

**Keep the fixed renderings and add targeted knobs.** It has no contract cost and cannot leak. It fails driver 1, since a knob such as a mention prefix cannot change a sentence or its language, and driver 2, since every new want becomes another knob in the configuration schema.

**Placeholder substitution with named variables.** A template is text with holes, so it cannot fail at run time and its contract is the smallest. It cannot word Sortie's own messages, because the built-in text branches on retry or final, lists failing checks, and agrees nouns with counts. Substitution must either leave those in Sortie's English or grow a catalog of Sortie-defined cases, and the cases that follow wording have changed repeatedly, so each would be a permanent name tracking moving text. The catalog also adds a contract of its own beside the cases once a language is needed.

**A message catalog in which Sortie keeps the layout.** Each line of the built-in text becomes a message with a stable identifier, and operators override lines and choose a locale. It localizes Sortie's own words best and keeps the public rule where the earlier decision put it. It ties the public contract to a layout that is still moving, since every layout change becomes an identifier migration for anyone who overrides, and it gives an operator no control over layout, so a one-line Slack message is impossible. A catalog remains the likely way to translate the built-in text later, as an addition behind `sortie.default`.

**Unrestricted `text/template` validated against a synthetic event.** Alertmanager and Grafana both let operators write full templates. It needs a checker of comparison and type rules, since `gt .used_usd 10` fails at run time on a float against an int, a type error in an untaken branch passes any single render, and `printf` and `index` can print garbage or fail. That checker is large and must be re-audited on every Go upgrade, and the thresholds it buys, such as mentioning someone after a number of tries, are not needed by any message Sortie sends, since every condition in the built-in text maps to a declared boolean, a presence test, or a `select`. Comparisons can be added later, because accepting more templates breaks none.

### Why a restricted profile and not a substitution form

The precedents for templates in this field have trusted authors. Alertmanager reads templates from files its own configuration lists and builds a dedicated data type for them, with the stated aim that end users are not exposed to Go's type system. Grafana extended that data type only by addition, and it still carries a member annotated for removal in a major version long past. Both are the shape chosen here, a dedicated view, additive growth, and deprecation before removal. The author of a Sortie template is the operator who already writes the shell hooks of the same file, and Go's template packages assume that template authors are trusted. The restrictions therefore do not defend against the author. They make the set of constructs small enough that a complete static check exists, which is what turns an operator's typo into a load error instead of a failed message.

The design departs from those precedents in one place on purpose. Their defaults are templates, and here the default is Go code behind an opaque name. That keeps zero-config output identical by construction, keeps reviewers reading typed Go instead of template text, and avoids the fork an operator creates by copying a whole built-in template and then missing upstream changes.

## Consequences

### Positive

- An operator words any message, including its branches, lists, and plurals, in their own language, and writes mentions in the destination's syntax.
- A template mistake the check can see is a load error, with a line, and a column except for a syntax error, when the mistake sits at a place in the template text. A mistake that only a rare mix of values exposes sends the built-in text. Neither is a failed delivery or a lost agent tool.
- No value Sortie derives from its own state and supplies to a public comment holds run identity or error text, whatever a template says, and the agent's statement is published as the built-in comment publishes it, and the rule lives in the view builder and in the built-in public rendering.
- A rename of a Go field never reaches an operator, and the contract grows by addition under a mechanical comparison.
- Every existing configuration sends the text it sent before.

### Negative

- **A new public contract.** The variable set, the functions, and the profile are promised across releases. A name that proves wrong costs a deprecation cycle of at least 60 days.
- **No operator thresholds.** An operator cannot write "mention only after three tries" or compare two values until comparisons are added, and adding them brings back the larger checker.
- **A checker to maintain.** The kind check must stay complete as Go's evaluator changes. The run-time fallback contains a miss and a test on each Go upgrade finds one.
- **A new module.** `golang.org/x/text` enlarges the dependency graph and the binary.
- **The default is not copyable as a template.** Documentation examples are render-tested but are not the built-in text, so a copied example is a starting point and the wording of `sortie.default` can change under a wrapper.
- **Partial translation.** Only the text an operator writes is translated. Events without a template stay English.
- **Error messages must be translated for people.** Go's own errors name constructs an operator does not know, so the check wraps them, and each wrapped message is more code to keep correct.
- **Tracker mentions depend on the tracker.** A mention in a tracker comment may not notify anyone.
- **Withdrawing a language is expensive.** Once operators write templates, the profile cannot be quietly narrowed, and a removed construct needs a dated deprecation.

## Confirmation

The decision is satisfied when all of the following hold:

1. A golden test over every event and every facts shape shows that an entry without templates sends the same operator and public text as before.
2. Every construct the profile bans fails load with an error naming it, and every kind-check rule has a template that fails it.
3. A property test renders every checked template against the full, bare, and unknown synthetic events for every case and finds no error and no empty result, and a mutation that breaks the check makes it fail. A plain-string template whose whole output is a `select` over `case` with an empty `other` form fails load.
4. A `tracker_comment` template naming `run` or any name outside the public view fails load, and the public synthetic event holds none of those values.
5. `plural` returns the CLDR forms for `en`, `de`, `ru`, `uk`, `pl`, and `ar` on a table of counts, and a missing required category, a name that is not a CLDR cardinal category, or a duplicate category fails load, while a valid category the locale never selects for 0 through 1000 is accepted, and a count of 1,000,000 under `br` with no `many` form prints the `other` form.
6. Slack output escapes values and leaves literal text alone, `sortie.default` is inserted unescaped, and the Discord payload holds exactly the listed ids and no `parse` key when `allowed_mentions` is set.
7. Output past the ceiling is cut on a rune boundary, and the Telegram and Discord cuts still apply after it.
8. A hot reload with a bad template keeps the previous configuration, and the sidecar with a broken `agent.message` template starts, registers its tools, and sends the built-in text with one warning.
9. A run-time render failure and an empty run-time result each send the built-in text and log one warning per template per loaded configuration.
10. The pull-request comparison fails on a removed or renamed name and passes on an addition, an alias, and a name listed in the acknowledgement file.
