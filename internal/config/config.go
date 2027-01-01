// Package config converts raw workflow front matter into typed runtime
// configuration. Start with [NewServiceConfig] to obtain a
// [ServiceConfig] from a generic map, and inspect [ConfigError] for
// structured diagnostics on invalid values.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/maputil"
	"github.com/sortie-ai/sortie/internal/redact"
	"github.com/sortie-ai/sortie/internal/registry"
	"github.com/sortie-ai/sortie/internal/typeutil"
)

// ServiceConfig is the typed runtime view of WORKFLOW.md front matter.
// Construct via [NewServiceConfig] from the raw map produced by the
// workflow loader. All environment indirection and path expansion is
// applied at construction time; callers receive fully resolved values.
type ServiceConfig struct {
	Tracker   TrackerConfig
	Polling   PollingConfig
	Workspace WorkspaceConfig
	Hooks     HooksConfig
	Agent     AgentConfig

	// CIFeedback holds CI feedback provider selection and tuning.
	// Zero-value (Kind == "") means CI feedback is disabled.
	CIFeedback CIFeedbackConfig

	// SelfReview holds self-review loop configuration.
	// Zero-value (Enabled == false) means self-review is disabled.
	SelfReview SelfReviewConfig

	// CommentFeed holds the issue comment feed configuration.
	// Zero-value (Enabled == false) means the feed is disabled.
	CommentFeed CommentFeedConfig

	// Reactions maps reaction kind to its configuration. An empty map
	// means no reactions are configured. Keys are lowercase kind strings
	// (e.g. "review_comments"). The "ci_failure" key, if present in
	// YAML, is consumed into the CIFeedback field and removed from this
	// map.
	Reactions map[string]ReactionConfig

	// LabelCommands holds the parsed reactions.label_commands block. Zero
	// value (Provider == "") means the label-command feature is off. This
	// block parses through its own path and never appears as an entry in
	// the Reactions map.
	LabelCommands LabelCommandsConfig

	// DBPath is the environment- and tilde-expanded path for the SQLite
	// database. It may be relative; callers resolve it against the
	// WORKFLOW.md directory. Empty string means the caller should apply
	// its own default (typically .sortie.db adjacent to WORKFLOW.md).
	//
	// DBPath is read once at startup to open the database. Dynamic
	// reloads update this field in memory but have no effect on the
	// already-open database connection.
	DBPath string

	// extensions holds top-level front matter keys not covered by the
	// core schema (e.g. "server", "worker"). Never nil after
	// construction. Unexported: every access goes through
	// [ServiceConfig.ExtensionSection], [ServiceConfig.ExtensionValue],
	// or [ServiceConfig.SetExtensionSection], and a kind-scoped read
	// goes through [ResolveAgentSettings] or [MergeAdapterExtensions]
	// instead.
	extensions map[string]any

	// extensionsPreResolution maps a dotted-and-indexed extension field
	// path (for example "github.api_key" or "worker.ssh_hosts[0]") to
	// the pre-resolution literal value for every string leaf that
	// contained at least one $VAR or ${VAR} reference. The field is
	// internal to the validation pathway, never read by adapters, and
	// never serialized.
	extensionsPreResolution map[string]string

	// Dispatch carries the parsed dispatch rule configuration. The
	// workflow manager stitches this in via [ServiceConfig.SetDispatch]
	// after [NewServiceConfig] returns. Zero value selects the
	// workflow-wide fallback for every issue.
	Dispatch DispatchConfig

	// Notifications carries the parsed notifier backend list. Populated
	// inside [NewServiceConfig] so the MCP sidecar, which reaches config
	// only through that constructor, can read it. Zero value (nil
	// Backends) means no notifier backend is configured.
	Notifications NotificationsConfig

	// advisories holds the advisories recorded while this configuration
	// was built or loaded. Read and written only through
	// [ServiceConfig.Advisories] and [ServiceConfig.AddAdvisories].
	advisories []Advisory

	// conversions records each retired agent kind the load converted
	// onto its replacement kind. Read through
	// [ServiceConfig.AgentKindConversions] and
	// [ServiceConfig.AgentCommand].
	conversions []AgentKindConversion

	// envSet holds the field paths an environment variable or .env value
	// set during this load. Read through [ServiceConfig.SetFromEnvironment].
	envSet map[string]bool
}

// SetFromEnvironment reports whether an environment variable or .env
// value set the field at path (for example "price_table.fetch") during
// this load. A zero ServiceConfig reports false.
func (c ServiceConfig) SetFromEnvironment(path string) bool {
	return c.envSet[path]
}

// SetDispatch attaches a parsed [DispatchConfig] to the service
// config. Called by the workflow manager after [BuildDispatchConfig]
// runs.
func (c *ServiceConfig) SetDispatch(d DispatchConfig) {
	c.Dispatch = d
}

// ExtensionSection returns the top-level extension section named
// name, or nil when the section is absent or is not a
// map[string]any. name is a section name known at compile time, never
// a kind; a kind-scoped read goes through [ResolveAgentSettings] or
// [MergeAdapterExtensions] instead. The
// returned map is the one stored inside c, not a copy; callers MUST
// treat it as read-only.
func (c ServiceConfig) ExtensionSection(name string) map[string]any {
	section, _ := c.extensions[name].(map[string]any)
	return section
}

// ExtensionValue returns the raw value stored under the top-level
// extension key name and whether that key is present, with no type
// assertion applied. name is a section name known at compile time,
// never a kind. Use ExtensionValue instead of ExtensionSection when a
// caller's behavior depends on telling an absent key apart from a key
// present with an unexpected type.
func (c ServiceConfig) ExtensionValue(name string) (any, bool) {
	v, ok := c.extensions[name]
	return v, ok
}

// ExtensionEnvRefPaths returns the set of field paths under the
// top-level extension section name whose configured text held a $VAR
// or ${VAR} reference, keyed relative to that section (for example
// "ssh_pass_env[0]"). It returns nil when no field under the section
// held one.
//
// A resolved value carries no record of the reference that produced
// it, so a caller whose field must be written literally reads this
// set to tell the two apart.
func (c ServiceConfig) ExtensionEnvRefPaths(name string) map[string]bool {
	prefix := name + "."
	var paths map[string]bool
	for path := range c.extensionsPreResolution {
		relative, found := strings.CutPrefix(path, prefix)
		if !found {
			continue
		}
		if paths == nil {
			paths = make(map[string]bool)
		}
		paths[relative] = true
	}
	return paths
}

// SetExtensionSection replaces the top-level extension section named
// name with section. It exists for callers that build a ServiceConfig
// directly instead of through [NewServiceConfig], matching the
// [ServiceConfig.SetDispatch] precedent above.
func (c *ServiceConfig) SetExtensionSection(name string, section map[string]any) {
	if c.extensions == nil {
		c.extensions = make(map[string]any)
	}
	c.extensions[name] = section
}

// TrackerConfig holds issue tracker connection and query settings.
type TrackerConfig struct {
	Kind            string
	Endpoint        string
	APIKey          string
	Project         string
	ActiveStates    []string
	TerminalStates  []string
	QueryFilter     string
	IssueTypes      []string
	HandoffState    string
	HandoffEvidence HandoffEvidencePolicy
	NoChangeState   string
	InProgressState string
	APIVersion      string
	Comments        TrackerCommentsConfig
}

// HandoffEvidencePolicy controls whether the orchestrator requires
// workspace evidence before moving an otherwise-eligible issue to its
// configured handoff state.
type HandoffEvidencePolicy string

const (
	HandoffEvidenceObserved HandoffEvidencePolicy = "observed"
	HandoffEvidenceStrict   HandoffEvidencePolicy = "strict"
	HandoffEvidenceOff      HandoffEvidencePolicy = "off"
)

// Effective returns the configured policy, applying the default for
// zero-value TrackerConfig instances assembled by internal callers or tests.
func (p HandoffEvidencePolicy) Effective() HandoffEvidencePolicy {
	if p == "" {
		return HandoffEvidenceObserved
	}
	return p
}

// TrackerCommentsConfig holds the boolean flags controlling whether
// the orchestrator posts tracker comments at session lifecycle points.
// The flags are deprecated: each one subscribes the tracker comment
// destination to the matching session events, and a notifications entry
// of kind tracker_comment replaces them.
type TrackerCommentsConfig struct {
	OnDispatch   bool
	OnCompletion bool
	OnFailure    bool
}

// PollingConfig holds the poll loop timing.
type PollingConfig struct {
	IntervalMS int
}

// WorkspaceConfig holds the workspace root path after expansion and the
// retention window.
type WorkspaceConfig struct {
	Root string

	// RetentionDays is the maximum age in days of a swept workspace's
	// latest recorded activity before the periodic sweep removes it.
	// Zero disables the bound.
	RetentionDays int
}

// WorkspaceRetentionMinDays is the smallest permitted non-zero value of
// workspace.retention_days, in days.
const WorkspaceRetentionMinDays = 30

// HooksConfig holds workspace lifecycle hook scripts and their timeout.
type HooksConfig struct {
	AfterCreate  string
	BeforeRun    string
	AfterRun     string
	BeforeRemove string
	TimeoutMS    int
}

// AgentConfig holds coding-agent adapter selection, timeouts, and
// concurrency limits.
type AgentConfig struct {
	Kind string

	// Command is agent.command in its string form. Empty when the key
	// is absent or holds a list.
	Command string

	// CommandArgv is agent.command in its list form: element zero names
	// the executable and each later element is one argument. Nil unless
	// the key holds a list, and then Command is empty.
	CommandArgv []string

	TurnTimeoutMS        int
	ReadTimeoutMS        int
	StallTimeoutMS       int
	MaxConcurrentAgents  int
	MaxTurns             int
	MaxRetryBackoffMS    int
	MaxConcurrentByState map[string]int
	MaxSessions          int

	// StopGraceMS is the period an adapter waits, after sending a
	// catchable termination signal, for the agent to exit on its own
	// before it force-terminates the process group. Always positive:
	// the configuration layer rejects a non-positive value rather than
	// reading it as a sentinel that removes the grace.
	StopGraceMS int

	// MaxTokens is the cumulative per-issue token ceiling. Enforced on
	// the dispatch path and, as each usage figure arrives, on the
	// event loop for the run already in flight. 0 means unlimited.
	MaxTokens int

	// MaxCostUSD is the per-issue ceiling on the issue's estimated cost
	// in USD. 0 means unlimited. Non-negative and finite.
	MaxCostUSD float64

	// MaxDailyCostUSD is the instance ceiling in USD on the estimated cost
	// of the current UTC calendar day; 0 disables it. Non-negative and
	// finite.
	MaxDailyCostUSD float64

	// MaxWeeklyCostUSD is the instance ceiling in USD on the estimated cost of
	// the current UTC week, Monday 00:00 to the next Monday 00:00; 0 disables
	// it. Non-negative and finite.
	MaxWeeklyCostUSD float64

	// MaxMonthlyCostUSD is the instance ceiling in USD on the estimated
	// cost of the current UTC calendar month; 0 disables it.
	// Non-negative and finite.
	MaxMonthlyCostUSD float64

	// TokenWarningPercent is the percentage of MaxTokens, 0 to 99,
	// at which the event loop warns that the ceiling is near. 0
	// disables the warning threshold. Call [AgentConfig.TokenWarningThreshold]
	// to convert this to a token count; no other code performs that
	// conversion.
	TokenWarningPercent int

	// MaxConsecutiveAbsences bounds how many runs in a row may be
	// observed to have produced no evidence of work before the issue
	// is parked. It is not an effort budget: any run that produces
	// evidence resets the count to zero. Defaults to 3 when the key
	// is absent. Unlike MaxSessions and MaxTokens, 0 is rejected
	// rather than read as unlimited, because an unbounded absence
	// sequence is the condition this ceiling exists to prevent; a
	// deployment that wants no absence checking sets
	// tracker.handoff_evidence to off instead.
	MaxConsecutiveAbsences int
}

