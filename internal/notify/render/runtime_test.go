package render_test

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"log/slog"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/notify/render"
)

type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func runtimeNote(event domain.EventType, identifier, displayID string, facts domain.MessageFacts) domain.Notification {
	return domain.Notification{
		Envelope: domain.NotificationEnvelope{EventType: event, IssueID: "id-" + identifier, Identifier: identifier, DisplayID: displayID},
		Message:  domain.NotificationMessage{Severity: "info", Facts: facts},
	}
}

func compileRuntimeSet(t *testing.T, role render.Role, escape func(string) string, event domain.EventType, template any) *render.Templates {
	t.Helper()

	set, err := render.Compile(render.Source{
		Field:       "notifications[0]",
		Kind:        "notifier",
		Role:        role,
		SendsText:   true,
		Events:      domain.EventTypes(),
		Templates:   map[string]any{string(event): template},
		EscapeValue: escape,
	}, "")
	if err != nil {
		t.Fatalf("Compile(%s: %v) = %v, want nil", event, template, err)
	}
	return set
}

func TestEscapeValueApplication(t *testing.T) {
	t.Parallel()

	wrap := func(s string) string { return "<" + s + ">" }
	completed := domain.SessionCompletedFacts{Elapsed: 62 * time.Second, Turns: 3}
	ci := domain.CIFailureFacts{Ref: "9f2c1ab", FailingCount: 2, Checks: []domain.CICheckFacts{
		{Name: "build", Conclusion: "failure", Failing: true},
		{Name: "docs", Conclusion: "success"},
		{Name: "lint", Conclusion: "failure", Failing: true},
	}}

	tests := []struct {
		name        string
		event       domain.EventType
		facts       domain.MessageFacts
		template    any
		want        string
		wantBuiltin bool
	}{
		{name: "string value", event: domain.EventSessionCompleted, facts: completed, template: `{{ .issue }}`, want: "<PROJ-1>"},
		{name: "int printed as its digits", event: domain.EventSessionCompleted, facts: completed, template: `{{ .turns }}`, want: "<3>"},
		{name: "function result", event: domain.EventSessionCompleted, facts: completed, template: `{{ duration .elapsed_seconds }}`, want: "<1m2s>"},
		{
			name: "dot inside range", event: domain.EventEscalationCIFailure, facts: ci,
			template: map[string]any{"exhausted": `{{ range .failing_check_names }}{{ . }};{{ else }}none{{ end }}`}, want: "<build>;<lint>;",
		},
		{name: "literal text stays as written", event: domain.EventSessionCompleted, facts: completed, template: `at {{ .issue }} done`, want: "at <PROJ-1> done"},
		{name: "sortie.default inserted unescaped", event: domain.EventSessionCompleted, facts: completed, template: `{{ template "sortie.default" $ }}`, wantBuiltin: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			n := runtimeNote(tt.event, "PROJ-1", "", tt.facts)
			set := compileRuntimeSet(t, render.RoleOperator, wrap, tt.event, tt.template)
			want := tt.want
			if tt.wantBuiltin {
				want = render.Notification(n).Operator
			}

			got, ok := set.Text(n, nil)

			if !ok || got != want {
				t.Errorf("Text(%s) = %q, %v, want %q, true", tt.template, got, ok, want)
			}
		})
	}
}

func TestOutputLimit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		template string
		want     string
	}{
		{
			name:     "two-byte rune straddling the limit is dropped",
			template: strings.Repeat("a", render.OutputLimit-1) + "é" + "tail",
			want:     strings.Repeat("a", render.OutputLimit-1),
		},
		{
			name:     "four-byte rune straddling the limit is dropped",
			template: strings.Repeat("a", render.OutputLimit-2) + "😀" + "tail",
			want:     strings.Repeat("a", render.OutputLimit-2),
		},
		{
			name:     "rune ending at the limit is kept",
			template: strings.Repeat("a", render.OutputLimit-2) + "é" + "tail",
			want:     strings.Repeat("a", render.OutputLimit-2) + "é",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			n := runtimeNote(domain.EventSessionCompleted, "PROJ-1", "", domain.SessionCompletedFacts{})
			set := compileRuntimeSet(t, render.RoleOperator, nil, domain.EventSessionCompleted, tt.template)

			got, ok := set.Text(n, nil)

			if !ok || got != tt.want {
				t.Errorf("Text(%d-byte template) = %d bytes, %v, want %d bytes, true", len(tt.template), len(got), ok, len(tt.want))
			}
			if len(got) > render.OutputLimit || !utf8.ValidString(got) {
				t.Errorf("Text(%d-byte template) = %d bytes, valid UTF-8 %v, want at most %d bytes and valid UTF-8",
					len(tt.template), len(got), utf8.ValidString(got), render.OutputLimit)
			}
		})
	}
}

