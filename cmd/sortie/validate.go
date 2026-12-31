package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"

	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/notify/render"
	"github.com/sortie-ai/sortie/internal/notify/route"
	"github.com/sortie-ai/sortie/internal/orchestrator"
	"github.com/sortie-ai/sortie/internal/prompt"
	"github.com/sortie-ai/sortie/internal/registry"
	"github.com/sortie-ai/sortie/internal/workflow"
)

type validateOutput struct {
	Valid    bool           `json:"valid"`
	Errors   []validateDiag `json:"errors"`
	Warnings []validateDiag `json:"warnings"`

	// Renders is present, possibly empty, exactly when --render was given.
	Renders []validateRender `json:"renders,omitzero"`
}

type validateRender struct {
	Destination string `json:"destination"`
	Kind        string `json:"kind"`
	Event       string `json:"event"`
	Case        string `json:"case"`
	Profile     string `json:"profile"`
	Text        string `json:"text"`
}

type renderRequest struct {
	event    domain.EventType
	caseName string
}

type validateDiag struct {
	Severity string `json:"severity"`
	Check    string `json:"check"`
	Message  string `json:"message"`
}

func runValidate(_ context.Context, args []string, stdout io.Writer, stderr io.Writer) int {
	if containsHelpFlag(args) {
		printValidateHelp(stdout)
		return 0
	}

	fs := flag.NewFlagSet("sortie validate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	format := fs.String("format", "text", `Output format: "text" or "json"`)
	renderSpec := fs.String("render", "", "Print what each template sends for EVENT[:CASE]")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printValidateHelp(stdout)
			return 0
		}
		emitDiags(stdout, stderr, *format, []validateDiag{{Severity: "error", Check: "args", Message: err.Error()}}, nil, nil)
		return 1
	}

	if *format != "text" && *format != "json" {
		fmt.Fprintf(stderr, "sortie validate: invalid --format value %q: must be \"text\" or \"json\"\n", *format) //nolint:errcheck // stderr write failure is unrecoverable
		return 1
	}

	renderRequested := false
	fs.Visit(func(f *flag.Flag) { renderRequested = renderRequested || f.Name == "render" })

	var renders []validateRender
	var request renderRequest
	if renderRequested {
		renders = []validateRender{}
		parsed, err := parseRenderRequest(*renderSpec)
		if err != nil {
			emitDiags(stdout, stderr, *format, []validateDiag{{Severity: "error", Check: "args", Message: err.Error()}}, nil, renders)
			return 1
		}
		request = parsed
	}

	path, err := resolveWorkflowPath(fs.Args())
	if err != nil {
		emitDiags(stdout, stderr, *format, []validateDiag{{Severity: "error", Check: "args", Message: err.Error()}}, nil, renders)
		return 1
	}

	// Load raw workflow for schema analysis (owned by this goroutine).
	wf, err := workflow.Load(path)
	if err != nil {
		emitDiags(stdout, stderr, *format, mapManagerError(err), nil, renders)
		return 1
	}

	cfg, err := config.NewServiceConfig(wf.Config, config.WithLiteralSettings(registry.LiteralSettingsOf))
	if err != nil {
		emitDiags(stdout, stderr, *format, mapManagerError(err), nil, renders)
		return 1
	}

	// wf.Config is the post-env-override raw map. Sole ownership, so safe to read.
	var warningDiags []validateDiag
	for _, w := range config.ValidateFrontMatter(wf.Config, cfg) {
		msg := w.Message
		if w.Field != "" {
			msg = w.Field + ": " + msg
		}
		warningDiags = append(warningDiags, validateDiag{
			Severity: "warning",
			Check:    w.Check,
			Message:  msg,
		})
	}

	logger := slog.New(slog.DiscardHandler)

	mgr, err := workflow.NewManager(path, logger,
		workflow.WithValidateFunc(workflowValidate),
		workflow.WithAgentKindProbe(registry.Agents.Has),
		workflow.WithRetiredAgents(registry.RetiredAgentOf),
		workflow.WithLiteralSettings(registry.LiteralSettingsOf),
		workflow.WithAdvisoryFunc(workflowAdvisories))
	if err != nil {
		emitDiags(stdout, stderr, *format, mapManagerError(err), warningDiags, renders)
		return 1
	}

	for _, w := range prompt.AnalyzeTemplates(promptTemplates(mgr)) {
		warningDiags = append(warningDiags, validateDiag{
			Severity: "warning",
			Check:    templateWarnCheck(w.Kind),
			Message:  fmt.Sprintf("%s (line %d): %s", w.Source, w.Line, w.Message),
		})
	}

	preflightParams := orchestrator.PreflightParams{
		ReloadWorkflow:  mgr.Reload,
		ConfigFunc:      mgr.Config,
		TrackerRegistry: registry.Trackers,
		AgentRegistry:   registry.Agents,
		RatesFunc:       mgr.Rates,
	}

	validation := orchestrator.ValidateDispatchConfig(preflightParams)

	for _, w := range validation.Warnings {
		warningDiags = append(warningDiags, validateDiag{
			Severity: "warning",
			Check:    w.Check,
			Message:  w.Message,
		})
	}

	for _, a := range mgr.Config().Advisories() {
		warningDiags = append(warningDiags, validateDiag{Severity: "warning", Check: a.Check, Message: a.Text})
	}

	// Fold the offline forge diagnostics into the same exit decision as
	// the preflight errors. A reaction- or activation-only fault must
	// block dispatch even when the dispatch preflight passes, so both the
	// exit code and the JSON valid flag key on the union of preflight,
	// reaction, and activation errors.
	var forgeDiags []validateDiag
	for _, rd := range orchestrator.ValidateReactionConfigs(cfg) {
		forgeDiags = append(forgeDiags, validateDiag{Severity: rd.Severity, Check: rd.Check, Message: rd.Message})
	}
	forgeDiags = append(forgeDiags, activationChecks(cfg)...)

	var forgeErrors []validateDiag
	for _, fd := range forgeDiags {
		if fd.Severity == "warning" {
			warningDiags = append(warningDiags, fd)
			continue
		}
		forgeErrors = append(forgeErrors, fd)
	}

	combinedErrors := mapPreflightErrors(validation.Errors)
	combinedErrors = append(combinedErrors, listenerChecks(cfg)...)
	combinedErrors = append(combinedErrors, forgeErrors...)
	if len(combinedErrors) > 0 {
		emitDiags(stdout, stderr, *format, combinedErrors, warningDiags, renders)
		return 1
	}

	if renderRequested {
		renders = renderTemplates(mgr.Config().Notifications.Backends, request)
	}

	// Success path: emit warnings (if any) with valid=true.
	emitDiags(stdout, stderr, *format, nil, warningDiags, renders)
	return 0
}

