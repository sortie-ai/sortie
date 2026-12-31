package render

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/pricing"
	"github.com/sortie-ai/sortie/internal/wording"
)

// startedBody is the text of every session dispatch, for every agent kind
// and every tracker kind alike: a business reader of the issue needs only
// that a session started, not an internal integration name or a dispatch
// counter.
const startedBody = "Sortie session started."

// completionBody returns the text for a normal exit. RetryScheduled
// distinguishes "completed (re-queuing)" from "completed". The text carries
// no session identifier: a reader of the issue cannot act on it, and a
// public issue would publish it.
func completionBody(f domain.SessionCompletedFacts) string {
	headline := "Sortie session completed."
	if f.RetryScheduled {
		headline = "Sortie session completed (re-queuing)."
	}
	return fmt.Sprintf("%s\nDuration: %s\nTurns: %d",
		headline, f.Elapsed.Truncate(time.Second).String(), f.Turns)
}

// failureBody returns the text for an error exit. It carries neither the
// error text nor the session identifier: the issue may be public, and the
// cause stays in the log, the run history, and the dashboard.
func failureBody(f domain.SessionFailedFacts) string {
	retryLine := "Retry: no (not retryable)"
	if f.RetryScheduled {
		retryLine = fmt.Sprintf("Retry: yes (attempt %d)", f.NextAttempt)
	}
	return fmt.Sprintf("Sortie session failed.\nDuration: %s\n%s",
		f.Elapsed.Truncate(time.Second).String(), retryLine)
}

// softStopBody returns the text for an exit triggered by a recognized A2O
// status signal.
func softStopBody(f domain.SessionStoppedFacts) string {
	return fmt.Sprintf("Sortie session completed (agent signaled: %s).\nDuration: %s\nTurns: %d",
		f.Reason, f.Elapsed.Truncate(time.Second).String(), f.Turns)
}

// ciEscalationBody returns the plain-text escalation for CI failures that
// exceeded the retry budget.
func ciEscalationBody(f domain.CIFailureFacts) string {
	var b strings.Builder
	fmt.Fprintf(&b, "CI fix retries exhausted\n\n")
	fmt.Fprintf(&b, "Sortie attempted %d CI-fix continuation(s) on ref %s but CI is still failing.\n\n", f.Attempts, f.Ref)

	if f.FailingCount > 0 {
		fmt.Fprintf(&b, "Failing checks: %d\n", f.FailingCount)
	}

	for _, check := range f.Checks {
		if !check.Failing {
			continue
		}
		fmt.Fprintf(&b, "- %s: %s", check.Name, check.Conclusion)
		if check.DetailsURL != "" {
			fmt.Fprintf(&b, " (details: %s)", check.DetailsURL)
		}
		b.WriteString("\n")
	}

	b.WriteString("\nManual intervention required.")
	return b.String()
}

// handoffHeldBody returns the notice that a finished run's handoff waits for
// the checks.
func handoffHeldBody(f domain.HandoffHeldFacts) string {
	subject := "the pull request"
	if f.Ref != "" {
		subject = "commit `" + f.Ref[:min(len(f.Ref), 7)] + "`"
	}
	return fmt.Sprintf("Work is done. The handoff waits for the checks of %s, for at most %s.",
		subject, wording.Span(f.Limit.Seconds()))
}

// handoffEscalationBody returns the text for a handoff hold that ended and
// needs a person.
func handoffEscalationBody(f domain.HandoffEscalationFacts) string {
	headline := "Handed off without passed checks."
	if f.Reason == domain.HandoffReasonWriteRefused {
		headline = "The tracker refused to move this issue to " + f.State + "."
	}
	return headline + " " + f.Text
}

// triageEscalationBody returns the operator-facing text for an escalation a
// triage command requested. The subject
// is the short phrase naming what was triaged: "ref <head sha>" for CI, and
// "PR #<number>" for the three pull-request kinds, the same subjects the
// budget escalations name.
func triageEscalationBody(eventType domain.EventType, f domain.TriageEscalationFacts) string {
	kind, subject := triageKind(eventType), "PR #"+strconv.Itoa(f.PRNumber)
	if eventType == domain.EventEscalationCIFailure {
		subject = "ref " + f.Ref
	}
	return fmt.Sprintf(
		"The %s triage command requested human attention for %s.\n\n"+
			"Sortie ran the configured triage command before dispatching a continuation "+
			"and the command answered \"escalate\", so no continuation was dispatched and "+
			"no retry or continuation budget was spent. Manual intervention required.",
		kind, subject)
}

