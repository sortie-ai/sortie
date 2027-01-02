# Retired agent kinds: conversion to the replacement

When the adapter of a kind is removed, its package can [declare the kind retired](../agents/adapter-contract.md#deprecated-and-retired-kinds). Sortie then converts a workflow that names it to the replacement kind, each time the workflow loads, and leaves the file unchanged. The conversion is a help for the transition and is removed in a later release.

A removed kind without this declaration is unknown, and validation fails: for `agent.kind` under the check `agent_adapter`, and for a kind in `dispatch` under the name of the field, such as `config.dispatch.rules[0].agent`.

## What the conversion does

The conversion runs after environment overrides and `$VAR` references are resolved. It covers `agent.kind`, `dispatch.default.agent`, and the `agent` of each rule. For each retired kind, Sortie does this:

1. It converts the command and the settings, once for a local launch and once for a remote one.
2. It points each reference to the replacement kind.
3. It removes the block of the retired kind and merges the converted settings into the block of the replacement. A key that is already there wins.
4. It reports the result in one [advisory](#the-advisory).

If the replacement is already the default kind, its sessions keep `agent.command` and get none of the retired kind's settings, those in dispatch rules included.

Otherwise the sessions launch the converted command. For a conversion to `agent-client-protocol`, this is only the call that starts the protocol, and the switches made from settings go to `agent-client-protocol.args`. A remote launch also carries the credential variables of the retired runtime.

## Blocks in dispatch rules

A rule that runs the retired kind and has a block for it is converted too. Its block is laid over the top-level one, converted, and merged into the rule's block for the replacement, where a key that the rule already sets wins.

- The rule's `args` holds the complete list of switches, because a list in a rule replaces the inherited one. No switch is passed twice.
- A converted model goes to the rule's `model`.
- A key that the top-level block gained, but that the rule's own settings remove, is set to `null` in the rule.

## The advisory

`sortie validate` prints one warning per retired kind, under the check `agent.kind.retired`. It begins with `agent kind "<kind>" was removed, so this configuration was converted to agent kind "<replacement>"` and lists the references in parentheses. Then it says:

- what the sessions launch, with the settings that were carried; or that they keep `agent.command` and carry none;
- which settings were not carried, those of rules included. A key set to `null` in a rule counts as carried;
- what to write in the workflow file instead.

A running Sortie logs it as the warning `agent kind was removed and its configuration was converted to the replacement kind; the conversion will be removed in a later release`, with `agent_kind`, `replacement_kind`, and the full text in `detail`.

## When a conversion fails

Each of these stops the load:

| Field | Message | Remedy |
| --- | --- | --- |
| `<kind>.<key>` | `agent kind "<kind>" was removed and this configuration cannot be converted to agent kind "<replacement>": <reason>` | Change the setting as the reason says, or name the replacement kind |
| `dispatch.rules[<i>].<kind>.<key>` | The same | The same, in the rule |
| The first reference to the later kind | `agent kinds "<kind>" and "<kind>" were removed and convert to agent kind "<replacement>" with different commands; ...` | Name the replacement kind with one `agent.command` |

`sortie validate` prints the field after `config.`.
