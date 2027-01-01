package server

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/sortie-ai/sortie/internal/auth"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/orchestrator"
	"github.com/sortie-ai/sortie/internal/runstats"
	"github.com/sortie-ai/sortie/internal/storage"
)

const (
	defaultAPIHost = "127.0.0.1"
	defaultAPIPort = "7678"
)

const apiDescription = "Read and control a running Sortie orchestrator. The API serves its current state, run history, usage statistics and prices, " +
	"accepts a few operator actions, and streams changes and agent events as they happen.\n\n" +
	"## Authentication\n\n" +
	"The health probes, sign-in, and the link exchange are served to every caller without a credential. Every other route of this API identifies its caller first.\n\n" +
	"- A caller with a credential sends an API token as `Authorization: Bearer <token>`, or the session cookie that sign-in and the link exchange set.\n" +
	"- While authentication is off, a caller without a credential is served as an `operator` when `server.trust_network` is `true`, " +
	"or when the database comes from an earlier release that had no authentication.\n" +
	"- Such a caller must name an IP address, `localhost`, or a name from `server.allowed_hosts` or `server.public_url` in the `Host` header. " +
	"A database from an earlier release is exempt until `server.allowed_hosts` is set.\n" +
	"- A `GET` request needs the `viewer` role, and every other request needs the `operator` role. " +
	"The exceptions are the routes under `/api/v1/users` and `/api/v1/service-accounts`, which need the `admin` role, sign-out, which needs a credential with any role or none, " +
	"and the personal API token routes under `/api/v1/auth/tokens`, which need the session cookie and no role.\n" +
	"- `401` means that the request needs a credential, that its API token is not valid, or that a sign-in or a link was refused.\n" +
	"- While setup is incomplete, the `401` with the code `authentication_required` of a caller that has to complete it carries `setup`: " +
	"`command` when `sortie admin` reaches this Sortie, and `file` when setup uses the token in the setup file.\n" +
	"- `403` means that the caller may not make the request: its role is too low, a personal API token route got an API token or another caller without a session, " +
	"the host name is not allowed without a credential, " +
	"a page on another origin sent the request, a state-changing request with the session cookie had neither a `Sec-Fetch-Site` nor an `Origin` header, " +
	"or the request carried a credential and Sortie could not tell that it was sent over HTTPS. " +
	"The error `code` says which.\n\n" +
	"## Errors\n\n" +
	"A failed request returns an `error` object with a machine-readable `code` and a human-readable `message`, " +
	"unless the route documents its own response body. Treat a code you do not know by its HTTP status.\n\n" +
	"## Compatibility\n\n" +
	"Within `v1`, a release only adds to the API.\n\n" +
	"- Ignore response members, enumerated values and event names you do not know.\n" +
	"- Anything to be removed is first marked `deprecated` and stays, unchanged, for at least 60 days.\n" +
	"- A fix for a security or correctness defect in the contract is the only change made without that notice, and the changelog announces it.\n" +
	"- A route marked `x-stability-level` is not yet stable and may change in any release.\n" +
	"- Message and display text may be reworded in any release, so branch on codes and enumerated values."

const sessionCookieDescription = "The cookie that sign-in and the link exchange set. " +
	"The number in its name is the port of the address you open, so the name shown here fits the default address. " +
	"An address without a port counts as port 80, or 443 when the cookie is `Secure`. " +
	"Over HTTPS the name starts with `__Host-` and the cookie is `Secure`. Over plain HTTP the name has no prefix and the cookie is not `Secure`, " +
	"which Sortie accepts only for `localhost`, a loopback IP address, or with `server.allow_insecure_transport: true`. " +
	"HTTPS means TLS to Sortie, but what a proxy listed in `server.trusted_proxies` reports about the scheme of its client counts first.\n\n" +
	"A state-changing request with the cookie needs a `Sec-Fetch-Site` or an `Origin` header, except sign-in and the link exchange. " +
	"Without both, Sortie refuses it with the `code` `origin_required`.\n\n" +
	"A session ends 12 hours after the last request that extended it (up to 5 minutes sooner), 7 days after it starts, " +
	"on sign-out, or when its user is disabled or sets a new password. " +
	"A request with the header `" + automaticHeader + "` does not extend it, and neither does `GET /api/v1/events`."

