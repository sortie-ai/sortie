---
status: accepted
date: 2026-12-03
decision-makers: Serghei Iakovlev
---

# Let a Dispatch Rule Set the Model and Launch Arguments of a Protocol Runtime

## Context and Problem Statement

Operators send routine work to a cheaper model and hard work to a stronger one from one `WORKFLOW.md`, through dispatch rules that carry the settings block of the kind they select. On a hand-written kind a rule's block changes the model and the tool rules the runtime runs with. On `agent-client-protocol` it could change neither. A runtime driven through that kind took its model and its tool rules as switches in `agent.command`, and the command belongs to the default kind alone, so no rule could set them. The block's own keys did not close the gap. `agent-client-protocol.model` named the model a usage-limit hold stops and selected nothing, and an `agent-client-protocol.config_options` entry never reaches an option the runtime lists under the protocol's `model` category.

The gap also blocked the retirement of hand-written kinds. A removed kind's configuration converts at load onto `agent-client-protocol`. A rule that overrode the removed kind's model, reasoning level or tool keys converted into a different command, which a rule cannot hold, so the load failed. The project promises that no upgrade breaks a workflow file, and a hand-written kind whose rules change those settings could therefore not be removed.

The protocol bounds the answer. It selects a model only through a session option of its `model` category, which a client may set at any point in a session, and a model change may change the reasoning levels the session offers. It offers no session option for tool allow and deny rules, and no runtime measured lists one, so tool rules reach a runtime only through its launch.

What may a rule change in the launch, and how does its value combine with the top-level one? What does a continued session run, how does the value reach an SSH launch, what does `sortie validate` check offline, how does a model-scoped usage-limit hold apply, and how does a retired kind's rule convert?

## Decision Drivers

1. **The rule's model is the model that runs.** Cost, recording and the usage-limit hold follow the model, so a rule that names one must get it on every session it routes, a continued session included.
2. **A refused setting fails visibly.** A session that silently runs another model defeats the rule that chose it and misstates its cost and its hold.
3. **No upgrade breaks a workflow file that runs as configured.** The conversion of a retired kind carries each rule's own settings instead of failing the load. A setting that names something the runtime does not run was never in force, so surfacing it breaks no run that did what its file said.
4. **The kind knows no runtime.** It holds no table of runtimes' switches and names none in a field. What it passes on, only the runtime judges.
5. **One carrier per setting.** Each setting has one place an operator writes it, so two values for one setting cannot disagree.
6. **No new rule syntax.** A rule already overlays its kind's block key by key, and whatever the block gains is overridable per rule through that overlay.

## Considered Options

- Model through the protocol's session option, launch arguments as a list key in the block, environment per rule through the existing `env` key
- A command of its own on a rule
- Model through the protocol's session option alone
- A separate key that opts into model selection
- Launch arguments alone

## Decision Outcome

Chosen option: **model through the protocol's session option, launch arguments as a list key in the block, environment per rule through `env`**, because each part carries what the others cannot. Only the session option makes a continued session run the rule's model and refuses an unknown model visibly (drivers 1 and 2). Only the launch carries tool rules and switches a runtime takes at launch alone. Only the environment reaches a runtime that takes no switch for a setting. Every part is a key of the block, so the existing overlay makes each overridable per rule (driver 6).

### The model

`agent-client-protocol.model` selects the model. Each time a session opens, created or continued, Sortie sets the first option the runtime lists under the protocol's `model` category to that exact value. It does so after `config_options`, because a named agent an entry selects can carry a model of its own, and the rule's model must be the one that runs. It does so before `effort`, because a model change can change the reasoning levels the session offers.

- When the runtime lists a model option that offers the value, Sortie sets it.
- When the runtime lists a model option that does not offer the value, refuses the request, leaves it unanswered or reports another value current, the session start fails with an error that names which of these happened and carries the runtime's reason when it gives one. A hold and a cost that name a model must name the one that runs.
- When the runtime lists no model option, Sortie logs one warning and the session runs the model its launch selects. The operator then writes the model in `args`, and `model` still scopes the hold.

