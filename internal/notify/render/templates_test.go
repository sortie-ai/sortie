package render

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/domain"
)

func tplSource(role Role, locale string, templates any) Source {
	src := Source{
		Field: "notifications[0]", Kind: "slack", Role: role, SendsText: true,
		Events: domain.EventTypes(), Templates: templates,
	}
	if locale != "" {
		src.Locale = locale
	}
	return src
}

func tplTemplates(event domain.EventType, caseName, text string) map[string]any {
	if caseName == "" {
		return map[string]any{string(event): text}
	}
	return map[string]any{string(event): map[string]any{caseName: text}}
}

func tplField(event domain.EventType, caseName string) string {
	field := "notifications[0].templates[" + string(event) + "]"
	if caseName != "" {
		field += "[" + caseName + "]"
	}
	return field
}

func tplMustCompile(t *testing.T, src Source) *Templates {
	t.Helper()
	set, err := Compile(src, "")
	if err != nil {
		t.Fatalf("Compile(%v) = %v, want nil", src.Templates, err)
	}
	return set
}

func tplCheckError(t *testing.T, err error) *CheckError {
	t.Helper()
	var ce *CheckError
	if !errors.As(err, &ce) {
		t.Fatalf("Compile error = %v (%T), want *CheckError", err, err)
	}
	return ce
}

func tplMentions(message, token string) bool {
	return regexp.MustCompile(`(^|[^A-Za-z0-9_])` + regexp.QuoteMeta(token) + `($|[^A-Za-z0-9_])`).MatchString(message)
}

func tplVariants(event domain.EventType) []string {
	cases := Cases(event)
	if len(cases) == 0 {
		return []string{""}
	}
	return append([]string{""}, cases...)
}

