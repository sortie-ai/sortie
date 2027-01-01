package workspace

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"

	"github.com/sortie-ai/sortie/internal/agent/procutil"
)

// logHookLeftovers logs the INFO record naming a hook that exited on
// its own and left a process of its tree behind, when the reap's
// termination reached one.
func logHookLeftovers(ctx context.Context, logger *slog.Logger, hook, workspacePath string, terminatedLeftovers bool) {
	if !terminatedLeftovers {
		return
	}
	logger.InfoContext(ctx, procutil.LeftoversTerminatedMessage, //nolint:sloglint // procutil.LeftoversTerminatedMessage is a fixed string constant
		slog.String("hook", hook), slog.String("workspace", workspacePath))
}

// HookRule is the dispatch rule a hook runs for. The zero value names none.
type HookRule struct {
	Name  string // SORTIE_RULE_NAME; empty leaves the variable unset
	Stage string // SORTIE_STAGE; empty leaves the variable unset
}

// HookEnv returns the standard SORTIE_* environment variables for
// hook execution. The attempt value is formatted as a decimal string;
// a zero or negative attempt is rendered as "0". SORTIE_SSH_HOST,
// SORTIE_RULE_NAME, and SORTIE_STAGE are included only when sshHost,
// rule.Name, and rule.Stage respectively are non-empty.
func HookEnv(issueID, identifier, workspacePath string, attempt int, rule HookRule, sshHost ...string) map[string]string {
	if attempt < 0 {
		attempt = 0
	}
	env := map[string]string{
		"SORTIE_ISSUE_ID":         issueID,
		"SORTIE_ISSUE_IDENTIFIER": identifier,
		"SORTIE_WORKSPACE":        workspacePath,
		"SORTIE_ATTEMPT":          strconv.Itoa(attempt),
	}
	if len(sshHost) > 0 && sshHost[0] != "" {
		env["SORTIE_SSH_HOST"] = sshHost[0]
	}
	if rule.Name != "" {
		env[ruleNameEnvKey] = rule.Name
	}
	if rule.Stage != "" {
		env[stageEnvKey] = rule.Stage
	}
	return env
}

// PrepareParams holds the inputs for workspace preparation before an
// agent run. Construct from orchestrator state at dispatch time.
type PrepareParams struct {
	// Root is the workspace root directory (from config).
	Root string

	// Identifier is the issue identifier used to derive the workspace key.
	Identifier string

	// IssueID is the tracker-assigned issue ID (for hook env vars).
	IssueID string

	// Attempt is the retry attempt number (0 or positive).
	Attempt int

	// Rule is the dispatch rule the attempt runs for (for hook env vars).
	Rule HookRule

	// AfterCreate is the after_create hook script. Empty means no hook.
	AfterCreate string

	// BeforeRun is the before_run hook script. Empty means no hook.
	BeforeRun string

	// HookTimeoutMS is the timeout for each hook invocation.
	HookTimeoutMS int

	// Logger is the structured logger for hook lifecycle events.
	// If nil, [slog.Default] is used.
	Logger *slog.Logger

	// SSHHost is the SSH destination host for the worker. When non-empty,
	// hooks receive SORTIE_SSH_HOST in their environment.
	SSHHost string

	// PreRunFunc is an optional callback invoked after directory creation
	// (and the after_create hook, if applicable) but before the before_run
	// hook. Receives the absolute workspace path. Nil means no-op.
	PreRunFunc func(workspacePath string)
}

// PrepareResult holds the outcome of successful workspace preparation.
type PrepareResult struct {
	// Key is the sanitized workspace directory name.
	Key string

	// Path is the absolute workspace path.
	Path string

	// CreatedNow is true when the workspace directory was newly created.
	CreatedNow bool
}