// The document's top-level fields are written in the order the OpenAPI
// specification lists them, which a map cannot keep.
type openAPIDocument struct {
	OpenAPI      string          `json:"openapi"`
	Info         openAPIInfo     `json:"info"`
	Servers      []openAPIServer `json:"servers"`
	Paths        map[string]any  `json:"paths"`
	Components   map[string]any  `json:"components"`
	Tags         []openAPITag    `json:"tags"`
	ExternalDocs map[string]any  `json:"externalDocs"`
}

type openAPITag struct {
	Name string `json:"name"`
}

type openAPIInfo struct {
	Title       string         `json:"title"`
	Description string         `json:"description"`
	License     map[string]any `json:"license"`
	Version     string         `json:"version"`
}

type openAPIOperation struct {
	Tags           []string       `json:"tags"`
	Summary        string         `json:"summary"`
	Description    string         `json:"description"`
	Parameters     []any          `json:"parameters,omitempty"`
	RequestBody    map[string]any `json:"requestBody,omitempty"`
	Responses      map[string]any `json:"responses"`
	Deprecated     bool           `json:"deprecated,omitempty"`
	StabilityLevel string         `json:"x-stability-level,omitempty"`

	Security []map[string][]string `json:"security,omitempty"`
}

type openAPIServer struct {
	URL         string         `json:"url"`
	Description string         `json:"description"`
	Variables   map[string]any `json:"variables"`
}

var updateContract = flag.Bool("update", false, "rewrite the generated API contract files")

var (
	timeType          = reflect.TypeFor[time.Time]()
	reactionCheckType = reflect.TypeFor[reactionCheckResponse]()
	runEventType      = reflect.TypeFor[runEventResponse]()
	agentEventType    = reflect.TypeFor[agentEventFrame]()
	jsonMarshalerType = reflect.TypeFor[json.Marshaler]()
	textMarshalerType = reflect.TypeFor[encoding.TextMarshaler]()
)

type contractNode struct {
	ts     string
	schema map[string]any
}

type contractMember struct {
	name     string
	node     contractNode
	optional bool
}

type contract struct {
	members map[string][]contractMember
	goTypes map[string]reflect.Type
}

type jsonField struct {
	name     string
	typ      reflect.Type
	optional bool
	depth    int
}

var contractEnums = map[reflect.Type]map[string][]string{
	reflect.TypeFor[holdResponse]():        {"reason": holdReasonValues()},
	reflect.TypeFor[usageWindowResponse](): {"status": usageWindowStatusValues()},
	reflect.TypeFor[runstats.Spend]():      {"period": spendPeriodValues()},
	reflect.TypeFor[runstats.SpanReport](): {"period": spendPeriodValues()},
	reflect.TypeFor[userResponse]():        {"role": roleValues()},
	reflect.TypeFor[createUserRequest]():   {"role": roleValues()},
	reflect.TypeFor[changeRoleRequest]():   {"role": roleValues()},

	reflect.TypeFor[createServiceAccountRequest](): {"role": roleValues()},
	reflect.TypeFor[serviceAccountResponse]():      {"role": roleValues()},
	reflect.TypeFor[issueAPITokenRequest]():        {"role": roleValues()},
	reflect.TypeFor[apiTokenResponse]():            {"role": roleValues()},
	reflect.TypeFor[issuedAPITokenResponse]():      {"role": roleValues()},

	reflect.TypeFor[errorDetail]():    {"setup": {setupByCommand, setupByFile}},
	reflect.TypeFor[callerResponse](): {"role": roleValues()},
	reflect.TypeFor[stateResponse]():  {"sign_in_remedy": remedyValues()},
}

var contractNeverNull = map[reflect.Type][]string{
	reflect.TypeFor[stateResponse](): {"rate_limits"},
	reflect.TypeFor[usersResponse](): {"users"},

	reflect.TypeFor[serviceAccountsResponse](): {"service_accounts"},
	reflect.TypeFor[apiTokensResponse]():       {"tokens"},
	reflect.TypeFor[exposureResponse]():        {"unlisted_hosts"},
}

// Members come from types, not route rows, so a member's deprecation lives
// beside the type's other per-member tables.
var contractDeprecated = map[reflect.Type][]string{}

const notYetStableSentence = "This route is not yet stable and may change in any release."

var dateTime = contractNode{"string", map[string]any{"type": "string", "format": "date-time"}}

