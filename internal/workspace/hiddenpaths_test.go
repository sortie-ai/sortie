package workspace

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/sortie-ai/sortie/internal/agent/sshutil"
)

var trackedFiles = map[string]string{
	"AGENTS.md":                       "root agents\n",
	"src/AGENTS.md":                   "src agents\n",
	"CLAUDE.md":                       "claude\n",
	".github/copilot-instructions.md": "copilot\n",
	".github/instructions/a.md":       "instructions a\n",
	"README.md":                       "readme\n",
}

const newlinePath = "a\nb/CLAUDE.md"

func init() {
	if runtime.GOOS != "windows" {
		trackedFiles[newlinePath] = "newline claude\n"
	}
}

func isolatedGitEnv() map[string]string {
	return map[string]string{
		"GIT_CONFIG_GLOBAL":   os.DevNull,
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME":     "Tester",
		"GIT_AUTHOR_EMAIL":    "tester@example.com",
		"GIT_COMMITTER_NAME":  "Tester",
		"GIT_COMMITTER_EMAIL": "tester@example.com",
	}
}

func fixtureGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = os.Environ()
	for k, v := range isolatedGitEnv() {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.Output()
	return string(out), err
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := fixtureGit(dir, args...)
	if err != nil {
		t.Fatalf("git %v in %s: %v", args, dir, err)
	}
	return out
}

func writeRepoFile(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%q): %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(%q): %v", path, err)
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", path, err)
	}
	return data
}

func newCommittedRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q", "-b", "main")
	for rel, content := range trackedFiles {
		writeRepoFile(t, dir, rel, content)
	}
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-q", "-m", "initial")
	return dir
}

func newScenarioRepo(t *testing.T) string {
	t.Helper()
	dir := newCommittedRepo(t)
	writeRepoFile(t, dir, ".github/copilot-instructions.md", "copilot staged\n")
	mustGit(t, dir, "add", ".github/copilot-instructions.md")
	writeRepoFile(t, dir, "CLAUDE.md", "claude edited\n")
	mustGit(t, dir, "update-index", "--skip-worktree", "src/AGENTS.md")
	writeRepoFile(t, dir, ".github/instructions/a.md", "instructions a edited\n")
	mustGit(t, dir, "update-index", "--assume-unchanged", ".github/instructions/a.md")
	return dir
}

func skipWorktreeBits(t *testing.T, dir string) []string {
	t.Helper()
	var bits []string
	for line := range strings.SplitSeq(mustGit(t, dir, "ls-files", "-v", "-z"), "\x00") {
		if path, ok := strings.CutPrefix(line, "S "); ok {
			bits = append(bits, path)
		}
	}
	slices.Sort(bits)
	return bits
}

func markerPaths(t *testing.T, dir string) []string {
	t.Helper()
	out, err := fixtureGit(dir, "config", "--file", ".git/"+hiddenPathsMarkerFile, "--get", hiddenPathsMarkerKey)
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok && exitErr.ExitCode() == gitExitKeyAbsent {
		return nil
	}
	if err != nil {
		t.Fatalf("reading marker in %s: %v", dir, err)
	}
	var paths []string
	for line := range strings.SplitSeq(strings.TrimSuffix(out, "\n"), "\n") {
		path, err := strconv.Unquote(line)
		if err != nil {
			t.Fatalf("marker line %q in %s is not a quoted path: %v", line, dir, err)
		}
		paths = append(paths, path)
	}
	slices.Sort(paths)
	return paths
}

func reconcile(dir string, patterns []string, logger *slog.Logger) error {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return ReconcileHiddenPaths(context.Background(), HiddenPathsParams{
		Path:      dir,
		Patterns:  patterns,
		Env:       isolatedGitEnv(),
		TimeoutMS: 30_000,
		Logger:    logger,
	})
}