// Prepare ensures a workspace directory exists for the given issue
// and runs the applicable lifecycle hooks (after_create if newly
// created, then before_run). Returns a [PrepareResult] on success.
//
// Failure semantics:
//   - after_create failure is fatal: the newly created workspace
//     directory is removed (transactional rollback) so the next
//     retry starts with a clean slate.
//   - before_run failure is fatal: returns error. The workspace
//     directory is preserved (it may contain prior agent work).
//
// The context controls cancellation for hook execution. If the context
// is already cancelled when Prepare is called, it returns immediately
// without touching the filesystem.
func Prepare(ctx context.Context, params PrepareParams) (PrepareResult, error) {
	if err := ctx.Err(); err != nil {
		return PrepareResult{}, err
	}

	logger := params.Logger
	if logger == nil {
		logger = slog.Default()
	}

	wsResult, err := Ensure(params.Root, params.Identifier)
	if err != nil {
		return PrepareResult{}, err
	}

	env := HookEnv(params.IssueID, params.Identifier, wsResult.Path, params.Attempt, params.Rule, params.SSHHost)

	if wsResult.CreatedNow && params.AfterCreate != "" {
		logger.InfoContext(ctx, "running hook", slog.String("hook", "after_create"), slog.String("workspace", wsResult.Path))
		res, hookErr := RunHook(ctx, HookParams{
			Script:    params.AfterCreate,
			Dir:       wsResult.Path,
			Env:       env,
			TimeoutMS: params.HookTimeoutMS,
		})
		if hookErr != nil {
			var he *HookError
			errors.As(hookErr, &he)
			attrs := []slog.Attr{slog.String("hook", "after_create"), slog.String("workspace", wsResult.Path), slog.Any("error", hookErr)}
			if he != nil && he.Output != "" {
				attrs = append(attrs, slog.String("hook_output", he.Output))
			}
			logger.LogAttrs(ctx, slog.LevelWarn, "after_create hook failed, rolling back workspace", attrs...)
			if he != nil {
				logHookLeftovers(ctx, logger, "after_create", wsResult.Path, he.TerminatedLeftovers)
			}
			if rmErr := os.RemoveAll(wsResult.Path); rmErr != nil {
				logger.ErrorContext(ctx, "workspace rollback failed after after_create hook error",
					slog.String("workspace", wsResult.Path), slog.Any("rollback_error", rmErr))
			}
			return PrepareResult{}, hookErr
		}
		logHookLeftovers(ctx, logger, "after_create", wsResult.Path, res.TerminatedLeftovers)
		// A successful hook that produced no output emits no record here;
		// the preceding "running hook" info record already marks that the
		// hook ran.
		if res.Output != "" {
			logger.DebugContext(ctx, "hook completed", slog.String("hook", "after_create"), slog.String("workspace", wsResult.Path), slog.String("hook_output", res.Output))
		}
	}

	if params.PreRunFunc != nil {
		params.PreRunFunc(wsResult.Path)
	}

	if params.BeforeRun != "" {
		logger.InfoContext(ctx, "running hook", slog.String("hook", "before_run"), slog.String("workspace", wsResult.Path))
		res, hookErr := RunHook(ctx, HookParams{
			Script:    params.BeforeRun,
			Dir:       wsResult.Path,
			Env:       env,
			TimeoutMS: params.HookTimeoutMS,
		})
		if hookErr != nil {
			var he *HookError
			errors.As(hookErr, &he)
			attrs := []slog.Attr{slog.String("hook", "before_run"), slog.String("workspace", wsResult.Path), slog.Any("error", hookErr)}
			if he != nil && he.Output != "" {
				attrs = append(attrs, slog.String("hook_output", he.Output))
			}
			logger.LogAttrs(ctx, slog.LevelWarn, "before_run hook failed", attrs...)
			if he != nil {
				logHookLeftovers(ctx, logger, "before_run", wsResult.Path, he.TerminatedLeftovers)
			}
			return PrepareResult{}, hookErr
		}
		logHookLeftovers(ctx, logger, "before_run", wsResult.Path, res.TerminatedLeftovers)
		if res.Output != "" {
			logger.DebugContext(ctx, "hook completed", slog.String("hook", "before_run"), slog.String("workspace", wsResult.Path), slog.String("hook_output", res.Output))
		}
	}

	return PrepareResult(wsResult), nil
}

// FinishParams holds the inputs for post-agent-run hook execution.
type FinishParams struct {
	// Path is the absolute workspace directory path.
	Path string

	// Identifier is the issue identifier (for hook env vars).
	Identifier string

	// IssueID is the tracker-assigned issue ID (for hook env vars).
	IssueID string

	// Attempt is the retry attempt number.
	Attempt int

	// Rule is the dispatch rule the attempt runs for (for hook env vars).
	Rule HookRule

	// AfterRun is the after_run hook script. Empty means no hook.
	AfterRun string

	// HookTimeoutMS is the timeout for the hook invocation.
	HookTimeoutMS int

	// Logger is the structured logger. If nil, [slog.Default] is used.
	Logger *slog.Logger

	// SSHHost is the SSH destination host. When non-empty, hooks receive
	// SORTIE_SSH_HOST in their environment.
	SSHHost string

	// SelfReviewStatus is the self-review outcome for hook env.
	// "disabled", "passed", "cap_reached", or "error". Empty treated as "disabled".
	SelfReviewStatus string

	// SelfReviewSummaryPath is the absolute path to .sortie/review_summary.md.
	// Empty when self-review did not run or the summary was not written.
	SelfReviewSummaryPath string

	// RunOutcome is how the attempt ended, exported to the hook as
	// SORTIE_RUN_OUTCOME: "succeeded", "stopped", "failed", or "cancelled".
	RunOutcome string
}

