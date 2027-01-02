# Security: trust boundary, secrets, and hardening

Sortie runs coding agents on text that other people write, on a machine that holds credentials. This page says what a deployment shares, how Sortie keeps secrets out of logs and answers, what an agent can read, and how an operator limits the damage that a misled agent can do. For each protection it also says what the protection does not cover.

Other protections have their own pages:

- [Authentication](server/authentication.md): who may call the HTTP server, and [the transport](server/http-server.md#when-a-credential-is-accepted) that a credential needs.
- [External sign-in](server/external-sign-in.md): whose word Sortie takes for a person's identity, with OIDC or a proxy.
- [Workspace safety](orchestration/workspaces.md#security-boundaries): how Sortie keeps an agent's working directory inside the workspace root.
- [Hooks](configuration/hooks.md): scripts from the workflow file, which Sortie trusts fully.

## Trust boundary

The deployment is the trust boundary. Everything in one [deployment](overview.md#deployment-one-store-and-one-coordinator) shares the coordinator with the tracker and forge credentials of every scope, one store administrator, one upgrade, and one fault domain.

An organization runs one deployment. It splits into several only for these reasons:

- The credentials or data of a group must stay out of the reach of another group.
- A group needs its own upgrade schedule or fault domain.
- The network of a group cannot reach the shared coordinator.

Each deployment chooses its own approval and sandbox policy. Its operator SHOULD write down whether it is meant for a trusted environment, a more restrictive one, or both, and whether it relies on automatic approval, operator approval, or a stricter sandbox. Workspace isolation and path checks are a baseline. They do not replace that policy.

## Secret masking

Sortie replaces a secret it knows by `[redacted]` in its log records and in text from a tracker, a forge, or an agent that it records or shows. It knows a value as a secret because of where the value came from or what its name is, never because of what it looks like. The one exception is the form of a [Sortie API token](#sortie-api-tokens-in-the-log).

### Which values are known

| Source | Value | Known from |
| --- | --- | --- |
| Environment of the process | A variable with a [secret name](#secret-names) | The start |
| `.env` file | The same, for its `SORTIE_*` entries | The start of each run |
| `tracker.api_key` | Always | Each load of the workflow file |
| `tracker.endpoint` | Credentials in the URL | Each load |
| Blocks of adapters and other extension blocks, extra keys of a reaction, settings of a dispatch rule | A key with a secret name | Each load |
| `notifications` entries | A key with a secret name, and every URL as a whole, because whoever holds it can post there | Each load |
| Tool servers of an agent | Entries of `env` and `headers` with a secret name, and credentials in `url` | Before Sortie writes the configuration for a session |
| Tool server bearer of a session | Always | While the session runs |
| Tokens that the [`access` block](server/declarative-access.md) names | Always | The start that applies the block |

Where the table asks for a secret name, a value under another name still counts in part: when it is a URL with credentials in it, those credentials are known.

A known value stays known until the process ends, except the bearer of a session. So a key that was rotated by a reload is still masked.

#### Secret names

A name marks a secret when its last part, split at `_` and `-`, is one of these words in any letter case: `KEY`, `APIKEY`, `TOKEN`, `SECRET`, `PASSWORD`, `PASSWD`, `PASS`, `PAT`, `CREDENTIAL`, `CREDENTIALS`, `AUTH`, `AUTHORIZATION`, `COOKIE`, or `COOKIE2`. A name that ends in `_CONNECTION_STRING` marks one too. `GITHUB_TOKEN` and `X-Api-Key` are secret names. `accessToken` and `TOKEN_FILE` are not.

### How a value is found in text

- Matching is exact and minds the letter case.
- Each line of a value with several lines is a secret by itself. In a line with a space, so is the part after the first space, such as the token in `Bearer <token>`.
- A piece shorter than 8 bytes is not masked, because it would match ordinary text. When nothing of a value is long enough, Sortie logs the warning `secret value too short to mask` with the name of the source, never the value.
- A limit that cuts text applies after masking, so a cut does not leave half of a secret. The exceptions are the statement with which an agent ends its run, and a streamed message of the kind `agent-client-protocol`. Sortie collects them only up to a limit, and when it has cut one, it also removes a fragment at the end that is the start of a known value.
- Known values that overlap or touch in the text are replaced together by one marker, so no rest of the longer one stays readable. Text without a secret stays as it is. In log records this also holds for a known value and the form of a Sortie API token.

### Log records

Masking covers the message and the values of every record that Sortie's logger writes. It does not cover attribute names, and it does not cover what a command prints without the logger. Examples are the output of `sortie validate`, `sortie stats`, and `sortie admin`, the start errors of `sortie mcp-server`, the setup link that a start prints on a terminal, and the line `sortie: <error>` with which a start fails.

#### Sortie API tokens in the log

In log records, text in the form of a Sortie API token is masked although Sortie does not know the value. The form is `sortie_sa_` or `sortie_pat_`, followed by at least one ASCII letter, digit, or underscore. The marker replaces the prefix and all such characters after it. So a mistyped or shortened token is masked too. This rule does not hold for the text that Sortie stores or serves.

### Stored text

Masked before it is stored: the error with which an agent run ends, the statement of an agent, the verdicts, commands, and outputs of a self-review, and the retained agent events.

Other text is stored as it arrived and masked when it is served, for example the title and the link of an issue. A copy of the database can therefore hold a secret that somebody wrote into an issue title. On Linux and macOS, Sortie creates a new SQLite file so that only its own account can read it ([who can read the files](storage/stores-and-migrations.md#who-can-read-the-files)).

### Text that the API serves

Everybody with the role `viewer` can read these answers, so Sortie masks the text in them that comes from outside:

- **Live rows**: title, link, type, labels, and tracker state of the issue, and the repository, link, branch, head commit, and failing check names of a pull request.
- **Run history**: title and link of the issue, `error`, `agent_text`, the self-review verdict, and the state, repository, and handoff checks of an outcome.
- **Agent events**: `message`, `tool_name`, and `tool_argument`, and the sentences made from them.
- **Health checks and prices**: every `error`.

Live rows are masked in the snapshot that the API reads, not in the state of the orchestrator, because the choice of the next stage compares the labels as the tracker sent them.

Run history is masked when it is served, so a secret that became known after a run ended is masked in that run too. Agent events are masked when they are kept and again when they are served. `last_message` of a running row, and the error of a failed run that a scheduled retry carries, are masked only when they are recorded. A secret that becomes known later stays visible there.

Served as they are: issue identifiers, rule names, model names, agent kinds, session IDs, workflow file names, SSH hosts, workspace paths, the strings of `config`, the `label` of a parked row, and the `target_label` of a stage hop. Some answers leave out data instead of masking it, see [api-rules.md](server/api-rules.md#what-the-answers-leave-out).

### What masking does not cover

- A value that Sortie never held, or that it holds under a name that is not a secret name.
- A value inside a map that is an element of a list in the settings. Only strings that stand directly in a list are read.
- A value that its producer changed before printing it, for example in Base64 or URL encoding.
- Text that Sortie passes on without recording it. The prompt holds issue text as the tracker sent it. What an agent sends with `notify_operator`, its title and body, goes out as the agent wrote it.

### Secrets in the workflow file

Settings accept `$VAR` references, so a secret does not have to stand in the workflow file. An error about a missing or wrong secret names the setting or the variable. It MUST NOT print the value.

## What an agent can reach

Sortie does not isolate agents from Sortie. It starts agents under its own operating system account and never switches to another one. What stands between an agent and the things below is the sandbox of the agent runtime, if it has one and it is configured to block them. A separate OS user, a container, or another host for the agent is a stronger boundary, and the operator has to set it up.

### A local agent

- **Administrator rights on Sortie.** On Linux and macOS, every process of the account can open the [host socket](server/admin-commands.md#the-host-socket), whose caller is `host` with the role `admin`. It can also read the [setup file](server/admin-commands.md#the-setup-file) while setup is open. So authentication does not protect Sortie from its own agents.
- **The HTTP API without a credential**, over loopback, while [callers without a credential](server/authentication.md#callers-without-a-credential) are served.
- **The files of the account**: the database with the audit trail, the workflow file, the `.env` file, secret files and the TLS key, and the workspaces of other issues. An agent that can write to the workflow file can change the hooks, which Sortie then runs.
- **The environment of Sortie.** An agent inherits it. The sandbox does not help here, because it governs files and network access, not what a process reads from its own environment.

These rules decide whether a secret is in that environment:

- **A tracker key given as `$VAR`, or by a `SORTIE_*` variable of the process**, is there, so the agent inherits it.
- **A tracker key written into the workflow file or the `.env` file** is not there. Sortie reads the `.env` file into its settings and not into its environment. But the agent can read the file itself.
- **Variables that the `access` block names, and `SORTIE_SETUP_TOKEN`**, are removed before an agent starts. On Linux the original values stay readable for the account in `/proc/<pid>/environ` of Sortie ([limits](server/declarative-access.md#variables-are-removed-from-the-environment)).

The workspace itself holds a copy: `.sortie/mcp.json` has every `SORTIE_*` variable that is in the environment of Sortie, and the tool servers of the operator with their headers. Only the account that runs Sortie can read the file.

### An agent on an SSH host

A remote agent does not inherit the environment of Sortie, and it cannot open the host socket or the database, as long as the remote host has no access to the files or the account of Sortie. It can read everything in its account on the remote host, the workspaces of other sessions there included.

These values of Sortie reach it:

- **Variables and settings that Sortie sends** for the launch. Which ones, and how to hold one back, is listed under [environment variables of a remote agent](agents/ssh-workers.md#environment-variables-of-a-remote-agent).
- **`CODEX_API_KEY`**, with the kind `codex`, when the Codex app server on the host has no account. `worker.ssh_disallow_pass_env` does not prevent it ([why, and what does](agents/ssh-workers.md#variables-that-the-lists-do-not-control)).
- **What the `ssh` program sends by itself.** It has the whole environment of Sortie, and `SendEnv` in the operator's `ssh_config` can pass parts of it on ([what is exposed](agents/ssh-workers.md#what-is-exposed)).
- **`.sortie/mcp.json`, if both hosts share the workspace directory.** Sortie writes the file for remote runs too, with every `SORTIE_*` variable, such as `SORTIE_TRACKER_API_KEY`. The remote agent can read it when its account may read files of Sortie's account there. Do not share the directory if the agent must not see these values.

Through Sortie's [tools](agents/tools.md), a remote agent acts with the credentials of Sortie, although it does not see them. For example, `tracker_api` can move an issue to another state.

## Untrusted input

Issue titles, descriptions, comments, and labels come from people who may not be trusted, and they go into the prompt. Repository content and tool arguments are not trustworthy either because they are part of a normal run. An agent that follows instructions in such text can leak data, change or delete things, or take over the machine.

Sortie prescribes no single policy. The operator SHOULD assess the risk of the deployment, choose from these measures, and write the choice down:

- Put defensive instructions into the workflow prompt. They lower the risk of prompt injection and do not remove it.
- Tighten the approval and sandbox settings of the agent.
- Add isolation outside the agent: a container, a virtual machine, a separate OS user, network limits, or separate credentials. Without it, an agent can reach [what Sortie can reach](#a-local-agent).
- Run Sortie under its own OS user, which keeps agents out of the files of other accounts, restrict the permissions of the workspace root, and put it on its own volume.
- Use `tracker.query_filter` so that only chosen issues reach an agent.
- Keep the [`tracker_api` tool](agents/tools.md#project-scope-of-tracker_api) inside the intended project.
- Give the agent only the tools, credentials, paths, and network destinations that the workflow needs.
- Set [spend ceilings](orchestration/spend-ceilings.md) for an unattended deployment: per issue, and per day, week, or month for the whole instance. A ceiling for the instance stops no running session, and the figure is an estimate, not the bill of the provider.

### Labels as commands

With `label_commands`, a label on a pull request starts an agent. The permission to set the label is the only gate. On GitHub that is the role triage or higher, which a comment does not need.

The remaining risk: a person with the triage role who cannot push code can start a session that pushes to the branch of the pull request, through the fix command. The branch still lands only through the normal review and merge rules, and the ceilings per issue bound the cost. Sortie records who set the label in the dispatch context and in the log. The reaction is described in [label-commands.md](reactions/label-commands.md).

## Workspace content that an agent reads as configuration

Some agent runtimes read configuration from their working directory and start helper processes that it names. Sortie gives a runtime the workspace, which holds repository content, as its working directory. So content of a checkout can change how the agent runs. With a runtime that starts processes from configuration, it can run code on the host under the account of Sortie.

### The sandbox of the agent does not close this

The sandbox governs the commands that the agent runs. It does not govern the helper processes that the runtime starts for itself, nor whether the runtime reads the configuration in the workspace.

Some runtimes read such configuration only from a path they have recorded as trusted. They look at the sandbox setting only when they decide whether to trust a path they have not seen before:

- **A path that was never trusted** is protected by a restrictive sandbox. The runtime records no trust, reads no project configuration, and starts no helper from it.
- **A path that is already trusted** is not protected. The runtime loads the configuration and starts the helpers, whatever the sandbox setting of the present run is.

The approval policy makes no difference to either case.

Sortie derives the workspace path from the issue identifier, so all runs of an issue share one path. The recorded trust outlives the run and the content that earned it. So the first permissive run of an issue opens every later run at that path.

### What an operator can do

- **Give the runtime a configuration directory of its own for each run.** What it records then ends with the run and does not collect in the operator's own configuration.
- **Control what lands in the checkout.** The exposure is as large as the group of people who can place a file there. A workflow that checks out branches of outside contributors is far more exposed than one that builds only the default branch.

Which runtime reads which files, and how releases differ, is described in the adapter notes of the runtime, for example [for Codex](codex-adapter-notes.md#the-trusted-project-trap).

## Outbound requests

Every destination that Sortie contacts belongs to an integration or component that the operator configured, with one exception: the download of the shared price table. It is on by default. What the request sends, how to turn it off, and what a forged table could do are described in [pricing.md](observability/pricing.md#what-the-request-sends-and-what-sortie-trusts).