func TestCompileRejectsEachBannedConstructAndRule(t *testing.T) {
	t.Parallel()

	const ci = domain.EventEscalationCIFailure
	type rule struct {
		name       string
		event      domain.EventType
		caseName   string
		text       string
		mentions   []string
		wantPrefix string
		inOrder    []string
		syntax     bool
	}
	tests := []rule{
		{name: "number literal", text: `{{duration 3}}`, mentions: []string{"number"}},
		{name: "boolean literal", text: `{{duration true}}`, mentions: []string{"boolean"}},
		{name: "nil", text: `{{duration nil}}`, mentions: []string{"nil"}},
		{name: "variable declaration", text: `{{$x := .issue}}{{$x}}`, mentions: []string{"declaration"}},
		{name: "range declaration", event: ci, caseName: "exhausted", text: `{{range $i, $c := .checks}}x{{end}}`, mentions: []string{"declaration"}},
		{name: "pipe operator", text: `{{.issue | duration}}`, mentions: []string{"pipe"}},
		{name: "define", text: `{{define "x"}}a{{end}}{{.issue}}`, mentions: []string{"define"}},
		{name: "block", text: `{{block "x" .}}a{{end}}`, mentions: []string{"block"}},
		{name: "template other than sortie.default", text: `{{template "other" $}}`, mentions: []string{"other"}},
		{name: "template argument other than root", text: `{{template "sortie.default" .}}`, mentions: []string{"$"}},
		{name: "method call", text: `{{.issue.Len}}`, mentions: []string{"Len"}},
		{name: "arguments to a field", text: `{{.issue "x"}}`, mentions: []string{"arguments"}},
		{name: "chained access", text: `{{(.run).attempt}}`, mentions: []string{"chained"}},
		{name: "printing a float", text: `{{.elapsed_seconds}}`, mentions: []string{"float"}},
		{name: "printing a bool", text: `{{.retry_scheduled}}`, mentions: []string{"bool"}},
		{name: "printing a list", event: ci, caseName: "exhausted", text: `{{.checks}}`, mentions: []string{"list"}},
		{name: "printing an object", text: `{{.run}}`, mentions: []string{"object"}},
		{name: "root alone", text: `{{$}}`, mentions: []string{"$ alone"}},
		{name: "int as a condition", text: `{{if .turns}}x{{end}}`, mentions: []string{"condition"}},
		{name: "function call as a condition", text: `{{if duration .elapsed_seconds}}x{{end}}`, mentions: []string{"condition"}},
		{name: "with over an int", text: `{{with .turns}}x{{end}}`, mentions: []string{"condition"}},
		{name: "and outside a condition", text: `{{and .retry_scheduled .retry_scheduled}}`, mentions: []string{"condition"}},
		{name: "not with two arguments", text: `{{if not .retry_scheduled .retry_scheduled}}x{{end}}`, mentions: []string{"one argument"}},
		{name: "and without arguments", text: `{{if and}}x{{end}}`, mentions: []string{"at least one"}},
		{name: "and over a string", text: `{{if and .issue}}x{{end}}`, mentions: []string{"bool"}},
		{name: "parentheses around a name in a condition", text: `{{if and (.retry_scheduled)}}x{{end}}`, mentions: []string{"parentheses"}},
		{name: "parentheses around a function argument", text: `{{duration (.elapsed_seconds)}}`, mentions: []string{"parentheses"}},
		{name: "range over an int", text: `{{range .turns}}x{{end}}`, mentions: []string{"range"}},
		{name: "duration over an int", text: `{{duration .turns}}`, mentions: []string{"duration"}},
		{name: "duration over a literal", text: `{{duration "3"}}`, mentions: []string{"duration"}},
		{name: "duration with two arguments", text: `{{duration .elapsed_seconds .turns}}`, mentions: []string{"arguments"}},
		{name: "usd over seconds", text: `{{usd .elapsed_seconds}}`, mentions: []string{"usd"}},
		{name: "join with a name as separator", event: ci, caseName: "exhausted", text: `{{join .failing_check_names .ref}}`, mentions: []string{"string literal"}},
		{name: "join over a list of objects", event: ci, caseName: "exhausted", text: `{{join .checks ", "}}`, mentions: []string{"join"}},
		{name: "select over a literal", text: `{{select "x" "other" "y"}}`, mentions: []string{"select"}},
		{
			name: "select key repeated", event: domain.EventSessionStopped,
			text: `{{select .stop_reason "blocked" "a" "blocked" "b" "other" "c"}}`, mentions: []string{"blocked"},
		},
		{
			name: "select key outside a closed set", event: domain.EventSessionStopped,
			text: `{{select .stop_reason "bogus" "a" "other" "b"}}`, mentions: []string{"bogus"},
		},
		{
			name: "select without the other catch-all last", event: domain.EventSessionStopped,
			text: `{{select .stop_reason "blocked" "a"}}`, mentions: []string{"other"},
		},
		{
			name: "select key that is a name", event: domain.EventSessionStopped,
			text: `{{select .stop_reason .issue "a" "other" "b"}}`, mentions: []string{"literal"},
		},
		{
			name: "select form that is an int name", event: domain.EventSessionStopped,
			text: `{{select .stop_reason "blocked" .turns "other" "b"}}`, mentions: []string{"form"},
		},
		{
			name: "unknown name carries line and column and the names on offer in table order", event: domain.EventSessionFailed,
			text: "ab\n  {{.sesion_id}}", wantPrefix: "line 2, column 5, ", mentions: []string{"sesion_id"},
			inOrder: []string{"event", "severity", "issue", "elapsed_seconds", "retry_scheduled", "next_attempt", "run"},
		},
		{name: "syntax error carries a line and no column", text: "a\n{{if .issue}}b", wantPrefix: "line 2, ", syntax: true},
		{name: "unknown function is a syntax error", text: `{{frobnicate .issue}}`, mentions: []string{"frobnicate"}, syntax: true},
	}
	banned := []string{"eq", "ne", "lt", "le", "gt", "ge", "len", "index", "slice", "printf", "print", "println", "call", "html", "js", "urlquery"}
	for _, fn := range banned {
		tests = append(tests, rule{name: "banned function " + fn, text: "{{" + fn + " .issue}}", mentions: []string{fn}})
	}
	tests = append(tests,
		rule{name: "banned function in a condition", text: `{{if eq .issue "a"}}x{{end}}`, mentions: []string{"eq"}},
		rule{name: "banned function inside parentheses of and", text: `{{if and (index .issue)}}x{{end}}`, mentions: []string{"index"}},
	)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			event := cmp.Or(tt.event, domain.EventSessionCompleted)

			_, err := Compile(tplSource(RoleOperator, "", tplTemplates(event, tt.caseName, tt.text)), "")

			ce := tplCheckError(t, err)
			if want := tplField(event, tt.caseName); ce.Field != want {
				t.Errorf("Compile(%q) Field = %q, want %q", tt.text, ce.Field, want)
			}
			wantPattern := `^line [0-9]+, column [0-9]+, `
			if tt.syntax {
				wantPattern = `^line [0-9]+, `
			}
			if !regexp.MustCompile(wantPattern).MatchString(ce.Message) || tt.syntax && strings.Contains(ce.Message, "column") {
				t.Errorf("Compile(%q) Message = %q, want a position of the form %s", tt.text, ce.Message, wantPattern)
			}
			if tt.wantPrefix != "" && !strings.HasPrefix(ce.Message, tt.wantPrefix) {
				t.Errorf("Compile(%q) Message = %q, want prefix %q", tt.text, ce.Message, tt.wantPrefix)
			}
			for _, token := range tt.mentions {
				if !tplMentions(ce.Message, token) {
					t.Errorf("Compile(%q) Message = %q, want it to mention %q", tt.text, ce.Message, token)
				}
			}
			from := 0
			if len(tt.mentions) > 0 {
				from = strings.Index(ce.Message, tt.mentions[0])
			}
			for _, name := range tt.inOrder {
				i := strings.Index(ce.Message[from:], name)
				if i < 0 {
					t.Fatalf("Compile(%q) Message = %q, want names on offer in order %v, missing %q", tt.text, ce.Message, tt.inOrder, name)
				}
				from += i + len(name)
			}
		})
	}
}