// TurnLimit returns the most turns a session runs: MaxTurns, or 1 when
// MaxTurns is below 1.
func (a AgentConfig) TurnLimit() int {
	return max(a.MaxTurns, 1)
}

// TokenWarningThreshold returns the token count at which the warning
// threshold fires: the least integer not below MaxTokens times
// TokenWarningPercent divided by 100. It returns 0, disabling the
// warning, when MaxTokens or TokenWarningPercent is not positive.
func (a AgentConfig) TokenWarningThreshold() int {
	if a.MaxTokens <= 0 || a.TokenWarningPercent <= 0 {
		return 0
	}
	q := a.MaxTokens / 100
	r := a.MaxTokens % 100
	return q*a.TokenWarningPercent + (r*a.TokenWarningPercent+99)/100
}

// ExtensionBlockPresence reports what the front matter carries under a
// top-level key named for an adapter kind. The zero value is
// [ExtensionBlockPresent] so that a value nothing computed draws no
// diagnostic: a consumer that treats this as an error condition must
// fail open on an unset field.
type ExtensionBlockPresence int

const (
	// ExtensionBlockPresent means the key is present and its value is
	// a YAML mapping, possibly empty, or YAML null. It is the zero
	// value.
	ExtensionBlockPresent ExtensionBlockPresence = iota

	// ExtensionBlockAbsent means no top-level key equal to the kind is
	// present in the front matter.
	ExtensionBlockAbsent

	// ExtensionBlockNotAMapping means the key is present and its value
	// is neither a mapping nor null: a scalar or a sequence.
	ExtensionBlockNotAMapping
)

// agentAdapterConfig builds the pass-through map of kind, freshly
// allocated: six keys derived from cfg.Agent (kind is the parameter, not
// cfg.Agent.Kind, so a rule-routed kind resolves correctly), with the
// kind-named sub-object merged in without overwriting them. Other
// [AgentConfig] fields stay out so they cannot shadow an extension key.
// description names a non-mapping block in operator vocabulary, and is
// empty otherwise.
func agentAdapterConfig(cfg ServiceConfig, kind string) (m map[string]any, presence ExtensionBlockPresence, description string) {
	m = map[string]any{
		"kind":             kind,
		"command":          localCommandValue(cfg.Agent),
		"turn_timeout_ms":  cfg.Agent.TurnTimeoutMS,
		"read_timeout_ms":  cfg.Agent.ReadTimeoutMS,
		"stall_timeout_ms": cfg.Agent.StallTimeoutMS,
		"stop_grace_ms":    cfg.Agent.StopGraceMS,
	}
	presence, description = mergeExtensionSection(m, cfg.extensions, kind)
	return m, presence, description
}

// localCommandValue returns agent.command in the form a local launch
// reads: the string, or a copy of the list.
func localCommandValue(a AgentConfig) any {
	if len(a.CommandArgv) > 0 {
		return slices.Clone(a.CommandArgv)
	}
	return a.Command
}

// SettingsSelection names the attempt whose settings
// [ResolveAgentSettings] resolves: its dispatch-frozen agent kind and the
// dispatch rule that routed it, empty when none did.
type SettingsSelection struct {
	Kind     string
	RuleName string
}

// AgentSettings is the resolved answer to what one agent kind
// resolves to for one attempt, returned by [ResolveAgentSettings].
type AgentSettings struct {
	Kind string

	// RuleName is the rule whose block was laid over the kind's
	// top-level block, or empty when none was.
	RuleName string

	// Passthrough is the settings block the session starts with, freshly
	// allocated; nested values are shared with the configuration and
	// read-only.
	Passthrough map[string]any

	// Model and Effort are what Passthrough carries under
	// [registry.ModelKey] and [registry.EffortKey], empty when absent,
	// null, empty, or not a string.
	Model  string
	Effort string

	// MCPConfigPath is the operator-declared MCP config path resolved
	// from Passthrough["mcp_config"]. Empty when the kind has no
	// block, the block carries no mcp_config, or its value is not a
	// non-empty string.
	MCPConfigPath string

	// BlockPresence reports what the front matter carries under the
	// top-level key named Kind. Passthrough is never empty and cannot
	// answer this: six derived keys are seeded before any merge.
	BlockPresence ExtensionBlockPresence

	// BlockDescription names, in fixed operator-facing vocabulary, the
	// shape of the value found under the top-level key named Kind. Set
	// only when BlockPresence is [ExtensionBlockNotAMapping]; empty
	// otherwise. Never a Go type name.
	BlockDescription string
}

// ResolveAgentSettings resolves selection to the settings a session
// running on selection.Kind uses for one attempt. A session routed to a
// different kind than cfg.Agent.Kind resolves against the routed
// kind's own block. Callers MUST call ResolveAgentSettings once per
// attempt, never once per session, so a workflow reloaded between
// attempts takes effect on the next one.
//
// A relative mcp_config value is resolved against workflowDir when
// workflowDir is non-empty; an absolute value and an empty workflowDir
// are both returned unchanged. ResolveAgentSettings is pure: it reads
// no environment variable and touches no file, and is safe for
// concurrent use.
func ResolveAgentSettings(cfg ServiceConfig, selection SettingsSelection, workflowDir string) AgentSettings {
	passthrough, presence, description := agentAdapterConfig(cfg, selection.Kind)
	ruleName := overlayRuleSettings(passthrough, cfg.Dispatch.Rules, selection)

	var mcpConfigPath string
	if v, ok := passthrough["mcp_config"].(string); ok {
		mcpConfigPath = v
	}
	if mcpConfigPath != "" && !filepath.IsAbs(mcpConfigPath) && workflowDir != "" {
		mcpConfigPath = filepath.Join(workflowDir, mcpConfigPath)
	}

	model, _ := registry.ModelSetting(passthrough)
	effort, _ := registry.EffortSetting(passthrough)

	return AgentSettings{
		Kind:             selection.Kind,
		RuleName:         ruleName,
		Passthrough:      passthrough,
		Model:            model,
		Effort:           effort,
		MCPConfigPath:    mcpConfigPath,
		BlockPresence:    presence,
		BlockDescription: description,
	}
}

// overlaySettings lays block over base in place: a written key replaces
// the inherited value whole, a null key removes it.
func overlaySettings(base, block map[string]any) {
	for key, value := range block {
		if value == nil {
			delete(base, key)
		} else {
			base[key] = value
		}
	}
}

// overlayRuleSettings lays the block of the rule selection names over
// passthrough: a written key replaces the inherited value whole, a null
// key removes it. It returns the rule's name when a block applied, else "".
func overlayRuleSettings(passthrough map[string]any, rules []DispatchRule, selection SettingsSelection) string {
	if selection.RuleName == "" {
		return ""
	}
	for _, rule := range rules {
		if rule.Name != selection.RuleName {
			continue
		}
		if rule.SettingsKind != selection.Kind {
			return ""
		}
		overlaySettings(passthrough, rule.Settings)
		return rule.Name
	}
	return ""
}

// MergeAdapterExtensions copies the kind-named sub-object from
// cfg's extensions into dst without overwriting an existing key. It
// serves the tracker, CI-provider, and SCM adapter families; the
// agent family goes through [ResolveAgentSettings] instead.
func MergeAdapterExtensions(dst map[string]any, cfg ServiceConfig, kind string) {
	mergeExtensionSection(dst, cfg.extensions, kind)
}

// mergeExtensionSection copies the kind-named sub-object from
// extensions into dst without overwriting an existing key, and reports
// what it found under kind: absent, present as a mapping (or YAML
// null), or present as a non-mapping scalar or sequence. description
// is empty except in the non-mapping case, where it names the found
// value's shape via [describeExtensionValue].
func mergeExtensionSection(dst map[string]any, extensions map[string]any, kind string) (presence ExtensionBlockPresence, description string) {
	v, ok := extensions[kind]
	if !ok {
		return ExtensionBlockAbsent, ""
	}
	if v == nil {
		return ExtensionBlockPresent, ""
	}
	sub, ok := v.(map[string]any)
	if !ok {
		return ExtensionBlockNotAMapping, describeExtensionValue(v)
	}
	for k, val := range sub {
		if _, exists := dst[k]; !exists {
			dst[k] = val
		}
	}
	return ExtensionBlockPresent, ""
}

// describeExtensionValue names the shape of a parsed front-matter value
// that failed an expected-shape check, in fixed, operator-facing
// vocabulary. It never names a Go type: that detail is internal and an
// operator writing YAML cannot act on it. Callers are the extension
// block merge ([mergeExtensionSection]), the dispatch rule settings
// block, and the dispatch match title phrases.
func describeExtensionValue(v any) string {
	switch v.(type) {
	case string:
		return "a text value"
	case bool:
		return "a true/false value"
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return "a number"
	case []any:
		return "a list"
	case map[string]any:
		return "a map"
	default:
		return "a value of an unexpected type"
	}
}

// knownTopLevelKeys enumerates the front matter keys consumed by the
// core schema. Anything else is collected into extensions.
var knownTopLevelKeys = map[string]bool{
	"tracker":       true,
	"polling":       true,
	"workspace":     true,
	"hooks":         true,
	"agent":         true,
	"db_path":       true,
	"self_review":   true,
	"comment_feed":  true,
	"reactions":     true,
	"dispatch":      true,
	"notifications": true,
}

