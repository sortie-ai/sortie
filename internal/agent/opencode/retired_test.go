package opencode

import (
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/sortie-ai/sortie/internal/agent/clientprotocol/usagesource"
	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/registry"
)

const (
	retiredKind  = "opencode"
	protocolKind = "agent-client-protocol"

	skeletonDocument = `{"share":"disabled","compaction":{"auto":false},"agent":{"title":{"disable":true}}}`
	topDocument      = `{"model":"anthropic/claude-sonnet-4-5","default_agent":"build","permission":{"bash":"deny"},"share":"disabled","compaction":{"auto":false},"agent":{"title":{"disable":true}}}`
	ruleDocument     = `{"model":"anthropic/claude-sonnet-4-5","default_agent":"build","permission":{"*":"deny","bash":"deny"},"share":"disabled","agent":{"title":{"disable":true}}}`

	convertedAdvisory = `agent kind "opencode" was removed, so this configuration was converted to agent kind "agent-client-protocol" (agent.kind, dispatch.rules[0].agent); its sessions launch "opencode acp" with agent-client-protocol.effort set to "high", agent-client-protocol.env.OPENCODE_CONFIG_CONTENT set to "{\"model\":\"anthropic/claude-sonnet-4-5\",\"default_agent\":\"build\",\"permission\":{\"bash\":\"deny\"},\"share\":\"disabled\",\"compaction\":{\"auto\":false},\"agent\":{\"title\":{\"disable\":true}}}", agent-client-protocol.env.OPENCODE_DISABLE_AUTOUPDATE set to "true", agent-client-protocol.mcp_config set to "mcp.json", agent-client-protocol.model set to "anthropic/claude-sonnet-4-5", agent-client-protocol.permissions set to "approve-all", dispatch.rules[0].agent-client-protocol.effort set to "low", dispatch.rules[0].agent-client-protocol.env.OPENCODE_CONFIG_CONTENT set to "{\"model\":\"anthropic/claude-sonnet-4-5\",\"default_agent\":\"build\",\"permission\":{\"*\":\"deny\",\"bash\":\"deny\"},\"share\":\"disabled\",\"agent\":{\"title\":{\"disable\":true}}}", dispatch.rules[0].agent-client-protocol.env.OPENCODE_DISABLE_AUTOUPDATE set to "true", dispatch.rules[0].agent-client-protocol.permissions set to null; not carried: opencode.pure. This conversion is temporary and will be removed in a later release: name agent kind "agent-client-protocol" where the workflow names "opencode" and give it this invocation in agent.command and the settings above`
)

func fixtureW() map[string]any {
	block := map[string]any{"model": "anthropic/claude-sonnet-4-5", "agent": "build", "effort": "high", "thinking": true, "denied_tools": []any{"bash"}, "mcp_config": "mcp.json", "pure": true}
	own := map[string]any{"effort": nil, "variant": "low", "dangerously_skip_permissions": false, "disable_autocompact": false}
	rule := map[string]any{"name": "review", "match": map[string]any{"labels": []any{"review"}}, "agent": retiredKind, retiredKind: own}
	return map[string]any{"agent": map[string]any{"kind": retiredKind}, retiredKind: block, "dispatch": map[string]any{"rules": []any{rule}}}
}

func loadRetired(t *testing.T, raw map[string]any) config.ServiceConfig {
	t.Helper()
	cfg, err := config.NewServiceConfig(raw, config.WithRetiredAgents(registry.RetiredAgentOf))
	if err != nil {
		t.Fatalf("NewServiceConfig() error = %v", err)
	}
	dispatch, err := config.BuildDispatchConfig(raw, t.TempDir(), func(string) bool { return true }, "")
	if err != nil {
		t.Fatalf("BuildDispatchConfig() error = %v", err)
	}
	cfg.SetDispatch(dispatch)
	return cfg
}

func assertTitleSwitchKept(t *testing.T, env any) {
	t.Helper()
	vars, _ := env.(map[string]any)
	content, _ := vars["OPENCODE_CONFIG_CONTENT"].(string)
	declaration, err := usagesource.Declarations.Get("OpenCode")
	if err != nil {
		t.Fatalf("Declarations.Get(%q) error = %v", "OpenCode", err)
	}
	if got, inEffect := declaration.LaunchAddition.Merge(content, true); got != content || !inEffect {
		t.Errorf("LaunchAddition.Merge(%q) = %q, %v, want it unchanged and true", content, got, inEffect)
	}
}

