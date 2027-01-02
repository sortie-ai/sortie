# Adding an agent adapter: a new agent kind or a new runtime

An agent adapter connects Sortie to a coding agent runtime. A runtime that speaks the Agent Client Protocol needs no Go package: the generic kind `agent-client-protocol` drives it, and you add a profile and a measurement. Any other runtime needs a Go package that registers a new agent kind.

Start with the protocol whenever the runtime supports it. That route already has the package boundary and the test suite that a new kind has to build.

These are the steps. The rules an adapter must meet are in the [agent adapter contract](../agents/adapter-contract.md), and the assertions its tests must call are in [Duties of a test suite](testing.md). To update a runtime that Sortie already supports, see [Refresh after the runtime changed](runtime-qualification.md#refresh-after-the-runtime-changed).

## Add a new agent kind

### Create the package

Add `internal/agent/<name>`, one package per kind. Its package comment names the external system and says that the package implements `domain.AgentAdapter`. Put the compile-time assertion next to the type:

```go
var _ domain.AgentAdapter = (*YourAdapter)(nil)
```

To find the existing adapters, search `internal/agent` for this assertion.

### Write the operations

Implement `StartSession`, `RunTurn`, and `StopSession` by the [contract](../agents/adapter-contract.md#operations). These calls do the shared part of `StartSession`:

| Task | Call |
| --- | --- |
| Report a settings block you cannot parse, with the text of your validator | `agentcore.SettingsError` |
| Read `model` and `effort` | `registry.ModelSetting`, `registry.EffortSetting` |
| Resolve the binary | `agentcore.ResolveBinary` |
| Decide whether a session is resumed, with your `agentcore.ResumeProbe` | `agentcore.ResolveSessionStart` |
| Choose the tool servers and deliver Sortie's own | `agentcore.ResolveToolDelivery`, which returns an `agentcore.ToolSession` |

Read every setting in `StartSession`, before anything launches, and keep it in the state of the session. The constructor takes no arguments. Set `CarriedHistory` of the returned session from the decided start, not from the id you asked for.

Parse the wire format of the runtime inside the package, and return only domain types.

### Support the credential check

Sortie verifies a credential by running a short session through your own operations, with `StartSessionParams.CredentialVerification` set. What that session may carry, and how a refusal is reported, is in [credential-verification.md](../agents/credential-verification.md). In the code:

- Put each switch that drops agent context behind `StartSessionParams.ReducedVerificationContext()`, not behind `CredentialVerification`. The second try with the full context would otherwise still use the switch that the runtime rejected.
- Give a runtime whose system prompt can be replaced the text `agentcore.VerificationSystemPrompt`.
- Report a structured refusal at session start with `agentcore.CredentialRefusedError`. When a turn reports it through `agentcore.TurnEvidence`, set the error kind `domain.ErrCredentialUnverified` and the message from `agentcore.CredentialRefusedMessage`. Do this on working turns too.
- Build each auxiliary launch, such as the deletion of the stored conversation, with `LaunchTarget.AuxiliaryCommand`, and bound it with `agentcore.AuxiliaryTimeout`.
- Report a lost SSH connection with `sshutil.ErrConnectionFailed`, as `sshutil.ConnectionFailed` detects it.

### Use the shared packages

Look for a helper here before you write one. A contract rule fails a package that declares a helper under a name that a shared package owns.

| Package under `internal/agent` | Concern |
| --- | --- |
| `agentcore` | Sessions, events, turn outcome, tool delivery, and the runner for kinds with one process per turn |
| `procutil` | Process groups, shutdown, Windows containment, and bounded output capture |
| `usage` | Spend figures, amounts, and usage windows |
| `mcpconfig` | Tool server configuration in each dialect |
| `toolrelay` | The relay that serves Sortie's tools over HTTP |
| `sshutil` | SSH launches |
| `jsonrpc` | JSON-RPC framing and message delivery, for a runtime with a lasting connection |
| `agenttest` and its subpackages | Shared assertions, for test files only |

A helper that does not exist yet, and that a second adapter would need, goes into a package named for its concern. It never goes into `internal/domain`. List a new shared package in `contractSharedFamilyPackages` of `internal/adaptertest`, with the reason, or no adapter may import it.

Logic that only one runtime needs stays in the package of that runtime.

### Build on the per-turn runner

A kind that starts one process per turn begins with `agentcore.NewForkPerTurnSession`. The runner owns the launch, the output, the reap, the stop, and the order in which an ending is decided. The adapter supplies its arguments, its line parser, its usage source, and the environment.

Optional members of `agentcore.ForkPerTurnHooks` cover the differences between runtimes:

| Hook | Use |
| --- | --- |
| `PromptOnStdin` | The runtime reads its prompt from standard input |
| `FirstEventTimeout` | Deadline for the first accepted line |
| `SettleUsage` | Usage that is read after the process exits |
| `PullWindows`, `RefusalWindowReset` | Usage windows that Sortie asks for after a turn |
| `TurnEnv` | Environment of the process and the settings an SSH launch carries |
| `Tools`, `ToolPlacement` | Tool servers, and where their configuration goes on a remote launch |

`ParseLine` can return `agentcore.EndTurn` to end a turn from its output. When the runner lacks something the runtime needs, add a hook to it in the same change. Do not copy the runner into the adapter.

### Register the kind

Call `registry.Agents.RegisterWithMeta` in `init()`. The plain `Register` declares no usage source, so it panics at start.

```go
func init() {
    registry.Agents.RegisterWithMeta("your-kind", NewYourAdapter, registry.AgentMeta{
        RequiresCommand:       true,
        DefaultCommand:        defaultCommand,
        ValidateAgentConfig:   validateConfig,
        MCPDialect:            registry.MCPDialectMCPServersJSON,
        UsageSources:          yourUsageSources,
        CredentialEnv:         registry.DeclareCredentialEnv("YOUR_API_KEY"),
        EffortForwarding:      registry.EffortForwarded,
        VerificationContext:   registry.DeclareVerificationContext(),
        UsageLimitRecognition: registry.UsageLimitRecognized,
    })
}
```

Each declaration is explained in [What a kind declares](../agents/adapter-contract.md#what-a-kind-declares). Declare what your code does, not what the runtime could support. For `UsageSources`, read your own code that emits `token_usage` and sets the model, not the documentation of the runtime. The rules are in [Usage sources](../agents/usage-accounting.md#usage-sources). In the code, the value is a `usage.Sources`, declared beside the parser:

| Member | Value |
| --- | --- |
| `Live`, required | `usage.SourceOutput` or `usage.SourceProtocol`, with `usage.StrategyLive`; `Spend.Shape`, `Spend.Amounts`, or both |
| `Records`, optional | `usage.SourceJournal` with `usage.StrategyRecords` and the shape `usage.SpendPerRequest` |
| `Spend.Shape` of a running session total | `usage.SpendSessionCumulative` |
| `Spend.Replay` of a live source | What a resumed session repeats: `usage.ReplayLastFigure`, or `usage.ReplayNone` for nothing |
| `Shape` of an amount in `Records` | `usage.AmountPerRequest` |
| `Shape` of an amount in `Live` | `usage.AmountPerTurn` or `usage.AmountSessionCumulative` |
| `Unit` of an amount | `domain.UnitUSD`, or the plural name of a vendor unit such as `credits`; each unit once |
| `Currency` of an amount | Set instead of `Unit` when each reading names its own unit |

With a running session total, the usage package leaves out what a resumed session spent before. The adapter subtracts nothing. A live reading may carry the running total of each model in `usage.SpendReading.ByModel`, and the turn is then split by model.

The parser puts amounts into `SpendReading.Amounts` as `usage.AmountReading`. Leave `Amount` nil when the member is absent, null, not a finite number, or negative, so that it reads as unknown and not as zero.

A kind that settles its usage at the end of a turn has to build on `agentcore.TurnEndUsage`. How is in the [contract rules](testing.md#rules-for-adapter-packages).

### Link the package into the binary

Add a blank import of the package to `cmd/sortie/main.go`, beside the other kinds. No other production code imports it, and the orchestrator needs no change. `go build` also accepts an import from the orchestrator, but the contract tests reject it: the orchestrator would then depend on one runtime.

### Test it

Call the assertions listed in [Agent adapter suites](testing.md#agent-adapter-suites), and put the live tests behind one variable, `SORTIE_<ADAPTER>_TEST=1`.

Then run `make test`. It includes the contract tests, which fail on a forbidden import, on a duplicated helper, and on the name of a runtime outside its own package, and the completeness tests, which name a kind that lacks a declaration or an assertion. Fix these first. The code can compile and run while they fail.

### Write the adapter notes

Add `docs/<runtime>-adapter-notes.md`, as described in [What adapter notes are for](#what-adapter-notes-are-for).

## Add a runtime over the Agent Client Protocol

1. **Write an example workflow.** Add `examples/WORKFLOW.agent-client-protocol.<runtime>.md` with `agent.kind: agent-client-protocol` and, in `agent.command`, the binary with the flag or subcommand for protocol mode, such as `gemini --acp`. Check it with `sortie validate`. The settings are in [agent-client-protocol-settings.md](../configuration/agent-client-protocol-settings.md).
2. **Write the profile** of the runtime, `tools/qualify/profiles/<runtime-id>.json`, as described in [The runtime profile](runtime-qualification.md#the-runtime-profile).
3. **Measure the runtime.** Follow [Qualify a runtime for the first time](runtime-qualification.md#qualify-a-runtime-for-the-first-time). The result is a report, the adapter notes, and a tracked measurement. The runtime may be added with any verdict. The notes record the gaps.
4. **Declare usage, limits, and verification.** What the runtime reports about spend, usage limits, and token limits goes into `internal/agent/clientprotocol/usagesource`. The rules are in the [protocol notes](../agent-client-protocol-adapter-notes.md). If the runtime can drop agent context in the credential check, [add a reduction](#add-a-reduction-of-the-credential-check). The transport itself names no runtime.
5. **Add the nightly rows.** Give the runtime a live shard and, if it can continue a session that it created, a scripted shard. The variables are in [Variables of the protocol kind's suite](testing.md#variables-of-the-protocol-kinds-suite).

The kind declares no credential variables, because it stands for no particular runtime. What the binary needs to sign in reaches it like any other environment variable. On an SSH worker, name the variable in [`worker.ssh_pass_env`](../agents/ssh-workers.md).

### Add a reduction of the credential check

A reduction keeps the instructions and tools of the runtime out of the [credential check](../agents/credential-verification.md#reductions-for-protocol-runtimes). Use only [switches that qualify](../agents/credential-verification.md#which-switches-qualify). Add a file to `internal/agent/clientprotocol/usagesource` with a type that implements `VerificationAddition`, and register it from `init()` in `VerificationAdditions` under the name of the runtime:

| Method | Duty |
| --- | --- |
| `Claim` | Refuses a command line that does not name the runtime, and then creates nothing. Otherwise it creates the file that a switch names, if any, and returns the environment entries, merges, and arguments to add |
| `Context` | Declares what the request still carries when the switches apply |
| `Close` | Removes what `Claim` created. It has to be safe without a claim and when called twice |

`Claim` also refuses a remote launch, unless every switch is a merge into an environment value. A file that Sortie writes exists only on its own host.

A reduction that drops a component needs a [nightly row](testing.md#nightly-runs) that runs only the verification context case of the scripted-model suite. If the runtime cannot be driven against the scripted model, declare every component as kept. The reduction then claims no saving and needs no row.

## Move a runtime from its own kind to the protocol

These rules hold when a runtime that has an agent kind of its own can also run through `agent-client-protocol`. They exist so that no upgrade breaks a workflow file or takes away a capability that an operator has. The reasons are in [ADR-0030](../decisions/0030-keep-both-kinds-registered-and-retire-only-at-parity.md).

`codex` and `claude-code` are excluded: neither is deprecated or retired, and no bridge to the protocol is used for them. A move is considered for one of these runtimes only after it ships a protocol mode of its own ([ADR-0040](../decisions/0040-keep-the-codex-and-claude-code-kinds-as-the-routes-to-their-clis.md)).

1. **Move.** Point operators to the protocol only when the [`Eligibility:` verdict](runtime-qualification.md#verdicts) of the runtime is `qualified`. With `not_qualified` or `unmeasured` the runtime stays on its own kind: close the gap, then measure again. Both kinds stay registered and documented, and Sortie does not rewrite a workflow file.
2. **Compare the routes.** Record in the notes of the runtime what each route delivers: one row for each capability and each settings key, and the accepted differences. Grade a row from a measurement, not from help output, and mark one that could not be measured as unmeasured.
3. **Deprecate.** Declare `Deprecation` only when every row is graded and the operator documentation says what each loss costs, with the advice to stay on the old kind while the capability is needed. The kind [keeps running with a warning](../agents/adapter-contract.md#deprecated-and-retired-kinds).
4. **Remove.** Remove the adapter in a later change, after the deprecation has stood for at least one release, preferably two. No row may still take away a capability that an operator has, no row may be unmeasured, and every deployment has to have moved. Nothing does this automatically: a maintainer decides.

On removal, register a retirement with a [conversion](../configuration/retired-agent-kinds.md), so that a workflow that names the kind still loads. If the settings have no conversion that keeps the behavior, or a removal would cost an operator a capability, these rules do not decide, and the case needs a decision record of its own.

## What adapter notes are for

The notes of a runtime, `docs/<runtime>-adapter-notes.md`, are for the next person who changes its adapter. They answer what the runtime does in practice, where it contradicts its own documentation, and what has gone wrong before. They are named by runtime, not by agent kind, because several runtimes share the protocol kind.

These belong in the notes:

- the fact about the runtime that explains most of the adapter's behavior;
- how to get details that change, such as flags or models, from the installed binary;
- exit codes and output that the adapter has to work around;
- measurements that contradict the vendor's documentation.

These do not:

- a history of the file or of the adapter;
- the version of the binary, which the adapter reads from the runtime where it can;
- a repetition of the vendor's documentation;
- a block quote at the top, or hard-wrapped lines.

The notes of a qualified runtime also have [sections that a test compares with the measurement](runtime-qualification.md#graded-sections-of-the-adapter-notes).