func emitDiags(stdout io.Writer, stderr io.Writer, format string, errs []validateDiag, warnings []validateDiag, renders []validateRender) {
	if errs == nil {
		errs = []validateDiag{}
	}
	if warnings == nil {
		warnings = []validateDiag{}
	}
	if format == "json" {
		out := validateOutput{
			Valid:    len(errs) == 0,
			Errors:   errs,
			Warnings: warnings,
			Renders:  renders,
		}
		if err := writeJSON(stdout, out); err != nil {
			for _, d := range errs {
				fmt.Fprintf(stderr, "error: %s: %s\n", d.Check, d.Message) //nolint:errcheck // stderr write failure is unrecoverable
			}
			for _, d := range warnings {
				fmt.Fprintf(stderr, "warning: %s: %s\n", d.Check, d.Message) //nolint:errcheck // stderr write failure is unrecoverable
			}
		}
		return
	}
	for _, r := range renders {
		fmt.Fprintf(stdout, "%s.templates[%s]%s %s %s\n%s\n\n", r.Destination, r.Event, caseSuffix(r.Case), r.Kind, r.Profile, r.Text) //nolint:errcheck // stdout write failure is unrecoverable
	}
	for _, d := range errs {
		fmt.Fprintf(stderr, "error: %s: %s\n", d.Check, d.Message) //nolint:errcheck // stderr write failure is unrecoverable
	}
	for _, d := range warnings {
		fmt.Fprintf(stderr, "warning: %s: %s\n", d.Check, d.Message) //nolint:errcheck // stderr write failure is unrecoverable
	}
}

