package orchestrator

import (
	"context"
	"log/slog"
	"time"

	"github.com/sortie-ai/sortie/internal/logging"
	"github.com/sortie-ai/sortie/internal/storage"
)

// recordReactionActivity records activity for each kind in the pass lineage
// names. A nil store, or a lineage without a chain identifier or a dispatch
// time, names no pass, so nothing is written. A failed write is logged and
// the caller proceeds: the act it describes has already happened.
func recordReactionActivity(
	ctx context.Context,
	store storage.ReactionActivityStore,
	issueID string,
	lineage StageLineage,
	activity string,
	kinds []string,
	now time.Time,
	log *slog.Logger,
) {
	if store == nil || lineage.ChainID == "" || lineage.DispatchedAt.IsZero() || len(kinds) == 0 {
		return
	}
	if log == nil {
		log = slog.Default()
	}

	records := make([]storage.ReactionActivity, 0, len(kinds))
	for _, kind := range kinds {
		records = append(records, storage.ReactionActivity{
			IssueID:    issueID,
			ChainID:    lineage.ChainID,
			Kind:       kind,
			Activity:   activity,
			RecordedAt: now,
		})
	}
	if err := store.RecordReactionActivity(ctx, records); err != nil {
		log.Error("failed to record reaction activity",
			slog.String("activity", activity),
			slog.Any("error", err),
		)
	}
}

// scheduleReactionContinuation schedules params through [ScheduleRetry] and
// records one continuation of params.ReactionKind in the pass
// params.StageLineage names, logging through params.Logger. Every
// continuation a reconcile pass schedules goes through it.
//
// pending is the watch of a fix, or nil for a label command.
func scheduleReactionContinuation(
	ctx context.Context,
	state *State,
	store storage.ReactionActivityStore,
	params ScheduleRetryParams,
	onFire func(issueID string),
	now time.Time,
	pending *PendingReaction,
) {
	params.KeepsSlot = true
	ScheduleRetry(state, params, onFire)
	if pending != nil {
		pending.fixUnstarted = true
		pending.heldSince = time.Time{}
		state.QueuedWatches[ReactionKey(params.IssueID, params.ReactionKind)] = pending
	}
	recordReactionActivity(ctx, store, params.IssueID, params.StageLineage,
		storage.ReactionActivityContinuation, []string{params.ReactionKind}, now, params.Logger)
}

// forgetQueuedFix also gives back the try of a fix that never started.
func forgetQueuedFix(state *State, issueID, kind string) {
	key := ReactionKey(issueID, kind)
	watch, queued := state.QueuedWatches[key]
	if !queued {
		return
	}
	delete(state.QueuedWatches, key)
	if !watch.fixUnstarted {
		return
	}
	watch.fixUnstarted = false
	if state.ReactionAttempts[key] > 0 {
		state.ReactionAttempts[key]--
	}
}

func returnDroppedWatches(state *State, log *slog.Logger, now time.Time) {
	for key, watch := range state.QueuedWatches {
		if state.Running[watch.IssueID] != nil {
			continue
		}
		if retry := state.RetryAttempts[watch.IssueID]; retry != nil && retry.ReactionKind == watch.Kind {
			continue
		}
		forgetQueuedFix(state, watch.IssueID, watch.Kind)
		if _, watched := state.PendingReactions[key]; watched {
			continue
		}
		// A recorded head would make the rebase pass take the unchanged head
		// of a dropped fix for a person's push and restart the tries.
		watch.HeadRecordedAt = time.Time{}
		watch.WatchRestartedAt = now
		state.PendingReactions[key] = watch
		logging.WithIssue(log, watch.IssueID, watch.Identifier).Info("watch restored after queued fix was dropped",
			slog.String("reaction_kind", watch.Kind),
		)
	}
}

func releaseQueuedFixes(state *State, issueID string) {
	for _, kind := range fixKinds {
		key := ReactionKey(issueID, kind)
		if watch, queued := state.QueuedWatches[key]; queued {
			cancelReactionTriage(watch)
			delete(state.QueuedWatches, key)
		}
		delete(state.FixEnds, key)
	}
}
