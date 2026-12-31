package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"

	"github.com/sortie-ai/sortie/internal/storage/sqlite"
)

// openStore opens the database at path for writing, applies every pending
// migration, and warns when every local account may read its files. On failure
// it logs the failed step, closes what it opened, and returns nil and false.
// The caller closes a returned store.
func openStore(ctx context.Context, path string, logger *slog.Logger) (*sqlite.Store, bool) {
	store, err := sqlite.Open(ctx, path)
	if err != nil {
		logger.Error("failed to open database", slog.Any("error", err))
		return nil, false
	}
	if err := store.Migrate(ctx); err != nil {
		logger.Error("failed to migrate database", slog.Any("error", err))
		store.Close() //nolint:errcheck,gosec // best-effort cleanup after a failed start
		return nil, false
	}
	// The mode is left as it is, because another account may rely on it.
	if files := sqlite.ExposedFiles(path); len(files) > 0 {
		logger.Warn("database file mode lets other local accounts read it; restrict it with chmod 600 unless another account runs sortie stats",
			slog.Any("files", files))
	}
	return store, true
}

// databaseRefusal says why the database at file cannot be opened, with no
// command prefix. effect states what the failed command left undone.
func databaseRefusal(file, effect string, cause error) string {
	switch {
	case errors.Is(cause, fs.ErrNotExist):
		return fmt.Sprintf("there is no database at %s%s. Start Sortie once to create it.", file, effect)
	case errors.Is(cause, fs.ErrPermission):
		return fmt.Sprintf("no permission to read %s%s. Run this command as the account that runs Sortie, or as root.", file, effect)
	default:
		return fmt.Sprintf("could not open the database at %s%s: %s", file, effect, cause)
	}
}

// openStoreReadOnly opens an existing database for reading only and never
// migrates it, so a process that only reads cannot change the schema.
func openStoreReadOnly(ctx context.Context, path string) (*sqlite.Store, error) {
	return sqlite.OpenReadOnly(ctx, path)
}
