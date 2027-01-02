package main

import (
	"fmt"
	"io"
)

func printHelp(w io.Writer) {
	fmt.Fprint(w, //nolint:errcheck // help output write failure is unrecoverable
		`Turn issue tracker tickets into autonomous coding agent sessions.

Usage:
  sortie [flags] [workflow-path]
  sortie <command> [flags]

Commands:
  validate                  Validate a workflow file without running it
  stats                     Summarize past runs: outcomes, duration, and cost
  admin                     Manage sign-in, users, service accounts, and API tokens
  mcp-server                Start the MCP stdio server for agent-to-orchestrator communication

Flags:
  -h, --help                Print this help message and quit
  -V, --version             Print program's version information and quit
  -dumpversion              Print the version of the program and don't do anything else

Run options:
  --dry-run                 Run one poll cycle without spawning agents, then exit
  --once                    Poll once, finish the issues found, then exit
  --once-result PATH        With --once, write each issue's latest outcome to PATH as JSON
  --env-file PATH           Path to .env file for config overrides
  --log-level LEVEL         Log verbosity: debug, info, warn, error (default: info)
  --log-format FORMAT       Log output format: text, json (default: text)
  --host ADDRESS            HTTP server bind address (default: 127.0.0.1)
  --port PORT               HTTP server port, 0 to disable (default: 7678)

Examples:
  sortie WORKFLOW.md                     Run orchestrator with a workflow
  sortie --dry-run WORKFLOW.md           Validate config and poll once without writing state
  sortie --once WORKFLOW.md              Finish the issues ready now, then exit
  sortie validate --format json w.md     Check workflow syntax, output as JSON
  sortie stats --since 24h               Summarize the last 24 hours of runs

Exit status:
  0   Shut down normally; with --once, each issue's last run succeeded or
      nothing was ready
  1   Startup failed; with --once, also when the single poll failed
  2   With --once, an issue's last run did not succeed, a spend ceiling held
      an issue, or a signal stopped the work

Learn more:
  https://docs.sortie-ai.com
`)
}

func printValidateHelp(w io.Writer) {
	fmt.Fprint(w, //nolint:errcheck // help output write failure is unrecoverable
		`Validate a workflow file without running the orchestrator.

Checks syntax, required fields, adapter configuration, and dispatch
rule routing. Exits with a non-zero code if validation fails.

Usage:
  sortie validate [flags] [workflow-path]

Flags:
  --format FORMAT        Output format: text, json (default: text)
  --render EVENT[:CASE]  Print what each notification template sends for the
                         event, under full and bare sample values. A case
                         narrows an event whose facts take variant shapes.
                         Prints nothing when validation reports an error.

Global flags:
  -h, --help        Print this help message and quit

Examples:
  sortie validate WORKFLOW.md
  sortie validate --format json WORKFLOW.md
  sortie validate --render session.failed WORKFLOW.md
`)
}

func printStatsHelp(w io.Writer) {
	fmt.Fprint(w, //nolint:errcheck // help output write failure is unrecoverable
		`Summarize how past runs went and what they cost.

Each time an agent session finishes, sortie records the outcome. This
command reads that history back and reports how many runs there were and
on how many issues, how many succeeded, how long they took, and what they
cost. The same figures are broken down by outcome, by coding agent, by
dispatch rule, by prompt template, by the model each run was configured with,
by where each run's usage figures came from, by stage chain, by retry
trigger, and by what started each run. A token or cost figure that counts
only part of its runs is marked as a lower bound. Each stage chain also gets
a funnel: for every stage, the passes that reached it and how each one left
it.

The database is opened read-only, so this is safe to run while the
orchestrator is working.

Usage:
  sortie stats [flags] [workflow-path]

Flags:
  --format FORMAT   Output format: text, json (default: text)
  --since VALUE     Count only runs that finished at or after this point
                    (default: no limit)
  --until VALUE     Count only runs that finished before this point
                    (default: no limit)

--since and --until each accept one of:
  an exact timestamp        2026-07-01T00:00:00Z
  a calendar date           2026-07-01
  an age counted from now   24h, 90m, or 45s (any Go duration)

Global flags:
  -h, --help        Print this help message and quit

Examples:
  sortie stats                           Summarize every recorded run
  sortie stats --since 24h               Summarize the last 24 hours
  sortie stats --since 2026-07-01 --format json WORKFLOW.md
`)
}