func TestReconcileHiddenPaths_Sequence(t *testing.T) {
	t.Parallel()

	hideAll := []string{"AGENTS.md", "CLAUDE.md", ".github/copilot-instructions.md", ".github/instructions/"}
	hiddenByAll := []string{".github/copilot-instructions.md", "AGENTS.md"}
	if _, ok := trackedFiles[newlinePath]; ok {
		hiddenByAll = append(hiddenByAll, newlinePath)
	}
	const edits = "M  .github/copilot-instructions.md\n M CLAUDE.md\n"
	wantFiles := maps.Clone(trackedFiles)
	wantFiles[".github/instructions/a.md"] = "instructions a edited\n"
	wantFiles[".github/copilot-instructions.md"] = "copilot staged\n"
	wantFiles["CLAUDE.md"] = "claude edited\n"

	steps := []struct {
		name       string
		before     func(t *testing.T, dir string)
		patterns   []string
		absent     []string
		wantBits   []string
		wantMarker []string
		wantSilent bool
	}{
		{
			name:       "hides matches and leaves the edited file and the foreign bit",
			patterns:   hideAll,
			absent:     hiddenByAll,
			wantBits:   append([]string{"src/AGENTS.md"}, hiddenByAll...),
			wantMarker: hiddenByAll,
		},
		{
			name: "hides again a file written back with its bit kept",
			before: func(t *testing.T, dir string) {
				t.Helper()
				writeRepoFile(t, dir, "AGENTS.md", mustGit(t, dir, "show", ":AGENTS.md"))
			},
			patterns:   hideAll,
			absent:     hiddenByAll,
			wantBits:   append([]string{"src/AGENTS.md"}, hiddenByAll...),
			wantMarker: hiddenByAll,
		},
		{
			name:       "narrowed list writes back the dropped files with the staged content",
			patterns:   []string{"AGENTS.md"},
			absent:     []string{"AGENTS.md"},
			wantBits:   []string{"AGENTS.md", "src/AGENTS.md"},
			wantMarker: []string{"AGENTS.md"},
		},
		{
			name:     "empty list restores what it hid and keeps the foreign bit",
			wantBits: []string{"src/AGENTS.md"},
		},
		{
			name:       "second empty list logs nothing",
			wantBits:   []string{"src/AGENTS.md"},
			wantSilent: true,
		},
	}

	dir := newScenarioRepo(t)
	for _, tt := range steps {
		t.Run(tt.name, func(t *testing.T) {
			if tt.before != nil {
				tt.before(t, dir)
			}
			var logs bytes.Buffer

			err := reconcile(dir, tt.patterns, slog.New(slog.NewTextHandler(&logs, nil)))

			if err != nil {
				t.Fatalf("ReconcileHiddenPaths(%q) = %v, want nil", tt.patterns, err)
			}
			for rel, want := range wantFiles {
				got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
				switch {
				case slices.Contains(tt.absent, rel) && err == nil:
					t.Errorf("file %q exists, want hidden", rel)
				case !slices.Contains(tt.absent, rel) && (err != nil || string(got) != want):
					t.Errorf("file %q = %q (err %v), want %q", rel, got, err, want)
				}
			}
			if got := skipWorktreeBits(t, dir); !slices.Equal(got, slices.Sorted(slices.Values(tt.wantBits))) {
				t.Errorf("skip-worktree bits = %q, want %q", got, tt.wantBits)
			}
			if got := markerPaths(t, dir); !slices.Equal(got, tt.wantMarker) {
				t.Errorf("marker paths = %q, want %q", got, tt.wantMarker)
			}
			if got := mustGit(t, dir, "status", "--porcelain"); got != edits {
				t.Errorf("git status --porcelain = %q, want %q", got, edits)
			}
			if tt.wantSilent && logs.Len() != 0 {
				t.Errorf("log output = %q, want none", logs.String())
			}
		})
	}
}