// NewServiceConfig converts a raw front matter map into a validated
// [ServiceConfig]. It applies built-in defaults, resolves `$VAR`
// environment indirection on selected fields, expands `~` in path
// fields, coerces string-encoded integers, and normalizes per-state
// concurrency map keys to lowercase. Returns a [*ConfigError] when a
// field value cannot be coerced to the expected type.
//
// Under [WithRetiredAgents] it then converts every reference to a
// retired agent kind onto the replacement kind, rewriting raw in place
// as it does for environment overrides. A conversion the retired kind
// cannot carry returns a [*ConfigError].
//
// Under [WithLiteralSettings] the values of the keys a kind lists load
// as written, with no $VAR resolution.
//
// The access block always loads as written. A setting that references a
// variable named by one of its secrets returns a [*ConfigError].
func NewServiceConfig(raw map[string]any, opts ...ServiceConfigOption) (ServiceConfig, error) {
	if raw == nil {
		raw = map[string]any{}
	}
	var options serviceConfigOptions
	for _, opt := range opts {
		opt(&options)
	}

	envKeys, envAdvisories, err := applyEnvOverrides(raw)
	if err != nil {
		return ServiceConfig{}, err
	}
	var advisories []Advisory
	advisories = append(advisories, envAdvisories...)

	if refErr := checkAccessVariables(raw); refErr != nil {
		return ServiceConfig{}, refErr
	}

	extensions := make(map[string]any)
	for k, v := range raw {
		if !knownTopLevelKeys[k] {
			extensions[k] = v
		}
	}

	var literals heldSettings
	if access, ok := extensions["access"]; ok {
		literals = append(literals, heldSetting{block: extensions, key: "access", value: access})
		delete(extensions, "access")
	}
	literals.hold(extensions, options.literalSettings)
	for _, rule := range dispatchRuleMaps(raw) {
		literals.hold(ruleSettingsKeys(rule), options.literalSettings)
	}
	preResolution := resolveExtensionEnvRefs(extensions)
	preResolution = resolveRuleBlockEnvRefs(raw, preResolution)
	literals.restore()

	var conversions []AgentKindConversion
	if options.retiredAgents != nil {
		var conversionAdvisories []Advisory
		conversions, conversionAdvisories, err = convertRetiredAgents(raw, extensions, options.retiredAgents)
		if err != nil {
			return ServiceConfig{}, err
		}
		advisories = append(advisories, conversionAdvisories...)
	}

	rawTracker := extractSubMap(raw, "tracker")
	tracker, err := buildTrackerConfig(rawTracker, envKeys)
	if err != nil {
		return ServiceConfig{}, err
	}

	handoffEvidence, err := parseHandoffEvidencePolicy(rawTracker)
	if err != nil {
		return ServiceConfig{}, err
	}
	tracker.HandoffEvidence = handoffEvidence

	// The type check and the raw-empty check for handoff_state,
	// no_change_state, and in_progress_state already ran inside
	// buildTrackerConfig; only the post-resolution "resolved to empty"
	// check, which reads the resolved field, stays here.
	if rawVal, ok := rawTracker["handoff_state"]; ok && rawVal != nil && tracker.HandoffState == "" {
		return ServiceConfig{}, &ConfigError{
			Field:   "tracker.handoff_state",
			Message: "resolved to empty (check environment variable)",
		}
	}
	if err := ValidateHandoffState(tracker.HandoffState, tracker.ActiveStates, tracker.TerminalStates); err != nil {
		return ServiceConfig{}, err
	}

	if rawVal, ok := rawTracker["no_change_state"]; ok && rawVal != nil && tracker.NoChangeState == "" {
		return ServiceConfig{}, &ConfigError{
			Field:   "tracker.no_change_state",
			Message: "resolved to empty (check environment variable)",
		}
	}
	if err := validateNoChangeState(tracker.NoChangeState, tracker.HandoffState, tracker.TerminalStates); err != nil {
		return ServiceConfig{}, err
	}

	if rawVal, ok := rawTracker["in_progress_state"]; ok && rawVal != nil && tracker.InProgressState == "" {
		return ServiceConfig{}, &ConfigError{
			Field:   "tracker.in_progress_state",
			Message: "resolved to empty (check environment variable)",
		}
	}
	if err := ValidateInProgressState(tracker.InProgressState, tracker.ActiveStates, tracker.TerminalStates, tracker.HandoffState); err != nil {
		return ServiceConfig{}, err
	}

	// Validate tracker.comments fields: reject non-boolean types.
	if rawComments, ok := rawTracker["comments"]; ok && rawComments != nil {
		commentsMap, isMap := rawComments.(map[string]any)
		if !isMap {
			return ServiceConfig{}, &ConfigError{
				Field:   "tracker.comments",
				Message: fmt.Sprintf("expected map, got %T", rawComments),
			}
		}
		for _, key := range []string{"on_dispatch", "on_completion", "on_failure"} {
			if v, exists := commentsMap[key]; exists && v != nil {
				if _, isBool := v.(bool); !isBool {
					return ServiceConfig{}, &ConfigError{
						Field:   "tracker.comments." + key,
						Message: fmt.Sprintf("expected bool, got %T", v),
					}
				}
			}
		}
	}

	polling, err := buildPollingConfig(extractSubMap(raw, "polling"))
	if err != nil {
		return ServiceConfig{}, err
	}

	workspace, err := buildWorkspaceConfig(extractSubMap(raw, "workspace"), envKeys)
	if err != nil {
		return ServiceConfig{}, err
	}

	hooks, err := buildHooksConfig(extractSubMap(raw, "hooks"))
	if err != nil {
		return ServiceConfig{}, err
	}

	agent, err := buildAgentConfig(extractSubMap(raw, "agent"))
	if err != nil {
		return ServiceConfig{}, err
	}

	dbPath, err := buildDBPath(raw, envKeys)
	if err != nil {
		return ServiceConfig{}, err
	}

	selfReview, err := buildSelfReviewConfig(extractSubMap(raw, "self_review"))
	if err != nil {
		return ServiceConfig{}, err
	}

	commentFeed, err := buildCommentFeedConfig(raw)
	if err != nil {
		return ServiceConfig{}, err
	}

	reactions, err := buildReactionsConfig(extractSubMap(raw, "reactions"))
	if err != nil {
		return ServiceConfig{}, err
	}

	var ciFeedback CIFeedbackConfig
	if ciReaction, ok := reactions["ci_failure"]; ok {
		ciFeedback, err = populateCIFeedbackFromReactions(ciReaction)
		if err != nil {
			return ServiceConfig{}, err
		}
		advisories = append(advisories, holdSettingAdvisories(ciReaction)...)
		delete(reactions, "ci_failure")
	}
	if ciFeedback.HoldHandoff && tracker.HandoffState == "" {
		return ServiceConfig{}, &ConfigError{
			Field:   "tracker.handoff_state",
			Message: "tracker.handoff_state is required when reactions.ci_failure.hold_handoff is true",
		}
	}

	labelCommands, labelCommandsAdvisory, err := buildLabelCommandsConfig(extractSubMap(extractSubMap(raw, "reactions"), "label_commands"))
	if err != nil {
		return ServiceConfig{}, err
	}
	if labelCommandsAdvisory != nil {
		advisories = append(advisories, *labelCommandsAdvisory)
	}

	notifications, err := buildNotificationsConfig(raw)
	if err != nil {
		return ServiceConfig{}, err
	}
	if err := validateTrackerCommentEntries(notifications, tracker); err != nil {
		return ServiceConfig{}, err
	}

	registerConfigSecrets(tracker, reactions, notifications, extensions, raw)

	cfg := ServiceConfig{
		Tracker:                 tracker,
		Polling:                 polling,
		Workspace:               workspace,
		Hooks:                   hooks,
		Agent:                   agent,
		CIFeedback:              ciFeedback,
		SelfReview:              selfReview,
		CommentFeed:             commentFeed,
		Reactions:               reactions,
		LabelCommands:           labelCommands,
		DBPath:                  dbPath,
		extensions:              extensions,
		extensionsPreResolution: preResolution,
		Notifications:           notifications,
		conversions:             conversions,
		envSet:                  envKeys,
	}
	cfg.AddAdvisories(advisories...)
	return cfg, nil
}

// registerConfigSecrets registers every resolved credential a
// [ServiceConfig] load carries with [internal/redact], so a log record,
// a stored row, or a runtime-derived text can mask it later. Call it
// once every value has its final, environment-resolved form.
func registerConfigSecrets(tracker TrackerConfig, reactions map[string]ReactionConfig, notifications NotificationsConfig, extensions, raw map[string]any) {
	redact.Add("tracker.api_key", tracker.APIKey)
	redact.AddURLCredentials("tracker.endpoint", tracker.Endpoint)

	for kind, reaction := range reactions {
		if len(reaction.Extra) == 0 {
			continue
		}
		registerCredentialLeaves(fmt.Sprintf("reactions.%s.extra", kind), reaction.Extra, false)
	}

	for i, backend := range notifications.Backends {
		if len(backend.Config) == 0 {
			continue
		}
		registerCredentialLeaves(fmt.Sprintf("notifications[%d]", i), backend.Config, true)
	}

	registerCredentialLeaves("", extensions, false)

	for i, rule := range dispatchRuleMaps(raw) {
		registerCredentialLeaves(fmt.Sprintf("dispatch.rules[%d]", i), ruleSettingsKeys(rule), false)
	}
}

// registerCredentialLeaves walks m at any depth, registering each
// string leaf, and each string held directly in a list, under its own
// key through [redact.AddNamed]. When registerURLsWhole holds, a
// string leaf carrying "://" is also registered whole through
// [redact.Add], because a notification endpoint grants access to
// whoever holds it. An empty source names each leaf by its key path
// from m alone.
func registerCredentialLeaves(source string, m map[string]any, registerURLsWhole bool) {
	for key, v := range m {
		path := key
		if source != "" {
			path = source + "." + key
		}
		switch value := v.(type) {
		case string:
			registerCredentialString(path, key, value, registerURLsWhole)
		case map[string]any:
			registerCredentialLeaves(path, value, registerURLsWhole)
		case []any:
			for _, elem := range value {
				if s, ok := elem.(string); ok {
					registerCredentialString(path, key, s, registerURLsWhole)
				}
			}
		}
	}
}

func registerCredentialString(path, key, value string, registerURLsWhole bool) {
	redact.AddNamed(path, key, value)
	if registerURLsWhole && strings.Contains(value, "://") {
		redact.Add(path, value)
	}
}

func buildTrackerConfig(m map[string]any, envKeys map[string]bool) (TrackerConfig, error) {
	commentsMap := extractSubMap(m, "comments")

	endpoint, fault := typeutil.StringField(m, "endpoint")
	if fault != nil {
		return TrackerConfig{}, &ConfigError{Field: "tracker.endpoint", Message: fault.Reason()}
	}
	if !envKeys["tracker.endpoint"] {
		endpoint = resolveEnvRef(endpoint)
	}

	apiKey, fault := typeutil.StringField(m, "api_key")
	if fault != nil {
		return TrackerConfig{}, &ConfigError{Field: "tracker.api_key", Message: fault.Reason()}
	}
	if !envKeys["tracker.api_key"] {
		apiKey = resolveEnv(apiKey)
	}

	project, fault := typeutil.StringField(m, "project")
	if fault != nil {
		return TrackerConfig{}, &ConfigError{Field: "tracker.project", Message: fault.Reason()}
	}
	if !envKeys["tracker.project"] {
		project = resolveEnvRef(project)
	}

	queryFilter, fault := typeutil.StringField(m, "query_filter")
	if fault != nil {
		return TrackerConfig{}, &ConfigError{Field: "tracker.query_filter", Message: fault.Reason()}
	}
	if !envKeys["tracker.query_filter"] {
		queryFilter = resolveEnvRef(queryFilter)
	}

	handoffState, fault := typeutil.StringField(m, "handoff_state")
	if fault != nil {
		return TrackerConfig{}, &ConfigError{Field: "tracker.handoff_state", Message: fault.Reason()}
	}
	if rawVal, ok := m["handoff_state"]; ok && rawVal != nil && handoffState == "" {
		return TrackerConfig{}, &ConfigError{Field: "tracker.handoff_state", Message: "must not be empty"}
	}
	if !envKeys["tracker.handoff_state"] {
		handoffState = resolveEnvRef(handoffState)
	}

	noChangeState, fault := typeutil.StringField(m, "no_change_state")
	if fault != nil {
		return TrackerConfig{}, &ConfigError{Field: "tracker.no_change_state", Message: fault.Reason()}
	}
	if rawVal, ok := m["no_change_state"]; ok && rawVal != nil && noChangeState == "" {
		return TrackerConfig{}, &ConfigError{Field: "tracker.no_change_state", Message: "must not be empty"}
	}
	if !envKeys["tracker.no_change_state"] {
		noChangeState = resolveEnvRef(noChangeState)
	}

	inProgressState, fault := typeutil.StringField(m, "in_progress_state")
	if fault != nil {
		return TrackerConfig{}, &ConfigError{Field: "tracker.in_progress_state", Message: fault.Reason()}
	}
	if rawVal, ok := m["in_progress_state"]; ok && rawVal != nil && inProgressState == "" {
		return TrackerConfig{}, &ConfigError{Field: "tracker.in_progress_state", Message: "must not be empty"}
	}
	if !envKeys["tracker.in_progress_state"] {
		inProgressState = resolveEnvRef(inProgressState)
	}

	apiVersion, fault := typeutil.StringField(m, "api_version")
	if fault != nil {
		// A bare YAML integer (api_version: 2) is not a string; coerce a
		// whole-number value to its decimal form so a Server/DC config
		// written as api_version: 2 is not silently treated as absent
		// and defaulted to v3.
		if n, cerr := coerceInt(mapVal(m, "api_version")); cerr == nil {
			apiVersion = strconv.Itoa(n)
		} else {
			return TrackerConfig{}, &ConfigError{Field: "tracker.api_version", Message: fault.Reason()}
		}
	}
	if !envKeys["tracker.api_version"] {
		apiVersion = resolveEnvRef(apiVersion)
	}

	kind, fault := typeutil.StringField(m, "kind")
	if fault != nil {
		return TrackerConfig{}, &ConfigError{Field: "tracker.kind", Message: fault.Reason()}
	}

	return TrackerConfig{
		Kind:            kind,
		Endpoint:        endpoint,
		APIKey:          apiKey,
		Project:         project,
		ActiveStates:    extractStringSlice(mapVal(m, "active_states")),
		TerminalStates:  extractStringSlice(mapVal(m, "terminal_states")),
		QueryFilter:     queryFilter,
		IssueTypes:      extractStringSlice(mapVal(m, "issue_types")),
		HandoffState:    handoffState,
		NoChangeState:   noChangeState,
		InProgressState: inProgressState,
		APIVersion:      apiVersion,
		Comments: TrackerCommentsConfig{
			OnDispatch:   coerceBool(commentsMap, "on_dispatch"),
			OnCompletion: coerceBool(commentsMap, "on_completion"),
			OnFailure:    coerceBool(commentsMap, "on_failure"),
		},
	}, nil
}

