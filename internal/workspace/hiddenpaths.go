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
	"strconv"
	"strings"
	"syscall"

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

var errSymlinkedGit = errors.New("workspace .git is a symlink")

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

	// keep lists owned paths this run leaves untouched behind a symlinked
	// directory, so the marker still records the bits it set.
	keep []string
	tags map[string]string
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
		args := []string{"ls-files", "-z", "-v", "-c", "-d", "-m", "-i"}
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
			if tags == "H" || (ownedSet[path] && setByUs(tags)) {
				plan.hide = append(plan.hide, path)
			}
		}
	}

	dropped := without(owned, setOf(plan.hide))
	if len(dropped) > 0 {
		out, err := r.git(ctx, append([]string{"ls-files", "-z", "-v", "-c", "-d", "--"}, dropped...)...)
		if err != nil {
			return plan, err
		}
		rest := parseTags(out)
		for _, path := range slices.Sorted(maps.Keys(rest)) {
			// ls-files lists the tracked children of a path that became a
			// directory; only the paths Sortie hid are its to release.
			if ownedSet[path] && setByUs(rest[path]) {
				plan.release = append(plan.release, path)
			}
		}
	}
	return plan, r.exemptSymlinked(ctx, &plan, ownedSet)
}

// exemptSymlinked drops every path with a symlinked ancestor directory
// from the plan: git reports such a file as deleted, and writing through
// the link would reach outside the tree.
func (r hiddenPathsRun) exemptSymlinked(ctx context.Context, plan *hiddenPathsPlan, ownedSet map[string]bool) error {
	touched := slices.Concat(plan.hide, plan.release)
	links, err := r.symlinkedDirs(ctx, ancestorDirs(touched))
	if err != nil || len(links) == 0 {
		return err
	}
	var skipped []string
	for _, path := range touched {
		if !underAny(path, links) {
			continue
		}
		skipped = append(skipped, path)
		if ownedSet[path] {
			plan.keep = append(plan.keep, path)
		}
	}
	if len(skipped) == 0 {
		return nil
	}
	plan.hide = withoutUnder(plan.hide, links)
	plan.release = withoutUnder(plan.release, links)
	slices.Sort(plan.keep)
	r.logger.Warn("hidden paths skipped under symlinked directory",
		slog.String("workspace", r.Path), slog.Any("paths", skipped))
	return nil
}

// symlinkedDirs returns the members of dirs, relative to the workspace,
// that are symlinks. A missing directory is no symlink.
func (r hiddenPathsRun) symlinkedDirs(ctx context.Context, dirs []string) (map[string]bool, error) {
	links := make(map[string]bool)
	if len(dirs) == 0 {
		return links, nil
	}
	if r.SSHHost == "" {
		for _, dir := range dirs {
			if underAny(dir, links) {
				continue
			}
			info, err := os.Lstat(filepath.Join(r.Path, filepath.FromSlash(dir)))
			switch {
			case errors.Is(err, os.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
			case err != nil:
				return nil, err
			case info.Mode()&os.ModeSymlink != 0:
				links[dir] = true
			}
		}
		return links, nil
	}

	// find exits 1 when a starting point is missing yet still prints the
	// symlinks it found; ssh's own failure exits with another status.
	// The ./ prefix keeps a directory named like an option or a predicate
	// from being parsed as one.
	argv := []string{"find"}
	for _, dir := range dirs {
		argv = append(argv, "./"+dir)
	}
	argv = append(argv, "-maxdepth", "0", "-type", "l", "-print0")
	out, err := r.run(ctx, argv)
	if err != nil {
		hookErr, ok := errors.AsType[*HookError](err)
		if !ok || hookErr.Op != "run" || hookErr.ExitCode != gitExitKeyAbsent {
			return nil, err
		}
		out = hookErr.CapturedStdout
	}
	for dir := range strings.SplitSeq(out, "\x00") {
		if dir != "" {
			links[strings.TrimPrefix(dir, "./")] = true
		}
	}
	return links, nil
}

// apply carries the plan out in an order that leaves the marker listing
// every bit Sortie set: the marker grows before a bit is set and shrinks
// only after the bits it drops are cleared and their files written back.
func (r hiddenPathsRun) apply(ctx context.Context, marker string, owned []string, plan hiddenPathsPlan) error {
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
			// With the bit back, git shows no deletion to the after_run
			// hooks, and the marker still lists the paths for the next run.
			_, restoreErr := r.git(ctx, append([]string{"update-index", "--skip-worktree", "--"}, plan.release...)...)
			return errors.Join(err, restoreErr)
		}
	}
	if unmarked := withoutSkipWorktree(plan.hide, plan.tags); len(unmarked) > 0 {
		if _, err := r.git(ctx, append([]string{"update-index", "--skip-worktree", "--"}, unmarked...)...); err != nil {
			return err
		}
	}
	if len(plan.hide) > 0 {
		if err := r.removeFromDisk(ctx, plan.hide); err != nil {
			return err
		}
	}
	remaining := slices.Sorted(slices.Values(slices.Concat(plan.hide, plan.keep)))
	if len(without(owned, setOf(remaining))) > 0 {
		return r.setMarker(ctx, marker, remaining)
	}
	return nil
}

