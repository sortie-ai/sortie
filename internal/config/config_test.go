package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/redact"
)

func TestNewServiceConfig(t *testing.T) {
	t.Run("Defaults/EmptyMap", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		assertIntEqual(t, "Polling.IntervalMS", 30000, cfg.Polling.IntervalMS)
		if !strings.HasSuffix(cfg.Workspace.Root, "sortie_workspaces") {
			t.Errorf("Workspace.Root = %q, want suffix sortie_workspaces", cfg.Workspace.Root)
		}
		assertIntEqual(t, "Hooks.TimeoutMS", 60000, cfg.Hooks.TimeoutMS)
		assertStringEqual(t, "Agent.Kind", "claude-code", cfg.Agent.Kind)
		assertIntEqual(t, "Agent.TurnTimeoutMS", 3600000, cfg.Agent.TurnTimeoutMS)
		assertIntEqual(t, "Agent.ReadTimeoutMS", 5000, cfg.Agent.ReadTimeoutMS)
		assertIntEqual(t, "Agent.StallTimeoutMS", 300000, cfg.Agent.StallTimeoutMS)
		assertIntEqual(t, "Agent.MaxConcurrentAgents", 10, cfg.Agent.MaxConcurrentAgents)
		assertIntEqual(t, "Agent.MaxTurns", 20, cfg.Agent.MaxTurns)
		assertIntEqual(t, "Agent.MaxRetryBackoffMS", 300000, cfg.Agent.MaxRetryBackoffMS)
		if cfg.Agent.MaxConcurrentByState == nil {
			t.Error("Agent.MaxConcurrentByState is nil, want empty map")
		}
		if len(cfg.Agent.MaxConcurrentByState) != 0 {
			t.Errorf("Agent.MaxConcurrentByState has %d entries, want 0", len(cfg.Agent.MaxConcurrentByState))
		}
		if cfg.extensions == nil {
			t.Error("extensions is nil, want empty map")
		}
	})

	t.Run("Defaults/NilMap", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertIntEqual(t, "Polling.IntervalMS", 30000, cfg.Polling.IntervalMS)
		assertStringEqual(t, "Agent.Kind", "claude-code", cfg.Agent.Kind)
	})

	t.Run("FullRoundTrip", func(t *testing.T) {
		t.Setenv("TEST_API_KEY", "tok_abc")

		raw := map[string]any{
			"tracker": map[string]any{
				"kind":            "jira",
				"endpoint":        "https://jira.example.com",
				"api_key":         "$TEST_API_KEY",
				"project":         "PROJ",
				"active_states":   []any{"To Do", "In Progress"},
				"terminal_states": []any{"Done"},
			},
			"polling": map[string]any{
				"interval_ms": 15000,
			},
			"workspace": map[string]any{
				"root": "/tmp/test_workspaces",
			},
			"hooks": map[string]any{
				"after_create":  "echo created",
				"before_run":    "echo before",
				"after_run":     "echo after",
				"before_remove": "echo removing",
				"timeout_ms":    30000,
			},
			"agent": map[string]any{
				"kind":                           "codex",
				"command":                        "codex --run",
				"turn_timeout_ms":                1800000,
				"read_timeout_ms":                3000,
				"stall_timeout_ms":               120000,
				"max_concurrent_agents":          5,
				"max_turns":                      10,
				"max_retry_backoff_ms":           600000,
				"max_concurrent_agents_by_state": map[string]any{"In Progress": 3, "Review": 1},
			},
			"db_path": "/data/sortie.db",
		}

		cfg, err := NewServiceConfig(raw)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		assertStringEqual(t, "Tracker.Kind", "jira", cfg.Tracker.Kind)
		assertStringEqual(t, "Tracker.Endpoint", "https://jira.example.com", cfg.Tracker.Endpoint)
		assertStringEqual(t, "Tracker.APIKey", "tok_abc", cfg.Tracker.APIKey)
		assertStringEqual(t, "Tracker.Project", "PROJ", cfg.Tracker.Project)
		assertStringSliceEqual(t, "Tracker.ActiveStates", []string{"To Do", "In Progress"}, cfg.Tracker.ActiveStates)
		assertStringSliceEqual(t, "Tracker.TerminalStates", []string{"Done"}, cfg.Tracker.TerminalStates)

		assertIntEqual(t, "Polling.IntervalMS", 15000, cfg.Polling.IntervalMS)
		assertStringEqual(t, "Workspace.Root", "/tmp/test_workspaces", cfg.Workspace.Root)

		assertStringEqual(t, "Hooks.AfterCreate", "echo created", cfg.Hooks.AfterCreate)
		assertStringEqual(t, "Hooks.BeforeRun", "echo before", cfg.Hooks.BeforeRun)
		assertStringEqual(t, "Hooks.AfterRun", "echo after", cfg.Hooks.AfterRun)
		assertStringEqual(t, "Hooks.BeforeRemove", "echo removing", cfg.Hooks.BeforeRemove)
		assertIntEqual(t, "Hooks.TimeoutMS", 30000, cfg.Hooks.TimeoutMS)

		assertStringEqual(t, "Agent.Kind", "codex", cfg.Agent.Kind)
		assertStringEqual(t, "Agent.Command", "codex --run", cfg.Agent.Command)
		assertIntEqual(t, "Agent.TurnTimeoutMS", 1800000, cfg.Agent.TurnTimeoutMS)
		assertIntEqual(t, "Agent.ReadTimeoutMS", 3000, cfg.Agent.ReadTimeoutMS)
		assertIntEqual(t, "Agent.StallTimeoutMS", 120000, cfg.Agent.StallTimeoutMS)
		assertIntEqual(t, "Agent.MaxConcurrentAgents", 5, cfg.Agent.MaxConcurrentAgents)
		assertIntEqual(t, "Agent.MaxTurns", 10, cfg.Agent.MaxTurns)
		assertIntEqual(t, "Agent.MaxRetryBackoffMS", 600000, cfg.Agent.MaxRetryBackoffMS)
		assertIntEqual(t, "ByState[in progress]", 3, cfg.Agent.MaxConcurrentByState["in progress"])
		assertIntEqual(t, "ByState[review]", 1, cfg.Agent.MaxConcurrentByState["review"])

		assertStringEqual(t, "DBPath", "/data/sortie.db", cfg.DBPath)
	})

	t.Run("EnvResolution/DollarVar", func(t *testing.T) {
		t.Setenv("MY_TOKEN", "secret123")
		cfg, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{"api_key": "$MY_TOKEN"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertStringEqual(t, "Tracker.APIKey", "secret123", cfg.Tracker.APIKey)
	})

	t.Run("EnvResolution/BraceSyntax", func(t *testing.T) {
		t.Setenv("MY_TOKEN", "secret123")
		cfg, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{"api_key": "${MY_TOKEN}"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertStringEqual(t, "Tracker.APIKey", "secret123", cfg.Tracker.APIKey)
	})

	t.Run("EnvResolution/Embedded", func(t *testing.T) {
		t.Setenv("MY_TOKEN", "secret123")
		cfg, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{"api_key": "Bearer $MY_TOKEN"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertStringEqual(t, "Tracker.APIKey", "Bearer secret123", cfg.Tracker.APIKey)
	})

	t.Run("EnvResolution/EndpointWholeVar", func(t *testing.T) {
		t.Setenv("JIRA_URL", "https://jira.example.com/rest/api/3")
		cfg, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{"endpoint": "$JIRA_URL"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertStringEqual(t, "Tracker.Endpoint", "https://jira.example.com/rest/api/3", cfg.Tracker.Endpoint)
	})

	t.Run("EnvResolution/EndpointPreservesInlineVar", func(t *testing.T) {
		t.Setenv("JIRA_HOST", "jira.example.com")
		cfg, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{"endpoint": "https://$JIRA_HOST/rest/api/3"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// Inline $VAR in URIs must NOT be expanded.
		assertStringEqual(t, "Tracker.Endpoint", "https://$JIRA_HOST/rest/api/3", cfg.Tracker.Endpoint)
	})

	t.Run("EnvResolution/UnsetVar", func(t *testing.T) {
		cfg, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{"api_key": "$UNSET_VAR_XYZ_SORTIE_TEST"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertStringEqual(t, "Tracker.APIKey", "", cfg.Tracker.APIKey)
	})

	t.Run("PathExpansion/Tilde", func(t *testing.T) {
		t.Parallel()
		home, err := os.UserHomeDir()
		if err != nil {
			t.Skip("cannot determine home directory")
		}
		cfg, err := NewServiceConfig(map[string]any{
			"workspace": map[string]any{"root": "~/workspaces"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := filepath.Join(home, "workspaces")
		assertStringEqual(t, "Workspace.Root", want, cfg.Workspace.Root)
	})

	t.Run("PathExpansion/EnvVar", func(t *testing.T) {
		t.Setenv("WORK_DIR", "/tmp/my_workspaces")
		cfg, err := NewServiceConfig(map[string]any{
			"workspace": map[string]any{"root": "$WORK_DIR"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertStringEqual(t, "Workspace.Root", "/tmp/my_workspaces", cfg.Workspace.Root)
	})

	t.Run("PathExpansion/TildeWithEnvVar", func(t *testing.T) {
		home, err := os.UserHomeDir()
		if err != nil {
			t.Skip("cannot determine home directory")
		}
		t.Setenv("SORTIE_TEST_ENV", "staging")
		cfg, err := NewServiceConfig(map[string]any{
			"workspace": map[string]any{"root": "~/workspaces/$SORTIE_TEST_ENV"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := filepath.Join(home, "workspaces", "staging")
		assertStringEqual(t, "Workspace.Root", want, cfg.Workspace.Root)
	})

	t.Run("Coercion/StringToInt", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"polling": map[string]any{"interval_ms": "5000"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertIntEqual(t, "Polling.IntervalMS", 5000, cfg.Polling.IntervalMS)
	})

	t.Run("Coercion/Float64ToInt", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"max_concurrent_agents": float64(5)},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertIntEqual(t, "Agent.MaxConcurrentAgents", 5, cfg.Agent.MaxConcurrentAgents)
	})

	t.Run("Coercion/InvalidString", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"polling": map[string]any{"interval_ms": "notanumber"},
		})
		assertConfigErrorField(t, err, "polling.interval_ms")
	})

	t.Run("Coercion/FractionalFloat64Rejected", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"polling": map[string]any{"interval_ms": float64(0.9)},
		})
		assertConfigErrorField(t, err, "polling.interval_ms")
	})

	t.Run("Coercion/Int64InRange", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"polling": map[string]any{"interval_ms": int64(5000)},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertIntEqual(t, "Polling.IntervalMS", 5000, cfg.Polling.IntervalMS)
	})

	t.Run("Coercion/Uint64InRange", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"polling": map[string]any{"interval_ms": uint64(5000)},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertIntEqual(t, "Polling.IntervalMS", 5000, cfg.Polling.IntervalMS)
	})

	t.Run("Coercion/Uint64OutOfRange", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"polling": map[string]any{"interval_ms": uint64(9223372036854775808)},
		})
		assertConfigErrorField(t, err, "polling.interval_ms")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", ErrIntegerOutOfRange.Error(), ce.Message)
	})

	t.Run("Coercion/Float64OutOfRange", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"polling": map[string]any{"interval_ms": float64(1e20)},
		})
		assertConfigErrorField(t, err, "polling.interval_ms")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", ErrIntegerOutOfRange.Error(), ce.Message)
	})

	t.Run("Coercion/StringOutOfRange", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"polling": map[string]any{"interval_ms": "99999999999999999999"},
		})
		assertConfigErrorField(t, err, "polling.interval_ms")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", ErrIntegerOutOfRange.Error(), ce.Message)
	})

	t.Run("Coercion/NaNKeepsInvalidIntegerMessage", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"polling": map[string]any{"interval_ms": math.NaN()},
		})
		assertConfigErrorField(t, err, "polling.interval_ms")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", "invalid integer value: NaN", ce.Message)
	})

	t.Run("Coercion/BoolRejected", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"polling": map[string]any{"interval_ms": true},
		})
		assertConfigErrorField(t, err, "polling.interval_ms")
	})

	t.Run("ByStateMap/Normalization", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{
				"max_concurrent_agents_by_state": map[string]any{
					"In Progress": 3,
					"REVIEW":      2,
				},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertIntEqual(t, "ByState[in progress]", 3, cfg.Agent.MaxConcurrentByState["in progress"])
		assertIntEqual(t, "ByState[review]", 2, cfg.Agent.MaxConcurrentByState["review"])
		if len(cfg.Agent.MaxConcurrentByState) != 2 {
			t.Errorf("expected 2 entries, got %d", len(cfg.Agent.MaxConcurrentByState))
		}
	})

	t.Run("ByStateMap/IgnoresNonPositive", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{
				"max_concurrent_agents_by_state": map[string]any{
					"In Progress": 0,
					"review":      -1,
				},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(cfg.Agent.MaxConcurrentByState) != 0 {
			t.Errorf("expected empty map, got %v", cfg.Agent.MaxConcurrentByState)
		}
	})

	t.Run("ByStateMap/IgnoresNonNumeric", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{
				"max_concurrent_agents_by_state": map[string]any{
					"In Progress": "abc",
				},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(cfg.Agent.MaxConcurrentByState) != 0 {
			t.Errorf("expected empty map, got %v", cfg.Agent.MaxConcurrentByState)
		}
	})

	t.Run("ByStateMap/OutOfRangeUint64Rejected", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{
				"max_concurrent_agents_by_state": map[string]any{
					"in progress": uint64(9223372036854775808),
				},
			},
		})
		assertConfigErrorField(t, err, "agent.max_concurrent_agents_by_state.in progress")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", ErrIntegerOutOfRange.Error(), ce.Message)
	})

	t.Run("ByStateMap/OutOfRangePositiveFloat64Rejected", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{
				"max_concurrent_agents_by_state": map[string]any{
					"in progress": float64(1e20),
				},
			},
		})
		assertConfigErrorField(t, err, "agent.max_concurrent_agents_by_state.in progress")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", ErrIntegerOutOfRange.Error(), ce.Message)
	})

	t.Run("ByStateMap/OutOfRangeNegativeFloat64Rejected", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{
				"max_concurrent_agents_by_state": map[string]any{
					"in progress": float64(-1e20),
				},
			},
		})
		assertConfigErrorField(t, err, "agent.max_concurrent_agents_by_state.in progress")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", ErrIntegerOutOfRange.Error(), ce.Message)
	})

	t.Run("ByStateMap/DeterministicFirstSortedKeyNamed", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{
				"max_concurrent_agents_by_state": map[string]any{
					"zzz_last":  uint64(9223372036854775808),
					"aaa_first": float64(1e20),
				},
			},
		})
		assertConfigErrorField(t, err, "agent.max_concurrent_agents_by_state.aaa_first")
	})

	t.Run("HooksTimeout/Zero", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"hooks": map[string]any{"timeout_ms": 0},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertIntEqual(t, "Hooks.TimeoutMS", 60000, cfg.Hooks.TimeoutMS)
	})

	t.Run("HooksTimeout/Negative", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"hooks": map[string]any{"timeout_ms": -100},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertIntEqual(t, "Hooks.TimeoutMS", 60000, cfg.Hooks.TimeoutMS)
	})

	t.Run("HooksTimeout/OutOfRangeUint64Rejected", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"hooks": map[string]any{"timeout_ms": uint64(9223372036854775808)},
		})
		assertConfigErrorField(t, err, "hooks.timeout_ms")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", ErrIntegerOutOfRange.Error(), ce.Message)
	})

	t.Run("HooksTimeout/OutOfRangePositiveFloat64Rejected", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"hooks": map[string]any{"timeout_ms": float64(1e20)},
		})
		assertConfigErrorField(t, err, "hooks.timeout_ms")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", ErrIntegerOutOfRange.Error(), ce.Message)
	})

	t.Run("HooksTimeout/OutOfRangeNegativeFloat64Rejected", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"hooks": map[string]any{"timeout_ms": float64(-1e20)},
		})
		assertConfigErrorField(t, err, "hooks.timeout_ms")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", ErrIntegerOutOfRange.Error(), ce.Message)
	})

	t.Run("HooksTimeout/NegativeInRangeStillDefaults", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"hooks": map[string]any{"timeout_ms": -5},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertIntEqual(t, "Hooks.TimeoutMS", 60000, cfg.Hooks.TimeoutMS)
	})

	t.Run("extensions/Collected", func(t *testing.T) {
		t.Parallel()
		raw := map[string]any{
			"server": map[string]any{"port": 8080},
			"worker": map[string]any{"ssh_hosts": []any{"host1"}},
		}
		cfg, err := NewServiceConfig(raw)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		serverExt, ok := cfg.extensions["server"]
		if !ok {
			t.Fatal("extensions missing 'server'")
		}
		serverMap, ok := serverExt.(map[string]any)
		if !ok {
			t.Fatalf("extensions['server'] is %T, want map[string]any", serverExt)
		}
		if serverMap["port"] != 8080 {
			t.Errorf("server.port = %v, want 8080", serverMap["port"])
		}
		if _, ok := cfg.extensions["worker"]; !ok {
			t.Error("extensions missing 'worker'")
		}
	})

	t.Run("AgentCommand/PreservedAsIs", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"command": "claude --flag=$VAR"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertStringEqual(t, "Agent.Command", "claude --flag=$VAR", cfg.Agent.Command)
	})

	t.Run("States/Extracted", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"active_states": []any{"To Do", "In Progress"},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertStringSliceEqual(t, "Tracker.ActiveStates", []string{"To Do", "In Progress"}, cfg.Tracker.ActiveStates)
	})

	t.Run("StallTimeout/ZeroIsValid", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"stall_timeout_ms": 0},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertIntEqual(t, "Agent.StallTimeoutMS", 0, cfg.Agent.StallTimeoutMS)
	})

	t.Run("StallTimeout/AbsentGetsDefault", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"kind": "claude-code"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertIntEqual(t, "Agent.StallTimeoutMS", 300000, cfg.Agent.StallTimeoutMS)
	})

	t.Run("DBPath/Absent", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("NewServiceConfig({}) unexpected error: %v", err)
		}
		assertStringEqual(t, "DBPath", "", cfg.DBPath)
	})

	t.Run("DBPath/ExplicitEmptyString", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"db_path": "",
		})
		if err != nil {
			t.Fatalf("NewServiceConfig(db_path=\"\") unexpected error: %v", err)
		}
		assertStringEqual(t, "DBPath", "", cfg.DBPath)
	})

	t.Run("DBPath/AbsolutePath", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"db_path": "/data/sortie.db",
		})
		if err != nil {
			t.Fatalf("NewServiceConfig(db_path=/data/sortie.db) unexpected error: %v", err)
		}
		assertStringEqual(t, "DBPath", "/data/sortie.db", cfg.DBPath)
	})

	t.Run("DBPath/RelativePath", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"db_path": "custom.db",
		})
		if err != nil {
			t.Fatalf("NewServiceConfig(db_path=custom.db) unexpected error: %v", err)
		}
		// Config layer stores relative paths as-is; caller resolves.
		assertStringEqual(t, "DBPath", "custom.db", cfg.DBPath)
	})

	t.Run("DBPath/TildeExpansion", func(t *testing.T) {
		t.Parallel()
		home, err := os.UserHomeDir()
		if err != nil {
			t.Skip("cannot determine home directory")
		}
		cfg, err := NewServiceConfig(map[string]any{
			"db_path": "~/sortie.db",
		})
		if err != nil {
			t.Fatalf("NewServiceConfig(db_path=~/sortie.db) unexpected error: %v", err)
		}
		want := filepath.Join(home, "sortie.db")
		assertStringEqual(t, "DBPath", want, cfg.DBPath)
	})

	t.Run("DBPath/EnvVar", func(t *testing.T) {
		t.Setenv("SORTIE_TEST_DB_PATH", "/tmp/test.db")
		cfg, err := NewServiceConfig(map[string]any{
			"db_path": "$SORTIE_TEST_DB_PATH",
		})
		if err != nil {
			t.Fatalf("NewServiceConfig(db_path=$SORTIE_TEST_DB_PATH) unexpected error: %v", err)
		}
		assertStringEqual(t, "DBPath", "/tmp/test.db", cfg.DBPath)
	})

	t.Run("DBPath/UnsetEnvVar", func(t *testing.T) {
		// An explicit db_path whose env var resolves to empty must
		// produce a ConfigError; silent fallback to the default
		// path would surprise the operator.
		_, err := NewServiceConfig(map[string]any{
			"db_path": "$SORTIE_UNSET_VAR_XYZ",
		})
		assertConfigErrorField(t, err, "db_path")
	})

	t.Run("DBPath/NonStringRejected", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"db_path": 42,
		})
		assertConfigErrorField(t, err, "db_path")
	})

	t.Run("DBPath/NotInExtensions", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"db_path": "/data/sortie.db",
		})
		if err != nil {
			t.Fatalf("NewServiceConfig(db_path=/data/sortie.db) unexpected error: %v", err)
		}
		if _, ok := cfg.extensions["db_path"]; ok {
			t.Error("db_path should not appear in Extensions")
		}
	})

	t.Run("SectionAsNonMap", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"tracker": "not-a-map",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertStringEqual(t, "Tracker.Kind", "", cfg.Tracker.Kind)
		assertStringEqual(t, "Tracker.Endpoint", "", cfg.Tracker.Endpoint)
		assertStringEqual(t, "Tracker.APIKey", "", cfg.Tracker.APIKey)
	})

	t.Run("HandoffState/Absent", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"kind": "jira",
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertStringEqual(t, "Tracker.HandoffState", "", cfg.Tracker.HandoffState)
	})

	t.Run("HandoffState/ValidValue", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"handoff_state":   "Human Review",
				"active_states":   []any{"To Do", "In Progress"},
				"terminal_states": []any{"Done"},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertStringEqual(t, "Tracker.HandoffState", "Human Review", cfg.Tracker.HandoffState)
	})

	t.Run("HandoffState/EmptyString", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"handoff_state": "",
			},
		})
		assertConfigErrorField(t, err, "tracker.handoff_state")
	})

	t.Run("HandoffState/EnvVar", func(t *testing.T) {
		t.Setenv("TEST_HANDOFF", "Human Review")
		cfg, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"handoff_state":   "$TEST_HANDOFF",
				"active_states":   []any{"To Do", "In Progress"},
				"terminal_states": []any{"Done"},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertStringEqual(t, "Tracker.HandoffState", "Human Review", cfg.Tracker.HandoffState)
	})

	t.Run("HandoffState/UnsetEnvVar", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"handoff_state": "$SORTIE_UNSET_VAR_XYZ",
			},
		})
		assertConfigErrorField(t, err, "tracker.handoff_state")
	})

	t.Run("HandoffState/CollidesWithActive", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"handoff_state": "In Progress",
				"active_states": []any{"In Progress"},
			},
		})
		assertConfigErrorField(t, err, "tracker.handoff_state")
	})

	t.Run("HandoffState/CollidesWithActiveCaseInsensitive", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"handoff_state": "in progress",
				"active_states": []any{"In Progress"},
			},
		})
		assertConfigErrorField(t, err, "tracker.handoff_state")
	})

	t.Run("HandoffState/CollidesWithTerminal", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"handoff_state":   "Done",
				"terminal_states": []any{"Done"},
			},
		})
		assertConfigErrorField(t, err, "tracker.handoff_state")
	})

	t.Run("HandoffState/CollidesWithTerminalCaseInsensitive", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"handoff_state":   "done",
				"terminal_states": []any{"Done"},
			},
		})
		assertConfigErrorField(t, err, "tracker.handoff_state")
	})

	t.Run("HandoffState/ExplicitEmptyExistingField", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"kind":          "jira",
				"handoff_state": "",
			},
		})
		assertConfigErrorField(t, err, "tracker.handoff_state")
	})

	t.Run("NoChangeState/Absent", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"kind": "jira",
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertStringEqual(t, "Tracker.NoChangeState", "", cfg.Tracker.NoChangeState)
	})

	t.Run("NoChangeState/TypeMismatch", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"no_change_state": 123,
			},
		})
		assertConfigErrorField(t, err, "tracker.no_change_state")
	})

	t.Run("NoChangeState/ExplicitEmptyString", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"no_change_state": "",
			},
		})
		assertConfigErrorField(t, err, "tracker.no_change_state")
	})

	t.Run("NoChangeState/UnsetEnvVar", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"no_change_state": "$SORTIE_UNSET_VAR_NOCHANGE_XYZ",
			},
		})
		assertConfigErrorField(t, err, "tracker.no_change_state")
	})

	t.Run("NoChangeState/EnvVarResolvesToHandoffState", func(t *testing.T) {
		t.Setenv("TEST_NO_CHANGE_STATE", "Human Review")
		cfg, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"handoff_state":   "Human Review",
				"no_change_state": "$TEST_NO_CHANGE_STATE",
				"active_states":   []any{"To Do"},
				"terminal_states": []any{"Done"},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertStringEqual(t, "Tracker.NoChangeState", "Human Review", cfg.Tracker.NoChangeState)
	})

	t.Run("NoChangeState/ValueRule", func(t *testing.T) {
		tests := []struct {
			name          string
			tracker       map[string]any
			wantErr       bool
			wantMsgSubstr string
		}{
			{
				name: "equal to handoff_state accepted",
				tracker: map[string]any{
					"handoff_state":   "Human Review",
					"no_change_state": "Human Review",
					"active_states":   []any{"To Do"},
					"terminal_states": []any{"Done"},
				},
			},
			{
				name: "member of terminal_states accepted case-insensitively",
				tracker: map[string]any{
					"handoff_state":   "Human Review",
					"no_change_state": "done",
					"active_states":   []any{"To Do"},
					"terminal_states": []any{"Done"},
				},
			},
			{
				name: "active state rejected",
				tracker: map[string]any{
					"handoff_state":   "Human Review",
					"no_change_state": "To Do",
					"active_states":   []any{"To Do"},
					"terminal_states": []any{"Done"},
				},
				wantErr:       true,
				wantMsgSubstr: "must equal tracker.handoff_state or name a member of tracker.terminal_states",
			},
			{
				name: "unrelated state rejected",
				tracker: map[string]any{
					"handoff_state":   "Human Review",
					"no_change_state": "Somewhere Else",
					"active_states":   []any{"To Do"},
					"terminal_states": []any{"Done"},
				},
				wantErr:       true,
				wantMsgSubstr: "must equal tracker.handoff_state or name a member of tracker.terminal_states",
			},
			{
				name: "terminal state rejected when terminal_states empty in front matter",
				tracker: map[string]any{
					"handoff_state":   "Human Review",
					"no_change_state": "Done",
					"active_states":   []any{"To Do"},
				},
				wantErr:       true,
				wantMsgSubstr: "must equal tracker.handoff_state or name a member of tracker.terminal_states",
			},
			{
				name: "handoff_state unset rejected regardless of value",
				tracker: map[string]any{
					"no_change_state": "Done",
					"active_states":   []any{"To Do"},
					"terminal_states": []any{"Done"},
				},
				wantErr:       true,
				wantMsgSubstr: "requires tracker.handoff_state",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				_, err := NewServiceConfig(map[string]any{"tracker": tt.tracker})
				if tt.wantErr {
					assertConfigErrorField(t, err, "tracker.no_change_state")
					var ce *ConfigError
					if errors.As(err, &ce) && !strings.Contains(ce.Message, tt.wantMsgSubstr) {
						t.Errorf("ConfigError.Message = %q, want substring %q", ce.Message, tt.wantMsgSubstr)
					}
					return
				}
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			})
		}
	})

	t.Run("HandoffEvidence/DefaultsToObserved", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := cfg.Tracker.HandoffEvidence; got != HandoffEvidenceObserved {
			t.Errorf("Tracker.HandoffEvidence = %q, want %q", got, HandoffEvidenceObserved)
		}
	})

	for _, policy := range []HandoffEvidencePolicy{
		HandoffEvidenceObserved,
		HandoffEvidenceStrict,
		HandoffEvidenceOff,
	} {
		t.Run("HandoffEvidence/Valid/"+string(policy), func(t *testing.T) {
			t.Parallel()
			cfg, err := NewServiceConfig(map[string]any{
				"tracker": map[string]any{"handoff_evidence": string(policy)},
			})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := cfg.Tracker.HandoffEvidence; got != policy {
				t.Errorf("Tracker.HandoffEvidence = %q, want %q", got, policy)
			}
		})
	}

	for _, tt := range []struct {
		name  string
		value any
	}{
		{name: "empty", value: ""},
		{name: "unknown", value: "required"},
		{name: "wrong_case", value: "Observed"},
		{name: "non_string", value: true},
	} {
		t.Run("HandoffEvidence/Invalid/"+tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := NewServiceConfig(map[string]any{
				"tracker": map[string]any{"handoff_evidence": tt.value},
			})
			assertConfigErrorField(t, err, "tracker.handoff_evidence")
		})
	}

	t.Run("MaxSessions/DefaultIsZero", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertIntEqual(t, "Agent.MaxSessions", 0, cfg.Agent.MaxSessions)
	})

	t.Run("MaxSessions/ExplicitZero", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"max_sessions": 0},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertIntEqual(t, "Agent.MaxSessions", 0, cfg.Agent.MaxSessions)
	})

	t.Run("MaxSessions/PositiveInteger", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"max_sessions": 5},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertIntEqual(t, "Agent.MaxSessions", 5, cfg.Agent.MaxSessions)
	})

	t.Run("MaxSessions/StringCoercion", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"max_sessions": "5"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertIntEqual(t, "Agent.MaxSessions", 5, cfg.Agent.MaxSessions)
	})

	t.Run("MaxSessions/NegativeRejected", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"max_sessions": -1},
		})
		assertConfigErrorField(t, err, "agent.max_sessions")
	})

	t.Run("MaxConsecutiveAbsences/AbsentKeyDefaultsToThree", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertIntEqual(t, "Agent.MaxConsecutiveAbsences", 3, cfg.Agent.MaxConsecutiveAbsences)
	})

	t.Run("MaxConsecutiveAbsences/PositiveInteger", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"max_consecutive_absences": 7},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertIntEqual(t, "Agent.MaxConsecutiveAbsences", 7, cfg.Agent.MaxConsecutiveAbsences)
	})

	t.Run("MaxConsecutiveAbsences/StringCoercion", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"max_consecutive_absences": "5"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertIntEqual(t, "Agent.MaxConsecutiveAbsences", 5, cfg.Agent.MaxConsecutiveAbsences)
	})

	t.Run("MaxConsecutiveAbsences/ExplicitZeroRejected", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"max_consecutive_absences": 0},
		})
		assertConfigErrorField(t, err, "agent.max_consecutive_absences")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", "must be greater than 0", ce.Message)
		assertStringEqual(t, "err.Error()", "config: agent.max_consecutive_absences: must be greater than 0", err.Error())
	})

	t.Run("MaxConsecutiveAbsences/NegativeRejected", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"max_consecutive_absences": -1},
		})
		assertConfigErrorField(t, err, "agent.max_consecutive_absences")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", "must be greater than 0", ce.Message)
	})

	t.Run("MaxConsecutiveAbsences/NonIntegerRejected", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"max_consecutive_absences": "not-a-number"},
		})
		assertConfigErrorField(t, err, "agent.max_consecutive_absences")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", "invalid integer value: not-a-number", ce.Message)
	})

	t.Run("MaxTokens", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name    string
			agent   map[string]any
			want    int
			wantErr bool
		}{
			{name: "default is zero", agent: map[string]any{}, want: 0},
			{name: "explicit zero", agent: map[string]any{"max_tokens": 0}, want: 0},
			{name: "positive integer", agent: map[string]any{"max_tokens": 500000}, want: 500000},
			{name: "string coercion", agent: map[string]any{"max_tokens": "500000"}, want: 500000},
			{name: "negative rejected", agent: map[string]any{"max_tokens": -1}, wantErr: true},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()

				cfg, err := NewServiceConfig(map[string]any{"agent": tt.agent})

				if tt.wantErr {
					assertConfigErrorField(t, err, "agent.max_tokens")
					return
				}
				if err != nil {
					t.Fatalf("NewServiceConfig(agent: %v) unexpected error: %v", tt.agent, err)
				}
				assertIntEqual(t, "Agent.MaxTokens", tt.want, cfg.Agent.MaxTokens)
			})
		}
	})

	t.Run("MaxCostUSD", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name    string
			value   any
			want    float64
			wantMsg string
		}{
			{name: "zero", value: 0, want: 0},
			{name: "integer", value: 5, want: 5},
			{name: "float", value: 2.5, want: 2.5},
			{name: "string trimmed", value: " 2.5 ", want: 2.5},
			{name: "negative", value: -1, wantMsg: "must be non-negative"},
			{name: "NaN", value: math.NaN(), wantMsg: "must be a finite number"},
			{name: "infinity", value: math.Inf(1), wantMsg: "must be a finite number"},
			{name: "non-numeric string", value: "abc", wantMsg: "invalid number value: abc"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()

				cfg, err := NewServiceConfig(map[string]any{
					"agent": map[string]any{"max_cost_usd": tt.value},
				})

				if tt.wantMsg != "" {
					assertConfigErrorField(t, err, "agent.max_cost_usd")
					var ce *ConfigError
					if errors.As(err, &ce) && ce.Message != tt.wantMsg {
						t.Errorf("NewServiceConfig(max_cost_usd: %v) ConfigError.Message = %q, want %q", tt.value, ce.Message, tt.wantMsg)
					}
					return
				}
				if err != nil {
					t.Fatalf("NewServiceConfig(max_cost_usd: %v) unexpected error: %v", tt.value, err)
				}
				if cfg.Agent.MaxCostUSD != tt.want {
					t.Errorf("NewServiceConfig(max_cost_usd: %v).Agent.MaxCostUSD = %v, want %v", tt.value, cfg.Agent.MaxCostUSD, tt.want)
				}
			})
		}
	})

	t.Run("TokenWarningPercent/DefaultIsZero", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertIntEqual(t, "Agent.TokenWarningPercent", 0, cfg.Agent.TokenWarningPercent)
	})

	t.Run("TokenWarningPercent/ExplicitZero", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"token_warning_percent": 0},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertIntEqual(t, "Agent.TokenWarningPercent", 0, cfg.Agent.TokenWarningPercent)
	})

	t.Run("TokenWarningPercent/InRange", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"token_warning_percent": 80},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertIntEqual(t, "Agent.TokenWarningPercent", 80, cfg.Agent.TokenWarningPercent)
	})

	t.Run("TokenWarningPercent/NegativeRejected", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"token_warning_percent": -1},
		})
		assertConfigErrorField(t, err, "agent.token_warning_percent")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", "must be between 0 and 99", ce.Message)
	})

	t.Run("TokenWarningPercent/AboveRangeRejected", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"token_warning_percent": 100},
		})
		assertConfigErrorField(t, err, "agent.token_warning_percent")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", "must be between 0 and 99", ce.Message)
	})

	t.Run("TokenWarningPercent/IndependentOfMaxTokens", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"token_warning_percent": 99, "max_tokens": 0},
		})
		if err != nil {
			t.Fatalf("token_warning_percent above an unset max_tokens must not error: %v", err)
		}
		assertIntEqual(t, "Agent.TokenWarningPercent", 99, cfg.Agent.TokenWarningPercent)
	})

	t.Run("InProgressState/Absent", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{"kind": "jira"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertStringEqual(t, "Tracker.InProgressState", "", cfg.Tracker.InProgressState)
	})

	t.Run("InProgressState/Valid", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"in_progress_state": "In Progress",
				"active_states":     []any{"In Progress", "In Review"},
				"terminal_states":   []any{"Done"},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertStringEqual(t, "Tracker.InProgressState", "In Progress", cfg.Tracker.InProgressState)
	})

	t.Run("InProgressState/EmptyString", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"in_progress_state": "",
			},
		})
		assertConfigErrorField(t, err, "tracker.in_progress_state")
	})

	t.Run("InProgressState/NonString", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"in_progress_state": 42,
			},
		})
		assertConfigErrorField(t, err, "tracker.in_progress_state")
	})

	t.Run("InProgressState/EnvVarResolved", func(t *testing.T) {
		t.Setenv("TEST_IP_STATE", "Working")
		cfg, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"in_progress_state": "$TEST_IP_STATE",
				"active_states":     []any{"Working"},
				"terminal_states":   []any{"Done"},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertStringEqual(t, "Tracker.InProgressState", "Working", cfg.Tracker.InProgressState)
	})

	t.Run("InProgressState/EnvVarEmpty", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"in_progress_state": "$SORTIE_UNSET_VAR_XYZ",
			},
		})
		assertConfigErrorField(t, err, "tracker.in_progress_state")
	})

	t.Run("InProgressState/CollidesWithTerminal", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"in_progress_state": "Done",
				"terminal_states":   []any{"Done"},
				"active_states":     []any{"In Progress"},
			},
		})
		assertConfigErrorField(t, err, "tracker.in_progress_state")
	})

	t.Run("InProgressState/CollidesWithTerminalCaseInsensitive", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"in_progress_state": "done",
				"terminal_states":   []any{"Done"},
				"active_states":     []any{"In Progress"},
			},
		})
		assertConfigErrorField(t, err, "tracker.in_progress_state")
	})

	t.Run("InProgressState/NotInActiveStates", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"in_progress_state": "Blocked",
				"active_states":     []any{"In Progress"},
				"terminal_states":   []any{"Done"},
			},
		})
		assertConfigErrorField(t, err, "tracker.in_progress_state")
	})

	t.Run("Reactions/Absent", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.Reactions == nil {
			t.Error("Reactions is nil, want non-nil empty map")
		}
		if len(cfg.Reactions) != 0 {
			t.Errorf("Reactions length = %d, want 0", len(cfg.Reactions))
		}
	})

	t.Run("Reactions/FutureKindParsed", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"review_comments": map[string]any{
					"max_retries":      3,
					"escalation":       "comment",
					"escalation_label": "ci-escalated",
				},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		rc, ok := cfg.Reactions["review_comments"]
		if !ok {
			t.Fatal("Reactions missing key \"review_comments\"")
		}
		assertIntEqual(t, "Reactions[review_comments].MaxRetries", 3, rc.MaxRetries)
		assertStringEqual(t, "Reactions[review_comments].Escalation", "comment", rc.Escalation)
		assertStringEqual(t, "Reactions[review_comments].EscalationLabel", "ci-escalated", rc.EscalationLabel)
	})

	t.Run("Reactions/DefaultsApplied", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"ci": map[string]any{},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		rc := cfg.Reactions["ci"]
		assertIntEqual(t, "Reactions[ci].MaxRetries", 2, rc.MaxRetries)
		assertStringEqual(t, "Reactions[ci].Escalation", "label", rc.Escalation)
		assertStringEqual(t, "Reactions[ci].EscalationLabel", "needs-human", rc.EscalationLabel)
	})

	t.Run("Reactions/MergeConflictsDefaultMaxRetriesOne", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"merge_conflicts": map[string]any{},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		rc := cfg.Reactions["merge_conflicts"]
		assertIntEqual(t, "Reactions[merge_conflicts].MaxRetries", 1, rc.MaxRetries)
		assertStringEqual(t, "Reactions[merge_conflicts].Escalation", "label", rc.Escalation)
		assertStringEqual(t, "Reactions[merge_conflicts].EscalationLabel", "needs-human", rc.EscalationLabel)
	})

	t.Run("Reactions/MergeConflictsExplicitMaxRetriesOverrides", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"merge_conflicts": map[string]any{
					"max_retries": 3,
					"escalation":  "comment",
				},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		rc := cfg.Reactions["merge_conflicts"]
		assertIntEqual(t, "Reactions[merge_conflicts].MaxRetries", 3, rc.MaxRetries)
		assertStringEqual(t, "Reactions[merge_conflicts].Escalation", "comment", rc.Escalation)
	})

	t.Run("Reactions/MergeConflictsDefaultLeavesOtherKindsUnchanged", func(t *testing.T) {
		t.Parallel()
		// The per-kind default-of-1 switch must apply ONLY to merge_conflicts.
		// Every sibling kind keeps its current effective default of 2.
		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"merge_conflicts": map[string]any{},
				"ci_failure":      map[string]any{"provider": "github"},
				"review_comments": map[string]any{},
				"auto_merge":      map[string]any{"provider": "github"},
				"bot_review":      map[string]any{"provider": "github"},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		assertIntEqual(t, "Reactions[merge_conflicts].MaxRetries", 1, cfg.Reactions["merge_conflicts"].MaxRetries)
		assertIntEqual(t, "Reactions[review_comments].MaxRetries", 2, cfg.Reactions["review_comments"].MaxRetries)
		assertIntEqual(t, "Reactions[auto_merge].MaxRetries", 2, cfg.Reactions["auto_merge"].MaxRetries)
		assertIntEqual(t, "Reactions[bot_review].MaxRetries", 2, cfg.Reactions["bot_review"].MaxRetries)
	})

	t.Run("Reactions/UnknownKeyStoredInExtra", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"ci": map[string]any{
					"max_retries": 1,
					"custom_flag": "value42",
				},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		rc := cfg.Reactions["ci"]
		if rc.Extra == nil {
			t.Fatal("Reactions[ci].Extra is nil, want map with unknown key")
		}
		if rc.Extra["custom_flag"] != "value42" {
			t.Errorf("Reactions[ci].Extra[\"custom_flag\"] = %v, want %q", rc.Extra["custom_flag"], "value42")
		}
	})

	t.Run("Reactions/InvalidMaxRetriesNegative", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"ci": map[string]any{
					"max_retries": -1,
				},
			},
		})
		assertConfigErrorField(t, err, "reactions.ci.max_retries")
	})

	t.Run("Reactions/MaxRetriesOutOfRangeUint64", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"ci": map[string]any{
					"max_retries": uint64(9223372036854775808),
				},
			},
		})
		assertConfigErrorField(t, err, "reactions.ci.max_retries")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", ErrIntegerOutOfRange.Error(), ce.Message)
	})

	t.Run("Reactions/MaxRetriesOutOfRangeFloat64", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"ci": map[string]any{
					"max_retries": float64(1e20),
				},
			},
		})
		assertConfigErrorField(t, err, "reactions.ci.max_retries")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", ErrIntegerOutOfRange.Error(), ce.Message)
	})

	t.Run("Reactions/InvalidEscalationValue", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"ci": map[string]any{
					"escalation": "email",
				},
			},
		})
		assertConfigErrorField(t, err, "reactions.ci.escalation")
	})

	t.Run("Reactions/InvalidKeyFormatUppercase", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"CI_Failure": map[string]any{},
			},
		})
		assertConfigErrorField(t, err, "reactions.CI_Failure")
	})

	t.Run("Reactions/ProviderNonStringRejected", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"ci_failure": map[string]any{
					"provider": 123,
				},
			},
		})
		assertConfigErrorField(t, err, "reactions.ci_failure.provider")
	})

	t.Run("Reactions/EscalationNonStringRejected", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"ci": map[string]any{
					"escalation": true,
				},
			},
		})
		assertConfigErrorField(t, err, "reactions.ci.escalation")
	})

	t.Run("Reactions/EscalationLabelNonStringRejected", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"ci": map[string]any{
					"escalation_label": 42,
				},
			},
		})
		assertConfigErrorField(t, err, "reactions.ci.escalation_label")
	})
}