func parseHandoffEvidencePolicy(m map[string]any) (HandoffEvidencePolicy, error) {
	raw, exists := m["handoff_evidence"]
	if !exists || raw == nil {
		return HandoffEvidenceObserved, nil
	}

	value, fault := typeutil.StringField(m, "handoff_evidence")
	if fault != nil {
		return "", &ConfigError{
			Field:   "tracker.handoff_evidence",
			Message: fault.Reason(),
		}
	}

	policy := HandoffEvidencePolicy(value)
	switch policy {
	case HandoffEvidenceObserved, HandoffEvidenceStrict, HandoffEvidenceOff:
		return policy, nil
	default:
		return "", &ConfigError{
			Field:   "tracker.handoff_evidence",
			Message: "must be one of observed, strict, or off",
		}
	}
}

func buildPollingConfig(m map[string]any) (PollingConfig, error) {
	intervalMS, err := coerceIntField(m, "interval_ms", "polling.interval_ms")
	if err != nil {
		return PollingConfig{}, err
	}
	if intervalMS == 0 {
		intervalMS = 30000
	}
	return PollingConfig{IntervalMS: intervalMS}, nil
}

func buildWorkspaceConfig(m map[string]any, envKeys map[string]bool) (WorkspaceConfig, error) {
	rootRaw := extractString(m, "root")
	root, err := ExpandPath(rootRaw, !envKeys["workspace.root"])
	if err != nil {
		return WorkspaceConfig{}, &ConfigError{
			Field:   "workspace.root",
			Message: err.Error(),
		}
	}
	if root == "" {
		root = filepath.Join(os.TempDir(), "sortie_workspaces")
	}

	retentionDays, err := coerceIntField(m, "retention_days", "workspace.retention_days")
	if err != nil {
		return WorkspaceConfig{}, err
	}
	if retentionDays < 0 {
		return WorkspaceConfig{}, &ConfigError{
			Field:   "workspace.retention_days",
			Message: "must not be negative",
		}
	}
	if retentionDays > 0 && retentionDays < WorkspaceRetentionMinDays {
		return WorkspaceConfig{}, &ConfigError{
			Field:   "workspace.retention_days",
			Message: "must be 0 to disable or at least 30 days",
		}
	}

	return WorkspaceConfig{Root: root, RetentionDays: retentionDays}, nil
}

func buildHooksConfig(m map[string]any) (HooksConfig, error) {
	timeoutMS, err := coerceIntFieldSafe(m, "timeout_ms")
	if err != nil && errors.Is(err, ErrIntegerOutOfRange) {
		return HooksConfig{}, &ConfigError{
			Field:   "hooks.timeout_ms",
			Message: ErrIntegerOutOfRange.Error(),
		}
	}
	if err != nil || timeoutMS <= 0 {
		timeoutMS = 60000
	}
	return HooksConfig{
		AfterCreate:  extractString(m, "after_create"),
		BeforeRun:    extractString(m, "before_run"),
		AfterRun:     extractString(m, "after_run"),
		BeforeRemove: extractString(m, "before_remove"),
		TimeoutMS:    timeoutMS,
	}, nil
}

func buildDBPath(raw map[string]any, envKeys map[string]bool) (string, error) {
	v, exists := raw["db_path"]
	if !exists || v == nil {
		return "", nil
	}
	s, fault := typeutil.StringField(raw, "db_path")
	if fault != nil {
		return "", &ConfigError{
			Field:   "db_path",
			Message: fault.Reason(),
		}
	}
	// Explicit empty string (db_path: "") is equivalent to omitting
	// the field, and the caller applies its default path.
	if s == "" {
		return "", nil
	}
	expanded, err := ExpandPath(s, !envKeys["db_path"])
	if err != nil {
		return "", &ConfigError{
			Field:   "db_path",
			Message: err.Error(),
		}
	}
	if expanded == "" {
		return "", &ConfigError{
			Field:   "db_path",
			Message: "resolved to empty (check environment variable)",
		}
	}
	return expanded, nil
}

// builtinAgentKind is the agent kind a configuration without
// agent.kind runs.
const builtinAgentKind = "claude-code"

// parseAgentCommand reads a raw agent.command value: absent or null
// yields the zero command, a string yields its string form, and a list
// of strings yields its list form. It returns a [*ConfigError] for any
// other value, an empty list, a non-string or empty element, and a
// whitespace-only element zero.
func parseAgentCommand(v any) (domain.AgentCommand, error) {
	switch typed := v.(type) {
	case nil:
		return domain.AgentCommand{}, nil
	case string:
		return domain.AgentCommand{Line: typed}, nil
	case []any:
		return parseAgentCommandList(typed)
	default:
		return domain.AgentCommand{}, &ConfigError{
			Field:   "agent.command",
			Message: "expected string or list, got " + typeutil.DescribeYAMLType(v),
		}
	}
}

func parseAgentCommandList(list []any) (domain.AgentCommand, error) {
	if len(list) == 0 {
		return domain.AgentCommand{}, &ConfigError{Field: "agent.command", Message: "must not be an empty list"}
	}
	argv := make([]string, len(list))
	for i, elem := range list {
		field := fmt.Sprintf("agent.command[%d]", i)
		s, ok := elem.(string)
		if !ok {
			return domain.AgentCommand{}, &ConfigError{
				Field:   field,
				Message: "expected string, got " + typeutil.DescribeYAMLType(elem),
			}
		}
		if s == "" || (i == 0 && strings.TrimSpace(s) == "") {
			return domain.AgentCommand{}, &ConfigError{Field: field, Message: "must not be empty"}
		}
		argv[i] = s
	}
	return domain.AgentCommand{Argv: argv}, nil
}

func buildAgentConfig(m map[string]any) (AgentConfig, error) {
	kind, fault := typeutil.StringField(m, "kind")
	if fault != nil {
		return AgentConfig{}, &ConfigError{Field: "agent.kind", Message: fault.Reason()}
	}
	if kind == "" {
		kind = builtinAgentKind
	}

	command, err := parseAgentCommand(m["command"])
	if err != nil {
		return AgentConfig{}, err
	}

	turnTimeoutMS := 3600000
	if v, exists := m["turn_timeout_ms"]; exists && v != nil {
		parsed, err := coerceInt(v)
		if err != nil {
			return AgentConfig{}, &ConfigError{
				Field:   "agent.turn_timeout_ms",
				Message: integerFaultMessage(err, fmt.Sprintf("invalid integer value: %v", v)),
			}
		}
		turnTimeoutMS = parsed
	}
	if turnTimeoutMS <= 0 {
		return AgentConfig{}, &ConfigError{
			Field:   "agent.turn_timeout_ms",
			Message: "must be greater than 0",
		}
	}

	readTimeoutMS, err := coerceIntField(m, "read_timeout_ms", "agent.read_timeout_ms")
	if err != nil {
		return AgentConfig{}, err
	}
	if readTimeoutMS == 0 {
		readTimeoutMS = 5000
	}

	// stall_timeout_ms: zero is a valid sentinel that disables stall
	// detection. Only default when the key is absent from the map.
	stallTimeoutMS := 300000
	if v, exists := m["stall_timeout_ms"]; exists && v != nil {
		parsed, err := coerceInt(v)
		if err != nil {
			return AgentConfig{}, &ConfigError{
				Field:   "agent.stall_timeout_ms",
				Message: integerFaultMessage(err, fmt.Sprintf("invalid integer value: %v", v)),
			}
		}
		stallTimeoutMS = parsed
	}

	stopGraceMS := 5000
	if v, exists := m["stop_grace_ms"]; exists && v != nil {
		parsed, err := coerceInt(v)
		if err != nil {
			return AgentConfig{}, &ConfigError{
				Field:   "agent.stop_grace_ms",
				Message: integerFaultMessage(err, fmt.Sprintf("invalid integer value: %v", v)),
			}
		}
		stopGraceMS = parsed
	}
	if stopGraceMS <= 0 {
		return AgentConfig{}, &ConfigError{
			Field:   "agent.stop_grace_ms",
			Message: "must be greater than 0",
		}
	}
	if int64(stopGraceMS) > MaxDurationMS {
		return AgentConfig{}, &ConfigError{
			Field:   "agent.stop_grace_ms",
			Message: fmt.Sprintf("must not exceed %d (about 292 years), got %d", MaxDurationMS, stopGraceMS),
		}
	}

	maxConcurrent, err := coerceIntField(m, "max_concurrent_agents", "agent.max_concurrent_agents")
	if err != nil {
		return AgentConfig{}, err
	}
	if maxConcurrent == 0 {
		maxConcurrent = 10
	}

	maxTurns, err := coerceIntField(m, "max_turns", "agent.max_turns")
	if err != nil {
		return AgentConfig{}, err
	}
	if maxTurns == 0 {
		maxTurns = 20
	}

	maxRetryBackoff, err := coerceIntField(m, "max_retry_backoff_ms", "agent.max_retry_backoff_ms")
	if err != nil {
		return AgentConfig{}, err
	}
	if maxRetryBackoff == 0 {
		maxRetryBackoff = 300000
	}

	byState, err := normalizeByStateMap(mapVal(m, "max_concurrent_agents_by_state"))
	if err != nil {
		return AgentConfig{}, err
	}

	maxSessions, err := coerceIntField(m, "max_sessions", "agent.max_sessions")
	if err != nil {
		return AgentConfig{}, err
	}
	if maxSessions < 0 {
		return AgentConfig{}, &ConfigError{
			Field:   "agent.max_sessions",
			Message: "must be non-negative",
		}
	}

	maxTokens, err := coerceIntField(m, "max_tokens", "agent.max_tokens")
	if err != nil {
		return AgentConfig{}, err
	}
	if maxTokens < 0 {
		return AgentConfig{}, &ConfigError{
			Field:   "agent.max_tokens",
			Message: "must be non-negative",
		}
	}

	maxCostUSD, err := coerceFloatField(m, "max_cost_usd", "agent.max_cost_usd")
	if err != nil {
		return AgentConfig{}, err
	}
	if math.IsNaN(maxCostUSD) || math.IsInf(maxCostUSD, 0) {
		return AgentConfig{}, &ConfigError{
			Field:   "agent.max_cost_usd",
			Message: "must be a finite number",
		}
	}
	if maxCostUSD < 0 {
		return AgentConfig{}, &ConfigError{
			Field:   "agent.max_cost_usd",
			Message: "must be non-negative",
		}
	}

	maxDailyCostUSD, err := coerceNonNegativeFiniteFloat(m, "max_daily_cost_usd", "agent.max_daily_cost_usd")
	if err != nil {
		return AgentConfig{}, err
	}

	maxWeeklyCostUSD, err := coerceNonNegativeFiniteFloat(m, "max_weekly_cost_usd", "agent.max_weekly_cost_usd")
	if err != nil {
		return AgentConfig{}, err
	}

	maxMonthlyCostUSD, err := coerceNonNegativeFiniteFloat(m, "max_monthly_cost_usd", "agent.max_monthly_cost_usd")
	if err != nil {
		return AgentConfig{}, err
	}

	tokenWarningPercent, err := coerceIntField(m, "token_warning_percent", "agent.token_warning_percent")
	if err != nil {
		return AgentConfig{}, err
	}
	if tokenWarningPercent < 0 || tokenWarningPercent > 99 {
		return AgentConfig{}, &ConfigError{
			Field:   "agent.token_warning_percent",
			Message: "must be between 0 and 99",
		}
	}

	// max_consecutive_absences: unlike max_sessions and max_tokens, 0
	// is rejected rather than read as unlimited, so a presence test
	// is required to tell an absent key (which defaults to 3) apart
	// from an explicit 0 (which is rejected).
	maxConsecutiveAbsences := 3
	if v, exists := m["max_consecutive_absences"]; exists && v != nil {
		parsed, err := coerceInt(v)
		if err != nil {
			return AgentConfig{}, &ConfigError{
				Field:   "agent.max_consecutive_absences",
				Message: integerFaultMessage(err, fmt.Sprintf("invalid integer value: %v", v)),
			}
		}
		maxConsecutiveAbsences = parsed
	}
	if maxConsecutiveAbsences <= 0 {
		return AgentConfig{}, &ConfigError{
			Field:   "agent.max_consecutive_absences",
			Message: "must be greater than 0",
		}
	}

	return AgentConfig{
		Kind:                   kind,
		Command:                command.Line,
		CommandArgv:            command.Argv,
		TurnTimeoutMS:          turnTimeoutMS,
		ReadTimeoutMS:          readTimeoutMS,
		StallTimeoutMS:         stallTimeoutMS,
		StopGraceMS:            stopGraceMS,
		MaxConcurrentAgents:    maxConcurrent,
		MaxTurns:               maxTurns,
		MaxRetryBackoffMS:      maxRetryBackoff,
		MaxConcurrentByState:   byState,
		MaxSessions:            maxSessions,
		MaxTokens:              maxTokens,
		MaxCostUSD:             maxCostUSD,
		MaxDailyCostUSD:        maxDailyCostUSD,
		MaxWeeklyCostUSD:       maxWeeklyCostUSD,
		MaxMonthlyCostUSD:      maxMonthlyCostUSD,
		TokenWarningPercent:    tokenWarningPercent,
		MaxConsecutiveAbsences: maxConsecutiveAbsences,
	}, nil
}

