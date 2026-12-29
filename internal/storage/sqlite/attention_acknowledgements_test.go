package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/storage"
)

func listAcknowledgements(t *testing.T, s *Store) map[string]storage.AttentionAcknowledgement {
	t.Helper()
	rows, err := s.ListAttentionAcknowledgements(context.Background())
	if err != nil {
		t.Fatalf("ListAttentionAcknowledgements: %v", err)
	}
	byID := make(map[string]storage.AttentionAcknowledgement, len(rows))
	for _, row := range rows {
		byID[row.ItemID] = row
	}
	return byID
}

func assertAcknowledgement(t *testing.T, got map[string]storage.AttentionAcknowledgement, want storage.AttentionAcknowledgement) {
	t.Helper()
	row, ok := got[want.ItemID]
	if !ok || !row.AcknowledgedAt.Equal(want.AcknowledgedAt) || row.Attribution != want.Attribution {
		t.Errorf("ListAttentionAcknowledgements()[%q] = %+v, want %+v", want.ItemID, row, want)
	}
}

func TestAttentionAcknowledgementRoundTrip(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := mustOpenStore(t)
	saved := []storage.AttentionAcknowledgement{
		{ItemID: "464f9ff8ea54c4c6cfb43af394234d57", AcknowledgedAt: time.Date(2026, 2, 24, 20, 13, 5, 0, time.UTC)},
		{ItemID: "0b8e1c52a7d94f3e8a61c9d27f4b5e30", AcknowledgedAt: time.Date(2026, 2, 24, 21, 0, 0, 0, time.UTC)},
		{
			ItemID:         "9c3d7a10e5b84f26b1a0d8e47c2f6a95",
			AcknowledgedAt: time.Date(2026, 2, 25, 8, 30, 0, 0, time.UTC),
			Attribution:    storage.Attribution{Actor: "operator-1", OnBehalfOf: "hub-user-7"},
		},
	}
	for _, ack := range saved {
		if err := s.SaveAttentionAcknowledgement(ctx, ack); err != nil {
			t.Fatalf("SaveAttentionAcknowledgement(%q): %v", ack.ItemID, err)
		}
	}

	got := listAcknowledgements(t, s)

	if len(got) != len(saved) {
		t.Fatalf("ListAttentionAcknowledgements() returned %d rows, want %d", len(got), len(saved))
	}
	for _, want := range saved {
		assertAcknowledgement(t, got, want)
	}

	if err := s.DeleteAttentionAcknowledgements(ctx, []string{
		"464f9ff8ea54c4c6cfb43af394234d57",
		"0b8e1c52a7d94f3e8a61c9d27f4b5e30",
	}); err != nil {
		t.Fatalf("DeleteAttentionAcknowledgements: %v", err)
	}

	got = listAcknowledgements(t, s)

	if len(got) != 1 {
		t.Fatalf("ListAttentionAcknowledgements() after delete = %v, want only %q", got, saved[2].ItemID)
	}
	assertAcknowledgement(t, got, saved[2])
}

func TestAttentionAcknowledgementSurvivesUpgrade(t *testing.T) {
	t.Parallel()

	s := openTestStore(t)
	migrateToVersion(t, s, schemaVersionV1330)
	want := storage.AttentionAcknowledgement{
		ItemID:         "464f9ff8ea54c4c6cfb43af394234d57",
		AcknowledgedAt: time.Date(2026, 2, 24, 20, 13, 5, 123456789, time.UTC),
	}
	if _, err := s.db.ExecContext(context.Background(),
		"INSERT INTO attention_acknowledgements (item_id, acknowledged_at) VALUES (?, ?)",
		want.ItemID, "2026-02-24T20:13:05.123456789Z",
	); err != nil {
		t.Fatalf("insert acknowledgement of an earlier release: %v", err)
	}

	migrateOrFatal(t, s)

	assertAcknowledgement(t, listAcknowledgements(t, s), want)
}