func TestAgentConfig_TokenWarningThreshold(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                string
		maxTokens           int
		tokenWarningPercent int
		want                int
	}{
		{name: "2000000 tokens at 80 percent", maxTokens: 2000000, tokenWarningPercent: 80, want: 1600000},
		{name: "150 tokens at 80 percent", maxTokens: 150, tokenWarningPercent: 80, want: 120},
		{name: "7 tokens at 50 percent", maxTokens: 7, tokenWarningPercent: 50, want: 4},
		{name: "101 tokens at 99 percent", maxTokens: 101, tokenWarningPercent: 99, want: 100},
		{name: "threshold equal to the ceiling", maxTokens: 1, tokenWarningPercent: 99, want: 1},
		{name: "max_tokens zero disables the threshold", maxTokens: 0, tokenWarningPercent: 80, want: 0},
		{name: "percent zero disables the threshold", maxTokens: 1000000, tokenWarningPercent: 0, want: 0},
		{name: "both zero disables the threshold", maxTokens: 0, tokenWarningPercent: 0, want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			a := AgentConfig{MaxTokens: tt.maxTokens, TokenWarningPercent: tt.tokenWarningPercent}
			if got := a.TokenWarningThreshold(); got != tt.want {
				t.Errorf("AgentConfig{MaxTokens: %d, TokenWarningPercent: %d}.TokenWarningThreshold() = %d, want %d",
					tt.maxTokens, tt.tokenWarningPercent, got, tt.want)
			}
		})
	}
}

