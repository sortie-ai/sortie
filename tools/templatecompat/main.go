// Command templatecompat compares the notification template listing with its
// copy at the latest release tag and fails on an incompatible difference or a
// stale acknowledgement line.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/sortie-ai/sortie/internal/notify/render"
)

const listingPath = "docs/notification-templates.json"

var releaseTagRE = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

func main() {
	os.Exit(run(os.Stdout, os.Stderr))
}

func run(stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	found, err := compareWithLatestRelease(ctx, stdout, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "templatecompat: %s\n", err) //nolint:errcheck // stderr write failure is unrecoverable
		return 1
	}
	if found {
		return 1
	}
	return 0
}

// compareWithLatestRelease prints each finding to stdout and reports whether
// there was one.
func compareWithLatestRelease(ctx context.Context, stdout, stderr io.Writer) (bool, error) {
	root, err := repositoryRoot(ctx)
	if err != nil {
		return false, err
	}
	tag, err := latestReleaseTag(ctx, root)
	if err != nil {
		return false, err
	}
	oldData, listed, err := listingAtTag(ctx, root, tag)
	if err != nil {
		return false, err
	}
	if !listed {
		fmt.Fprintf(stderr, "%s holds no %s; nothing to compare\n", tag, listingPath) //nolint:errcheck // stderr write failure is unrecoverable
		return false, nil
	}
	fmt.Fprintf(stderr, "comparing %s with its copy at %s\n", listingPath, tag) //nolint:errcheck // stderr write failure is unrecoverable

	old, err := decodeListing(oldData)
	if err != nil {
		return false, fmt.Errorf("decode %s at %s: %w", listingPath, tag, err)
	}
	currentData, err := os.ReadFile(filepath.Join(root, listingPath)) //nolint:gosec // G304: a fixed path under the repository root
	if err != nil {
		return false, fmt.Errorf("read the working tree listing: %w", err)
	}
	current, err := decodeListing(currentData)
	if err != nil {
		return false, fmt.Errorf("decode %s: %w", listingPath, err)
	}
	acks, err := readAcknowledgements(filepath.Join(root, acknowledgementFile))
	if err != nil {
		return false, err
	}

	found := findings(compare(old, current), acks)
	for _, f := range found {
		fmt.Fprintln(stdout, f) //nolint:errcheck // stdout write failure is unrecoverable
	}
	return len(found) > 0, nil
}

func decodeListing(data []byte) (render.Listing, error) {
	var listing render.Listing
	err := json.Unmarshal(data, &listing)
	return listing, err
}

func readAcknowledgements(path string) ([]acknowledgement, error) {
	f, err := os.Open(path) //nolint:gosec // G304: a fixed path under the repository root
	if err != nil {
		return nil, fmt.Errorf("open the acknowledgement file: %w", err)
	}
	defer f.Close() //nolint:errcheck // read-only file
	acks, err := parseAcknowledgements(f)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", acknowledgementFile, err)
	}
	return acks, nil
}

func repositoryRoot(ctx context.Context) (string, error) {
	out, err := git(ctx, "", "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func latestReleaseTag(ctx context.Context, root string) (string, error) {
	out, err := git(ctx, root, "tag", "--list", "v*", "--sort=-version:refname")
	if err != nil {
		return "", err
	}
	for tag := range strings.SplitSeq(string(out), "\n") {
		if releaseTagRE.MatchString(tag) {
			return tag, nil
		}
	}
	return "", errors.New("this clone holds no release tag; git fetch --tags fetches them")
}

// listingAtTag returns the listing's content at tag and whether the tag
// holds one.
func listingAtTag(ctx context.Context, root, tag string) ([]byte, bool, error) {
	entry, err := git(ctx, root, "ls-tree", "--name-only", tag, "--", listingPath)
	if err != nil || len(bytes.TrimSpace(entry)) == 0 {
		return nil, false, err
	}
	out, err := git(ctx, root, "show", tag+":"+listingPath)
	return out, err == nil, err
}

func git(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // G204: the arguments are built from fixed strings and a release tag name
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
