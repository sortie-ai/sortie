package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/sortie-ai/sortie/internal/registry"
)

// mcpCompletenessAgentRoot is the directory holding one package
// subdirectory per agent kind. It is resolved from this source file's
// own location rather than from the working directory, because many
// tests in this package change the process working directory and this
// one runs in parallel with them.
var mcpCompletenessAgentRoot = func() string {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		return filepath.Join("..", "..", "internal", "agent")
	}
	return filepath.Join(filepath.Dir(thisFile), "..", "..", "internal", "agent")
}()

// mcpCompletenessRegistryImportPath is the import path the directory
// discovery step resolves the "registry" package qualifier from, per
// file, rather than assuming the literal identifier "registry".
const mcpCompletenessRegistryImportPath = "github.com/sortie-ai/sortie/internal/registry"

// mcpCompletenessAgenttestImportPath is the import path a kind's test
// file must import to call the shared conformance assertion.
const mcpCompletenessAgenttestImportPath = "github.com/sortie-ai/sortie/internal/agent/agenttest"

// mcpCompletenessAssertFuncName is the exported function name a
// kind's test files must call at least once.
const mcpCompletenessAssertFuncName = "AssertMCPInjection"

// resolveTestImportName returns the local identifier file binds to
// importPath, or "" when file does not import it. It reads only the
// file's own import declarations, so an aliased import is resolved
// correctly rather than assumed to keep its package name.
func resolveTestImportName(file *ast.File, importPath string) string {
	for _, imp := range file.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil || path != importPath {
			continue
		}
		if imp.Name != nil {
			return imp.Name.Name
		}
		segments := strings.Split(path, "/")
		return segments[len(segments)-1]
	}
	return ""
}

// registeredKindInFile returns the kind string a
// registry.Agents.Register or registry.Agents.RegisterWithMeta call
// in file names as its first argument, or "" when file contains
// neither call. The registry qualifier is resolved from file's own
// imports rather than assumed literal.
func registeredKindInFile(file *ast.File) string {
	alias := resolveTestImportName(file, mcpCompletenessRegistryImportPath)
	if alias == "" {
		return ""
	}

	kind := ""
	ast.Inspect(file, func(n ast.Node) bool {
		if kind != "" {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		outer, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		inner, ok := outer.X.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		ident, ok := inner.X.(*ast.Ident)
		if !ok || ident.Name != alias || inner.Sel.Name != "Agents" {
			return true
		}
		if outer.Sel.Name != "Register" && outer.Sel.Name != "RegisterWithMeta" {
			return true
		}
		if len(call.Args) == 0 {
			return true
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		unquoted, unquoteErr := strconv.Unquote(lit.Value)
		if unquoteErr != nil {
			return true
		}
		kind = unquoted
		return false
	})
	return kind
}

// discoverKindDirectories maps every registered kind string to its
// package directory, by parsing the non-test Go files directly under
// each immediate subdirectory of agentRoot for a
// registry.Agents.Register or RegisterWithMeta call. A kind string is
// not assumed to equal its directory name: claude-code registers under
// a directory named claude, so the directory is discovered from the
// registration call itself.
func discoverKindDirectories(fset *token.FileSet, agentRoot string) (map[string]string, error) {
	entries, err := os.ReadDir(agentRoot)
	if err != nil {
		return nil, err
	}

	kindDirs := make(map[string]string)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(agentRoot, entry.Name())
		goFiles, globErr := filepath.Glob(filepath.Join(dir, "*.go"))
		if globErr != nil {
			continue
		}
		for _, path := range goFiles {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			file, parseErr := parser.ParseFile(fset, path, nil, 0)
			if parseErr != nil {
				continue
			}
			if kind := registeredKindInFile(file); kind != "" {
				kindDirs[kind] = dir
			}
		}
	}
	return kindDirs, nil
}

// fileCallsAssertion reports whether a runnable test function's own
// body in file calls importAlias.funcName, where importAlias is file's
// local binding for importPath.
func fileCallsAssertion(file *ast.File, importPath, funcName string) bool {
	alias := resolveTestImportName(file, importPath)
	if alias == "" {
		return false
	}

	found := false
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || !isRunnableTestFunc(fn) {
			continue
		}
		if found {
			break
		}
		inspectForAssertCall(fn.Body, alias, funcName, &found)
	}
	return found
}