func TestCompileRejectsMalformedEntries(t *testing.T) {
	t.Parallel()

	const (
		completed = domain.EventSessionCompleted
		ci        = domain.EventEscalationCIFailure
	)
	noText := tplSource(RoleOperator, "", tplTemplates(completed, "", "x"))
	noText.Kind, noText.SendsText = "webhook", false
	localeOnly := noText
	localeOnly.Templates, localeOnly.Locale = nil, "en"
	onlyFailed := tplSource(RoleOperator, "", tplTemplates(completed, "", "x"))
	onlyFailed.Events = []domain.EventType{domain.EventSessionFailed}
	badLocale := tplSource(RoleOperator, "not a tag!!", tplTemplates(completed, "", "x"))
	numericLocale := tplSource(RoleOperator, "", tplTemplates(completed, "", "x"))
	numericLocale.Locale = 5

	tests := []struct {
		name      string
		src       Source
		wantField string
	}{
		{name: "templates on a kind that sends no text", src: noText, wantField: "notifications[0].templates"},
		{name: "locale on a kind that sends no text", src: localeOnly, wantField: "notifications[0].locale"},
		{name: "locale that is not a string", src: numericLocale, wantField: "notifications[0].locale"},
		{name: "locale that is not a language tag", src: badLocale, wantField: "notifications[0].locale"},
		{name: "templates that are not a map", src: tplSource(RoleOperator, "", "x"), wantField: "notifications[0].templates"},
		{name: "event outside the catalog", src: tplSource(RoleOperator, "", map[string]any{"session.exploded": "x"}), wantField: tplField("session.exploded", "")},
		{name: "event the entry does not receive", src: onlyFailed, wantField: tplField(completed, "")},
		{name: "case map on an event without cases", src: tplSource(RoleOperator, "", map[string]any{string(completed): map[string]any{"a": "x"}}), wantField: tplField(completed, "")},
		{name: "case the event does not have", src: tplSource(RoleOperator, "", tplTemplates(ci, "bogus", "x")), wantField: tplField(ci, "bogus")},
		{name: "case value that is not a string", src: tplSource(RoleOperator, "", map[string]any{string(ci): map[string]any{"exhausted": 5}}), wantField: tplField(ci, "exhausted")},
		{name: "value that is neither a string nor a map", src: tplSource(RoleOperator, "", map[string]any{string(completed): 5}), wantField: tplField(completed, "")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			set, err := Compile(tt.src, "")

			ce := tplCheckError(t, err)
			if ce.Field != tt.wantField {
				t.Errorf("Compile() Field = %q, want %q", ce.Field, tt.wantField)
			}
			if set != nil {
				t.Errorf("Compile() set = %v, want nil on error", set)
			}
		})
	}
}

