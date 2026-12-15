package copilot

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/registry"
)

const (
	topSwitchesText      = `["--model", "claude-haiku-4.5", "--reasoning-effort", "high", "--allow-all", "--deny-tool", "write", "--available-tools", "view", "--excluded-tools", "shell", "--disable-builtin-mcps", "--no-custom-instructions", "--experimental"]`
	ruleSwitchesText     = `["--model", "gpt-5", "--reasoning-effort", "high", "--allow-all", "--deny-tool", "shell(git push)", "--available-tools", "view", "--excluded-tools", "shell", "--disable-builtin-mcps", "--no-custom-instructions", "--experimental"]`
	instructionPathsText = `["AGENTS.md", "CLAUDE.md", ".claude/CLAUDE.md", "GEMINI.md", ".claude/rules/", ".github/instructions/", ".github/copilot-instructions.md"]`
	retiredKind          = "copilot-cli"
	protocolKind         = "agent-client-protocol"
	convertedLaunch      = "copilot --acp"
	convertedAdvisory    = `agent kind "copilot-cli" was removed, so this configuration was converted to agent kind "agent-client-protocol" (agent.kind, dispatch.rules[0].agent); its sessions launch "` + convertedLaunch + `" with agent-client-protocol.args set to ` + topSwitchesText + `, agent-client-protocol.config_options.agent set to "coding-agent", agent-client-protocol.effort set to "high", agent-client-protocol.hidden_paths set to ` + instructionPathsText + `, agent-client-protocol.model set to "claude-haiku-4.5", dispatch.rules[0].agent-client-protocol.args set to ` + ruleSwitchesText + `, dispatch.rules[0].agent-client-protocol.config_options.agent set to "reviewer", dispatch.rules[0].agent-client-protocol.model set to "gpt-5"; not carried: copilot-cli.max_autopilot_continues (use agent.max_turns), copilot-cli.mcp_config. This conversion is temporary and will be removed in a later release: name agent kind "agent-client-protocol" where the workflow names "copilot-cli" and give it this invocation in agent.command and the settings above`
)

func fixtureW() map[string]any {
	block := map[string]any{"model": "claude-haiku-4.5", "effort": "high", "max_autopilot_continues": 100, "agent": "coding-agent", "denied_tools": "write", "available_tools": "view", "excluded_tools": "shell", "mcp_config": "mcp.json", "disable_builtin_mcps": true, "no_custom_instructions": true, "experimental": true}
	rule := map[string]any{"name": "review", "match": map[string]any{"labels": []any{"review"}}, "agent": retiredKind, retiredKind: map[string]any{"agent": "reviewer", "model": "gpt-5", "denied_tools": "shell(git push)"}}
	return map[string]any{"agent": map[string]any{"kind": retiredKind}, retiredKind: block, "dispatch": map[string]any{"rules": []any{rule}}}
}

