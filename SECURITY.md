# Security Policy

## Supported Versions

Sortie follows [Semantic Versioning](https://semver.org/). Security fixes are applied to the **current minor release** of the latest major version. The immediately preceding minor enters a **3-month security-maintenance window** during which it continues to receive critical and high severity security patches only.

<!--
  Per-minor-release maintenance (policy is in the prose below):
  1. New minor's ship date = its dated "## [X.Y.0] - DATE" heading in CHANGELOG.md.
  2. Shift the three rows: current -> "Yes (X.Y.0 recommended)";
     preceding -> "Security patches until <ship date + 3 months>"; older -> "No".
  3. Also bump the "(e.g., X.Y.0)" / "(e.g., X.(Y-1).x)" examples in the paragraph below.
-->

| Version | Supported |
|---------|-----------|
| 1.33.x | Yes (1.33.0 recommended) |
| 1.32.x | Security patches until 17 Mar 2027 |
| < 1.32 | No |

When a new minor version ships (e.g., 1.33.0), the immediately preceding minor (e.g., 1.32.x) enters a 3-month security-maintenance window. During that window, only critical and high severity patches are backported; all other fixes ship only on the current minor. After the window ends, only the current minor release of the latest major version is supported; all older versions are unsupported.

## Reporting a Vulnerability

**Do not open a public GitHub issue for security vulnerabilities.**

Report vulnerabilities privately through:

- [GitHub Security Advisories](https://github.com/sortie-ai/sortie/security/advisories/new): "Report a vulnerability" button (preferred)
- If you are unable to use GitHub Security Advisories, email **security@sortie-ai.com** with the subject line `[VULNERABILITY] <short description>`.

### What to Include

A good report helps us triage quickly. Please include:

- **Affected component:** e.g., workspace manager, config loader, agent adapter, persistence layer.
- **Sortie version:** output of `sortie version` or the Git commit SHA.
- **Environment:** OS, architecture, Go version (if building from source).
- **Steps to reproduce:** minimal WORKFLOW.md, commands, and configuration that trigger the issue.
- **Impact assessment:** what an attacker can achieve (path traversal, secret leak, arbitrary execution, etc.).
- **Proof of concept:** code, logs, or a patch demonstrating the issue. If you have a fix, include it.

You do not need to encrypt your report. If you require encrypted communication, note this in your initial report and we will establish a secure channel.

## Response Process

| Stage | Timeline |
|-------|----------|
| Acknowledgment | Within **3 business days** of receipt |
| Initial triage and severity assessment | Within **7 business days** |
| Fix development and review | Depends on severity and complexity |
| Coordinated release | Negotiated with reporter |

We will keep you informed at each stage. If you have not received an acknowledgment within the stated window, follow up on the same channel.

### Severity Classification

We use the severity model below to prioritize response:

| Severity | Description | Target Fix |
|----------|-------------|------------|
| Critical | Remote code execution, workspace escape, secret exfiltration | Patch release within days |
| High | Privilege escalation, path traversal, sandbox bypass | Patch release within 1&ndash;2 weeks |
| Medium | Information disclosure, denial of service, configuration injection | Next scheduled release |
| Low | Hardening improvements, defense-in-depth gaps | Tracked and prioritized |

## Disclosure Policy

We follow **coordinated disclosure**:

1. The reporter and maintainers agree on a disclosure date, defaulting to **90 days** from the initial report or sooner once a fix is available.
2. We publish a [GitHub Security Advisory](https://github.com/sortie-ai/sortie/security/advisories) with full details, affected versions, and remediation steps.
3. A new release containing the fix is published simultaneously with the advisory.
4. The reporter is credited in the advisory unless they request anonymity.

We may shorten the disclosure window if:
- The vulnerability is already being actively exploited.
- The vulnerability has been independently disclosed elsewhere.

We may request an extension beyond 90 days for issues requiring coordinated fixes across multiple projects. Extensions require reporter agreement.

## Scope

### In Scope

- Workspace path traversal or escape from the configured workspace root.
- Bypass of workspace key sanitization (`[A-Za-z0-9._-]` enforcement).
- Symlink-based attacks against path containment validation.
- Secret leakage through logs, error messages, API responses, or metrics.
- Unauthorized command execution outside the designated workspace.
- Prompt injection vectors in the orchestrator that bypass workflow-defined boundaries.
- SQLite persistence layer vulnerabilities (injection, corruption, unauthorized access).
- Configuration injection via environment variable handling or YAML parsing.
- Denial of service against the orchestrator (crash, resource exhaustion, deadlock).
- Cross-site request forgery against the HTTP API.
- Vulnerabilities in direct dependencies of code that ships in the binary: Go modules (see [go.mod](go.mod)) and any third-party code bundled into the embedded dashboard.
- Known vulnerabilities that a scanner finds in a released binary or container image, including those in the Go standard library it was built with. The scanner output is enough, and you do not need to show that the vulnerability is exploitable.

### Out of Scope

The following are **not** security vulnerabilities in Sortie. Please report them as regular GitHub issues instead:

- Bugs in third-party coding agents (Claude Code, etc.) launched by Sortie.
- Vulnerabilities in the underlying OS, container runtime, or hosting environment.
- Issues that require the attacker to already have write access to `WORKFLOW.md` (workflow configuration is a trusted input - see [architecture Section 15.4](docs/architecture/20-security-and-operational-safety.md#154-hook-script-safety)).
- Misconfiguration of deployment-specific hardening (sandbox settings, network policies, credential scoping).
- Any other automated scanner output without analysis demonstrating actual exploitability.
- Issues in pre-release branches or unreleased code not present in any tagged version.

If you are unsure whether an issue is in scope, report it. We would rather
triage a borderline report than miss a real vulnerability.

## Security Architecture

Sortie's security model is documented in the [architecture specification](docs/architecture/20-security-and-operational-safety.md) (Section 15). Key invariants:

- **Path containment**: all workspace paths are validated to remain under the configured workspace root using symlink resolution and relative-path checks.
- **Input sanitization**: workspace directory names are restricted to `[A-Za-z0-9._-]`; all other characters are replaced. Filesystem special names (`.`, `..`) are explicitly rejected.
- **Cross-origin requests**: the HTTP server refuses a state-changing request that a page served from another origin sends. A state-changing request that relies on a session cookie must also carry a `Sec-Fetch-Site` or an `Origin` header, except sign-in and the use of a setup, invite, or reset link. Against DNS rebinding, a request for the API or the metrics that is served without a credential must carry a `Host` that is an IP address, `localhost`, or a configured host name. A request without a `Host` is served, because every browser sends one. A store created before authentication shipped serves any `Host` this way only while authentication is off and `server.allowed_hosts` is not set.
- **Credentials in transit**: the HTTP server refuses a password, an API token, a session cookie, or the token of a setup, invite, or reset link that arrives over plain HTTP, unless the request's `Host` is `localhost` or a loopback address. A request counts as HTTPS when Sortie serves TLS itself or a proxy listed in `server.trusted_proxies` reports `https`, and a listed proxy that reports another scheme gets the credential refused. An operator can turn the refusal off with `server.allow_insecure_transport: true`. Where `server.metrics_anonymous: true` serves a scrape of `/metrics`, its credential is not read, so it is not refused. Such a scrape needs no token, and a token sent over plain HTTP can be read on the network.
- **Credential storage**: passwords are stored as argon2id hashes, and session identifiers, API tokens, setup tokens, and the tokens of invite and reset links as SHA-256 hashes. Until setup is complete, the plaintext of a setup token can also lie in a file with mode `0600` in the `.sortie/` directory beside the database; on Windows, the access list of that directory takes the place of the mode. The session cookie is `HttpOnly` and `SameSite=Strict`.
- **Host access**: `sortie admin` acts with the rights of whoever controls the host and needs no password. While Sortie runs on Linux or macOS, the command reaches it through a Unix socket that admits only the account that runs Sortie and root. While Sortie is stopped, the command changes the database directly. Hooks and agents on that host run as Sortie's own account, so neither the socket nor the setup file is a boundary against them.
- **Agent execution boundary**: the coding agent subprocess `cwd` is validated to equal the workspace path before every launch.
- **Secret handling**: tracker credentials, agent credentials, and other secret values support `$VAR` indirection and are never logged or expanded beyond a single level.
- **Minimal dependency surface**: the binary is statically linked with zero runtime dependencies. No CGo. The Go code uses a small set of direct dependencies, with Prometheus metrics support remaining optional. Tooling used only to develop or build Sortie never ships in the binary.

## Security Announcements

Security advisories are published through [GitHub Security Advisories](https://github.com/sortie-ai/sortie/security/advisories) and noted in the [CHANGELOG](CHANGELOG.md).

Watch this repository's **Security** tab or subscribe to release notifications to receive security updates.

## Acknowledgments

We value the work of security researchers. Contributors who report valid vulnerabilities will be:

- Credited by name (or handle) in the security advisory, unless anonymity is requested.
- Listed in a [Security Acknowledgments](SECURITY_ACKNOWLEDGMENTS.md) file in the repository after disclosure.

We do not currently operate a paid bug bounty program. If this changes, it will be announced here.