`config_options` keeps refusing the `model` category, so the model has one carrier (driver 5). An absent, null or empty `model` sets nothing.

### The launch arguments

`agent-client-protocol.args` is a list of strings appended after the command the kind launches, on every launch of the kind, local or over SSH, credential verification included. It carries tool rules and any switch a runtime takes only at launch. Each element is one argument and is taken as written. Nothing splits it, `~` is not expanded, and no `$VAR` reference resolves, as in `agent.command`, because both hold the same thing, the runtime's own invocation. The program stays with the default kind's `agent.command`. Sortie never interprets an element, so the list names no switch (driver 4).

The name follows the block's existing pairing of a launch's parts. `env` already sits in the block for the launch environment, and `args` is the established name for the arguments that follow a program.

### The environment

`agent-client-protocol.env` already sets variables for every launch, local or over SSH, and a rule already overlays it. It is the carrier for a runtime that takes no switch for a setting and reads its settings from a configuration document in its environment. This record names that role and adds nothing to the key.

### What a rule may change

A rule's `agent-client-protocol` block may set `model`, `args`, `env`, `effort`, `config_options`, `permissions` and `mcp_config`. It never sets the program.

### Combining a rule's value with the top-level one

The overlay is unchanged. A key the rule writes replaces the inherited value whole. An absent key inherits. An empty `args` list clears the inherited arguments, and `null` removes the key. A rule that changes one switch therefore restates the whole list it keeps. Established overlay systems treat a launch argument list the same way, as one value that a later layer replaces and never appends to, because an appended list cannot remove or change a switch it inherited.

### A continued session

A retry or a reaction run can continue a session under a rule whose launch differs from the one that opened it. Runtimes disagree on what such a session runs. Measured, one restores the model its new launch's switch names, one restores the model the session last used, and one follows the new launch's configuration only if the session never switched models. Because `model` is set on every open, a continued session on a runtime that lists a model option runs the rule's model whatever its runtime would restore. On a runtime that lists none, the session runs the model its new launch selects, so `args` names the rule's model there. `args` apply to the new process as written. With no `model` set, a continued session runs what its runtime restores, and the log names the model the session reports when it opens.

### An SSH launch

Over SSH the list is appended element by element after the command, each element quoted as one word for the remote POSIX shell, whether `agent.command` is written as a string or as a list. A list is used rather than a string so that no value ever needs quoting by hand.

### Offline validation

`sortie validate` checks the shape of `args` only. It is a list of strings with no empty element. `model` keeps its existing type rule. Whether a switch exists or a model id is valid is not knowable offline. The runtime decides at session start, and on a runtime that lists a model option a value it does not offer fails the start visibly there, which takes the place of an offline check.

### The usage-limit hold

A hold scoped to one model is keyed by the kind and the resolved `model`, a rule's value included, so a rule on another model keeps dispatching while that model is held. A hold on the whole kind still stops new sessions on every model of the kind. Because `model` now selects the model, the key and the model that runs coincide. On a runtime that lists no model option the operator writes the same id in `args`, so the hold still names the model that runs.

### Conversion of a retired kind

The converted command is the runtime's protocol invocation alone, and the switches the top-level settings convert into go to the top-level `args`. A rule whose own settings convert into switches converts into that rule's `model` and `args` instead of failing the load. The rule's `args` holds its full switch list, because a list a rule writes replaces the inherited one whole, so no switch reaches the launch twice. A workflow whose rules change a retired kind's model, reasoning level or tool keys loads, and the promise that no upgrade breaks a workflow file holds.

### Relation to earlier records

0031 (Let a Dispatch Rule Carry the Settings of the Agent Kind It Selects) is kept on its main points. `agent.command` belongs to the default kind alone, a rule's block still cannot hold a command, and the overlay rules are unchanged. This record brings `agent-client-protocol.model` into line with that record's single meaning of `model`, a string handed to the runtime as written. It extends to `model` the one exception that meaning makes for `effort`. On a kind that sets the value through the runtime's session configuration, a continued session with no value set runs the one its runtime holds for it, and the kind logs that value when the session opens. It revises one point. 0031 stated that a removed kind's rule block converts with its kind, yet a rule cannot hold a command, so a conversion that changed the command failed the load. Such a block now converts into the rule's `model` and `args`.

