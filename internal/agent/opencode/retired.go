// Package opencode declares the retirement of the agent kind "opencode".
// A workflow naming that kind converts at load onto agent-client-protocol,
// launching the acp entry point of the same executable, and the package
// registers no adapter.
package opencode

import (
	"encoding/json"
	"strings"

	"github.com/sortie-ai/sortie/internal/agent/agentcore"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/registry"
	"github.com/sortie-ai/sortie/internal/typeutil"
)

const defaultCommand = "opencode"

var credentialEnv = registry.DeclareCredentialEnv()

func init() {
	registry.RetiredAgents.Register("opencode", registry.RetiredAgent{
		Replacement:   "agent-client-protocol",
		CredentialEnv: credentialEnv,
		Convert:       convertRetired,
	})
}

// convertedDocument is the OPENCODE_CONFIG_CONTENT value of a converted
// configuration. The field order fixes the encoded text.
type convertedDocument struct {
	Model        string               `json:"model,omitempty"`
	DefaultAgent string               `json:"default_agent,omitempty"`
	Permission   permissionPolicy     `json:"permission,omitempty"`
	Share        string               `json:"share"`
	Compaction   *inlineCompaction    `json:"compaction,omitempty"`
	Agent        *agentConfigDocument `json:"agent,omitempty"`
}

// convertRetired maps the opencode command and settings onto the protocol
// entry point of the same executable. Every setting rides in the
// replacement block, because that entry point takes none as a switch. The
// block approves tool calls unless dangerously_skip_permissions is false.
// A wrong-typed setting, overlapping tool lists, and effort beside variant
// each return a fault.
func convertRetired(in registry.AgentConversionInput) (registry.AgentConversion, *registry.AgentConversionFault) {
	settings := in.Settings
	if settings == nil {
		settings = map[string]any{}
	}

	pt, typeFault := parsePassthroughConfig(settings)
	if typeFault != nil {
		return registry.AgentConversion{}, &registry.AgentConversionFault{Key: typeFault.Key, Message: typeFault.Error()}
	}
	if message := overlapMessage(pt.AllowedTools, pt.DeniedTools); message != "" {
		return registry.AgentConversion{}, &registry.AgentConversionFault{Key: "allowed_tools", Message: message}
	}
	if message := variantConflictMessage(pt); message != "" {
		return registry.AgentConversion{}, &registry.AgentConversionFault{Key: registry.EffortKey, Message: message}
	}

	// The runtime reads a level after "#" in a model name only on the command
	// line, which the protocol entry point lacks, so the level moves to effort.
	model, suffix, _ := strings.Cut(pt.Model, "#")
	level, _ := pt.variantSlot()
	if level == "" {
		level = suffix
	}

	document := convertedDocument{
		Model:        model,
		DefaultAgent: pt.Agent,
		Permission:   workingPermissionPolicy(pt),
		Share:        "disabled",
		Agent:        titleAgentDisabled(),
	}
	if pt.DisableAutocompact {
		document.Compaction = &inlineCompaction{Auto: false}
	}
	// This fixed document always encodes.
	encoded, _ := json.Marshal(document)

	env := map[string]any{"OPENCODE_CONFIG_CONTENT": string(encoded)}
	for name, value := range buildManagedEnv() {
		env[name] = value
	}
	block := map[string]any{"env": env}
	if model != "" {
		block["model"] = model
	}
	if level != "" {
		block["effort"] = level
	}
	if pt.DangerousSkipPermissions {
		block["permissions"] = "approve-all"
	}
	// A value that is not a string reads as no path.
	if path, _ := typeutil.StringField(settings, "mcp_config"); path != "" {
		block["mcp_config"] = path
	}

	base := in.Command
	conversion := registry.AgentConversion{Args: []string{"acp"}, Settings: block, Carried: carriedKeys(settings)}
	if !base.NamesExecutable() {
		base = domain.AgentCommand{Line: defaultCommand}
		conversion.DefaultCommand = defaultCommand
	}
	conversion.Command = agentcore.AppendCommandArgs(base, in.Remote, conversion.Args...)
	return conversion, nil
}

// carriedKeys lists the settings keys the conversion consumed, which
// includes a key whose value asks for nothing. pure counts as consumed only
// when it reads false, because the runtime has no switch for true, and
// mcp_config only when it is a string, because no other value names a
// path. A key outside the list is never consumed.
func carriedKeys(settings map[string]any) []string {
	var carried []string
	for _, key := range []string{"model", "effort", "variant", "agent", "thinking", "dangerously_skip_permissions", "disable_autocompact", "allowed_tools", "denied_tools"} {
		if _, present := settings[key]; present {
			carried = append(carried, key)
		}
	}
	if _, isString := settings["mcp_config"].(string); isString {
		carried = append(carried, "mcp_config")
	}
	if _, present := settings["pure"]; present && !typeutil.BoolFrom(settings, "pure", false) {
		carried = append(carried, "pure")
	}
	return carried
}
