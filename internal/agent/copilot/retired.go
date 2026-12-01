package copilot

import (
	"github.com/sortie-ai/sortie/internal/agent/agentcore"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/registry"
	"github.com/sortie-ai/sortie/internal/typeutil"
)

const defaultCommand = "copilot"

var credentialEnv = registry.DeclareCredentialEnv("COPILOT_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN")

func init() {
	registry.RetiredAgents.Register("copilot-cli", registry.RetiredAgent{
		Replacement:   "agent-client-protocol",
		CredentialEnv: credentialEnv,
		Convert:       convertRetired,
	})
}

// convertRetired maps the copilot-cli command and settings onto the
// protocol entry point of the same executable. It keeps the blanket tool
// approval the kind gave by default, withholds it exactly where the kind
// did, and refuses a setting whose type the kind refused.
func convertRetired(in registry.AgentConversionInput) (registry.AgentConversion, *registry.AgentConversionFault) {
	settings := in.Settings
	if settings == nil {
		settings = map[string]any{}
	}

	pt, typeFault := parsePassthroughConfig(settings)
	if typeFault != nil {
		return registry.AgentConversion{}, &registry.AgentConversionFault{Key: typeFault.Key, Message: typeFault.Error()}
	}

	args := []string{"--acp"}
	if pt.Model != "" {
		args = append(args, "--model", pt.Model)
	}
	if pt.Effort != "" {
		args = append(args, "--reasoning-effort", pt.Effort)
	}
	if blanketGrantApplies(pt.AllowedTools) {
		args = append(args, "--allow-all")
	}
	for _, switchValue := range []struct{ name, value string }{
		{"--allow-tool", pt.AllowedTools},
		{"--deny-tool", pt.DeniedTools},
		{"--available-tools", pt.AvailableTools},
		{"--excluded-tools", pt.ExcludedTools},
	} {
		if switchValue.value != "" {
			args = append(args, switchValue.name, switchValue.value)
		}
	}
	if pt.DisableBuiltinMCPs {
		args = append(args, "--disable-builtin-mcps")
	}
	if pt.Experimental {
		args = append(args, "--experimental")
	}

	block := map[string]any{}
	if pt.Model != "" {
		block["model"] = pt.Model
	}
	if pt.Effort != "" {
		block["effort"] = pt.Effort
	}
	if pt.Agent != "" {
		block["config_options"] = map[string]any{"agent": pt.Agent}
	}

	base := in.Command
	conversion := registry.AgentConversion{Args: args, Carried: carriedKeys(settings)}
	if len(block) > 0 {
		conversion.Settings = block
	}
	if !base.NamesExecutable() {
		base = domain.AgentCommand{Line: defaultCommand}
		conversion.DefaultCommand = defaultCommand
	}
	conversion.Command = agentcore.AppendCommandArgs(base, in.Remote, args...)
	return conversion, nil
}

// carriedKeys lists the settings keys the conversion consumed, which
// includes a key whose value asks for nothing. no_custom_instructions and
// mcp_config count as consumed only when they ask for nothing, so a value
// that would change the run is reported as not carried. A key outside the
// list, max_autopilot_continues among them, is never consumed.
func carriedKeys(settings map[string]any) []string {
	var carried []string
	for _, key := range []string{"model", "effort", "agent", "allowed_tools", "denied_tools", "available_tools", "excluded_tools", "disable_builtin_mcps", "experimental"} {
		if _, present := settings[key]; present {
			carried = append(carried, key)
		}
	}
	if _, present := settings["no_custom_instructions"]; present && !typeutil.BoolFrom(settings, "no_custom_instructions", false) {
		carried = append(carried, "no_custom_instructions")
	}
	if value, present := settings["mcp_config"]; present {
		if path, isString := value.(string); !isString || path == "" {
			carried = append(carried, "mcp_config")
		}
	}
	return carried
}
