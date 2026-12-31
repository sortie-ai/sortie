package scmcore

import (
	"slices"

	"github.com/sortie-ai/sortie/internal/domain"
)

// ChecksOutcome is the verdict on the checks of a pull request's head
// commit.
type ChecksOutcome string

const (
	// ChecksOutcomeFailed indicates that a check failed or timed out.
	ChecksOutcomeFailed ChecksOutcome = "failed"

	// ChecksOutcomeRunning indicates that a check is unfinished or still
	// expected.
	ChecksOutcomeRunning ChecksOutcome = "running"

	// ChecksOutcomeOtherAppFailed indicates that the aggregate failed
	// although no visible check did.
	ChecksOutcomeOtherAppFailed ChecksOutcome = "other_app_failed"

	// ChecksOutcomeNone indicates that nothing was reported.
	ChecksOutcomeNone ChecksOutcome = "none"

	// ChecksOutcomeOtherAppsUnreadable indicates that the visible checks
	// passed and the forge refused to report the others.
	ChecksOutcomeOtherAppsUnreadable ChecksOutcome = "other_apps_unreadable"

	// ChecksOutcomePassed indicates that nothing failed, is unfinished,
	// or is hidden.
	ChecksOutcomePassed ChecksOutcome = "passed"
)

// ChecksVerdict is the outcome of a head's checks and the names behind
// it, each name listed once per list.
type ChecksVerdict struct {
	Outcome ChecksOutcome

	// RequiredPassed reports that nothing the base branch requires
	// stands in the way.
	RequiredPassed bool

	RequiredFailed     []string
	RequiredUnfinished []string
	RequiredMissing    []string
	OptionalFailed     []string
	OptionalUnfinished []string
}

// FoldChecks returns the verdict on checks. Every check counts as
// required when the required list could not be read or names none. A
// canceled optional check counts as finished.
func FoldChecks(checks domain.PullRequestChecks) ChecksVerdict {
	runs := checks.Result.CheckRuns
	marked := slices.ContainsFunc(runs, func(run domain.CheckRun) bool { return run.Required })
	allRequired := checks.RequiredUnread || (!marked && len(checks.MissingRequired) == 0)

	v := ChecksVerdict{RequiredMissing: checks.MissingRequired}
	for _, run := range runs {
		required := allRequired || run.Required
		tally := TallyCheckRuns([]domain.CheckRun{run})
		switch {
		case tally.Failing > 0 && required:
			v.RequiredFailed = appendName(v.RequiredFailed, run.Name)
		case tally.Failing > 0:
			v.OptionalFailed = appendName(v.OptionalFailed, run.Name)
		case tally.Pending > 0 && required:
			v.RequiredUnfinished = appendName(v.RequiredUnfinished, run.Name)
		case tally.Pending > 0 && run.Status != domain.CheckRunStatusCompleted:
			v.OptionalUnfinished = appendName(v.OptionalUnfinished, run.Name)
		}
	}

	v.Outcome = v.outcome(checks.Total, len(runs) > 0)
	requiredSeenGreen := marked &&
		len(v.RequiredFailed) == 0 && len(v.RequiredUnfinished) == 0 && len(v.RequiredMissing) == 0
	v.RequiredPassed = v.Outcome == ChecksOutcomePassed || requiredSeenGreen
	return v
}

func (v ChecksVerdict) outcome(total domain.ChecksTotal, reported bool) ChecksOutcome {
	awaitsMissing := len(v.RequiredMissing) > 0 &&
		(total == domain.ChecksTotalUnset || total == domain.ChecksTotalEmpty)
	switch {
	case len(v.RequiredFailed) > 0 || len(v.OptionalFailed) > 0:
		return ChecksOutcomeFailed
	case len(v.RequiredUnfinished) > 0 || len(v.OptionalUnfinished) > 0 ||
		total == domain.ChecksTotalRunning || awaitsMissing:
		return ChecksOutcomeRunning
	case total == domain.ChecksTotalFailed:
		return ChecksOutcomeOtherAppFailed
	case !reported && total != domain.ChecksTotalPassed:
		return ChecksOutcomeNone
	case total == domain.ChecksTotalRefused:
		return ChecksOutcomeOtherAppsUnreadable
	default:
		return ChecksOutcomePassed
	}
}

// ReactionStatus returns the status the CI reaction acts on, which only
// a required check can turn failing.
func (v ChecksVerdict) ReactionStatus() domain.CIStatus {
	switch {
	case len(v.RequiredFailed) > 0:
		return domain.CIStatusFailing
	case v.RequiredPassed:
		return domain.CIStatusPassing
	default:
		return domain.CIStatusPending
	}
}

func appendName(names []string, name string) []string {
	if slices.Contains(names, name) {
		return names
	}
	return append(names, name)
}
