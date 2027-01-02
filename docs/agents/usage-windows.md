# Usage windows: provider quotas

A usage window is a quota, or usage limit, that a provider measures over a span such as five hours or a week. The provider refuses requests when it is used up, until it resets. A window is not spend: it enters no token or money figure, and no ceiling reads one. Tokens and reported amounts are in [Token usage](usage-accounting.md). What Sortie does after a refusal is in [Usage-limit hold](../orchestration/usage-limit-hold.md).

An adapter passes the runtime's readings to the usage component in the runtime's own terms. It MUST NOT normalize, name, or merge a window itself. The normalized windows travel on a `notification` with an empty message.

- The orchestrator keeps the newest report of each window per agent kind, in memory. A report does not remove a window it leaves out, and an older report does not replace a newer one.
- A source may report the share that is left instead of the share used, and its declaration says so.
- A window may carry an amount: the use and the limit in the vendor's unit. It is never converted. When the source reports no share, the used share is the ratio of the two.

## Windows that Sortie asks for

A source of windows is live or pulled. A live source reads the runtime's output as it arrives. For a pull, the adapter asks the runtime, or the endpoint the runtime itself calls.

A pull runs when a turn that reached the runtime ends, successfully or not, before the event that ends the turn. It MUST NOT run in these cases:

- a cancelled turn, including one the adapter ends because the runtime asked for a person;
- a turn that timed out;
- a turn the adapter ends because the runtime's output cannot be read or breaks the protocol;
- a credential-check session.

A pull takes at most twice `agent.read_timeout_ms`, and never more than 30 seconds. A failed pull reports no window and changes none that is held; for an `agent-client-protocol` runtime the log has `usage pull failed` at debug level. Once the runtime cannot answer a pull in a session, that session pulls no more.

A pull asks about the account and MUST NOT enable the runtime's telemetry. It reads a credential only where the runtime reads it: in the environment Sortie launches the runtime with, or in the runtime's own files on its host. It sends the credential only to the endpoint the runtime sends it to. Sortie MUST NOT store, log, refresh, or rewrite that credential.

For a remote session, a request to the runtime uses the session's own connection, a command runs through the session's SSH launch, and a credential file is read on the remote host under the remote home. A lost connection is a failed pull and is not taken for a missing file. A request to an endpoint then leaves from Sortie's host.