func printMCPServerHelp(w io.Writer) {
	fmt.Fprint(w, //nolint:errcheck // help output write failure is unrecoverable
		`Start the MCP stdio server for agent-to-orchestrator communication.

The server communicates over stdin/stdout using JSON-RPC per the Model
Context Protocol specification. It is intended to be spawned by the
agent runtime, not run manually.

Usage:
  sortie mcp-server [flags]

Flags:
  --workflow PATH   Absolute path to workflow file (required)
  --http            Serve MCP over streamable HTTP on a loopback port
                    instead of stdio; requires SORTIE_TOOL_SERVER_BEARER
                    and exits when standard input closes

Global flags:
  -h, --help        Print this help message and quit
`)
}

func printAdminHelp(w io.Writer) {
	fmt.Fprint(w, //nolint:errcheck // help output write failure is unrecoverable
		`Set up sign-in, manage users, service accounts, and API tokens, and let an
administrator back in.

While Sortie runs, a command reaches it through a socket that only the
account that runs Sortie, and root, can use. While Sortie is stopped, the
command works on its database. Windows has no such socket, so stop Sortie
there first. On a new database every start with an HTTP port makes its own
setup link, so setup-link works there only with SORTIE_SETUP_TOKEN set or, on
Linux and macOS, while Sortie runs. Otherwise, use the token in the setup file
that the start writes.

Usage:
  sortie admin <command> [flags] [workflow-path]

Commands:
  setup-link                        Print the link that creates the first
                                    administrator
  auth on                           Turn authentication on
  auth off                          Turn authentication off; needs Sortie
                                    running, and stopped on Windows
  user list                         List users with their role and state
  user create --role ROLE NAME      Add a user
  user set-role --role ROLE NAME    Change the role of a user
  user disable NAME                 Disable a user and end their personal
                                    API tokens
  user invite NAME                  Print a link with which a user sets a
                                    password
  user reset NAME                   Print a link with which a user sets a
                                    new password
  service-account list              List service accounts with their role,
                                    state, and last use
  service-account create --role ROLE NAME
                                    Add a service account
  service-account set-role --role ROLE NAME
                                    Change the role of a service account
  service-account disable NAME      Disable a service account and end its
                                    API tokens
  token list NAME                   List the API tokens of a service account
  token create --name TOKEN-NAME [--role ROLE] [--expires-at TIME] NAME
                                    Issue an API token for a service account
                                    and print it once
  token revoke NAME TOKEN-ID        Revoke an API token
  token generate                    Print a new token to declare under access;
                                    stores nothing and reads no workflow file
  personal-token list NAME          List the personal API tokens of a user
  personal-token create --name TOKEN-NAME [--role ROLE] [--expires-at TIME] NAME
                                    Issue a personal API token for a user
                                    and print it once
  personal-token revoke NAME TOKEN-ID
                                    Revoke a personal API token of a user

Flags:
  --role ROLE       viewer, operator, or admin; optional with token create
                    and personal-token create, where it limits what the
                    token may do
  --name TOKEN-NAME
                    With token create and personal-token create, the name
                    of the token
  --expires-at TIME
                    With token create and personal-token create, when the
                    token stops working, written like 2027-06-30T00:00:00Z
  --base-url URL    With setup-link, the address people use to reach Sortie
  --env-file PATH   Path to .env file for config overrides; must exist

Flags come before NAME, TOKEN-ID, and the workflow path, which is
./WORKFLOW.md by default. TOKEN-ID is the ID that token list or
personal-token list shows, never the token.

Global flags:
  -h, --help        Print this help message and quit

Exit status:
  0   Done, or there was nothing to change
  1   Refused or failed

Examples:
  sortie admin setup-link
  sortie admin user create --role operator ana WORKFLOW.md
  sortie admin user invite ana WORKFLOW.md
  sortie admin service-account create --role viewer prometheus
  sortie admin token create --name scrape prometheus
`)
}

// interceptShortFlags scans args for short help (-h, -help) and short
// version (-V) flags before the flag package sees them. Subcommand
// tokens and the POSIX "--" terminator stop the scan immediately.
func interceptShortFlags(args []string) string {
	for _, arg := range args {
		if arg == "validate" || arg == "stats" || arg == "admin" || arg == "mcp-server" {
			return ""
		}
		if arg == "--" {
			return ""
		}
		if arg == "-h" || arg == "-help" {
			return "help"
		}
		if arg == "-V" {
			return "version"
		}
	}
	return ""
}

// containsHelpFlag reports whether args contains a help flag (-h, -help,
// or --help) before a POSIX "--" terminator.
func containsHelpFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == "-h" || arg == "-help" || arg == "--help" {
			return true
		}
	}
	return false
}