// ciWatchWindowDefaultMS is the default value of
// CIFeedbackConfig.WatchWindowMS: twenty-four hours, the smallest window
// covering a reviewer who returns the next working day and pushes a
// fixup.
const ciWatchWindowDefaultMS = 86400000

const ciHoldTimeoutDefaultMS = 2 * 60 * 60 * 1000

// populateCIFeedbackFromReactions converts a ReactionConfig for the
// "ci_failure" reaction kind into a CIFeedbackConfig. Provider maps to
// Kind, MaxRetries/Escalation/EscalationLabel pass through directly,
// and MaxLogLines is read from Extra["max_log_lines"] with a default
// of 50. An empty Provider returns a zero CIFeedbackConfig (CI disabled).
func populateCIFeedbackFromReactions(rc ReactionConfig) (CIFeedbackConfig, error) {
	if rc.Provider == "" {
		return CIFeedbackConfig{}, nil
	}

	maxLogLines := 50
	if raw, ok := rc.Extra["max_log_lines"]; ok && raw != nil {
		parsed, err := coerceInt(raw)
		if err != nil {
			return CIFeedbackConfig{}, &ConfigError{
				Field:   "reactions.ci_failure.max_log_lines",
				Message: integerFaultMessage(err, fmt.Sprintf("invalid integer value: %v", raw)),
			}
		}
		maxLogLines = parsed
	}
	if maxLogLines < 0 {
		return CIFeedbackConfig{}, &ConfigError{
			Field:   "reactions.ci_failure.max_log_lines",
			Message: "must be non-negative",
		}
	}

	watchWindowMS := ciWatchWindowDefaultMS
	if raw, ok := rc.Extra["watch_window_ms"]; ok && raw != nil {
		parsed, err := coerceInt(raw)
		if err != nil {
			return CIFeedbackConfig{}, &ConfigError{
				Field:   "reactions.ci_failure.watch_window_ms",
				Message: integerFaultMessage(err, fmt.Sprintf("invalid integer value: %v", raw)),
			}
		}
		watchWindowMS = parsed
	}
	if err := ValidateWatchWindowMS(watchWindowMS); err != nil {
		return CIFeedbackConfig{}, &ConfigError{
			Field:   "reactions.ci_failure.watch_window_ms",
			Message: err.Error(),
		}
	}

	holdHandoff := false
	if raw, ok := rc.Extra["hold_handoff"]; ok && raw != nil {
		parsed, isBool := raw.(bool)
		if !isBool {
			return CIFeedbackConfig{}, &ConfigError{
				Field:   "reactions.ci_failure.hold_handoff",
				Message: fmt.Sprintf("expected bool, got %T", raw),
			}
		}
		holdHandoff = parsed
	}

	holdTimeoutMS, err := parseHoldTimeoutMS(rc.Extra["hold_timeout_ms"])
	if err != nil {
		return CIFeedbackConfig{}, err
	}

	ignoreChecks, err := parseIgnoreChecks(rc.Extra["ignore_checks"])
	if err != nil {
		return CIFeedbackConfig{}, err
	}

	return CIFeedbackConfig{
		Kind:            rc.Provider,
		MaxRetries:      rc.MaxRetries,
		MaxLogLines:     maxLogLines,
		Escalation:      rc.Escalation,
		EscalationLabel: rc.EscalationLabel,
		WatchWindowMS:   watchWindowMS,
		HoldHandoff:     holdHandoff,
		HoldTimeoutMS:   holdTimeoutMS,
		IgnoreChecks:    ignoreChecks,
		Triage:          rc.Triage,
	}, nil
}

func parseHoldTimeoutMS(raw any) (int, error) {
	if raw == nil {
		return ciHoldTimeoutDefaultMS, nil
	}
	const field = "reactions.ci_failure.hold_timeout_ms"
	parsed, err := coerceInt(raw)
	if err != nil {
		return 0, &ConfigError{
			Field:   field,
			Message: integerFaultMessage(err, fmt.Sprintf("invalid integer value: %v", raw)),
		}
	}
	if parsed < 1 || int64(parsed) > MaxDurationMS {
		return 0, &ConfigError{
			Field:   field,
			Message: fmt.Sprintf("must be between 1 and %d, got %d", MaxDurationMS, parsed),
		}
	}
	return parsed, nil
}

func parseIgnoreChecks(raw any) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	const field = "reactions.ci_failure.ignore_checks"
	list, ok := raw.([]any)
	if !ok {
		return nil, &ConfigError{Field: field, Message: fmt.Sprintf("expected list of strings, got %T", raw)}
	}
	names := make([]string, 0, len(list))
	for i, elem := range list {
		name, isString := elem.(string)
		if !isString || strings.TrimSpace(name) == "" {
			return nil, &ConfigError{
				Field:   fmt.Sprintf("%s[%d]", field, i),
				Message: "must be a non-blank string",
			}
		}
		names = append(names, name)
	}
	return names, nil
}

// Advisories, unlike front matter warnings, also reach startup and reload.
func holdSettingAdvisories(rc ReactionConfig) []Advisory {
	switch holdHandoff, _ := rc.Extra["hold_handoff"].(bool); {
	case holdHandoff && rc.Provider == "":
		return []Advisory{ineffectiveSettingAdvisory(
			"reactions.ci_failure.hold_handoff", "has no effect without reactions.ci_failure.provider")}
	case !holdHandoff && rc.Extra["hold_timeout_ms"] != nil:
		return []Advisory{ineffectiveSettingAdvisory(
			"reactions.ci_failure.hold_timeout_ms", "has no effect unless reactions.ci_failure.hold_handoff is true")}
	}
	return nil
}

func ineffectiveSettingAdvisory(field, reason string) Advisory {
	return Advisory{
		Check:   "ineffective_setting",
		Text:    field + ": " + reason,
		Message: "setting has no effect",
		Attrs:   []slog.Attr{slog.String("field", field), slog.String("reason", reason)},
	}
}

func buildSelfReviewConfig(m map[string]any) (SelfReviewConfig, error) {
	if len(m) == 0 {
		return SelfReviewConfig{
			MaxIterations:         3,
			VerificationTimeoutMS: 120000,
			MaxDiffBytes:          102400,
			Reviewer:              "same",
		}, nil
	}

	enabled := coerceBool(m, "enabled")

	// When self_review is disabled, return defaults without validating
	// other fields so operators are not surprised by config errors for
	// a feature they opted out of.
	if !enabled {
		return SelfReviewConfig{
			MaxIterations:         3,
			VerificationTimeoutMS: 120000,
			MaxDiffBytes:          102400,
			Reviewer:              "same",
		}, nil
	}

	maxIter := 3
	if v, exists := m["max_iterations"]; exists && v != nil {
		parsed, err := coerceInt(v)
		if err != nil {
			return SelfReviewConfig{}, &ConfigError{
				Field:   "self_review.max_iterations",
				Message: integerFaultMessage(err, fmt.Sprintf("invalid integer value: %v", v)),
			}
		}
		maxIter = parsed
	}
	if maxIter < 1 || maxIter > 10 {
		return SelfReviewConfig{}, &ConfigError{
			Field:   "self_review.max_iterations",
			Message: "must be between 1 and 10",
		}
	}

	verificationCommands := extractStringSlice(mapVal(m, "verification_commands"))

	if enabled && len(verificationCommands) == 0 {
		return SelfReviewConfig{}, &ConfigError{
			Field:   "self_review.verification_commands",
			Message: "required when self_review is enabled",
		}
	}

	timeoutMS := 120000
	if v, exists := m["verification_timeout_ms"]; exists && v != nil {
		parsed, err := coerceInt(v)
		if err != nil {
			return SelfReviewConfig{}, &ConfigError{
				Field:   "self_review.verification_timeout_ms",
				Message: integerFaultMessage(err, fmt.Sprintf("invalid integer value: %v", v)),
			}
		}
		timeoutMS = parsed
	}
	if timeoutMS <= 0 {
		return SelfReviewConfig{}, &ConfigError{
			Field:   "self_review.verification_timeout_ms",
			Message: "must be greater than 0",
		}
	}

	maxDiffBytes := 102400
	if v, exists := m["max_diff_bytes"]; exists && v != nil {
		parsed, err := coerceInt(v)
		if err != nil {
			return SelfReviewConfig{}, &ConfigError{
				Field:   "self_review.max_diff_bytes",
				Message: integerFaultMessage(err, fmt.Sprintf("invalid integer value: %v", v)),
			}
		}
		maxDiffBytes = parsed
	}
	if maxDiffBytes <= 0 {
		return SelfReviewConfig{}, &ConfigError{
			Field:   "self_review.max_diff_bytes",
			Message: "must be greater than 0",
		}
	}

	reviewer := "same"
	if v := extractString(m, "reviewer"); v != "" {
		reviewer = v
	}
	if reviewer != "same" {
		return SelfReviewConfig{}, &ConfigError{
			Field:   "self_review.reviewer",
			Message: "only \"same\" is supported",
		}
	}

	return SelfReviewConfig{
		Enabled:               enabled,
		MaxIterations:         maxIter,
		VerificationCommands:  verificationCommands,
		VerificationTimeoutMS: timeoutMS,
		MaxDiffBytes:          maxDiffBytes,
		Reviewer:              reviewer,
	}, nil
}

