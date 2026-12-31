package scmcore

import (
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/sortie-ai/sortie/internal/domain"
)

type ReportedCheck[S any] struct {
	domain.CheckRun
	Source S
}

// SplitIgnored compares names exactly, and both slices keep the items' order.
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

// AssembleChecks leaves out what query ignores and marks the required checks. A
// required entry that no kept check matches is missing. sources[i] is the record
// behind run i. matches is not called when required is empty.
func AssembleChecks[S any](query domain.PullRequestChecksQuery, reported []ReportedCheck[S], required []string, matches func(entry, name string) bool) (checks domain.PullRequestChecks, sources []S, ignored []domain.CheckRun) {
	required, ignoredRequired := SplitIgnored(required, query.Ignore, func(entry string) string { return entry })
	isRequired := func(check ReportedCheck[S]) bool {
		return check.Required || slices.ContainsFunc(required, func(entry string) bool { return matches(entry, check.Name) })
	}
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
		runs[i].Required = isRequired(check)
	}
	checks.RequiredIgnored = len(ignoredRequired) > 0 || slices.ContainsFunc(dropped, isRequired)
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

// NamePermission names the permission on a refused read and returns any other
// error unchanged.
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

// ReadRequiredList reports unread when base is empty or the list is refused or
// absent. Other failures are returned, so an outage never reads as no requirement.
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
