package orchestrator

import (
	"fmt"
	"slices"
	"testing"

	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/domain"
)

func queued(id string, rank, day int, labels ...string) domain.Issue {
	issue := candidate(id, id, labels...)
	if rank > 0 {
		issue.PriorityRank = &rank
	}
	if day > 0 {
		issue.CreatedAt = fmt.Sprintf("2025-01-%02dT00:00:00Z", day)
	}
	return issue
}

func inState(state string, issue domain.Issue) domain.Issue {
	issue.State = state
	return issue
}

func prioritized(name string, issue domain.Issue) domain.Issue {
	issue.PriorityName = name
	return issue
}

func identifiers(issues []domain.Issue) []string {
	ids := make([]string, len(issues))
	for i, issue := range issues {
		ids[i] = issue.Identifier
	}
	return ids
}

func TestSortForDispatch(t *testing.T) {
	t.Parallel()

	names := func(written ...string) *config.PriorityPredicate {
		return &config.PriorityPredicate{Op: "name", Names: written}
	}

	tests := []struct {
		name  string
		rules []config.DispatchRule
		order []config.CandidateEntry
		input []domain.Issue
		want  []string
	}{
		{name: "no candidates"},
		{
			name: "no list: rank, age, identifier, whatever the state and the priority number",
			input: []domain.Issue{
				queued("none-undated", 0, 0),
				{ID: "none-numbered", Identifier: "none-numbered", Priority: new(1), CreatedAt: "2025-01-01T00:00:00Z"},
				inState("In Review", queued("rank2", 2, 1)),
				queued("rank1-undated", 1, 0),
				queued("rank1-day2-b", 1, 2),
				inState("Ready", queued("rank1-day2-a", 1, 2)),
				queued("rank1-day1", 1, 1),
			},
			want: []string{"rank1-day1", "rank1-day2-a", "rank1-day2-b", "rank1-undated", "rank2", "none-numbered", "none-undated"},
		},
		{
			name: "a label ladder with rest before low: the first entry met wins, in any letter case",
			order: []config.CandidateEntry{
				{Labels: []string{"Priority/Urgent"}},
				{Labels: []string{"priority/HIGH"}},
				{Rest: true},
				{Labels: []string{"priority/low"}},
			},
			input: []domain.Issue{
				queued("low", 1, 1, "priority/low"),
				queued("unmarked", 0, 2),
				queued("high", 2, 3, "priority/high"),
				queued("urgent-and-low", 3, 4, "priority/low", "priority/urgent"),
			},
			want: []string{"urgent-and-low", "high", "unmarked", "low"},
		},
		{
			name: "a priority ladder with rest before low, names in any letter case",
			order: []config.CandidateEntry{
				{Priority: names("urgent", "HIGH", "Medium")},
				{Rest: true},
				{Priority: names("low")},
			},
			input: []domain.Issue{
				prioritized("Low", queued("low", 4, 1)),
				queued("unmarked", 0, 2),
				prioritized("Medium", queued("medium", 3, 3)),
				prioritized("High", queued("high", 2, 4)),
				prioritized("Urgent", queued("urgent", 1, 5)),
			},
			want: []string{"urgent", "high", "medium", "unmarked", "low"},
		},
		{
			name: "listed states first in list order, the rest by rank",
			order: []config.CandidateEntry{
				{States: []string{"Ready to Deploy"}},
				{States: []string{"IN QA"}},
			},
			input: []domain.Issue{
				queued("todo", 1, 1),
				inState("Backlog", queued("backlog", 2, 1)),
				inState("In QA", queued("qa", 0, 2)),
				inState("ready to deploy", queued("deploy", 0, 3)),
			},
			want: []string{"deploy", "qa", "todo", "backlog"},
		},
		{
			name:  "two states in one entry, then rank, then age",
			order: []config.CandidateEntry{{States: []string{"In UAT", "In QA"}}},
			input: []domain.Issue{
				queued("todo", 1, 1),
				inState("In QA", queued("qa-rank2", 2, 1)),
				inState("In QA", queued("qa-day3", 1, 3)),
				inState("In UAT", queued("uat-day2", 1, 2)),
			},
			want: []string{"uat-day2", "qa-day3", "qa-rank2", "todo"},
		},
		{
			name: "state and labels in one entry must both hold",
			order: []config.CandidateEntry{
				{States: []string{"In QA"}, Labels: []string{"hotfix"}},
				{States: []string{"In QA"}},
			},
			input: []domain.Issue{
				queued("todo-hotfix", 1, 1, "hotfix"),
				inState("In QA", queued("qa", 1, 2)),
				inState("In QA", queued("qa-hotfix", 2, 3, "hotfix")),
			},
			want: []string{"qa-hotfix", "qa", "todo-hotfix"},
		},
		{
			name: "a rule's match or stage label, whichever rule runs the issue",
			rules: []config.DispatchRule{
				{Name: "bugs", Match: config.DispatchMatch{Labels: []string{"bug"}}},
				{Name: "incident", Match: config.DispatchMatch{Labels: []string{"incident"}}},
				{Name: "deploy", Stage: "Stage-Deploy"},
			},
			order: []config.CandidateEntry{{Rules: []string{"incident"}}, {Rules: []string{"deploy"}}},
			input: []domain.Issue{
				queued("plain", 1, 1),
				queued("staged", 3, 2, "stage-deploy"),
				queued("incident-run-by-bugs", 2, 3, "bug", "incident"),
			},
			want: []string{"incident-run-by-bugs", "staged", "plain"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			before := identifiers(tt.input)

			got := SortForDispatch(tt.input, config.DispatchConfig{Rules: tt.rules, CandidateOrder: tt.order})

			if tt.want == nil && got != nil {
				t.Fatalf("SortForDispatch() = %v, want nil", identifiers(got))
			}
			if ids := identifiers(got); !slices.Equal(ids, tt.want) {
				t.Errorf("SortForDispatch(%v) = %v, want %v", before, ids, tt.want)
			}
			if after := identifiers(tt.input); !slices.Equal(after, before) {
				t.Errorf("SortForDispatch() changed its input to %v, want %v", after, before)
			}
		})
	}
}

