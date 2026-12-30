package hostaccess

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sortie-ai/sortie/internal/waittest"
)

const helperRole = "SORTIE_HOSTACCESS_HELPER"

func TestMain(m *testing.M) {
	switch os.Getenv(helperRole) {
	case "owner":
		ownAndStartChild()
	case "child":
		_, _ = io.Copy(os.Stdout, os.Stdin)
	default:
		os.Exit(m.Run())
	}
	os.Exit(0)
}

func ownAndStartChild() {
	owned, err := Own(context.Background(), databaseName, &Holder{PID: os.Getpid()}, 0, nil)
	if err != nil {
		fmt.Println(err)
		return
	}
	child := exec.Command(os.Args[0])
	child.Env = append(os.Environ(), helperRole+"=child")
	child.Stdin, child.Stdout = os.Stdin, os.Stdout
	if err := child.Start(); err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(child.Process.Pid)
	_ = child.Wait()
	owned.Release()
}

func mustPipe(t *testing.T) (r, w *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("Pipe: %v", err)
	}
	t.Cleanup(func() {
		_ = r.Close()
		_ = w.Close()
	})
	return r, w
}

func testOwnAfterHolderIsKilled(t *testing.T) {
	t.Helper()
	databaseFile := databaseIn(t, t.TempDir())
	stdin, toChild := mustPipe(t)
	fromHelpers, stdout := mustPipe(t)

	// The pipes are not those of exec, because Wait would close them under the
	// child, which outlives the owner.
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("Executable: %v", err)
	}
	owner := exec.Command(self)
	owner.Dir = filepath.Dir(databaseFile)
	owner.Env = append(os.Environ(), helperRole+"=owner")
	owner.Stdin, owner.Stdout, owner.Stderr = stdin, stdout, os.Stderr
	if err := owner.Start(); err != nil {
		t.Fatalf("start the owner: %v", err)
	}
	t.Cleanup(func() {
		_ = toChild.Close()
		_ = owner.Process.Kill()
		_ = owner.Wait()
	})
	_ = stdin.Close()
	_ = stdout.Close()

	lines := make(chan string)
	go func() {
		defer close(lines)
		for scanner := bufio.NewScanner(fromHelpers); scanner.Scan(); {
			lines <- scanner.Text()
		}
	}()

	said := waittest.Receive(t, lines, "the owner starts its child")
	childPID, err := strconv.Atoi(said)
	if err != nil {
		t.Fatalf("owner said %q, want the process ID of its child", said)
	}
	child, err := os.FindProcess(childPID)
	if err != nil {
		t.Fatalf("FindProcess(%d): %v", childPID, err)
	}
	t.Cleanup(func() {
		_ = child.Kill()
		waittest.Receive(t, lines, "the child ends")
	})

	var held *HeldError
	if _, err := Own(t.Context(), databaseFile, nil, 0, nil); !errors.As(err, &held) {
		t.Fatalf("Own(owned by another process) error = %v, want *HeldError", err)
	}
	if held.Holder == nil || held.Holder.PID != owner.Process.Pid {
		t.Fatalf("HeldError.Holder = %+v, want process %d", held.Holder, owner.Process.Pid)
	}

	if err := owner.Process.Kill(); err != nil {
		t.Fatalf("kill the owner: %v", err)
	}
	_ = owner.Wait()
	owned, err := Own(t.Context(), databaseFile, nil, waittest.HangGuard, nil)
	if err != nil {
		t.Fatalf("Own(owner killed, its child running) = %v, want nil", err)
	}
	t.Cleanup(owned.Release)

	if line, err := os.ReadFile(LockPath(databaseFile)); err != nil || len(line) != 0 {
		t.Errorf("lock file after the next owner = %q, %v, want empty", line, err)
	}
	if _, err := io.WriteString(toChild, "alive\n"); err != nil {
		t.Fatalf("write to the child: %v", err)
	}
	if got := waittest.Receive(t, lines, "the child answers"); got != "alive" {
		t.Errorf("child answered %q, want %q", got, "alive")
	}
}

func TestOwnAfterHolderIsKilled(t *testing.T) {
	t.Parallel()

	testOwnAfterHolderIsKilled(t)
}

func TestOwnWaitsForHolder(t *testing.T) {
	t.Parallel()

	const wait = 5 * time.Second
	tests := []struct {
		name         string
		releaseAfter time.Duration // zero keeps the lock
		wantHeld     bool
	}{
		{"released during the wait", wait - time.Second, false},
		{"held throughout", 0, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			databaseFile := databaseIn(t, t.TempDir())
			holder := Holder{TrackerKind: "github", Project: "acme/shop", WorkflowPath: "/w/shop.md", PID: 4121, Host: "ana-laptop"}

			synctest.Test(t, func(t *testing.T) {
				first, err := Own(t.Context(), databaseFile, &holder, 0, nil)
				if err != nil {
					t.Fatalf("Own(free store) = %v, want nil", err)
				}
				if tt.releaseAfter > 0 {
					time.AfterFunc(tt.releaseAfter, first.Release)
				} else {
					defer first.Release()
				}
				start := time.Now()

				second, err := Own(t.Context(), databaseFile, nil, wait, nil)

				if !tt.wantHeld {
					if err != nil {
						t.Fatalf("Own(released after %v) = %v, want nil", tt.releaseAfter, err)
					}
					second.Release()
					return
				}
				var held *HeldError
				if !errors.As(err, &held) {
					t.Fatalf("Own(held) error = %v, want *HeldError", err)
				}
				if held.Holder == nil || *held.Holder != holder {
					t.Errorf("HeldError.Holder = %+v, want %+v", held.Holder, holder)
				}
				if waited := time.Since(start); waited != wait {
					t.Errorf("Own(held) gave up after %v, want %v", waited, wait)
				}
			})
		})
	}
}