func TestRetiredOpenCodeLoadsOntoTheProtocolKind(t *testing.T) {
	t.Parallel()

	cfg := loadRetired(t, fixtureW())

	if _, present := cfg.ExtensionValue(retiredKind); present || cfg.Agent.Kind != protocolKind || cfg.Dispatch.Rules[0].Selection.AgentKind != protocolKind {
		t.Errorf("Agent.Kind, rule agent = %q, %q, section %q present = %v, want both %q and the section removed", cfg.Agent.Kind, cfg.Dispatch.Rules[0].Selection.AgentKind, retiredKind, present, protocolKind)
	}
	records := cfg.AgentKindConversions()
	if len(records) != 1 || !slices.Equal(records[0].Fields, []string{"agent.kind", "dispatch.rules[0].agent"}) || len(records[0].CredentialEnv) != 0 {
		t.Fatalf("AgentKindConversions() = %+v, want one record with fields agent.kind and dispatch.rules[0].agent and no credential", records)
	}
	for _, remote := range []bool{false, true} {
		if got := cfg.AgentCommand(protocolKind, remote); got.Line != "opencode acp" || got.Argv != nil {
			t.Errorf("AgentCommand(%q, %v) = %+v, want the string %q", protocolKind, remote, got, "opencode acp")
		}
	}
	byDefault := config.ResolveAgentSettings(cfg, config.SettingsSelection{Kind: protocolKind}, "")
	wantDefault := map[string]any{"OPENCODE_CONFIG_CONTENT": topDocument, "OPENCODE_DISABLE_AUTOUPDATE": "true"}
	if byDefault.Model != "anthropic/claude-sonnet-4-5" || byDefault.Effort != "high" || byDefault.Passthrough["permissions"] != "approve-all" || byDefault.Passthrough["mcp_config"] != "mcp.json" || !reflect.DeepEqual(byDefault.Passthrough["env"], wantDefault) {
		t.Errorf("ResolveAgentSettings(default) = %+v, want model, effort high, permissions approve-all, mcp_config and env %v", byDefault, wantDefault)
	}
	byRule := config.ResolveAgentSettings(cfg, config.SettingsSelection{Kind: protocolKind, RuleName: "review"}, "")
	_, hasPermissions := byRule.Passthrough["permissions"]
	wantRule := map[string]any{"OPENCODE_CONFIG_CONTENT": ruleDocument, "OPENCODE_DISABLE_AUTOUPDATE": "true"}
	if byRule.Effort != "low" || hasPermissions || !reflect.DeepEqual(byRule.Passthrough["env"], wantRule) {
		t.Errorf("ResolveAgentSettings(rule review) = %+v, want effort low, no permissions and env %v", byRule, wantRule)
	}
	assertTitleSwitchKept(t, byDefault.Passthrough["env"])
	assertTitleSwitchKept(t, byRule.Passthrough["env"])
	if advisories := cfg.Advisories(); len(advisories) != 1 || advisories[0].Text != convertedAdvisory {
		t.Errorf("Advisories() = %+v, want one with text %q", advisories, convertedAdvisory)
	}
}

