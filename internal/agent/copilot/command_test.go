package copilot

import "testing"

func TestParsePassthroughConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		config map[string]any
		want   passthroughConfig
	}{
		{
			name:   "empty config produces zero-value struct",
			config: map[string]any{},
			want:   passthroughConfig{},
		},
		{
			name:   "nil config produces zero-value struct",
			config: nil,
			want:   passthroughConfig{},
		},
		{
			name: "all fields set",
			config: map[string]any{
				"model":                   "gpt-5",
				"max_autopilot_continues": float64(25), // JSON numbers decode as float64
				"agent":                   "custom-agent",
				"allowed_tools":           "bash edit_file",
				"denied_tools":            "ask_user",
				"available_tools":         "bash",
				"excluded_tools":          "web_fetch",
				"mcp_config":              "/path/to/mcp.json",
				"disable_builtin_mcps":    true,
				"no_custom_instructions":  true,
				"experimental":            true,
			},
			want: passthroughConfig{
				Model:                 "gpt-5",
				MaxAutopilotContinues: 25,
				Agent:                 "custom-agent",
				AllowedTools:          "bash edit_file",
				DeniedTools:           "ask_user",
				AvailableTools:        "bash",
				ExcludedTools:         "web_fetch",
				MCPConfig:             "/path/to/mcp.json",
				DisableBuiltinMCPs:    true,
				NoCustomInstructions:  true,
				Experimental:          true,
			},
		},
		{
			name:   "partial config only model",
			config: map[string]any{"model": "claude-opus-4.6"},
			want:   passthroughConfig{Model: "claude-opus-4.6"},
		},
		{
			name:   "integer max_autopilot_continues accepted",
			config: map[string]any{"max_autopilot_continues": int(10)},
			want:   passthroughConfig{MaxAutopilotContinues: 10},
		},
		{
			name:   "fractional float for int field returns default zero",
			config: map[string]any{"max_autopilot_continues": float64(12.5)},
			want:   passthroughConfig{},
		},
		{
			name:   "wrong type for bool field produces false",
			config: map[string]any{"experimental": "yes"},
			want:   passthroughConfig{},
		},
		{
			name:   "bool fields default to false when absent",
			config: map[string]any{"model": "m"},
			want:   passthroughConfig{Model: "m"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, fault := parsePassthroughConfig(tt.config)
			if fault != nil {
				t.Fatalf("parsePassthroughConfig: %v", fault)
			}
			if got != tt.want {
				t.Errorf("parsePassthroughConfig() =\n  %+v\nwant\n  %+v", got, tt.want)
			}
		})
	}

	keys := []string{
		"model",
		"agent",
		"allowed_tools",
		"denied_tools",
		"available_tools",
		"excluded_tools",
		"mcp_config",
	}

	for _, key := range keys {
		t.Run("wrong type for "+key+" reports a fault", func(t *testing.T) {
			t.Parallel()
			pt, fault := parsePassthroughConfig(map[string]any{key: 42})
			if fault == nil {
				t.Fatalf("parsePassthroughConfig(%s=42): got nil fault, want non-nil", key)
			}
			if fault.Key != key {
				t.Errorf("parsePassthroughConfig(%s=42) fault.Key = %q, want %q", key, fault.Key, key)
			}
			if pt != (passthroughConfig{}) {
				t.Errorf("parsePassthroughConfig(%s=42) passthroughConfig = %+v, want zero value", key, pt)
			}
		})
	}
}
