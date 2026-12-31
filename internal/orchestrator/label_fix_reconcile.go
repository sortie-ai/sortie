package orchestrator

import "time"

// buildLabelFixMap builds the continuation template context injected under
// the key "label_fix". It mirrors [buildLabelReviewMap] and adds branch, the
// PR head branch the fix session checks out and pushes to. Every documented
// field is always present so a template referencing any sub-field renders
// under missingkey=error.
func buildLabelFixMap(data *LabelFixReactionData, actor string, requestedAt time.Time) map[string]any {
	return map[string]any{
		"pr_number":    data.PRNumber,
		"owner":        data.Owner,
		"repo":         data.Repo,
		"branch":       data.Branch,
		"actor":        actor,
		"requested_at": requestedAt.UTC().Format(time.RFC3339),
	}
}
