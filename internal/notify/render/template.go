// Package render turns a [domain.Notification] into the text every
// destination sends. [Notification] is the one place the built-in text is
// built: no destination builds a title, a body, or its own rendering of the
// agent's statement. A kind with a message limit applies [TruncateUTF16] to
// the rendered text.
//
// An operator template replaces the built-in text of one destination. [Compile]
// checks it, and [Templates.Text] renders it and falls back to the built-in
// text when it fails at run time.
//
// The package registers no notifier kind and imports no notifier package.
package render

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"text/template"

	"golang.org/x/text/feature/plural"
	"golang.org/x/text/language"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/logging"
)

// Text is one notification rendered for every destination.
type Text struct {
	Title string
	Body  string

	// AgentText is the agent's statement; empty when there is none.
	AgentText string

	// Operator is the operator rendering as one string.
	Operator string

	// Public is the public rendering; it never holds envelope data.
	Public string
}

// Notification renders n with the built-in text for every destination. A
// destination whose entry holds a template for the event takes its text from
// [Templates.Text] instead.
func Notification(n domain.Notification) Text {
	return builtin(n)
}

// Source is one notifications entry as the check reads it.
type Source struct {
	// Field names the entry, as in "notifications[2]".
	Field string

	Kind      string
	Role      Role
	SendsText bool

	Events []domain.EventType

	// Templates and Locale are as decoded, so the check can report a value of
	// the wrong type.
	Templates any
	Locale    any

	// EscapeValue rewrites the output of each template action; nil leaves it
	// as written.
	EscapeValue func(string) string
}

// CheckError reports the first mistake the check finds in an entry.
type CheckError struct {
	// Field is notifications[i].locale, .templates, .templates[event], or
	// .templates[event][case].
	Field string

	Message string
}

func (e *CheckError) Error() string {
	return e.Field + ": " + e.Message
}

// Warning reports a template that passes the check and still deserves attention.
type Warning struct {
	Field string
	Text  string
}

type templateKey struct {
	event    domain.EventType
	caseName string
}

type compiled struct {
	key    templateKey
	tmpl   *template.Template
	warned atomic.Bool
}

// Templates is the compiled set of one notifications entry. It is immutable
// after [Compile] except for the flags that limit the fallback warning, and
// is safe for concurrent use.
type Templates struct {
	destination string
	role        Role
	items       map[templateKey]*compiled
	warnings    []Warning
}

type plannedTemplate struct {
	key    templateKey
	field  string
	source string
}

// Compile checks the templates and locale of src and returns the compiled
// set, or the first failure as a [*CheckError]. A non-empty only limits the
// templates checked to that event; the entry rules still run.
func Compile(src Source, only domain.EventType) (*Templates, error) {
	set := &Templates{destination: src.Field, role: src.Role, items: map[templateKey]*compiled{}}
	if src.Templates == nil && src.Locale == nil {
		return set, nil
	}
	if !src.SendsText {
		field := src.Field + ".templates"
		if src.Templates == nil {
			field = src.Field + ".locale"
		}
		return nil, &CheckError{Field: field, Message: fmt.Sprintf("kind %s takes no templates or locale", src.Kind)}
	}
	tag, err := parseLocale(src)
	if err != nil {
		return nil, err
	}
	if src.Templates == nil {
		return set, nil
	}
	planned, err := planTemplates(src, only)
	if err != nil {
		return nil, err
	}
	required := requiredCategories(tag)
	for _, p := range planned {
		item, warning, err := compileTemplate(src, p, tag, required)
		if err != nil {
			return nil, err
		}
		set.items[p.key] = item
		if warning != nil {
			set.warnings = append(set.warnings, *warning)
		}
	}
	return set, nil
}

func parseLocale(src Source) (language.Tag, error) {
	if src.Locale == nil {
		return language.English, nil
	}
	field := src.Field + ".locale"
	text, ok := src.Locale.(string)
	if !ok {
		return language.Und, &CheckError{Field: field, Message: "locale must be a string holding a BCP 47 language tag such as en or pt-BR"}
	}
	tag, err := language.Parse(text)
	if err != nil {
		return language.Und, &CheckError{Field: field, Message: fmt.Sprintf("locale %q is not a BCP 47 language tag: %v", text, err)}
	}
	return tag, nil
}