func caseSuffix(caseName string) string {
	if caseName == "" {
		return ""
	}
	return "[" + caseName + "]"
}

// parseRenderRequest parses EVENT[:CASE], rejecting an unknown event or case.
func parseRenderRequest(spec string) (renderRequest, error) {
	eventName, caseName, hasCase := strings.Cut(spec, ":")
	event := domain.EventType(eventName)
	if !event.Valid() {
		return renderRequest{}, fmt.Errorf("--render: unknown event %q", eventName)
	}
	if !hasCase {
		return renderRequest{event: event}, nil
	}
	cases := render.Cases(event)
	if len(cases) == 0 {
		return renderRequest{}, fmt.Errorf("--render: event %s has no cases", eventName)
	}
	if !slices.Contains(cases, caseName) {
		return renderRequest{}, fmt.Errorf("--render: unknown case %q for event %s; cases are %s", caseName, eventName, strings.Join(cases, ", "))
	}
	return renderRequest{event: event, caseName: caseName}, nil
}

// renderTemplates renders the requested event of each entry that has templates.
func renderTemplates(entries []config.NotificationBackend, request renderRequest) []validateRender {
	cases := casesToRender(request)
	profiles := []struct {
		name    string
		profile render.Profile
	}{{"full", render.ProfileFull}, {"bare", render.ProfileBare}}

	renders := []validateRender{}
	for i, entry := range entries {
		templates, err := route.CompileTemplates(i, entry, registry.Notifiers)
		if err != nil || templates == nil {
			continue
		}
		for _, caseName := range cases {
			for _, p := range profiles {
				text, ok := templates.Render(request.event, caseName, p.profile)
				if !ok {
					continue
				}
				renders = append(renders, validateRender{
					Destination: fmt.Sprintf("notifications[%d]", i),
					Kind:        entry.Kind,
					Event:       string(request.event),
					Case:        caseName,
					Profile:     p.name,
					Text:        text,
				})
			}
		}
	}
	return renders
}

func casesToRender(request renderRequest) []string {
	if request.caseName != "" {
		return []string{request.caseName}
	}
	if eventCases := render.Cases(request.event); len(eventCases) > 0 {
		return eventCases
	}
	return []string{""}
}

func writeJSON(w io.Writer, v any) error {
	return json.NewEncoder(w).Encode(v)
}

// mapManagerError converts a workflow manager load error into one or
// more validateDiag entries. Dispatch-section *ConfigError values
// arrive here unchanged from BuildDispatchConfig and route through
// the "config." + Field arm, producing entries such as
// "config.dispatch.rules[0].agent", unless the error names its own Check. Per-rule template parse failures
// arrive as *prompt.TemplateError and route through "template_parse"
// with the offending absolute path included verbatim.
func mapManagerError(err error) []validateDiag {
	if we, ok := errors.AsType[*workflow.WorkflowError](err); ok {
		check := "workflow_load"
		if we.Kind == workflow.ErrFrontMatterNotMap {
			check = "workflow_front_matter"
		}
		return []validateDiag{{Severity: "error", Check: check, Message: err.Error()}}
	}

	if ce, ok := errors.AsType[*config.ConfigError](err); ok {
		return []validateDiag{{Severity: "error", Check: cmp.Or(ce.Check, "config."+ce.Field), Message: ce.Message}}
	}

	if _, ok := errors.AsType[*prompt.TemplateError](err); ok {
		return []validateDiag{{Severity: "error", Check: "template_parse", Message: err.Error()}}
	}

	return []validateDiag{{Severity: "error", Check: "workflow_load", Message: err.Error()}}
}