func TestRetiredOpenCodeConvert(t *testing.T) {
	t.Parallel()

	approveAll := map[string]any{"permissions": "approve-all"}
	tests := []struct {
		name, wantDefault, wantDocument, wantFaultKey, wantFaultMessage string
		command, wantCommand                                            domain.AgentCommand
		settings, wantExtra                                             map[string]any
		wantCarried                                                     []string
	}{
		{name: "empty input approves every tool", wantCommand: domain.AgentCommand{Line: "opencode acp"}, wantDefault: "opencode", wantDocument: skeletonDocument, wantExtra: approveAll},
		{name: "dangerously_skip_permissions false denies by default", settings: map[string]any{"dangerously_skip_permissions": false}, wantCommand: domain.AgentCommand{Line: "opencode acp"}, wantDefault: "opencode", wantDocument: `{"permission":{"*":"deny"},"share":"disabled","compaction":{"auto":false},"agent":{"title":{"disable":true}}}`, wantExtra: map[string]any{}, wantCarried: []string{"dangerously_skip_permissions"}},
		{name: "model suffix moves to effort", settings: map[string]any{"model": "x#high"}, wantCommand: domain.AgentCommand{Line: "opencode acp"}, wantDefault: "opencode", wantDocument: `{"model":"x","share":"disabled","compaction":{"auto":false},"agent":{"title":{"disable":true}}}`, wantExtra: map[string]any{"model": "x", "effort": "high", "permissions": "approve-all"}, wantCarried: []string{"model"}},
		{name: "variant wins over the model suffix", settings: map[string]any{"model": "x#high", "variant": "low"}, wantCommand: domain.AgentCommand{Line: "opencode acp"}, wantDefault: "opencode", wantDocument: `{"model":"x","share":"disabled","compaction":{"auto":false},"agent":{"title":{"disable":true}}}`, wantExtra: map[string]any{"model": "x", "effort": "low", "permissions": "approve-all"}, wantCarried: []string{"model", "variant"}},
		{name: "effort without a model converts", settings: map[string]any{"effort": "high"}, wantCommand: domain.AgentCommand{Line: "opencode acp"}, wantDefault: "opencode", wantDocument: skeletonDocument, wantExtra: map[string]any{"effort": "high", "permissions": "approve-all"}, wantCarried: []string{"effort"}},
		{name: "list command stays a list", command: domain.AgentCommand{Argv: []string{"my opencode", "--x"}}, wantCommand: domain.AgentCommand{Argv: []string{"my opencode", "--x", "acp"}}, wantDocument: skeletonDocument, wantExtra: approveAll},
		{name: "pure false and an empty mcp_config ask for nothing", settings: map[string]any{"pure": false, "mcp_config": ""}, wantCommand: domain.AgentCommand{Line: "opencode acp"}, wantDefault: "opencode", wantDocument: skeletonDocument, wantExtra: approveAll, wantCarried: []string{"mcp_config", "pure"}},
		{name: "mcp_config of the wrong type is not carried", settings: map[string]any{"mcp_config": 123}, wantCommand: domain.AgentCommand{Line: "opencode acp"}, wantDefault: "opencode", wantDocument: skeletonDocument, wantExtra: approveAll},
		{name: "pure true is not carried", settings: map[string]any{"pure": true}, wantCommand: domain.AgentCommand{Line: "opencode acp"}, wantDefault: "opencode", wantDocument: skeletonDocument, wantExtra: approveAll},
		{name: "model of the wrong type faults", settings: map[string]any{"model": 5}, wantFaultKey: "model", wantFaultMessage: "model: expected string, got integer"},
		{name: "overlapping tool lists fault", settings: map[string]any{"allowed_tools": []any{"read"}, "denied_tools": []any{"read"}}, wantFaultKey: "allowed_tools", wantFaultMessage: "allowed_tools and denied_tools overlap: read"},
		{name: "effort beside variant faults", settings: map[string]any{"effort": "high", "variant": "low"}, wantFaultKey: "effort", wantFaultMessage: "opencode.effort and opencode.variant both set the model variant; set one of them"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			for _, remote := range []bool{false, true} {
				got, fault := convertRetired(registry.AgentConversionInput{Command: tt.command, Settings: tt.settings, Remote: remote})

				if tt.wantFaultKey != "" {
					if fault == nil || fault.Key != tt.wantFaultKey || fault.Message != tt.wantFaultMessage {
						t.Errorf("convertRetired(%v, remote=%v) fault = %+v, want key %q with message %q", tt.settings, remote, fault, tt.wantFaultKey, tt.wantFaultMessage)
					}
					continue
				}
				if fault != nil {
					t.Fatalf("convertRetired(%v, remote=%v) fault = %+v, want nil", tt.settings, remote, fault)
				}
				wantSettings := map[string]any{"env": map[string]any{"OPENCODE_CONFIG_CONTENT": tt.wantDocument, "OPENCODE_DISABLE_AUTOUPDATE": "true"}}
				maps.Copy(wantSettings, tt.wantExtra)
				if got.Command.Line != tt.wantCommand.Line || !slices.Equal(got.Command.Argv, tt.wantCommand.Argv) || got.DefaultCommand != tt.wantDefault || !slices.Equal(got.Args, []string{"acp"}) {
					t.Errorf("convertRetired(%v, remote=%v) command, default, args = %+v, %q, %v, want %+v, %q, [acp]", tt.settings, remote, got.Command, got.DefaultCommand, got.Args, tt.wantCommand, tt.wantDefault)
				}
				if !reflect.DeepEqual(got.Settings, wantSettings) || !slices.Equal(got.Carried, tt.wantCarried) {
					t.Errorf("convertRetired(%v, remote=%v) settings, carried = %v, %v, want %v, %v", tt.settings, remote, got.Settings, got.Carried, wantSettings, tt.wantCarried)
				}
				assertTitleSwitchKept(t, got.Settings["env"])
			}
		})
	}
}