// buildCommentFeedConfig reads the comment_feed block from the raw top-level
// map rather than from [extractSubMap], which hides a present value that is
// not a map. Every key is validated even when the feed is disabled, so
// `sortie validate` checks the block offline.
func buildCommentFeedConfig(raw map[string]any) (CommentFeedConfig, error) {
	cfg := CommentFeedConfig{Enabled: true, Authors: CommentFeedAuthorsMembers}

	block, exists := raw["comment_feed"]
	if !exists || block == nil {
		return cfg, nil
	}
	m, ok := block.(map[string]any)
	if !ok {
		return CommentFeedConfig{}, &ConfigError{
			Field:   "comment_feed",
			Message: "must be a map, got " + describeExtensionValue(block),
		}
	}

	if v, exists := m["enabled"]; exists && v != nil {
		enabled, ok := v.(bool)
		if !ok {
			return CommentFeedConfig{}, &ConfigError{
				Field:   "comment_feed.enabled",
				Message: "must be a boolean, got " + describeExtensionValue(v),
			}
		}
		cfg.Enabled = enabled
	}

	authors, fault := typeutil.StringField(m, "authors")
	if fault != nil {
		return CommentFeedConfig{}, &ConfigError{Field: "comment_feed.authors", Message: fault.Reason()}
	}
	if v := m["authors"]; v != nil {
		switch CommentFeedAuthors(authors) {
		case CommentFeedAuthorsMembers, CommentFeedAuthorsAll:
			cfg.Authors = CommentFeedAuthors(authors)
		default:
			return CommentFeedConfig{}, &ConfigError{
				Field:   "comment_feed.authors",
				Message: "must be \"members\" or \"all\"",
			}
		}
	}

	var err error
	if cfg.IncludeAuthors, err = commentFeedAuthorList(m, "include_authors"); err != nil {
		return CommentFeedConfig{}, err
	}
	if cfg.ExcludeAuthors, err = commentFeedAuthorList(m, "exclude_authors"); err != nil {
		return CommentFeedConfig{}, err
	}
	return cfg, nil
}

func commentFeedAuthorList(m map[string]any, key string) ([]string, error) {
	field := "comment_feed." + key
	v, exists := m[key]
	if !exists || v == nil {
		return nil, nil
	}
	items, ok := v.([]any)
	if !ok {
		return nil, &ConfigError{Field: field, Message: "must be a list of non-empty strings, got " + describeExtensionValue(v)}
	}
	authors := make([]string, 0, len(items))
	for _, item := range items {
		author, ok := item.(string)
		if !ok || author == "" {
			return nil, &ConfigError{Field: field, Message: "must be a list of non-empty strings"}
		}
		authors = append(authors, author)
	}
	return authors, nil
}

// ValidateHandoffState reports a [*ConfigError] when handoffState
// collides with an active or terminal state. Comparison is
// case-insensitive and an empty handoffState is always valid.
//
// The caller supplies the state lists, which may be the values written
// in the front matter or the effective lists after tracker adapter
// defaults apply.
func ValidateHandoffState(handoffState string, activeStates, terminalStates []string) error {
	if handoffState == "" {
		return nil
	}
	lower := strings.ToLower(handoffState)
	for _, s := range activeStates {
		if strings.ToLower(s) == lower {
			return &ConfigError{
				Field:   "tracker.handoff_state",
				Message: fmt.Sprintf("%q collides with active state %q", handoffState, s),
			}
		}
	}
	for _, s := range terminalStates {
		if strings.ToLower(s) == lower {
			return &ConfigError{
				Field:   "tracker.handoff_state",
				Message: fmt.Sprintf("%q collides with terminal state %q", handoffState, s),
			}
		}
	}
	return nil
}

// ValidateInProgressState reports a [*ConfigError] when inProgressState
// collides with a terminal state, is absent from the active states, or
// equals handoffState. Comparison is case-insensitive and an empty
// inProgressState is always valid.
//
// The caller supplies the state lists, which may be the values written
// in the front matter or the effective lists after tracker adapter
// defaults apply.
func ValidateInProgressState(inProgressState string, activeStates, terminalStates []string, handoffState string) error {
	if inProgressState == "" {
		return nil
	}
	lower := strings.ToLower(inProgressState)
	for _, s := range terminalStates {
		if strings.ToLower(s) == lower {
			return &ConfigError{
				Field:   "tracker.in_progress_state",
				Message: fmt.Sprintf("%q collides with terminal state %q", inProgressState, s),
			}
		}
	}
	isActive := false
	for _, s := range activeStates {
		if strings.ToLower(s) == lower {
			isActive = true
			break
		}
	}
	if !isActive {
		return &ConfigError{
			Field:   "tracker.in_progress_state",
			Message: fmt.Sprintf("%q is not in active_states; reconciliation would immediately cancel the worker", inProgressState),
		}
	}
	if handoffState != "" && strings.ToLower(handoffState) == lower {
		return &ConfigError{
			Field:   "tracker.in_progress_state",
			Message: fmt.Sprintf("%q collides with handoff_state %q", inProgressState, handoffState),
		}
	}
	return nil
}

// validateNoChangeState reports a [*ConfigError] when a non-empty
// noChangeState requires an unset handoffState, or names a value that is
// neither handoffState nor a member of terminalStates. Comparison against
// handoffState and terminalStates is case-insensitive, and terminalStates
// is the list exactly as written in front matter, with no adapter default
// applied. An empty noChangeState is always valid.
func validateNoChangeState(noChangeState, handoffState string, terminalStates []string) error {
	if noChangeState == "" {
		return nil
	}
	if handoffState == "" {
		return &ConfigError{
			Field:   "tracker.no_change_state",
			Message: "requires tracker.handoff_state; a declared run performs no transition where no handoff path applies",
		}
	}
	lower := strings.ToLower(noChangeState)
	if lower == strings.ToLower(handoffState) {
		return nil
	}
	for _, s := range terminalStates {
		if strings.ToLower(s) == lower {
			return nil
		}
	}
	return &ConfigError{
		Field:   "tracker.no_change_state",
		Message: fmt.Sprintf("%q must equal tracker.handoff_state or name a member of tracker.terminal_states", noChangeState),
	}
}

// resolveExtensionEnvRefs walks the extensions subtree and resolves
// $VAR references on every string leaf using [os.ExpandEnv]. Nested
// map[string]any and []any values are traversed; non-string leaves are
// returned unchanged. The function mutates the input map in place.
//
// The returned map captures the pre-resolution literal value for every
// leaf whose value contained at least one $ reference, keyed by the
// dotted-and-indexed field path starting at the extension-block key.
// Literals without a $ reference are not recorded. The walker is safe
// to call with a nil map and returns a nil snapshot in that case.
func resolveExtensionEnvRefs(extensions map[string]any) map[string]string {
	if extensions == nil {
		return nil
	}
	var snapshot map[string]string
	for k, v := range extensions {
		extensions[k] = resolveExtensionEnvValue(k, v, &snapshot)
	}
	return snapshot
}

type heldSetting struct {
	block map[string]any
	key   string
	value any
}

// heldSettings keeps values that load as written out of the $VAR resolution walkers.
type heldSettings []heldSetting

// hold takes out of each kind block in blocks the keys lookup lists for
// that kind. A nil lookup holds nothing.
func (h *heldSettings) hold(blocks map[string]any, lookup LiteralSettingsLookup) {
	if lookup == nil {
		return
	}
	for kind, value := range blocks {
		block, ok := value.(map[string]any)
		if !ok {
			continue
		}
		for _, key := range lookup(kind) {
			if held, present := block[key]; present {
				*h = append(*h, heldSetting{block: block, key: key, value: held})
				delete(block, key)
			}
		}
	}
}

func (h heldSettings) restore() {
	for _, held := range h {
		held.block[held.key] = held.value
	}
}

// dispatchRuleMaps returns the dispatch.rules elements of raw, a nil map
// for an element that is not a mapping.
func dispatchRuleMaps(raw map[string]any) []map[string]any {
	dispatch, _ := raw["dispatch"].(map[string]any)
	sequence, _ := dispatch["rules"].([]any)
	if len(sequence) == 0 {
		return nil
	}
	rules := make([]map[string]any, len(sequence))
	for i, element := range sequence {
		rules[i], _ = element.(map[string]any)
	}
	return rules
}

// ruleSettingsKeys returns the entries of a rule map that are not the
// rule's own keys.
func ruleSettingsKeys(rule map[string]any) map[string]any {
	blocks := make(map[string]any, len(rule))
	for key, value := range rule {
		if !ruleKeyAllowed[key] {
			blocks[key] = value
		}
	}
	return blocks
}

// resolveRuleBlockEnvRefs resolves $VAR references in every rule settings
// block of raw in place, as [resolveExtensionEnvRefs] does for an
// extension section, recording each pre-resolution literal in snapshot
// under "dispatch.rules[<i>].<key>.<leaf path>".
func resolveRuleBlockEnvRefs(raw map[string]any, snapshot map[string]string) map[string]string {
	for i, rule := range dispatchRuleMaps(raw) {
		for key, value := range ruleSettingsKeys(rule) {
			rule[key] = resolveExtensionEnvValue(fmt.Sprintf("dispatch.rules[%d].%s", i, key), value, &snapshot)
		}
	}
	return snapshot
}

// resolveExtensionEnvValue recursively resolves $VAR references on
// string leaves under v. Maps and slices are mutated in place; non-
// string leaves are returned unchanged. Recorded entries are written
// into *snapshot using dotted (for nested maps) and bracketed (for
// slice elements) path notation.
//
// The type switch is exhaustive over the closed set of yaml.v3-decoded
// leaf types (string, map[string]any, []any, scalars, nil, time.Time).
// Every other Go type takes the default arm and round-trips unchanged
// without panic.
func resolveExtensionEnvValue(path string, v any, snapshot *map[string]string) any {
	switch typed := v.(type) {
	case string:
		if !strings.Contains(typed, "$") {
			return typed
		}
		if *snapshot == nil {
			*snapshot = make(map[string]string)
		}
		(*snapshot)[path] = typed
		return os.ExpandEnv(typed)
	case map[string]any:
		for k, child := range typed {
			typed[k] = resolveExtensionEnvValue(path+"."+k, child, snapshot)
		}
		return typed
	case []any:
		for i, child := range typed {
			typed[i] = resolveExtensionEnvValue(path+"["+strconv.Itoa(i)+"]", child, snapshot)
		}
		return typed
	default:
		return v
	}
}

func resolveEnv(s string) string {
	return os.ExpandEnv(s)
}

