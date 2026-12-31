package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/logging"
)

// labelReviewPendingBackoffBase is the floor for the label-review poll
// interval and, through it, for the per-tick deferral and fetch-error
// backoff delays. The exponential backoff itself is computed by
// [computeReactionPendingDelay]; this constant only bounds it from below.
const labelReviewPendingBackoffBase = 10 * time.Second

// labelReviewMarkLayout is a fixed-width RFC 3339 layout forcing all nine
// fractional-second digits. [time.RFC3339Nano] trims trailing zero
// fractional digits, which breaks lexical ordering between timestamps of
// differing precision; the zero placeholders keep marks lexically sortable
// in chronological order.
const labelReviewMarkLayout = "2006-01-02T15:04:05.000000000Z07:00"

// labelReviewMark formats a journal event as its opaque high-water-mark
// position: a fixed-width UTC timestamp joined to the entry id. Positions
// compare lexically by (At, ID).
func labelReviewMark(e domain.LabelEvent) string {
	return e.At.UTC().Format(labelReviewMarkLayout) + "|" + e.ID
}

// labelCommand is one command that a label on a managed pull request requests.
type labelCommand struct {
	kind           string
	configured     bool
	label          string
	pollIntervalMS int
	templateKey    string
	// read returns the fields of the kind's reaction data that a command
	// writes, and the builder of its template context.
	read func(kindData any) (mark, actor *string, context labelContext, ok bool)
}

type labelContext func(actor string, requestedAt time.Time) map[string]any

func labelCommands(params ReconcileParams) []labelCommand {
	return []labelCommand{
		{
			kind:           ReactionKindLabelReview,
			configured:     params.LabelReviewReactionConfigured,
			label:          params.LabelReviewConfig.ReviewLabel,
			pollIntervalMS: params.LabelReviewConfig.PollIntervalMS,
			templateKey:    "label_review",
			read: func(kindData any) (*string, *string, labelContext, bool) {
				data, ok := kindData.(*LabelReviewReactionData)
				if !ok {
					return nil, nil, nil, false
				}
				return &data.HighWaterMark, &data.LastActor, func(actor string, requestedAt time.Time) map[string]any {
					return buildLabelReviewMap(data, actor, requestedAt)
				}, true
			},
		},
		{
			kind:           ReactionKindLabelFix,
			configured:     params.LabelFixReactionConfigured,
			label:          params.LabelFixConfig.FixLabel,
			pollIntervalMS: params.LabelFixConfig.PollIntervalMS,
			templateKey:    "label_fix",
			read: func(kindData any) (*string, *string, labelContext, bool) {
				data, ok := kindData.(*LabelFixReactionData)
				if !ok {
					return nil, nil, nil, false
				}
				return &data.HighWaterMark, &data.LastActor, func(actor string, requestedAt time.Time) map[string]any {
					return buildLabelFixMap(data, actor, requestedAt)
				}, true
			},
		},
	}
}

// reconcileLabelCommands polls the label-event journal of each pending label
// command and dispatches at most one session per confirmed labeling gesture.
// The metrics parameter is for signature parity with the sibling passes.
func reconcileLabelCommands(state *State, params ReconcileParams, log *slog.Logger, ctx context.Context, _ domain.Metrics) {
	if params.SCMAdapter == nil {
		return
	}
	for _, cmd := range labelCommands(params) {
		if cmd.configured {
			reconcileLabelCommand(ctx, state, params, cmd, log)
		}
	}
}

func logLabelCommand(ctx context.Context, log *slog.Logger, level slog.Level, message string, attrs ...slog.Attr) {
	log.LogAttrs(ctx, level, message, attrs...) //nolint:sloglint // each message is a command kind joined to a constant
}

