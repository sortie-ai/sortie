package render

import (
	"cmp"
	"fmt"
	"time"

	"github.com/sortie-ai/sortie/internal/domain"
)

func buildView(role Role, n domain.Notification) (map[string]any, error) {
	event := n.Envelope.EventType
	caseName, err := caseOf(n)
	if err != nil {
		return nil, err
	}
	values, ok := offered(role, event, caseName)
	if !ok {
		return nil, fmt.Errorf("event %q has no view for case %q", event, caseName)
	}
	source, err := factValues(n)
	if err != nil {
		return nil, err
	}
	source["event"] = string(event)
	source["severity"] = n.Message.Severity
	source["issue"] = cmp.Or(n.Envelope.DisplayID, n.Envelope.Identifier)
	source["case"] = caseName
	source["run"] = runObject(n.Envelope)
	return pick(values, source)
}

// pick fails on a declared name the source lacks, so a table name no builder
// produces never reaches a template.
func pick(values []contractValue, source map[string]any) (map[string]any, error) {
	view := make(map[string]any, len(values))
	for _, v := range values {
		got, ok := source[v.name]
		if !ok {
			return nil, fmt.Errorf("the view builder does not produce %q", v.name)
		}
		if v.kind == kindObject {
			members, ok := got.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("the view builder produced %T for object %q", got, v.name)
			}
			picked, err := pick(v.members, members)
			if err != nil {
				return nil, fmt.Errorf("%s.%w", v.name, err)
			}
			got = picked
		}
		view[v.name] = got
	}
	return view, nil
}

func caseOf(n domain.Notification) (string, error) {
	if len(Cases(n.Envelope.EventType)) == 0 {
		return "", nil
	}
	switch n.Message.Facts.(type) {
	case domain.CIFailureFacts, domain.ReviewEscalationFacts, domain.BotReviewEscalationFacts, domain.MergeConflictFacts:
		return "exhausted", nil
	case domain.TriageEscalationFacts:
		return "triage", nil
	case domain.HandoffEscalationFacts:
		return "handoff", nil
	case domain.MergeCompletionFacts:
		return "transition_failed", nil
	case domain.MergeCompletionMissingSHAFacts:
		return "missing_sha", nil
	}
	return "", fmt.Errorf("facts %T carry no case of event %q", n.Message.Facts, n.Envelope.EventType)
}

func runObject(env domain.NotificationEnvelope) map[string]any {
	attempt := 0
	if env.Attempt != nil {
		attempt = *env.Attempt
	}
	return map[string]any{
		"session_id":  env.SessionID,
		"dispatch_id": env.DispatchID,
		"attempt":     attempt,
		"has_attempt": env.Attempt != nil,
		"agent":       env.Agent,
		"source":      env.Source,
		"sent_at":     env.Timestamp,
		"chain_id":    env.Stage.ChainID,
	}
}

