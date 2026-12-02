package opencode

import (
	"fmt"
	"slices"

	"github.com/sortie-ai/sortie/internal/registry"
	"github.com/sortie-ai/sortie/internal/typeutil"
)

type passthroughConfig struct {
	Model                    string
	Agent                    string
	Effort                   string
	Variant                  string
	Thinking                 bool
	Pure                     bool
	DangerousSkipPermissions bool
	DisableAutocompact       bool
	AllowedTools             []string
	DeniedTools              []string
}

type permissionAction string

const (
	permissionAllow permissionAction = "allow"
	permissionDeny  permissionAction = "deny"
)

type permissionPolicy map[string]permissionAction

var knownPermissionKeys = map[string]struct{}{
	"bash":               {},
	"codesearch":         {},
	"doom_loop":          {},
	"edit":               {},
	"external_directory": {},
	"glob":               {},
	"grep":               {},
	"list":               {},
	"lsp":                {},
	"question":           {},
	"read":               {},
	"skill":              {},
	"task":               {},
	"todowrite":          {},
	"webfetch":           {},
	"websearch":          {},

	"opencode_list_mcp_resources": {},
	"opencode_models":             {},
	"opencode_read_mcp_resource":  {},
	"opencode_session_move":       {},
	"opencode_session_rename":     {},
}

// parsePassthroughConfig extracts OpenCode-specific settings from the
// raw config map. A missing key uses its zero-value default. A key
// present with a non-string value for a string field reports a fault
// rather than defaulting. The allowed_tools and denied_tools overlap is
// left to [overlapMessage].
func parsePassthroughConfig(config map[string]any) (passthroughConfig, *typeutil.TypeFault) {
	model, fault := registry.ModelSetting(config)
	if fault != nil {
		return passthroughConfig{}, fault
	}
	agent, fault := typeutil.StringField(config, "agent")
	if fault != nil {
		return passthroughConfig{}, fault
	}
	effort, fault := registry.EffortSetting(config)
	if fault != nil {
		return passthroughConfig{}, fault
	}
	variant, fault := typeutil.StringField(config, "variant")
	if fault != nil {
		return passthroughConfig{}, fault
	}

	return passthroughConfig{
		Model:                    model,
		Agent:                    agent,
		Effort:                   effort,
		Variant:                  variant,
		Thinking:                 typeutil.BoolFrom(config, "thinking", false),
		Pure:                     typeutil.BoolFrom(config, "pure", false),
		DangerousSkipPermissions: typeutil.BoolFrom(config, "dangerously_skip_permissions", true),
		DisableAutocompact:       typeutil.BoolFrom(config, "disable_autocompact", true),
		AllowedTools:             slices.Clone(typeutil.ExtractStringSlice(config["allowed_tools"])),
		DeniedTools:              slices.Clone(typeutil.ExtractStringSlice(config["denied_tools"])),
	}, nil
}

// variantSlot returns the value that fills the runtime's one model-variant
// slot and the settings key it was written under. effort takes the slot
// when set; a passthrough setting both is refused by
// [variantConflictMessage].
func (pt passthroughConfig) variantSlot() (value, key string) {
	if pt.Effort != "" {
		return pt.Effort, registry.EffortKey
	}
	return pt.Variant, "variant"
}

// variantConflictMessage returns the message reported when effort and
// variant are both set, or "" otherwise.
func variantConflictMessage(pt passthroughConfig) string {
	if pt.Effort == "" || pt.Variant == "" {
		return ""
	}
	return fmt.Sprintf("opencode.%s and opencode.variant both set the model variant; set one of them", registry.EffortKey)
}

// buildManagedEnv returns the environment variables a converted
// configuration sets beside its configuration document. Tool policy,
// sharing, and compaction ride in that document, so the only managed
// variable is the update check.
func buildManagedEnv() map[string]string {
	return map[string]string{"OPENCODE_DISABLE_AUTOUPDATE": "true"}
}

func buildPermissionPolicy(pt passthroughConfig) (permissionPolicy, bool) {
	if len(pt.AllowedTools) == 0 && len(pt.DeniedTools) == 0 {
		return nil, false
	}

	policy := make(permissionPolicy, len(pt.AllowedTools)+len(pt.DeniedTools)+len(knownPermissionKeys))
	allowed := make(map[string]struct{}, len(pt.AllowedTools))
	for _, key := range pt.AllowedTools {
		allowed[key] = struct{}{}
		policy[key] = permissionAllow
	}

	if len(pt.AllowedTools) > 0 {
		for key := range knownPermissionKeys {
			if _, ok := allowed[key]; ok {
				continue
			}
			policy[key] = permissionDeny
		}
	}

	for _, key := range pt.DeniedTools {
		policy[key] = permissionDeny
	}

	return policy, true
}

// agentConfigDocument is the per-agent member of the converted
// configuration document.
type agentConfigDocument struct {
	Title agentSwitch `json:"title"`
}

// agentSwitch is one agent's enablement setting.
type agentSwitch struct {
	Disable bool `json:"disable"`
}

// titleAgentDisabled returns the agent member that turns off the
// runtime's title agent. The title request it would make is billed but
// recorded in no message the per-message usage sum reads.
func titleAgentDisabled() *agentConfigDocument {
	return &agentConfigDocument{Title: agentSwitch{Disable: true}}
}

// inlineCompaction is the compaction member of the converted
// configuration document.
type inlineCompaction struct {
	Auto bool `json:"auto"`
}

// workingPermissionPolicy returns the policy the converted document
// carries, and nil when neither the tool lists nor a false
// dangerously_skip_permissions call for one. Unless pt skips permissions,
// the policy sets the "*" key to deny when the tool lists leave it
// undecided, because OpenCode's own default allows every tool, and a
// project's saved approvals override any configured rule except a deny.
// The runtime applies the last matching rule and the JSON encoder orders
// map keys bytewise, which puts "*" ahead of every tool name, so each rule
// the lists produce still decides its own key.
func workingPermissionPolicy(pt passthroughConfig) permissionPolicy {
	policy, _ := buildPermissionPolicy(pt)
	if pt.DangerousSkipPermissions {
		return policy
	}
	if policy == nil {
		policy = permissionPolicy{}
	}
	if _, decided := policy["*"]; !decided {
		policy["*"] = permissionDeny
	}
	return policy
}