// TestReactionsTriage asserts that triage is accepted on exactly the
// four members of TriageSupportedReactionKeys and rejected elsewhere,
// timeout_ms defaults and clamps to its documented range, and script
// must be a non-blank string.
func TestReactionsTriage(t *testing.T) {
	t.Run("AcceptedOnSupportedKinds", func(t *testing.T) {
		t.Parallel()

		for kind := range TriageSupportedReactionKeys {
			t.Run(kind, func(t *testing.T) {
				t.Parallel()

				cfg, err := NewServiceConfig(map[string]any{
					"reactions": map[string]any{
						kind: map[string]any{
							// ci_failure only folds into CIFeedbackConfig
							// when it carries a provider; a provider is
							// harmless on every other kind.
							"provider": "github",
							"triage": map[string]any{
								"script":     "./triage.sh",
								"timeout_ms": 5000,
							},
						},
					},
				})
				if err != nil {
					t.Fatalf("NewServiceConfig() unexpected error: %v", err)
				}

				// ci_failure is folded into CIFeedback and removed from
				// the Reactions map, so its Triage block is read back
				// from a different field than every other kind.
				triage := cfg.Reactions[kind].Triage
				if kind == "ci_failure" {
					if _, stillPresent := cfg.Reactions[kind]; stillPresent {
						t.Fatalf("Reactions[%s] still present, want it folded into CIFeedback", kind)
					}
					triage = cfg.CIFeedback.Triage
				}
				assertStringEqual(t, "Triage.Script for "+kind, "./triage.sh", triage.Script)
				assertIntEqual(t, "Triage.TimeoutMS for "+kind, 5000, triage.TimeoutMS)
				if !triage.Enabled() {
					t.Errorf("Triage.Enabled() for %s = false, want true", kind)
				}
			})
		}
	})

	t.Run("RejectedOnUnsupportedKey", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name string
			key  string
		}{
			{"auto_merge", "auto_merge"},
			{"merge_completion", "merge_completion"},
			{"unrecognized_future_key", "some_future_reaction"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()

				_, err := NewServiceConfig(map[string]any{
					"reactions": map[string]any{
						tt.key: map[string]any{
							"provider": "github",
							"triage": map[string]any{
								"script": "./triage.sh",
							},
						},
					},
				})
				assertConfigErrorField(t, err, "reactions."+tt.key+".triage")
			})
		}
	})

	t.Run("RejectedOnLabelCommands", func(t *testing.T) {
		t.Parallel()

		_, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"label_commands": map[string]any{
					"provider": "github",
					"triage": map[string]any{
						"script": "./triage.sh",
					},
				},
			},
		})
		assertConfigErrorField(t, err, "reactions.label_commands.triage")
	})

	t.Run("TimeoutMSDefault", func(t *testing.T) {
		t.Parallel()

		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"merge_conflicts": map[string]any{
					"triage": map[string]any{
						"script": "./triage.sh",
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig() unexpected error: %v", err)
		}
		assertIntEqual(t, "Reactions[merge_conflicts].Triage.TimeoutMS", 60000, cfg.Reactions["merge_conflicts"].Triage.TimeoutMS)
	})

	t.Run("TimeoutMSBoundaries", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name      string
			timeoutMS int
			wantErr   bool
		}{
			{"zero_rejected", 0, true},
			{"one_accepted", 1, false},
			{"ceiling_accepted", 600000, false},
			{"above_ceiling_rejected", 600001, true},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()

				cfg, err := NewServiceConfig(map[string]any{
					"reactions": map[string]any{
						"merge_conflicts": map[string]any{
							"triage": map[string]any{
								"script":     "./triage.sh",
								"timeout_ms": tt.timeoutMS,
							},
						},
					},
				})

				if tt.wantErr {
					assertConfigErrorField(t, err, "reactions.merge_conflicts.triage.timeout_ms")
					return
				}
				if err != nil {
					t.Fatalf("NewServiceConfig() unexpected error: %v", err)
				}
				assertIntEqual(t, "Reactions[merge_conflicts].Triage.TimeoutMS", tt.timeoutMS, cfg.Reactions["merge_conflicts"].Triage.TimeoutMS)
			})
		}
	})

	t.Run("TimeoutMSOutOfRange", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name      string
			timeoutMS any
		}{
			{"uint64_out_of_range", uint64(9223372036854775808)},
			{"float64_out_of_range", float64(1e20)},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()

				_, err := NewServiceConfig(map[string]any{
					"reactions": map[string]any{
						"merge_conflicts": map[string]any{
							"triage": map[string]any{
								"script":     "./triage.sh",
								"timeout_ms": tt.timeoutMS,
							},
						},
					},
				})
				assertConfigErrorField(t, err, "reactions.merge_conflicts.triage.timeout_ms")
				var ce *ConfigError
				errors.As(err, &ce)
				assertStringEqual(t, "ConfigError.Message", ErrIntegerOutOfRange.Error(), ce.Message)
			})
		}
	})

	t.Run("ScriptBlankRejected", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name   string
			script any
		}{
			{"empty_string", ""},
			{"whitespace_only", "   \n\t"},
			{"absent", nil},
			{"non_string", 42},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()

				triage := map[string]any{}
				if tt.script != nil {
					triage["script"] = tt.script
				}

				_, err := NewServiceConfig(map[string]any{
					"reactions": map[string]any{
						"ci_failure": map[string]any{
							"triage": triage,
						},
					},
				})
				assertConfigErrorField(t, err, "reactions.ci_failure.triage.script")
			})
		}
	})

	t.Run("EnabledReportsWhitespaceTrimmedEmptiness", func(t *testing.T) {
		t.Parallel()

		var zero ReactionTriageConfig
		if zero.Enabled() {
			t.Error("ReactionTriageConfig{}.Enabled() = true, want false")
		}
		whitespace := ReactionTriageConfig{Script: "   "}
		if whitespace.Enabled() {
			t.Error("ReactionTriageConfig{Script: \"   \"}.Enabled() = true, want false")
		}
		nonBlank := ReactionTriageConfig{Script: "./triage.sh"}
		if !nonBlank.Enabled() {
			t.Error("ReactionTriageConfig{Script: \"./triage.sh\"}.Enabled() = false, want true")
		}
	})

	t.Run("NotFoldedIntoExtra", func(t *testing.T) {
		t.Parallel()

		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"merge_conflicts": map[string]any{
					"triage": map[string]any{
						"script": "./triage.sh",
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig() unexpected error: %v", err)
		}
		if _, exists := cfg.Reactions["merge_conflicts"].Extra["triage"]; exists {
			t.Error(`Reactions[merge_conflicts].Extra["triage"] exists, want triage consumed explicitly and absent from Extra`)
		}
	})

	t.Run("PopulatedOnCIFeedbackConfig", func(t *testing.T) {
		t.Parallel()

		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"ci_failure": map[string]any{
					"provider": "github",
					"triage": map[string]any{
						"script":     "./ci-triage.sh",
						"timeout_ms": 30000,
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig() unexpected error: %v", err)
		}
		assertStringEqual(t, "CIFeedback.Triage.Script", "./ci-triage.sh", cfg.CIFeedback.Triage.Script)
		assertIntEqual(t, "CIFeedback.Triage.TimeoutMS", 30000, cfg.CIFeedback.Triage.TimeoutMS)
	})
}

func TestBuildLabelCommandsConfig_Defaults(t *testing.T) {
	t.Parallel()

	t.Run("absent block is a zero-value config, no error", func(t *testing.T) {
		t.Parallel()
		got, _, err := buildLabelCommandsConfig(nil)
		if err != nil {
			t.Fatalf("buildLabelCommandsConfig(nil): unexpected error: %v", err)
		}
		if got != (LabelCommandsConfig{}) {
			t.Errorf("buildLabelCommandsConfig(nil) = %+v, want zero value", got)
		}
	})

	t.Run("provider only fills in every default", func(t *testing.T) {
		t.Parallel()
		got, _, err := buildLabelCommandsConfig(map[string]any{
			"provider": "github",
		})
		if err != nil {
			t.Fatalf("buildLabelCommandsConfig: unexpected error: %v", err)
		}
		want := LabelCommandsConfig{
			Provider:       "github",
			ReviewLabel:    "sortie:review",
			FixLabel:       "sortie:fix",
			PollIntervalMS: 60000,
		}
		if got != want {
			t.Errorf("buildLabelCommandsConfig(provider only) = %+v, want %+v", got, want)
		}
	})
}

func TestBuildLabelCommandsConfig_EmptyProviderIgnoresFields(t *testing.T) {
	t.Parallel()

	// With no active provider the block is inert, so a below-floor poll
	// interval and a type-invalid label field are neither clamped nor
	// rejected: the whole block is ignored and yields a zero-value config.
	got, _, err := buildLabelCommandsConfig(map[string]any{
		"provider":         "",
		"poll_interval_ms": 5,
		"review_label":     123,
	})
	if err != nil {
		t.Fatalf("buildLabelCommandsConfig(empty provider): unexpected error: %v", err)
	}
	if got != (LabelCommandsConfig{}) {
		t.Errorf("buildLabelCommandsConfig(empty provider) = %+v, want zero value", got)
	}
}

func TestBuildLabelCommandsConfig_ReviewLabelDisabled(t *testing.T) {
	t.Parallel()

	got, _, err := buildLabelCommandsConfig(map[string]any{
		"provider":     "github",
		"review_label": "",
		"fix_label":    "sortie:fix",
	})
	if err != nil {
		t.Fatalf("buildLabelCommandsConfig: unexpected error: %v", err)
	}
	if got.ReviewLabel != "" {
		t.Errorf("ReviewLabel = %q, want empty (explicit disable)", got.ReviewLabel)
	}
	if got.FixLabel != "sortie:fix" {
		t.Errorf("FixLabel = %q, want %q", got.FixLabel, "sortie:fix")
	}
}

func TestBuildLabelCommandsConfig_FixLabelParsedNotWired(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		m    map[string]any
		want string
	}{
		{
			name: "absent defaults to sortie:fix",
			m:    map[string]any{"provider": "github"},
			want: "sortie:fix",
		},
		{
			name: "explicit custom value parsed verbatim",
			m:    map[string]any{"provider": "github", "fix_label": "custom:fix"},
			want: "custom:fix",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, _, err := buildLabelCommandsConfig(tt.m)
			if err != nil {
				t.Fatalf("buildLabelCommandsConfig(%+v): unexpected error: %v", tt.m, err)
			}
			if got.FixLabel != tt.want {
				t.Errorf("FixLabel = %q, want %q", got.FixLabel, tt.want)
			}
		})
	}
}

func TestBuildLabelCommandsConfig_PollIntervalFloorClamp(t *testing.T) {
	t.Parallel()

	t.Run("below floor clamps to 30000", func(t *testing.T) {
		t.Parallel()
		got, advisory, err := buildLabelCommandsConfig(map[string]any{
			"provider":         "github",
			"poll_interval_ms": 5000,
		})
		if err != nil {
			t.Fatalf("buildLabelCommandsConfig: unexpected error: %v", err)
		}
		if got.PollIntervalMS != 30000 {
			t.Errorf("PollIntervalMS = %d, want 30000 (clamped)", got.PollIntervalMS)
		}
		if advisory == nil {
			t.Fatal("buildLabelCommandsConfig advisory = nil, want non-nil when poll_interval_ms is clamped")
		}
		assertStringEqual(t, "advisory.Check", "reactions.label_commands.poll_interval_ms.clamped", advisory.Check)
		assertStringEqual(t, "advisory.Text", "reactions.label_commands.poll_interval_ms is 5000, below the minimum of 30000; 30000 is used", advisory.Text)
		assertStringEqual(t, "advisory.Message", "clamped label_commands poll_interval_ms to floor", advisory.Message)
		if len(advisory.Attrs) != 2 || advisory.Attrs[0].Key != "configured_ms" || advisory.Attrs[0].Value.Int64() != 5000 ||
			advisory.Attrs[1].Key != "floor_ms" || advisory.Attrs[1].Value.Int64() != 30000 {
			t.Errorf("advisory.Attrs = %v, want [configured_ms=5000 floor_ms=30000]", advisory.Attrs)
		}
	})

	t.Run("at floor is unchanged", func(t *testing.T) {
		t.Parallel()
		got, advisory, err := buildLabelCommandsConfig(map[string]any{
			"provider":         "github",
			"poll_interval_ms": 30000,
		})
		if err != nil {
			t.Fatalf("buildLabelCommandsConfig: unexpected error: %v", err)
		}
		if got.PollIntervalMS != 30000 {
			t.Errorf("PollIntervalMS = %d, want 30000", got.PollIntervalMS)
		}
		if advisory != nil {
			t.Errorf("buildLabelCommandsConfig advisory = %+v, want nil when poll_interval_ms is not clamped", advisory)
		}
	})

	t.Run("above floor is unchanged", func(t *testing.T) {
		t.Parallel()
		got, _, err := buildLabelCommandsConfig(map[string]any{
			"provider":         "github",
			"poll_interval_ms": 90000,
		})
		if err != nil {
			t.Fatalf("buildLabelCommandsConfig: unexpected error: %v", err)
		}
		if got.PollIntervalMS != 90000 {
			t.Errorf("PollIntervalMS = %d, want 90000", got.PollIntervalMS)
		}
	})

	t.Run("non-integer value is a ConfigError", func(t *testing.T) {
		t.Parallel()
		_, _, err := buildLabelCommandsConfig(map[string]any{
			"provider":         "github",
			"poll_interval_ms": "not-a-number",
		})
		assertConfigErrorField(t, err, "reactions.label_commands.poll_interval_ms")
	})

	t.Run("out-of-range uint64 value is a range ConfigError", func(t *testing.T) {
		t.Parallel()
		_, _, err := buildLabelCommandsConfig(map[string]any{
			"provider":         "github",
			"poll_interval_ms": uint64(9223372036854775808),
		})
		assertConfigErrorField(t, err, "reactions.label_commands.poll_interval_ms")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", ErrIntegerOutOfRange.Error(), ce.Message)
	})

	t.Run("out-of-range float64 value is a range ConfigError", func(t *testing.T) {
		t.Parallel()
		_, _, err := buildLabelCommandsConfig(map[string]any{
			"provider":         "github",
			"poll_interval_ms": float64(1e20),
		})
		assertConfigErrorField(t, err, "reactions.label_commands.poll_interval_ms")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", ErrIntegerOutOfRange.Error(), ce.Message)
	})
}

func TestBuildLabelCommandsConfig_BothLabelsEmptyErrors(t *testing.T) {
	t.Parallel()

	_, _, err := buildLabelCommandsConfig(map[string]any{
		"provider":     "github",
		"review_label": "",
		"fix_label":    "",
	})
	assertConfigErrorField(t, err, "reactions.label_commands")
}

func TestNewServiceConfig_LabelCommandsExcludedFromReactionsMap(t *testing.T) {
	t.Parallel()

	cfg, err := NewServiceConfig(map[string]any{
		"reactions": map[string]any{
			"label_commands": map[string]any{
				"provider":     "github",
				"review_label": "sortie:review",
			},
		},
	})
	if err != nil {
		t.Fatalf("NewServiceConfig: unexpected error: %v", err)
	}

	if cfg.LabelCommands.Provider != "github" {
		t.Errorf("LabelCommands.Provider = %q, want %q", cfg.LabelCommands.Provider, "github")
	}
	if cfg.LabelCommands.ReviewLabel != "sortie:review" {
		t.Errorf("LabelCommands.ReviewLabel = %q, want %q", cfg.LabelCommands.ReviewLabel, "sortie:review")
	}
	if _, ok := cfg.Reactions["label_commands"]; ok {
		t.Error(`Reactions["label_commands"] present, want absent (parses through its own dedicated path)`)
	}
}

// TestNewServiceConfig_TypeFaultOwnerGroups covers one key in each of the
// four owner groups that route a wrong-typed value through
// typeutil.StringField: a non-string value produces a *ConfigError naming
// the field and the fault's Reason(), an absent key produces no error, and
// a string value parses as before.
func TestNewServiceConfig_TypeFaultOwnerGroups(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		field      string
		buildRaw   func(v any) map[string]any
		wrongValue any
		wrongGot   string
		// absentWantErr and absentWantMsg describe the existing, distinct
		// absent-key diagnostic for this owner group. Three of the four
		// groups have no required-key check ahead of the type check and
		// so produce no error at all; notifications[0].kind is required,
		// so its absent-key case keeps its own pre-existing message
		// rather than becoming silent.
		absentWantErr bool
		absentWantMsg string
	}{
		{
			name:  "tracker.endpoint",
			field: "tracker.endpoint",
			buildRaw: func(v any) map[string]any {
				m := map[string]any{"kind": "jira"}
				if v != nil {
					m["endpoint"] = v
				}
				return map[string]any{"tracker": m}
			},
			wrongValue: 4242,
			wrongGot:   "integer",
		},
		{
			name:  "agent.kind",
			field: "agent.kind",
			buildRaw: func(v any) map[string]any {
				m := map[string]any{}
				if v != nil {
					m["kind"] = v
				}
				return map[string]any{"agent": m}
			},
			wrongValue: true,
			wrongGot:   "boolean",
		},
		{
			name:  "reactions.ci_failure.provider",
			field: "reactions.ci_failure.provider",
			buildRaw: func(v any) map[string]any {
				m := map[string]any{}
				if v != nil {
					m["provider"] = v
				}
				return map[string]any{"reactions": map[string]any{"ci_failure": m}}
			},
			wrongValue: []any{"webhook"},
			wrongGot:   "list",
		},
		{
			name:  "notifications[0].kind",
			field: "notifications[0].kind",
			buildRaw: func(v any) map[string]any {
				entry := map[string]any{}
				if v != nil {
					entry["kind"] = v
				}
				return map[string]any{"notifications": []any{entry}}
			},
			wrongValue:    7,
			wrongGot:      "integer",
			absentWantErr: true,
			absentWantMsg: "kind is required and must be a non-empty string",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			t.Run("wrong type is a ConfigError", func(t *testing.T) {
				t.Parallel()
				_, err := NewServiceConfig(tt.buildRaw(tt.wrongValue))

				assertConfigErrorField(t, err, tt.field)
				var ce *ConfigError
				if !errors.As(err, &ce) {
					t.Fatalf("error type = %T, want *ConfigError", err)
				}
				wantMsg := "expected string, got " + tt.wrongGot
				assertStringEqual(t, "ConfigError.Message", wantMsg, ce.Message)
			})

			t.Run("absent key stays distinct from the type fault", func(t *testing.T) {
				t.Parallel()
				_, err := NewServiceConfig(tt.buildRaw(nil))

				if !tt.absentWantErr {
					if err != nil {
						t.Fatalf("NewServiceConfig() with %s absent = %v, want no error", tt.field, err)
					}
					return
				}

				assertConfigErrorField(t, err, tt.field)
				var ce *ConfigError
				if !errors.As(err, &ce) {
					t.Fatalf("error type = %T, want *ConfigError", err)
				}
				assertStringEqual(t, "ConfigError.Message", tt.absentWantMsg, ce.Message)
			})
		})
	}
}