func TestCompileChecksOnlyTheNamedEvent(t *testing.T) {
	t.Parallel()

	templates := map[string]any{
		string(domain.EventSessionCompleted): "done",
		string(domain.EventSessionFailed):    `{{printf "%d" 1}}`,
	}

	if _, err := Compile(tplSource(RoleOperator, "", templates), domain.EventSessionCompleted); err != nil {
		t.Errorf("Compile(only %s) = %v, want nil", domain.EventSessionCompleted, err)
	}
	_, err := Compile(tplSource(RoleOperator, "", templates), "")
	if ce := tplCheckError(t, err); ce.Field != tplField(domain.EventSessionFailed, "") {
		t.Errorf("Compile(no only) Field = %q, want %q", ce.Field, tplField(domain.EventSessionFailed, ""))
	}
}

func TestCompileRejectsTemplatesThatCanRenderBlank(t *testing.T) {
	t.Parallel()

	const ci = domain.EventEscalationCIFailure
	tests := []struct {
		name     string
		event    domain.EventType
		caseName string
		text     string
		wantFail bool
	}{
		{name: "white space only", text: " \n\t", wantFail: true},
		{name: "empty source", text: "", wantFail: true},
		{name: "bool conditional that is false under the bare profile", text: `{{if .retry_scheduled}}retry{{end}}`, wantFail: true},
		{name: "possibly empty string alone", event: domain.EventSessionStopped, text: `{{.agent_text}}`, wantFail: true},
		{
			name: "select over case with an empty other form on a plain string", event: ci,
			text: `{{select .case "exhausted" "x" "triage" "y" "other" ""}}`, wantFail: true,
		},
		{name: "select over case with a filled other form on a plain string", event: ci, text: `{{select .case "exhausted" "x" "triage" "y" "other" "z"}}`},
		{
			name: "select over case with an empty other form in a case template keeps its own case", event: ci, caseName: "exhausted",
			text: `{{select .case "exhausted" "x" "other" ""}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			event := cmp.Or(tt.event, domain.EventSessionCompleted)

			_, err := Compile(tplSource(RoleOperator, "", tplTemplates(event, tt.caseName, tt.text)), "")

			if !tt.wantFail {
				if err != nil {
					t.Fatalf("Compile(%q) = %v, want nil", tt.text, err)
				}
				return
			}
			if ce := tplCheckError(t, err); ce.Field != tplField(event, tt.caseName) {
				t.Errorf("Compile(%q) Field = %q, want %q", tt.text, ce.Field, tplField(event, tt.caseName))
			}
		})
	}
}

func TestCompileAcceptsBoundaryForms(t *testing.T) {
	t.Parallel()

	const ci = domain.EventEscalationCIFailure
	tests := []struct {
		name     string
		event    domain.EventType
		caseName string
		text     string
	}{
		{name: "else with", text: `{{with .issue}}{{.}}{{else with .event}}{{.}}{{end}}`},
		{name: "other as an ordinary key before the catch-all", event: domain.EventAgentMessage, text: `{{select .category "other" "o" "progress" "p" "other" "z"}}x`},
		{
			name: "select key over an open set", event: ci, caseName: "exhausted",
			text: `{{range .checks}}{{select .conclusion "weird" "a" "other" "b"}}{{end}}x`,
		},
		{name: "plural form that is a string name", text: `{{plural .turns "one" .issue "other" .event}}`},
		{name: "nested and, or, not over bools", text: `{{if or (and .retry_scheduled (not .retry_scheduled)) .retry_scheduled}}a{{else}}b{{end}}`},
		{name: "root inside range and break and continue", event: ci, caseName: "exhausted", text: `{{range .checks}}{{if .failing}}{{continue}}{{end}}{{$.ref}}{{break}}{{else}}none{{end}}x`},
		{name: "trim markers and comments", text: "{{- /* c */ -}}  a  {{- .issue -}}  "},
		{name: "sortie.default included by name", text: `x{{template "sortie.default" $}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			event := cmp.Or(tt.event, domain.EventSessionCompleted)

			if _, err := Compile(tplSource(RoleOperator, "", tplTemplates(event, tt.caseName, tt.text)), ""); err != nil {
				t.Errorf("Compile(%q) = %v, want nil", tt.text, err)
			}
		})
	}
}