func reconcileLabelCommand(ctx context.Context, state *State, params ReconcileParams, cmd labelCommand, log *slog.Logger) {
	now := time.Now().UTC()
	if params.NowFunc != nil {
		now = params.NowFunc().UTC()
	}

	pollInterval := max(time.Duration(cmd.pollIntervalMS)*time.Millisecond, labelReviewPendingBackoffBase)

	for key, pending := range state.PendingReactions {
		if pending.Kind != cmd.kind {
			continue
		}
		delete(state.PendingReactions, key)

		highWaterMark, lastActor, templateContext, ok := cmd.read(pending.KindData)
		if !ok {
			logLabelCommand(ctx, log, slog.LevelError, "unexpected KindData type for "+cmd.kind+" reaction",
				slog.String("issue_id", pending.IssueID),
				slog.String("type", fmt.Sprintf("%T", pending.KindData)),
			)
			continue
		}
		pr := pullRequestOf(pending)

		entryLog := logging.WithIssue(log, pending.IssueID, pending.Identifier)

		// A human gesture stays actionable regardless of age, so these kinds
		// have no TTL and no drop-on-age branch.
		if reactionWaits(pending, now) {
			state.PendingReactions[key] = pending
			continue
		}

		readPullRequestURL(ctx, params.SCMAdapter, pending, entryLog)

		// The dispatched flag is not consulted for these kinds. The read error
		// is: at-most-once rests solely on the mark, and these kinds have no
		// turn cap to bound a duplicate, so when the mark cannot be read the
		// pass backs off rather than risk re-dispatching an already
		// acknowledged command with storedMark treated as empty.
		storedMark, _, fpErr := params.Store.GetReactionFingerprint(ctx, pending.IssueID, cmd.kind)
		if fpErr != nil {
			pending.PendingAttempts++
			delay := max(computeReactionPendingDelay(pending.PendingAttempts), pollInterval)
			pending.PendingRetryAt = now.Add(delay)
			requeueReaction(state, key, pending, waitBackoff)
			logLabelCommand(ctx, entryLog, slog.LevelWarn, cmd.kind+" fingerprint read failed, backing off without dispatch",
				slog.Int("pr_number", pr.Number),
				slog.Any("error", fpErr),
				slog.Int("pending_attempts", pending.PendingAttempts),
				slog.Int64("retry_after_ms", int64(delay/time.Millisecond)),
			)
			continue
		}

		events, err := params.SCMAdapter.ListLabelEvents(ctx, pr.Number, pr.Owner, pr.Repo)
		if err != nil {
			pending.PendingAttempts++
			delay := max(computeReactionPendingDelay(pending.PendingAttempts), pollInterval)
			pending.PendingRetryAt = now.Add(delay)
			requeueReaction(state, key, pending, waitBackoff)
			logLabelCommand(ctx, entryLog, slog.LevelWarn, cmd.kind+" journal fetch failed, retrying with backoff",
				slog.Int("pr_number", pr.Number),
				slog.Any("error", err),
				slog.Int("pending_attempts", pending.PendingAttempts),
				slog.Int64("retry_after_ms", int64(delay/time.Millisecond)),
			)
			continue
		}

		// An empty storedMark sorts before every real mark.
		var newEvents []domain.LabelEvent
		for _, e := range events {
			if labelReviewMark(e) > storedMark {
				newEvents = append(newEvents, e)
			}
		}
		if len(newEvents) == 0 {
			pending.PendingRetryAt = now.Add(pollInterval)
			requeueReaction(state, key, pending, waitPollInterval)
			continue
		}

		newestMark := labelReviewMark(latestLabelEvent(newEvents))

		// All matching labeled events of the batch collapse to at most one
		// command. Self-authored events are not filtered because no
		// orchestrator identity is wired; Sortie never applies command labels,
		// so the filter's absence is a no-op.
		var matches []domain.LabelEvent
		for _, e := range newEvents {
			if e.Added && strings.EqualFold(e.Label, cmd.label) {
				matches = append(matches, e)
			}
		}

		commandConfirmed := len(matches) > 0 && labelPresent(events, cmd.label)

		running := state.Running[pending.IssueID]
		incumbent := retrySlotIncumbent(state, pending.IssueID)

		// A session or retry of another kind defers before the same-kind
		// collapse check runs: evaluating the collapse arm first would
		// advance the mark past the labeling event and swallow the gesture.
		if commandConfirmed && incumbent != nil && incumbent.ReactionKind != cmd.kind {
			logRetrySlotDeferral(entryLog, cmd.kind, incumbent)
			requeueReaction(state, key, pending, waitRetrySlot)
			continue
		}
		if commandConfirmed && running != nil && running.ReactionKind != cmd.kind {
			requeueReaction(state, key, pending, waitRetrySlot)
			continue
		}

		sameKindQueuedOrRunning := (running != nil && running.ReactionKind == cmd.kind) ||
			(incumbent != nil && incumbent.ReactionKind == cmd.kind)

		if commandConfirmed && !sameKindQueuedOrRunning {
			if wait, held := holdOn(state, pending.IssueID, onCommand); held {
				logHoldDeferral(entryLog, cmd.kind, wait)
				pending.PendingRetryAt = now.Add(pollInterval)
				requeueReaction(state, key, pending, wait)
				continue
			}
			if commandWaitsForBudget(ctx, state, params, key, pending, now, pollInterval, entryLog) {
				continue
			}

			// Advance the mark BEFORE scheduling: at-most-once rests on the
			// persisted mark, so a crash in the window between the two loses
			// the command rather than duplicating it. The upsert is
			// best-effort: a write failure is logged and dispatch still
			// proceeds, degrading the durable guarantee to best-effort for
			// this tick, matching the sibling reactions.
			if upErr := params.Store.UpsertReactionFingerprint(ctx, pending.IssueID, cmd.kind, newestMark); upErr != nil {
				logLabelCommand(ctx, entryLog, slog.LevelWarn, "failed to upsert "+cmd.kind+" reaction fingerprint",
					slog.Any("error", upErr),
				)
			}

			newestMatch := latestLabelEvent(matches)
			*highWaterMark = newestMark
			*lastActor = newestMatch.Actor

			scheduleReactionContinuation(ctx, state, params.Store, ScheduleRetryParams{
				IssueID:    pending.IssueID,
				Identifier: pending.Identifier,
				DisplayID:  pending.DisplayID,
				Attempt:    pending.Attempt,
				DelayMS:    continuationDelayMS,
				ContinuationContext: map[string]any{
					cmd.templateKey: templateContext(newestMatch.Actor, newestMatch.At),
				},
				ReactionKind:        cmd.kind,
				Continuation:        continuationTargetOf(pending, 0),
				AgentKind:           pending.AgentKind,
				ConfiguredModel:     pending.ConfiguredModel,
				RuleName:            pending.RuleName,
				StageLineage:        pending.StageLineage,
				RuleSettingsApplied: pending.RuleSettingsApplied,
				TemplateID:          pending.TemplateID,
				Logger:              entryLog,

				IssueIdentity: pending.IssueIdentity,
			}, params.OnRetryFire, now, nil)

			// Best-effort acknowledgment: the label's disappearance tells the
			// operator the command was accepted. A failure does not affect
			// dedup (the mark already advanced) and does not block re-enqueue.
			if rmErr := params.SCMAdapter.RemoveLabel(ctx, pr.Number, pr.Owner, pr.Repo, cmd.label); rmErr != nil {
				logLabelCommand(ctx, entryLog, slog.LevelWarn, cmd.kind+" label removal failed",
					slog.Int("pr_number", pr.Number),
					slog.String("label", cmd.label),
					slog.Any("error", rmErr),
				)
			}

			logLabelCommand(ctx, entryLog, slog.LevelInfo, cmd.kind+" dispatched",
				slog.Int("pr_number", pr.Number),
				slog.String("actor", *lastActor),
			)

			// Re-enqueue so the detection loop survives the dispatch,
			// decoupled from the workspace the session runs in.
			pending.PendingRetryAt = now.Add(pollInterval)
			requeueReaction(state, key, pending, waitPollInterval)
			continue
		}

		if upErr := params.Store.UpsertReactionFingerprint(ctx, pending.IssueID, cmd.kind, newestMark); upErr != nil {
			logLabelCommand(ctx, entryLog, slog.LevelWarn, "failed to upsert "+cmd.kind+" reaction fingerprint",
				slog.Any("error", upErr),
			)
		}
		*highWaterMark = newestMark
		pending.PendingRetryAt = now.Add(pollInterval)
		requeueReaction(state, key, pending, waitPollInterval)
	}
}

