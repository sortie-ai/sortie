# Duties of a test suite: contract rules, conformance assertions, and nightly runs

Every adapter promises the orchestrator the same behavior. The compiler checks only the method signatures, and shared tests check the rest. This page says which of them a suite MUST call, what the scripted-model and live suites prove, and how nightly results open an incident, a GitHub issue.

How to write and run a test and how it waits are in [CONTRIBUTING.md](../../CONTRIBUTING.md#testing-conventions) and [AGENTS.md](../../AGENTS.md#gotchas). The steps for a new agent kind are in [Adding an agent adapter](adding-an-agent-adapter.md).

## Contract rules in `internal/adaptertest`

A contract rule is a test that parses the source and fails on a forbidden construct, with the file and line. `make test` includes them.

### Rules for adapter packages

These rules read the packages under `internal/tracker`, `internal/scm`, `internal/agent`, and `internal/notify`. `IDENTITY` reaches further.

| Rule | Fails on |
| --- | --- |
| `BAN` | A top-level function with the name of a helper that a shared package owns |
| `IMPORT` | An import of the orchestrator or of another adapter's package, in test files too |
| `METRICS` | A tracker operation that does not record through `trackermetrics.Track` |
| `HOOK` | A tracker kind that registers no configuration validation hook |
| `BLOCKER` | A tracker kind that declares no blocker source, or declares a per-issue source and never marks blockers unresolved |
| `LINKER` | A tracker adapter that does not assert `domain.ProjectLinker` |
| `IDENTITY` | An agent package that names another runtime, or decides by the agent name from the handshake |
| `STOPGRACE` | An agent package that reads the default stop grace; call `procutil.StopGrace` |
| `READTIMEOUT` | An agent package that reads `ReadTimeoutMS`; call `agentcore.ReadTimeout` or `agentcore.FirstResponseTimeout` |
| `USAGESUM` | An agent package that adds token counters by hand; call `agentcore.AddUsage` |

The name of a runtime that has a qualification profile but no agent kind of its own, such as `gemini`, breaks `IDENTITY` anywhere under `cmd` and `internal`. In test files only an identifier does, not a string. Exempt are the per-runtime declarations in `internal/agent/clientprotocol/usagesource` and the provider names of the price catalog.

Some checks carry no rule name:

- A tracker kind that declares no issue fields fails.
- Production code of `internal/orchestrator` may import from these families only the shared packages that `contractSharedFamilyPackages` marks for it. Its tests may also import the other shared packages, and a package that registers a kind as a blank import.
- A discarded string assertion (`value, _ := v.(string)`) fails in an adapter package and in `internal/config`, because it turns a wrong type into an empty string. Use `typeutil.StringField`.
- `TestUsageDeclarationContractInvariant`, in `internal/agent/agentcore`, checks a kind that settles usage at the end of a turn. The kind constructs one `agentcore.TurnEndUsage` per session, directly in `StartSession` and not in a closure declared there, and finalizes every turn through its `Finalize`. Its package names neither `domain.EventTokenUsage` nor `agentcore.FinalizeTurn`.

### Rules for processes, files, and output

These rules read production code under `cmd`, `internal`, and `tools/qualify`, except `HANDLER`, which leaves `tools/qualify` out.

| Rule | Fails on |
| --- | --- |
| `CAPTURE` | Process output captured, or a process started or waited for, other than through `procutil.RunCapture` or `procutil.StartCapture` |
| `SINK` | An output writer that is not on the list of writers that cannot block |
| `TEARDOWN` | `Cancel` or `WaitDelay` of a command set by hand; call `procutil.SetGroupCancel` or `procutil.SetGroupKill` |
| `REAPER` | A process reaper started with no logger or with the default logger |
| `LIFECYCLE` | A runtime process that an adapter starts itself without `procutil.StartOutputRelease`; one process per turn belongs on `agentcore.NewForkPerTurnSession` |
| `GROUPSIGNAL` | A raw `kill` of a process group or set of processes outside `procutil`, or `kill` used as a value |
| `ANCHOR` | `.sortie` reached other than through `internal/workspacekit` |
| `WORKDIR` | A command's directory set at a place that is not listed as verifying the workspace first |
| `MCPMODEL` | An agent adapter that reads or renders the tool-server configuration; call `agentcore.ResolveToolDelivery` |
| `HANDLER` | A `log/slog` handler built outside `internal/logging`, an import of `log`, or a write to standard output or error outside `package main` |

`HANDLER` protects [the masking of secrets](../security.md): a record that bypasses the handler of `internal/logging` is not masked. Packages whose production files import `testing` are exempt from it.

### Exceptions and new rules

An exception is an allowlist entry in `internal/adaptertest` that MUST state its reason: the package owns the mechanism, is test support, or is a case the rule does not mean. `BLOCKER` and the check for issue fields take no exception.

A new rule MUST come with fixtures that break it and fixtures that comply. It MUST fail when it examined no file or when an allowlist entry names a missing directory, because a renamed directory would otherwise turn it off in silence.

## Tracker adapter suites

The suite of each tracker adapter, a forge package in its tracker role included, MUST call the assertions of `internal/adaptertest/tracker.go`. No test checks that the calls exist, so a reviewer does.

| Assertion | Behavior it checks |
| --- | --- |
| `AssertIssueNormalized` | An issue has an ID and an identifier, and labels are a non-nil lowercase list |
| `AssertCommentsAscending` | Comments are oldest first |
| `AssertPostedCommentListed` | The next fetch lists a posted comment once, under the ID the write returned |
| `AssertEmptyNonNil` | An empty list is not nil |
| `AssertStateMapOmitsMissing` | The state map leaves out an unknown ID |
| `AssertNoRequestOnEmptyInput` | Empty input sends no request |
| `AssertTrackerErrorKind` | An error has the expected kind, for each kind the adapter can produce |
| `AssertLabelAddIsAdditive` | Adding a label keeps the others |
| `AssertLabelVisible` | The next issue fetch and candidate listing show an added label and not a removed one |
| `AssertCandidateBlockerSource` | The blocker fields of a candidate agree with the declared blocker source |
| `AssertBlockerRefsNormalized` | Where the tracker reports blockers: a resolved blocker list is not nil, and its entries have an ID and an identifier |
| `AssertBlockerIdentifiersMatchIssue` | A blocker's identifier has the same form as an issue's |
| `AssertCandidatePriority` | Priority ranks follow the tracker's order, an issue without a priority has none, and only the declared priority and type fields are filled |

Without a shared assertion, the suite MUST also show that removing an absent label writes nothing and that paging keeps the order of the tracker. The behavior itself is in the [tracker adapter contract](../trackers/tracker-contract.md).

## Source-control and CI provider suites

Each source-control adapter's suite MUST call the assertions of `internal/adaptertest/scm.go`:

| Assertion | Behavior it checks |
| --- | --- |
| `AssertSCMErrorKind` | An error has the expected kind, for the auth, not-found, payload, and API kinds |
| `AssertAlreadyMergedMarker` | A merge that lost to an external merge is a conflict whose message holds `already merged` |
| `AssertBranchAbsentDisposition` | Deleting an absent branch returns the not-found kind |
| `AssertLabelAbsentDisposition` | Removing an absent label returns no error |
| `AssertLabelEventsOrdered` | Label events are oldest first |
| `AssertLabelEventTimestampRejected` | A label event with an unreadable time fails the read with the payload kind and returns no events |
| `AssertReviewCommentTimestampTolerated` | A review comment with an unreadable time does not fail the read and carries the zero time |

It MUST also call `AssertEmptyNonNil` for each list method.

Each CI provider's suite MUST call `AssertCIAggregateMatchesCore` with a result that holds at least one failed run, one unfinished run, and one successful run. It compares the provider's status and failing count with the shared forge rules.

Duties of one forge have no shared assertion, so its suite tests them directly:

- A forge whose review decision is computed from the submission times of reviews fails that read when a review that can change the verdict has an unreadable time.
- Gitea reports the sides of a diff in separate line fields and never says that a comment is outdated. Its suite checks that a comment carries the line of its own side and that none is marked outdated.

## Agent adapter suites

### Assertions a completeness test requires

Tests in `cmd/sortie` fail, naming the registered kind, when a required call is missing. The call MUST stand in a test function of the kind's own package, not in a helper.

| Assertion | Kinds that need it |
| --- | --- |
| `agenttest.AssertSessionContinuity` | Every registered kind, `mock` included |
| `agenttest.AssertUsageReporting` | Every registered kind |
| `credentialtest.AssertCredentialVerification` | Every registered kind |
| `agenttest.AssertMCPInjection` | Kinds that deliver tools to the runtime |
| `agenttest.AssertEffortForwarding` | Kinds that declare `effort` as forwarded |
| `agenttest.AssertUsageLimitRefusal` | Kinds that require an agent command and recognize a usage-limit refusal |
| `credentialtest.AssertEarlyExitReport` | Kinds that require an agent command |
| `fakemodel.AssertConformance` | Kinds that require an agent command |

`AssertSessionContinuity` starts the kind's own adapter against a runtime that holds one session. It checks a fresh start, a resume of that session, and a resume of a session the runtime does not hold.

`AssertCredentialVerification` needs a case with a working and one with a refused credential, and for a kind that requires an agent command one with a failed SSH connection.

`AssertEarlyExitReport` starts a fake runtime that exits before it responds: in a verification session, in a working session, in one over a stand-in `ssh`, and in one whose runtime first prints a line that is not JSON. A working session includes its first turn when the start succeeds. All of them MUST end with [the early-exit report](../agents/process-lifecycle.md), with the command as a string and as a list. The assertion also covers a launch without a command and one under a cancelled context.

Other completeness tests read declarations and fail when a kind:

- does not declare its credential variables, what its verification request still carries, or whether it forwards `effort`;
- declares `effort` as not forwarded while its code reads the key;
- is deprecated or retired and names as its replacement itself, an unregistered kind, or a deprecated one;
- is retired and has no conversion or no declaration of its credential variables.

### Assertions a reviewer requires

- `agenttest.AssertUsageContract` on the adapter's own event stream: token counters never fall.
- `agenttest.AssertMeasurementAbsent` where the runtime gives no token usage for a run: the adapter sends no `token_usage` event, and the run is unmeasured.
- `dispositiontest.AssertDispositionContract` for the ways a turn ends. Where the runtime reports task completion, a turn that the agent declared complete and one that ended without the report MUST give different results.
- `agenttest.AssertSessionIDContract`, and for a kind that launches a runtime `agenttest.AssertMalformedMCPConfigRejected`.

### Captured output in token accounting tests

Each agent adapter has a regression test which shows that its token counters cover the whole run and never fall. Its input MUST be output captured from the runtime, because a hand-written constant repeats the author's belief about the runtime. No test enforces this.

These exceptions are allowed and stated beside the fixture:

- A message that no probe can produce MAY be derived from the schema that the runtime's own binary generates. The fixture names the schema type.
- A captured line MAY lack members that the adapter does not read. It names the removed members.

## The scripted-model suite

`fakemodel.AssertConformance` starts the installed runtime through its adapter and answers its model requests from a fixed script on a loopback address. It spends no quota and knows the exact figures to expect. It runs as `TestIntegration_ScriptedModel`, under the package's gate.

The suite describes its runtime in a `fakemodel.Binding`. A completeness test fails when the binding of a kind that requires an agent command has no `Spend`, or no `SSH` although the kind delivers tools. The settings of the binding MUST let the runtime resume a session it stored.

### What a turn must show

- **Usage.** The turn reports exactly what the endpoint served, per token class and, for a kind that reports it, per model. The turn also names the source that settled the figure, as `Spend` declares it. With `Spend.LowerBound`, a completed turn flags unaccounted spend, and its figure is still exact. A runtime that reports only amounts, such as credits, leaves the turn unmeasured.
- **Usage without `Spend`.** The protocol kind runs so when `SPEND_DECLARATION` is unset. If the kind's live source then declares a lower bound, the turn may report less than was served, or no figure with unaccounted spend flagged.
- **Tools.** Each scripted tool call gives one tool result, and its output reaches the endpoint.
- **Credential.** Every credential variable holds a stand-in value. It appears in the credential header of a turn's requests, and in no request body, event, or captured stream.
- **End of the script.** A turn that asks for more answers than the script holds ends as failed within a bound and carries the endpoint's error. A runtime whose [qualification profile](runtime-qualification.md) says that it folds a model failure into a completed turn is held to that.
- **Refusal.** When the binding has a refusal case, a call that the session's policy refuses reaches the endpoint as a tool result, unless the runtime ends the turn on the refusal. No request carries the file's content. The adapter reports one failed tool result and the permission notice, and the turn completes.
- **Tool server.** The scripted model calls `sortie_status` on the real tool server. The process that answers holds the `SORTIE_DISPATCH_ID` and `SORTIE_WORKSPACE` of the generated configuration.
- **Verification context.** A verification and a working session send the same prompt from one home and workspace, with the same model and credentials. The verification request carries no more tools and instruction files than the kind declares, and Sortie's replacement prompt when the system prompt is dropped. The working request carries each instruction file that verification drops, which proves that the runtime reads it. A kind that drops user instructions MUST set `Binding.UserInstructions`, the path of the user file relative to the home directory.

### Interrupted turns

The endpoint holds a model request open, and only then is the turn cancelled, the session stopped, or the runtime killed. The turn ends within a bound, and so does the held request. After the stop returns, each process the session reported and its process group are gone. Every other process that ran during the hold exits within a bound, also one outside the group. The process checks are skipped on a platform without a process probe.

| Interruption | Result of the turn | Unaccounted spend |
| --- | --- | --- |
| Cancelled before the model answered | Cancelled | No |
| Session stopped before the model answered | Cancelled or failed | No |
| Cancelled after the model answered once | Cancelled | Yes |
| Runtime killed after the model answered once (needs `Spend`) | Failed | Yes |

For a binding that names a records source, the last two turns also report the exact figure and name the records as its source. Without one, no exact figure is required of them. If the runtime writes records only when a turn ends and had not yet written them, the amount of a killed turn is unknown, never zero. The same holds for a cancelled turn when the kind cancels by ending the process.

### Continued and resumed sessions

Each prompt and answer carries its own marker, which the suite looks for in the requests.

| Turn | Its request carries | Carried history reported |
| --- | --- | --- |
| Second turn of a session | The prompt and answer of the first turn | No |
| First turn of a fresh session | No marker of an earlier session | No |
| Turn of a resumed session | Every prompt and answer of the original session | Yes |
| Resume of an identifier the runtime never stored | No marker of the original session | No |

The resumed session keeps the original identifier. The fresh session and the resume of an unknown identifier report a different one that is not empty. A scripted answer that no request asked for fails the test.

A resumed turn reports exactly the usage served during it. With `Spend` set, each turn of these sessions reports the exact figure for its session up to that turn.

### The SSH variant

`Binding.SSH` says how to install the runtime in a container that runs sshd, or why to skip. The variant repeats the tool-server case, the cancellation before an answer, and the session stop, and with `Spend` also the cancellation after an answer, the kill, and the continued sessions. The tool-server case also checks usage: the figure equals what the endpoint served, or the run is unmeasured when the kind cannot carry a figure on a remote launch. With port forwarding refused, the session MUST declare the missing tools and still complete its turn. Required host tools are in [CONTRIBUTING.md](../../CONTRIBUTING.md#integration-tests).

### A turn of your own

`fakemodel.RunCustomTurn` drives one turn with its own script, prompt, and settings, locally or over SSH. It asserts nothing, so the caller checks the returned run, for example with `fakemodel.AssertExactUsage`. Like `AssertConformance` it sets environment variables, so neither runs in a parallel test.

An answer in the script can carry HTTP headers. Name requests with tools that the runtime sends on its own account with `fakemodel.Background`: the endpoint answers them outside the script, and the turn's own requests keep their order.

## Live suites and their gate

One variable, `SORTIE_<ADAPTER>_TEST=1`, turns on every live test of an adapter package. When it is unset or has another value, each test skips and names the variable. There is no second gate for an operation and no exception for read-only tests. Variables for credentials and models do nothing without the gate. The end-to-end tests of `internal/orchestrator` have a gate of their own, `SORTIE_GITHUB_E2E=1`.

- A skipped live test is reported as skipped, never as passed.
- When a run enables the gate, a failing live test MUST fail the job.
- A test against a real tracker or forge SHOULD use identifiers of its own and SHOULD remove what it created.

The live suite of a kind that launches a runtime also has these cases:

| Case | What it proves | Skips when |
| --- | --- | --- |
| Working credential | `credentialtest.VerifyLiveUsage`: the verification turn succeeds. It reports a figure above zero or flags unaccounted spend; a kind that can carry no figure reports none | |
| Refused credential | `credentialtest.SetRefusedCredential`: the run ends with `credential_unverified`, or with the early-exit report when the runtime only exits | `SORTIE_<ADAPTER>_CREDENTIAL_ENV` does not name the credential variables |
| Unknown switch | A verification session and a working session both end with the early-exit report | The runtime accepts the switch; the skip says so |

## Variables of the protocol kind's suite

The suite of `agent-client-protocol` learns its runtime from variables with the prefix `SORTIE_CLIENTPROTOCOL_`. The gate is `SORTIE_CLIENTPROTOCOL_TEST`.

| Variable, without the prefix | Value |
| --- | --- |
| `COMMAND` | The launch command; required |
| `PROFILE` | Path of the runtime's qualification profile |
| `CREDENTIAL_ENV` | Names of the credential variables, separated by commas |
| `MODEL_BASE_URL_ENV` | Name of the variable through which the runtime takes its model address, or the path of the file written from `MODEL_DOCUMENT` |
| `MODEL_DOCUMENT` | Text of a provider document, with `{url}` in place of the address, for a runtime that reads the address from a file |
| `MODEL_DOCUMENT_PATH` | Fixed place of that document relative to the home directory, instead of `MODEL_BASE_URL_ENV`; needs `MODEL_DOCUMENT` |
| `SPEND_DECLARATION` | Name of the usage declaration the run proves |
| `REPORTED_MODEL_PREFIX` | Text the runtime puts before a model's name |
| `USER_INSTRUCTIONS` | Path of the user instruction file relative to the home directory, when verification drops user instructions |
| `STATUS_CALL` | JSON object with the `name` and `arguments` of the call that reaches `sortie_status`, when the runtime does not offer the tool under its name |
| `HTTP_TOOLS` | `1` when the runtime supports tool servers over HTTP |
| `SSH_COMMAND`, `SSH_INSTALL` | The launch command and the install script in the SSH container |
| `ASKING_COMMAND` | The launch command in a mode that asks before it runs a tool |
| `USAGE_LIMIT_ANSWER` | Path of a JSON document with the refusal to serve (`status`, `header`, `body`), the expected `model_only`, and `requests`, how many the runtime sends before it gives up (default 1) |
| `EFFORT` | A reasoning level that the session offers |
| `CONFIG_OPTION` | Path of a JSON document with `option`, `value`, `files` to write into the workspace, and the `marker` the instructions produce |

The scripted cases skip without `CREDENTIAL_ENV` and one of `MODEL_BASE_URL_ENV` and `MODEL_DOCUMENT_PATH`. Without the credential names a real key could reach the endpoint. Set them only for a runtime that can continue a session it created, because the cases resume a session. `ASKING_COMMAND`, `USAGE_LIMIT_ANSWER`, `EFFORT`, and `CONFIG_OPTION` each turn on one case, which skips without it. The SSH cases skip without `SSH_COMMAND`, and those with a tool server also without `HTTP_TOOLS`.

## Nightly runs

The nightly workflow runs each integration suite as a shard, a job with an incident of its own. An agent runtime can have both of these kinds:

- A **scripted shard** runs the scripted-model suite on every scheduled run.
- A **live shard** runs the other gated tests on two nights a week. The previous live result then stays in the history that the incident policy reads, also when one live run is missing. A runtime without scripted cases has only a live shard.

Tracker and forge suites run on every scheduled run, and a manual run starts every shard. A live shard whose credential variable is empty fails as a setup failure, because a shard that skipped every test would count as a pass.

Tests in `internal/agent/clientprotocol` read the workflow file and fail, naming what is missing:

- Each usage declaration that declares spend, the default one included, needs a row that names it in `SPEND_DECLARATION`.
- Each verification addition that drops agent context needs a row that proves it. The row selects the verification context case, names a credential variable and a model address, and uses a command that the addition claims.

A shard's job fails on its first failing sample. The incident follows a slower policy, so one bad night opens nothing: two failing samples in a row open or reopen it, and two passing samples in a row close it. When the history or the list of incidents cannot be read, NITE, the tool that decides, opens, reopens, and closes nothing and prints an error annotation. Reports are described in the [NITE README](../../tools/nite/README.md).

## Access and schema of an HTTP route

A route MUST state who may call it. A route registered without an access requirement panics at registration, and `TestAPIContract` in `internal/server` fails. The test adds the refusals that the access check can give, such as `401` and `403`, to the published description of each route. How a changed JSON response type is published is in [CONTRIBUTING.md](../../CONTRIBUTING.md#dashboard), and the rules of access are in [Authentication](../server/authentication.md).