func planTemplates(src Source, only domain.EventType) ([]plannedTemplate, error) {
	root := src.Field + ".templates"
	byEvent, ok := src.Templates.(map[string]any)
	if !ok {
		return nil, &CheckError{Field: root, Message: "templates must be a map from event type to a template"}
	}
	var planned []plannedTemplate
	for _, name := range slices.Sorted(maps.Keys(byEvent)) {
		event := domain.EventType(name)
		if only != "" && event != only {
			continue
		}
		field := fmt.Sprintf("%s[%s]", root, name)
		if !event.Valid() {
			return nil, &CheckError{Field: field, Message: fmt.Sprintf("unknown event type; events on offer are %s", eventNames())}
		}
		if !slices.Contains(src.Events, event) {
			return nil, &CheckError{Field: field, Message: "the entry does not receive this event; list it in events"}
		}
		switch value := byEvent[name].(type) {
		case string:
			planned = append(planned, plannedTemplate{key: templateKey{event: event}, field: field, source: value})
		case map[string]any:
			cases, err := planCases(event, field, value)
			if err != nil {
				return nil, err
			}
			planned = append(planned, cases...)
		default:
			return nil, &CheckError{Field: field, Message: "a template is a string, or a map of case templates on an event with cases"}
		}
	}
	return planned, nil
}

func planCases(event domain.EventType, field string, byCase map[string]any) ([]plannedTemplate, error) {
	names := Cases(event)
	if len(names) == 0 {
		return nil, &CheckError{Field: field, Message: fmt.Sprintf("event %s has no cases, so its template is a string", event)}
	}
	var planned []plannedTemplate
	for _, name := range slices.Sorted(maps.Keys(byCase)) {
		caseField := fmt.Sprintf("%s[%s]", field, name)
		if !slices.Contains(names, name) {
			return nil, &CheckError{Field: caseField, Message: fmt.Sprintf("unknown case; cases on offer are %s", joinWithAnd(names))}
		}
		text, ok := byCase[name].(string)
		if !ok {
			return nil, &CheckError{Field: caseField, Message: "a case template is a string"}
		}
		planned = append(planned, plannedTemplate{key: templateKey{event: event, caseName: name}, field: caseField, source: text})
	}
	return planned, nil
}

func eventNames() string {
	events := domain.EventTypes()
	names := make([]string, len(events))
	for i, e := range events {
		names[i] = string(e)
	}
	return joinWithAnd(names)
}

func compileTemplate(src Source, p plannedTemplate, tag language.Tag, required []plural.Form) (*compiled, *Warning, error) {
	fail := func(message string) (*compiled, *Warning, error) {
		return nil, nil, &CheckError{Field: p.field, Message: message}
	}

	const mainName = "template"
	tmpl, err := template.New(mainName).Option("missingkey=error").Funcs(funcMap(tag, src.EscapeValue)).Parse(p.source)
	if err != nil {
		return fail(syntaxMessage(err))
	}
	for _, other := range tmpl.Templates() {
		if other.Name() != mainName {
			return fail(fmt.Sprintf("%s, define and block are not allowed; the template %q is defined", locate(p.source, other.Root.Pos), other.Name()))
		}
	}
	if tmpl.Tree == nil {
		return fail("the template is empty")
	}

	used, err := checkTree(tmpl.Tree, checkSpec{
		src: p.source, role: src.Role, event: p.key.event, caseName: p.key.caseName, tag: tag, required: required,
	})
	if err != nil {
		return fail(err.Error())
	}
	if src.EscapeValue != nil {
		addEscaping(tmpl.Root)
	}
	if _, err := tmpl.New(defaultTemplateName).Parse(defaultTemplate()); err != nil {
		return fail(fmt.Sprintf("the built-in template failed to compile: %v", err))
	}

	item := &compiled{key: p.key, tmpl: tmpl}
	if message := renderSamples(item, src.Role); message != "" {
		return fail(message)
	}
	return item, agentTextWarning(src.Role, p, used), nil
}

func agentTextWarning(role Role, p plannedTemplate, used usage) *Warning {
	values, _ := offered(role, p.key.event, p.key.caseName)
	if !hasValue(values, "agent_text") || used.agentText || used.defaultInclude {
		return nil
	}
	return &Warning{
		Field: p.field,
		Text:  fmt.Sprintf("%s prints neither agent_text nor sortie.default, so the destination never shows the agent's statement", p.field),
	}
}

var syntaxErrorPattern = regexp.MustCompile(`(?s)^template: [^:]*:(\d+): (.*)$`)

func syntaxMessage(err error) string {
	match := syntaxErrorPattern.FindStringSubmatch(err.Error())
	if match == nil {
		return "syntax error: " + err.Error()
	}
	problem := match[2]
	if strings.HasPrefix(problem, "function ") && strings.HasSuffix(problem, " not defined") {
		names := make([]string, len(functions))
		for i, f := range functions {
			names[i] = f.name
		}
		problem += "; functions on offer are " + joinWithAnd(names)
	}
	return fmt.Sprintf("line %s, syntax error: %s", match[1], problem)
}