func primitive(ts, jsonType string) contractNode {
	return contractNode{ts, map[string]any{"type": jsonType}}
}

func enumNode(values []string) contractNode {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = strconv.Quote(v)
	}
	return contractNode{strings.Join(quoted, " | "), map[string]any{"type": "string", "enum": values}}
}

func holdReasonValues() []string {
	reasons := orchestrator.HoldReasons()
	values := make([]string, len(reasons))
	for i, r := range reasons {
		values[i] = string(r)
	}
	return values
}

func spendPeriodValues() []string {
	return []string{
		string(runstats.PeriodFiveMinutes),
		string(runstats.PeriodQuarterHour),
		string(runstats.PeriodHour),
		string(runstats.PeriodDay),
		string(runstats.PeriodMonth),
	}
}

func usageWindowStatusValues() []string {
	return []string{
		string(domain.UsageWindowAllowed),
		string(domain.UsageWindowWarning),
		string(domain.UsageWindowExhausted),
	}
}

func roleValues() []string {
	return []string{auth.RoleViewer.String(), auth.RoleOperator.String(), auth.RoleAdmin.String()}
}

func remedyValues() []string {
	return []string{
		string(auth.RemedySetupLink),
		string(auth.RemedyAuthOn),
		string(auth.RemedySetupFile),
		string(auth.RemedyStoppedSetupLink),
		string(auth.RemedyStoppedAuthOn),
	}
}

func declaredHoldReasons(t *testing.T) []string {
	t.Helper()

	const dir = "../orchestrator"
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%q): %v", dir, err)
	}
	var values []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, e.Name()), nil, 0)
		if err != nil {
			t.Fatalf("ParseFile(%q): %v", e.Name(), err)
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok || len(vs.Names) != len(vs.Values) {
					continue
				}
				if typ, ok := vs.Type.(*ast.Ident); !ok || typ.Name != "SkipReason" {
					continue
				}
				for i, name := range vs.Names {
					if name.Name == "SkipNone" || name.Name == "SkipIneligible" {
						continue
					}
					lit, ok := vs.Values[i].(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						t.Fatalf("%s is not a string literal", name.Name)
					}
					value, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatalf("Unquote(%s): %v", lit.Value, err)
					}
					values = append(values, value)
				}
			}
		}
	}
	return values
}

func nullable(n contractNode) contractNode {
	return contractNode{n.ts + " | null", map[string]any{"anyOf": []any{n.schema, map[string]any{"type": "null"}}}}
}

