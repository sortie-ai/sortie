//go:build unix

package workspace

import (
	"bytes"
	"context"
	"os/exec"
	"time"

	"github.com/sortie-ai/sortie/internal/agent/procutil"
)

// RunHook executes a shell hook script in the specified workspace
// directory, enforcing a timeout and capturing output. The parent
// context ctx allows the caller to cancel the hook independently of
// the timeout (e.g., on graceful shutdown).
//
// The subprocess receives a restricted environment: only standard
// POSIX infrastructure variables and SORTIE_* variables are inherited
// from the parent process. Variables in params.Env are merged last
// and override any same-named parent variable.
//
// On success (exit code 0), returns a [HookResult] with truncated
// output. On failure, returns a [*HookError] with Op indicating the
// failure mode:
//   - "validate": invalid params (empty script and argv, non-directory Dir,
//     non-positive TimeoutMS)
//   - "start": subprocess could not be started (missing shell, etc.)
//   - "run": subprocess exited with non-zero exit code
//   - "timeout": subprocess exceeded TimeoutMS or parent ctx cancelled
//
// Output is always captured and truncated to [MaxHookOutputBytes],
// even on failure, so callers can log diagnostic output. The hook's
// process group is terminated at its exit, whatever the exit status,
// so a process the script leaves running in that group does not
// outlive it. A process that leaves the group, by starting a session
// of its own, is outside that reach.
func RunHook(ctx context.Context, params HookParams) (HookResult, error) {
	if err := validateParams(params); err != nil {
		return HookResult{}, err
	}

	hookCtx, cancel := context.WithTimeout(ctx, time.Duration(params.TimeoutMS)*time.Millisecond)
	defer cancel()

	var cmd *exec.Cmd
	if len(params.Argv) > 0 {
		cmd = exec.CommandContext(hookCtx, params.Argv[0], params.Argv[1:]...) //nolint:gosec // G204: argv is built by the caller from its own fixed command
	} else {
		cmd = exec.CommandContext(hookCtx, "sh", "-c", params.Script) //nolint:gosec // G204: hook scripts are from trusted workflow configuration
	}
	cmd.Dir = params.Dir
	cmd.Env = hookEnv(params.Env)

	// A hook that overran its timeout, or whose caller cancelled ctx,
	// has already had its whole budget, so cancellation force-kills
	// the tree rather than signalling gracefully first.
	procutil.SetGroupKill(cmd)

	buf := procutil.NewTailBuffer(MaxHookOutputBytes)
	var stdout bytes.Buffer
	sinks := procutil.CaptureParams{Stdout: buf, Stderr: buf}
	if len(params.Argv) > 0 {
		sinks = procutil.CaptureParams{Stdout: &stdout, Stderr: buf}
	}
	capture, startErr := startHookCapture(hookCtx, cmd, sinks)

	var result procutil.CaptureResult
	if startErr == nil {
		result = capture.Wait()
	}
	return finishHook(hookCtx, params, buf, &stdout, result, startErr)
}