// TestNewServiceConfig_TypeFaultCredentialNotLeaked covers the redaction rule: a
// fault raised for a value that looks like a credential does not contain
// that value in the rendered message.
func TestNewServiceConfig_TypeFaultCredentialNotLeaked(t *testing.T) {
	t.Parallel()

	_, err := NewServiceConfig(map[string]any{
		"tracker": map[string]any{"kind": "jira", "api_key": 4242},
	})

	assertConfigErrorField(t, err, "tracker.api_key")
	var ce *ConfigError
	if !errors.As(err, &ce) {
		t.Fatalf("error type = %T, want *ConfigError", err)
	}
	if strings.Contains(ce.Message, "4242") {
		t.Errorf("ConfigError.Message = %q, must not contain the offending value", ce.Message)
	}
}

// TestNewServiceConfig_APIVersionCarveOutBool covers the non-carve-out
// half: tracker.api_version: true is a type fault, unlike a bare integer.
func TestNewServiceConfig_APIVersionCarveOutBool(t *testing.T) {
	t.Parallel()

	_, err := NewServiceConfig(map[string]any{
		"tracker": map[string]any{"kind": "jira", "api_version": true},
	})

	assertConfigErrorField(t, err, "tracker.api_version")
	var ce *ConfigError
	if !errors.As(err, &ce) {
		t.Fatalf("error type = %T, want *ConfigError", err)
	}
	assertStringEqual(t, "ConfigError.Message", "expected string, got boolean", ce.Message)
}

func assertConfigErrorField(t *testing.T, err error, wantField string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected *ConfigError with field %q, got nil", wantField)
	}
	var ce *ConfigError
	if !errors.As(err, &ce) {
		t.Fatalf("error type = %T, want *ConfigError", err)
	}
	if ce.Field != wantField {
		t.Errorf("ConfigError.Field = %q, want %q", ce.Field, wantField)
	}
}

func assertStringEqual(t *testing.T, name, want, got string) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %q, want %q", name, got, want)
	}
}

// hasAdvisory reports whether advisories carries one whose Check and
// Message equal the given values.
func hasAdvisory(advisories []Advisory, check, message string) bool {
	for _, a := range advisories {
		if a.Check == check && a.Message == message {
			return true
		}
	}
	return false
}

func assertIntEqual(t *testing.T, name string, want, got int) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %d, want %d", name, got, want)
	}
}

func assertStringSliceEqual(t *testing.T, name string, want, got []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s length = %d, want %d: got %v", name, len(got), len(want), got)
		return
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s[%d] = %q, want %q", name, i, got[i], want[i])
		}
	}
}

// TestValidateInProgressState exercises the handoff_state collision check
// directly, because the path through NewServiceConfig cannot reach it:
// ValidateHandoffState rejects any handoffState ∈ activeStates before
// ValidateInProgressState runs, and inProgressState must be ∈ activeStates.
func TestValidateInProgressState(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		inProgressState string
		activeStates    []string
		terminalStates  []string
		handoffState    string
		wantErr         bool
		wantField       string
	}{
		{
			name:            "valid — no collision",
			inProgressState: "In Progress",
			activeStates:    []string{"In Progress"},
			terminalStates:  []string{"Done"},
			handoffState:    "Human Review",
			wantErr:         false,
		},
		{
			name:            "absent — empty string is valid",
			inProgressState: "",
			activeStates:    []string{"In Progress"},
			terminalStates:  []string{"Done"},
			handoffState:    "Human Review",
			wantErr:         false,
		},
		{
			name:            "collides with handoff_state",
			inProgressState: "In Progress",
			activeStates:    []string{"In Progress"},
			terminalStates:  []string{"Done"},
			handoffState:    "In Progress",
			wantErr:         true,
			wantField:       "tracker.in_progress_state",
		},
		{
			name:            "collides with handoff_state case-insensitive",
			inProgressState: "IN PROGRESS",
			activeStates:    []string{"IN PROGRESS"},
			terminalStates:  []string{"Done"},
			handoffState:    "in progress",
			wantErr:         true,
			wantField:       "tracker.in_progress_state",
		},
		{
			name:            "no collision when handoff_state is empty",
			inProgressState: "In Progress",
			activeStates:    []string{"In Progress"},
			terminalStates:  []string{"Done"},
			handoffState:    "",
			wantErr:         false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := ValidateInProgressState(tt.inProgressState, tt.activeStates, tt.terminalStates, tt.handoffState)

			if tt.wantErr {
				assertConfigErrorField(t, err, tt.wantField)
				return
			}
			if err != nil {
				t.Fatalf("ValidateInProgressState(%q, ...) unexpected error: %v", tt.inProgressState, err)
			}
		})
	}
}

// setDotEnvPathForTest sets the dotenv path via the public API and
// registers a cleanup to restore the original value. It does not call
// t.Parallel(); callers are responsible for sequencing.
func setDotEnvPathForTest(t *testing.T, path string) {
	t.Helper()
	orig := getDotEnvPath()
	SetDotEnvPath(path)
	t.Cleanup(func() { SetDotEnvPath(orig) })
}

// TestNewServiceConfigEnvOverrides covers end-to-end env override behavior
// through the full NewServiceConfig pipeline. Each subtest uses t.Setenv for
// isolation; none calls t.Parallel() to avoid races on dotenvPathOverride.
func TestNewServiceConfigEnvOverrides(t *testing.T) {
	// Ensure the dotenv path is clean so SORTIE_ENV_FILE subtests work.
	setDotEnvPathForTest(t, "")

	t.Run("TrackerKindOverridesYAML", func(t *testing.T) {
		t.Setenv("SORTIE_TRACKER_KIND", "file")
		cfg, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{"kind": "jira"},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertStringEqual(t, "Tracker.Kind", "file", cfg.Tracker.Kind)
	})

	t.Run("YAMLLeftIntactWhenEnvAbsent", func(t *testing.T) {
		t.Setenv("SORTIE_TRACKER_KIND", "") // explicitly absent
		cfg, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{"kind": "jira"},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertStringEqual(t, "Tracker.Kind", "jira", cfg.Tracker.Kind)
	})

	t.Run("APIKeyDollarNotExpanded", func(t *testing.T) {
		// A dollar + numeric prefix would be truncated by os.ExpandEnv
		// (e.g. "tok$5abc" -> "tok" if $5 is treated as a variable reference).
		// The env override layer must preserve literal dollar signs.
		t.Setenv("SORTIE_TRACKER_API_KEY", "tok$5abc")
		cfg, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertStringEqual(t, "Tracker.APIKey", "tok$5abc", cfg.Tracker.APIKey)
	})

	t.Run("DBPathDollarNotExpanded", func(t *testing.T) {
		// Without the envKeys guard, os.ExpandEnv would expand $SORTIE_NOTSET_UNIQUE_XYZ
		// to "" producing "/data//sortie.db".
		t.Setenv("SORTIE_DB_PATH", "/data/$SORTIE_NOTSET_UNIQUE_XYZ/sortie.db")
		cfg, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertStringEqual(t, "DBPath", "/data/$SORTIE_NOTSET_UNIQUE_XYZ/sortie.db", cfg.DBPath)
	})

	t.Run("WorkspaceRootTildeExpands", func(t *testing.T) {
		home, err := os.UserHomeDir()
		if err != nil {
			t.Skip("cannot determine home directory")
		}
		t.Setenv("SORTIE_WORKSPACE_ROOT", "~/ws_ovr_test")
		cfg, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		want := filepath.Join(home, "ws_ovr_test")
		assertStringEqual(t, "Workspace.Root", want, cfg.Workspace.Root)
	})

	t.Run("PollingIntervalValid", func(t *testing.T) {
		t.Setenv("SORTIE_POLLING_INTERVAL_MS", "5000")
		cfg, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertIntEqual(t, "Polling.IntervalMS", 5000, cfg.Polling.IntervalMS)
	})

	t.Run("PollingIntervalInvalidError", func(t *testing.T) {
		t.Setenv("SORTIE_POLLING_INTERVAL_MS", "abc")
		_, err := NewServiceConfig(map[string]any{})
		assertConfigErrorField(t, err, "polling.interval_ms")
		var ce *ConfigError
		if errors.As(err, &ce) && !strings.Contains(ce.Message, "SORTIE_POLLING_INTERVAL_MS") {
			t.Errorf("ConfigError.Message = %q, want it to contain env var name", ce.Message)
		}
	})

	t.Run("ActiveStatesCSV", func(t *testing.T) {
		t.Setenv("SORTIE_TRACKER_ACTIVE_STATES", "To Do,In Progress")
		cfg, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertStringSliceEqual(t, "Tracker.ActiveStates",
			[]string{"To Do", "In Progress"}, cfg.Tracker.ActiveStates)
	})

	t.Run("CommentsOnDispatchOverride", func(t *testing.T) {
		t.Setenv("SORTIE_TRACKER_COMMENTS_ON_DISPATCH", "true")
		cfg, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		if !cfg.Tracker.Comments.OnDispatch {
			t.Error("Tracker.Comments.OnDispatch = false, want true")
		}
	})

	t.Run("CommentsOnCompletionOverrideFalse", func(t *testing.T) {
		// Override an existing YAML true -> false via env.
		t.Setenv("SORTIE_TRACKER_COMMENTS_ON_COMPLETION", "false")
		cfg, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"comments": map[string]any{"on_completion": true},
			},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		if cfg.Tracker.Comments.OnCompletion {
			t.Error("Tracker.Comments.OnCompletion = true, want false (env override)")
		}
	})

	t.Run("NonMapTrackerSectionWithOverrideNoPanic", func(t *testing.T) {
		t.Setenv("SORTIE_TRACKER_KIND", "file")
		cfg, err := NewServiceConfig(map[string]any{
			"tracker": "not-a-map", // invalid YAML type
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		// ensureSubMap replaced the string with a new map containing the override.
		assertStringEqual(t, "Tracker.Kind", "file", cfg.Tracker.Kind)
	})

	t.Run("NilRawMapWithOverride", func(t *testing.T) {
		t.Setenv("SORTIE_TRACKER_KIND", "file")
		cfg, err := NewServiceConfig(nil)
		if err != nil {
			t.Fatalf("NewServiceConfig(nil): %v", err)
		}
		assertStringEqual(t, "Tracker.Kind", "file", cfg.Tracker.Kind)
	})

	t.Run("DynamicReload", func(t *testing.T) {
		// First call with SORTIE_TRACKER_KIND=file.
		t.Setenv("SORTIE_TRACKER_KIND", "file")
		cfg1, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("first NewServiceConfig: %v", err)
		}
		assertStringEqual(t, "Tracker.Kind (1st)", "file", cfg1.Tracker.Kind)

		// Simulate dynamic reload by changing the env var.
		t.Setenv("SORTIE_TRACKER_KIND", "jira")
		cfg2, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("second NewServiceConfig: %v", err)
		}
		assertStringEqual(t, "Tracker.Kind (2nd)", "jira", cfg2.Tracker.Kind)
	})

	t.Run("DotEnvFileIntegration", func(t *testing.T) {
		dotenvFile := writeDotEnvFile(t,
			"SORTIE_TRACKER_KIND=file\nSORTIE_TRACKER_PROJECT=dot-env-project\n")
		t.Setenv("SORTIE_ENV_FILE", dotenvFile)
		// Real env absent; dotenv values should apply.
		t.Setenv("SORTIE_TRACKER_KIND", "")
		t.Setenv("SORTIE_TRACKER_PROJECT", "")

		cfg, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertStringEqual(t, "Tracker.Kind", "file", cfg.Tracker.Kind)
		assertStringEqual(t, "Tracker.Project", "dot-env-project", cfg.Tracker.Project)
	})

	t.Run("DotEnvParseErrorFailsStartup", func(t *testing.T) {
		malformed := writeDotEnvFile(t, "SORTIE_KEY_NO_EQUALS\n")
		t.Setenv("SORTIE_ENV_FILE", malformed)

		_, err := NewServiceConfig(map[string]any{})
		if err == nil {
			t.Fatal("NewServiceConfig: expected error for malformed .env file, got nil")
		}
		if !strings.Contains(err.Error(), "missing '='") {
			t.Errorf("error = %q, want it to contain %q", err.Error(), "missing '='")
		}
	})

	t.Run("AllAgentIntOverrides", func(t *testing.T) {
		t.Setenv("SORTIE_AGENT_TURN_TIMEOUT_MS", "9000000")
		t.Setenv("SORTIE_AGENT_READ_TIMEOUT_MS", "9001")
		t.Setenv("SORTIE_AGENT_STALL_TIMEOUT_MS", "99000")
		t.Setenv("SORTIE_AGENT_MAX_CONCURRENT_AGENTS", "7")
		t.Setenv("SORTIE_AGENT_MAX_TURNS", "15")
		t.Setenv("SORTIE_AGENT_MAX_RETRY_BACKOFF_MS", "99999")
		t.Setenv("SORTIE_AGENT_MAX_SESSIONS", "3")
		t.Setenv("SORTIE_AGENT_MAX_TOKENS", "750000")
		t.Setenv("SORTIE_AGENT_TOKEN_WARNING_PERCENT", "80")

		cfg, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertIntEqual(t, "Agent.TurnTimeoutMS", 9000000, cfg.Agent.TurnTimeoutMS)
		assertIntEqual(t, "Agent.ReadTimeoutMS", 9001, cfg.Agent.ReadTimeoutMS)
		assertIntEqual(t, "Agent.StallTimeoutMS", 99000, cfg.Agent.StallTimeoutMS)
		assertIntEqual(t, "Agent.MaxConcurrentAgents", 7, cfg.Agent.MaxConcurrentAgents)
		assertIntEqual(t, "Agent.MaxTurns", 15, cfg.Agent.MaxTurns)
		assertIntEqual(t, "Agent.MaxRetryBackoffMS", 99999, cfg.Agent.MaxRetryBackoffMS)
		assertIntEqual(t, "Agent.MaxSessions", 3, cfg.Agent.MaxSessions)
		assertIntEqual(t, "Agent.MaxTokens", 750000, cfg.Agent.MaxTokens)
		assertIntEqual(t, "Agent.TokenWarningPercent", 80, cfg.Agent.TokenWarningPercent)
	})

	t.Run("MaxTokensOverrideBeatsFrontMatter", func(t *testing.T) {
		t.Setenv("SORTIE_AGENT_MAX_TOKENS", "200000")
		cfg, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"max_tokens": 100000},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertIntEqual(t, "Agent.MaxTokens", 200000, cfg.Agent.MaxTokens)
	})

	t.Run("TokenWarningPercentOverrideBeatsFrontMatter", func(t *testing.T) {
		t.Setenv("SORTIE_AGENT_TOKEN_WARNING_PERCENT", "90")
		cfg, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"token_warning_percent": 50},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertIntEqual(t, "Agent.TokenWarningPercent", 90, cfg.Agent.TokenWarningPercent)
	})

	t.Run("TokenWarningPercentOverrideOutOfRangeFailsConfigConstruction", func(t *testing.T) {
		t.Setenv("SORTIE_AGENT_TOKEN_WARNING_PERCENT", "100")
		_, err := NewServiceConfig(map[string]any{})
		assertEnvOverrideError(t, err, "agent.token_warning_percent", "must be between 0 and 99")
	})

	t.Run("MaxTokensDynamicReload", func(t *testing.T) {
		// First parse with one front-matter value.
		cfg1, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"max_tokens": 100000},
		})
		if err != nil {
			t.Fatalf("first NewServiceConfig: %v", err)
		}
		assertIntEqual(t, "Agent.MaxTokens (1st)", 100000, cfg1.Agent.MaxTokens)

		// Simulate dynamic reload: the re-parsed front matter carries a
		// new value, which must be re-applied.
		cfg2, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"max_tokens": 250000},
		})
		if err != nil {
			t.Fatalf("second NewServiceConfig: %v", err)
		}
		assertIntEqual(t, "Agent.MaxTokens (2nd)", 250000, cfg2.Agent.MaxTokens)

		// An env override set between reloads applies on the next re-parse.
		t.Setenv("SORTIE_AGENT_MAX_TOKENS", "300000")
		cfg3, err := NewServiceConfig(map[string]any{
			"agent": map[string]any{"max_tokens": 250000},
		})
		if err != nil {
			t.Fatalf("third NewServiceConfig: %v", err)
		}
		assertIntEqual(t, "Agent.MaxTokens (3rd)", 300000, cfg3.Agent.MaxTokens)
	})

	t.Run("TrackerStringOverridesAllFields", func(t *testing.T) {
		t.Setenv("SORTIE_TRACKER_ENDPOINT", "https://override.example.com")
		t.Setenv("SORTIE_TRACKER_PROJECT", "OVRD")
		t.Setenv("SORTIE_TRACKER_QUERY_FILTER", "project=OVRD AND status!=Done")

		cfg, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"endpoint":     "https://original.example.com",
				"project":      "ORIG",
				"query_filter": "original filter",
			},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertStringEqual(t, "Tracker.Endpoint", "https://override.example.com", cfg.Tracker.Endpoint)
		assertStringEqual(t, "Tracker.Project", "OVRD", cfg.Tracker.Project)
		assertStringEqual(t, "Tracker.QueryFilter", "project=OVRD AND status!=Done", cfg.Tracker.QueryFilter)
	})

	t.Run("TrackerActiveStatesOverrideCSVPreservesCase", func(t *testing.T) {
		// States stored with original casing.
		t.Setenv("SORTIE_TRACKER_ACTIVE_STATES", "To Do,In Progress,In Review")
		cfg, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertStringSliceEqual(t, "Tracker.ActiveStates",
			[]string{"To Do", "In Progress", "In Review"}, cfg.Tracker.ActiveStates)
	})

	t.Run("YAMLDollarVarStillExpandedWhenEnvAbsent", func(t *testing.T) {
		// When the SORTIE_* override is absent, existing $VAR resolution must still work.
		t.Setenv("SORTIE_TRACKER_API_KEY", "") // not set
		t.Setenv("MY_REAL_TOKEN", "secret_tok_xyz")
		cfg, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{"api_key": "$MY_REAL_TOKEN"},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		// $MY_REAL_TOKEN expansion still applies (no env override for api_key).
		assertStringEqual(t, "Tracker.APIKey", "secret_tok_xyz", cfg.Tracker.APIKey)
	})
}

func TestNewServiceConfig_CIFeedback(t *testing.T) {
	t.Parallel()

	t.Run("Absent/ZeroValue", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		if !reflect.DeepEqual(cfg.CIFeedback, CIFeedbackConfig{}) {
			t.Errorf("CIFeedback = %+v, want zero value when no CI feedback is configured", cfg.CIFeedback)
		}
	})

	t.Run("KindWithDefaults", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{"ci_failure": map[string]any{"provider": "github"}},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertStringEqual(t, "CIFeedback.Kind", "github", cfg.CIFeedback.Kind)
		assertIntEqual(t, "CIFeedback.MaxRetries", 2, cfg.CIFeedback.MaxRetries)
		assertStringEqual(t, "CIFeedback.Escalation", "label", cfg.CIFeedback.Escalation)
		assertStringEqual(t, "CIFeedback.EscalationLabel", "needs-human", cfg.CIFeedback.EscalationLabel)
		assertIntEqual(t, "CIFeedback.WatchWindowMS", ciWatchWindowDefaultMS, cfg.CIFeedback.WatchWindowMS)
	})

	t.Run("ExplicitMaxRetries", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{"ci_failure": map[string]any{"provider": "github", "max_retries": 5}},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertIntEqual(t, "CIFeedback.MaxRetries", 5, cfg.CIFeedback.MaxRetries)
	})

	t.Run("ValidEscalation/Comment", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{"ci_failure": map[string]any{"provider": "github", "escalation": "comment"}},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertStringEqual(t, "CIFeedback.Escalation", "comment", cfg.CIFeedback.Escalation)
	})

	t.Run("ValidEscalation/Label", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{"ci_failure": map[string]any{"provider": "github", "escalation": "label"}},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertStringEqual(t, "CIFeedback.Escalation", "label", cfg.CIFeedback.Escalation)
	})

	t.Run("InvalidEscalation/Rejected", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{"ci_failure": map[string]any{"provider": "github", "escalation": "slack"}},
		})
		assertConfigErrorField(t, err, "reactions.ci_failure.escalation")
	})

	t.Run("CustomEscalationLabel", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"ci_failure": map[string]any{
					"provider":         "github",
					"escalation":       "label",
					"escalation_label": "blocked-by-ci",
				},
			},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertStringEqual(t, "CIFeedback.EscalationLabel", "blocked-by-ci", cfg.CIFeedback.EscalationLabel)
	})
}