func switchesOf(t *testing.T, text string) []any {
	t.Helper()
	var switches []any
	if err := json.Unmarshal([]byte(text), &switches); err != nil {
		t.Fatalf("json.Unmarshal(%q) error = %v", text, err)
	}
	return switches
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

func TestRetiredCopilotLoadsOntoTheProtocolKind(t *testing.T) {
	t.Parallel()

	cfg := loadRetired(t, fixtureW())

	if _, present := cfg.ExtensionValue(retiredKind); present || cfg.Agent.Kind != protocolKind {
		t.Errorf("Agent.Kind = %q, section %q present = %v, want %q and removed", cfg.Agent.Kind, retiredKind, present, protocolKind)
	}
	records := cfg.AgentKindConversions()
	if len(records) != 1 || !slices.Equal(records[0].Fields, []string{"agent.kind", "dispatch.rules[0].agent"}) {
		t.Fatalf("AgentKindConversions() = %+v, want one record with fields agent.kind and dispatch.rules[0].agent", records)
	}
	for _, remote := range []bool{false, true} {
		if got := cfg.AgentCommand(protocolKind, remote); got.Line != convertedLaunch || got.Argv != nil {
			t.Errorf("AgentCommand(%q, %v) = %+v, want the string %q", protocolKind, remote, got, convertedLaunch)
		}
	}
	byDefault := config.ResolveAgentSettings(cfg, config.SettingsSelection{Kind: protocolKind}, "")
	if byDefault.Model != "claude-haiku-4.5" || byDefault.Effort != "high" || !reflect.DeepEqual(byDefault.Passthrough["config_options"], map[string]any{"agent": "coding-agent"}) {
		t.Errorf("ResolveAgentSettings(default) = %q, %q, %v, want claude-haiku-4.5, high, agent coding-agent", byDefault.Model, byDefault.Effort, byDefault.Passthrough["config_options"])
	}
	if want := switchesOf(t, topSwitchesText); !reflect.DeepEqual(byDefault.Passthrough["args"], want) {
		t.Errorf("ResolveAgentSettings(default) args = %v, want %v", byDefault.Passthrough["args"], want)
	}
	byRule := config.ResolveAgentSettings(cfg, config.SettingsSelection{Kind: protocolKind, RuleName: "review"}, "")
	if !reflect.DeepEqual(byRule.Passthrough["config_options"], map[string]any{"agent": "reviewer"}) || byRule.Model != "gpt-5" {
		t.Errorf("ResolveAgentSettings(rule review) = %q, %v, want gpt-5 and agent reviewer", byRule.Model, byRule.Passthrough["config_options"])
	}
	var wantPaths []string
	if err := json.Unmarshal([]byte(instructionPathsText), &wantPaths); err != nil {
		t.Fatalf("json.Unmarshal(%q) error = %v", instructionPathsText, err)
	}
	if !slices.Equal(byDefault.HiddenPaths, wantPaths) || !slices.Equal(byRule.HiddenPaths, wantPaths) {
		t.Errorf("ResolveAgentSettings HiddenPaths = %v (default), %v (rule review), want %v for both", byDefault.HiddenPaths, byRule.HiddenPaths, wantPaths)
	}
	if other := config.ResolveAgentSettings(cfg, config.SettingsSelection{Kind: "claude-code"}, ""); other.HiddenPaths != nil {
		t.Errorf("ResolveAgentSettings(claude-code).HiddenPaths = %q, want nil", other.HiddenPaths)
	}
	ruleSwitches := switchesOf(t, ruleSwitchesText)
	if !reflect.DeepEqual(byRule.Passthrough["args"], ruleSwitches) {
		t.Errorf("ResolveAgentSettings(rule review) args = %v, want %v", byRule.Passthrough["args"], ruleSwitches)
	}
	launch := strings.Fields(convertedLaunch)
	for _, word := range ruleSwitches {
		launch = append(launch, fmt.Sprint(word))
	}
	for i, word := range launch {
		if strings.HasPrefix(word, "--") && slices.Contains(launch[i+1:], word) {
			t.Errorf("rule launch %q holds %q twice, want every switch once", launch, word)
		}
	}
	if advisories := cfg.Advisories(); len(advisories) != 1 || advisories[0].Text != convertedAdvisory {
		t.Errorf("Advisories() = %+v, want one with text %q", advisories, convertedAdvisory)
	}
}

func TestRetiredCopilotRemoteLaunchCarriesTheCredentialNames(t *testing.T) {
	t.Parallel()

	raw := fixtureW()
	raw["worker"] = map[string]any{"ssh_hosts": []any{"host-1"}}

	cfg := loadRetired(t, raw)

	names := []string{"COPILOT_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"}
	records, advisories := cfg.AgentKindConversions(), cfg.Advisories()
	if len(records) != 1 || !slices.Equal(records[0].CredentialEnv, names) || len(advisories) != 1 {
		t.Fatalf("records, advisories = %+v, %+v, want one record carrying %v and one advisory", records, advisories, names)
	}
	for _, want := range []string{"and a remote launch carries " + strings.Join(names, ", ") + " as", "and list " + strings.Join(names, ", ") + " under worker.ssh_pass_env"} {
		if !strings.Contains(advisories[0].Text, want) {
			t.Errorf("Advisories()[0].Text = %q, want it to contain %q", advisories[0].Text, want)
		}
	}
}

func TestRetiredCopilotConvert(t *testing.T) {
	t.Parallel()

	const acp = "copilot --acp"
	tests := []struct {
		name         string
		command      domain.AgentCommand
		settings     map[string]any
		wantCommand  domain.AgentCommand
		wantArgs     []any
		wantHidden   []any
		wantDefault  string
		wantCarried  []string
		wantFaultKey string
	}{
		{name: "empty input approves every tool", wantCommand: domain.AgentCommand{Line: acp}, wantArgs: []any{"--allow-all"}, wantDefault: "copilot"},
		{name: "allowed tools replace the blanket approval", settings: map[string]any{"allowed_tools": "shell(git:*)"}, wantCommand: domain.AgentCommand{Line: acp}, wantArgs: []any{"--allow-tool", "shell(git:*)"}, wantDefault: "copilot", wantCarried: []string{"allowed_tools"}},
		{name: "list command stays a list", command: domain.AgentCommand{Argv: []string{"my copilot", "--x"}}, wantCommand: domain.AgentCommand{Argv: []string{"my copilot", "--x", "--acp"}}, wantArgs: []any{"--allow-all"}},
		{name: "a spaced value stays one args element and out of the command", command: domain.AgentCommand{Line: "copilot-wrapper --x"}, settings: map[string]any{"denied_tools": "shell(git push)"}, wantCommand: domain.AgentCommand{Line: "copilot-wrapper --x --acp"}, wantArgs: []any{"--allow-all", "--deny-tool", "shell(git push)"}, wantCarried: []string{"denied_tools"}},
		{name: "no_custom_instructions false asks for nothing", settings: map[string]any{"no_custom_instructions": false}, wantCommand: domain.AgentCommand{Line: acp}, wantArgs: []any{"--allow-all"}, wantDefault: "copilot", wantCarried: []string{"no_custom_instructions"}},
		{name: "no_custom_instructions true adds the switch and hides the instruction files", settings: map[string]any{"no_custom_instructions": true}, wantCommand: domain.AgentCommand{Line: acp}, wantArgs: []any{"--allow-all", "--no-custom-instructions"}, wantHidden: switchesOf(t, instructionPathsText), wantDefault: "copilot", wantCarried: []string{"no_custom_instructions"}},
		{name: "model of the wrong type faults", settings: map[string]any{"model": 5}, wantFaultKey: "model"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			for _, remote := range []bool{false, true} {
				got, fault := convertRetired(registry.AgentConversionInput{Command: tt.command, Settings: tt.settings, Remote: remote})

				if tt.wantFaultKey != "" {
					_, typeFault := parsePassthroughConfig(tt.settings)
					if fault == nil || fault.Key != tt.wantFaultKey || typeFault == nil || fault.Message != typeFault.Error() {
						t.Errorf("convertRetired(%v, remote=%v) fault = %+v, want key %q with the message %v", tt.settings, remote, fault, tt.wantFaultKey, typeFault)
					}
					continue
				}
				gotArgs, _ := got.Settings["args"].([]any)
				if fault != nil || got.Command.Line != tt.wantCommand.Line || !slices.Equal(got.Command.Argv, tt.wantCommand.Argv) {
					t.Errorf("convertRetired(%v, remote=%v) = %+v, fault %+v, want %+v", tt.settings, remote, got.Command, fault, tt.wantCommand)
				}
				if gotHidden, _ := got.Settings[registry.HiddenPathsKey].([]any); !slices.Equal(gotHidden, tt.wantHidden) {
					t.Errorf("convertRetired(%v, remote=%v) hidden_paths = %v, want %v", tt.settings, remote, gotHidden, tt.wantHidden)
				}
				if !slices.Equal(gotArgs, tt.wantArgs) || got.DefaultCommand != tt.wantDefault || !slices.Equal(got.Carried, tt.wantCarried) {
					t.Errorf("convertRetired(%v, remote=%v) args, default, carried = %v, %q, %v, want %v, %q, %v", tt.settings, remote, gotArgs, got.DefaultCommand, got.Carried, tt.wantArgs, tt.wantDefault, tt.wantCarried)
				}
			}
		})
	}
}
