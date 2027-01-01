package orchestrator

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/sortie-ai/sortie/internal/logging"
	"github.com/sortie-ai/sortie/internal/storage"
)

// RetryNowStatus is what a request to run a scheduled retry now did.
type RetryNowStatus int

const (
	RetryNowDue       RetryNowStatus = iota + 1 // the retry was made due now
	RetryNowNotFound                            // no retry entry carries the identifier; nothing changed
	RetryNowDraining                            // shutdown began before the loop took the request; nothing changed
	RetryNowWithdrawn                           // the caller's context ended before the loop took the request; nothing changed
	RetryNowFailed                              // the store did not save the request; nothing changed
)

// RetryNowResult is the answer to a request to run a scheduled retry now.
// IssueID, Identifier, DisplayID, and Attempt are set only with RetryNowDue.
type RetryNowResult struct {
	Status     RetryNowStatus
	IssueID    string
	Identifier string
	DisplayID  string
	Attempt    int
}

// RetryNowFunc returns a function that makes the scheduled retry of the
// issue with the given identifier due now on behalf of by. The function is
// safe for concurrent use and returns once the event loop has taken the
// request, ctx has ended, or shutdown has begun.
func (o *Orchestrator) RetryNowFunc() func(ctx context.Context, identifier string, by Caller) RetryNowResult {
	return func(ctx context.Context, identifier string, by Caller) RetryNowResult {
		var result RetryNowResult
		switch o.runOnLoop(ctx, func(loopCtx context.Context) {
			result = o.retryNowOnLoop(loopCtx, identifier, by)
		}) {
		case loopRan:
			return result
		case loopDraining:
			return RetryNowResult{Status: RetryNowDraining}
		default:
			return RetryNowResult{Status: RetryNowWithdrawn}
		}
	}
}

// retryNowOnLoop re-arms the retry of the issue with the given identifier in
// place with a zero delay, after the store saved the request. A failed save
// changes nothing. Must run on the event loop.
func (o *Orchestrator) retryNowOnLoop(ctx context.Context, identifier string, by Caller) RetryNowResult {
	var issueID string
	var entry *RetryEntry
	for id, e := range o.state.RetryAttempts {
		if e.Identifier == identifier {
			issueID, entry = id, e
			break
		}
	}
	if entry == nil {
		return RetryNowResult{Status: RetryNowNotFound}
	}

	due := RetryNowResult{
		Status:     RetryNowDue,
		IssueID:    issueID,
		Identifier: entry.Identifier,
		DisplayID:  entry.DisplayID,
		Attempt:    entry.Attempt,
	}
	if entry.dueBeforeRequestMS != 0 {
		// A fire that a full channel dropped is not lost.
		o.armRetryTimerNow(issueID, entry)
		return due
	}

	now := time.Now()
	log := logging.WithPrincipal(logging.WithIssue(o.logger, issueID, entry.Identifier), by.PrincipalID, by.AuthMethod)
	if err := o.recordRetryRequest(ctx, entry, now, by); err != nil {
		log.Error("failed to record retry request", slog.Any("error", err))
		return RetryNowResult{Status: RetryNowFailed}
	}

	replaced := entry.DueAtMS
	entry.dueBeforeRequestMS = replaced
	o.makeRetryDueNow(issueID, entry, now)
	log.Info("retry made due on request",
		slog.Int("attempt", entry.Attempt),
		slog.Int64("replaced_due_at_ms", replaced),
	)
	o.notifyObservers()

	return due
}

// recordRetryRequest commits the audit event of a request to run entry at
// now, together with the entry's row when a row holds its schedule.
func (o *Orchestrator) recordRetryRequest(ctx context.Context, entry *RetryEntry, now time.Time, by Caller) error {
	objectID := cmp.Or(entry.DisplayID, entry.Identifier)
	if isKnownReactionKind(entry.ReactionKind) {
		return o.store.RecordRequest(ctx, operatorEvent(storage.AuditRetryRequested, objectID, entry.ReactionKind, now, by))
	}
	row := retryEntryRow(entry)
	row.DueAtMs = now.UnixMilli()
	return o.store.SaveRequestedRetry(ctx, row, operatorEvent(storage.AuditRetryRequested, objectID, "", now, by))
}

// makeRetryDueNow re-arms entry in place as due at now, in memory only, and
// has it keep a slot, rather than wait for one, until it fires. A rebuilt entry would lose the
// runtime-only fields the fire reads, and the fire must find the entry a timer
// firing at its due time finds, so the schedule is not rebuilt. Must run on the
// event loop.
func (o *Orchestrator) makeRetryDueNow(issueID string, entry *RetryEntry, now time.Time) {
	entry.scheduledAt = now
	entry.scheduledDelayMS = 0
	entry.DueAtMS = now.UnixMilli()
	entry.keepsSlot = true
	entry.waitsForCapacity = false
	o.armRetryTimerNow(issueID, entry)
}

// armRetryTimerNow replaces the timer of entry with one that fires at once.
// The fire is dropped as stale unless the entry is already due.
func (o *Orchestrator) armRetryTimerNow(issueID string, entry *RetryEntry) {
	if entry.TimerHandle != nil {
		entry.TimerHandle.Stop()
	}
	entry.TimerHandle = time.AfterFunc(0, func() { o.onRetryFire(issueID) })
}

// keptSlots counts the slots kept for the retries that are about to fire. A
// retry counts against the state a capacity shortage read for it, else against
// the state of its issue identity.
func keptSlots(state *State) slotCount {
	var kept slotCount
	for _, entry := range state.RetryAttempts {
		if entry.keepsSlot {
			kept.add(cmp.Or(entry.capacityState, entry.IssueIdentity.State))
		}
	}
	return kept
}

// wakeCapacityWaitingRetries makes due now the retries that found no free
// slot or SSH host, earliest due first, so a freed slot is not left idle until
// their next recheck. It gives out only the slots free beyond the running
// sessions and the kept slots, globally and per state. A woken retry that
// still finds no capacity is re-armed for its recheck again, keeping its
// attempt. Must run on the event loop.
func (o *Orchestrator) wakeCapacityWaitingRetries(ctx context.Context) {
	taken := keptSlots(o.state)
	var waiting []*RetryEntry
	for _, entry := range o.state.RetryAttempts {
		if entry.waitsForCapacity {
			waiting = append(waiting, entry)
		}
	}
	slices.SortFunc(waiting, func(a, b *RetryEntry) int {
		if c := cmp.Compare(a.DueAtMS, b.DueAtMS); c != 0 {
			return c
		}
		return strings.Compare(a.IssueID, b.IssueID)
	})
	for _, entry := range waiting {
		if !hasSlotBeyond(o.state, taken, entry.capacityState) {
			continue
		}
		taken.add(entry.capacityState)
		log := logging.WithIssue(o.logger, entry.IssueID, entry.Identifier)
		o.makeRetryDueNow(entry.IssueID, entry, time.Now())
		if !isKnownReactionKind(entry.ReactionKind) {
			persistRetryEntry(ctx, log, o.store, o.state, entry.IssueID)
		}
		log.Debug("capacity freed, retry made due",
			slog.Int("attempt", entry.Attempt),
		)
	}
}