func TestReconcileHiddenPaths_Containment(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		setup      func(t *testing.T) (workspaces []string, guarded string)
		wantNotGit bool
	}{
		{
			name: "linked worktrees of a bare repository",
			setup: func(t *testing.T) ([]string, string) {
				bare := filepath.Join(t.TempDir(), "repo.git")
				mustGit(t, newCommittedRepo(t), "clone", "-q", "--bare", ".", bare)
				wt1, wt2 := filepath.Join(t.TempDir(), "wt1"), filepath.Join(t.TempDir(), "wt2")
				mustGit(t, bare, "worktree", "add", "-q", "-b", "one", wt1, "main")
				mustGit(t, bare, "worktree", "add", "-q", "-b", "two", wt2, "main")
				return []string{wt1, wt2}, filepath.Join(bare, "config")
			},
		},
		{
			name: "directory replaced by a symlink to a directory outside the workspace",
			setup: func(t *testing.T) ([]string, string) {
				repo := newCommittedRepo(t)
				if err := reconcile(repo, []string{"AGENTS.md"}, nil); err != nil {
					t.Fatalf("ReconcileHiddenPaths(%q) = %v, want nil", repo, err)
				}
				outside := t.TempDir()
				writeRepoFile(t, outside, "AGENTS.md", "outside\n")
				if err := os.RemoveAll(filepath.Join(repo, "src")); err != nil {
					t.Fatalf("RemoveAll(src): %v", err)
				}
				mustSymlink(t, outside, filepath.Join(repo, "src"))
				return []string{repo}, filepath.Join(outside, "AGENTS.md")
			},
		},
		{
			name: "directory outside git",
			setup: func(t *testing.T) ([]string, string) {
				return []string{t.TempDir()}, ""
			},
			wantNotGit: true,
		},
		{
			name: "plain directory nested inside a repository",
			setup: func(t *testing.T) ([]string, string) {
				repo := newCommittedRepo(t)
				nested := filepath.Join(repo, "nested")
				writeRepoFile(t, nested, "AGENTS.md", "nested\n")
				return []string{nested}, filepath.Join(repo, ".git", "config")
			},
			wantNotGit: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			workspaces, guarded := tt.setup(t)
			var before []byte
			if guarded != "" {
				before = mustReadFile(t, guarded)
			}

			for _, ws := range workspaces {
				err := reconcile(ws, []string{"AGENTS.md"}, nil)

				if gotNotGit := errors.Is(err, ErrNotGitWorkTree); gotNotGit != tt.wantNotGit {
					t.Fatalf("ReconcileHiddenPaths(%q) = %v, want ErrNotGitWorkTree = %t", ws, err, tt.wantNotGit)
				}
				if tt.wantNotGit {
					continue
				}
				if err != nil {
					t.Fatalf("ReconcileHiddenPaths(%q) = %v, want nil", ws, err)
				}
				if _, statErr := os.Stat(filepath.Join(ws, "AGENTS.md")); statErr == nil {
					t.Errorf("AGENTS.md in %s exists, want hidden", ws)
				}
				mustGit(t, ws, "status")
			}
			for _, ws := range workspaces {
				if err := reconcile(ws, nil, nil); err != nil {
					t.Errorf("ReconcileHiddenPaths(%q, empty) = %v, want nil", ws, err)
				}
			}

			if guarded != "" {
				if after := mustReadFile(t, guarded); !bytes.Equal(after, before) {
					t.Errorf("%s changed:\n%s\nwant:\n%s", guarded, after, before)
				}
			}
		})
	}
}

func TestReconcileHiddenPaths_FailedRestoreKeepsFileHidden(t *testing.T) {
	t.Parallel()

	dir := newCommittedRepo(t)
	writeRepoFile(t, dir, ".gitattributes", "AGENTS.md filter=refuse\n")
	mustGit(t, dir, "add", ".gitattributes")
	mustGit(t, dir, "commit", "-q", "-m", "attributes")
	if err := reconcile(dir, []string{"AGENTS.md"}, nil); err != nil {
		t.Fatalf("ReconcileHiddenPaths(hide) = %v, want nil", err)
	}
	mustGit(t, dir, "config", "filter.refuse.clean", "cat")
	mustGit(t, dir, "config", "filter.refuse.smudge", "false")
	mustGit(t, dir, "config", "filter.refuse.required", "true")

	err := reconcile(dir, nil, nil)

	if err == nil {
		t.Error("ReconcileHiddenPaths(empty) = nil, want the failed checkout")
	}
	if got, want := skipWorktreeBits(t, dir), []string{"AGENTS.md", "src/AGENTS.md"}; !slices.Equal(got, want) {
		t.Errorf("skip-worktree bits = %q, want %q", got, want)
	}
	if got := mustGit(t, dir, "status", "--porcelain"); got != "" {
		t.Errorf("git status --porcelain = %q, want none", got)
	}
}

