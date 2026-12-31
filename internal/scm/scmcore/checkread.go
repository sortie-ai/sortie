package scmcore

import (
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/sortie-ai/sortie/internal/domain"
)

// ReportedCheck is one check a forge reported for a head commit, with the
// forge's own record of it.
type ReportedCheck[S any] struct {
	domain.CheckRun
	Source S
}

// SplitIgnored separates the items whose name ignore holds, compared
// exactly, from the others. Both slices keep the order of items.
func SplitIgnored[T any](items []T, ignore []string, name func(T) string) (kept, ignored []T) {
	for _, item := range items {
		if slices.Contains(ignore, name(item)) {
			ignored = append(ignored, item)
		} else {
			kept = append(kept, item)
		}
	}
	return kept, ignored
}

// AssembleChecks builds the checks of the head commit of query from every
// check the forge reported and the entries of its required list.
//
// Checks and required entries that query ignores are left out. A check that
// matches a required entry is marked Required, and one already marked stays
// so. A required entry that no reported check matches, an ignored check
// included, is missing. sources holds the record behind each run of the
// result, at the same index, and ignored holds the checks left out.
// matches is not called when required is empty.
func AssembleChecks[S any](query domain.PullRequestChecksQuery, reported []ReportedCheck[S], required []string, matches func(entry, name string) bool) (checks domain.PullRequestChecks, sources []S, ignored []domain.CheckRun) {
	required, _ = SplitIgnored(required, query.Ignore, func(entry string) string { return entry })
	for _, entry := range required {
		if !slices.ContainsFunc(reported, func(check ReportedCheck[S]) bool { return matches(entry, check.Name) }) {
			checks.MissingRequired = append(checks.MissingRequired, entry)
		}
	}

	kept, dropped := SplitIgnored(reported, query.Ignore, func(check ReportedCheck[S]) string { return check.Name })
	runs := make([]domain.CheckRun, len(kept))
	sources = make([]S, len(kept))
	for i, check := range kept {
		runs[i], sources[i] = check.CheckRun, check.Source
		runs[i].Required = check.Required ||
			slices.ContainsFunc(required, func(entry string) bool { return matches(entry, check.Name) })
	}
	for _, check := range dropped {
		ignored = append(ignored, check.CheckRun)
	}

	checks.IgnoredSeen = len(ignored) > 0
	checks.Result = domain.CIResult{
		Status:       AggregateCIStatus(runs),
		CheckRuns:    runs,
		FailingCount: FailingCount(runs),
		Ref:          query.HeadSHA,
	}
	return checks, sources, ignored
}

// LogCandidates returns the indices of the failing runs in the order their
// logs are tried: required ones first, otherwise as given.
func LogCandidates(runs []domain.CheckRun) []int {
	var required, optional []int
	for i, run := range runs {
		switch {
		case !IsFailingConclusion(run.Conclusion):
		case run.Required:
			required = append(required, i)
		default:
			optional = append(optional, i)
		}
	}
	return append(required, optional...)
}

// IsRefused reports whether the forge answered that the token may not read
// the route. A rate limit is not a refusal, and neither is a 401, which
// rejects the credential itself.
func IsRefused(err error) bool {
	trackerErr, ok := errors.AsType[*domain.TrackerError](err)
	return ok && trackerErr.Kind == domain.ErrTrackerAuth && trackerErr.Status == http.StatusForbidden
}

// NamePermission returns a refused read as a [*domain.CIError] that names
// permission, the right the token lacks, in the forge's own words. It
// returns any other error unchanged.
func NamePermission(err error, permission string) error {
	if !IsRefused(err) {
		return err
	}
	return &domain.CIError{
		Kind:       domain.ErrCIAuth,
		Message:    fmt.Sprintf("read refused, the token needs %q", permission),
		Permission: permission,
		Err:        err,
	}
}

// ReadRequiredList reads the required check entries of the branch base with
// read. It reports unread, with no entries and no error, when base is empty
// or the forge refuses the list or does not find it. Any other failure is
// returned, so an outage is never taken for a branch that requires nothing.
func ReadRequiredList(base string, read func() ([]string, error)) (required []string, unread bool, err error) {
	if base == "" {
		return nil, true, nil
	}
	required, err = read()
	switch {
	case IsRefused(err) || domain.IsNotFound(err):
		return nil, true, nil
	case err != nil:
		return nil, false, err
	}
	return required, false, nil
}
