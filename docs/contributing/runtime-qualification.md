# Runtime qualification: measuring a protocol runtime with `tools/qualify`

Many agent runtimes reach Sortie through the one kind `agent-client-protocol`, and what a runtime advertises over the protocol can be wrong. `tools/qualify` runs the real binary, records what it does, and grades it. The result says whether the protocol route is as good as the runtime's own output, and whether Sortie does its job with this runtime.

`tools/qualify` is a Go module of its own that imports Sortie's packages. No package of the product imports it, and no release contains it. A live run works on Unix only.

Results for one runtime are in its adapter notes. Where this work fits when you add a runtime is in [Adding an agent adapter](adding-an-agent-adapter.md#add-a-runtime-over-the-agent-client-protocol).

## What is measured: surfaces, capabilities, and cases

A **surface** is a channel through which a runtime can be driven:

- `protocol`: the Agent Client Protocol.
- `native_json` and `native_stream_json`: structured output of the runtime's own.
- `aggregate`: facts about the whole run, such as workspace containment.

A **capability** is a property that the orchestrator's decisions depend on. These compare the protocol surface with the native ones:

- `turn_disposition`: how a turn ended.
- `retry_classification`: whether a failure is worth another try.
- `token_ceiling`: whether a token figure arrives to enforce a ceiling.
- `session_continuation`: whether a session can be continued.

The others are measured once: `tool_server_delivery`, `permission_handling`, `runtime_identity`, `workspace_security`, `process_cleanup`, and `eligibility`, which holds the verdict.

A **case** is one situation inside `turn_disposition` or `retry_classification`, such as a success, a cancellation, a refusal, or a reached limit.

## Grades

Each measured pair of surface and capability gets a grade, and so does each case:

| Grade | Meaning |
| --- | --- |
| `usable` | The surface reported what Sortie needs |
| `gap` | It was measured, and the surface did not report it |
| `corroboration_only` | The source supports another reading, and does not count as `usable` by itself |
| `not_observed` | No observation was made |
| `not_applicable` | `human_input` did not arise on the protocol surface, because the permission request was answered inside the protocol |
| `declared_gap` | The profile says that the runtime cannot produce the case, on every surface or on the one it names |
| `not_inducible` | No input of the catalog can force the case here; a reason is recorded |
| `unmeasured` | The verdict of a run that lacks a needed observation |

No grade can be set by hand. An unmeasured row stays unmeasured and never counts as passed.

A `not_inducible` reason decides what the grade means. If the situation arises and the surface is silent about it, the case counts as a `gap`. If the test could not bring it about on this surface, the case drops out of the parity comparison and is unmeasured for conformance. A case that nothing can force on any runtime carries no obligation.

A grade reaches only as far as its measurement. `process_cleanup` covers the processes that the run can attribute to itself. `usable` there means that none of those outlived the shutdown, not that the runtime left nothing behind on the machine. A descendant that moves to a process group of its own and loses its link to the run before the process table is read is not seen. Reading the table more often narrows this window and does not close it.

## Verdicts

A run answers these questions from the same rows. Neither answer stands for the other, so report both.

| Question | Line in the report and the notes | Decides |
| --- | --- | --- |
| Transport parity | `Eligibility:` | Whether the protocol can replace the runtime's own output without loss |
| Product conformance | `Product conformance:` | Whether Sortie meets its obligation with this runtime |

Each row stands as `satisfied`, `below`, or `unmeasured`. The verdict is `not_qualified` if any row is `below`, `unmeasured` if none is `below` but one is `unmeasured`, and `qualified` only if every row is `satisfied`.

The rows are the capabilities that are compared plus the tool policy, permission handling, tool server delivery, and one run through Sortie's orchestrator from end to end. Runtime identity, workspace security, and process cleanup are recorded and do not enter the verdicts.

### Transport parity

Parity takes the runtime's own native surfaces as the reference. It says nothing about whether a capability works: a shortfall that both routes share is `satisfied`. A runtime without a native structured surface has nothing to be below.

- `turn_disposition` and `retry_classification` are compared case by case, each with the best native grade for that case. A case drops out if it is declared a gap, is not applicable, could not be forced, or is carried by only one side.
- `token_ceiling` and `session_continuation` have one grade per surface, and the protocol grade is compared with the best native one. A usable figure that Sortie's own code obtains outside the protocol, such as from the runtime's records, raises the protocol side to `usable`.

A case or grade that is carried and that nobody measured makes the row `unmeasured`, on the protocol side and on the native side alike.

The grade row of the protocol surface still shows what came over the wire. A `gap` in `token_ceiling` can therefore stand beside the verdict `qualified`.

### Product conformance

Conformance reads no native surface, so a shared shortfall is no excuse. A capability that works on neither route is `below` here and `satisfied` under parity. That pair is the usual sign of an open gap in the product, not a contradiction.

When a token figure reaches Sortie by any route, the `token_ceiling` row depends on a live run through Sortie's orchestrator with `agent.max_tokens` set to one:

- `satisfied`: the ceiling stopped the run, and no dispatch followed.
- `below`: the run spent tokens and recorded no figure, went on past the ceiling, or was followed by another dispatch.
- `unmeasured`: anything else.

When no figure reaches Sortie, the row depends on the protocol grade alone.

## The runtime profile

A profile tells the tool how to start one runtime and read its output. It is a JSON file, `tools/qualify/profiles/<runtime-id>.json`, and its base name MUST equal its `runtime_id`. Copy an existing one, such as `gemini-cli.json`. It holds:

- the names by which the runtime is known, `identity_tokens`;
- the paths `notes_path`, `measurement_path`, and `published_sample`, relative to the repository root;
- the arguments for each surface, in `entry_points`;
- how to find the end of a turn in structured output, in `recognizers`;
- what the runtime cannot do: `declarations` for cases, on every surface or only on the one named in `surface`, `absent_surfaces` for surfaces, and `not_inducible_cases`;
- the capability gaps that Sortie announces for it at run time, `capability_gap_labels`.

Decoding is strict. An unknown member, a missing required one, or a case outside its capability is an error. The cases `runtime_refusal` and `non_retryable_refusal` come from one observation, so a gap declared for one MUST be declared for the other.

A surface that is declared absent still needs its arguments in `entry_points`, because a live run starts it once. The run fails if that launch ends in a recognizable result.

### Recognizers with special needs

- A failed turn, or a turn cut off at a limit, can be reported on another line than the final one. `error_locator` and `limit_locator` select that line, and the limit is looked for first.
- A locator names the key that identifies its line with `discriminator_key`, or with `discriminator_path` when the key is nested. Exactly one of them is required in the mode `discriminated`.
- A runtime that takes its model from a variable uses `model_env`. Its `failing_value` points the runtime at a local stand-in for the model provider, and the failure and limit cases are then forced there.

## Qualify a runtime for the first time

1. **Create the files the profile names.** The profile loads only when `notes_path`, `measurement_path`, and `published_sample` exist, and the sample must be a workflow file. Write the example workflow, and put placeholder files at the two other paths.

2. **Set the coordinates.** The values are read from the environment and not printed.

   | Variable | Value |
   | --- | --- |
   | `SORTIE_CLIENTPROTOCOL_QUALIFICATION_TEST` | `1`, the gate |
   | `SORTIE_CLIENTPROTOCOL_QUALIFICATION_COMMAND` | The executable, as a path or a name on `PATH`, without arguments |
   | `SORTIE_CLIENTPROTOCOL_QUALIFICATION_MODEL` | The model for every surface |
   | `SORTIE_CLIENTPROTOCOL_QUALIFICATION_AUTH_ENV_NAMES` | Names of the credential variables, separated by commas; empty for a runtime with a stored login |
   | `SORTIE_CLIENTPROTOCOL_QUALIFICATION_PROFILE` | The profile, as an absolute path or relative to `tools/qualify/probe` |

3. **Run the capture** with `make qualify-live`. It drives a live model for minutes and spends provider quota, and no automated workflow runs it.

4. **Read the result.** The log names the directory, `sortie-qualification-*` in the system's temporary directory. `summary.txt` there is the report. The run ends as failed while the notes are still a placeholder, but everything is written before that check.

5. **Write the notes** from the report, with the [graded sections](#graded-sections-of-the-adapter-notes).

6. **Track the measurement.** Copy `evidence.jsonl`, `measurement.json`, and `provenance.json` into the directory of `measurement_path`.

7. **Check everything** with `make test-tools`.

### When a live run ends without a result

- The gate is unset or its name is misspelled: the test is skipped, and the command reports success. Read the skip line, not the exit status.
- A named credential variable has no value: the test is skipped too, because credentials are made for one run.
- `..._AUTH_ENV_NAMES` is not set at all, or another coordinate is missing or malformed: the run fails.

## Score a capture again without a run

These targets work on a saved capture. They need no runtime, credential, or network:

| Command | Effect |
| --- | --- |
| `make qualify-report CAPTURE_DIR=<dir> PROFILE=<file>` | Derives the report again and prints it. Writes nothing |
| `make qualify-reemit CAPTURE_DIR=<dir> PROFILE=<file>` | Writes `measurement.json` and the digests in `provenance.json` again |

Give absolute paths, or paths relative to `tools/qualify/eval`:

```bash
make qualify-report CAPTURE_DIR=../probe/testdata/gemini-cli PROFILE=../profiles/gemini-cli.json
```

`qualify-reemit` is for a change in the scoring code. It refuses to change a conclusion while the evaluator version is the same, and a change under a new version needs the run's `observations.jsonl`.

It also binds the old evidence to the profile as it is at that moment. Do not use it to make an edited profile pass the checks: measure again.

## Graded sections of the adapter notes

The notes of a qualified runtime carry the measured result in a form that a test compares with the measurement. They MUST contain:

- these headings, in this order, with other headings allowed between them: `## Entry points`, `## Load-bearing capability observations`, `## Protocol-specific observations`, `## Native headless observations`, `## Workspace trust and process boundary`, `## Excluded capability cases`, `## Unobserved surfaces`;
- exactly one line `Eligibility: <verdict>`;
- exactly one line `Product conformance: <verdict>` if the run answered that question, and none if it did not;
- one row for each measured pair, in the form `- protocol token_ceiling: Observed: gap`;
- under the last two headings, as list items, the excluded cases and unobserved rows that the measurement names, and no others;
- the sentence "Windows live qualification is unobserved".

The label in a row follows from the grade:

| Grade | Label |
| --- | --- |
| `usable`, `gap` | `Observed:` |
| `not_observed` | `Not observed:` |
| `not_applicable` | `Not applicable:` |
| `declared_gap` | `Declared gap:` |
| `not_inducible` | `Not inducible:` |

The notes MUST NOT contain a version number of the form `1.2.3`, a date such as `2026-01-31`, or a line that begins by setting an environment variable, such as `NAME=value`. A missing row, an extra row, or a wrong grade is an error in the notes. Correct the notes, never the measurement.

Everything else in the notes is free text, described in [What adapter notes are for](adding-an-agent-adapter.md#what-adapter-notes-are-for).

## How a measurement is kept current

A measurement describes one binary at one time, and vendors keep releasing. These checks watch it:

| Check | Runs | Finds |
| --- | --- | --- |
| Staleness check in `make test-tools` | On each CI run, offline | A profile, evidence, measurement, or notes file that no longer agrees with the others |
| Capability gap comparison | In the [nightly shards](testing.md#nightly-runs), scripted and live | A runtime whose capabilities differ from its profile |
| A new capture | By hand | What changed, with grades |

The staleness check also fails when a `WORKFLOW.*.md` example for `agent-client-protocol` is not named as `published_sample` by exactly one profile.

### The capability gap comparison

Each nightly shard of a runtime names the profile in `SORTIE_CLIENTPROTOCOL_PROFILE`. During a turn that the suite runs anyway, the test collects the capability gaps that the adapter announces: tool servers, token counts, session continuation, and agent version. It adds token counts when the turn's result has no measured figure, so it also shows whether a token figure arrived.

The collected set must equal `capability_gap_labels`. A label that appears fails the run, and so does one that disappears. Without the variable, the comparison is left out and that is logged. A path that cannot be read fails the run.

A failure says that something moved, not what it costs, because a label carries no grade. It is the reason to refresh the runtime.

## Refresh after the runtime changed

1. Run the adapter's own live suite against the new binary, behind its `SORTIE_<ADAPTER>_TEST=1` gate. Look at the tests that check the shape of what the runtime sends, such as handshake fields and the members of the final event. Only these tell a changed runtime from a fixture that still parses.
2. For a runtime of the kind `agent-client-protocol`, bring its profile up to date: arguments, recognizers, declared gaps, absent surfaces, and gap labels.
3. Capture again with `make qualify-live`, and compare the report with the tracked measurement and the notes.
4. Update the notes, and copy the new evidence, measurement, and provenance over the tracked ones.
5. Run `make test-tools`.

A kind with a package of its own has no profile. For it, the refresh is the first step and an update of its notes.
