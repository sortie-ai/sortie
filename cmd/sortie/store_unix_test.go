//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestOpenStoreWarnsOnReadableDatabase(t *testing.T) {
	t.Parallel()

	// openStore names the resolved file, and the temporary directory can be a link.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	path := filepath.Join(dir, "sortie.db")
	store, ok := openStore(t.Context(), path, slog.New(slog.DiscardHandler))
	if !ok {
		t.Fatalf("openStore(%q) on a new database failed", path)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("Chmod(%q): %v", path, err)
	}
	var logs bytes.Buffer

	store, ok = openStore(t.Context(), path, slog.New(slog.NewJSONHandler(&logs, nil)))

	if !ok {
		t.Fatalf("openStore(%q) failed, log: %s", path, logs.String())
	}
	t.Cleanup(func() { _ = store.Close() })
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat(%q): %v", path, err)
	}
	if got := info.Mode().Perm(); got != 0o644 {
		t.Errorf("openStore(%q) left mode %o, want 644", path, got)
	}
	var warned [][]string
	for dec := json.NewDecoder(&logs); ; {
		var record struct {
			Level string   `json:"level"`
			Files []string `json:"files"`
		}
		if err := dec.Decode(&record); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatalf("decoding log record: %v", err)
		}
		if record.Level == slog.LevelWarn.String() {
			warned = append(warned, record.Files)
		}
	}
	if len(warned) != 1 || !slices.Contains(warned[0], path) {
		t.Errorf("openStore(%q) warned with files %q, want one record that names the path", path, warned)
	}
}