// Finish runs the after_run hook if configured. Failure is logged and
// ignored; this function never returns an error.
//
// The parent context is detached via [context.WithoutCancel] so that
// teardown hooks run even when the worker context has been cancelled
// (stall timeout, SIGTERM, reconciliation). Hook execution time is
// still bounded by HookTimeoutMS.
func Finish(ctx context.Context, params FinishParams) {
	if params.AfterRun == "" {
		return
	}

	logger := params.Logger
	if logger == nil {
		logger = slog.Default()
	}

	detachedCtx := context.WithoutCancel(ctx)
	env := HookEnv(params.IssueID, params.Identifier, params.Path, params.Attempt, params.Rule, params.SSHHost)

	reviewStatus := params.SelfReviewStatus
	if reviewStatus == "" {
		reviewStatus = "disabled"
	}
	env["SORTIE_SELF_REVIEW_STATUS"] = reviewStatus
	env["SORTIE_RUN_OUTCOME"] = params.RunOutcome
	if params.SelfReviewSummaryPath != "" {
		env["SORTIE_SELF_REVIEW_SUMMARY_PATH"] = params.SelfReviewSummaryPath
	}

	logger.InfoContext(ctx, "running hook", slog.String("hook", "after_run"), slog.String("workspace", params.Path))
	res, hookErr := RunHook(detachedCtx, HookParams{
		Script:    params.AfterRun,
		Dir:       params.Path,
		Env:       env,
		TimeoutMS: params.HookTimeoutMS,
	})
	if hookErr != nil {
		var he *HookError
		errors.As(hookErr, &he)
		attrs := []slog.Attr{slog.String("hook", "after_run"), slog.String("workspace", params.Path), slog.Any("error", hookErr)}
		if he != nil && he.Output != "" {
			attrs = append(attrs, slog.String("hook_output", he.Output))
		}
		logger.LogAttrs(ctx, slog.LevelWarn, "after_run hook failed", attrs...)
		if he != nil {
			logHookLeftovers(ctx, logger, "after_run", params.Path, he.TerminatedLeftovers)
		}
	} else {
		logHookLeftovers(ctx, logger, "after_run", params.Path, res.TerminatedLeftovers)
		if res.Output != "" {
			logger.DebugContext(ctx, "hook completed", slog.String("hook", "after_run"), slog.String("workspace", params.Path), slog.String("hook_output", res.Output))
		}
	}
}

// CleanupParams holds the inputs for workspace directory removal.
type CleanupParams struct {
	// Root is the workspace root directory.
	Root string

	// Identifier is the issue identifier.
	Identifier string

	// IssueID is the tracker-assigned issue ID (for hook env vars).
	IssueID string

	// Attempt is the retry attempt number (for hook env vars).
	Attempt int

	// BeforeRemove is the before_remove hook script. Empty means no hook.
	BeforeRemove string

	// HookTimeoutMS is the timeout for the hook invocation.
	HookTimeoutMS int

	// Logger is the structured logger. If nil, [slog.Default] is used.
	Logger *slog.Logger

	// SSHHost is the SSH destination host. When non-empty, hooks receive
	// SORTIE_SSH_HOST in their environment.
	SSHHost string
}