func TestHandleTick_CandidateOrder(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		older    domain.Issue
		newer    domain.Issue
		wantKind string
	}{
		{
			name:     "the newer issue labeled urgent, on the stronger agent",
			older:    queued("OLD-1", 0, 1),
			newer:    queued("NEW-2", 0, 2, "urgent"),
			wantKind: "kind-b",
		},
		{
			name:     "the newer issue in a listed late state, at equal priority",
			older:    queued("OLD-1", 1, 1),
			newer:    inState("Ready to Deploy", queued("NEW-2", 1, 2)),
			wantKind: "kind-a",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := runConfig(t, map[string]any{
				"agent": map[string]any{"kind": "kind-a", "command": "a-cmd"},
				"dispatch": map[string]any{
					"rules":           []any{map[string]any{"name": "urgent", "match": map[string]any{"labels": []any{"urgent"}}, "agent": "kind-b"}},
					"candidate_order": []any{map[string]any{"rule": "urgent"}, map[string]any{"state": "Ready to Deploy"}},
				},
			})
			cfg.Agent.MaxConcurrentAgents = 1
			cfg.Tracker.ActiveStates = []string{"To Do", "Ready to Deploy"}
			h := newRunHarness(t, cfg, "kind-a", "kind-b")
			h.tracker.candidates = []domain.Issue{tt.older, tt.newer}
			h.build()
			h.state.Running["busy"] = &RunningEntry{Issue: candidate("busy", "BUSY-1")}
			h.o.handleTick(t.Context())
			requireHeld(t, h, tt.newer.ID, SkipAgentSlotsFull)
			delete(h.state.Running, "busy")

			h.o.handleTick(t.Context())
			h.state.WorkerWg.Wait()

			if got := startedWorkspaces(h); !slices.Equal(got, []string{tt.newer.Identifier}) {
				t.Fatalf("sessions started in workspaces = %v, want [%s]", got, tt.newer.Identifier)
			}
			if kind, _ := sessionOfWorkspace(t, h.started(), tt.newer.Identifier); kind != tt.wantKind {
				t.Errorf("handleTick() started %s on %q, want %q", tt.newer.Identifier, kind, tt.wantKind)
			}
		})
	}
}
