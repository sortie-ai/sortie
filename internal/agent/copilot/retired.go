// Package copilot declares the retirement of agent kind copilot-cli, whose
// configuration converts at load onto agent-client-protocol launching the
// same executable's --acp entry point. It registers no adapter.
package copilot

import (
	"github.com/sortie-ai/sortie/internal/agent/agentcore"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/registry"
)

const (
	defaultCommand = "copilot"
	acpSwitch      = "--acp"
)

// copilotInstructionPaths lists the repository paths Copilot CLI reads
// instruction files from, in the order the runtime documents them.
var copilotInstructionPaths = []string{
	"AGENTS.md",
	"CLAUDE.md",
	".claude/CLAUDE.md",
	"GEMINI.md",
	".claude/rules/",
	".github/instructions/",
	".github/copilot-instructions.md",
}

var credentialEnv = registry.DeclareCredentialEnv("COPILOT_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN")

func init() {
	registry.RetiredAgents.Register("copilot-cli", registry.RetiredAgent{
		Replacement:   "agent-client-protocol",
		CredentialEnv: credentialEnv,
		Convert:       convertRetired,
		ReplacedBy:    map[string]string{"max_autopilot_continues": "agent.max_turns"},
	})
}

// convertRetired maps the copilot-cli command and settings onto the
// protocol entry point of the same executable. The command is that entry
// point alone, because a dispatch rule holds no command; every switch the
// settings convert into rides in the args setting. It grants every tool
// unless allowed_tools restricts them, turns no_custom_instructions into
// the switch plus a hidden_paths list that removes Copilot's instruction
// files from the working tree, and faults on a setting of the wrong type.
func convertRetired(in registry.AgentConversionInput) (registry.AgentConversion, *registry.AgentConversionFault) {
	settings := in.Settings
	if settings == nil {
		settings = map[string]any{}
	}

	pt, typeFault := parsePassthroughConfig(settings)
	if typeFault != nil {
		return registry.AgentConversion{}, &registry.AgentConversionFault{Key: typeFault.Key, Message: typeFault.Error()}
	}

	var switches []string
	if pt.Model != "" {
		switches = append(switches, "--model", pt.Model)
	}
	if pt.Effort != "" {
		switches = append(switches, "--reasoning-effort", pt.Effort)
	}
	if blanketGrantApplies(pt.AllowedTools) {
		switches = append(switches, "--allow-all")
	}
	for _, switchValue := range []struct{ name, value string }{
		{"--allow-tool", pt.AllowedTools},
		{"--deny-tool", pt.DeniedTools},
		{"--available-tools", pt.AvailableTools},
		{"--excluded-tools", pt.ExcludedTools},
	} {
		if switchValue.value != "" {
			switches = append(switches, switchValue.name, switchValue.value)
		}
	}
	if pt.DisableBuiltinMCPs {
		switches = append(switches, "--disable-builtin-mcps")
	}
	if pt.NoCustomInstructions {
		switches = append(switches, "--no-custom-instructions")
	}
	if pt.Experimental {
		switches = append(switches, "--experimental")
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
	if pt.NoCustomInstructions {
		hidden := make([]any, len(copilotInstructionPaths))
		for i, path := range copilotInstructionPaths {
			hidden[i] = path
		}
		block[registry.HiddenPathsKey] = hidden
	}
	if len(switches) > 0 {
		elements := make([]any, len(switches))
		for i, word := range switches {
			elements[i] = word
		}
		block["args"] = elements
	}

	base := in.Command
	conversion := registry.AgentConversion{Args: []string{acpSwitch}, Carried: carriedKeys(settings)}
	if len(block) > 0 {
		conversion.Settings = block
	}
	if !base.NamesExecutable() {
		base = domain.AgentCommand{Line: defaultCommand}
		conversion.DefaultCommand = defaultCommand
	}
	conversion.Command = agentcore.AppendCommandArgs(base, in.Remote, acpSwitch)
	return conversion, nil
}

// carriedKeys lists the settings keys the conversion consumed, which
// includes a key whose value asks for nothing. no_custom_instructions
// counts whenever it is present, because true converts into a switch and
// hidden paths and false asks for nothing. mcp_config counts as consumed
// only when it asks for nothing, so a value that would change the run is
// reported as not carried. A key outside the list, max_autopilot_continues
// among them, is never consumed.
func carriedKeys(settings map[string]any) []string {
	var carried []string
	for _, key := range []string{"model", "effort", "agent", "allowed_tools", "denied_tools", "available_tools", "excluded_tools", "disable_builtin_mcps", "experimental", "no_custom_instructions"} {
		if _, present := settings[key]; present {
			carried = append(carried, key)
		}
	}
	if value, present := settings["mcp_config"]; present {
		if path, isString := value.(string); !isString || path == "" {
			carried = append(carried, "mcp_config")
		}
	}
	return carried
}