// gitEntryPresent reports whether the workspace root holds a .git entry,
// before any git process starts. A symlinked .git is an error: git would
// follow it out of the workspace, while a gitfile of a linked worktree is a
// regular file and stays allowed.
func (r hiddenPathsRun) gitEntryPresent(ctx context.Context) (bool, error) {
	if r.SSHHost == "" {
		info, err := os.Lstat(filepath.Join(r.Path, ".git"))
		switch {
		case err == nil && info.Mode()&os.ModeSymlink != 0:
			return false, errSymlinkedGit
		case err == nil:
			return true, nil
		case errors.Is(err, os.ErrNotExist):
			return false, nil
		}
		return false, err
	}

	// One process answers both questions: find exits non-zero for a missing
	// entry and prints the path of a symlink. A failed cd to a missing
	// workspace directory exits 1 in most shells and 2 in dash.
	out, err := r.run(ctx, []string{"find", "./.git", "-maxdepth", "0", "-type", "l", "-print"})
	if hookErr, ok := errors.AsType[*HookError](err); ok && hookErr.Op == "run" && (hookErr.ExitCode == 1 || hookErr.ExitCode == 2) {
		return false, nil
	}
	switch {
	case err != nil:
		return false, err
	case strings.TrimSpace(out) != "":
		return false, errSymlinkedGit
	}
	return true, nil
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
	paths, err := decodeMarker(strings.TrimSuffix(out, "\n"))
	if err != nil {
		return "", nil, err
	}
	return marker, paths, nil
}

// encodeMarker writes each path as a Go quoted string on its own line, so
// a name holding a newline or a backslash survives the round trip through
// git config.
func encodeMarker(paths []string) string {
	quoted := make([]string, len(paths))
	for i, path := range paths {
		quoted[i] = strconv.Quote(path)
	}
	return strings.Join(quoted, "\n")
}

func decodeMarker(listed string) ([]string, error) {
	if listed == "" {
		return nil, nil
	}
	lines := strings.Split(listed, "\n")
	paths := make([]string, len(lines))
	for i, line := range lines {
		path, err := strconv.Unquote(line)
		if err != nil {
			return nil, fmt.Errorf("corrupt hidden paths marker: %w", err)
		}
		paths[i] = path
	}
	return paths, nil
}

func (r hiddenPathsRun) setMarker(ctx context.Context, marker string, paths []string) error {
	if len(paths) == 0 {
		_, err := r.git(ctx, "config", "--file", marker, "--unset", hiddenPathsMarkerKey)
		if exitedWith(err, gitExitUnsetAbsent) {
			return nil
		}
		return err
	}
	_, err := r.git(ctx, "config", "--file", marker, hiddenPathsMarkerKey, encodeMarker(paths))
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

// parseTags reads the NUL-ended records of ls-files -z -v, each a tag
// letter, a space and a path, into the tag letters per path. A lowercase
// letter marks a path git is told not to check.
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

func withoutSkipWorktree(paths []string, tags map[string]string) []string {
	var kept []string
	for _, path := range paths {
		if !strings.ContainsAny(tags[path], "Ss") {
			kept = append(kept, path)
		}
	}
	return kept
}

// setByUs reports whether the tags show a skip-worktree bit or a removed
// file, the state Sortie leaves behind, whether or not the path is also
// marked assume-unchanged.
func setByUs(tags string) bool {
	return strings.ContainsAny(tags, "SRsr")
}

// ancestorDirs returns the sorted, unique directories above paths.
func ancestorDirs(paths []string) []string {
	set := make(map[string]bool)
	for _, path := range paths {
		for i := 1; i < len(path); i++ {
			if path[i] == '/' {
				set[path[:i]] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(set))
}

func underAny(path string, dirs map[string]bool) bool {
	for i := 1; i < len(path); i++ {
		if path[i] == '/' && dirs[path[:i]] {
			return true
		}
	}
	return false
}

func withoutUnder(paths []string, dirs map[string]bool) []string {
	var kept []string
	for _, path := range paths {
		if !underAny(path, dirs) {
			kept = append(kept, path)
		}
	}
	return kept
}