func newContract(roots ...reflect.Type) (*contract, error) {
	c := &contract{members: map[string][]contractMember{}, goTypes: map[string]reflect.Type{}}
	for _, root := range roots {
		if _, err := c.convert(root); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func (c *contract) convert(t reflect.Type) (contractNode, error) {
	if t.Kind() == reflect.Pointer {
		return c.convert(t.Elem())
	}
	if t == timeType {
		return dateTime, nil
	}
	if t != reactionCheckType && t != runEventType && t != agentEventType && (reflect.PointerTo(t).Implements(jsonMarshalerType) || reflect.PointerTo(t).Implements(textMarshalerType)) {
		return contractNode{}, fmt.Errorf("%v implements a marshaler interface", t)
	}

	switch k := t.Kind(); {
	case k == reflect.String:
		return primitive("string", "string"), nil
	case k == reflect.Bool:
		return primitive("boolean", "boolean"), nil
	case k >= reflect.Int && k <= reflect.Uint64:
		return primitive("number", "integer"), nil
	case k == reflect.Float32 || k == reflect.Float64:
		return primitive("number", "number"), nil
	case k == reflect.Interface:
		return contractNode{"unknown", map[string]any{}}, nil
	case k == reflect.Slice:
		e, err := c.convert(t.Elem())
		return contractNode{e.ts + "[]", map[string]any{"type": "array", "items": e.schema}}, err
	case k == reflect.Map:
		if t.Key() != reflect.TypeFor[string]() {
			return contractNode{}, fmt.Errorf("%v has a map key type other than string", t)
		}
		e, err := c.convert(t.Elem())
		return contractNode{"Record<string, " + e.ts + ">", map[string]any{"type": "object", "additionalProperties": e.schema}}, err
	case k == reflect.Struct:
		if t.Name() == "" {
			return contractNode{}, fmt.Errorf("%v is an unnamed struct type", t)
		}
		name, err := c.addStruct(t)
		return contractNode{name, map[string]any{"$ref": "#/components/schemas/" + name}}, err
	}
	return contractNode{}, fmt.Errorf("%v has unsupported kind %v", t, t.Kind())
}

func (c *contract) addStruct(t reflect.Type) (string, error) {
	name := strings.ToUpper(t.Name()[:1]) + t.Name()[1:]
	if prev, ok := c.goTypes[name]; ok {
		if prev != t {
			return "", fmt.Errorf("%v and %v both map to %s", prev, t, name)
		}
		return name, nil
	}
	c.goTypes[name] = t
	if t == reactionCheckType {
		c.members[name] = reactionCheckMembers()
		return name, nil
	}
	if t == runEventType || t == agentEventType {
		usage, err := c.convert(reflect.TypeFor[tokenInfo]())
		members := runEventMembers(usage)
		if t == agentEventType {
			members = slices.Insert(members, 0, contractMember{"dispatch_id", primitive("string", "string"), false})
		}
		c.members[name] = members
		return name, err
	}

	fields, err := jsonFields(t)
	if err != nil {
		return "", err
	}
	members := make([]contractMember, 0, len(fields))
	for _, f := range fields {
		n, err := c.convert(f.typ)
		if err != nil {
			return "", err
		}
		if values, ok := contractEnums[t][f.name]; ok {
			n = enumNode(values)
		}
		if k := f.typ.Kind(); !f.optional && !slices.Contains(contractNeverNull[t], f.name) && (k == reflect.Pointer || k == reflect.Slice || k == reflect.Map || k == reflect.Interface) {
			n = nullable(n)
		}
		members = append(members, contractMember{f.name, n, f.optional})
	}
	c.members[name] = members
	return name, nil
}

func reactionCheckMembers() []contractMember {
	str, num := primitive("string", "string"), primitive("number", "integer")
	return []contractMember{
		{"observed_at", dateTime, false},
		{"head_sha", str, true},
		{"status", str, true},
		{"failing_checks", contractNode{"string[]", map[string]any{"type": "array", "items": str.schema}}, true},
		{"failing", num, true},
		{"pending", num, true},
		{"passing", num, true},
		{"actionable_comments", num, true},
		{"new_comments", num, true},
		{"handled", primitive("boolean", "boolean"), true},
		{"awaiting_approval", primitive("boolean", "boolean"), true},
		{"mergeable", nullable(primitive("boolean", "boolean")), true},
	}
}

func runEventMembers(usage contractNode) []contractMember {
	str, num := primitive("string", "string"), primitive("number", "integer")
	return []contractMember{
		{"seq", num, false},
		{"at", dateTime, false},
		{"event", str, false},
		{"message", str, false},
		{"text", str, false},
		{"tool_line", str, true},
		{"session_id", str, true},
		{"tool_name", str, true},
		{"tool_kind", str, true},
		{"tool_argument", str, true},
		{"duration_ms", num, true},
		{"tool_error", primitive("boolean", "boolean"), true},
		{"usage", nullable(usage), true},
	}
}

func jsonFields(t reflect.Type) ([]jsonField, error) {
	var all []jsonField
	if err := collectFields(t, 0, &all); err != nil {
		return nil, err
	}
	shallowest := map[string]int{}
	for _, f := range all {
		if d, seen := shallowest[f.name]; !seen || f.depth < d {
			shallowest[f.name] = f.depth
		}
	}
	var kept []jsonField
	for _, f := range all {
		if f.depth != shallowest[f.name] {
			continue
		}
		if slices.ContainsFunc(kept, func(k jsonField) bool { return k.name == f.name }) {
			return nil, fmt.Errorf("%v has two fields named %q at depth %d", t, f.name, f.depth)
		}
		kept = append(kept, f)
	}
	return kept, nil
}

func collectFields(t reflect.Type, depth int, out *[]jsonField) error {
	for f := range t.Fields() {
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		options := strings.Split(opts, ",")
		if slices.Contains(options, "string") {
			return fmt.Errorf("%v field %s carries the string tag option", t, f.Name)
		}
		if f.Anonymous && name == "" && f.Type.Kind() == reflect.Struct {
			if err := collectFields(f.Type, depth+1, out); err != nil {
				return err
			}
			continue
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		optional := slices.Contains(options, "omitempty") || slices.Contains(options, "omitzero")
		*out = append(*out, jsonField{name, f.Type, optional, depth})
	}
	return nil
}

func (c *contract) typescript() []byte {
	var b strings.Builder
	b.WriteString("// Code generated by TestAPIContract in internal/server. DO NOT EDIT.\n")
	for _, name := range slices.Sorted(maps.Keys(c.members)) {
		fmt.Fprintf(&b, "\nexport interface %s {\n", name)
		for _, m := range c.members[name] {
			mark := ""
			if m.optional {
				mark = "?"
			}
			fmt.Fprintf(&b, "  %s%s: %s;\n", m.name, mark, m.node.ts)
		}
		b.WriteString("}\n")
	}
	return []byte(b.String())
}

func contractRoots(routes []apiRoute) []reflect.Type {
	var roots []reflect.Type
	for _, route := range routes {
		if route.requestBody != nil {
			roots = append(roots, route.requestBody)
		}
		for _, response := range route.responses {
			if response.body != nil {
				roots = append(roots, response.body)
			}
			for _, event := range response.events {
				if event.data != nil {
					roots = append(roots, event.data)
				}
			}
		}
	}
	return roots
}

func registeredAccess() map[string]auth.Access {
	return New(Params{
		Auth:            legacyChain(),
		Accounts:        new(auth.Accounts),
		SnapshotFn:      fixedSnapshot(orchestrator.RuntimeSnapshotResult{}),
		RefreshFn:       func() bool { return false },
		MetricsRegistry: prometheus.NewRegistry(),
	}).access
}

func describedPatterns(access map[string]auth.Access) []string {
	return slices.DeleteFunc(slices.Sorted(maps.Keys(access)), func(pattern string) bool {
		_, path, found := strings.Cut(pattern, " ")
		if !found {
			path = pattern
		}
		return !strings.HasPrefix(path, "/api/v1/") && path != "/livez" && path != "/readyz"
	})
}

func withGateRefusals(route apiRoute, access auth.Access) ([]apiResponse, error) {
	var refusals []int
	switch access {
	case 0:
		return nil, fmt.Errorf("%s: the route states no access", route.pattern)
	case auth.AllowAnyone:
	default:
		refusals = []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusServiceUnavailable}
	}
	refusesCrossOrigin := route.method != http.MethodGet
	if refusesCrossOrigin {
		refusals = append(refusals, http.StatusForbidden)
	}
	if route.requestBody != nil {
		refusals = append(refusals, http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType)
	}
	responses := slices.Clone(route.responses)
	for _, refusal := range errorResponses(refusals...) {
		i := slices.IndexFunc(responses, func(r apiResponse) bool { return r.status == refusal.status })
		if i < 0 {
			responses = append(responses, refusal)
		} else if responses[i].body != refusal.body {
			return nil, fmt.Errorf("%s: status %d is a refusal common to routes, so its body must be %v", route.pattern, refusal.status, refusal.body)
		}
	}
	if access != auth.AllowAnyone || route.requestBody != nil {
		i := slices.IndexFunc(responses, func(r apiResponse) bool { return r.status == http.StatusForbidden })
		responses[i].description = cmp.Or(responses[i].description, http.StatusText(http.StatusForbidden)+".") +
			" With the `code` `insecure_transport`, the request carried a credential and Sortie could not tell that it was sent over HTTPS, so Sortie did not use it."
		if access != auth.AllowAnyone && route.method != http.MethodGet {
			responses[i].description += " With the `code` `origin_required`, the request carried the session cookie and neither a `Sec-Fetch-Site` nor an `Origin` header, so nothing changed."
		}
		if access == auth.RequireSession {
			responses[i].description += " With the `code` `session_required`, the caller did not come with a session, for example because the request carried an API token."
		}
	}
	return responses, nil
}

func absentFrom(names, others []string) []string {
	var absent []string
	for _, name := range names {
		if !slices.Contains(others, name) {
			absent = append(absent, name)
		}
	}
	return absent
}

var pathParamPattern = regexp.MustCompile(`\{([^}]+)\}`)

func (c *contract) schemas() map[string]any {
	schemas := map[string]any{}
	for name, members := range c.members {
		properties, required := map[string]any{}, []string{}
		for _, m := range members {
			properties[m.name] = m.node.schema
			if slices.Contains(contractDeprecated[c.goTypes[name]], m.name) {
				marked := maps.Clone(m.node.schema)
				marked["deprecated"] = true
				properties[m.name] = marked
			}
			if !m.optional {
				required = append(required, m.name)
			}
		}
		schemas[name] = map[string]any{"type": "object", "properties": properties, "required": required}
	}
	return schemas
}

func operationParameters(route apiRoute, path string) ([]any, error) {
	var parameters []any
	for _, match := range pathParamPattern.FindAllStringSubmatch(path, -1) {
		parameters = append(parameters, map[string]any{
			"name": match[1], "in": "path", "required": true, "schema": map[string]any{"type": "string"},
		})
	}
	for _, location := range []struct {
		in    string
		names []string
	}{{"query", route.query}, {"header", route.headers}} {
		for _, name := range location.names {
			param, ok := route.params[name]
			if !ok {
				return nil, fmt.Errorf("%s has %s parameter %q without a params entry", route.pattern, location.in, name)
			}
			parameter := map[string]any{"name": name, "in": location.in, "schema": param.schema}
			if param.required {
				parameter["required"] = true
			}
			if param.description != "" {
				parameter["description"] = param.description
			}
			if param.deprecated {
				parameter["deprecated"] = true
			}
			parameters = append(parameters, parameter)
		}
	}
	return parameters, nil
}

func (c *contract) content(response apiResponse) (map[string]any, error) {
	if response.body == nil && response.events == nil {
		return nil, nil
	}
	if response.events == nil {
		node, err := c.convert(response.body)
		return map[string]any{"application/json": map[string]any{"schema": node.schema}}, err
	}
	alternatives := make([]any, len(response.events))
	for i, event := range response.events {
		data := map[string]any{"type": "object"}
		if event.data != nil {
			node, err := c.convert(event.data)
			if err != nil {
				return nil, err
			}
			data = node.schema
		}
		// The compatibility check pairs alternatives across versions by title;
		// untitled ones that change in the same release read as removals.
		alternatives[i] = map[string]any{
			"title": event.name,
			"properties": map[string]any{
				"event": map[string]any{"const": event.name},
				"data":  map[string]any{"contentMediaType": "application/json", "contentSchema": data},
			},
		}
	}
	text := map[string]any{"type": "string"}
	return map[string]any{"text/event-stream": map[string]any{"itemSchema": map[string]any{
		"type":       "object",
		"required":   []string{"id", "event", "data"},
		"properties": map[string]any{"id": text, "event": text, "data": text},
		"oneOf":      alternatives,
	}}}, nil
}

func (c *contract) checkDeprecated() error {
	byName := func(a, b reflect.Type) int { return strings.Compare(a.String(), b.String()) }
	for _, t := range slices.SortedFunc(maps.Keys(contractDeprecated), byName) {
		var schemaNames []string
		for schemaName, goType := range c.goTypes {
			if goType == t {
				schemaNames = append(schemaNames, schemaName)
			}
		}
		if len(schemaNames) == 0 {
			return fmt.Errorf("contractDeprecated names %s, which no schema of the contract is generated from", t)
		}
		for _, memberName := range contractDeprecated[t] {
			found := slices.ContainsFunc(schemaNames, func(schemaName string) bool {
				return slices.ContainsFunc(c.members[schemaName], func(m contractMember) bool { return m.name == memberName })
			})
			if !found {
				return fmt.Errorf("contractDeprecated names member %q of %s, which the contract lacks", memberName, t)
			}
		}
	}
	return nil
}

func (c *contract) openAPI(routes []apiRoute, access map[string]auth.Access) ([]byte, error) {
	if err := c.checkDeprecated(); err != nil {
		return nil, err
	}
	paths := map[string]any{}
	for _, route := range routes {
		path := strings.TrimPrefix(route.pattern, route.method+" ")
		if route.summary == "" || route.description == "" || !slices.Contains(apiTags, route.tag) {
			return nil, fmt.Errorf("%s: a route needs a summary, a description and a tag from apiTags", route.pattern)
		}
		parameters, err := operationParameters(route, path)
		if err != nil {
			return nil, err
		}
		answers, err := withGateRefusals(route, access[route.pattern])
		if err != nil {
			return nil, err
		}
		responses := map[string]any{}
		for _, response := range answers {
			content, err := c.content(response)
			if err != nil {
				return nil, fmt.Errorf("%s response %d: %w", route.pattern, response.status, err)
			}
			answer := map[string]any{"description": cmp.Or(response.description, http.StatusText(response.status))}
			if content != nil {
				answer["content"] = content
			}
			responses[strconv.Itoa(response.status)] = answer
		}
		description, stability := route.description, ""
		if route.unstable {
			description += "\n\n" + notYetStableSentence
			stability = "alpha"
		}
		operation := openAPIOperation{
			Tags: []string{route.tag}, Summary: route.summary, Description: description,
			Parameters: parameters, Responses: responses,
			Deprecated: route.deprecated, StabilityLevel: stability,
		}
		if route.requestBody != nil {
			content, err := c.content(apiResponse{body: route.requestBody})
			if err != nil {
				return nil, fmt.Errorf("%s request body: %w", route.pattern, err)
			}
			operation.RequestBody = map[string]any{"required": true, "content": content}
		}
		bearer, cookie, withoutCredential := map[string][]string{"bearerAuth": {}}, map[string][]string{"sessionCookie": {}}, map[string][]string{}
		switch access[route.pattern] {
		case auth.AllowAnyone:
		case auth.RequireSession:
			operation.Security = []map[string][]string{cookie}
		case auth.RequireCredential, auth.RequireAdmin:
			operation.Security = []map[string][]string{bearer, cookie}
		default:
			operation.Security = []map[string][]string{bearer, cookie, withoutCredential}
		}
		item, ok := paths[path].(map[string]any)
		if !ok {
			item = map[string]any{}
			paths[path] = item
		}
		item[strings.ToLower(route.method)] = operation
	}
	tags := make([]openAPITag, len(apiTags))
	for i, name := range apiTags {
		tags[i] = openAPITag{Name: name}
	}
	variables := map[string]any{
		"host": map[string]any{"default": defaultAPIHost, "description": "Address the instance listens on"},
		"port": map[string]any{"default": defaultAPIPort, "description": "Port the instance listens on"},
	}
	out, err := json.MarshalIndent(openAPIDocument{
		OpenAPI: "3.2.1",
		Info: openAPIInfo{
			Title:       "Sortie JSON API",
			Description: apiDescription,
			License:     map[string]any{"name": "Apache-2.0", "url": "https://www.apache.org/licenses/LICENSE-2.0"},
			Version:     "v1",
		},
		Servers: []openAPIServer{
			{URL: "http://{host}:{port}", Description: "Your Sortie instance", Variables: variables},
			{URL: "https://{host}:{port}", Description: "Your Sortie instance over HTTPS", Variables: variables},
		},
		Paths: paths,
		Components: map[string]any{
			"schemas": c.schemas(),
			"securitySchemes": map[string]any{
				"bearerAuth": map[string]any{"type": "http", "scheme": "bearer", "description": "An API token."},
				"sessionCookie": map[string]any{
					"type": "apiKey", "in": "cookie", "name": "sortie_session_" + defaultAPIPort,
					"description": sessionCookieDescription,
				},
			},
		},
		Tags: tags,
		ExternalDocs: map[string]any{
			"description": "HTTP API reference",
			"url":         "https://docs.sortie-ai.com/reference/http-api/",
		},
	}, "", "  ")
	return append(out, '\n'), err
}

func TestAPIContract(t *testing.T) {
	declared := slices.Sorted(slices.Values(declaredHoldReasons(t)))
	if served := slices.Sorted(slices.Values(holdReasonValues())); !slices.Equal(served, declared) {
		t.Fatalf("sorted HoldReasons() = %v, want the SkipReason constants less SkipNone and SkipIneligible, each once: %v", served, declared)
	}

	access := registeredAccess()
	registered := describedPatterns(access)
	described := make([]string, len(apiRoutes))
	for i, route := range apiRoutes {
		described[i] = route.pattern
	}
	missing, extra := absentFrom(registered, described), absentFrom(described, registered)
	if len(missing) > 0 || len(extra) > 0 {
		t.Fatalf("New and apiRoutes disagree: registered without an apiRoutes entry: %q; apiRoutes entries without a registration: %q", missing, extra)
	}

	c, err := newContract(contractRoots(apiRoutes)...)
	if err != nil {
		t.Fatalf("newContract: %v", err)
	}
	document, err := c.openAPI(apiRoutes, access)
	if err != nil {
		t.Fatalf("openAPI: %v", err)
	}

	files := map[string][]byte{"../../web/src/api/types.gen.ts": c.typescript(), "../../docs/openapi.json": document}
	for path, want := range files {
		if *updateContract {
			if err := os.WriteFile(path, want, 0o644); err != nil {
				t.Fatalf("WriteFile(%q): %v", path, err)
			}
			continue
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s is stale: run go test ./internal/server -run TestAPIContract -update", path)
		}
	}
}

type readsBeforeAnswer struct {
	*stubStates
	answer     *httptest.ResponseRecorder
	tokenReads atomic.Int32
}

func (s *readsBeforeAnswer) GetAPIToken(ctx context.Context, hash [sha256.Size]byte, now time.Time) (storage.APIToken, bool, error) {
	// A refused token is looked up again after the answer, to name it in the log.
	if s.answer.Body.Len() == 0 {
		s.tokenReads.Add(1)
	}
	return s.stubStates.GetAPIToken(ctx, hash, now)
}

func TestAPICredentialRoutesRefuseInsecureTransport(t *testing.T) {
	t.Parallel()

	access := registeredAccess()
	for _, pattern := range describedPatterns(access) {
		for _, route := range apiRoutes {
			if route.pattern != pattern {
				continue
			}
			path := pathParamPattern.ReplaceAllString(strings.TrimPrefix(pattern, route.method+" "), "x")
			t.Run(route.method+" "+path, func(t *testing.T) {
				t.Parallel()

				answers, err := withGateRefusals(route, access[pattern])
				if err != nil {
					t.Fatalf("withGateRefusals(%q): %v", pattern, err)
				}
				described := slices.ContainsFunc(answers, func(a apiResponse) bool {
					return a.status == http.StatusForbidden && strings.Contains(a.description, "insecure_transport")
				})
				w := httptest.NewRecorder()
				states := &readsBeforeAnswer{stubStates: &stubStates{}, answer: w}
				chain := auth.NewChain(states, states, auth.Settings{}, slog.New(slog.DiscardHandler))
				t.Cleanup(chain.Close)
				s := New(Params{
					Auth: chain, Accounts: new(auth.Accounts), Logger: slog.New(slog.DiscardHandler), MetricsRegistry: prometheus.NewRegistry(),
					SnapshotFn: fixedSnapshot(orchestrator.RuntimeSnapshotResult{}), RefreshFn: acceptingRefresh(),
				})
				r := httptest.NewRequest(route.method, "http://sortie.example.com"+path, nil)
				r.Header.Set("Authorization", "Bearer sortie_sa_0123456789abcdef0123456789abcdef01234567dce7f282")

				s.guarded().ServeHTTP(w, r)

				var got errorResponse
				if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
					t.Fatalf("%s %s: Unmarshal(%q): %v", route.method, path, w.Body, err)
				}
				refused := got.Error.Code == "insecure_transport"
				if refused != described {
					t.Errorf("%s %s with a token over plain HTTP = %d %q, want insecure_transport: %t", route.method, path, w.Code, got.Error.Code, described)
				}
				if reads := states.readCount() + int(states.tokenReads.Load()); refused && reads != 0 {
					t.Errorf("%s %s: %d reads of the authentication state before the refusal, want 0", route.method, path, reads)
				}
			})
		}
	}
}

func TestAPIContractRejectsUnmappableTypes(t *testing.T) {
	t.Parallel()

	type left struct{ X int }
	type right struct{ X int }
	type collides struct {
		left
		right
	}
	type quoted struct {
		N int `json:"n,string"`
	}
	type foo struct{}
	type Foo struct{}

	tests := map[string][]reflect.Type{
		"json marshaler":             {reflect.TypeFor[json.RawMessage]()},
		"text marshaler":             {reflect.TypeFor[netip.Addr]()},
		"unnamed struct":             {reflect.TypeFor[struct{ A int }]()},
		"string tag option":          {reflect.TypeFor[quoted]()},
		"non-string map key":         {reflect.TypeFor[map[int]string]()},
		"same-depth field collision": {reflect.TypeFor[collides]()},
		"one TypeScript name":        {reflect.TypeFor[foo](), reflect.TypeFor[Foo]()},
	}

	for name, roots := range tests {
		if _, err := newContract(roots...); err == nil {
			t.Errorf("newContract(%s) = nil error, want error", name)
		}
	}
}