// listenerChecks stays out of [workflowValidate], because a start whose --port
// or --host overrides a wrong value in the file has to work.
func listenerChecks(cfg config.ServiceConfig) []validateDiag {
	section := cfg.ExtensionSection("server")
	var diags []validateDiag
	if _, _, err := resolveServerPort(0, false, section); err != nil {
		diags = append(diags, validateDiag{Severity: "error", Check: "config.server.port", Message: err.Error()})
	}
	if _, err := resolveServerHost("", false, section); err != nil {
		diags = append(diags, validateDiag{Severity: "error", Check: "config.server.host", Message: err.Error()})
	}
	return diags
}

func mapPreflightErrors(errs []orchestrator.PreflightError) []validateDiag {
	diags := make([]validateDiag, len(errs))
	for i, e := range errs {
		diags[i] = validateDiag{Severity: "error", Check: e.Check, Message: e.Message}
	}
	return diags
}

// activationChecks reports the offline-decidable SCM and CI activation
// faults in the resolved config: an active SCM reaction naming an
// unregistered provider, active SCM reactions disagreeing on the
// provider, and a reactions.ci_failure.provider naming no registered CI
// provider. The resolved CI feedback kind joins the same
// active-SCM-reaction provider set the runtime uses, so a disagreement
// between reactions.ci_failure and another active SCM reaction is caught
// here too. It reuses scmProviderConflict and the adapter registries the
// runtime consults at construction, so it constructs no adapter and
// opens no socket.
func activationChecks(cfg config.ServiceConfig) []validateDiag {
	var diags []validateDiag

	activeKinds, providers := scmProviderConflict(activeSCMReactionKinds(cfg))
	if len(providers) > 1 {
		diags = append(diags, validateDiag{
			Severity: "error",
			Check:    "reactions.scm_provider_conflict",
			Message:  fmt.Sprintf("active SCM reactions %v must use a single provider, found %v", activeKinds, providers),
		})
	} else if len(providers) == 1 && !registry.SCMAdapters.Has(providers[0]) {
		diags = append(diags, validateDiag{
			Severity: "error",
			Check:    "scm_adapter",
			Message:  fmt.Sprintf("no registered SCM adapter for kind %q named by active SCM reactions %v", providers[0], activeKinds),
		})
	}

	if cfg.CIFeedback.Kind != "" && !registry.CIProviders.Has(cfg.CIFeedback.Kind) {
		diags = append(diags, validateDiag{
			Severity: "error",
			Check:    "ci_provider",
			Message:  fmt.Sprintf("no registered CI provider for kind %q", cfg.CIFeedback.Kind),
		})
	}

	return diags
}

// promptTemplates returns the body template, then the default template and
// the rule templates in rule order, each distinct template once.
func promptTemplates(mgr *workflow.Manager) []*prompt.Template {
	dispatch := mgr.Config().Dispatch
	ids := []string{"", dispatch.Default.TemplateID}
	for _, rule := range dispatch.Rules {
		ids = append(ids, rule.Selection.TemplateID)
	}
	var templates []*prompt.Template
	seen := make(map[string]struct{})
	for _, id := range ids {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		templates = append(templates, mgr.PromptTemplateByID(id))
	}
	return templates
}

func templateWarnCheck(k prompt.WarnKind) string {
	switch k {
	case prompt.WarnDotContext:
		return "dot_context"
	case prompt.WarnUnknownVar:
		return "unknown_var"
	case prompt.WarnUnknownField:
		return "unknown_field"
	case prompt.WarnUnusedPartial:
		return "unused_partial"
	default:
		return "template_warning"
	}
}