func TestFallback(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		role      render.Role
		facts     domain.MessageFacts
		displayID string
		template  string
		marker    string
	}{
		{
			name:     "view builder lacks a name the template prints",
			role:     render.RoleOperator,
			facts:    domain.SessionFailedFacts{},
			template: `{{ .turns }}`,
			marker:   "error=",
		},
		{
			name:      "result holds only white space",
			role:      render.RolePublic,
			facts:     domain.SessionCompletedFacts{},
			displayID: " ",
			template:  `{{ .issue }}`,
			marker:    "fallback_reason=empty",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var logs lockedLog
			logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			set := compileRuntimeSet(t, tt.role, nil, domain.EventSessionCompleted, tt.template)
			send := func(identifier string) {
				t.Helper()
				n := runtimeNote(domain.EventSessionCompleted, identifier, tt.displayID, tt.facts)
				want := render.Notification(n).Operator
				if tt.role == render.RolePublic {
					want = render.Notification(n).Public
				}
				if got, ok := set.Text(n, logger); !ok || got != want {
					t.Errorf("Text(%s) = %q, %v, want the built-in text %q, true", identifier, got, ok, want)
				}
			}

			send("P-1")
			send("P-2")
			send("P-3")
			first := logs.String()
			set.Rearm()
			send("P-4")
			second := logs.String()

			if got := strings.Count(first, tt.marker); got != 1 || !strings.Contains(first, "issue_identifier=P-1") {
				t.Errorf("records with %q after three fallbacks = %d, first for P-1 %v, want 1 for P-1", tt.marker, got, strings.Contains(first, "issue_identifier=P-1"))
			}
			if got := strings.Count(second, tt.marker); got != 2 || strings.Count(second, "issue_identifier=P-4") != 1 {
				t.Errorf("records with %q after Rearm and one more fallback = %d, want 2 with one for P-4", tt.marker, got)
			}
		})
	}
}

const (
	ruleVariable   = "only $ is a variable, and declarations and assignments are refused"
	ruleTemplate   = "the only template is sortie.default, which Compile defines, and define and block are refused"
	ruleConstructs = "nodes outside the construct list are refused"
	ruleCondition  = "a condition tests a bool, a string, or a list name"
	ruleRange      = "range runs over one list name of the view"
	ruleViewData   = "the view holds only maps, slices, strings, ints, floats, and bools"
	ruleLiterals   = "number, bool, and nil literals are refused"
	ruleChain      = "chained access and arguments to a name are refused"
	ruleCall       = "only duration, usd, join, plural, and select are callable, with arity and argument kinds checked"
	ruleTotal      = "the callable functions are total"
	ruleFixedSet   = "the function set is fixed by Sortie"
	ruleBanned     = "index, slice, len, call, and the comparison functions are refused"
	rulePrint      = "an action prints only a string or an int"
	ruleBreak      = "break and continue are accepted only inside range, which the parser enforces"
	ruleViewName   = "reachable only when the view builder omits a name the table declares, which Text contains by falling back"
)