var profileNames = map[Profile]string{ProfileFull: "full", ProfileBare: "bare", ProfileUnknown: "unknown"}

func renderSamples(item *compiled, role Role) string {
	event, caseName := item.key.event, item.key.caseName
	shown := []string{caseName}
	if caseName == "" && len(Cases(event)) > 0 {
		shown = Cases(event)
	}
	for _, profile := range []Profile{ProfileFull, ProfileBare} {
		for _, c := range shown {
			if message := renderSample(item, role, c, profile); message != "" {
				return message
			}
		}
	}
	return renderSample(item, role, caseName, ProfileUnknown)
}

// sampleView shows shownCase when a plain-string template stands for several
// cases.
func sampleView(role Role, key templateKey, shownCase string, profile Profile) map[string]any {
	if shownCase == key.caseName {
		return syntheticView(role, key.event, key.caseName, profile)
	}
	return syntheticViewShowing(role, key.event, key.caseName, shownCase, profile)
}

func renderSample(item *compiled, role Role, shownCase string, profile Profile) string {
	view := sampleView(role, item.key, shownCase, profile)
	text, err := execute(item.tmpl, view, Placeholder)
	label := fmt.Sprintf("the %s sample values", profileNames[profile])
	if shownCase != "" {
		label += fmt.Sprintf(" with case %s", shownCase)
	}
	switch {
	case err != nil:
		return fmt.Sprintf("rendering with %s failed: %v", label, err)
	case strings.TrimSpace(text) == "":
		return fmt.Sprintf("rendering with %s produces only white space, and a template cannot suppress a message", label)
	}
	return ""
}

// Text returns the text n's destination sends and true when the set holds a
// template for n's event and case. A template that fails or renders only
// white space yields the built-in text and logs one warning per template.
func (t *Templates) Text(n domain.Notification, logger *slog.Logger) (string, bool) {
	caseName, _ := caseOf(n)
	item := t.lookup(n.Envelope.EventType, caseName)
	if item == nil {
		return "", false
	}
	fallback := t.builtinText(n)
	view, err := buildView(t.role, n)
	var text string
	if err == nil {
		text, err = execute(item.tmpl, view, fallback)
	}
	switch {
	case err != nil:
		t.warnFallback(item, n, caseName, logger, slog.Any("error", err))
		return fallback, true
	case strings.TrimSpace(text) == "":
		t.warnFallback(item, n, caseName, logger, slog.String("fallback_reason", "empty"))
		return fallback, true
	}
	return text, true
}

// Render returns the template for event and caseName rendered against the
// synthetic event of profile, with sortie.default shown as [Placeholder],
// and false when no template applies.
func (t *Templates) Render(event domain.EventType, caseName string, profile Profile) (string, bool) {
	item := t.lookup(event, caseName)
	if item == nil {
		return "", false
	}
	text, err := execute(item.tmpl, sampleView(t.role, item.key, caseName, profile), Placeholder)
	if err != nil {
		return "", false
	}
	return text, true
}

func (t *Templates) Warnings() []Warning {
	return slices.Clone(t.warnings)
}

// Rearm lets each template log its fallback warning once more, as a freshly
// compiled set does.
func (t *Templates) Rearm() {
	for _, item := range t.items {
		item.warned.Store(false)
	}
}

func (t *Templates) lookup(event domain.EventType, caseName string) *compiled {
	if item, ok := t.items[templateKey{event: event, caseName: caseName}]; ok {
		return item
	}
	return t.items[templateKey{event: event}]
}

func (t *Templates) builtinText(n domain.Notification) string {
	text := builtin(n)
	if t.role == RolePublic {
		return text.Public
	}
	return text.Operator
}

func (t *Templates) warnFallback(item *compiled, n domain.Notification, caseName string, logger *slog.Logger, reason slog.Attr) {
	if !item.warned.CompareAndSwap(false, true) {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}
	attrs := []slog.Attr{
		slog.String("destination", t.destination),
		slog.String("event_type", string(n.Envelope.EventType)),
	}
	if caseName != "" {
		attrs = append(attrs, slog.String("case", caseName))
	}
	attrs = append(attrs, reason)
	logging.WithIssue(logger, n.Envelope.IssueID, n.Envelope.Identifier).
		LogAttrs(context.Background(), slog.LevelWarn, "notification template fell back to built-in text", attrs...)
}