0030 (Keep Both Kinds Registered and Retire a Hand-Written One Only at Parity) is revised on one point. It rejected a model applied through the protocol's session configuration, because no such value is verifiable offline, and it confirmed that no typed setting reaches the `model` category. A model chosen per rule and a continued session that runs it are drivers it did not weigh, and a model the runtime refuses now fails the start visibly, which answers the offline objection the way that record answered it for the reasoning level. It is kept on the rest. The invocation stays one opaque command, and the kind gains no field that names a runtime's switch, because `args` is a list of opaque strings Sortie never interprets.

### Considered Options in Detail

**A command of its own on a rule.** Rejected on drivers 4 and 5. It carries nothing the argument list does not, it reverses the rule that the command belongs to the default kind, and replacing a program drops the arguments it inherited, the same coupled reset that makes a replaced entry point drop its default arguments in container tooling. Every rule would then restate the protocol and trust switches of its runtime to change one model.

**Model through the protocol's session option alone.** Rejected because it covers the model only. The protocol has no session option for tool rules, so tool rules would keep no per-rule carrier and the retired kind's tool keys could still not convert (driver 3).

**A separate key that opts into model selection.** Rejected on driver 5. It keeps every existing workflow starting, but it gives the model two keys that can name different models, and a workflow that never opts in keeps a hold that names a model other than the one that runs.

**Launch arguments alone.** Rejected on drivers 1 and 2. A continued session runs whatever its runtime restores, which on some measured runtimes is not the new launch's model. The hold stays keyed to a label that can drift from the model in use. At least one runtime runs its account default silently when a launch switch names an unknown model. Runtimes also refuse switches they do not know. One runtime's protocol entry point takes no switch for a setting, and another runtime's newer engine rejects its model and trust switches on its protocol command.

## Consequences

### Positive

- A rule on `agent-client-protocol` sets the model and the tool rules its runtime runs with, as a rule on a hand-written kind does.
- A continued session runs the rule's model on every runtime that lists a model option.
- On a runtime that lists a model option, a model it does not offer fails the start with an error that says so instead of running the account default.
- The usage-limit hold names the model that runs, on a runtime that lists a model option and, where none is listed, as long as `args` names the same model.
- A hand-written kind whose rules change its model, reasoning level or tool keys can be retired without breaking a workflow file.

### Negative

- The meaning of `model` widens. A workflow that set it for the hold alone now also selects that model at every session open. That is harmless when it equals the model the launch selects, as the documented setup prescribes. A value the runtime does not offer now fails the start. Such a value never named the model that ran, so the hold and the cost recorded under it were already wrong, and the failure names the value to correct.
- A rule restates the whole argument list to change one switch.
- Whether a switch is valid is the runtime's to judge, not Sortie's. A mistyped switch surfaces at launch, never offline.
- A runtime that renames its model ids or shrinks its catalog between launches fails a start whose `model` names a dropped id.

## Confirmation

1. A rule's `model` reaches a created and a continued session through the runtime's model option, after `config_options` and before `effort`, and wins over a model that a named agent set through `config_options` carries.
2. A `model` that a listed model option does not offer, or a model request the runtime refuses, leaves unanswered or answers with another current value, fails the session start with an error that names which of these happened and carries the runtime's reason when it gives one. A runtime that lists no model option draws one warning and the session starts.
3. `args` appears after the command in local, SSH and credential-verification launches, one argument per element locally and one quoted word per element over SSH, for both forms of `agent.command`, with no `$VAR` resolved.
4. A rule's empty `args` clears the inherited arguments, and a rule's `args` replaces the inherited list whole.
5. `sortie validate` reports an `args` that is not a list of strings or that holds an empty element.
6. A workflow whose rule on a retired kind overrides the model and the tool keys loads after conversion. The top-level switches sit in the top-level `args`, the rule's settings in its `model` and `args`, and no switch appears twice in a launch.
7. `config_options` still never reaches an option under the `model` category.