func triageKind(eventType domain.EventType) string {
	switch eventType {
	case domain.EventEscalationCIFailure:
		return "ci"
	case domain.EventEscalationReviewComments:
		return "review"
	case domain.EventEscalationBotReview:
		return "bot-review"
	case domain.EventEscalationMergeConflicts:
		return "merge-conflict"
	default:
		return string(eventType)
	}
}

// reviewEscalationBody returns the plain-text escalation for review fixes
// that exceeded the turn budget.
func reviewEscalationBody(f domain.ReviewEscalationFacts) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Review fix continuation turns exhausted for PR #%d on branch %s.\n", f.PRNumber, f.Branch)
	fmt.Fprintf(&b, "%d continuation turns attempted. Remaining review comments require human attention.", f.Turns)
	return b.String()
}

// botReviewEscalationBody returns the escalation used when the bot review
// continuation turn budget is exhausted.
func botReviewEscalationBody(f domain.BotReviewEscalationFacts) string {
	return fmt.Sprintf(
		"Sortie attempted %d bot-review continuation turn(s) and could not resolve the automated review comments for PR #%d. Remaining bot review comments require human attention.",
		f.Turns,
		f.PRNumber,
	)
}

// mergeConflictEscalationBody returns the plain-text escalation used when
// the per-episode retry budget is exhausted.
func mergeConflictEscalationBody(f domain.MergeConflictFacts) string {
	// The observation that trips the retry cap dispatches no continuation, so
	// the number of resolution turns actually dispatched is attempts-1. At
	// max_retries 0 this is 0: the reaction escalates on first detection
	// without attempting a rebase.
	dispatched := f.Attempts - 1
	return fmt.Sprintf(
		"Sortie attempted %d merge-conflict resolution turn(s) and could not clear the conflicts for PR #%d. Manual rebase required.",
		dispatched,
		f.PRNumber,
	)
}

// autoMergeEscalationBody returns the escalation used when MaxRetries is
// exhausted.
func autoMergeEscalationBody(f domain.AutoMergeEscalationFacts) string {
	return fmt.Sprintf(
		"Sortie auto_merge attempted %d time(s) and could not complete the merge for PR #%d. Manual merge required.",
		f.Turns,
		f.PRNumber,
	)
}

// autoMergedBody returns the text used on a successful auto-merge. The
// merge-commit line appears only when the merge result carries a commit
// identifier.
func autoMergedBody(f domain.AutoMergedFacts) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Sortie auto-merged PR #%d (%s/%s).\n", f.PRNumber, f.Owner, f.Repo)
	fmt.Fprintf(&b, "Strategy: %s.", string(f.Strategy))
	if f.SHA != "" {
		fmt.Fprintf(&b, "\nMerge commit: %s.", f.SHA)
	}
	return b.String()
}

// mergeCompletionBody returns the plain-text escalation used when a
// merge-completion transition cannot be performed. It names the pull
// request number, repository, configured target state, and the number of
// transition calls made, and no internal symbol, table, or file path.
func mergeCompletionBody(f domain.MergeCompletionFacts) string {
	return fmt.Sprintf(
		"Sortie attempted %d time(s) and could not transition the issue to %q after PR #%d (%s/%s) merged. Manual transition required.",
		f.Attempts,
		f.TargetState,
		f.PRNumber,
		f.Owner,
		f.Repo,
	)
}

// mergeCompletionMissingSHABody returns the operator-facing explanation
// used after the missing-SHA grace period. It includes the affected
// repository and pull request, elapsed wait, escalation reason, and the
// manual follow-up.
func mergeCompletionMissingSHABody(f domain.MergeCompletionMissingSHAFacts) string {
	return fmt.Sprintf(
		"Sortie waited %s for %s/%s PR #%d: the pull request is reported merged but no merge commit identifier was provided. Sortie keeps watching and transitions this issue to %q if the forge reports the commit. Verify the merge in the forge and transition this issue manually if appropriate.",
		f.Waited.Round(time.Second),
		f.Owner,
		f.Repo,
		f.PRNumber,
		f.TargetState,
	)
}

