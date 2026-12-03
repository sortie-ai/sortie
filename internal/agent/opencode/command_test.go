package opencode

import (
	"encoding/json"
	"testing"
)

func TestParsePassthroughConfig_TypeFault(t *testing.T) {
	t.Parallel()

	keys := []string{"model", "agent", "variant"}

	for _, key := range keys {
		t.Run(key, func(t *testing.T) {
			t.Parallel()

			pt, fault := parsePassthroughConfig(map[string]any{key: 123})

			if fault == nil {
				t.Fatalf("parsePassthroughConfig(%s=123) fault = nil, want non-nil", key)
			}
			if fault.Key != key {
				t.Errorf("parsePassthroughConfig(%s=123) fault.Key = %q, want %q", key, fault.Key, key)
			}
			wantErr := key + ": expected string, got integer"
			if fault.Error() != wantErr {
				t.Errorf("parsePassthroughConfig(%s=123) fault.Error() = %q, want %q", key, fault.Error(), wantErr)
			}
			if pt.Model != "" || pt.Agent != "" || pt.Variant != "" || pt.AllowedTools != nil || pt.DeniedTools != nil {
				t.Errorf("parsePassthroughConfig(%s=123) passthroughConfig = %+v, want zero value", key, pt)
			}
		})
	}
}

func TestWorkingPermissionPolicy(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		pt       passthroughConfig
		wantPerm string
	}{
		{name: "bypass on without lists carries no policy", pt: passthroughConfig{DangerousSkipPermissions: true}},
		{name: "bypass off without lists denies every tool", wantPerm: `{"*":"deny"}`},
		{
			name:     "bypass off with allowed_tools asks first, allows the listed tool and denies the other known keys",
			pt:       passthroughConfig{AllowedTools: []string{"read"}},
			wantPerm: `{"*":"deny","bash":"deny","codesearch":"deny","doom_loop":"deny","edit":"deny","external_directory":"deny","glob":"deny","grep":"deny","list":"deny","lsp":"deny","opencode_list_mcp_resources":"deny","opencode_models":"deny","opencode_read_mcp_resource":"deny","opencode_session_move":"deny","opencode_session_rename":"deny","question":"deny","read":"allow","skill":"deny","task":"deny","todowrite":"deny","webfetch":"deny","websearch":"deny"}`,
		},
		{
			name:     "bypass off with denied_tools only keeps the denies and asks for the rest",
			pt:       passthroughConfig{DeniedTools: []string{"bash"}},
			wantPerm: `{"*":"deny","bash":"deny"}`,
		},
		{
			name:     "a denied list entry keeps its own action beside the base ask",
			pt:       passthroughConfig{DeniedTools: []string{"external_directory"}},
			wantPerm: `{"*":"deny","external_directory":"deny"}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			policy := workingPermissionPolicy(tt.pt)

			if tt.wantPerm == "" {
				if policy != nil {
					t.Fatalf("workingPermissionPolicy(%+v) = %v, want nil", tt.pt, policy)
				}
				return
			}
			encoded, err := json.Marshal(policy)
			if err != nil {
				t.Fatalf("json.Marshal(%v): %v", policy, err)
			}
			if got := string(encoded); got != tt.wantPerm {
				t.Errorf("workingPermissionPolicy(%+v) = %s, want %s", tt.pt, got, tt.wantPerm)
			}
		})
	}
}
