package orchestrator

// watchRule answers what differs between reaction kinds when a watch is
// created, at a worker exit or at startup.
type watchRule struct {
	configured func(PendingReactionRecoveryParams) bool
	data       func(pullRequestRef) any
	recovered  func(*PendingReactionRecoveryResult) *int
	branch     branchNeed
	after      watchedAfter
	restart    heldRestart
	pending    pendingRule
	target     targetRule
	note       missingNote
}

type (
	branchNeed  bool
	heldRestart bool
	pendingRule bool
	targetRule  bool
	missingNote bool
)

const (
	needsBranch, needsNoBranch          branchNeed  = true, false
	restoredWhenHeld, leftToHold        heldRestart = true, false
	replacesPending, keepsPending       pendingRule = true, false
	fallsBackToTarget, noTargetFallback targetRule  = true, false
	notesMissing, silentWhenMissing     missingNote = true, false
)

// watchedAfter names the run endings that leave a kind watched.
type watchedAfter uint8

const (
	// A reaction run can push and move the head, so what reads the head
	// starts over even though the run released its claim.
	afterWorkOrPush watchedAfter = iota
	// The pass that dispatches a label command's run puts its watch back.
	afterWork
	// The hold starts the watch once it has written the handoff.
	afterWorkUnlessHeld
)

func (a watchedAfter) includes(work, push, held bool) bool {
	switch a {
	case afterWorkOrPush:
		return work || push
	case afterWork:
		return work
	default:
		return work && !held
	}
}

// watchedKinds is the order in which a run's watches are created and recorded.
var watchedKinds = []string{
	ReactionKindCI, ReactionKindReview, ReactionKindBotReview, ReactionKindMergeConflict,
	ReactionKindAutoMerge, ReactionKindLabelReview, ReactionKindLabelFix, ReactionKindMergeCompletion,
}

// buildWatch completes run into a watch of kind. It returns nil when the kind
// is not configured or the pull request lacks what the kind needs. It calls
// pullRequest only for a configured kind, because reading it can warn.
func buildWatch(kind string, sources PendingReactionRecoveryParams, pullRequest func() pullRequestRef, run PendingReaction) *PendingReaction {
	if !reactionKindConfigured(sources, kind) {
		return nil
	}
	pr := pullRequest()
	if pr.Number <= 0 || pr.Owner == "" || pr.Repo == "" || (pr.Branch == "" && reactionKinds[kind].watch.branch == needsBranch) {
		return nil
	}
	return watchOfKind(kind, pr, run)
}

func watchOfKind(kind string, pr pullRequestRef, run PendingReaction) *PendingReaction {
	run.Kind = kind
	run.KindData = reactionKinds[kind].watch.data(pr)
	return &run
}

// watchSources returns the part of p that says which kinds are configured.
func (p HandleWorkerExitParams) watchSources() PendingReactionRecoveryParams {
	return PendingReactionRecoveryParams{
		CIProvider:                        p.CIProvider,
		SCMAdapter:                        p.SCMAdapter,
		AutoMergeReactionConfigured:       p.AutoMergeReactionConfigured,
		ReviewReactionConfigured:          p.ReviewReactionConfigured,
		BotReviewReactionConfigured:       p.BotReviewReactionConfigured,
		MergeConflictReactionConfigured:   p.MergeConflictReactionConfigured,
		LabelReviewReactionConfigured:     p.LabelReviewReactionConfigured,
		LabelFixReactionConfigured:        p.LabelFixReactionConfigured,
		MergeCompletionReactionConfigured: p.MergeCompletionReactionConfigured,
	}
}