func TestNewServiceConfig_SelfReview(t *testing.T) {
	t.Parallel()

	t.Run("Defaults", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		if cfg.SelfReview.Enabled {
			t.Error("SelfReview.Enabled = true, want false")
		}
		assertIntEqual(t, "SelfReview.MaxIterations", 3, cfg.SelfReview.MaxIterations)
		assertIntEqual(t, "SelfReview.VerificationTimeoutMS", 120000, cfg.SelfReview.VerificationTimeoutMS)
		assertIntEqual(t, "SelfReview.MaxDiffBytes", 102400, cfg.SelfReview.MaxDiffBytes)
		assertStringEqual(t, "SelfReview.Reviewer", "same", cfg.SelfReview.Reviewer)
	})

	t.Run("Enabled_WithCommands", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"self_review": map[string]any{
				"enabled":               true,
				"verification_commands": []any{"make test", "make lint"},
			},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		if !cfg.SelfReview.Enabled {
			t.Error("SelfReview.Enabled = false, want true")
		}
		if len(cfg.SelfReview.VerificationCommands) != 2 {
			t.Fatalf("SelfReview.VerificationCommands len = %d, want 2",
				len(cfg.SelfReview.VerificationCommands))
		}
		assertStringEqual(t, "VerificationCommands[0]", "make test", cfg.SelfReview.VerificationCommands[0])
		assertStringEqual(t, "VerificationCommands[1]", "make lint", cfg.SelfReview.VerificationCommands[1])
	})

	t.Run("Enabled_NoCommands", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"self_review": map[string]any{
				"enabled": true,
			},
		})
		assertConfigErrorField(t, err, "self_review.verification_commands")
	})

	t.Run("MaxIterations_Range", func(t *testing.T) {
		t.Parallel()
		for _, tt := range []struct {
			n       int
			wantErr bool
		}{{0, true}, {1, false}, {10, false}, {11, true}} {
			cfg, err := NewServiceConfig(map[string]any{
				"self_review": map[string]any{"enabled": true, "verification_commands": []any{"echo ok"}, "max_iterations": tt.n},
			})
			if tt.wantErr {
				assertConfigErrorField(t, err, "self_review.max_iterations")
				continue
			}
			if err != nil {
				t.Fatalf("max_iterations=%d: unexpected error: %v", tt.n, err)
			}
			assertIntEqual(t, "SelfReview.MaxIterations", tt.n, cfg.SelfReview.MaxIterations)
		}
	})

	t.Run("MaxIterations_OutOfRangeUint64", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"self_review": map[string]any{
				"enabled": true, "verification_commands": []any{"echo ok"},
				"max_iterations": uint64(9223372036854775808),
			},
		})
		assertConfigErrorField(t, err, "self_review.max_iterations")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", ErrIntegerOutOfRange.Error(), ce.Message)
	})

	t.Run("MaxIterations_OutOfRangeFloat64", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"self_review": map[string]any{
				"enabled": true, "verification_commands": []any{"echo ok"},
				"max_iterations": float64(1e20),
			},
		})
		assertConfigErrorField(t, err, "self_review.max_iterations")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", ErrIntegerOutOfRange.Error(), ce.Message)
	})

	t.Run("Reviewer_Invalid", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"self_review": map[string]any{"enabled": true, "verification_commands": []any{"echo ok"}, "reviewer": "other-agent"},
		})
		assertConfigErrorField(t, err, "self_review.reviewer")
	})

	t.Run("IntegerCoercion", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"self_review": map[string]any{
				"enabled":                 true,
				"verification_commands":   []any{"echo ok"},
				"max_iterations":          "5",
				"verification_timeout_ms": float64(60000),
				"max_diff_bytes":          "51200",
			},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertIntEqual(t, "SelfReview.MaxIterations", 5, cfg.SelfReview.MaxIterations)
		assertIntEqual(t, "SelfReview.VerificationTimeoutMS", 60000, cfg.SelfReview.VerificationTimeoutMS)
		assertIntEqual(t, "SelfReview.MaxDiffBytes", 51200, cfg.SelfReview.MaxDiffBytes)
	})

	t.Run("Disabled_SkipsValidation", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"self_review": map[string]any{
				"enabled":        false,
				"max_iterations": 0,
				"reviewer":       "nonexistent",
			},
		})
		if err != nil {
			t.Fatalf("Disabled self_review with invalid fields should not error: %v", err)
		}
		if cfg.SelfReview.Enabled {
			t.Error("SelfReview.Enabled = true, want false")
		}
	})

	t.Run("NotLeakedToExtensions", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"self_review": map[string]any{
				"enabled":               true,
				"verification_commands": []any{"make test"},
			},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		if _, ok := cfg.extensions["self_review"]; ok {
			t.Error("self_review leaked into cfg.extensions; want absent")
		}
	})
}

func TestNewServiceConfig_CommentFeed(t *testing.T) {
	t.Parallel()

	defaults := CommentFeedConfig{Enabled: true, Authors: CommentFeedAuthorsMembers}

	tests := []struct {
		name      string
		raw       map[string]any
		want      CommentFeedConfig
		wantField string
	}{
		{name: "absent block", raw: map[string]any{}, want: defaults},
		{name: "nil block", raw: map[string]any{"comment_feed": nil}, want: defaults},
		{name: "empty block", raw: map[string]any{"comment_feed": map[string]any{}}, want: defaults},
		{name: "enabled false", raw: map[string]any{"comment_feed": map[string]any{"enabled": false}}, want: CommentFeedConfig{Authors: CommentFeedAuthorsMembers}},
		{name: "enabled nil", raw: map[string]any{"comment_feed": map[string]any{"enabled": nil}}, want: defaults},
		{
			name: "full block",
			raw: map[string]any{"comment_feed": map[string]any{
				"enabled":         true,
				"authors":         "all",
				"include_authors": []any{"alice"},
				"exclude_authors": []any{"sortie-bot", "bob"},
			}},
			want: CommentFeedConfig{
				Enabled:        true,
				Authors:        CommentFeedAuthorsAll,
				IncludeAuthors: []string{"alice"},
				ExcludeAuthors: []string{"sortie-bot", "bob"},
			},
		},
		{name: "block is not a map", raw: map[string]any{"comment_feed": []any{"enabled"}}, wantField: "comment_feed"},
		{name: "enabled is not a boolean", raw: map[string]any{"comment_feed": map[string]any{"enabled": "yes"}}, wantField: "comment_feed.enabled"},
		{name: "authors outside members and all", raw: map[string]any{"comment_feed": map[string]any{"authors": "everyone"}}, wantField: "comment_feed.authors"},
		{name: "authors rejected while the feed is disabled", raw: map[string]any{"comment_feed": map[string]any{"enabled": false, "authors": "everyone"}}, wantField: "comment_feed.authors"},
		{name: "include_authors is not a list", raw: map[string]any{"comment_feed": map[string]any{"include_authors": "alice"}}, wantField: "comment_feed.include_authors"},
		{name: "exclude_authors holds an empty string", raw: map[string]any{"comment_feed": map[string]any{"exclude_authors": []any{"bob", ""}}}, wantField: "comment_feed.exclude_authors"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg, err := NewServiceConfig(tt.raw)

			if tt.wantField != "" {
				assertConfigErrorField(t, err, tt.wantField)
				return
			}
			if err != nil {
				t.Fatalf("NewServiceConfig(%v) unexpected error: %v", tt.raw, err)
			}
			if !reflect.DeepEqual(cfg.CommentFeed, tt.want) {
				t.Errorf("NewServiceConfig(%v).CommentFeed = %+v, want %+v", tt.raw, cfg.CommentFeed, tt.want)
			}
		})
	}
}

func TestNewServiceConfig_AgentTurnTimeoutMS(t *testing.T) {
	t.Parallel()

	t.Run("Zero", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{"agent": map[string]any{"turn_timeout_ms": 0}})
		assertConfigErrorField(t, err, "agent.turn_timeout_ms")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", "must be greater than 0", ce.Message)
	})

	t.Run("Negative", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{"agent": map[string]any{"turn_timeout_ms": -1}})
		assertConfigErrorField(t, err, "agent.turn_timeout_ms")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", "must be greater than 0", ce.Message)
	})

	t.Run("AbsentKeyDefaults", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertIntEqual(t, "Agent.TurnTimeoutMS", 3600000, cfg.Agent.TurnTimeoutMS)
	})

	t.Run("NullValueDefaults", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{"agent": map[string]any{"turn_timeout_ms": nil}})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertIntEqual(t, "Agent.TurnTimeoutMS", 3600000, cfg.Agent.TurnTimeoutMS)
	})

	t.Run("OutOfRangeUint64", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{"agent": map[string]any{"turn_timeout_ms": uint64(9223372036854775808)}})
		assertConfigErrorField(t, err, "agent.turn_timeout_ms")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", ErrIntegerOutOfRange.Error(), ce.Message)
	})

	t.Run("OutOfRangeFloat64", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{"agent": map[string]any{"turn_timeout_ms": float64(1e20)}})
		assertConfigErrorField(t, err, "agent.turn_timeout_ms")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", ErrIntegerOutOfRange.Error(), ce.Message)
	})
}

// TestNewServiceConfig_AgentStopGraceMS mirrors
// TestNewServiceConfig_AgentTurnTimeoutMS for agent.stop_grace_ms: a
// non-positive value is rejected, an absent key defaults to 5000, a
// non-integer value is rejected, and a value above MaxDurationMS is
// rejected with a message naming the ceiling.
//
// The default is a literal here because this layer cannot import the
// package that owns the built-in grace. That the two agree is asserted
// where both are in scope, in the orchestrator's tests.
func TestNewServiceConfig_AgentStopGraceMS(t *testing.T) {
	t.Parallel()

	t.Run("Zero", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{"agent": map[string]any{"stop_grace_ms": 0}})
		assertConfigErrorField(t, err, "agent.stop_grace_ms")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", "must be greater than 0", ce.Message)
	})

	t.Run("Negative", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{"agent": map[string]any{"stop_grace_ms": -1}})
		assertConfigErrorField(t, err, "agent.stop_grace_ms")
		var ce *ConfigError
		errors.As(err, &ce)
		assertStringEqual(t, "ConfigError.Message", "must be greater than 0", ce.Message)
	})

	t.Run("AbsentKeyDefaults", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertIntEqual(t, "Agent.StopGraceMS", 5000, cfg.Agent.StopGraceMS)
	})

	t.Run("NonInteger", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{"agent": map[string]any{"stop_grace_ms": "abc"}})
		assertConfigErrorField(t, err, "agent.stop_grace_ms")
		var ce *ConfigError
		errors.As(err, &ce)
		if !strings.Contains(ce.Message, "invalid integer value") {
			t.Errorf("ConfigError.Message = %q, want it to contain %q", ce.Message, "invalid integer value")
		}
	})

	t.Run("AboveCeiling", func(t *testing.T) {
		t.Parallel()
		// int64 throughout: int(MaxDurationMS) is a constant conversion
		// that does not fit a 32-bit int, so it fails to compile on such a
		// target rather than at run time. coerceInt accepts int64.
		over := MaxDurationMS + 1
		_, err := NewServiceConfig(map[string]any{"agent": map[string]any{"stop_grace_ms": over}})
		assertConfigErrorField(t, err, "agent.stop_grace_ms")
		var ce *ConfigError
		errors.As(err, &ce)
		wantMsg := fmt.Sprintf("must not exceed %d (about 292 years), got %d", MaxDurationMS, over)
		assertStringEqual(t, "ConfigError.Message", wantMsg, ce.Message)
	})
}

