package render_test

import (
	"bytes"
	"flag"
	"os"
	"testing"

	"github.com/sortie-ai/sortie/internal/notify/render"
)

var updateContract = flag.Bool("update", false, "rewrite the generated notification template contract files")

func TestNotificationContract(t *testing.T) {
	t.Parallel()

	listing, err := render.ListingJSON()
	if err != nil {
		t.Fatalf("ListingJSON() = %v, want nil", err)
	}

	files := map[string][]byte{
		"../../../docs/notification-templates.json": listing,
		"../../../docs/notification-templates.md":   render.ReferencePage(),
	}
	for path, want := range files {
		if *updateContract {
			if err := os.WriteFile(path, want, 0o644); err != nil {
				t.Fatalf("WriteFile(%q) = %v, want nil", path, err)
			}
			continue
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s is stale: run go test ./internal/notify/render -run TestNotificationContract -update", path)
		}
	}
}