// resolveEnvRef performs targeted environment variable resolution: it
// expands the value only when the entire string is an env var reference
// ($VAR or ${VAR}). Mixed content such as URIs with embedded
// $-references is returned unchanged to avoid destructive rewriting.
func resolveEnvRef(s string) string {
	trimmed := strings.TrimSpace(s)
	if strings.HasPrefix(trimmed, "$") {
		return os.ExpandEnv(trimmed)
	}
	return s
}

// ExpandPath expands a leading "~" to the home directory and, when expandEnv
// is set, environment variable references in p. An empty p yields "".
func ExpandPath(p string, expandEnv bool) (string, error) {
	if p == "" {
		return "", nil
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("cannot expand ~: %w", err)
		}
		p = filepath.Join(home, p[1:])
	}
	if expandEnv {
		return os.ExpandEnv(p), nil
	}
	return p, nil
}

// coerceBool returns the boolean value for key in m. Returns false when
// the key is absent, the value is nil, or the value is not a bool type.
func coerceBool(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	v, ok := m[key]
	if !ok || v == nil {
		return false
	}
	b, ok := v.(bool)
	if !ok {
		return false
	}
	return b
}

// CoerceInt converts a decoded integer setting, or a string that spells one,
// to an int. Its error can repeat the input.
func CoerceInt(x any) (int, error) {
	return coerceInt(x)
}

func coerceInt(x any) (int, error) {
	switch v := x.(type) {
	case int:
		return v, nil
	case int32:
		return int(v), nil
	case int64:
		n, ok := IntFromNumber(v)
		if !ok {
			return 0, ErrIntegerOutOfRange
		}
		return n, nil
	case uint64:
		n, ok := IntFromNumber(v)
		if !ok {
			return 0, ErrIntegerOutOfRange
		}
		return n, nil
	case float64:
		if v != math.Trunc(v) {
			return 0, fmt.Errorf("fractional value %v", v)
		}
		n, ok := IntFromNumber(v)
		if !ok {
			return 0, ErrIntegerOutOfRange
		}
		return n, nil
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			if errors.Is(err, strconv.ErrRange) {
				return 0, ErrIntegerOutOfRange
			}
			return 0, err
		}
		return n, nil
	default:
		return 0, fmt.Errorf("unsupported type %T", x)
	}
}

// coerceIntField coerces a map value to int, returning a ConfigError on
// failure. Returns 0 when the key is absent or nil.
func coerceIntField(m map[string]any, key, field string) (int, error) {
	v, exists := m[key]
	if !exists || v == nil {
		return 0, nil
	}
	n, err := coerceInt(v)
	if err != nil {
		return 0, &ConfigError{
			Field:   field,
			Message: integerFaultMessage(err, fmt.Sprintf("invalid integer value: %v", v)),
		}
	}
	return n, nil
}

// coerceFloat converts a YAML integer, a float, or a string that
// [strconv.ParseFloat] accepts after trimming. It passes NaN and the
// infinities through for the caller to judge; a string that overflows
// float64 fails.
func coerceFloat(x any) (float64, error) {
	switch v := x.(type) {
	case int:
		return float64(v), nil
	case int32:
		return float64(v), nil
	case int64:
		return float64(v), nil
	case uint64:
		return float64(v), nil
	case float64:
		return v, nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return 0, fmt.Errorf("invalid number value: %v", x)
		}
		return f, nil
	default:
		return 0, fmt.Errorf("invalid number value: %v", x)
	}
}

// coerceFloatField coerces a map value to float64, returning a ConfigError
// on failure. Returns 0 when the key is absent or nil.
func coerceFloatField(m map[string]any, key, field string) (float64, error) {
	v, exists := m[key]
	if !exists || v == nil {
		return 0, nil
	}
	f, err := coerceFloat(v)
	if err != nil {
		return 0, &ConfigError{
			Field:   field,
			Message: err.Error(),
		}
	}
	return f, nil
}

// coerceNonNegativeFiniteFloat is coerceFloatField plus the finite and
// non-negative checks of a money ceiling.
func coerceNonNegativeFiniteFloat(m map[string]any, key, field string) (float64, error) {
	f, err := coerceFloatField(m, key, field)
	if err != nil {
		return 0, err
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, &ConfigError{Field: field, Message: "must be a finite number"}
	}
	if f < 0 {
		return 0, &ConfigError{Field: field, Message: "must be non-negative"}
	}
	return f, nil
}

// coerceIntFieldSafe is like coerceIntField but never returns a
// [*ConfigError] itself; it reports a coercion error as a plain error,
// leaving the disposition to the caller.
func coerceIntFieldSafe(m map[string]any, key string) (int, error) {
	v, exists := m[key]
	if !exists || v == nil {
		return 0, nil
	}
	return coerceInt(v)
}

func extractSubMap(raw map[string]any, key string) map[string]any {
	if raw == nil {
		return nil
	}
	v, ok := raw[key]
	if !ok {
		return nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	return m
}

// extractString reads a string field outside the adapter configuration
// population, silently coercing a wrong-typed value to "". Adapter
// configuration reads use [typeutil.StringField] instead, which reports
// a wrong-typed value rather than coercing it.
func extractString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return s
}

func requireStringField(m map[string]any, key, fieldPath string) (string, bool, error) {
	raw, exists := m[key]
	if !exists || raw == nil {
		return "", false, nil
	}
	s, fault := typeutil.StringField(m, key)
	if fault != nil {
		return "", false, &ConfigError{
			Field:   fieldPath,
			Message: fault.Reason(),
		}
	}
	return s, true, nil
}

func extractStringSlice(raw any) []string {
	if raw == nil {
		return nil
	}
	// yaml.v3 decodes lists as []any, not []string.
	slice, ok := raw.([]any)
	if !ok {
		return nil
	}
	strs := make([]string, 0, len(slice))
	for _, elem := range slice {
		if s, ok := elem.(string); ok {
			strs = append(strs, s)
		} else {
			strs = append(strs, fmt.Sprintf("%v", elem))
		}
	}
	return strs
}

func mapVal(m map[string]any, key string) any {
	if m == nil {
		return nil
	}
	return m[key]
}

// CommentFeedAuthors selects whose comments the comment feed delivers.
type CommentFeedAuthors string

const (
	// CommentFeedAuthorsMembers delivers comments from project members.
	CommentFeedAuthorsMembers CommentFeedAuthors = "members"
	// CommentFeedAuthorsAll delivers comments from every identified author.
	CommentFeedAuthorsAll CommentFeedAuthors = "all"
)

// CommentFeedConfig holds the issue comment feed configuration. Author
// entries match the comment author identity exactly and case-sensitively,
// and an entry in both lists is excluded.
type CommentFeedConfig struct {
	// Enabled activates the feed. Default true.
	Enabled bool

	// Authors is the author scope. Default [CommentFeedAuthorsMembers].
	Authors CommentFeedAuthors

	// IncludeAuthors lists identities delivered without a kind or access
	// check.
	IncludeAuthors []string

	// ExcludeAuthors lists identities never delivered.
	ExcludeAuthors []string
}

// SelfReviewConfig holds self-review loop configuration. When Enabled
// is false (the default), self-review is disabled and adds zero overhead.
type SelfReviewConfig struct {
	// Enabled activates the self-review loop. Default false.
	Enabled bool

	// MaxIterations is the hard cap on review iterations. Default 3.
	// Range [1, 10].
	MaxIterations int

	// VerificationCommands is the list of shell commands to run during
	// each review iteration. Required and non-empty when Enabled is true.
	VerificationCommands []string

	// VerificationTimeoutMS is the per-command timeout in milliseconds.
	// Default 120000 (2 minutes).
	VerificationTimeoutMS int

	// MaxDiffBytes is the maximum number of bytes to include in the diff
	// output sent to the agent. Default 102400 (100 KB).
	MaxDiffBytes int

	// Reviewer controls which agent runs the review turns.
	// "same" (default and only supported value): reuse the existing session.
	Reviewer string
}

// CIFeedbackConfig holds CI feedback provider selection and tuning.
type CIFeedbackConfig struct {
	// Kind identifies the CI status provider adapter (e.g. "github").
	// Empty string means CI feedback is disabled.
	Kind string

	// MaxRetries is the maximum number of CI-fix continuation dispatches
	// per issue before escalation. Default 2. Zero means no retries
	// (escalate immediately on first CI failure).
	MaxRetries int

	// MaxLogLines controls log excerpt fetching for failing CI checks.
	// Positive value: fetch up to N lines from the first failing check.
	// Zero: disable log fetching. The parsing layer resolves absent
	// YAML keys to the adapter default before storing; after parsing,
	// zero unambiguously means disabled.
	MaxLogLines int

	// Escalation controls what happens when max_retries is exceeded.
	// Valid values: "label" (default) adds a label to the issue,
	// "comment" (deprecated) posts a comment on the issue, and "none"
	// does neither, leaving the escalation event to its subscribers.
	Escalation string

	// EscalationLabel is the label applied when escalation is "label".
	// Default "needs-human".
	EscalationLabel string

	// WatchWindowMS bounds how long a pending CI reaction entry is kept
	// once its subject has settled. The age is measured from the last
	// recorded head rather than from the entry's creation, so an
	// actively worked pull request stays watched and only silence ages
	// it out. Default 86400000 (twenty-four hours). Zero removes the
	// clock bound. Must be non-negative and must not exceed
	// [MaxWatchWindowMS].
	WatchWindowMS int

	HoldHandoff bool

	// HoldTimeoutMS bounds one hold: 1 to [MaxDurationMS], default two hours.
	HoldTimeoutMS int

	// IgnoreChecks lists exact check names or status contexts CI feedback skips.
	IgnoreChecks []string

	// Triage is the parsed triage block for the ci_failure reaction,
	// copied verbatim from that kind's [ReactionConfig]. This field is
	// the parse target only: the orchestrator rebuilds CIFeedbackConfig
	// from the reloaded configuration on every tick, so the value the CI
	// reconcile pass reads is a copy frozen at construction rather than
	// this one.
	Triage ReactionTriageConfig
}

// ReactionConfig holds per-kind configuration for a single reaction type.
type ReactionConfig struct {
	// Provider identifies the external system adapter for this reaction
	// kind (e.g. "github-actions" for CI failure reactions). Empty string
	// means no provider is configured and the reaction is disabled for
	// provider-dependent kinds.
	Provider string

	// MaxRetries is the maximum number of fix continuation dispatches
	// per issue before escalation. Default: 2.
	MaxRetries int

	// Escalation controls what happens when MaxRetries is exceeded.
	// Valid values: "label" (default), "comment" (deprecated), "none".
	Escalation string

	// EscalationLabel is the label applied when Escalation is "label".
	// Default: "needs-human".
	EscalationLabel string

	// Extra holds kind-specific fields not covered by the common schema.
	Extra map[string]any

	// Triage is the parsed triage block. Zero when the block is absent.
	// Parsed for every reaction key so the validator can reject the
	// block on a kind that does not run it.
	Triage ReactionTriageConfig
}

// ReactionTriageConfig is the parsed reactions.<kind>.triage block. A
// zero value means the kind runs no triage command.
type ReactionTriageConfig struct {
	// Script is the shell script body executed before an agent
	// continuation is scheduled. Empty means triage is off.
	Script string

	// TimeoutMS bounds a single triage run. Default 60000.
	TimeoutMS int
}

// Enabled reports whether a triage command is configured.
func (c ReactionTriageConfig) Enabled() bool {
	return strings.TrimSpace(c.Script) != ""
}

// TriageSupportedReactionKeys is the one home for the set of reactions
// keys that may carry a triage block. [buildReactionsConfig] accepts the
// block under a member and rejects it under every other key;
// buildLabelCommandsConfig rejects it because label_commands is not a
// member. No second copy of this set exists in this package.
var TriageSupportedReactionKeys = map[string]bool{
	"ci_failure":      true,
	"review_comments": true,
	"bot_review":      true,
	"merge_conflicts": true,
}

