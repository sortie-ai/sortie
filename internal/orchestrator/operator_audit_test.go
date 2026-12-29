package orchestrator

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/storage/sqlite"
)

var operator = Caller{PrincipalID: "alice"}

type operatorAction struct {
	name                             string
	request                          func(*Orchestrator) int
	done, repeated, failed           int
	action, wantObjectID, wantDetail string
}

func operatorActions() []operatorAction {
	acknowledge := func(kind string) func(*Orchestrator) int {
		return func(o *Orchestrator) int {
			var itemID string
			for _, cause := range AttentionCauses(RuntimeSnapshot(o.state, time.Now()), &SnapshotHealth{}) {
				if cause.Kind == kind {
					itemID = cause.ID
				}
			}
			return int(o.acknowledgeOnLoop(context.Background(), itemID, operator).Status)
		}
	}
	retry := func(identifier string) func(*Orchestrator) int {
		return func(o *Orchestrator) int {
			return int(o.retryNowOnLoop(context.Background(), identifier, operator).Status)
		}
	}
	check := func(o *Orchestrator) int {
		return int(o.checkNowOnLoop(context.Background(), "CI-1", ReactionKindCI, time.Now().UTC(), operator).Status)
	}
	recorded, already, unsaved := int(AcknowledgeRecorded), int(AcknowledgeAlready), int(AcknowledgeFailed)
	due, failed := int(RetryNowDue), int(RetryNowFailed)
	return []operatorAction{
		{"parked item acknowledged", acknowledge(AttentionKindParked), recorded, already, unsaved, storage.AuditAttentionAcknowledged, "repo#1", AttentionKindParked},
		{"escalated reaction acknowledged", acknowledge(AttentionKindReactionEscalated), recorded, already, unsaved, storage.AuditAttentionAcknowledged, "repo#3", ReactionKindCI},
		{"retry run", retry("RETRY-1"), due, due, failed, storage.AuditRetryRequested, "repo#2", ""},
		{"reaction retry run", retry("FIX-1"), due, due, failed, storage.AuditRetryRequested, "FIX-1", ReactionKindCI},
		{"reaction check", check, int(CheckNowDue), int(CheckNowDue), int(CheckNowFailed), storage.AuditReactionCheckRequested, "repo#3", ReactionKindCI},
	}
}

func operatorOrchestrator(store *stubStore) *Orchestrator {
	later := time.Now().Add(time.Hour)
	state := NewState(60000, 10, 0, nil, AgentTotals{})
	state.Parked["iss-parked"] = &ParkedEntry{Identifier: "PARK-1", DisplayID: "repo#1", Reason: "agent_blocked", ParkedAt: later}
	state.RetryAttempts["iss-retry"] = &RetryEntry{IssueID: "iss-retry", Identifier: "RETRY-1", DisplayID: "repo#2", DueAtMS: later.UnixMilli()}
	state.RetryAttempts["iss-fix"] = &RetryEntry{IssueID: "iss-fix", Identifier: "FIX-1", ReactionKind: ReactionKindCI, DueAtMS: later.UnixMilli()}
	pending := newPendingEntry("iss-ci", "CI-1", "feature/fix", 1)
	pending.DisplayID, pending.PendingRetryAt, pending.EscalatedAt = "repo#3", later, later
	state.PendingReactions[ReactionKey("iss-ci", ReactionKindCI)] = pending
	return budgetOrchestrator(state, budgetTickConfig(0), store, &candidateTrackerAdapter{mockTrackerAdapter: &mockTrackerAdapter{}})
}