// Cleanup removes a workspace directory for the given issue, running
// the before_remove hook first if configured. The before_remove hook
// failure is logged and ignored; removal still proceeds.
//
// The parent context is detached via [context.WithoutCancel] so that
// the before_remove hook runs even when the caller's context has been
// cancelled. Hook execution time is still bounded by HookTimeoutMS.
//
// Returns nil if the workspace directory does not exist (idempotent).
// Returns an error if path computation fails or directory removal fails.
func Cleanup(ctx context.Context, params CleanupParams) error {
	pathResult, err := ComputePath(params.Root, params.Identifier)
	if err != nil {
		return err
	}

	_, statErr := os.Stat(pathResult.Path)
	if os.IsNotExist(statErr) {
		return nil
	}

	logger := params.Logger
	if logger == nil {
		logger = slog.Default()
	}

	detachedCtx := context.WithoutCancel(ctx)
	env := HookEnv(params.IssueID, params.Identifier, pathResult.Path, params.Attempt, HookRule{}, params.SSHHost)

	if params.BeforeRemove != "" {
		logger.InfoContext(ctx, "running hook", slog.String("hook", "before_remove"), slog.String("workspace", pathResult.Path))
		res, hookErr := RunHook(detachedCtx, HookParams{
			Script:    params.BeforeRemove,
			Dir:       pathResult.Path,
			Env:       env,
			TimeoutMS: params.HookTimeoutMS,
		})
		if hookErr != nil {
			var he *HookError
			errors.As(hookErr, &he)
			attrs := []slog.Attr{slog.String("hook", "before_remove"), slog.String("workspace", pathResult.Path), slog.Any("error", hookErr)}
			if he != nil && he.Output != "" {
				attrs = append(attrs, slog.String("hook_output", he.Output))
			}
			logger.LogAttrs(ctx, slog.LevelWarn, "before_remove hook failed", attrs...)
			if he != nil {
				logHookLeftovers(ctx, logger, "before_remove", pathResult.Path, he.TerminatedLeftovers)
			}
		} else {
			logHookLeftovers(ctx, logger, "before_remove", pathResult.Path, res.TerminatedLeftovers)
			if res.Output != "" {
				logger.DebugContext(ctx, "hook completed", slog.String("hook", "before_remove"), slog.String("workspace", pathResult.Path), slog.String("hook_output", res.Output))
			}
		}
	}

	return os.RemoveAll(pathResult.Path)
}

// CleanupByPathParams holds the inputs for workspace directory removal
// when the absolute path is already known. Unlike [CleanupParams], this
// does not require a workspace root or identifier-to-path derivation.
type CleanupByPathParams struct {
	// Path is the absolute workspace directory path to remove.
	Path string

	// Identifier is the issue identifier (for hook env vars and logging).
	Identifier string

	// IssueID is the tracker-assigned issue ID (for hook env vars).
	IssueID string

	// Attempt is the retry attempt number (for hook env vars).
	Attempt int

	// BeforeRemove is the before_remove hook script. Empty means no hook.
	BeforeRemove string

	// HookTimeoutMS is the timeout for the hook invocation.
	HookTimeoutMS int

	// Logger is the structured logger. If nil, [slog.Default] is used.
	Logger *slog.Logger

	// SSHHost is the SSH destination host. When non-empty, hooks receive
	// SORTIE_SSH_HOST in their environment.
	SSHHost string
}

// CleanupByPath removes a workspace directory at the given absolute path,
// running the before_remove hook first if configured. Unlike [Cleanup],
// this function uses the provided path directly instead of reconstructing
// it from workspace root and identifier via [ComputePath].
//
// The caller is responsible for ensuring the path is a valid, contained
// workspace path. This function is intended for cases where the workspace
// path was captured at creation time and the workspace root may have
// changed since then (dynamic config reload).
//
// The parent context is detached via [context.WithoutCancel] so that
// the before_remove hook runs even when the caller's context has been
// cancelled. Hook execution time is still bounded by HookTimeoutMS.
//
// Returns nil if the path does not exist (idempotent).
// Returns an error if the path is empty, not absolute, not in canonical
// form, resolves to the filesystem root, or if directory removal fails.
func CleanupByPath(ctx context.Context, params CleanupByPathParams) error {
	if params.Path == "" {
		return errors.New("workspace path must not be empty")
	}
	if !filepath.IsAbs(params.Path) {
		return errors.New("workspace path must be absolute")
	}
	cleaned := filepath.Clean(params.Path)
	if cleaned != params.Path {
		return fmt.Errorf("workspace path must be in canonical form: got %q, cleaned to %q", params.Path, cleaned)
	}
	if cleaned == "/" {
		return errors.New("refusing to remove filesystem root")
	}

	_, statErr := os.Stat(params.Path)
	if os.IsNotExist(statErr) {
		return nil
	}

	logger := params.Logger
	if logger == nil {
		logger = slog.Default()
	}

	detachedCtx := context.WithoutCancel(ctx)
	env := HookEnv(params.IssueID, params.Identifier, params.Path, params.Attempt, HookRule{}, params.SSHHost)

	if params.BeforeRemove != "" {
		logger.InfoContext(ctx, "running hook", slog.String("hook", "before_remove"), slog.String("workspace", params.Path))
		res, hookErr := RunHook(detachedCtx, HookParams{
			Script:    params.BeforeRemove,
			Dir:       params.Path,
			Env:       env,
			TimeoutMS: params.HookTimeoutMS,
		})
		if hookErr != nil {
			var he *HookError
			errors.As(hookErr, &he)
			attrs := []slog.Attr{slog.String("hook", "before_remove"), slog.String("workspace", params.Path), slog.Any("error", hookErr)}
			if he != nil && he.Output != "" {
				attrs = append(attrs, slog.String("hook_output", he.Output))
			}
			logger.LogAttrs(ctx, slog.LevelWarn, "before_remove hook failed", attrs...)
			if he != nil {
				logHookLeftovers(ctx, logger, "before_remove", params.Path, he.TerminatedLeftovers)
			}
		} else {
			logHookLeftovers(ctx, logger, "before_remove", params.Path, res.TerminatedLeftovers)
			if res.Output != "" {
				logger.DebugContext(ctx, "hook completed", slog.String("hook", "before_remove"), slog.String("workspace", params.Path), slog.String("hook_output", res.Output))
			}
		}
	}

	return os.RemoveAll(params.Path)
}