func tplAllNames(values []contractValue) string {
	var b strings.Builder
	for _, v := range values {
		b.WriteString(tplUse("", v))
		b.WriteString("\n")
	}
	return b.String()
}

func tplUse(base string, v contractValue) string {
	path := base + "." + v.name
	switch v.kind {
	case kindString:
		out := fmt.Sprintf("%[1]s={{%[2]s}}; with_%[1]s={{with %[2]s}}{{.}}{{end}};", v.name, path)
		if v.closed != nil {
			var pairs strings.Builder
			for _, key := range v.closed {
				fmt.Fprintf(&pairs, " %q %q", key, key)
			}
			out += fmt.Sprintf(" sel_%s={{select %s%s \"other\" \"other\"}};", v.name, path, pairs.String())
		}
		return out
	case kindInt:
		return fmt.Sprintf(`%[1]s={{%[2]s}}; plur_%[1]s={{plural %[2]s "one" "one" "other" "other"}};`, v.name, path)
	case kindFloat:
		fn := "duration"
		if v.unit == "usd" {
			fn = "usd"
		}
		return fmt.Sprintf("%s={{%s %s}};", v.name, fn, path)
	case kindBool:
		return fmt.Sprintf("%s={{if %s}}true{{else}}false{{end}};", v.name, path)
	case kindList:
		if v.element == kindString {
			return fmt.Sprintf(`%[1]s={{join %[2]s ", "}};`, v.name, path)
		}
		var items strings.Builder
		for _, m := range v.members {
			items.WriteString(tplUse("", m))
		}
		return fmt.Sprintf("%s={{range %s}}%s{{$.event}};{{else}}none;{{end}}", v.name, path, items.String())
	}
	var members strings.Builder
	for _, m := range v.members {
		members.WriteString(tplUse(path, m))
	}
	return members.String()
}

func TestPublicViewRejectsOperatorOnlyNames(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		event        domain.EventType
		text         string
		operatorOnly string
	}{
		{name: "run", event: domain.EventSessionCompleted, text: `{{.run.attempt}}`, operatorOnly: "run"},
		{name: "agent title", event: domain.EventAgentMessage, text: `{{.title}}`, operatorOnly: "title"},
		{name: "agent body", event: domain.EventAgentMessage, text: `{{.body}}`, operatorOnly: "body"},
		{name: "agent category", event: domain.EventAgentMessage, text: `{{if .category}}{{.category}}{{else}}none{{end}}`, operatorOnly: "category"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if _, err := Compile(tplSource(RoleOperator, "", tplTemplates(tt.event, "", tt.text)), ""); err != nil {
				t.Fatalf("Compile(operator, %q) = %v, want nil", tt.text, err)
			}
			_, err := Compile(tplSource(RolePublic, "", tplTemplates(tt.event, "", tt.text)), "")

			ce := tplCheckError(t, err)
			if want := tplField(tt.event, ""); ce.Field != want {
				t.Errorf("Compile(public, %q) Field = %q, want %q", tt.text, ce.Field, want)
			}
			for _, token := range []string{tt.operatorOnly, "operator-only"} {
				if !tplMentions(ce.Message, token) {
					t.Errorf("Compile(public, %q) Message = %q, want it to mention %q", tt.text, ce.Message, token)
				}
			}
		})
	}
}

