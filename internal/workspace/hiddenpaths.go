package workspace

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sortie-ai/sortie/internal/agent/sshutil"
)

const (
	hiddenPathsMarkerFile = "sortie-hidden-paths"
	hiddenPathsMarkerKey  = "sortie.hidden"

	// gitExitKeyAbsent is the exit status of git config for a key that is
	// not set. Reading it from a marker file that does not exist yields the
	// same status.
	gitExitKeyAbsent = 1

	// gitExitUnsetAbsent is the exit status of git config --unset for a key
	// that is not set.
	gitExitUnsetAbsent = 5
)

// ErrNotGitWorkTree reports a workspace directory with no .git entry.
var ErrNotGitWorkTree = errors.New("workspace has no .git entry")

// HiddenPathsParams holds the inputs of [ReconcileHiddenPaths].
type HiddenPathsParams struct {
	// Path is the absolute workspace path, on SSHHost when it is set.
	Path string

	// Patterns is the run's agent settings list of gitignore-style
	// patterns, possibly empty.
	Patterns []string

	// Env holds the [HookEnv] values of the worker run.
	Env map[string]string

	// SSHHost is the worker host, empty for a local workspace.
	SSHHost string

	// StrictHostKeyChecking is the value the agent launch to SSHHost uses.
	StrictHostKeyChecking string

	// TimeoutMS bounds each process the step starts, as it bounds a hook.
	TimeoutMS int

	// Logger receives the step's records. Nil resolves to [slog.Default].
	Logger *slog.Logger
}

// ReconcileHiddenPaths makes the tracked paths hidden from the working
// tree at params.Path match params.Patterns, and restores what it hid
// when Patterns is empty. It never changes a skip-worktree bit it did not
// set.
//
// A non-empty list fails with an error wrapping [ErrNotGitWorkTree] for a
// directory with no .git entry, and with an error wrapping [*HookError]
// when git or ssh fails. An empty list fails only when a restore does.
func ReconcileHiddenPaths(ctx context.Context, params HiddenPathsParams) error {
	r := hiddenPathsRun{HiddenPathsParams: params, logger: params.Logger}
	if r.logger == nil {
		r.logger = slog.Default()
	}
	restoring := len(params.Patterns) == 0

	present, err := r.gitEntryPresent(ctx)
	switch {
	case restoring && err != nil:
		r.warnNotChecked(err)
		return nil
	case restoring && !present:
		return nil
	case err != nil:
		return r.fail(err)
	case !present:
		return r.fail(ErrNotGitWorkTree)
	}

	marker, owned, err := r.readMarker(ctx)
	if err != nil {
		if restoring {
			r.warnNotChecked(err)
			return nil
		}
		return r.fail(err)
	}
	if restoring && len(owned) == 0 {
		return nil
	}

	plan, err := r.plan(ctx, owned)
	if err == nil {
		err = r.apply(ctx, marker, owned, plan)
	}
	if err != nil {
		return r.fail(err)
	}

	if restoring {
		r.logger.InfoContext(ctx, "workspace paths restored", slog.String("workspace", r.Path))
		return nil
	}
	r.logger.InfoContext(ctx, "workspace paths hidden",
		slog.String("workspace", r.Path), slog.Any("patterns", r.Patterns))
	return nil
}

// hiddenPathsRun carries the inputs and the logger of one reconciliation.
type hiddenPathsRun struct {
	HiddenPathsParams
	logger *slog.Logger
}

// hiddenPathsPlan lists what one reconciliation hides and what it writes
// back, each sorted.
type hiddenPathsPlan struct {
	hide    []string
	release []string
	tags    map[string]string
}

func (r hiddenPathsRun) fail(err error) error {
	return fmt.Errorf("hidden_paths %s: %w", r.Path, err)
}

func (r hiddenPathsRun) warnNotChecked(err error) {
	r.logger.Warn("hidden paths not checked",
		slog.String("workspace", r.Path), slog.Any("error", err))
}

func (r hiddenPathsRun) plan(ctx context.Context, owned []string) (hiddenPathsPlan, error) {
	var plan hiddenPathsPlan
	ownedSet := setOf(owned)

	if len(r.Patterns) > 0 {
		args := []string{"ls-files", "-z", "-t", "-c", "-d", "-m", "-i"}
		for _, pattern := range r.Patterns {
			args = append(args, "--exclude="+pattern)
		}
		out, err := r.git(ctx, args...)
		if err != nil {
			return plan, err
		}
		plan.tags = parseTags(out)
		for _, path := range slices.Sorted(maps.Keys(plan.tags)) {
			tags := plan.tags[path]
			if tags == "H" || (ownedSet[path] && strings.ContainsAny(tags, "SR")) {
				plan.hide = append(plan.hide, path)
			}
		}
	}

	dropped := without(owned, setOf(plan.hide))
	if len(dropped) == 0 {
		return plan, nil
	}
	out, err := r.git(ctx, append([]string{"ls-files", "-z", "-t", "-c", "-d", "--"}, dropped...)...)
	if err != nil {
		return plan, err
	}
	rest := parseTags(out)
	for _, path := range slices.Sorted(maps.Keys(rest)) {
		if strings.ContainsAny(rest[path], "SR") {
			plan.release = append(plan.release, path)
		}
	}
	return plan, nil
}