// CleanupTerminalParams holds the inputs for batch workspace removal
// of terminal-state issues. Construct from orchestrator state during
// startup cleanup or reconciliation.
type CleanupTerminalParams struct {
	// Root is the workspace root directory (from config).
	Root string

	// Identifiers is the list of issue identifiers whose workspaces
	// should be removed. Each identifier is sanitized to a workspace
	// key before lookup.
	Identifiers []string

	// IssueIDsByIdentifier maps issue identifiers to their
	// tracker-assigned IDs. Used for hook environment variables.
	// Identifiers missing from this map use the identifier as the
	// issue ID fallback.
	IssueIDsByIdentifier map[string]string

	// BeforeRemove is the before_remove hook script. Empty means no hook.
	BeforeRemove string

	// HookTimeoutMS is the timeout for each before_remove hook invocation.
	HookTimeoutMS int

	// Logger is the structured logger for cleanup lifecycle events.
	// If nil, [slog.Default] is used.
	Logger *slog.Logger
}

// CleanupTerminalResult holds the outcome of a batch workspace
// cleanup. Inspect Removed for successful removals and Errors for
// per-identifier failures.
type CleanupTerminalResult struct {
	// Removed lists the identifiers whose workspaces were
	// successfully removed or did not exist on disk.
	Removed []string

	// Errors maps identifiers to the error encountered during their
	// cleanup. Identifiers that succeeded or had no workspace on disk
	// are not present in this map.
	Errors map[string]error
}

// CleanupTerminal removes workspace directories for terminal-state
// issues. For each identifier in params.Identifiers, it delegates to
// [Cleanup] which sanitizes the identifier, checks existence, runs the
// before_remove hook (best-effort), and removes the directory.
//
// Cleanup is best-effort per identifier: a failure removing one
// workspace does not prevent cleanup of others. Individual errors are
// collected in [CleanupTerminalResult.Errors].
func CleanupTerminal(ctx context.Context, params CleanupTerminalParams) CleanupTerminalResult {
	cleanup := CleanupTerminalResult{
		Removed: make([]string, 0, len(params.Identifiers)),
		Errors:  make(map[string]error),
	}

	logger := params.Logger
	if logger == nil {
		logger = slog.Default()
	}

	for _, identifier := range params.Identifiers {
		issueID := identifier
		if params.IssueIDsByIdentifier != nil {
			if mapped, ok := params.IssueIDsByIdentifier[identifier]; ok {
				issueID = mapped
			}
		}

		err := Cleanup(ctx, CleanupParams{
			Root:          params.Root,
			Identifier:    identifier,
			IssueID:       issueID,
			BeforeRemove:  params.BeforeRemove,
			HookTimeoutMS: params.HookTimeoutMS,
			Logger:        logger,
		})
		if err != nil {
			logger.WarnContext(ctx, "workspace cleanup failed",
				slog.String("identifier", identifier), slog.Any("error", err))
			cleanup.Errors[identifier] = err
		} else {
			logger.InfoContext(ctx, "workspace cleaned",
				slog.String("identifier", identifier))
			cleanup.Removed = append(cleanup.Removed, identifier)
		}
	}

	return cleanup
}