// isRunnableTestFunc reports whether fn is a function the test binary
// actually runs. It applies the toolchain's own two rules: the name is
// "Test" followed by nothing or by a rune that is not lower case, and
// the signature is one *testing.T parameter with no results. A
// declaration failing either rule is never executed, so an assertion
// inside it is not coverage, which is the whole point of the check
// this predicate guards.
func isRunnableTestFunc(fn *ast.FuncDecl) bool {
	if fn.Recv != nil || fn.Body == nil || !strings.HasPrefix(fn.Name.Name, "Test") {
		return false
	}
	if suffix := fn.Name.Name[len("Test"):]; suffix != "" {
		if r, _ := utf8.DecodeRuneInString(suffix); unicode.IsLower(r) {
			return false
		}
	}
	if fn.Type.Results != nil && len(fn.Type.Results.List) > 0 {
		return false
	}
	if fn.Type.Params == nil || len(fn.Type.Params.List) != 1 || len(fn.Type.Params.List[0].Names) > 1 {
		return false
	}
	star, ok := fn.Type.Params.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "T" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "testing"
}

// inspectForAssertCall sets *found when body calls the conformance
// assertion funcName through alias. Only a test function's own body
// is walked: a call sitting in a helper nothing runs would otherwise
// count as coverage, which is the failure this check exists to catch.
func inspectForAssertCall(body *ast.BlockStmt, alias, funcName string, found *bool) {
	ast.Inspect(body, func(n ast.Node) bool {
		if *found {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != funcName {
			return true
		}
		ident, ok := sel.X.(*ast.Ident)
		if !ok || ident.Name != alias {
			return true
		}
		*found = true
		return false
	})
}

// kindsMissingCoverage reports, in the order kinds are given, every
// kind whose registration call cannot be found under agentRoot, or
// whose package directory's _test.go files carry no call resolving to
// importPath.funcName. A kind present in kinds and covered by such a
// call is omitted from the result. The three completeness tests in
// this package (MCP injection, usage reporting, credential
// verification) share this walk and differ only in which assertion
// they require.
func kindsMissingCoverage(kinds []string, agentRoot, importPath, funcName string) []string {
	fset := token.NewFileSet()

	kindDirs, err := discoverKindDirectories(fset, agentRoot)
	if err != nil {
		return append([]string(nil), kinds...)
	}

	var missing []string
	for _, kind := range kinds {
		dir, ok := kindDirs[kind]
		if !ok {
			missing = append(missing, kind)
			continue
		}

		testFiles, globErr := filepath.Glob(filepath.Join(dir, "*_test.go"))
		if globErr != nil || len(testFiles) == 0 {
			missing = append(missing, kind)
			continue
		}

		covered := false
		for _, path := range testFiles {
			file, parseErr := parser.ParseFile(fset, path, nil, 0)
			if parseErr != nil {
				continue
			}
			if fileCallsAssertion(file, importPath, funcName) {
				covered = true
				break
			}
		}
		if !covered {
			missing = append(missing, kind)
		}
	}
	return missing
}

// mcpCompletenessRegisteredKinds snapshots registry.Agents.Kinds() at
// package initialization, once main's own blank imports have run
// their init() functions but before any test body executes. Reading
// the registry from inside the test function body instead would let
// this test observe test-only kinds a sibling test file registers
// into the same process-wide registry.Agents singleton from within
// its own test body (closer_test.go's registerCloseableAdapters
// registers "closeable-mock" this way), which is not one of the
// shipped adapters main.go's blank imports produce.
var mcpCompletenessRegisteredKinds = registry.Agents.Kinds()

// TestEveryAgentKindHasMCPInjectionCoverage enumerates every agent
// kind registry.Agents held once main's own blank imports had run,
// and fails by name when a registered kind whose MCPDialect delivers
// tools has no test file calling
// agenttest.AssertMCPInjection against its own package. This closes
// the hole a hand-maintained list of "the six known kinds" would
// reopen on a seventh adapter: a kind that is declared and registered
// but never checked against its real launch surface.
func TestEveryAgentKindHasMCPInjectionCoverage(t *testing.T) {
	t.Parallel()

	var delivering []string
	for _, kind := range mcpCompletenessRegisteredKinds {
		if meta, _ := registry.Agents.Meta(kind); meta.MCPDialect.DeliversTools() {
			delivering = append(delivering, kind)
		}
	}
	if len(delivering) == 0 {
		t.Fatal("no registered agent kind declares an MCP dialect that delivers tools, want at least the built-in adapters main.go blank-imports")
	}

	missing := kindsMissingCoverage(delivering, mcpCompletenessAgentRoot, mcpCompletenessAgenttestImportPath, mcpCompletenessAssertFuncName)
	if len(missing) != 0 {
		t.Errorf("agent kind(s) %v have no test file calling agenttest.AssertMCPInjection against their own package", missing)
	}
}

// writeFixtureFile writes content to dir/name, creating dir if needed.
func writeFixtureFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("MkdirAll(%q): %v", dir, err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile(%q): %v", path, err)
	}
}