func TestPublicViewHoldsNoRunOrIdentifiers(t *testing.T) {
	t.Parallel()

	var runValues []string
	for _, m := range runValue.members {
		if text, ok := m.example.(string); ok && m.name != "sent_at" {
			runValues = append(runValues, text)
		}
	}
	forbiddenKeys := []string{"run", "issue_id", "notification_id", "id", "identifier"}

	for _, event := range domain.EventTypes() {
		for _, variant := range tplVariants(event) {
			t.Run(string(event)+"/"+variant, func(t *testing.T) {
				t.Parallel()

				values, _ := offered(RolePublic, event, variant)
				set := tplMustCompile(t, tplSource(RolePublic, "", tplTemplates(event, variant, tplAllNames(values))))

				for _, profile := range []Profile{ProfileFull, ProfileBare, ProfileUnknown} {
					view := syntheticView(RolePublic, event, variant, profile)
					for _, key := range forbiddenKeys {
						if _, ok := view[key]; ok {
							t.Errorf("syntheticView(public, %s, %q, %d) holds %q, want it absent", event, variant, profile, key)
						}
					}
					out, ok := set.Render(event, variant, profile)
					if !ok {
						t.Fatalf("Render(%s, %q, %d) ok = false, want true", event, variant, profile)
					}
					for _, leaked := range runValues {
						if strings.Contains(out, leaked) {
							t.Errorf("Render(%s, %q, %d) = %q, want no run value %q", event, variant, profile, out, leaked)
						}
					}
				}
			})
		}
	}
}

func tplTurnsNotification(turns int) domain.Notification {
	return domain.Notification{
		Envelope: domain.NotificationEnvelope{EventType: domain.EventSessionCompleted, Identifier: "PROJ-1"},
		Message:  domain.NotificationMessage{Severity: "info", Facts: domain.SessionCompletedFacts{Turns: turns}},
	}
}

const tplAllCategories = `{{plural .turns "zero" "zero" "one" "one" "two" "two" "few" "few" "many" "many" "other" "other"}}`

func TestPluralSelectsTheCLDRCardinalForm(t *testing.T) {
	t.Parallel()

	counts := []int{0, 1, 2, 5, 11, 21, 101, -1, -2}
	tests := []struct {
		locale string
		want   []string
	}{
		{locale: "en", want: []string{"other", "one", "other", "other", "other", "other", "other", "one", "other"}},
		{locale: "de", want: []string{"other", "one", "other", "other", "other", "other", "other", "one", "other"}},
		{locale: "ru", want: []string{"many", "one", "few", "many", "many", "one", "one", "one", "few"}},
		{locale: "uk", want: []string{"many", "one", "few", "many", "many", "one", "one", "one", "few"}},
		{locale: "pl", want: []string{"many", "one", "few", "many", "many", "many", "many", "one", "few"}},
		{locale: "ar", want: []string{"zero", "one", "two", "few", "many", "many", "other", "one", "two"}},
	}
	for _, tt := range tests {
		t.Run(tt.locale, func(t *testing.T) {
			t.Parallel()

			set := tplMustCompile(t, tplSource(RoleOperator, tt.locale, tplTemplates(domain.EventSessionCompleted, "", tplAllCategories)))

			for i, count := range counts {
				got, ok := set.Text(tplTurnsNotification(count), nil)
				if !ok || got != tt.want[i] {
					t.Errorf("Text(plural %s, count %d) = %q, %v, want %q, true", tt.locale, count, got, ok, tt.want[i])
				}
			}
		})
	}
}

func TestPluralPrintsOtherForACategoryWithoutAForm(t *testing.T) {
	t.Parallel()

	const withoutMany = `{{plural .turns "one" "one" "two" "two" "few" "few" "other" "other"}}`
	const withMany = `{{plural .turns "one" "one" "two" "two" "few" "few" "many" "many" "other" "other"}}`
	tests := []struct {
		name string
		text string
		want string
	}{
		{name: "a million under br without many", text: withoutMany, want: "other"},
		{name: "a million under br with many", text: withMany, want: "many"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			set := tplMustCompile(t, tplSource(RoleOperator, "br", tplTemplates(domain.EventSessionCompleted, "", tt.text)))

			got, ok := set.Text(tplTurnsNotification(1_000_000), nil)
			if !ok || got != tt.want {
				t.Errorf("Text(br, count 1000000) = %q, %v, want %q, true", got, ok, tt.want)
			}
		})
	}
}