// TestPopulateCIFeedbackFromReactions exercises the bridge function that
// maps a ReactionConfig for the "ci_failure" kind into a CIFeedbackConfig.
func TestPopulateCIFeedbackFromReactions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		rc            ReactionConfig
		want          CIFeedbackConfig
		wantErr       bool
		wantField     string
		wantMsgSubstr string
	}{
		{
			name: "ProviderMapsToKind",
			rc: ReactionConfig{
				Provider:        "github-actions",
				MaxRetries:      2,
				Escalation:      "label",
				EscalationLabel: "needs-human",
			},
			want: CIFeedbackConfig{
				Kind:            "github-actions",
				MaxRetries:      2,
				MaxLogLines:     50,
				Escalation:      "label",
				EscalationLabel: "needs-human",
				WatchWindowMS:   ciWatchWindowDefaultMS,
				HoldTimeoutMS:   7200000,
			},
		},
		{
			name: "MaxLogLinesDefault",
			rc: ReactionConfig{
				Provider: "github-actions",
				Extra:    nil,
			},
			want: CIFeedbackConfig{
				Kind:          "github-actions",
				MaxLogLines:   50,
				WatchWindowMS: ciWatchWindowDefaultMS,
				HoldTimeoutMS: 7200000,
			},
		},
		{
			name: "MaxLogLinesFromExtra",
			rc: ReactionConfig{
				Provider: "github-actions",
				Extra:    map[string]any{"max_log_lines": 100},
			},
			want: CIFeedbackConfig{
				Kind:          "github-actions",
				MaxLogLines:   100,
				WatchWindowMS: ciWatchWindowDefaultMS,
				HoldTimeoutMS: 7200000,
			},
		},
		{
			name: "MaxLogLinesFromExtraFloat64",
			rc: ReactionConfig{
				Provider: "github",
				Extra:    map[string]any{"max_log_lines": float64(200)},
			},
			want: CIFeedbackConfig{
				Kind:          "github",
				MaxLogLines:   200,
				WatchWindowMS: ciWatchWindowDefaultMS,
				HoldTimeoutMS: 7200000,
			},
		},
		{
			name: "MaxLogLinesNegative",
			rc: ReactionConfig{
				Provider: "github-actions",
				Extra:    map[string]any{"max_log_lines": -1},
			},
			wantErr:   true,
			wantField: "reactions.ci_failure.max_log_lines",
		},
		{
			name: "MaxLogLinesNonInteger",
			rc: ReactionConfig{
				Provider: "github-actions",
				Extra:    map[string]any{"max_log_lines": "abc"},
			},
			wantErr:   true,
			wantField: "reactions.ci_failure.max_log_lines",
		},
		{
			name: "MaxLogLinesOutOfRangeUint64",
			rc: ReactionConfig{
				Provider: "github-actions",
				Extra:    map[string]any{"max_log_lines": uint64(9223372036854775808)},
			},
			wantErr:       true,
			wantField:     "reactions.ci_failure.max_log_lines",
			wantMsgSubstr: ErrIntegerOutOfRange.Error(),
		},
		{
			name: "MaxLogLinesOutOfRangeFloat64",
			rc: ReactionConfig{
				Provider: "github-actions",
				Extra:    map[string]any{"max_log_lines": float64(1e20)},
			},
			wantErr:       true,
			wantField:     "reactions.ci_failure.max_log_lines",
			wantMsgSubstr: ErrIntegerOutOfRange.Error(),
		},
		{
			name: "EmptyProviderReturnsZero",
			rc:   ReactionConfig{Provider: ""},
			want: CIFeedbackConfig{},
		},
		{
			name: "WatchWindowMSFromExtra",
			rc: ReactionConfig{
				Provider: "github-actions",
				Extra:    map[string]any{"watch_window_ms": 3600000},
			},
			want: CIFeedbackConfig{
				Kind:          "github-actions",
				MaxLogLines:   50,
				WatchWindowMS: 3600000,
				HoldTimeoutMS: 7200000,
			},
		},
		{
			name: "WatchWindowMSExplicitZeroDisablesBound",
			rc: ReactionConfig{
				Provider: "github-actions",
				Extra:    map[string]any{"watch_window_ms": 0},
			},
			want: CIFeedbackConfig{
				Kind:          "github-actions",
				MaxLogLines:   50,
				WatchWindowMS: 0,
				HoldTimeoutMS: 7200000,
			},
		},
		{
			name: "WatchWindowMSNegative",
			rc: ReactionConfig{
				Provider: "github-actions",
				Extra:    map[string]any{"watch_window_ms": -1},
			},
			wantErr:   true,
			wantField: "reactions.ci_failure.watch_window_ms",
		},
		{
			name: "WatchWindowMSNonInteger",
			rc: ReactionConfig{
				Provider: "github-actions",
				Extra:    map[string]any{"watch_window_ms": "abc"},
			},
			wantErr:   true,
			wantField: "reactions.ci_failure.watch_window_ms",
		},
		{
			name: "WatchWindowMSCeilingAccepted",
			rc: ReactionConfig{
				Provider: "github-actions",
				Extra:    map[string]any{"watch_window_ms": 9223372036854},
			},
			want: CIFeedbackConfig{
				Kind:          "github-actions",
				MaxLogLines:   50,
				WatchWindowMS: 9223372036854,
				HoldTimeoutMS: 7200000,
			},
		},
		{
			name: "WatchWindowMSAboveCeiling",
			rc: ReactionConfig{
				Provider: "github-actions",
				Extra:    map[string]any{"watch_window_ms": 9223372036855},
			},
			wantErr:       true,
			wantField:     "reactions.ci_failure.watch_window_ms",
			wantMsgSubstr: "must not exceed",
		},
		{
			name: "WatchWindowMSWrapFixtureOne",
			rc: ReactionConfig{
				Provider: "github-actions",
				Extra:    map[string]any{"watch_window_ms": 18446744073710},
			},
			wantErr:   true,
			wantField: "reactions.ci_failure.watch_window_ms",
		},
		{
			name: "WatchWindowMSWrapFixtureTwo",
			rc: ReactionConfig{
				Provider: "github-actions",
				Extra:    map[string]any{"watch_window_ms": 18446744073709},
			},
			wantErr:   true,
			wantField: "reactions.ci_failure.watch_window_ms",
		},
		{
			name: "WatchWindowMSWrapFixtureThree",
			rc: ReactionConfig{
				Provider: "github-actions",
				Extra:    map[string]any{"watch_window_ms": 99999999999999},
			},
			wantErr:   true,
			wantField: "reactions.ci_failure.watch_window_ms",
		},
		{
			name: "EscalationAndLabelPassThrough",
			rc: ReactionConfig{
				Provider:        "circle-ci",
				Escalation:      "comment",
				EscalationLabel: "blocked",
				MaxRetries:      5,
			},
			want: CIFeedbackConfig{
				Kind:            "circle-ci",
				MaxRetries:      5,
				MaxLogLines:     50,
				Escalation:      "comment",
				EscalationLabel: "blocked",
				WatchWindowMS:   ciWatchWindowDefaultMS,
				HoldTimeoutMS:   7200000,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := populateCIFeedbackFromReactions(tt.rc)

			if tt.wantErr {
				assertConfigErrorField(t, err, tt.wantField)
				if tt.wantMsgSubstr != "" {
					var ce *ConfigError
					if errors.As(err, &ce) && !strings.Contains(ce.Message, tt.wantMsgSubstr) {
						t.Errorf("ConfigError.Message = %q, want substring %q", ce.Message, tt.wantMsgSubstr)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("populateCIFeedbackFromReactions() unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("populateCIFeedbackFromReactions() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestHoldHandoffConfigRejected(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		handoffState string
		extra        map[string]any
		wantField    string
		wantMessage  string
	}{
		{
			name:         "a timeout of zero",
			handoffState: "In Review",
			extra:        map[string]any{"hold_handoff": true, "hold_timeout_ms": 0},
			wantField:    "reactions.ci_failure.hold_timeout_ms",
		},
		{
			name:        "a hold without a handoff state",
			extra:       map[string]any{"hold_handoff": true},
			wantField:   "tracker.handoff_state",
			wantMessage: "tracker.handoff_state is required when reactions.ci_failure.hold_handoff is true",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			reaction := map[string]any{"provider": "github"}
			maps.Copy(reaction, tt.extra)
			raw := map[string]any{"reactions": map[string]any{"ci_failure": reaction}}
			if tt.handoffState != "" {
				raw["tracker"] = map[string]any{"handoff_state": tt.handoffState}
			}

			_, err := NewServiceConfig(raw)

			assertConfigErrorField(t, err, tt.wantField)
			var ce *ConfigError
			if tt.wantMessage != "" && errors.As(err, &ce) && ce.Message != tt.wantMessage {
				t.Errorf("ConfigError.Message = %q, want %q", ce.Message, tt.wantMessage)
			}
		})
	}
}

func TestCIFailureMigration(t *testing.T) {
	t.Parallel()

	t.Run("Reactions/CIFailure/ProviderMapsToKind", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"ci_failure": map[string]any{
					"provider": "github-actions",
				},
			},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertStringEqual(t, "CIFeedback.Kind", "github-actions", cfg.CIFeedback.Kind)
	})

	t.Run("Reactions/CIFailure/MaxLogLinesFromExtra", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"ci_failure": map[string]any{
					"provider":      "github-actions",
					"max_log_lines": 100,
				},
			},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertIntEqual(t, "CIFeedback.MaxLogLines", 100, cfg.CIFeedback.MaxLogLines)
	})

	t.Run("Reactions/CIFailure/MaxLogLinesDefault", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"ci_failure": map[string]any{
					"provider": "github-actions",
				},
			},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertIntEqual(t, "CIFeedback.MaxLogLines", 50, cfg.CIFeedback.MaxLogLines)
	})

	t.Run("Reactions/CIFailure/MaxLogLinesNegative", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"ci_failure": map[string]any{
					"provider":      "github-actions",
					"max_log_lines": -1,
				},
			},
		})
		assertConfigErrorField(t, err, "reactions.ci_failure.max_log_lines")
	})

	t.Run("Reactions/CIFailure/MaxLogLinesNonInteger", func(t *testing.T) {
		t.Parallel()
		_, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"ci_failure": map[string]any{
					"provider":      "github-actions",
					"max_log_lines": "abc",
				},
			},
		})
		assertConfigErrorField(t, err, "reactions.ci_failure.max_log_lines")
	})

	t.Run("Reactions/CIFailure/RemovedFromReactionsMap", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"ci_failure": map[string]any{
					"provider": "github-actions",
				},
			},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		if _, ok := cfg.Reactions["ci_failure"]; ok {
			t.Error("Reactions[\"ci_failure\"] still present; want removed after migration")
		}
	})

	t.Run("Reactions/CIFailure/OtherReactionsPreserved", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"ci_failure": map[string]any{
					"provider": "github-actions",
				},
				"review_comments": map[string]any{
					"max_retries": 3,
				},
			},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		if _, ok := cfg.Reactions["review_comments"]; !ok {
			t.Error("Reactions[\"review_comments\"] missing; want preserved")
		}
	})

	t.Run("Reactions/CIFailure/EmptyProvider", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"ci_failure": map[string]any{},
			},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertStringEqual(t, "CIFeedback.Kind", "", cfg.CIFeedback.Kind)
	})

	t.Run("ReactionsCIFailure/ExplicitValues", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"ci_failure": map[string]any{
					"provider":         "github-actions",
					"max_retries":      4,
					"max_log_lines":    75,
					"escalation":       "comment",
					"escalation_label": "ci-blocked",
				},
			},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		assertStringEqual(t, "CIFeedback.Kind", "github-actions", cfg.CIFeedback.Kind)
		assertIntEqual(t, "CIFeedback.MaxRetries", 4, cfg.CIFeedback.MaxRetries)
		assertIntEqual(t, "CIFeedback.MaxLogLines", 75, cfg.CIFeedback.MaxLogLines)
		assertStringEqual(t, "CIFeedback.Escalation", "comment", cfg.CIFeedback.Escalation)
		assertStringEqual(t, "CIFeedback.EscalationLabel", "ci-blocked", cfg.CIFeedback.EscalationLabel)
	})

	t.Run("Provider/ParsedForNonCIReaction", func(t *testing.T) {
		t.Parallel()
		cfg, err := NewServiceConfig(map[string]any{
			"reactions": map[string]any{
				"review_comments": map[string]any{
					"provider": "github",
				},
			},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		rc, ok := cfg.Reactions["review_comments"]
		if !ok {
			t.Fatal("Reactions[\"review_comments\"] missing")
		}
		assertStringEqual(t, "Reactions[review_comments].Provider", "github", rc.Provider)
	})
}

// TestExtensionEnvRefPaths covers the section-relative view of the
// pre-resolution snapshot: a slice element and a nested field under the
// named section are reported with the section prefix stripped, a leaf
// under another section is excluded, and a section holding no reference
// reports nil.
func TestExtensionEnvRefPaths(t *testing.T) {
	t.Parallel()

	cfg := ServiceConfig{
		extensionsPreResolution: map[string]string{
			"worker.ssh_pass_env[1]": "$SORTIE_TEST_ENV_REF_PATHS",
			"worker.nested.field":    "${SORTIE_TEST_ENV_REF_PATHS}",
			"other.key":              "$SORTIE_TEST_ENV_REF_PATHS",
		},
	}

	got := cfg.ExtensionEnvRefPaths("worker")
	want := map[string]bool{"ssh_pass_env[1]": true, "nested.field": true}
	if len(got) != len(want) {
		t.Fatalf("ExtensionEnvRefPaths(\"worker\") = %v, want %v", got, want)
	}
	for path := range want {
		if !got[path] {
			t.Errorf("ExtensionEnvRefPaths(\"worker\") = %v, want it to report %q", got, path)
		}
	}

	if got := cfg.ExtensionEnvRefPaths("absent"); got != nil {
		t.Errorf("ExtensionEnvRefPaths(\"absent\") = %v, want nil", got)
	}
}

// TestResolveExtensionEnvRefs covers the recursive walker at the unit level:
// nested maps, slices of strings, slices of maps, non-string leaves, nil map,
// the braced ${VAR} form, and the $$ -> "" contract.
func TestResolveExtensionEnvRefs(t *testing.T) {
	t.Run("NilMap", func(t *testing.T) {
		t.Parallel()
		snapshot := resolveExtensionEnvRefs(nil)
		if snapshot != nil {
			t.Errorf("resolveExtensionEnvRefs(nil) = %v, want nil", snapshot)
		}
	})

	t.Run("NestedMap", func(t *testing.T) {
		t.Setenv("SORTIE_TEST_512_NESTED_A", "tok-abc")

		ext := map[string]any{
			"myext": map[string]any{
				"api_key": "$SORTIE_TEST_512_NESTED_A",
				"host":    "literal-host",
			},
		}
		snapshot := resolveExtensionEnvRefs(ext)

		inner, ok := ext["myext"].(map[string]any)
		if !ok {
			t.Fatal("ext[myext] is not a map")
		}
		assertStringEqual(t, "myext.api_key resolved", "tok-abc", inner["api_key"].(string))
		assertStringEqual(t, "myext.host unchanged", "literal-host", inner["host"].(string))

		if snapshot == nil {
			t.Fatal("snapshot is nil, want non-nil")
		}
		if _, ok := snapshot["myext.api_key"]; !ok {
			t.Error("snapshot missing key myext.api_key")
		}
		if _, ok := snapshot["myext.host"]; ok {
			t.Error("snapshot must not record literal (no $) values")
		}
	})

	t.Run("SliceOfStrings", func(t *testing.T) {
		t.Setenv("SORTIE_TEST_512_HOST", "deploy.example.com")

		ext := map[string]any{
			"worker": map[string]any{
				"ssh_hosts": []any{"$SORTIE_TEST_512_HOST", "literal-host"},
			},
		}
		snapshot := resolveExtensionEnvRefs(ext)

		worker := ext["worker"].(map[string]any)
		hosts := worker["ssh_hosts"].([]any)
		assertStringEqual(t, "ssh_hosts[0] resolved", "deploy.example.com", hosts[0].(string))
		assertStringEqual(t, "ssh_hosts[1] literal unchanged", "literal-host", hosts[1].(string))

		if snapshot == nil {
			t.Fatal("snapshot is nil")
		}
		if _, ok := snapshot["worker.ssh_hosts[0]"]; !ok {
			t.Error("snapshot missing key worker.ssh_hosts[0]")
		}
		if _, ok := snapshot["worker.ssh_hosts[1]"]; ok {
			t.Error("snapshot must not record literal (no $) element")
		}
	})

	t.Run("SliceOfMaps", func(t *testing.T) {
		t.Setenv("SORTIE_TEST_512_SMAP_KEY", "nested-value")

		ext := map[string]any{
			"myext": map[string]any{
				"servers": []any{
					map[string]any{"key": "$SORTIE_TEST_512_SMAP_KEY"},
					map[string]any{"key": "plain"},
				},
			},
		}
		snapshot := resolveExtensionEnvRefs(ext)

		inner := ext["myext"].(map[string]any)
		servers := inner["servers"].([]any)
		first := servers[0].(map[string]any)
		second := servers[1].(map[string]any)
		assertStringEqual(t, "servers[0].key resolved", "nested-value", first["key"].(string))
		assertStringEqual(t, "servers[1].key literal", "plain", second["key"].(string))

		if snapshot == nil {
			t.Fatal("snapshot is nil")
		}
		if _, ok := snapshot["myext.servers[0].key"]; !ok {
			t.Error("snapshot missing myext.servers[0].key")
		}
		if _, ok := snapshot["myext.servers[1].key"]; ok {
			t.Error("snapshot must not record literal value")
		}
	})

	t.Run("NonStringLeavesUntouched", func(t *testing.T) {
		t.Parallel()

		ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		ext := map[string]any{
			"myext": map[string]any{
				"port":    8080,
				"ratio":   float64(3.14),
				"enabled": true,
				"limit":   int64(100),
				"ts":      ts,
				"nothing": nil,
			},
		}
		snapshot := resolveExtensionEnvRefs(ext)

		inner := ext["myext"].(map[string]any)
		if inner["port"] != 8080 {
			t.Errorf("port = %v, want 8080", inner["port"])
		}
		if inner["ratio"] != float64(3.14) {
			t.Errorf("ratio = %v, want 3.14", inner["ratio"])
		}
		if inner["enabled"] != true {
			t.Errorf("enabled = %v, want true", inner["enabled"])
		}
		if inner["limit"] != int64(100) {
			t.Errorf("limit = %v, want int64(100)", inner["limit"])
		}
		if inner["ts"] != ts {
			t.Errorf("ts = %v, want %v", inner["ts"], ts)
		}
		if inner["nothing"] != nil {
			t.Errorf("nothing = %v, want nil", inner["nothing"])
		}
		if snapshot != nil {
			t.Errorf("snapshot = %v, want nil (no $ leaves)", snapshot)
		}
	})

	t.Run("LiteralsWithoutDollar", func(t *testing.T) {
		t.Parallel()

		ext := map[string]any{
			"logging": map[string]any{"level": "debug"},
		}
		snapshot := resolveExtensionEnvRefs(ext)

		inner := ext["logging"].(map[string]any)
		assertStringEqual(t, "logging.level unchanged", "debug", inner["level"].(string))
		if snapshot != nil {
			t.Errorf("snapshot = %v, want nil (no $ in any leaf)", snapshot)
		}
	})

	t.Run("BracedForm", func(t *testing.T) {
		t.Setenv("SORTIE_TEST_512_BRACE", "braced-value")

		ext := map[string]any{
			"myext": map[string]any{"key": "${SORTIE_TEST_512_BRACE}"},
		}
		snapshot := resolveExtensionEnvRefs(ext)

		inner := ext["myext"].(map[string]any)
		assertStringEqual(t, "myext.key resolved via ${}", "braced-value", inner["key"].(string))
		if snapshot == nil {
			t.Fatal("snapshot is nil")
		}
		if _, ok := snapshot["myext.key"]; !ok {
			t.Error("snapshot missing myext.key for ${VAR} form")
		}
	})

	t.Run("DollarDollar", func(t *testing.T) {
		t.Parallel()
		// os.ExpandEnv("$$") returns ""; the $$ sequence is consumed
		// and maps to an empty variable name which expands to empty.
		// This is the documented behavior (no custom $$ escape).
		ext := map[string]any{"myext": map[string]any{"val": "$$"}}
		resolveExtensionEnvRefs(ext)

		inner := ext["myext"].(map[string]any)
		assertStringEqual(t, "myext.val after $$ expansion", "", inner["val"].(string))
	})
}

// TestNewServiceConfigExtensions covers extension-walker integration through
// NewServiceConfig: SORTIE_* precedence, unknown leaf types, and slice-of-strings.
func TestNewServiceConfigExtensions(t *testing.T) {
	t.Run("SortiePrecedence", func(t *testing.T) {
		// SORTIE_TRACKER_API_KEY overrides the YAML value for the core field;
		// a sibling extension $VAR is resolved against the same environment.
		t.Setenv("SORTIE_TRACKER_API_KEY", "from-env-override")
		t.Setenv("SORTIE_TEST_512_EXT_KEY", "ext-resolved-value")

		cfg, err := NewServiceConfig(map[string]any{
			"tracker": map[string]any{
				"kind":    "file",
				"api_key": "$SORTIE_TEST_512_EXT_KEY",
			},
			"myext": map[string]any{
				"api_key": "$SORTIE_TEST_512_EXT_KEY",
			},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		// Core field: the SORTIE_* override wins.
		assertStringEqual(t, "Tracker.APIKey", "from-env-override", cfg.Tracker.APIKey)
		// Extension field: $VAR resolved against process environment.
		extMap, ok := cfg.extensions["myext"].(map[string]any)
		if !ok {
			t.Fatal("cfg.extensions[myext] not a map")
		}
		assertStringEqual(t, "myext.api_key resolved", "ext-resolved-value", extMap["api_key"].(string))
	})

	t.Run("NestedSliceOfStrings", func(t *testing.T) {
		t.Setenv("SORTIE_TEST_512_DEPLOY", "prod.example.com")

		cfg, err := NewServiceConfig(map[string]any{
			"worker": map[string]any{
				"ssh_hosts": []any{"$SORTIE_TEST_512_DEPLOY", "literal-host"},
			},
		})
		if err != nil {
			t.Fatalf("NewServiceConfig: %v", err)
		}
		workerExt, ok := cfg.extensions["worker"].(map[string]any)
		if !ok {
			t.Fatal("cfg.extensions[worker] not a map")
		}
		hosts, ok := workerExt["ssh_hosts"].([]any)
		if !ok {
			t.Fatal("worker.ssh_hosts not a []any")
		}
		assertStringEqual(t, "ssh_hosts[0] resolved", "prod.example.com", hosts[0].(string))
		assertStringEqual(t, "ssh_hosts[1] literal", "literal-host", hosts[1].(string))
	})

	t.Run("NoPanicOnUnexpectedLeafType", func(t *testing.T) {
		t.Parallel()
		// An int32 value is not produced by yaml.v3 decode-to-any but can
		// appear in Go-constructed test maps. The walker MUST NOT panic.
		raw := map[string]any{
			"myext": map[string]any{
				"count": int32(42),
				"name":  "literal",
			},
		}
		// Verify no panic.
		cfg, err := NewServiceConfig(raw)
		if err != nil {
			t.Fatalf("NewServiceConfig with int32 leaf: %v", err)
		}
		extMap, ok := cfg.extensions["myext"].(map[string]any)
		if !ok {
			t.Fatal("cfg.extensions[myext] not a map")
		}
		if extMap["count"] != int32(42) {
			t.Errorf("myext.count = %v (%T), want int32(42)", extMap["count"], extMap["count"])
		}
	})

	t.Run("WalkerPanicFreeOnUnknownLeafType", func(t *testing.T) {
		t.Parallel()
		// A func() value is definitely not a yaml.v3 leaf type.
		// The walker default arm must return it unchanged without panicking.
		fn := func() {}
		ext := map[string]any{
			"myext": map[string]any{
				"callback": fn,
				"name":     "plain",
			},
		}
		// Must not panic.
		snapshot := resolveExtensionEnvRefs(ext)

		inner := ext["myext"].(map[string]any)
		// callback must be returned unchanged (non-nil, same function value).
		if inner["callback"] == nil {
			t.Error("callback became nil; want original func value preserved")
		}
		// No snapshot entry for non-string leaves.
		if snapshot != nil {
			t.Errorf("snapshot = %v, want nil for non-string ext with no $ leaves", snapshot)
		}
	})
}

func agentAdapterMap(cfg ServiceConfig, kind string) map[string]any {
	passthrough, _, _ := agentAdapterConfig(cfg, kind)
	return passthrough
}

// TestAgentAdapterConfig_ExactlySixKeysWithNoExtensions asserts that
// AgentAdapterConfig returns exactly the six documented keys when
// cfg.extensions carries no sub-object for kind.
func TestAgentAdapterConfig_ExactlySixKeysWithNoExtensions(t *testing.T) {
	t.Parallel()

	cfg := ServiceConfig{
		Agent: AgentConfig{
			Kind:           "claude-code",
			Command:        "claude",
			TurnTimeoutMS:  3600000,
			ReadTimeoutMS:  5000,
			StallTimeoutMS: 300000,
			StopGraceMS:    5000,
		},
	}

	got := agentAdapterMap(cfg, "claude-code")

	want := map[string]any{
		"kind":             "claude-code",
		"command":          "claude",
		"turn_timeout_ms":  3600000,
		"read_timeout_ms":  5000,
		"stall_timeout_ms": 300000,
		"stop_grace_ms":    5000,
	}
	if len(got) != len(want) {
		t.Fatalf("AgentAdapterConfig() = %v (len %d), want exactly %d keys: %v", got, len(got), len(want), want)
	}
	for key, wantVal := range want {
		if gotVal, ok := got[key]; !ok || gotVal != wantVal {
			t.Errorf("AgentAdapterConfig()[%q] = %v, want %v", key, gotVal, wantVal)
		}
	}
}

// TestAgentAdapterConfig_KindParameterOverridesAgentKind asserts that the
// "kind" key carries the kind parameter rather than cfg.Agent.Kind, so a
// dispatch-rule-routed kind resolves correctly.
func TestAgentAdapterConfig_KindParameterOverridesAgentKind(t *testing.T) {
	t.Parallel()

	cfg := ServiceConfig{Agent: AgentConfig{Kind: "claude-code"}}

	got := agentAdapterMap(cfg, "codex")

	if got["kind"] != "codex" {
		t.Errorf(`AgentAdapterConfig(cfg, "codex")["kind"] = %v, want "codex"`, got["kind"])
	}
}

// TestAgentAdapterConfig_ExtensionCollisionWithOrchestratorOnlyFieldSurvives
// asserts that an extension key whose name collides with an
// orchestrator-only field (max_turns is consumed through the typed
// AgentConfig, never placed in this map) survives the merge untouched,
// proving the exclusion the godoc documents actually holds rather than
// being shadowed by a pre-set key of the same name.
func TestAgentAdapterConfig_ExtensionCollisionWithOrchestratorOnlyFieldSurvives(t *testing.T) {
	t.Parallel()

	cfg := ServiceConfig{
		Agent: AgentConfig{
			Kind:     "codex",
			Command:  "codex",
			MaxTurns: 20,
		},
		extensions: map[string]any{
			"codex": map[string]any{
				"max_turns":       float64(5),
				"approval_policy": "never",
			},
		},
	}

	got := agentAdapterMap(cfg, "codex")

	if got["max_turns"] != float64(5) {
		t.Errorf(`AgentAdapterConfig()["max_turns"] = %v, want the extension value 5 (not shadowed by cfg.Agent.MaxTurns)`, got["max_turns"])
	}
	if got["approval_policy"] != "never" {
		t.Errorf(`AgentAdapterConfig()["approval_policy"] = %v, want "never"`, got["approval_policy"])
	}

	// The exact key set: the six documented keys plus the two merged
	// extension keys, nothing else.
	wantKeys := []string{"kind", "command", "turn_timeout_ms", "read_timeout_ms", "stall_timeout_ms", "stop_grace_ms", "max_turns", "approval_policy"}
	if len(got) != len(wantKeys) {
		t.Fatalf("AgentAdapterConfig() = %v (len %d), want exactly the keys %v", got, len(got), wantKeys)
	}
	for _, key := range wantKeys {
		if _, ok := got[key]; !ok {
			t.Errorf("AgentAdapterConfig() missing key %q; got %v", key, got)
		}
	}
}

// TestAgentAdapterConfig_DoesNotOverwriteDocumentedKeys asserts that an
// extension sub-object cannot shadow any of the five documented keys:
// the merge only fills keys absent from the map built from cfg.Agent's
// typed fields.
func TestAgentAdapterConfig_DoesNotOverwriteDocumentedKeys(t *testing.T) {
	t.Parallel()

	cfg := ServiceConfig{
		Agent: AgentConfig{Kind: "codex", Command: "codex"},
		extensions: map[string]any{
			"codex": map[string]any{
				"command": "should-not-win",
			},
		},
	}

	got := agentAdapterMap(cfg, "codex")

	if got["command"] != "codex" {
		t.Errorf(`AgentAdapterConfig()["command"] = %v, want "codex" (the typed field, not the extension override)`, got["command"])
	}
}

// TestAgentAdapterConfig_FreshMapPerCall asserts the returned map is
// freshly allocated on every call: mutating one call's result must not
// affect another.
func TestAgentAdapterConfig_FreshMapPerCall(t *testing.T) {
	t.Parallel()

	cfg := ServiceConfig{Agent: AgentConfig{Kind: "codex", Command: "codex"}}

	first := agentAdapterMap(cfg, "codex")
	first["command"] = "mutated"

	second := agentAdapterMap(cfg, "codex")
	if second["command"] != "codex" {
		t.Errorf(`AgentAdapterConfig() second call ["command"] = %v, want "codex" (unaffected by mutating the first call's map)`, second["command"])
	}
}

// TestExtensionBlockPresence_ZeroValue asserts that a declared-but-unset
// ExtensionBlockPresence equals ExtensionBlockPresent, so a value nothing
// computed draws no diagnostic from a consumer that fails open on it.
func TestExtensionBlockPresence_ZeroValue(t *testing.T) {
	t.Parallel()

	var presence ExtensionBlockPresence

	if presence != ExtensionBlockPresent {
		t.Errorf("zero-value ExtensionBlockPresence = %v, want ExtensionBlockPresent", presence)
	}
}

// TestAgentAdapterConfig_BlockPresenceAbsent asserts that a kind key
// absent from extensions yields ExtensionBlockAbsent and no description.
func TestAgentAdapterConfig_BlockPresenceAbsent(t *testing.T) {
	t.Parallel()

	cfg := ServiceConfig{Agent: AgentConfig{Kind: "claude-code"}}

	_, presence, description := agentAdapterConfig(cfg, "codex")

	if presence != ExtensionBlockAbsent {
		t.Errorf("agentAdapterConfig(cfg, %q) presence = %v, want ExtensionBlockAbsent", "codex", presence)
	}
	if description != "" {
		t.Errorf("agentAdapterConfig(cfg, %q) description = %q, want empty", "codex", description)
	}
}

// TestAgentAdapterConfig_BlockPresenceEmptyMapping asserts that an empty
// mapping under the kind key yields ExtensionBlockPresent.
func TestAgentAdapterConfig_BlockPresenceEmptyMapping(t *testing.T) {
	t.Parallel()

	cfg := ServiceConfig{}
	cfg.SetExtensionSection("codex", map[string]any{})

	_, presence, description := agentAdapterConfig(cfg, "codex")

	if presence != ExtensionBlockPresent {
		t.Errorf("agentAdapterConfig(cfg, %q) presence = %v, want ExtensionBlockPresent", "codex", presence)
	}
	if description != "" {
		t.Errorf("agentAdapterConfig(cfg, %q) description = %q, want empty", "codex", description)
	}
}

// TestAgentAdapterConfig_BlockPresenceYAMLNull asserts that an untyped
// YAML null under the kind key yields ExtensionBlockPresent. The fixture
// is built through NewServiceConfig from a raw map holding an untyped
// nil, never SetExtensionSection(kind, nil): the latter stores a typed
// map[string]any(nil), whose two-result type assertion succeeds and
// would report ExtensionBlockPresent for the wrong reason.
func TestAgentAdapterConfig_BlockPresenceYAMLNull(t *testing.T) {
	t.Parallel()

	cfg, err := NewServiceConfig(map[string]any{"codex": nil})
	if err != nil {
		t.Fatalf("NewServiceConfig: %v", err)
	}

	_, presence, description := agentAdapterConfig(cfg, "codex")

	if presence != ExtensionBlockPresent {
		t.Errorf("agentAdapterConfig(cfg, %q) presence = %v, want ExtensionBlockPresent", "codex", presence)
	}
	if description != "" {
		t.Errorf("agentAdapterConfig(cfg, %q) description = %q, want empty", "codex", description)
	}
}

// TestAgentAdapterConfig_BlockPresenceNotAMapping asserts that a scalar
// or sequence value under the kind key yields ExtensionBlockNotAMapping
// with a non-empty description.
func TestAgentAdapterConfig_BlockPresenceNotAMapping(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		value any
	}{
		{"string value", "o3"},
		{"sequence value", []any{"a", "b"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := ServiceConfig{extensions: map[string]any{"codex": tt.value}}

			_, presence, description := agentAdapterConfig(cfg, "codex")

			if presence != ExtensionBlockNotAMapping {
				t.Errorf("agentAdapterConfig(cfg, %q) presence = %v, want ExtensionBlockNotAMapping", "codex", presence)
			}
			if description == "" {
				t.Errorf("agentAdapterConfig(cfg, %q) description = %q, want non-empty", "codex", description)
			}
		})
	}
}

// TestResolveAgentSettings_BlockPresenceMatchesAgentAdapterConfig asserts
// that ResolveAgentSettings.BlockPresence and .BlockDescription carry the
// same values agentAdapterConfig's second and third return values carry
// for the same kind, so the field-population path in ResolveAgentSettings
// itself is covered, not only agentAdapterConfig.
func TestResolveAgentSettings_BlockPresenceMatchesAgentAdapterConfig(t *testing.T) {
	t.Parallel()

	cfg := ServiceConfig{extensions: map[string]any{"codex": "o3"}}

	_, wantPresence, wantDescription := agentAdapterConfig(cfg, "codex")
	got := ResolveAgentSettings(cfg, SettingsSelection{Kind: "codex"}, "")

	if got.BlockPresence != wantPresence {
		t.Errorf("ResolveAgentSettings().BlockPresence = %v, want %v", got.BlockPresence, wantPresence)
	}
	if got.BlockDescription != wantDescription {
		t.Errorf("ResolveAgentSettings().BlockDescription = %q, want %q", got.BlockDescription, wantDescription)
	}
}

// TestResolveAgentSettings_MCPConfigPath covers every row of the
// mcp_config resolution table: the kind's block may be absent or not
// an object, the block may carry no mcp_config or a non-string one,
// the value may be empty, absolute, or relative with the workflow
// directory present or empty.
func TestResolveAgentSettings_MCPConfigPath(t *testing.T) {
	t.Parallel()

	// filepath.FromSlash("/abs/op.json") yields a drive-relative path
	// on Windows, which filepath.IsAbs correctly rejects. Resolve it to
	// a genuinely absolute path so the case tests absoluteness rather
	// than the host's path syntax.
	absOperatorPath, err := filepath.Abs(filepath.FromSlash("/abs/op.json"))
	if err != nil {
		t.Fatalf("filepath.Abs: %v", err)
	}

	tests := []struct {
		name        string
		cfg         ServiceConfig
		kind        string
		workflowDir string
		wantPath    string
	}{
		{
			name:        "kind has no block",
			cfg:         ServiceConfig{Agent: AgentConfig{Kind: "claude-code"}},
			kind:        "codex",
			workflowDir: "/wf",
			wantPath:    "",
		},
		{
			name: "block is not an object",
			cfg: ServiceConfig{extensions: map[string]any{
				"codex": "not-a-map",
			}},
			kind:        "codex",
			workflowDir: "/wf",
			wantPath:    "",
		},
		{
			name: "block has no mcp_config key",
			cfg: ServiceConfig{extensions: map[string]any{
				"codex": map[string]any{"approval_policy": "never"},
			}},
			kind:        "codex",
			workflowDir: "/wf",
			wantPath:    "",
		},
		{
			name: "mcp_config is not a string",
			cfg: ServiceConfig{extensions: map[string]any{
				"codex": map[string]any{"mcp_config": 42},
			}},
			kind:        "codex",
			workflowDir: "/wf",
			wantPath:    "",
		},
		{
			name: "mcp_config is the empty string",
			cfg: ServiceConfig{extensions: map[string]any{
				"codex": map[string]any{"mcp_config": ""},
			}},
			kind:        "codex",
			workflowDir: "/wf",
			wantPath:    "",
		},
		{
			name: "mcp_config is an absolute path",
			cfg: ServiceConfig{extensions: map[string]any{
				"codex": map[string]any{"mcp_config": absOperatorPath},
			}},
			kind:        "codex",
			workflowDir: "/wf",
			wantPath:    absOperatorPath,
		},
		{
			name: "mcp_config is relative and workflowDir is non-empty",
			cfg: ServiceConfig{extensions: map[string]any{
				"codex": map[string]any{"mcp_config": "op.json"},
			}},
			kind:        "codex",
			workflowDir: "/wf",
			wantPath:    filepath.Join("/wf", "op.json"),
		},
		{
			name: "mcp_config is relative and workflowDir is empty",
			cfg: ServiceConfig{extensions: map[string]any{
				"codex": map[string]any{"mcp_config": "op.json"},
			}},
			kind:        "codex",
			workflowDir: "",
			wantPath:    "op.json",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := ResolveAgentSettings(tt.cfg, SettingsSelection{Kind: tt.kind}, tt.workflowDir)

			if got.MCPConfigPath != tt.wantPath {
				t.Errorf("ResolveAgentSettings(cfg, %q, %q).MCPConfigPath = %q, want %q", tt.kind, tt.workflowDir, got.MCPConfigPath, tt.wantPath)
			}
			if got.Kind != tt.kind {
				t.Errorf("ResolveAgentSettings(cfg, %q, %q).Kind = %q, want %q", tt.kind, tt.workflowDir, got.Kind, tt.kind)
			}
		})
	}
}

// TestResolveAgentSettings_PassthroughMatchesAgentAdapterConfig asserts
// that AgentSettings.Passthrough carries exactly what AgentAdapterConfig
// returns for the same kind, so the two producers can never disagree.
func TestResolveAgentSettings_PassthroughMatchesAgentAdapterConfig(t *testing.T) {
	t.Parallel()

	cfg := ServiceConfig{
		Agent: AgentConfig{Kind: "claude-code", Command: "claude"},
		extensions: map[string]any{
			"codex": map[string]any{"approval_policy": "never"},
		},
	}

	got := ResolveAgentSettings(cfg, SettingsSelection{Kind: "codex"}, "")
	want := agentAdapterMap(cfg, "codex")

	if len(got.Passthrough) != len(want) {
		t.Fatalf("ResolveAgentSettings().Passthrough = %v (len %d), want %v (len %d)", got.Passthrough, len(got.Passthrough), want, len(want))
	}
	for k, wantVal := range want {
		if gotVal, ok := got.Passthrough[k]; !ok || gotVal != wantVal {
			t.Errorf("ResolveAgentSettings().Passthrough[%q] = %v, want %v", k, gotVal, wantVal)
		}
	}
}

// TestResolveAgentSettings_IndependentAllocationAcrossCalls asserts that
// two calls return independently allocated Passthrough maps: mutating
// one call's result must not affect another.
func TestResolveAgentSettings_IndependentAllocationAcrossCalls(t *testing.T) {
	t.Parallel()

	cfg := ServiceConfig{Agent: AgentConfig{Kind: "codex", Command: "codex"}}

	first := ResolveAgentSettings(cfg, SettingsSelection{Kind: "codex"}, "")
	first.Passthrough["command"] = "mutated"

	second := ResolveAgentSettings(cfg, SettingsSelection{Kind: "codex"}, "")
	if second.Passthrough["command"] != "codex" {
		t.Errorf(`ResolveAgentSettings() second call Passthrough["command"] = %v, want "codex" (unaffected by mutating the first call's map)`, second.Passthrough["command"])
	}
}

// MergeAdapterExtensions tests.
//
// These cases re-home the coverage cmd/sortie's now-deleted
// TestMergeExtensions gave the duplicate mergeExtensions helper before
// it was removed in favor of this primitive: nil maps, non-overwrite of
// an existing key, and the claude-code extension merge.

func TestMergeAdapterExtensions(t *testing.T) {
	t.Parallel()

	t.Run("copies extension keys", func(t *testing.T) {
		t.Parallel()

		dst := map[string]any{"kind": "file"}
		cfg := ServiceConfig{extensions: map[string]any{
			"file": map[string]any{"path": "issues.json", "extra": 42},
		}}

		MergeAdapterExtensions(dst, cfg, "file")

		if dst["path"] != "issues.json" {
			t.Errorf("dst[%q] = %v, want %q", "path", dst["path"], "issues.json")
		}
		if dst["extra"] != 42 {
			t.Errorf("dst[%q] = %v, want %d", "extra", dst["extra"], 42)
		}
	})

	t.Run("does not overwrite existing keys", func(t *testing.T) {
		t.Parallel()

		dst := map[string]any{"kind": "file", "path": "original.json"}
		cfg := ServiceConfig{extensions: map[string]any{
			"file": map[string]any{"path": "overridden.json"},
		}}

		MergeAdapterExtensions(dst, cfg, "file")

		if dst["path"] != "original.json" {
			t.Errorf("dst[%q] = %v, want %q (must not overwrite)", "path", dst["path"], "original.json")
		}
	})

	t.Run("missing kind is no-op", func(t *testing.T) {
		t.Parallel()

		dst := map[string]any{"kind": "jira"}
		cfg := ServiceConfig{extensions: map[string]any{
			"file": map[string]any{"path": "issues.json"},
		}}

		MergeAdapterExtensions(dst, cfg, "jira")

		if _, ok := dst["path"]; ok {
			t.Error("dst[\"path\"] present, want absent when kind has no extensions block")
		}
	})

	t.Run("nil extensions is no-op", func(t *testing.T) {
		t.Parallel()

		dst := map[string]any{"kind": "file"}
		cfg := ServiceConfig{}

		MergeAdapterExtensions(dst, cfg, "file")

		if len(dst) != 1 {
			t.Errorf("len(dst) = %d, want 1 (nil Extensions must be a no-op)", len(dst))
		}
	})

	t.Run("non-map extension value is no-op", func(t *testing.T) {
		t.Parallel()

		dst := map[string]any{"kind": "file"}
		cfg := ServiceConfig{extensions: map[string]any{
			"file": "not a map",
		}}

		MergeAdapterExtensions(dst, cfg, "file")

		if len(dst) != 1 {
			t.Errorf("len(dst) = %d, want 1 (non-map extension value must be a no-op)", len(dst))
		}
	})

	t.Run("adapter max_turns passthrough", func(t *testing.T) {
		t.Parallel()

		dst := map[string]any{"kind": "claude-code"}
		cfg := ServiceConfig{extensions: map[string]any{
			"claude-code": map[string]any{"max_turns": float64(50)},
		}}

		MergeAdapterExtensions(dst, cfg, "claude-code")

		got, ok := dst["max_turns"]
		if !ok {
			t.Fatal("dst[\"max_turns\"] not present after MergeAdapterExtensions")
		}
		if got != float64(50) {
			t.Errorf("dst[%q] = %v, want 50 (adapter value, not orchestrator value)", "max_turns", got)
		}
	})
}

func TestBuildWorkspaceConfig(t *testing.T) {
	t.Parallel()

	t.Run("no retention_days key defaults to 0", func(t *testing.T) {
		t.Parallel()

		cfg, err := buildWorkspaceConfig(map[string]any{}, map[string]bool{})
		if err != nil {
			t.Fatalf("buildWorkspaceConfig: unexpected error: %v", err)
		}
		if cfg.RetentionDays != 0 {
			t.Errorf("RetentionDays = %d, want 0", cfg.RetentionDays)
		}
	})

	tests := []struct {
		name      string
		retention int
		wantErr   bool
	}{
		{name: "negative rejected", retention: -1, wantErr: true},
		{name: "zero accepted (disables the bound)", retention: 0, wantErr: false},
		{name: "one rejected (below the floor)", retention: 1, wantErr: true},
		{name: "twenty-nine rejected (below the floor)", retention: 29, wantErr: true},
		{name: "thirty accepted (at the floor)", retention: 30, wantErr: false},
		{name: "three-sixty-five accepted", retention: 365, wantErr: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg, err := buildWorkspaceConfig(map[string]any{"retention_days": tt.retention}, map[string]bool{})

			if tt.wantErr {
				var ce *ConfigError
				if !errors.As(err, &ce) {
					t.Fatalf("buildWorkspaceConfig(retention_days=%d) error type = %T, want *ConfigError", tt.retention, err)
				}
				if ce.Field != "workspace.retention_days" {
					t.Errorf("ConfigError.Field = %q, want %q", ce.Field, "workspace.retention_days")
				}
				return
			}
			if err != nil {
				t.Fatalf("buildWorkspaceConfig(retention_days=%d) unexpected error: %v", tt.retention, err)
			}
			if cfg.RetentionDays != tt.retention {
				t.Errorf("RetentionDays = %d, want %d", cfg.RetentionDays, tt.retention)
			}
		})
	}
}