func TestReconcileHiddenPaths_SSHLaunchCarriesNoPreamble(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake ssh is a shell script")
	}

	binDir := t.TempDir()
	argsFile := filepath.Join(t.TempDir(), "args")
	script := "#!/bin/sh\nprintf '%s\\0' \"$@\" > '" + argsFile + "'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(binDir, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatalf("WriteFile(fake ssh): %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	workspace := t.TempDir()

	err := ReconcileHiddenPaths(context.Background(), HiddenPathsParams{
		Path:                  workspace,
		Patterns:              []string{"AGENTS.md"},
		SSHHost:               "worker.example",
		StrictHostKeyChecking: "no",
		TimeoutMS:             30_000,
	})

	if !errors.Is(err, ErrNotGitWorkTree) {
		t.Fatalf("ReconcileHiddenPaths(ssh, exit 1) = %v, want ErrNotGitWorkTree", err)
	}
	want := sshutil.BuildSSHLaunch("worker.example", workspace, "find", []string{"./.git", "-maxdepth", "0", "-type", "l", "-print"},
		sshutil.SSHOptions{StrictHostKeyChecking: "no"}).Args
	got := strings.Split(strings.TrimSuffix(string(mustReadFile(t, argsFile)), "\x00"), "\x00")
	if !slices.Equal(got, want) {
		t.Errorf("ssh args = %q, want %q", got, want)
	}
}

func TestReconcileHiddenPaths_SymlinkToRegularFileAncestorKeepsOwnership(t *testing.T) {
	t.Parallel()

	dir := newCommittedRepo(t)
	writeRepoFile(t, dir, "src/deep/AGENTS.md", "deep agents\n")
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-q", "-m", "deep")
	if err := reconcile(dir, []string{"AGENTS.md"}, nil); err != nil {
		t.Fatalf("ReconcileHiddenPaths(hide) = %v, want nil", err)
	}
	target := filepath.Join(t.TempDir(), "regular")
	writeRepoFile(t, filepath.Dir(target), "regular", "outside\n")
	if err := os.RemoveAll(filepath.Join(dir, "src")); err != nil {
		t.Fatalf("RemoveAll(src): %v", err)
	}
	mustSymlink(t, target, filepath.Join(dir, "src"))

	err := reconcile(dir, []string{"AGENTS.md"}, nil)

	if err != nil {
		t.Errorf("ReconcileHiddenPaths(%q) = %v, want nil", dir, err)
	}
	if got := mustReadFile(t, target); string(got) != "outside\n" {
		t.Errorf("symlink target = %q, want unchanged", got)
	}
	if got := markerPaths(t, dir); !slices.Contains(got, "src/deep/AGENTS.md") {
		t.Errorf("marker paths = %q, want src/deep/AGENTS.md kept", got)
	}
}

func TestReconcileHiddenPaths_OwnedPathBecomesDirectoryKeepsChildBit(t *testing.T) {
	t.Parallel()

	dir := newCommittedRepo(t)
	if err := reconcile(dir, []string{"AGENTS.md"}, nil); err != nil {
		t.Fatalf("ReconcileHiddenPaths(hide) = %v, want nil", err)
	}
	mustGit(t, dir, "update-index", "--force-remove", "AGENTS.md")
	writeRepoFile(t, dir, "AGENTS.md/child.md", "committed\n")
	mustGit(t, dir, "add", "AGENTS.md/child.md")
	mustGit(t, dir, "update-index", "--skip-worktree", "AGENTS.md/child.md")
	writeRepoFile(t, dir, "AGENTS.md/child.md", "local\n")

	err := reconcile(dir, nil, nil)

	if err != nil {
		t.Errorf("ReconcileHiddenPaths(%q, empty) = %v, want nil", dir, err)
	}
	if got := skipWorktreeBits(t, dir); !slices.Contains(got, "AGENTS.md/child.md") {
		t.Errorf("skip-worktree bits = %q, want AGENTS.md/child.md kept", got)
	}
	if got := mustReadFile(t, filepath.Join(dir, "AGENTS.md", "child.md")); string(got) != "local\n" {
		t.Errorf("child.md = %q, want %q", got, "local\n")
	}
}

func TestReconcileHiddenPaths_SymlinkedGitDirIsRefused(t *testing.T) {
	t.Parallel()

	other := newCommittedRepo(t)
	dir := t.TempDir()
	mustSymlink(t, filepath.Join(other, ".git"), filepath.Join(dir, ".git"))

	err := reconcile(dir, []string{"AGENTS.md"}, nil)

	if err == nil {
		t.Errorf("ReconcileHiddenPaths(%q) = nil, want an error for the symlinked .git", dir)
	}
	if got := skipWorktreeBits(t, other); len(got) != 0 {
		t.Errorf("skip-worktree bits in the other repository = %q, want none", got)
	}
}