func TestPluralRejectsBadCategoryLists(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		locale   string
		text     string
		mentions []string
	}{
		{name: "required category missing under en", text: `{{plural .turns "other" "x"}}`, mentions: []string{"en", "one"}},
		{name: "every missing category under ru named", locale: "ru", text: `{{plural .turns "one" "a" "other" "b"}}`, mentions: []string{"ru", "few", "many"}},
		{name: "category outside CLDR", text: `{{plural .turns "several" "x" "other" "y"}}`, mentions: []string{"several"}},
		{name: "category repeated", text: `{{plural .turns "one" "a" "one" "b" "other" "c"}}`, mentions: []string{"one"}},
		{name: "other missing", text: `{{plural .turns "one" "a"}}`, mentions: []string{"other"}},
		{name: "category that is a name", text: `{{plural .turns .issue "x" "other" "y"}}`, mentions: []string{"literal"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := Compile(tplSource(RoleOperator, tt.locale, tplTemplates(domain.EventSessionCompleted, "", tt.text)), "")

			ce := tplCheckError(t, err)
			if want := tplField(domain.EventSessionCompleted, ""); ce.Field != want {
				t.Errorf("Compile(%q) Field = %q, want %q", tt.text, ce.Field, want)
			}
			for _, token := range tt.mentions {
				if !tplMentions(ce.Message, token) {
					t.Errorf("Compile(%q) Message = %q, want it to mention %q", tt.text, ce.Message, token)
				}
			}
		})
	}
}

func TestRenderMatrixEveryViewValueCompilesAndRenders(t *testing.T) {
	t.Parallel()

	for _, role := range []Role{RoleOperator, RolePublic} {
		for _, event := range domain.EventTypes() {
			for _, variant := range tplVariants(event) {
				t.Run(fmt.Sprintf("role %d/%s/%s", role, event, variant), func(t *testing.T) {
					t.Parallel()

					values, _ := offered(role, event, variant)
					set := tplMustCompile(t, tplSource(role, "", tplTemplates(event, variant, tplAllNames(values))))
					shown := []string{variant}
					if variant == "" && len(Cases(event)) > 0 {
						shown = Cases(event)
					}

					for _, caseName := range shown {
						for _, profile := range []Profile{ProfileFull, ProfileBare, ProfileUnknown} {
							out, ok := set.Render(event, caseName, profile)
							if !ok || strings.TrimSpace(out) == "" {
								t.Errorf("Render(%s, %q, %d) = %q, %v, want non-blank, true", event, caseName, profile, out, ok)
							}
							wantCase := caseName
							if variant == "" && profile == ProfileUnknown {
								wantCase = unknownValue
							}
							if caseName != "" && !strings.Contains(out, "case="+wantCase+";") {
								t.Errorf("Render(%s, %q, %d) = %q, want it to hold %q", event, caseName, profile, out, "case="+wantCase+";")
							}
						}
					}
				})
			}
		}
	}
}

var tplCIFailure = domain.CIFailureFacts{
	Ref: "abc", Attempts: 2, FailingCount: 1,
	Checks: []domain.CICheckFacts{{Name: "build", Conclusion: "failure", DetailsURL: "https://ci/1", Failing: true}, {Name: "lint", Conclusion: "success"}},
}