func factValues(n domain.Notification) (map[string]any, error) {
	msg := n.Message
	switch f := msg.Facts.(type) {
	case nil:
		return map[string]any{"title": msg.Title, "body": msg.Body, "category": msg.Category}, nil
	case domain.SessionStartedFacts:
		return map[string]any{}, nil
	case domain.SessionCompletedFacts:
		return map[string]any{"elapsed_seconds": f.Elapsed.Seconds(), "turns": f.Turns, "retry_scheduled": f.RetryScheduled}, nil
	case domain.SessionStoppedFacts:
		return map[string]any{
			"elapsed_seconds": f.Elapsed.Seconds(), "turns": f.Turns, "stop_reason": f.Reason, "agent_text": msg.AgentText,
		}, nil
	case domain.SessionFailedFacts:
		nextAttempt := 0
		if f.RetryScheduled {
			nextAttempt = f.NextAttempt
		}
		return map[string]any{"elapsed_seconds": f.Elapsed.Seconds(), "retry_scheduled": f.RetryScheduled, "next_attempt": nextAttempt}, nil
	case domain.CIFailureFacts:
		return ciValues(f), nil
	case domain.TriageEscalationFacts:
		return map[string]any{"ref": f.Ref, "pr_number": f.PRNumber}, nil
	case domain.HandoffEscalationFacts:
		values := ciValues(f.CIFailureFacts)
		values["reason"] = f.Reason
		return values, nil
	case domain.HandoffHeldFacts:
		return map[string]any{"ref": f.Ref, "pr_number": f.PRNumber, "limit_seconds": f.Limit.Seconds()}, nil
	case domain.ReviewEscalationFacts:
		return map[string]any{"pr_number": f.PRNumber, "branch": f.Branch, "turns": f.Turns}, nil
	case domain.BotReviewEscalationFacts:
		return map[string]any{"pr_number": f.PRNumber, "turns": f.Turns}, nil
	case domain.MergeConflictFacts:
		return map[string]any{"pr_number": f.PRNumber, "attempts": f.Attempts, "dispatched_turns": max(f.Attempts-1, 0)}, nil
	case domain.AutoMergeEscalationFacts:
		return map[string]any{"pr_number": f.PRNumber, "turns": f.Turns}, nil
	case domain.AutoMergedFacts:
		return map[string]any{"owner": f.Owner, "repo": f.Repo, "pr_number": f.PRNumber, "strategy": string(f.Strategy), "sha": f.SHA}, nil
	case domain.MergeCompletionFacts:
		return map[string]any{
			"owner": f.Owner, "repo": f.Repo, "pr_number": f.PRNumber, "target_state": f.TargetState, "attempts": f.Attempts,
		}, nil
	case domain.MergeCompletionMissingSHAFacts:
		return map[string]any{
			"owner": f.Owner, "repo": f.Repo, "pr_number": f.PRNumber, "target_state": f.TargetState, "waited_seconds": f.Waited.Seconds(),
		}, nil
	case domain.StageFacts:
		stage := n.Envelope.Stage
		return map[string]any{
			"from_stage": stage.SourceRule, "to_stage": stage.TargetRule, "hop_count": stage.HopCount, "stage_reason": stage.Reason,
		}, nil
	case domain.BudgetHeldFacts:
		return budgetValues(f), nil
	}
	return nil, fmt.Errorf("the view builder has no values for facts %T", msg.Facts)
}

func ciValues(f domain.CIFailureFacts) map[string]any {
	checks := make([]map[string]any, 0, len(f.Checks))
	failing := []string{}
	for _, check := range f.Checks {
		checks = append(checks, map[string]any{
			"name": check.Name, "conclusion": check.Conclusion, "details_url": check.DetailsURL, "failing": check.Failing,
		})
		if check.Failing {
			failing = append(failing, check.Name)
		}
	}
	return map[string]any{
		"ref":                 f.Ref,
		"attempts":            f.Attempts,
		"failing_count":       f.FailingCount,
		"has_failing_checks":  f.FailingCount > 0,
		"checks":              checks,
		"failing_check_names": failing,
	}
}

func budgetValues(f domain.BudgetHeldFacts) map[string]any {
	usedTokens, usedUSD, stopped := 0, 0.0, 0
	if f.UsedTokens != nil {
		usedTokens = int(*f.UsedTokens)
	}
	if f.UsedUSD != nil {
		usedUSD = *f.UsedUSD
	}
	if f.StoppedInFlight != nil {
		stopped = *f.StoppedInFlight
	}
	tokensComplete := f.UsedTokens != nil && f.TokensComplete
	usdComplete := f.UsedUSD != nil && f.UsedUSDComplete != nil && *f.UsedUSDComplete
	return map[string]any{
		"reason":                f.Reason,
		"ceiling_setting":       f.CeilingSetting,
		"exhausted_at":          f.ExhaustedAt.UTC().Format(time.RFC3339),
		"used_sessions":         f.UsedSessions,
		"budget_sessions":       f.BudgetSessions,
		"has_session_budget":    f.BudgetSessions > 0,
		"used_tokens":           usedTokens,
		"budget_tokens":         int(f.BudgetTokens),
		"has_token_figure":      f.BudgetTokens > 0 && f.UsedTokens != nil,
		"used_tokens_complete":  tokensComplete,
		"used_tokens_known":     f.UsedTokens != nil && (f.TokensComplete || *f.UsedTokens > 0),
		"used_usd":              usedUSD,
		"budget_usd":            f.BudgetUSD,
		"has_money_figure":      f.BudgetUSD > 0 && f.UsedUSD != nil,
		"used_usd_complete":     usdComplete,
		"used_usd_known":        f.UsedUSD != nil && (usdComplete || *f.UsedUSD > 0),
		"stopped_in_flight":     stopped,
		"has_stopped_in_flight": f.StoppedInFlight != nil && *f.StoppedInFlight > 0,
	}
}