// budgetHoldCeilingWords names each budget-hold reason in the words the
// notice uses. A reason absent from this map renders no Ceiling: line at
// all, rather than a machine value or an invented phrase.
var budgetHoldCeilingWords = map[string]string{
	domain.BudgetHoldReasonSession: "session budget",
	domain.BudgetHoldReasonToken:   "token budget",
	domain.BudgetHoldReasonMoney:   "money budget",
}

// budgetHoldTokenSpend words the token sum for the notice: unknown spend is
// never printed as zero, and a sum that leaves spend out is marked as a
// lower bound. UsedTokens must be non-nil.
func budgetHoldTokenSpend(f domain.BudgetHeldFacts) string {
	used := *f.UsedTokens
	switch {
	case f.TokensComplete:
		return strconv.FormatInt(used, 10)
	case used == 0:
		return "not measured"
	default:
		return fmt.Sprintf("at least %d", used)
	}
}

// budgetHoldMoneySpend renders the estimated cost: exact when the figure is
// complete, else a lower bound, or unknown when nothing priced. UsedUSD must
// be non-nil.
func budgetHoldMoneySpend(f domain.BudgetHeldFacts) string {
	used := *f.UsedUSD
	switch {
	case f.UsedUSDComplete != nil && *f.UsedUSDComplete:
		return pricing.FormatUSD(used)
	case used == 0:
		return "unknown"
	default:
		return "at least " + pricing.FormatUSD(used)
	}
}

// budgetHeldBody renders the plain-text notice body from the facts alone.
// The body is a past-tense event record and MUST NOT assert a present state, use
// imperative or sufficiency-claiming phrasing, or interpolate the issue's
// identifier, which the comment is already attached to.
func budgetHeldBody(f domain.BudgetHeldFacts) string {
	lines := []string{
		"Sortie stopped dispatching this issue.",
		fmt.Sprintf("Recorded: %s", f.ExhaustedAt.Format(time.RFC3339)),
	}

	word, hasWord := budgetHoldCeilingWords[f.Reason]
	setting := f.CeilingSetting
	hasSetting := setting != ""
	if hasWord && hasSetting {
		lines = append(lines, fmt.Sprintf("Ceiling: %s (%s)", word, setting))
	}

	if f.BudgetUSD > 0 && f.UsedUSD != nil {
		lines = append(lines, fmt.Sprintf("Estimated cost: %s of %s", budgetHoldMoneySpend(f), pricing.FormatUSD(f.BudgetUSD)))
	}
	if f.BudgetTokens > 0 && f.UsedTokens != nil {
		lines = append(lines, fmt.Sprintf("Tokens: %s of %d", budgetHoldTokenSpend(f), f.BudgetTokens))
	}
	if f.BudgetSessions > 0 {
		lines = append(lines, fmt.Sprintf("Sessions: %d of %d", f.UsedSessions, f.BudgetSessions))
	}
	if f.StoppedInFlight != nil && *f.StoppedInFlight > 0 {
		word := "session"
		if *f.StoppedInFlight != 1 {
			word = "sessions"
		}
		lines = append(lines, fmt.Sprintf("Stopped in flight: %d %s", *f.StoppedInFlight, word))
	}

	if hasSetting {
		lines = append(lines, fmt.Sprintf("Raising %s raises this ceiling.", setting))
	}

	return strings.Join(lines, "\n")
}

// stageBody returns the public text of a stage event. It names no error,
// session, or agent, so a tracker comment may post it.
func stageBody(eventType domain.EventType, stage domain.StageTransition) string {
	headline := "Sortie advanced the issue to the next stage."
	lines := []string{"From: " + stage.SourceRule, "To: " + stage.TargetRule}
	if eventType == domain.EventStageNotAdvanced {
		headline = "Sortie did not advance the issue to the next stage."
		lines = append(lines, "Reason: "+stageNotAdvancedPhrase(stage.Reason))
	}
	lines = append(lines, "Hop count: "+strconv.Itoa(stage.HopCount), "Chain: "+stage.ChainID)
	return strings.Join(append([]string{headline}, lines...), "\n")
}

func stageNotAdvancedPhrase(reason string) string {
	if reason == domain.StageReasonCeiling {
		return "the issue reached its limit of consecutive stage moves (dispatch.max_consecutive_hops)"
	}
	return "the next stage's label could not be added to the issue"
}