func TestOperatorActionsCommitOneEvent(t *testing.T) {
	t.Parallel()

	for _, tt := range operatorActions() {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			store := &stubStore{}
			o := operatorOrchestrator(store)

			first, second := tt.request(o), tt.request(o)

			if first != tt.done || second != tt.repeated {
				t.Errorf("statuses of two requests = %d, %d, want %d, %d", first, second, tt.done, tt.repeated)
			}
			if len(store.events) != 1 {
				t.Fatalf("events after two requests = %+v, want exactly one", store.events)
			}
			got := store.events[0]
			want := storage.AuditEvent{At: got.At, Attribution: storage.Attribution{Actor: operator.PrincipalID}, Action: tt.action, ObjectID: tt.wantObjectID, Detail: tt.wantDetail}
			if got.At.IsZero() || got != want {
				t.Errorf("event = %+v, want %+v with a time", got, want)
			}
			if tt.action == storage.AuditRetryRequested && tt.wantDetail == "" {
				rearmed := o.state.RetryAttempts["iss-retry"].DueAtMS
				if len(store.savedRetries) != 1 || store.savedRetries[0].DueAtMs != rearmed {
					t.Errorf("saved retry rows = %+v, want one with DueAtMs %d", store.savedRetries, rearmed)
				}
			}
		})
	}
}

func TestOperatorActionsFailedCommitChangesNothing(t *testing.T) {
	t.Parallel()

	scheduleOf := func(s *State) string {
		retry, fix := s.RetryAttempts["iss-retry"], s.RetryAttempts["iss-fix"]
		pending := s.PendingReactions[ReactionKey("iss-ci", ReactionKindCI)]
		return fmt.Sprint(retry.DueAtMS, retry.dueBeforeRequestMS, fix.DueAtMS, fix.dueBeforeRequestMS,
			pending.PendingRetryAt, pending.dueBeforeRequest, len(s.AttentionAcknowledgements))
	}

	for _, tt := range operatorActions() {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			down := errors.New("disk full")
			store := &stubStore{saveAcknowledgementErr: down, requestErr: down}
			o := operatorOrchestrator(store)
			before := scheduleOf(o.state)

			if got := tt.request(o); got != tt.failed {
				t.Errorf("status with a failing store = %d, want %d", got, tt.failed)
			}
			if after := scheduleOf(o.state); after != before {
				t.Errorf("schedule and acknowledgements after a failed commit = %s, want %s", after, before)
			}

			store.saveAcknowledgementErr, store.requestErr = nil, nil
			if got := tt.request(o); got != tt.done || len(store.events) != 1 {
				t.Errorf("request after recovery = status %d with %d events, want status %d with 1", got, len(store.events), tt.done)
			}
		})
	}
}

func TestRetryRunEventOutlivesRetryEntry(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "sortie.db")
	store, openErr := sqlite.Open(ctx, path)
	db, dbErr := sql.Open("sqlite", path)
	if err := errors.Join(openErr, dbErr); err != nil {
		t.Fatalf("opening %q: %v", path, err)
	}
	t.Cleanup(func() { _ = errors.Join(db.Close(), store.Close()) })
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	o := operatorOrchestrator(&stubStore{})
	o.store = store

	unknown := o.retryNowOnLoop(ctx, "NOPE-1", operator).Status
	known := o.retryNowOnLoop(ctx, "RETRY-1", operator).Status
	if unknown != RetryNowNotFound || known != RetryNowDue {
		t.Fatalf("retryNowOnLoop statuses = %d, %d, want %d, %d", unknown, known, RetryNowNotFound, RetryNowDue)
	}
	if err := store.DeleteRetryEntry(ctx, "iss-retry"); err != nil {
		t.Fatalf("DeleteRetryEntry: %v", err)
	}

	var events int
	var action, actor, objectID string
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*), MAX(action), MAX(actor), MAX(object_id) FROM audit_events`).Scan(&events, &action, &actor, &objectID); err != nil {
		t.Fatalf("reading audit_events: %v", err)
	}
	if events != 1 || action != storage.AuditRetryRequested || actor != operator.PrincipalID || objectID != "repo#2" {
		t.Errorf("audit_events = %d rows, action %q, actor %q, object %q, want 1 row, %q, %q, %q",
			events, action, actor, objectID, storage.AuditRetryRequested, operator.PrincipalID, "repo#2")
	}
}