var evaluatorErrorSiteRules = map[string]string{
	"undefined variable: %s": ruleVariable,

	"template: no template %q associated with template %q": ruleTemplate,
	"%q is an incomplete or empty template":                ruleTemplate,
	"template %q not defined":                              ruleTemplate,
	"exceeded maximum template depth (%v)":                 ruleTemplate,

	"break":    ruleBreak,
	"continue": ruleBreak,

	"unknown node: %s":                                          ruleConstructs,
	"internal error: no fields in evalChainNode":                ruleChain,
	"indirection through explicit nil in %s":                    ruleChain,
	"can't give argument to non-function %s":                    ruleChain,
	"%s has arguments but cannot be invoked as function":        ruleChain,
	"%s is not a method but has arguments":                      ruleChain,
	"can't evaluate command %q":                                 ruleConstructs,
	"nil is not a command":                                      ruleLiterals,
	"%s overflows int":                                          ruleLiterals,
	"evalEmptyInterface: nil (can't happen)":                    ruleLiterals,
	"can't handle %s for arg of type %s":                        ruleLiterals,
	"can't handle assignment of %s to empty interface argument": ruleLiterals,

	"if/with can't use %v": ruleCondition,

	"can't use %v to iterate over more than one variable": ruleRange,
	"can't use %v iterate over more than one variable":    ruleRange,
	"range over send-only channel %v":                     ruleRange,
	"range can't iterate over %v":                         ruleRange,

	"nil data; no entry for key %q":               ruleViewName,
	"map has no entry for key %q":                 ruleViewName,
	"nil pointer evaluating %s.%s":                ruleViewData,
	"%s is an unexported field of struct type %s": ruleViewData,
	"can't evaluate field %s in type %s":          ruleViewData,
	"dereference of nil pointer of type %s":       ruleViewData,
	"cannot assign nil to %s":                     ruleViewData,
	"wrong type for value; expected %s; got %s":   ruleViewData,
	"invalid value; expected %s":                  ruleViewData,
	"value is nil; should be of type %s":          ruleViewData,
	"value has type %s; should be %s":             ruleViewData,
	"can't print %s of type %s":                   rulePrint,

	"%q is not a defined function":                         ruleCall,
	"wrong number of args for %s: want at least %d got %d": ruleCall,
	"wrong number of args for %s: want %d got %d":          ruleCall,
	"expected bool; found %s":                              ruleCall,
	"expected string; found %s":                            ruleCall,
	"expected integer; found %s":                           ruleCall,
	"expected unsigned integer; found %s":                  ruleCall,
	"expected float; found %s":                             ruleCall,
	"expected complex; found %s":                           ruleCall,
	"error calling %s: %w":                                 ruleTotal,
	"%v":                                                   ruleTotal,
	"non-literal fmt.Errorf(format)":                       ruleTotal,

	"function name %q is not a valid identifier":                                    ruleFixedSet,
	"invalid function signature for %s: second return value should be error; is %s": ruleFixedSet,
	"function %s has %d return values; should be 1 or 2":                            ruleFixedSet,

	"cannot index slice/array with nil":                    ruleBanned,
	"cannot index slice/array with type %s":                ruleBanned,
	"index out of range: %d":                               ruleBanned,
	"index of untyped nil":                                 ruleBanned,
	"index of nil pointer":                                 ruleBanned,
	"can't index item of type %s":                          ruleBanned,
	"slice of untyped nil":                                 ruleBanned,
	"slice of nil pointer":                                 ruleBanned,
	"too many slice indexes: %d":                           ruleBanned,
	"cannot 3-index slice a string":                        ruleBanned,
	"can't slice item of type %s":                          ruleBanned,
	"invalid slice index: %d > %d":                         ruleBanned,
	"len of nil pointer":                                   ruleBanned,
	"len of type %s":                                       ruleBanned,
	"call of nil":                                          ruleBanned,
	"non-function %s of type %s":                           ruleBanned,
	"wrong number of args for %s: got %d want at least %d": ruleBanned,
	"wrong number of args for %s: got %d want %d":          ruleBanned,
	"arg %d: %w":                                           ruleBanned,
	"invalid type for comparison":                          ruleBanned,
	"missing argument for comparison":                      ruleBanned,
	"incompatible types for comparison: %v and %v":         ruleBanned,
	"non-comparable types %s: %v, %s: %v":                  ruleBanned,
	"non-comparable type %s: %v":                           ruleBanned,
}

func toolchainEvaluatorSites(t *testing.T) []string {
	t.Helper()

	out, err := exec.CommandContext(t.Context(), "go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatalf("go env GOROOT = %v, want the toolchain root", err)
	}
	root := strings.TrimSpace(string(out))

	var sites []string
	for _, name := range []string{"exec.go", "funcs.go"} {
		path := filepath.Join(root, "src", "text", "template", name)
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatalf("ParseFile(%q) = %v, want the text/template evaluator source", path, err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			callee := types.ExprString(call.Fun)
			if callee != "fmt.Errorf" && callee != "errors.New" && !strings.HasSuffix(callee, ".errorf") {
				return true
			}
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if format, err := strconv.Unquote(lit.Value); err == nil {
					sites = append(sites, format)
					return true
				}
			}
			sites = append(sites, "non-literal "+callee+"("+types.ExprString(call.Args[0])+")")
			return true
		})
	}
	return slices.Compact(slices.Sorted(slices.Values(sites)))
}

func TestEvaluatorErrorSites(t *testing.T) {
	t.Parallel()

	sites := toolchainEvaluatorSites(t)
	if len(sites) == 0 {
		t.Fatal("text/template evaluator error sites = none, want the sites of exec.go and funcs.go")
	}

	for _, site := range sites {
		if evaluatorErrorSiteRules[site] == "" {
			t.Errorf("text/template error site %q = no rule, want the profile rule that excludes it in evaluatorErrorSiteRules", site)
		}
	}
}