func TestExtensionSection(t *testing.T) {
	t.Parallel()

	server := map[string]any{"port": 8080}
	cfg := ServiceConfig{extensions: map[string]any{
		"server":  server,
		"logging": "not-a-section",
		"nothing": nil,
		"empty":   map[string]any{},
	}}

	tests := []struct {
		name    string
		section string
		wantNil bool
		wantLen int
	}{
		{name: "present section", section: "server", wantLen: 1},
		{name: "absent section", section: "worker", wantNil: true},
		{name: "section holding a non-object", section: "logging", wantNil: true},
		{name: "section holding nil", section: "nothing", wantNil: true},
		{name: "present but empty section", section: "empty"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := cfg.ExtensionSection(tt.section)
			if (got == nil) != tt.wantNil {
				t.Fatalf("ExtensionSection(%q) nil = %t, want %t", tt.section, got == nil, tt.wantNil)
			}
			if len(got) != tt.wantLen {
				t.Errorf("ExtensionSection(%q) len = %d, want %d", tt.section, len(got), tt.wantLen)
			}
		})
	}
}

// TestExtensionSectionCollapsesAbsentAndNonObject pins the equivalence
// every section-scoped caller depends on: a caller that reached for a
// section and got nil cannot tell an absent key from a key holding
// something that is not an object, and does not need to, because both
// mean the same thing to it. A caller whose behavior does differ
// between the two uses [ServiceConfig.ExtensionValue] instead.
func TestExtensionSectionCollapsesAbsentAndNonObject(t *testing.T) {
	t.Parallel()

	cfg := ServiceConfig{extensions: map[string]any{"worker": "not-a-section"}}

	absent := cfg.ExtensionSection("nothing-here")
	nonObject := cfg.ExtensionSection("worker")

	if absent != nil || nonObject != nil {
		t.Fatalf("ExtensionSection absent = %v and non-object = %v, want both nil", absent, nonObject)
	}
}

// TestExtensionSectionReturnsTheStoredMap pins the documented contract
// that the returned map is the stored one rather than a copy, which is
// why callers must treat it as read-only.
func TestExtensionSectionReturnsTheStoredMap(t *testing.T) {
	t.Parallel()

	cfg := ServiceConfig{extensions: map[string]any{"server": map[string]any{"port": 8080}}}

	cfg.ExtensionSection("server")["port"] = 9090

	if got := cfg.ExtensionSection("server")["port"]; got != 9090 {
		t.Errorf("port after mutating the returned map = %v, want 9090", got)
	}
}

func TestExtensionValue(t *testing.T) {
	t.Parallel()

	cfg := ServiceConfig{extensions: map[string]any{
		"token_rates": "not-a-map",
		"nothing":     nil,
	}}

	tests := []struct {
		name        string
		key         string
		wantPresent bool
		wantValue   any
	}{
		{name: "present non-object value", key: "token_rates", wantPresent: true, wantValue: "not-a-map"},
		{name: "present nil value", key: "nothing", wantPresent: true},
		{name: "absent key", key: "worker"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, present := cfg.ExtensionValue(tt.key)
			if present != tt.wantPresent {
				t.Fatalf("ExtensionValue(%q) present = %t, want %t", tt.key, present, tt.wantPresent)
			}
			if got != tt.wantValue {
				t.Errorf("ExtensionValue(%q) = %v, want %v", tt.key, got, tt.wantValue)
			}
		})
	}
}

func TestSetExtensionSection(t *testing.T) {
	t.Parallel()

	t.Run("allocates on a zero-value config", func(t *testing.T) {
		t.Parallel()

		var cfg ServiceConfig
		cfg.SetExtensionSection("worker", map[string]any{"ssh_hosts": []any{"host-a"}})

		if got := len(cfg.ExtensionSection("worker")); got != 1 {
			t.Errorf("worker section len = %d, want 1", got)
		}
	})

	t.Run("replaces an existing section", func(t *testing.T) {
		t.Parallel()

		cfg := ServiceConfig{extensions: map[string]any{"server": map[string]any{"port": 8080, "host": "127.0.0.1"}}}
		cfg.SetExtensionSection("server", map[string]any{"port": 9090})

		section := cfg.ExtensionSection("server")
		if got := section["port"]; got != 9090 {
			t.Errorf("port = %v, want 9090", got)
		}
		if _, ok := section["host"]; ok {
			t.Error("host survived the replacement, want the section replaced wholesale")
		}
	})
}

func randomConfigSecret(t *testing.T) string {
	t.Helper()
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	return "config-secret-" + hex.EncodeToString(buf)
}

func requireConfigMasked(t *testing.T, value string) {
	t.Helper()
	if got := redact.Mask(value); got == value {
		t.Errorf("redact.Mask(%q) = %q, want it masked", value, got)
	}
}

func requireConfigUnmasked(t *testing.T, value string) {
	t.Helper()
	if got := redact.Mask(value); got != value {
		t.Errorf("redact.Mask(%q) = %q, want it unchanged", value, got)
	}
}

func TestNewServiceConfig_RegistersTrackerAPIKeyFromFrontMatter(t *testing.T) {
	t.Parallel()

	value := randomConfigSecret(t)
	if _, err := NewServiceConfig(map[string]any{
		"tracker": map[string]any{"api_key": value},
	}); err != nil {
		t.Fatalf("NewServiceConfig() error = %v", err)
	}
	requireConfigMasked(t, value)
}

func TestNewServiceConfig_RegistersTrackerAPIKeyFromDollarVarReference(t *testing.T) {
	// Not parallel: mutates the process environment via t.Setenv.
	value := randomConfigSecret(t)
	t.Setenv("SORTIE_CONFIG_TEST_TRACKER_KEY", value)

	if _, err := NewServiceConfig(map[string]any{
		"tracker": map[string]any{"api_key": "$SORTIE_CONFIG_TEST_TRACKER_KEY"},
	}); err != nil {
		t.Fatalf("NewServiceConfig() error = %v", err)
	}
	requireConfigMasked(t, value)
}

func TestNewServiceConfig_RegistersTrackerAPIKeyFromEnvOverride(t *testing.T) {
	// Not parallel: mutates the process environment via t.Setenv.
	value := randomConfigSecret(t)
	t.Setenv("SORTIE_TRACKER_API_KEY", value)

	if _, err := NewServiceConfig(map[string]any{}); err != nil {
		t.Fatalf("NewServiceConfig() error = %v", err)
	}
	requireConfigMasked(t, value)
}

func TestNewServiceConfig_RegistersTrackerEndpointURLCredentials(t *testing.T) {
	t.Parallel()

	user := randomConfigSecret(t)
	pass := randomConfigSecret(t)
	if _, err := NewServiceConfig(map[string]any{
		"tracker": map[string]any{"endpoint": "https://" + user + ":" + pass + "@example.com"},
	}); err != nil {
		t.Fatalf("NewServiceConfig() error = %v", err)
	}
	requireConfigMasked(t, user+":"+pass)
}

func TestNewServiceConfig_RegistersReactionExtraLeafUnderAcceptedKey(t *testing.T) {
	t.Parallel()

	value := randomConfigSecret(t)
	if _, err := NewServiceConfig(map[string]any{
		"reactions": map[string]any{
			"ci": map[string]any{"extra_token": value},
		},
	}); err != nil {
		t.Fatalf("NewServiceConfig() error = %v", err)
	}
	requireConfigMasked(t, value)
}