// triageTimeoutDefaultMS is the triage timeout applied when the block
// omits timeout_ms. It matches the workspace hook default.
const triageTimeoutDefaultMS = 60000

// triageTimeoutMaxMS is the largest accepted triage timeout. It sits
// below the smallest default reaction watch window so a pending entry
// whose triage run hangs still ages out rather than being pinned by a
// subprocess.
const triageTimeoutMaxMS = 600000

// reactionKeyPattern matches valid reaction kind identifiers: a lowercase
// letter followed by zero or more lowercase letters, digits, underscores,
// or hyphens.
var reactionKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// knownReactionFields enumerates keys consumed by buildReactionsConfig
// per-kind parsing. Anything else is collected into Extra.
var knownReactionFields = map[string]bool{
	"provider":         true,
	"max_retries":      true,
	"escalation":       true,
	"escalation_label": true,
	"triage":           true,
}

// validEscalation reports whether v is a value a reaction's escalation
// key accepts.
func validEscalation(v string) bool {
	return v == "label" || v == "comment" || v == "none"
}

func buildReactionsConfig(m map[string]any) (map[string]ReactionConfig, error) {
	result := make(map[string]ReactionConfig)
	if len(m) == 0 {
		return result, nil
	}

	for k, v := range m {
		// label_commands parses through its own dedicated path
		// (buildLabelCommandsConfig); it must never become a generic
		// ReactionConfig entry.
		if k == "label_commands" {
			continue
		}
		if !reactionKeyPattern.MatchString(k) {
			return nil, &ConfigError{
				Field:   "reactions." + k,
				Message: "key must match [a-z][a-z0-9_-]*",
			}
		}

		vm, ok := v.(map[string]any)
		if !ok {
			return nil, &ConfigError{
				Field:   "reactions." + k,
				Message: fmt.Sprintf("expected map, got %T", v),
			}
		}

		// Merge-conflict resolution is less likely to succeed on retry
		// than CI or review fixes, so it defaults to a single attempt;
		// every other kind keeps the default of two. An operator-set
		// value below still wins.
		maxRetries := 2
		if k == "merge_conflicts" {
			maxRetries = 1
		}
		if raw, exists := vm["max_retries"]; exists && raw != nil {
			parsed, parseErr := coerceInt(raw)
			if parseErr != nil {
				return nil, &ConfigError{
					Field:   "reactions." + k + ".max_retries",
					Message: integerFaultMessage(parseErr, fmt.Sprintf("invalid integer value: %v", raw)),
				}
			}
			maxRetries = parsed
		}
		if maxRetries < 0 {
			return nil, &ConfigError{
				Field:   "reactions." + k + ".max_retries",
				Message: "must be non-negative",
			}
		}

		escalation := "label"
		if s, found, err := requireStringField(vm, "escalation", "reactions."+k+".escalation"); err != nil {
			return nil, err
		} else if found && s != "" {
			escalation = s
		}
		if !validEscalation(escalation) {
			return nil, &ConfigError{
				Field:   "reactions." + k + ".escalation",
				Message: fmt.Sprintf("must be \"label\", \"comment\", or \"none\", got %q", escalation),
			}
		}

		escalationLabel := "needs-human"
		if s, found, err := requireStringField(vm, "escalation_label", "reactions."+k+".escalation_label"); err != nil {
			return nil, err
		} else if found && s != "" {
			escalationLabel = s
		}

		var triage ReactionTriageConfig
		if raw, exists := vm["triage"]; exists {
			if !TriageSupportedReactionKeys[k] {
				return nil, &ConfigError{
					Field:   "reactions." + k + ".triage",
					Message: triageUnsupportedKindMessage,
				}
			}
			parsed, triageErr := buildReactionTriageConfig(raw, "reactions."+k)
			if triageErr != nil {
				return nil, triageErr
			}
			triage = parsed
		}

		extra := make(map[string]any)
		for ek, ev := range vm {
			if !knownReactionFields[ek] {
				extra[ek] = ev
			}
		}

		provider, _, err := requireStringField(vm, "provider", "reactions."+k+".provider")
		if err != nil {
			return nil, err
		}

		result[k] = ReactionConfig{
			Provider:        provider,
			MaxRetries:      maxRetries,
			Escalation:      escalation,
			EscalationLabel: escalationLabel,
			Extra:           extra,
			Triage:          triage,
		}
	}
	return result, nil
}

// triageUnsupportedKindMessage is the rejection message for a triage
// block under a reactions key that runs no triage command.
const triageUnsupportedKindMessage = "triage is not supported for this reaction kind: " +
	"it is recognized only under ci_failure, review_comments, bot_review, and merge_conflicts"

// buildReactionTriageConfig parses and validates one reactions.<kind>.triage
// sub-block. fieldPrefix is the dotted configuration path of the enclosing
// reaction key, for example "reactions.ci_failure". Returns a [*ConfigError]
// when the block is not a map, when script is absent, not a string, or blank
// after trimming, or when timeout_ms is not an integer inside the accepted
// range.
func buildReactionTriageConfig(raw any, fieldPrefix string) (ReactionTriageConfig, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return ReactionTriageConfig{}, &ConfigError{
			Field:   fieldPrefix + ".triage",
			Message: fmt.Sprintf("expected map, got %T", raw),
		}
	}

	script, _, err := requireStringField(m, "script", fieldPrefix+".triage.script")
	if err != nil {
		return ReactionTriageConfig{}, err
	}
	if strings.TrimSpace(script) == "" {
		return ReactionTriageConfig{}, &ConfigError{
			Field:   fieldPrefix + ".triage.script",
			Message: "must be a non-blank shell script",
		}
	}

	timeoutMS := triageTimeoutDefaultMS
	if v, exists := m["timeout_ms"]; exists && v != nil {
		n, coerceErr := coerceInt(v)
		if coerceErr != nil {
			return ReactionTriageConfig{}, &ConfigError{
				Field:   fieldPrefix + ".triage.timeout_ms",
				Message: integerFaultMessage(coerceErr, fmt.Sprintf("invalid integer value: %v", v)),
			}
		}
		timeoutMS = n
	}
	if timeoutMS < 1 || timeoutMS > triageTimeoutMaxMS {
		return ReactionTriageConfig{}, &ConfigError{
			Field:   fieldPrefix + ".triage.timeout_ms",
			Message: fmt.Sprintf("must be between 1 and %d, got %d", triageTimeoutMaxMS, timeoutMS),
		}
	}

	return ReactionTriageConfig{Script: script, TimeoutMS: timeoutMS}, nil
}

// LabelCommandsConfig is the parsed reactions.label_commands block.
// Provider empty (or block absent) means the whole feature is off.
// ReviewLabel and FixLabel empty individually disable that command.
type LabelCommandsConfig struct {
	// Provider names the SCM adapter (e.g. "github"). Empty means the
	// feature is off.
	Provider string

	// ReviewLabel triggers the read-only review command. Defaults to
	// "sortie:review"; an explicit empty string disables the command.
	ReviewLabel string

	// FixLabel triggers the fix command. Defaults to "sortie:fix"; an
	// explicit empty string disables the command.
	FixLabel string

	// PollIntervalMS is the journal poll interval. Defaults to 60000 and
	// is clamped up to a floor of 30000.
	PollIntervalMS int
}

// buildLabelCommandsConfig parses and validates the label_commands block.
// Returns a zero-value config with Provider == "" when the block is absent
// or empty. Returns a [*ConfigError] when a field has the wrong type, when
// poll_interval_ms is not an integer, or when provider is set while both
// command labels resolve to empty. The second return value is non-nil
// exactly when poll_interval_ms was clamped to its floor.
func buildLabelCommandsConfig(m map[string]any) (LabelCommandsConfig, *Advisory, error) {
	if len(m) == 0 {
		return LabelCommandsConfig{}, nil, nil
	}

	// The block is rejected wholesale rather than ignored, because
	// label commands have no escalation to invoke and so could not
	// honor one of the three dispositions.
	if _, exists := m["triage"]; exists {
		return LabelCommandsConfig{}, nil, &ConfigError{
			Field:   "reactions.label_commands.triage",
			Message: triageUnsupportedKindMessage,
		}
	}

	provider, _, err := requireStringField(m, "provider", "reactions.label_commands.provider")
	if err != nil {
		return LabelCommandsConfig{}, nil, err
	}

	// An absent or empty provider makes the whole block inert. Its other
	// fields are ignored, so they are neither validated, clamped, nor
	// defaulted here.
	if provider == "" {
		return LabelCommandsConfig{}, nil, nil
	}

	// An absent label key defaults to the conventional label; an explicit
	// empty string is a deliberate disable and must be preserved.
	reviewLabel := "sortie:review"
	if s, found, rErr := requireStringField(m, "review_label", "reactions.label_commands.review_label"); rErr != nil {
		return LabelCommandsConfig{}, nil, rErr
	} else if found {
		reviewLabel = s
	}

	fixLabel := "sortie:fix"
	if s, found, fErr := requireStringField(m, "fix_label", "reactions.label_commands.fix_label"); fErr != nil {
		return LabelCommandsConfig{}, nil, fErr
	} else if found {
		fixLabel = s
	}

	pollIntervalMS := 60000
	var advisory *Advisory
	if raw, exists := m["poll_interval_ms"]; exists && raw != nil {
		n, pErr := coerceInt(raw)
		if pErr != nil {
			return LabelCommandsConfig{}, nil, &ConfigError{
				Field:   "reactions.label_commands.poll_interval_ms",
				Message: integerFaultMessage(pErr, fmt.Sprintf("invalid integer value: %v", raw)),
			}
		}
		if n < 30000 {
			advisory = &Advisory{
				Check:   "reactions.label_commands.poll_interval_ms.clamped",
				Text:    fmt.Sprintf("reactions.label_commands.poll_interval_ms is %d, below the minimum of 30000; 30000 is used", n),
				Message: "clamped label_commands poll_interval_ms to floor",
				Attrs:   []slog.Attr{slog.Int("configured_ms", n), slog.Int("floor_ms", 30000)},
			}
			n = 30000
		}
		pollIntervalMS = n
	}

	// An active provider with both command labels disabled is a loud
	// misconfiguration: the block does nothing but is not silently inert.
	if provider != "" && reviewLabel == "" && fixLabel == "" {
		return LabelCommandsConfig{}, nil, &ConfigError{
			Field:   "reactions.label_commands",
			Message: "an active provider requires at least one non-empty command label (review_label or fix_label)",
		}
	}

	return LabelCommandsConfig{
		Provider:       provider,
		ReviewLabel:    reviewLabel,
		FixLabel:       fixLabel,
		PollIntervalMS: pollIntervalMS,
	}, advisory, nil
}

func normalizeByStateMap(raw any) (map[string]int, error) {
	byState := make(map[string]int)
	if raw == nil {
		return byState, nil
	}
	rawMap, ok := raw.(map[string]any)
	if !ok {
		return byState, nil
	}
	for _, key := range maputil.SortedKeys(rawMap) {
		n, err := coerceInt(rawMap[key])
		if err != nil {
			if errors.Is(err, ErrIntegerOutOfRange) {
				return nil, &ConfigError{
					Field:   "agent.max_concurrent_agents_by_state." + key,
					Message: ErrIntegerOutOfRange.Error(),
				}
			}
			continue
		}
		if n <= 0 {
			continue
		}
		byState[strings.ToLower(key)] = n
	}
	return byState, nil
}