var tplFacts = map[string]domain.MessageFacts{
	"session.started":                               domain.SessionStartedFacts{},
	"session.completed":                             domain.SessionCompletedFacts{Turns: 2},
	"session.stopped":                               domain.SessionStoppedFacts{Turns: 2, Reason: "blocked"},
	"session.failed":                                domain.SessionFailedFacts{RetryScheduled: true, NextAttempt: 2},
	"escalation.ci_failure/exhausted":               tplCIFailure,
	"escalation.ci_failure/triage":                  domain.TriageEscalationFacts{Ref: "abc"},
	"escalation.ci_failure/handoff":                 domain.HandoffEscalationFacts{CIFailureFacts: tplCIFailure, Reason: "limit_reached"},
	"escalation.review_comments/exhausted":          domain.ReviewEscalationFacts{PRNumber: 7, Branch: "b", Turns: 2},
	"escalation.review_comments/triage":             domain.TriageEscalationFacts{PRNumber: 7},
	"escalation.bot_review/exhausted":               domain.BotReviewEscalationFacts{PRNumber: 7, Turns: 2},
	"escalation.bot_review/triage":                  domain.TriageEscalationFacts{PRNumber: 7},
	"escalation.merge_conflicts/exhausted":          domain.MergeConflictFacts{PRNumber: 7, Attempts: 3},
	"escalation.merge_conflicts/triage":             domain.TriageEscalationFacts{PRNumber: 7},
	"escalation.auto_merge":                         domain.AutoMergeEscalationFacts{PRNumber: 7, Turns: 2},
	"escalation.merge_completion/transition_failed": domain.MergeCompletionFacts{Owner: "o", Repo: "r", PRNumber: 7, TargetState: "Done", Attempts: 2},
	"escalation.merge_completion/missing_sha":       domain.MergeCompletionMissingSHAFacts{Owner: "o", Repo: "r", PRNumber: 7, TargetState: "Done"},
	"auto_merge.merged":                             domain.AutoMergedFacts{Owner: "o", Repo: "r", PRNumber: 7, Strategy: "squash", SHA: "abc"},
	"budget.held": domain.BudgetHeldFacts{
		Reason: domain.BudgetHoldReasonMoney, UsedSessions: 1, BudgetSessions: 2, UsedTokens: new(int64(5)), BudgetTokens: 10,
		UsedUSD: new(1.5), BudgetUSD: 2, StoppedInFlight: new(1),
	},
	"handoff.held":       domain.HandoffHeldFacts{Ref: "abc", PRNumber: 7, Limit: 2 * time.Hour},
	"stage.advanced":     domain.StageFacts{},
	"stage.not_advanced": domain.StageFacts{},
	"agent.message":      nil,
}

func tplShape(v any) string {
	switch x := v.(type) {
	case map[string]any:
		parts := make([]string, 0, len(x))
		for _, key := range slices.Sorted(maps.Keys(x)) {
			parts = append(parts, key+":"+tplShape(x[key]))
		}
		return "{" + strings.Join(parts, ",") + "}"
	case []map[string]any:
		if len(x) == 0 {
			return "[]{}"
		}
		return "[]" + tplShape(x[0])
	case []string:
		if x == nil {
			return "nil []string"
		}
	}
	return fmt.Sprintf("%T", v)
}

func TestViewDriftBuilderAndSyntheticViewsAgree(t *testing.T) {
	t.Parallel()

	for _, role := range []Role{RoleOperator, RolePublic} {
		for _, event := range domain.EventTypes() {
			for _, variant := range tplVariants(event)[min(1, len(Cases(event))):] {
				t.Run(fmt.Sprintf("role %d/%s/%s", role, event, variant), func(t *testing.T) {
					t.Parallel()

					facts, ok := tplFacts[strings.TrimSuffix(string(event)+"/"+variant, "/")]
					if !ok {
						t.Fatalf("no facts fixture for event %s case %q", event, variant)
					}
					n := domain.Notification{
						Envelope: domain.NotificationEnvelope{EventType: event, IssueID: "id-1", Identifier: "PROJ-1"},
						Message:  domain.NotificationMessage{Severity: "info", Title: "t", Body: "b", Category: "progress", Facts: facts},
					}

					built, err := buildView(role, n)
					if err != nil {
						t.Fatalf("buildView(%d, %s/%s) = %v, want nil", role, event, variant, err)
					}

					got, want := tplShape(built), tplShape(syntheticView(role, event, variant, ProfileFull))
					if got != want {
						t.Errorf("buildView(%d, %s/%s) shape = %s, want the synthetic shape %s", role, event, variant, got, want)
					}
				})
			}
		}
	}
}