func TestNewServiceConfig_RegistersExtensionSectionLeafUnderAcceptedKey(t *testing.T) {
	t.Parallel()

	value := randomConfigSecret(t)
	if _, err := NewServiceConfig(map[string]any{
		"codex": map[string]any{"env": map[string]any{"OPENAI_API_KEY": value}},
	}); err != nil {
		t.Fatalf("NewServiceConfig() error = %v", err)
	}
	requireConfigMasked(t, value)
}

func TestNewServiceConfig_ReactionExtraLeafUnderRejectedKeyStaysReadable(t *testing.T) {
	t.Parallel()

	value := randomConfigSecret(t)
	if _, err := NewServiceConfig(map[string]any{
		"reactions": map[string]any{
			"ci": map[string]any{"auth": map[string]any{"username": value}},
		},
	}); err != nil {
		t.Fatalf("NewServiceConfig() error = %v", err)
	}
	requireConfigUnmasked(t, value)
}

func TestNewServiceConfig_RegistersNotificationBackendConfigLeafUnderAcceptedKey(t *testing.T) {
	t.Parallel()

	value := randomConfigSecret(t)
	if _, err := NewServiceConfig(map[string]any{
		"notifications": []any{
			map[string]any{"kind": "webhook", "api_token": value},
		},
	}); err != nil {
		t.Fatalf("NewServiceConfig() error = %v", err)
	}
	requireConfigMasked(t, value)
}

func TestNewServiceConfig_RegistersNotificationBackendURLWhole(t *testing.T) {
	t.Parallel()

	user := randomConfigSecret(t)
	pass := randomConfigSecret(t)
	url := "https://" + user + ":" + pass + "@example.com/hook"
	if _, err := NewServiceConfig(map[string]any{
		"notifications": []any{
			map[string]any{"kind": "webhook", "webhook_url": url},
		},
	}); err != nil {
		t.Fatalf("NewServiceConfig() error = %v", err)
	}
	requireConfigMasked(t, url)
}

func TestParseAgentCommand(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		raw         any
		want        domain.AgentCommand
		wantField   string
		wantMessage string
	}{
		{name: "absent", raw: nil},
		{name: "empty string", raw: ""},
		{name: "string form", raw: "agent --fast", want: domain.AgentCommand{Line: "agent --fast"}},
		{name: "list form", raw: []any{"agent", "--fast"}, want: domain.AgentCommand{Argv: []string{"agent", "--fast"}}},
		{
			name: "elements kept exactly as written",
			raw:  []any{"/opt/dir with space/agent", "a b", "$HOME", "it's"},
			want: domain.AgentCommand{Argv: []string{"/opt/dir with space/agent", "a b", "$HOME", "it's"}},
		},
		{name: "whitespace-only later element", raw: []any{"agent", "  "}, want: domain.AgentCommand{Argv: []string{"agent", "  "}}},
		{name: "boolean", raw: true, wantField: "agent.command", wantMessage: "expected string or list, got boolean"},
		{name: "integer", raw: 7, wantField: "agent.command", wantMessage: "expected string or list, got integer"},
		{name: "mapping", raw: map[string]any{"a": "b"}, wantField: "agent.command", wantMessage: "expected string or list, got mapping"},
		{name: "empty list", raw: []any{}, wantField: "agent.command", wantMessage: "must not be an empty list"},
		{name: "non-string element", raw: []any{"agent", 7}, wantField: "agent.command[1]", wantMessage: "expected string, got integer"},
		{name: "null element", raw: []any{"agent", nil}, wantField: "agent.command[1]", wantMessage: "expected string, got null"},
		{name: "empty element", raw: []any{"agent", ""}, wantField: "agent.command[1]", wantMessage: "must not be empty"},
		{name: "empty element zero", raw: []any{"", "x"}, wantField: "agent.command[0]", wantMessage: "must not be empty"},
		{name: "whitespace-only element zero", raw: []any{" \t", "x"}, wantField: "agent.command[0]", wantMessage: "must not be empty"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := parseAgentCommand(tt.raw)

			if tt.wantField != "" {
				requireConversionError(t, err, tt.wantField, tt.wantMessage)
				return
			}
			if err != nil {
				t.Fatalf("parseAgentCommand(%v) error = %v", tt.raw, err)
			}
			if !commandsEqual(got, tt.want) {
				t.Errorf("parseAgentCommand(%v) = %+v, want %+v", tt.raw, got, tt.want)
			}
		})
	}
}

func TestNewServiceConfig_AgentCommandForms(t *testing.T) {
	t.Parallel()

	t.Run("list loads with no string form", func(t *testing.T) {
		t.Parallel()

		cfg, err := NewServiceConfig(map[string]any{"agent": map[string]any{"command": []any{"agent dir/agent", "a b"}}})
		if err != nil {
			t.Fatalf("NewServiceConfig() error = %v", err)
		}

		if cfg.Agent.Command != "" {
			t.Errorf("Agent.Command = %q, want empty for the list form", cfg.Agent.Command)
		}
		if want := []string{"agent dir/agent", "a b"}; !slices.Equal(cfg.Agent.CommandArgv, want) {
			t.Errorf("Agent.CommandArgv = %q, want %q", cfg.Agent.CommandArgv, want)
		}
	})

	t.Run("string loads with no list form", func(t *testing.T) {
		t.Parallel()

		cfg, err := NewServiceConfig(map[string]any{"agent": map[string]any{"command": "agent --fast"}})
		if err != nil {
			t.Fatalf("NewServiceConfig() error = %v", err)
		}

		if cfg.Agent.Command != "agent --fast" || cfg.Agent.CommandArgv != nil {
			t.Errorf("Agent.Command, Agent.CommandArgv = %q, %q, want the string form only", cfg.Agent.Command, cfg.Agent.CommandArgv)
		}
	})

	t.Run("malformed list fails the load", func(t *testing.T) {
		t.Parallel()

		_, err := NewServiceConfig(map[string]any{"agent": map[string]any{"command": []any{"agent", ""}}})

		assertConfigErrorField(t, err, "agent.command[1]")
	})

	t.Run("wrong type fails the load", func(t *testing.T) {
		t.Parallel()

		_, err := NewServiceConfig(map[string]any{"agent": map[string]any{"command": 5}})

		assertConfigErrorField(t, err, "agent.command")
	})
}

func TestAgentAdapterConfig_SeedsTheLocalCommandForm(t *testing.T) {
	t.Parallel()

	t.Run("string", func(t *testing.T) {
		t.Parallel()

		cfg, err := NewServiceConfig(map[string]any{"agent": map[string]any{"command": "agent --fast"}})
		if err != nil {
			t.Fatalf("NewServiceConfig() error = %v", err)
		}

		if got := agentAdapterMap(cfg, cfg.Agent.Kind)["command"]; got != "agent --fast" {
			t.Errorf(`AgentAdapterConfig()["command"] = %#v, want %q`, got, "agent --fast")
		}
	})

	t.Run("list is a copy", func(t *testing.T) {
		t.Parallel()

		cfg, err := NewServiceConfig(map[string]any{"agent": map[string]any{"command": []any{"agent", "a b"}}})
		if err != nil {
			t.Fatalf("NewServiceConfig() error = %v", err)
		}

		first, _ := agentAdapterMap(cfg, cfg.Agent.Kind)["command"].([]string)
		if !slices.Equal(first, []string{"agent", "a b"}) {
			t.Fatalf(`AgentAdapterConfig()["command"] = %#v, want the list []string{"agent", "a b"}`, first)
		}
		first[0] = "mutated"

		if cfg.Agent.CommandArgv[0] != "agent" {
			t.Errorf("Agent.CommandArgv[0] = %q after mutating the adapter map's list, want %q", cfg.Agent.CommandArgv[0], "agent")
		}
	})
}

func TestNewServiceConfigEnvOverrides_AgentCommandReplacesAList(t *testing.T) {
	setDotEnvPathForTest(t, "")
	t.Setenv("SORTIE_AGENT_COMMAND", "env-agent --flag")

	cfg, err := NewServiceConfig(map[string]any{"agent": map[string]any{"command": []any{"file-agent", "a b"}}})
	if err != nil {
		t.Fatalf("NewServiceConfig() error = %v", err)
	}

	if cfg.Agent.Command != "env-agent --flag" {
		t.Errorf("Agent.Command = %q, want %q", cfg.Agent.Command, "env-agent --flag")
	}
	if cfg.Agent.CommandArgv != nil {
		t.Errorf("Agent.CommandArgv = %q, want nil once SORTIE_AGENT_COMMAND replaced the list", cfg.Agent.CommandArgv)
	}
}

func TestAgentCommand(t *testing.T) {
	t.Parallel()

	for _, row := range governanceRows {
		for _, hosts := range []bool{false, true} {
			for _, remote := range []bool{false, true} {
				name := fmt.Sprintf("%s, ssh_hosts set %v, remote %v", row.name, hosts, remote)
				t.Run(name, func(t *testing.T) {
					t.Parallel()

					raw := row.raw()
					if hosts {
						withSSHHosts(raw)
					}
					cfg := loadConvertedWithDispatch(t, raw)
					want := row.wantLocal
					if remote {
						want = row.wantRemote
					}

					got := cfg.AgentCommand(replacementKind, remote)

					if !commandsEqual(got, want) {
						t.Errorf("AgentCommand(%q, %v) = %+v, want %+v", replacementKind, remote, got, want)
					}
				})
			}
		}
	}
}

func TestAgentCommand_OwnedByTheDefaultKind(t *testing.T) {
	t.Parallel()

	cfg, err := NewServiceConfig(map[string]any{
		"agent":    map[string]any{"kind": "kind-a", "command": []any{"cmd a", "--x"}},
		"dispatch": map[string]any{"default": map[string]any{"agent": "kind-b"}},
	})
	if err != nil {
		t.Fatalf("NewServiceConfig() error = %v", err)
	}
	dispatch, err := BuildDispatchConfig(map[string]any{"dispatch": map[string]any{"default": map[string]any{"agent": "kind-b"}}}, mkDispatchDir(t), alwaysRegistered, "")
	if err != nil {
		t.Fatalf("BuildDispatchConfig() error = %v", err)
	}
	cfg.SetDispatch(dispatch)

	for _, remote := range []bool{false, true} {
		got := cfg.AgentCommand("kind-b", remote)
		if want := (domain.AgentCommand{Argv: []string{"cmd a", "--x"}}); !commandsEqual(got, want) {
			t.Errorf("AgentCommand(%q, %v) = %+v, want agent.command %+v", "kind-b", remote, got, want)
		}
		if got := cfg.AgentCommand("kind-a", remote); !got.IsZero() {
			t.Errorf("AgentCommand(%q, %v) = %+v, want zero for a kind that is not the default kind", "kind-a", remote, got)
		}
	}

	first := cfg.AgentCommand("kind-b", false)
	first.Argv[0] = "mutated"
	if second := cfg.AgentCommand("kind-b", false); second.Argv[0] != "cmd a" {
		t.Errorf("AgentCommand(%q, false).Argv[0] = %q after mutating an earlier result, want %q", "kind-b", second.Argv[0], "cmd a")
	}
}

func overlayConfig(topLevel map[string]any, rules ...DispatchRule) ServiceConfig {
	cfg := ServiceConfig{
		Agent:    AgentConfig{Kind: "opencode", Command: "oc", TurnTimeoutMS: 3600000, ReadTimeoutMS: 5000, StallTimeoutMS: 300000, StopGraceMS: 5000},
		Dispatch: DispatchConfig{Rules: rules},
	}
	if topLevel != nil {
		cfg.extensions = map[string]any{"opencode": topLevel}
	}
	return cfg
}

func withDerivedKeys(extra map[string]any) map[string]any {
	want := map[string]any{
		"kind": "opencode", "command": "oc", "turn_timeout_ms": 3600000,
		"read_timeout_ms": 5000, "stall_timeout_ms": 300000, "stop_grace_ms": 5000,
	}
	maps.Copy(want, extra)
	return want
}

func lowCostRule(kind string, block map[string]any) DispatchRule {
	return DispatchRule{Name: "low-cost", SettingsKind: kind, Settings: block}
}

func TestResolveAgentSettings_RuleBlockOverlay(t *testing.T) {
	t.Parallel()

	topModel := map[string]any{"model": "a"}
	tests := []struct {
		name     string
		cfg      ServiceConfig
		ruleName string
		wantPass map[string]any
		applied  bool
	}{
		{
			name:     "value replaces, null removes, the rest is inherited",
			cfg:      overlayConfig(map[string]any{"model": "a", "effort": "h", "x": 1}, lowCostRule("opencode", map[string]any{"model": "b", "effort": nil, "y": map[string]any{"k": "v"}})),
			ruleName: "low-cost",
			wantPass: withDerivedKeys(map[string]any{"model": "b", "x": 1, "y": map[string]any{"k": "v"}}),
			applied:  true,
		},
		{
			name:     "a kind with no top-level block takes the rule block whole",
			cfg:      overlayConfig(nil, lowCostRule("opencode", map[string]any{"model": "b", "effort": nil})),
			ruleName: "low-cost",
			wantPass: withDerivedKeys(map[string]any{"model": "b"}),
			applied:  true,
		},
		{
			name:     "maps, lists and strings replace the inherited value whole",
			cfg:      overlayConfig(map[string]any{"policy": map[string]any{"a": 1, "b": 2}, "tools": []any{"read", "edit"}, "effort": "h"}, lowCostRule("opencode", map[string]any{"policy": map[string]any{"c": 3}, "tools": []any{"glob"}, "effort": "low"})),
			ruleName: "low-cost",
			wantPass: withDerivedKeys(map[string]any{"policy": map[string]any{"c": 3}, "tools": []any{"glob"}, "effort": "low"}),
			applied:  true,
		},
		{name: "a rule block for another kind is ignored", cfg: overlayConfig(topModel, lowCostRule("codex", map[string]any{"model": "b"})), ruleName: "low-cost", wantPass: withDerivedKeys(topModel)},
		{name: "a rule name no rule carries leaves the top-level block", cfg: overlayConfig(topModel, lowCostRule("opencode", map[string]any{"model": "b"})), ruleName: "gone", wantPass: withDerivedKeys(topModel)},
		{name: "a rule without a block leaves the top-level block", cfg: overlayConfig(topModel, DispatchRule{Name: "low-cost"}), ruleName: "low-cost", wantPass: withDerivedKeys(topModel)},
		{name: "no rule selected leaves the top-level block", cfg: overlayConfig(topModel, lowCostRule("opencode", map[string]any{"model": "b"})), wantPass: withDerivedKeys(topModel)},
		{name: "null model and effort resolve to the empty string", cfg: overlayConfig(map[string]any{"model": nil, "effort": nil}), wantPass: withDerivedKeys(map[string]any{"model": nil, "effort": nil})},
		{name: "wrong-typed model resolves to the empty string", cfg: overlayConfig(map[string]any{"model": 7, "effort": "high"}), wantPass: withDerivedKeys(map[string]any{"model": 7, "effort": "high"})},
		{name: "wrong-typed effort resolves to the empty string", cfg: overlayConfig(map[string]any{"model": "m", "effort": []any{"high"}}), wantPass: withDerivedKeys(map[string]any{"model": "m", "effort": []any{"high"}})},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := ResolveAgentSettings(tt.cfg, SettingsSelection{Kind: "opencode", RuleName: tt.ruleName}, "")

			wantModel, _ := tt.wantPass["model"].(string)
			wantEffort, _ := tt.wantPass["effort"].(string)
			if !reflect.DeepEqual(got.Passthrough, tt.wantPass) || got.Model != wantModel || got.Effort != wantEffort {
				t.Errorf("ResolveAgentSettings(rule %q) Passthrough, Model, Effort = %v, %q, %q, want %v, %q, %q",
					tt.ruleName, got.Passthrough, got.Model, got.Effort, tt.wantPass, wantModel, wantEffort)
			}
			if wantRule := map[bool]string{true: tt.ruleName}[tt.applied]; got.RuleName != wantRule {
				t.Errorf("ResolveAgentSettings(rule %q).RuleName = %q, want %q", tt.ruleName, got.RuleName, wantRule)
			}
		})
	}
}

func TestResolveAgentSettings_RuleBlockNeverMutatesTheConfiguration(t *testing.T) {
	t.Parallel()

	topLevel := map[string]any{"model": "a", "y": map[string]any{"k": "old"}}
	block := map[string]any{"model": "b", "effort": nil, "y": map[string]any{"k": "v"}}
	cfg := overlayConfig(topLevel, lowCostRule("opencode", block))

	_ = ResolveAgentSettings(cfg, SettingsSelection{Kind: "opencode", RuleName: "low-cost"}, "")

	if want := map[string]any{"model": "a", "y": map[string]any{"k": "old"}}; !reflect.DeepEqual(topLevel, want) {
		t.Errorf("top-level block after resolve = %v, want %v", topLevel, want)
	}
	if want := map[string]any{"model": "b", "effort": nil, "y": map[string]any{"k": "v"}}; !reflect.DeepEqual(block, want) {
		t.Errorf("rule block after resolve = %v, want %v", block, want)
	}
}

func TestResolveAgentSettings_RuleBlockRecomputesMCPConfigPath(t *testing.T) {
	t.Parallel()

	cfg := overlayConfig(map[string]any{"mcp_config": "top.json"}, lowCostRule("opencode", map[string]any{"mcp_config": "rule.json"}))

	got := ResolveAgentSettings(cfg, SettingsSelection{Kind: "opencode", RuleName: "low-cost"}, "/wf")

	if want := filepath.Join("/wf", "rule.json"); got.MCPConfigPath != want {
		t.Errorf("MCPConfigPath = %q, want %q", got.MCPConfigPath, want)
	}
}

func ruleBlockRaw(t *testing.T, doc string) map[string]any {
	t.Helper()
	var raw map[string]any
	if err := yaml.Unmarshal([]byte(doc), &raw); err != nil {
		t.Fatalf("yaml.Unmarshal: %v", err)
	}
	return raw
}

func TestNewServiceConfig_ResolvesDollarVarInRuleBlockOncePerAlias(t *testing.T) {
	secret := randomConfigSecret(t)
	t.Setenv("SORTIE_TEST_1191_MODEL", "x$SORTIE_TEST_1191_NESTED")
	t.Setenv("SORTIE_TEST_1191_NESTED", "expanded-twice")
	t.Setenv("SORTIE_TEST_1191_SECRET", secret)
	raw := ruleBlockRaw(t, `
agent: {kind: opencode}
opencode: &oc {model: "$SORTIE_TEST_1191_MODEL", env: {OPENAI_API_KEY: "$SORTIE_TEST_1191_SECRET"}}
dispatch:
  rules:
    - {name: r, match: {labels: [x]}, opencode: *oc}
`)

	cfg, err := NewServiceConfig(raw)
	if err != nil {
		t.Fatalf("NewServiceConfig() error = %v", err)
	}
	dispatch, err := BuildDispatchConfig(raw, mkDispatchDir(t), kindsRegistered("opencode"), "opencode")
	if err != nil {
		t.Fatalf("BuildDispatchConfig() error = %v", err)
	}

	const want = "x$SORTIE_TEST_1191_NESTED"
	if top, rule := cfg.ExtensionSection("opencode")["model"], dispatch.Rules[0].Settings["model"]; top != want || rule != want {
		t.Errorf("model in the top-level block, rule block = %v, %v, want %q in both (one resolution per alias)", top, rule, want)
	}
	if got := cfg.extensionsPreResolution["dispatch.rules[0].opencode.model"]; got != "$SORTIE_TEST_1191_MODEL" {
		t.Errorf("pre-resolution literal at dispatch.rules[0].opencode.model = %q, want %q", got, "$SORTIE_TEST_1191_MODEL")
	}
	requireConfigMasked(t, secret)
}

func TestNewServiceConfig_ReactionEscalationNone(t *testing.T) {
	t.Parallel()

	for _, key := range []string{"ci_failure", "review_comments", "bot_review", "merge_conflicts", "auto_merge", "merge_completion"} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()

			cfg, err := NewServiceConfig(map[string]any{
				"reactions": map[string]any{key: map[string]any{"provider": "github", "escalation": "none", "target_state": "Done"}},
			})
			if err != nil {
				t.Fatalf("NewServiceConfig(%s escalation none): %v", key, err)
			}

			got := cfg.Reactions[key].Escalation
			if key == "ci_failure" {
				got = cfg.CIFeedback.Escalation
			}
			assertStringEqual(t, key+" escalation", "none", got)
		})
	}
}

func TestNewServiceConfig_ReactionEscalationRejected(t *testing.T) {
	t.Parallel()

	_, err := NewServiceConfig(map[string]any{
		"reactions": map[string]any{"auto_merge": map[string]any{"provider": "github", "escalation": "email"}},
	})

	var ce *ConfigError
	if !errors.As(err, &ce) {
		t.Fatalf("NewServiceConfig(escalation email) error = %v, want *ConfigError", err)
	}
	assertStringEqual(t, "ConfigError.Field", "reactions.auto_merge.escalation", ce.Field)
	assertStringEqual(t, "ConfigError.Message", `must be "label", "comment", or "none", got "email"`, ce.Message)
}
