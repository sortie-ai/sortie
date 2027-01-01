package config

import "testing"

func TestParseCandidateOrder(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		entries   []any
		wantField string
	}{
		{
			name:    "an entry after rest",
			entries: []any{"rest", map[string]any{"labels": "chore"}},
		},
		{
			name: "a number condition after a name",
			entries: []any{
				map[string]any{"priority": "Urgent"},
				map[string]any{"priority": map[string]any{"lte": 2}},
			},
		},
		{
			name: "an entry an earlier one takes whole",
			entries: []any{
				map[string]any{"labels": []any{"Bug", "chore"}},
				map[string]any{"labels": "bug", "state": "Todo"},
			},
			wantField: "dispatch.candidate_order[1]",
		},
		{
			name:      "a second rest",
			entries:   []any{"rest", "rest"},
			wantField: "dispatch.candidate_order[1]",
		},
		{
			name:      "an unknown rule",
			entries:   []any{map[string]any{"rule": "incidnet"}},
			wantField: "dispatch.candidate_order[0].rule[0]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			raw := map[string]any{"dispatch": map[string]any{"candidate_order": tt.entries}}

			got, err := BuildDispatchConfig(raw, mkDispatchDir(t), alwaysRegistered, "")

			if tt.wantField != "" {
				if ce := requireConfigError(t, err); ce.Field != tt.wantField {
					t.Errorf("BuildDispatchConfig(candidate_order=%v) ConfigError.Field = %q, want %q", tt.entries, ce.Field, tt.wantField)
				}
				return
			}
			if err != nil {
				t.Fatalf("BuildDispatchConfig(candidate_order=%v) error = %v, want nil", tt.entries, err)
			}
			if len(got.CandidateOrder) != len(tt.entries) {
				t.Errorf("BuildDispatchConfig(candidate_order=%v) CandidateOrder = %+v, want %d entries", tt.entries, got.CandidateOrder, len(tt.entries))
			}
		})
	}
}
