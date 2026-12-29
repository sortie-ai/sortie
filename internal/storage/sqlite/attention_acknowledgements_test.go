package sqlite

import (
	"context"
	"maps"
	"reflect"
	"slices"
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
		{ItemID: "464f9ff8ea54c4c6cfb43af394234d57", AcknowledgedAt: time.Date(2026, 2, 24, 20, 13, 5, 0, time.UTC), Attribution: storage.Attribution{Actor: "operator-1"}},
		{ItemID: "0b8e1c52a7d94f3e8a61c9d27f4b5e30", AcknowledgedAt: time.Date(2026, 2, 24, 21, 0, 0, 0, time.UTC), Attribution: storage.Attribution{Actor: "operator-2"}},
		{
			ItemID:         "9c3d7a10e5b84f26b1a0d8e47c2f6a95",
			AcknowledgedAt: time.Date(2026, 2, 25, 8, 30, 0, 0, time.UTC),
			Attribution:    storage.Attribution{Actor: "operator-1", OnBehalfOf: "hub-user-7"},
		},
	}
	for _, ack := range saved {
		event := storage.AuditEvent{At: ack.AcknowledgedAt, Attribution: ack.Attribution, Action: storage.AuditAttentionAcknowledged}
		if err := s.SaveAttentionAcknowledgement(ctx, ack, event); err != nil {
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

func TestOperatorWritesRefuseEventWithoutActor(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 2, 24, 20, 13, 5, 0, time.UTC)
	tests := []struct {
		name  string
		write func(ctx context.Context, s *Store, e storage.AuditEvent) error
	}{
		{name: "SaveAttentionAcknowledgement", write: func(ctx context.Context, s *Store, e storage.AuditEvent) error {
			ack := storage.AttentionAcknowledgement{ItemID: "464f9ff8ea54c4c6cfb43af394234d57", AcknowledgedAt: at,
				Attribution: storage.Attribution{Actor: "operator-1"}}
			return s.SaveAttentionAcknowledgement(ctx, ack, e)
		}},
		{name: "SaveRequestedRetry", write: func(ctx context.Context, s *Store, e storage.AuditEvent) error {
			return s.SaveRequestedRetry(ctx, storage.RetryEntry{IssueID: "10001", Identifier: "PROJ-1", Attempt: 1}, e)
		}},
		{name: "RecordRequest", write: func(ctx context.Context, s *Store, e storage.AuditEvent) error {
			return s.RecordRequest(ctx, e)
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			s := mustOpenStore(t)

			err := tt.write(ctx, s, storage.AuditEvent{At: at, Action: storage.AuditRetryRequested})

			if err == nil {
				t.Errorf("%s(event without actor) = nil, want error", tt.name)
			}
			retries, err := s.LoadRetryEntries(ctx)
			if err != nil {
				t.Fatalf("LoadRetryEntries() = %v, want nil", err)
			}
			acks, events := listAcknowledgements(t, s), auditEvents(ctx, t, s)
			if len(acks) != 0 || len(retries) != 0 || len(events) != 0 {
				t.Errorf("after refused %s: acknowledgements = %v, retries = %v, events = %v, want none", tt.name, acks, retries, events)
			}
		})
	}
}

func TestOperatorWritesRollBackWhenEventFails(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := mustOpenStore(t)
	first := time.Date(2026, 2, 24, 20, 13, 5, 0, time.UTC)
	event := storage.AuditEvent{At: first, Attribution: storage.Attribution{Actor: "operator-1"}, Action: storage.AuditRetryRequested}
	saveRetry := func(issueID string, attempt int) error {
		return s.SaveRequestedRetry(ctx, storage.RetryEntry{IssueID: issueID, Identifier: "PROJ-1", Attempt: attempt}, event)
	}
	saveAck := func(itemID string, at time.Time) error {
		return s.SaveAttentionAcknowledgement(ctx, storage.AttentionAcknowledgement{ItemID: itemID, AcknowledgedAt: at}, event)
	}
	if err := saveRetry("10001", 1); err != nil {
		t.Fatalf("SaveRequestedRetry() = %v, want nil", err)
	}
	if err := saveAck("stored", first); err != nil {
		t.Fatalf("SaveAttentionAcknowledgement() = %v, want nil", err)
	}
	loadRetries := func() []storage.RetryEntry {
		retries, err := s.LoadRetryEntries(ctx)
		if err != nil {
			t.Fatalf("LoadRetryEntries() = %v, want nil", err)
		}
		return retries
	}
	retries, acks, events := loadRetries(), listAcknowledgements(t, s), auditEvents(ctx, t, s)
	// FAIL keeps what the transaction already wrote, so only a rollback undoes it.
	auditExec(ctx, t, s, `CREATE TRIGGER audit_refuse AFTER INSERT ON audit_events
		BEGIN SELECT RAISE(FAIL, 'audit insert refused'); END`)

	for name, err := range map[string]error{
		"new retry":               saveRetry("10002", 1),
		"changed retry":           saveRetry("10001", 2),
		"new acknowledgement":     saveAck("new", first),
		"changed acknowledgement": saveAck("stored", first.Add(time.Hour)),
	} {
		if err == nil {
			t.Errorf("%s with a failing audit insert = nil, want error", name)
		}
	}

	if got := loadRetries(); !reflect.DeepEqual(got, retries) {
		t.Errorf("retries after failed writes = %+v, want %+v", got, retries)
	}
	if got := listAcknowledgements(t, s); !maps.Equal(got, acks) {
		t.Errorf("acknowledgements after failed writes = %+v, want %+v", got, acks)
	}
	if got := auditEvents(ctx, t, s); !slices.Equal(got, events) {
		t.Errorf("audit events after failed writes = %+v, want %+v", got, events)
	}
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
