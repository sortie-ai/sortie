package copilot

import (
	"strings"

	"github.com/sortie-ai/sortie/internal/registry"
	"github.com/sortie-ai/sortie/internal/typeutil"
)

// passthroughConfig holds the settings of the retired copilot-cli kind's
// block that the conversion reads. A zero field means not configured.
type passthroughConfig struct {
	Model                 string
	Effort                string
	MaxAutopilotContinues int
	Agent                 string
	AllowedTools          string
	DeniedTools           string
	AvailableTools        string
	ExcludedTools         string
	MCPConfig             string
	DisableBuiltinMCPs    bool
	NoCustomInstructions  bool
	Experimental          bool
}

// parsePassthroughConfig extracts the settings of the retired copilot-cli
// kind's block from config. A missing key uses its zero-value default. A
// key present with a non-string value for a string field reports a fault
// rather than defaulting.
func parsePassthroughConfig(config map[string]any) (passthroughConfig, *typeutil.TypeFault) {
	model, fault := registry.ModelSetting(config)
	if fault != nil {
		return passthroughConfig{}, fault
	}
	effort, fault := registry.EffortSetting(config)
	if fault != nil {
		return passthroughConfig{}, fault
	}
	agent, fault := typeutil.StringField(config, "agent")
	if fault != nil {
		return passthroughConfig{}, fault
	}
	allowedTools, fault := typeutil.StringField(config, "allowed_tools")
	if fault != nil {
		return passthroughConfig{}, fault
	}
	deniedTools, fault := typeutil.StringField(config, "denied_tools")
	if fault != nil {
		return passthroughConfig{}, fault
	}
	availableTools, fault := typeutil.StringField(config, "available_tools")
	if fault != nil {
		return passthroughConfig{}, fault
	}
	excludedTools, fault := typeutil.StringField(config, "excluded_tools")
	if fault != nil {
		return passthroughConfig{}, fault
	}
	mcpConfig, fault := typeutil.StringField(config, "mcp_config")
	if fault != nil {
		return passthroughConfig{}, fault
	}

	return passthroughConfig{
		Model:                 model,
		Effort:                effort,
		MaxAutopilotContinues: typeutil.IntFrom(config, "max_autopilot_continues", 0),
		Agent:                 agent,
		AllowedTools:          allowedTools,
		DeniedTools:           deniedTools,
		AvailableTools:        availableTools,
		ExcludedTools:         excludedTools,
		MCPConfig:             mcpConfig,
		DisableBuiltinMCPs:    typeutil.BoolFrom(config, "disable_builtin_mcps", false),
		NoCustomInstructions:  typeutil.BoolFrom(config, "no_custom_instructions", false),
		Experimental:          typeutil.BoolFrom(config, "experimental", false),
	}, nil
}

// blanketGrantApplies reports whether the converted switches include --allow-all.
// The grant is a superset of an approval allow-list, so it is withheld
// when allowedTools holds a non-whitespace value; a deny rule and the two
// visibility filters are different mechanisms and never withhold it.
func blanketGrantApplies(allowedTools string) bool {
	return strings.TrimSpace(allowedTools) == ""
}