// commandWaitsForBudget requeues a confirmed label command whose issue is
// out of budget, or whose budget cannot be read, before the caller moves its
// mark: the retry timer would drop the run, and the gesture with it.
func commandWaitsForBudget(ctx context.Context, state *State, params ReconcileParams, key string, pending *PendingReaction, now time.Time, pollInterval time.Duration, log *slog.Logger) bool {
	budget := readIssueBudget(ctx, params.Store, pending.IssueID, params.MaxSessions, params.MaxTokens, params.MaxCostUSD)
	if budget.sessionsSpent || budget.tokensSpent || budget.moneySpent {
		logHoldDeferral(log, pending.Kind, waitBudget)
		pending.PendingRetryAt = now.Add(pollInterval)
		requeueReaction(state, key, pending, waitBudget)
		return true
	}
	err := errors.Join(budget.sessionsErr, budget.usageErr)
	if err == nil {
		return false
	}
	pending.PendingAttempts++
	delay := max(computeReactionPendingDelay(pending.PendingAttempts), pollInterval)
	pending.PendingRetryAt = now.Add(delay)
	requeueReaction(state, key, pending, waitBackoff)
	log.Warn("label command budget read failed, backing off without dispatch",
		slog.String("reaction_kind", pending.Kind),
		slog.Any("error", err),
		slog.Int("pending_attempts", pending.PendingAttempts),
		slog.Int64("retry_after_ms", int64(delay/time.Millisecond)),
	)
	return true
}

// latestLabelEvent returns the event with the greatest (At, ID) position.
// The input must be non-empty.
func latestLabelEvent(events []domain.LabelEvent) domain.LabelEvent {
	latest := events[0]
	latestMark := labelReviewMark(latest)
	for _, e := range events[1:] {
		if m := labelReviewMark(e); m > latestMark {
			latest = e
			latestMark = m
		}
	}
	return latest
}

// labelPresent reports whether the given label is present on the PR at
// detection time. The events slice is oldest-first, so the last matching
// entry is the most recent: the label is present when that entry is a
// labeled event, and absent when no entry matches or the last is unlabeled.
func labelPresent(events []domain.LabelEvent, label string) bool {
	present := false
	for _, e := range events {
		if strings.EqualFold(e.Label, label) {
			present = e.Added
		}
	}
	return present
}

// buildLabelReviewMap builds the continuation template context injected
// under the key "label_review". Every documented field is always present so
// a template referencing any sub-field renders under missingkey=error.
func buildLabelReviewMap(data *LabelReviewReactionData, actor string, requestedAt time.Time) map[string]any {
	return map[string]any{
		"pr_number":    data.PRNumber,
		"owner":        data.Owner,
		"repo":         data.Repo,
		"actor":        actor,
		"requested_at": requestedAt.UTC().Format(time.RFC3339),
	}
}
