package render_test

import (
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/notify/render"
)

func TestNotification(t *testing.T) {
	t.Parallel()

	const (
		started      = "Sortie session started."
		advancedBody = "Sortie advanced the issue to the next stage.\nFrom: todo\nTo: review\nHop count: 2\nChain: chain-1"
		ceilingBody  = "Sortie did not advance the issue to the next stage.\nFrom: todo\nTo: review\n" +
			"Reason: the issue reached its limit of consecutive stage moves (dispatch.max_consecutive_hops)\nHop count: 3\nChain: chain-1"
	)
	exhaustedAt := time.Date(2026, 6, 10, 14, 3, 5, 0, time.UTC)
	advanced := domain.StageTransition{SourceRule: "todo", TargetRule: "review", ChainID: "chain-1", HopCount: 2}
	ceiling := domain.StageTransition{SourceRule: "todo", TargetRule: "review", ChainID: "chain-1", HopCount: 3, Reason: domain.StageReasonCeiling}

	tests := []struct {
		name string
		env  domain.NotificationEnvelope
		msg  domain.NotificationMessage
		want render.Text
	}{
		{
			name: "orchestrator event without a statement",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventTypeSessionStarted},
			msg:  domain.NotificationMessage{Severity: "info", Facts: domain.SessionStartedFacts{}},
			want: render.Text{Title: "PROJ-1: session.started", Body: started, Operator: "[INFO] PROJ-1: session.started\n" + started, Public: started},
		},
		{
			name: "statement with ampersand and angle brackets passes unchanged",
			env:  domain.NotificationEnvelope{Identifier: "7", DisplayID: "acme/repo#7", EventType: domain.EventTypeSessionStarted},
			msg:  domain.NotificationMessage{Severity: "info", Facts: domain.SessionStartedFacts{}, AgentText: "a & b <c> d"},
			want: render.Text{
				Title: "acme/repo#7: session.started", Body: started, AgentText: "a & b <c> d",
				Operator: "[INFO] acme/repo#7: session.started\n" + started + "\n\na & b <c> d", Public: started + "\n\na & b <c> d",
			},
		},
		{
			name: "agent message keeps the agent title and body",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-8", EventType: domain.EventAgentMessage},
			msg:  domain.NotificationMessage{Severity: "critical", Title: "Blocker found", Body: "Needs input.", AgentText: "Which one?"},
			want: render.Text{
				Title: "Blocker found", Body: "Needs input.", AgentText: "Which one?",
				Operator: "[CRITICAL] Blocker found\nNeeds input.\n\nWhich one?", Public: "Needs input.\n\nWhich one?",
			},
		},
		{
			name: "stage advanced",
			env:  domain.NotificationEnvelope{IssueID: "id-9", EventType: domain.EventStageAdvanced, Stage: advanced},
			msg:  domain.NotificationMessage{Severity: "info", Facts: domain.StageFacts{}},
			want: render.Text{Title: "id-9: stage.advanced", Body: advancedBody, Operator: "[INFO] id-9: stage.advanced\n" + advancedBody, Public: advancedBody},
		},
		{
			name: "stage not advanced at the ceiling",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventStageNotAdvanced, Stage: ceiling},
			msg:  domain.NotificationMessage{Severity: "warning", Facts: domain.StageFacts{}},
			want: render.Text{Title: "PROJ-1: stage.not_advanced", Body: ceilingBody, Operator: "[WARNING] PROJ-1: stage.not_advanced\n" + ceilingBody, Public: ceilingBody},
		},
		{
			name: "session completed",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventSessionCompleted},
			msg:  domain.NotificationMessage{Severity: "info", Facts: domain.SessionCompletedFacts{Elapsed: 90*time.Second + 400*time.Millisecond, Turns: 5}},
			want: render.Text{
				Title: "PROJ-1: session.completed", Body: "Sortie session completed.\nDuration: 1m30s\nTurns: 5",
				Operator: "[INFO] PROJ-1: session.completed\nSortie session completed.\nDuration: 1m30s\nTurns: 5",
				Public:   "Sortie session completed.\nDuration: 1m30s\nTurns: 5",
			},
		},
		{
			name: "session completed with a retry scheduled",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventSessionCompleted},
			msg:  domain.NotificationMessage{Severity: "info", Facts: domain.SessionCompletedFacts{Elapsed: 3 * time.Second, Turns: 1, RetryScheduled: true}},
			want: render.Text{
				Title: "PROJ-1: session.completed", Body: "Sortie session completed (re-queuing).\nDuration: 3s\nTurns: 1",
				Operator: "[INFO] PROJ-1: session.completed\nSortie session completed (re-queuing).\nDuration: 3s\nTurns: 1",
				Public:   "Sortie session completed (re-queuing).\nDuration: 3s\nTurns: 1",
			},
		},
		{
			name: "session stopped",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventSessionStopped},
			msg:  domain.NotificationMessage{Severity: "warning", Facts: domain.SessionStoppedFacts{Elapsed: 2 * time.Minute, Turns: 4, Reason: "needs_input"}},
			want: render.Text{
				Title: "PROJ-1: session.stopped", Body: "Sortie session completed (agent signaled: needs_input).\nDuration: 2m0s\nTurns: 4",
				Operator: "[WARNING] PROJ-1: session.stopped\nSortie session completed (agent signaled: needs_input).\nDuration: 2m0s\nTurns: 4",
				Public:   "Sortie session completed (agent signaled: needs_input).\nDuration: 2m0s\nTurns: 4",
			},
		},
		{
			name: "session failed with a retry scheduled",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventSessionFailed},
			msg:  domain.NotificationMessage{Severity: "warning", Facts: domain.SessionFailedFacts{Elapsed: 45 * time.Second, RetryScheduled: true, NextAttempt: 2}},
			want: render.Text{
				Title: "PROJ-1: session.failed", Body: "Sortie session failed.\nDuration: 45s\nRetry: yes (attempt 2)",
				Operator: "[WARNING] PROJ-1: session.failed\nSortie session failed.\nDuration: 45s\nRetry: yes (attempt 2)",
				Public:   "Sortie session failed.\nDuration: 45s\nRetry: yes (attempt 2)",
			},
		},
		{
			name: "session failed without a retry",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventSessionFailed},
			msg:  domain.NotificationMessage{Severity: "warning", Facts: domain.SessionFailedFacts{Elapsed: 45 * time.Second}},
			want: render.Text{
				Title: "PROJ-1: session.failed", Body: "Sortie session failed.\nDuration: 45s\nRetry: no (not retryable)",
				Operator: "[WARNING] PROJ-1: session.failed\nSortie session failed.\nDuration: 45s\nRetry: no (not retryable)",
				Public:   "Sortie session failed.\nDuration: 45s\nRetry: no (not retryable)",
			},
		},
		{
			name: "ci failure with a check summary",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventEscalationCIFailure},
			msg: domain.NotificationMessage{Severity: "warning", Facts: domain.CIFailureFacts{
				Ref: "abc123", Attempts: 3, FailingCount: 2,
				Checks: []domain.CICheckFacts{
					{Name: "build", Conclusion: "success"},
					{Name: "lint", Conclusion: "failure", Failing: true},
					{Name: "test", Conclusion: "timed_out", DetailsURL: "https://ci.example.com/runs/42", Failing: true},
				},
			}},
			want: render.Text{
				Title: "PROJ-1: escalation.ci_failure", Body: "CI fix retries exhausted\n\nSortie attempted 3 CI-fix continuation(s) on ref abc123 but CI is still failing.\n\nFailing checks: 2\n- lint: failure\n- test: timed_out (details: https://ci.example.com/runs/42)\n\nManual intervention required.",
				Operator: "[WARNING] PROJ-1: escalation.ci_failure\nCI fix retries exhausted\n\nSortie attempted 3 CI-fix continuation(s) on ref abc123 but CI is still failing.\n\nFailing checks: 2\n- lint: failure\n- test: timed_out (details: https://ci.example.com/runs/42)\n\nManual intervention required.",
				Public:   "CI fix retries exhausted\n\nSortie attempted 3 CI-fix continuation(s) on ref abc123 but CI is still failing.\n\nFailing checks: 2\n- lint: failure\n- test: timed_out (details: https://ci.example.com/runs/42)\n\nManual intervention required.",
			},
		},
		{
			name: "ci failure without a failing count",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventEscalationCIFailure},
			msg:  domain.NotificationMessage{Severity: "warning", Facts: domain.CIFailureFacts{Ref: "abc123", Attempts: 1}},
			want: render.Text{
				Title: "PROJ-1: escalation.ci_failure", Body: "CI fix retries exhausted\n\nSortie attempted 1 CI-fix continuation(s) on ref abc123 but CI is still failing.\n\n\nManual intervention required.",
				Operator: "[WARNING] PROJ-1: escalation.ci_failure\nCI fix retries exhausted\n\nSortie attempted 1 CI-fix continuation(s) on ref abc123 but CI is still failing.\n\n\nManual intervention required.",
				Public:   "CI fix retries exhausted\n\nSortie attempted 1 CI-fix continuation(s) on ref abc123 but CI is still failing.\n\n\nManual intervention required.",
			},
		},
		{
			name: "ci failure triage escalation",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventEscalationCIFailure},
			msg:  domain.NotificationMessage{Severity: "warning", Facts: domain.TriageEscalationFacts{Ref: "abc123"}},
			want: render.Text{
				Title: "PROJ-1: escalation.ci_failure", Body: "The ci triage command requested human attention for ref abc123.\n\nSortie ran the configured triage command before dispatching a continuation and the command answered \"escalate\", so no continuation was dispatched and no retry or continuation budget was spent. Manual intervention required.",
				Operator: "[WARNING] PROJ-1: escalation.ci_failure\nThe ci triage command requested human attention for ref abc123.\n\nSortie ran the configured triage command before dispatching a continuation and the command answered \"escalate\", so no continuation was dispatched and no retry or continuation budget was spent. Manual intervention required.",
				Public:   "The ci triage command requested human attention for ref abc123.\n\nSortie ran the configured triage command before dispatching a continuation and the command answered \"escalate\", so no continuation was dispatched and no retry or continuation budget was spent. Manual intervention required.",
			},
		},
		{
			name: "review comments triage escalation",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventEscalationReviewComments},
			msg:  domain.NotificationMessage{Severity: "warning", Facts: domain.TriageEscalationFacts{PRNumber: 17}},
			want: render.Text{
				Title: "PROJ-1: escalation.review_comments", Body: "The review triage command requested human attention for PR #17.\n\nSortie ran the configured triage command before dispatching a continuation and the command answered \"escalate\", so no continuation was dispatched and no retry or continuation budget was spent. Manual intervention required.",
				Operator: "[WARNING] PROJ-1: escalation.review_comments\nThe review triage command requested human attention for PR #17.\n\nSortie ran the configured triage command before dispatching a continuation and the command answered \"escalate\", so no continuation was dispatched and no retry or continuation budget was spent. Manual intervention required.",
				Public:   "The review triage command requested human attention for PR #17.\n\nSortie ran the configured triage command before dispatching a continuation and the command answered \"escalate\", so no continuation was dispatched and no retry or continuation budget was spent. Manual intervention required.",
			},
		},
		{
			name: "review comments turns exhausted",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventEscalationReviewComments},
			msg:  domain.NotificationMessage{Severity: "warning", Facts: domain.ReviewEscalationFacts{PRNumber: 17, Branch: "feature/x", Turns: 3}},
			want: render.Text{
				Title: "PROJ-1: escalation.review_comments", Body: "Review fix continuation turns exhausted for PR #17 on branch feature/x.\n3 continuation turns attempted. Remaining review comments require human attention.",
				Operator: "[WARNING] PROJ-1: escalation.review_comments\nReview fix continuation turns exhausted for PR #17 on branch feature/x.\n3 continuation turns attempted. Remaining review comments require human attention.",
				Public:   "Review fix continuation turns exhausted for PR #17 on branch feature/x.\n3 continuation turns attempted. Remaining review comments require human attention.",
			},
		},
		{
			name: "bot review triage escalation",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventEscalationBotReview},
			msg:  domain.NotificationMessage{Severity: "warning", Facts: domain.TriageEscalationFacts{PRNumber: 17}},
			want: render.Text{
				Title: "PROJ-1: escalation.bot_review", Body: "The bot-review triage command requested human attention for PR #17.\n\nSortie ran the configured triage command before dispatching a continuation and the command answered \"escalate\", so no continuation was dispatched and no retry or continuation budget was spent. Manual intervention required.",
				Operator: "[WARNING] PROJ-1: escalation.bot_review\nThe bot-review triage command requested human attention for PR #17.\n\nSortie ran the configured triage command before dispatching a continuation and the command answered \"escalate\", so no continuation was dispatched and no retry or continuation budget was spent. Manual intervention required.",
				Public:   "The bot-review triage command requested human attention for PR #17.\n\nSortie ran the configured triage command before dispatching a continuation and the command answered \"escalate\", so no continuation was dispatched and no retry or continuation budget was spent. Manual intervention required.",
			},
		},
		{
			name: "bot review turns exhausted",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventEscalationBotReview},
			msg:  domain.NotificationMessage{Severity: "warning", Facts: domain.BotReviewEscalationFacts{PRNumber: 17, Turns: 2}},
			want: render.Text{
				Title: "PROJ-1: escalation.bot_review", Body: "Sortie attempted 2 bot-review continuation turn(s) and could not resolve the automated review comments for PR #17. Remaining bot review comments require human attention.",
				Operator: "[WARNING] PROJ-1: escalation.bot_review\nSortie attempted 2 bot-review continuation turn(s) and could not resolve the automated review comments for PR #17. Remaining bot review comments require human attention.",
				Public:   "Sortie attempted 2 bot-review continuation turn(s) and could not resolve the automated review comments for PR #17. Remaining bot review comments require human attention.",
			},
		},
		{
			name: "merge conflicts triage escalation",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventEscalationMergeConflicts},
			msg:  domain.NotificationMessage{Severity: "warning", Facts: domain.TriageEscalationFacts{PRNumber: 17}},
			want: render.Text{
				Title: "PROJ-1: escalation.merge_conflicts", Body: "The merge-conflict triage command requested human attention for PR #17.\n\nSortie ran the configured triage command before dispatching a continuation and the command answered \"escalate\", so no continuation was dispatched and no retry or continuation budget was spent. Manual intervention required.",
				Operator: "[WARNING] PROJ-1: escalation.merge_conflicts\nThe merge-conflict triage command requested human attention for PR #17.\n\nSortie ran the configured triage command before dispatching a continuation and the command answered \"escalate\", so no continuation was dispatched and no retry or continuation budget was spent. Manual intervention required.",
				Public:   "The merge-conflict triage command requested human attention for PR #17.\n\nSortie ran the configured triage command before dispatching a continuation and the command answered \"escalate\", so no continuation was dispatched and no retry or continuation budget was spent. Manual intervention required.",
			},
		},
		{
			name: "merge conflicts retries exhausted",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventEscalationMergeConflicts},
			msg:  domain.NotificationMessage{Severity: "warning", Facts: domain.MergeConflictFacts{PRNumber: 17, Attempts: 3}},
			want: render.Text{
				Title: "PROJ-1: escalation.merge_conflicts", Body: "Sortie attempted 2 merge-conflict resolution turn(s) and could not clear the conflicts for PR #17. Manual rebase required.",
				Operator: "[WARNING] PROJ-1: escalation.merge_conflicts\nSortie attempted 2 merge-conflict resolution turn(s) and could not clear the conflicts for PR #17. Manual rebase required.",
				Public:   "Sortie attempted 2 merge-conflict resolution turn(s) and could not clear the conflicts for PR #17. Manual rebase required.",
			},
		},
		{
			name: "merge conflicts escalated on first detection",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventEscalationMergeConflicts},
			msg:  domain.NotificationMessage{Severity: "warning", Facts: domain.MergeConflictFacts{PRNumber: 17, Attempts: 1}},
			want: render.Text{
				Title: "PROJ-1: escalation.merge_conflicts", Body: "Sortie attempted 0 merge-conflict resolution turn(s) and could not clear the conflicts for PR #17. Manual rebase required.",
				Operator: "[WARNING] PROJ-1: escalation.merge_conflicts\nSortie attempted 0 merge-conflict resolution turn(s) and could not clear the conflicts for PR #17. Manual rebase required.",
				Public:   "Sortie attempted 0 merge-conflict resolution turn(s) and could not clear the conflicts for PR #17. Manual rebase required.",
			},
		},
		{
			name: "auto merge retries exhausted",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventEscalationAutoMerge},
			msg:  domain.NotificationMessage{Severity: "warning", Facts: domain.AutoMergeEscalationFacts{PRNumber: 17, Turns: 3}},
			want: render.Text{
				Title: "PROJ-1: escalation.auto_merge", Body: "Sortie auto_merge attempted 3 time(s) and could not complete the merge for PR #17. Manual merge required.",
				Operator: "[WARNING] PROJ-1: escalation.auto_merge\nSortie auto_merge attempted 3 time(s) and could not complete the merge for PR #17. Manual merge required.",
				Public:   "Sortie auto_merge attempted 3 time(s) and could not complete the merge for PR #17. Manual merge required.",
			},
		},
		{
			name: "merge completion transition failed",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventEscalationMergeCompletion},
			msg: domain.NotificationMessage{Severity: "warning", Facts: domain.MergeCompletionFacts{
				Owner: "acme", Repo: "repo", PRNumber: 17, TargetState: "Done", Attempts: 3,
			}},
			want: render.Text{
				Title: "PROJ-1: escalation.merge_completion", Body: "Sortie attempted 3 time(s) and could not transition the issue to \"Done\" after PR #17 (acme/repo) merged. Manual transition required.",
				Operator: "[WARNING] PROJ-1: escalation.merge_completion\nSortie attempted 3 time(s) and could not transition the issue to \"Done\" after PR #17 (acme/repo) merged. Manual transition required.",
				Public:   "Sortie attempted 3 time(s) and could not transition the issue to \"Done\" after PR #17 (acme/repo) merged. Manual transition required.",
			},
		},
		{
			name: "merge completion missing merge commit",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventEscalationMergeCompletion},
			msg: domain.NotificationMessage{Severity: "warning", Facts: domain.MergeCompletionMissingSHAFacts{
				Owner: "acme", Repo: "repo", PRNumber: 17, TargetState: "Done", Waited: 150*time.Second + 600*time.Millisecond,
			}},
			want: render.Text{
				Title: "PROJ-1: escalation.merge_completion", Body: "Sortie waited 2m31s for acme/repo PR #17: the pull request is reported merged but no merge commit identifier was provided. Sortie keeps watching and transitions this issue to \"Done\" if the forge reports the commit. Verify the merge in the forge and transition this issue manually if appropriate.",
				Operator: "[WARNING] PROJ-1: escalation.merge_completion\nSortie waited 2m31s for acme/repo PR #17: the pull request is reported merged but no merge commit identifier was provided. Sortie keeps watching and transitions this issue to \"Done\" if the forge reports the commit. Verify the merge in the forge and transition this issue manually if appropriate.",
				Public:   "Sortie waited 2m31s for acme/repo PR #17: the pull request is reported merged but no merge commit identifier was provided. Sortie keeps watching and transitions this issue to \"Done\" if the forge reports the commit. Verify the merge in the forge and transition this issue manually if appropriate.",
			},
		},
		{
			name: "auto merged with a merge commit",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventAutoMergeMerged},
			msg: domain.NotificationMessage{Severity: "info", Facts: domain.AutoMergedFacts{
				Owner: "acme", Repo: "repo", PRNumber: 17, Strategy: domain.StrategySquash, SHA: "0123abc",
			}},
			want: render.Text{
				Title: "PROJ-1: auto_merge.merged", Body: "Sortie auto-merged PR #17 (acme/repo).\nStrategy: squash.\nMerge commit: 0123abc.",
				Operator: "[INFO] PROJ-1: auto_merge.merged\nSortie auto-merged PR #17 (acme/repo).\nStrategy: squash.\nMerge commit: 0123abc.",
				Public:   "Sortie auto-merged PR #17 (acme/repo).\nStrategy: squash.\nMerge commit: 0123abc.",
			},
		},
		{
			name: "auto merged without a merge commit",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventAutoMergeMerged},
			msg: domain.NotificationMessage{Severity: "info", Facts: domain.AutoMergedFacts{
				Owner: "acme", Repo: "repo", PRNumber: 17, Strategy: domain.StrategyMerge,
			}},
			want: render.Text{
				Title: "PROJ-1: auto_merge.merged", Body: "Sortie auto-merged PR #17 (acme/repo).\nStrategy: merge.",
				Operator: "[INFO] PROJ-1: auto_merge.merged\nSortie auto-merged PR #17 (acme/repo).\nStrategy: merge.",
				Public:   "Sortie auto-merged PR #17 (acme/repo).\nStrategy: merge.",
			},
		},
		{
			name: "budget held with every figure complete",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventBudgetHeld},
			msg: domain.NotificationMessage{Severity: "warning", Facts: domain.BudgetHeldFacts{
				Reason: domain.BudgetHoldReasonMoney, CeilingSetting: "agent.max_budget_usd",
				UsedSessions: 3, BudgetSessions: 4,
				UsedTokens: new(int64(1200)), BudgetTokens: 5000, TokensComplete: true,
				StoppedInFlight: new(2),
				UsedUSD:         new(1234.5), UsedUSDComplete: new(true), BudgetUSD: 2000,
				ExhaustedAt: exhaustedAt,
			}},
			want: render.Text{
				Title: "PROJ-1: budget.held", Body: "Sortie stopped dispatching this issue.\nRecorded: 2026-06-10T14:03:05Z\nCeiling: money budget (agent.max_budget_usd)\nEstimated cost: $1,234.50 of $2,000.00\nTokens: 1200 of 5000\nSessions: 3 of 4\nStopped in flight: 2 sessions\nRaising agent.max_budget_usd raises this ceiling.",
				Operator: "[WARNING] PROJ-1: budget.held\nSortie stopped dispatching this issue.\nRecorded: 2026-06-10T14:03:05Z\nCeiling: money budget (agent.max_budget_usd)\nEstimated cost: $1,234.50 of $2,000.00\nTokens: 1200 of 5000\nSessions: 3 of 4\nStopped in flight: 2 sessions\nRaising agent.max_budget_usd raises this ceiling.",
				Public:   "Sortie stopped dispatching this issue.\nRecorded: 2026-06-10T14:03:05Z\nCeiling: money budget (agent.max_budget_usd)\nEstimated cost: $1,234.50 of $2,000.00\nTokens: 1200 of 5000\nSessions: 3 of 4\nStopped in flight: 2 sessions\nRaising agent.max_budget_usd raises this ceiling.",
			},
		},
		{
			name: "budget held with lower-bound spend",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventBudgetHeld},
			msg: domain.NotificationMessage{Severity: "warning", Facts: domain.BudgetHeldFacts{
				Reason: domain.BudgetHoldReasonToken, CeilingSetting: "agent.max_tokens",
				UsedTokens: new(int64(900)), BudgetTokens: 1000,
				StoppedInFlight: new(1),
				UsedUSD:         new(0.25), UsedUSDComplete: new(false), BudgetUSD: 1,
				ExhaustedAt: exhaustedAt,
			}},
			want: render.Text{
				Title: "PROJ-1: budget.held", Body: "Sortie stopped dispatching this issue.\nRecorded: 2026-06-10T14:03:05Z\nCeiling: token budget (agent.max_tokens)\nEstimated cost: at least $0.25 of $1.00\nTokens: at least 900 of 1000\nStopped in flight: 1 session\nRaising agent.max_tokens raises this ceiling.",
				Operator: "[WARNING] PROJ-1: budget.held\nSortie stopped dispatching this issue.\nRecorded: 2026-06-10T14:03:05Z\nCeiling: token budget (agent.max_tokens)\nEstimated cost: at least $0.25 of $1.00\nTokens: at least 900 of 1000\nStopped in flight: 1 session\nRaising agent.max_tokens raises this ceiling.",
				Public:   "Sortie stopped dispatching this issue.\nRecorded: 2026-06-10T14:03:05Z\nCeiling: token budget (agent.max_tokens)\nEstimated cost: at least $0.25 of $1.00\nTokens: at least 900 of 1000\nStopped in flight: 1 session\nRaising agent.max_tokens raises this ceiling.",
			},
		},
		{
			name: "budget held with unmeasured spend and an unknown reason",
			env:  domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventBudgetHeld},
			msg: domain.NotificationMessage{Severity: "warning", Facts: domain.BudgetHeldFacts{
				Reason:     "other",
				UsedTokens: new(int64(0)), BudgetTokens: 1000,
				StoppedInFlight: new(0),
				UsedUSD:         new(0.0), BudgetUSD: 1,
				ExhaustedAt: exhaustedAt,
			}},
			want: render.Text{
				Title: "PROJ-1: budget.held", Body: "Sortie stopped dispatching this issue.\nRecorded: 2026-06-10T14:03:05Z\nEstimated cost: unknown of $1.00\nTokens: not measured of 1000",
				Operator: "[WARNING] PROJ-1: budget.held\nSortie stopped dispatching this issue.\nRecorded: 2026-06-10T14:03:05Z\nEstimated cost: unknown of $1.00\nTokens: not measured of 1000",
				Public:   "Sortie stopped dispatching this issue.\nRecorded: 2026-06-10T14:03:05Z\nEstimated cost: unknown of $1.00\nTokens: not measured of 1000",
			},
		},
		{
			name: "stage not advanced when the label could not be added",
			env: domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventStageNotAdvanced, Stage: domain.StageTransition{
				SourceRule: "todo", TargetRule: "review", ChainID: "chain-1", HopCount: 1, Reason: "failed",
			}},
			msg: domain.NotificationMessage{Severity: "warning", Facts: domain.StageFacts{}},
			want: render.Text{
				Title: "PROJ-1: stage.not_advanced", Body: "Sortie did not advance the issue to the next stage.\nFrom: todo\nTo: review\nReason: the next stage's label could not be added to the issue\nHop count: 1\nChain: chain-1",
				Operator: "[WARNING] PROJ-1: stage.not_advanced\nSortie did not advance the issue to the next stage.\nFrom: todo\nTo: review\nReason: the next stage's label could not be added to the issue\nHop count: 1\nChain: chain-1",
				Public:   "Sortie did not advance the issue to the next stage.\nFrom: todo\nTo: review\nReason: the next stage's label could not be added to the issue\nHop count: 1\nChain: chain-1",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := render.Notification(domain.Notification{Envelope: tt.env, Message: tt.msg})

			if got != tt.want {
				t.Errorf("Notification(%s) = %+v, want %+v", tt.name, got, tt.want)
			}
		})
	}
}