// apply carries the plan out in an order that leaves the marker listing
// every bit Sortie set: the marker grows before a bit is set and shrinks
// only after the bits it drops are cleared and their files written back.
func (r hiddenPathsRun) apply(ctx context.Context, marker string, owned []string, plan hiddenPathsPlan) error {
	hideSet := setOf(plan.hide)
	ownedSet := setOf(owned)

	if len(without(plan.hide, ownedSet)) > 0 {
		if err := r.setMarker(ctx, marker, append(slices.Clone(owned), without(plan.hide, ownedSet)...)); err != nil {
			return err
		}
	}
	if len(plan.release) > 0 {
		if _, err := r.git(ctx, append([]string{"update-index", "--no-skip-worktree", "--"}, plan.release...)...); err != nil {
			return err
		}
		if _, err := r.git(ctx, append([]string{"checkout", "--"}, plan.release...)...); err != nil {
			return err
		}
	}
	if unmarked := withoutTag(plan.hide, plan.tags, 'S'); len(unmarked) > 0 {
		if _, err := r.git(ctx, append([]string{"update-index", "--skip-worktree", "--"}, unmarked...)...); err != nil {
			return err
		}
	}
	if len(plan.hide) > 0 {
		if err := r.removeFromDisk(ctx, plan.hide); err != nil {
			return err
		}
	}
	if len(without(owned, hideSet)) > 0 {
		return r.setMarker(ctx, marker, plan.hide)
	}
	return nil
}

// gitEntryPresent reports whether the workspace root holds a .git entry,
// before any git process starts.
func (r hiddenPathsRun) gitEntryPresent(ctx context.Context) (bool, error) {
	if r.SSHHost == "" {
		_, err := os.Stat(filepath.Join(r.Path, ".git"))
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, os.ErrNotExist):
			return false, nil
		}
		return false, err
	}
	_, err := r.run(ctx, []string{"test", "-e", ".git"})
	if hookErr, ok := errors.AsType[*HookError](err); ok && hookErr.Op == "run" && hookErr.ExitCode == 1 {
		return false, nil
	}
	return err == nil, err
}

// readMarker returns the marker file's path and the paths it lists.
func (r hiddenPathsRun) readMarker(ctx context.Context) (string, []string, error) {
	out, err := r.git(ctx, "rev-parse", "--git-path", hiddenPathsMarkerFile)
	if err != nil {
		return "", nil, err
	}
	marker := strings.TrimSuffix(out, "\n")

	out, err = r.git(ctx, "config", "--file", marker, "--get", hiddenPathsMarkerKey)
	if exitedWith(err, gitExitKeyAbsent) {
		return marker, nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	listed := strings.TrimSuffix(out, "\n")
	if listed == "" {
		return marker, nil, nil
	}
	return marker, strings.Split(listed, "\n"), nil
}

func (r hiddenPathsRun) setMarker(ctx context.Context, marker string, paths []string) error {
	if len(paths) == 0 {
		_, err := r.git(ctx, "config", "--file", marker, "--unset", hiddenPathsMarkerKey)
		if exitedWith(err, gitExitUnsetAbsent) {
			return nil
		}
		return err
	}
	_, err := r.git(ctx, "config", "--file", marker, hiddenPathsMarkerKey, strings.Join(paths, "\n"))
	return err
}

// removeFromDisk deletes files that are absent, equal the index or carry
// Sortie's bit, so it discards no change git would commit.
func (r hiddenPathsRun) removeFromDisk(ctx context.Context, paths []string) error {
	if r.SSHHost != "" {
		_, err := r.run(ctx, append([]string{"rm", "-f", "--"}, paths...))
		return err
	}
	for _, path := range paths {
		if err := os.Remove(filepath.Join(r.Path, filepath.FromSlash(path))); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// git runs git pinned to the workspace's own .git, with every path
// argument taken literally, and returns its standard output.
func (r hiddenPathsRun) git(ctx context.Context, args ...string) (string, error) {
	argv := append([]string{"git", "--git-dir=.git", "--work-tree=.", "--literal-pathspecs"}, args...)
	return r.run(ctx, argv)
}

// run starts argv as one hook-style process in the workspace, over ssh
// when the workspace is on a worker host. The ssh launch carries no
// environment, so it has no standard input preamble.
func (r hiddenPathsRun) run(ctx context.Context, argv []string) (string, error) {
	if r.SSHHost != "" {
		launch := sshutil.BuildSSHLaunch(r.SSHHost, r.Path, argv[0], argv[1:],
			sshutil.SSHOptions{StrictHostKeyChecking: r.StrictHostKeyChecking})
		argv = append([]string{"ssh"}, launch.Args...)
	}
	result, err := RunHook(ctx, HookParams{Argv: argv, Dir: r.Path, Env: r.Env, TimeoutMS: r.TimeoutMS})
	return result.Stdout, err
}

// parseTags reads the NUL-ended records of ls-files -z -t, each a tag
// letter, a space and a path, into the set of tag letters per path.
func parseTags(out string) map[string]string {
	tags := make(map[string]string)
	for record := range strings.SplitSeq(out, "\x00") {
		if len(record) < 3 || record[1] != ' ' {
			continue
		}
		path, tag := record[2:], record[:1]
		if !strings.Contains(tags[path], tag) {
			tags[path] += tag
		}
	}
	return tags
}

func exitedWith(err error, code int) bool {
	hookErr, ok := errors.AsType[*HookError](err)
	return ok && hookErr.Op == "run" && hookErr.ExitCode == code
}

func setOf(paths []string) map[string]bool {
	set := make(map[string]bool, len(paths))
	for _, path := range paths {
		set[path] = true
	}
	return set
}

func without(paths []string, exclude map[string]bool) []string {
	var kept []string
	for _, path := range paths {
		if !exclude[path] {
			kept = append(kept, path)
		}
	}
	return kept
}

func withoutTag(paths []string, tags map[string]string, tag byte) []string {
	var kept []string
	for _, path := range paths {
		if strings.IndexByte(tags[path], tag) < 0 {
			kept = append(kept, path)
		}
	}
	return kept
}