// fixtureCoveredKindRegister registers "covered-kind" from a
// directory named "covered-dir", deliberately not matching the kind
// string, mirroring claude-code/claude.
const fixtureCoveredKindRegister = `package covereddir

import "github.com/sortie-ai/sortie/internal/registry"

func init() {
	registry.Agents.Register("covered-kind", newCoveredAdapter)
}
`

const fixtureCoveredKindTest = `package covereddir

import (
	"testing"

	"github.com/sortie-ai/sortie/internal/agent/agenttest"
)

func TestFixtureConformance(t *testing.T) {
	agenttest.AssertMCPInjection(t, "mcp_servers_json", "/tmp/mcp.json", agenttest.MCPLaunchSurface{})
}
`

// fixtureUncoveredKindRegister registers "uncovered-kind" from a
// directory whose test files never call AssertMCPInjection.
const fixtureUncoveredKindRegister = `package uncovereddir

import "github.com/sortie-ai/sortie/internal/registry"

func init() {
	registry.Agents.RegisterWithMeta("uncovered-kind", newUncoveredAdapter, registry.AgentMeta{})
}
`

const fixtureUncoveredKindTest = `package uncovereddir

import "testing"

func TestFixtureSomethingElse(t *testing.T) {
	_ = t
}
`

// fixtureHelperOnlyKindRegister registers "helper-only-kind" from a
// directory whose test file calls AssertMCPInjection only from a
// helper no test runs.
const fixtureHelperOnlyKindRegister = `package helperonlydir

import "github.com/sortie-ai/sortie/internal/registry"

func init() {
	registry.Agents.RegisterWithMeta("helper-only-kind", newHelperOnlyAdapter, registry.AgentMeta{})
}
`

const fixtureHelperOnlyKindTest = `package helperonlydir

import (
	"testing"

	"github.com/sortie-ai/sortie/internal/agent/agenttest"
)

func assertNothingRunsThis(t *testing.T) {
	agenttest.AssertMCPInjection(t, "mcp_servers_json", "/tmp/mcp.json", agenttest.MCPLaunchSurface{})
}

func Testlowercase(t *testing.T) {
	agenttest.AssertMCPInjection(t, "mcp_servers_json", "/tmp/mcp.json", agenttest.MCPLaunchSurface{})
}

func TestWrongSignature(b *testing.B) {
	agenttest.AssertMCPInjection(b, "mcp_servers_json", "/tmp/mcp.json", agenttest.MCPLaunchSurface{})
}

func TestFixtureUnrelated(t *testing.T) {
	_ = t
}
`

// TestKindsMissingMCPInjectionCoverage proves the completeness
// mechanism itself can fail: a synthetic kind registered under a
// directory name that does not match its kind string, but whose test
// file calls AssertMCPInjection, is not reported; a kind whose test
// file never calls it is reported by name; a kind whose only calls
// sit in declarations the test binary never runs -- a helper, a
// lower-case suffix, a non-T signature -- is reported too, since an
// unreachable assertion is not coverage; and a kind with no
// registration anywhere under the fixture root is reported by name.
func TestKindsMissingMCPInjectionCoverage(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeFixtureFile(t, filepath.Join(root, "covered-dir"), "register.go", fixtureCoveredKindRegister)
	writeFixtureFile(t, filepath.Join(root, "covered-dir"), "register_test.go", fixtureCoveredKindTest)
	writeFixtureFile(t, filepath.Join(root, "uncovered-dir"), "register.go", fixtureUncoveredKindRegister)
	writeFixtureFile(t, filepath.Join(root, "uncovered-dir"), "register_test.go", fixtureUncoveredKindTest)
	writeFixtureFile(t, filepath.Join(root, "helper-only-dir"), "register.go", fixtureHelperOnlyKindRegister)
	writeFixtureFile(t, filepath.Join(root, "helper-only-dir"), "register_test.go", fixtureHelperOnlyKindTest)
	// "missing-kind" is registered nowhere under root.

	kinds := []string{"covered-kind", "uncovered-kind", "helper-only-kind", "missing-kind"}
	got := kindsMissingCoverage(kinds, root, mcpCompletenessAgenttestImportPath, mcpCompletenessAssertFuncName)

	want := []string{"uncovered-kind", "helper-only-kind", "missing-kind"}
	if len(got) != len(want) {
		t.Fatalf("kindsMissingCoverage(%v, %q) = %v, want %v", kinds, root, got, want)
	}
	for i, k := range want {
		if got[i] != k {
			t.Errorf("kindsMissingCoverage(%v, %q)[%d] = %q, want %q", kinds, root, i, got[i], k)
		}
	}
}
