package render

import (
	"fmt"
	"slices"
	"strings"
	"text/template/parse"
	"unicode/utf8"

	"golang.org/x/text/feature/plural"
	"golang.org/x/text/language"

	"github.com/sortie-ai/sortie/internal/domain"
)

var bannedFunctions = []string{
	"eq", "ne", "lt", "le", "gt", "ge", "len", "index", "slice",
	"printf", "print", "println", "call", "html", "js", "urlquery",
}

var logicalFunctions = []string{"and", "or", "not"}

const (
	rootName = "$"
	dotName  = "."
)

// checkFailure is the panic value that unwinds the recursive walk.
type checkFailure struct{ message string }

type checkSpec struct {
	src      string
	role     Role
	event    domain.EventType
	caseName string
	tag      language.Tag
	required []plural.Form
}

type usage struct {
	agentText      bool
	defaultInclude bool
}

type checker struct {
	checkSpec
	root     contractValue
	operator []contractValue
	used     usage
}

func checkTree(tree *parse.Tree, spec checkSpec) (used usage, err error) {
	values, ok := offered(spec.role, spec.event, spec.caseName)
	if !ok {
		return usage{}, fmt.Errorf("event %s has no case %q", spec.event, spec.caseName)
	}
	c := &checker{checkSpec: spec, root: contractValue{name: rootName, kind: kindObject, members: values}}
	if spec.role == RolePublic {
		c.operator, _ = offered(RoleOperator, spec.event, spec.caseName)
	}
	defer func() {
		if r := recover(); r != nil {
			failure, ok := r.(checkFailure)
			if !ok {
				panic(r)
			}
			err = fmt.Errorf("%s", failure.message)
		}
	}()
	c.list(tree.Root, c.root)
	return c.used, nil
}

func (c *checker) failf(pos parse.Pos, format string, args ...any) {
	panic(checkFailure{message: c.where(pos) + ", " + fmt.Sprintf(format, args...)})
}

func (c *checker) where(pos parse.Pos) string {
	return locate(c.src, pos)
}

func locate(src string, pos parse.Pos) string {
	offset := min(int(pos), len(src))
	before := src[:offset]
	line := 1 + strings.Count(before, "\n")
	column := 1 + utf8.RuneCountInString(before[strings.LastIndex(before, "\n")+1:])
	return fmt.Sprintf("line %d, column %d", line, column)
}

func (c *checker) list(list *parse.ListNode, dot contractValue) {
	if list == nil {
		return
	}
	for _, node := range list.Nodes {
		c.node(node, dot)
	}
}

func (c *checker) node(node parse.Node, dot contractValue) {
	switch n := node.(type) {
	case *parse.TextNode, *parse.CommentNode, *parse.BreakNode, *parse.ContinueNode:
	case *parse.ActionNode:
		c.action(n, dot)
	case *parse.IfNode:
		c.branch(n.BranchNode, dot, false)
	case *parse.WithNode:
		c.branch(n.BranchNode, dot, true)
	case *parse.RangeNode:
		c.rangeNode(n, dot)
	case *parse.TemplateNode:
		c.templateNode(n)
	default:
		c.failf(node.Position(), "%s is not allowed", node)
	}
}

func (c *checker) noDeclaration(pipe *parse.PipeNode) {
	if len(pipe.Decl) > 0 {
		c.failf(pipe.Pos, "variable declaration and assignment are not allowed")
	}
}

func (c *checker) singleCommand(pipe *parse.PipeNode) *parse.CommandNode {
	c.noDeclaration(pipe)
	if len(pipe.Cmds) != 1 {
		c.failf(pipe.Pos, "the pipe operator is not allowed")
	}
	return pipe.Cmds[0]
}

func (c *checker) action(n *parse.ActionNode, dot contractValue) {
	cmd := c.singleCommand(n.Pipe)
	switch first := cmd.Args[0].(type) {
	case *parse.IdentifierNode:
		if slices.Contains(logicalFunctions, first.Ident) {
			c.failf(first.Pos, "%s is allowed only inside a condition", first.Ident)
		}
		c.call(cmd, first, dot)
	case *parse.FieldNode, *parse.VariableNode, *parse.DotNode:
		if len(cmd.Args) > 1 {
			c.failf(cmd.Pos, "arguments to a name are not allowed")
		}
		v := c.resolve(first, dot)
		switch v.kind {
		case kindString, kindInt:
		case kindFloat:
			c.failf(first.Position(), "a float cannot be printed directly; print it through duration or usd")
		default:
			c.failf(first.Position(), "a %s cannot be printed directly", v.kind)
		}
	default:
		c.notAllowed(first)
	}
}

func (c *checker) branch(b parse.BranchNode, dot contractValue, isWith bool) {
	tested := c.condition(b.Pipe, dot)
	inner := dot
	if isWith {
		inner = tested
	}
	c.list(b.List, inner)
	c.list(b.ElseList, dot)
}

func (c *checker) condition(pipe *parse.PipeNode, dot contractValue) contractValue {
	cmd := c.singleCommand(pipe)
	switch first := cmd.Args[0].(type) {
	case *parse.IdentifierNode:
		c.rejectBanned(first)
		if !slices.Contains(logicalFunctions, first.Ident) {
			c.failf(first.Pos, "a function call is never a condition; test a bool, string, or list name, or use and, or, not")
		}
		c.logical(cmd, first, dot)
		return contractValue{name: dotName, kind: kindBool}
	case *parse.FieldNode, *parse.VariableNode, *parse.DotNode:
		if len(cmd.Args) > 1 {
			c.failf(cmd.Pos, "arguments to a name are not allowed")
		}
		v := c.resolve(first, dot)
		if v.kind != kindBool && v.kind != kindString && v.kind != kindList {
			c.failf(first.Position(), "a condition tests a bool, a string, or a list, and %s is a %s", first, v.kind)
		}
		return v
	default:
		c.notAllowed(first)
		return contractValue{}
	}
}

func (c *checker) logical(cmd *parse.CommandNode, name *parse.IdentifierNode, dot contractValue) {
	args := cmd.Args[1:]
	if name.Ident == "not" && len(args) != 1 {
		c.failf(name.Pos, "not takes one argument")
	}
	if len(args) == 0 {
		c.failf(name.Pos, "%s takes at least one argument", name.Ident)
	}
	for _, arg := range args {
		switch a := arg.(type) {
		case *parse.FieldNode, *parse.VariableNode, *parse.DotNode:
			if v := c.resolve(a, dot); v.kind != kindBool {
				c.failf(a.Position(), "%s takes bool names and %s is a %s", name.Ident, a, v.kind)
			}
		case *parse.PipeNode:
			inner := c.singleCommand(a)
			ident, ok := inner.Args[0].(*parse.IdentifierNode)
			if ok {
				c.rejectBanned(ident)
			}
			if !ok || !slices.Contains(logicalFunctions, ident.Ident) {
				c.failf(a.Pos, "parentheses are allowed only around and, or, or not")
			}
			c.logical(inner, ident, dot)
		default:
			c.notAllowed(arg)
		}
	}
}

func (c *checker) rangeNode(n *parse.RangeNode, dot contractValue) {
	cmd := c.singleCommand(n.Pipe)
	if len(cmd.Args) != 1 {
		c.failf(cmd.Pos, "range takes one list name")
	}
	list := c.resolveArg(cmd.Args[0], dot)
	if list.kind != kindList {
		c.failf(cmd.Pos, "range runs over a list, and %s is a %s", cmd.Args[0], list.kind)
	}
	item := contractValue{name: dotName, kind: list.element, members: list.members}
	c.list(n.List, item)
	c.list(n.ElseList, dot)
}

func (c *checker) templateNode(n *parse.TemplateNode) {
	if n.Name != defaultTemplateName {
		c.failf(n.Pos, "template %q is not allowed; the only template is %q", n.Name, defaultTemplateName)
	}
	if n.Pipe == nil {
		c.failf(n.Pos, "template %q takes $ as its argument", defaultTemplateName)
	}
	cmd := c.singleCommand(n.Pipe)
	variable, ok := cmd.Args[0].(*parse.VariableNode)
	if len(cmd.Args) != 1 || !ok || len(variable.Ident) != 1 || variable.Ident[0] != rootName {
		c.failf(n.Pos, "template %q takes $ as its argument", defaultTemplateName)
	}
	c.used.defaultInclude = true
}

func (c *checker) resolveArg(node parse.Node, dot contractValue) contractValue {
	switch node.(type) {
	case *parse.FieldNode, *parse.VariableNode, *parse.DotNode:
		return c.resolve(node, dot)
	}
	c.notAllowed(node)
	return contractValue{}
}

func (c *checker) notAllowed(node parse.Node) {
	switch n := node.(type) {
	case *parse.NumberNode:
		c.failf(node.Position(), "number literals are not allowed")
	case *parse.BoolNode:
		c.failf(node.Position(), "boolean literals are not allowed")
	case *parse.NilNode:
		c.failf(node.Position(), "nil is not allowed")
	case *parse.PipeNode:
		c.failf(node.Position(), "parentheses are allowed only around and, or, or not inside a condition")
	case *parse.ChainNode:
		c.failf(node.Position(), "chained access that does not follow the view's own objects is not allowed")
	case *parse.StringNode:
		c.failf(node.Position(), "a string literal is not allowed here")
	case *parse.IdentifierNode:
		c.rejectBanned(n)
		c.failf(node.Position(), "a function call is not allowed here")
	default:
		c.failf(node.Position(), "%s is not allowed", node)
	}
}

func (c *checker) resolve(node parse.Node, dot contractValue) contractValue {
	switch n := node.(type) {
	case *parse.DotNode:
		return dot
	case *parse.FieldNode:
		return c.resolveSteps(dot, n.Ident, n.Pos)
	case *parse.VariableNode:
		if n.Ident[0] != rootName {
			c.failf(n.Pos, "variable %s is not allowed", n.Ident[0])
		}
		if len(n.Ident) == 1 {
			c.failf(n.Pos, "$ alone is allowed only as the argument of template %q", defaultTemplateName)
		}
		return c.resolveSteps(c.root, n.Ident[1:], n.Pos)
	}
	c.notAllowed(node)
	return contractValue{}
}

func (c *checker) resolveSteps(base contractValue, steps []string, pos parse.Pos) contractValue {
	for i, step := range steps {
		if base.kind != kindObject {
			c.failf(pos, "%s is a %s and has no member %q", base.name, base.kind, step)
		}
		if base.name == rootName && i == 0 && c.role == RolePublic && hasValue(c.operator, step) && !hasValue(base.members, step) {
			c.failf(pos, "%q is operator-only: a tracker comment may be public, so it cannot print run identity or the agent's own text", step)
		}
		next := slices.IndexFunc(base.members, func(m contractValue) bool { return m.name == step })
		if next < 0 {
			c.failf(pos, "unknown name %q; names on offer are %s", step, namesOf(base.members))
		}
		if base.name == rootName && step == "agent_text" {
			c.used.agentText = true
		}
		base = base.members[next]
	}
	return base
}

func namesOf(values []contractValue) string {
	names := make([]string, len(values))
	for i, v := range values {
		names[i] = v.name
	}
	return joinWithAnd(names)
}

func joinWithAnd(names []string) string {
	switch len(names) {
	case 0:
		return "none"
	case 1:
		return names[0]
	case 2:
		return names[0] + " and " + names[1]
	}
	return strings.Join(names[:len(names)-1], ", ") + ", and " + names[len(names)-1]
}

func (c *checker) call(cmd *parse.CommandNode, name *parse.IdentifierNode, dot contractValue) {
	c.rejectBanned(name)
	fn, ok := functionByName(name.Ident)
	if !ok {
		c.failf(name.Pos, "unknown function %q", name.Ident)
	}
	args := cmd.Args[1:]
	if len(args) < len(fn.fixed) || fn.pairs == pairsNone && len(args) != len(fn.fixed) {
		c.failf(name.Pos, "wrong number of arguments; the call is %s", fn.signature())
	}
	fixed := make([]contractValue, len(fn.fixed))
	for i, rule := range fn.fixed {
		fixed[i] = c.fixedArg(fn, rule, args[i], dot)
	}
	pairs := args[len(fn.fixed):]
	switch fn.pairs {
	case pairsPlural:
		c.pluralPairs(name, pairs, dot)
	case pairsSelect:
		c.selectPairs(name, fixed[0], pairs, dot)
	}
}

func (c *checker) rejectBanned(name *parse.IdentifierNode) {
	if slices.Contains(bannedFunctions, name.Ident) {
		c.failf(name.Pos, "%s is not allowed", name.Ident)
	}
}

func (c *checker) fixedArg(fn function, rule argRule, arg parse.Node, dot contractValue) contractValue {
	if rule == argLiteral {
		if _, ok := arg.(*parse.StringNode); !ok {
			c.failf(arg.Position(), "%s takes a string literal here", fn.name)
		}
		return contractValue{}
	}
	if _, ok := arg.(*parse.StringNode); ok {
		c.failf(arg.Position(), "%s takes a name here, not a literal; the call is %s", fn.name, fn.signature())
	}
	v := c.resolveArg(arg, dot)
	want, unit := rule.shape()
	if v.kind != want || v.unit != unit || want == kindList && v.element != kindString {
		c.failf(arg.Position(), "%s takes %s here, and %s does not fit; the call is %s", fn.name, rule.label(), arg, fn.signature())
	}
	return v
}

func (c *checker) form(fn string, arg parse.Node, dot contractValue) {
	if _, ok := arg.(*parse.StringNode); ok {
		return
	}
	if v := c.resolveArg(arg, dot); v.kind != kindString {
		c.failf(arg.Position(), "a %s form is a string literal or a string name, and %s is a %s", fn, arg, v.kind)
	}
}

func (c *checker) literal(fn string, arg parse.Node) string {
	text, ok := arg.(*parse.StringNode)
	if !ok {
		c.failf(arg.Position(), "%s takes a string literal for each category or key", fn)
	}
	return text.Text
}

func (c *checker) pluralPairs(name *parse.IdentifierNode, pairs []parse.Node, dot contractValue) {
	if len(pairs) == 0 || len(pairs)%2 != 0 {
		c.failf(name.Pos, "plural takes category and form pairs after the count")
	}
	seen := map[plural.Form]bool{}
	for i := 0; i < len(pairs); i += 2 {
		category := c.literal("plural", pairs[i])
		form, ok := categoryForm(category)
		if !ok {
			c.failf(pairs[i].Position(), "%q is not a plural category; the categories are zero, one, two, few, many, and other", category)
		}
		if seen[form] {
			c.failf(pairs[i].Position(), "plural category %q appears twice", category)
		}
		seen[form] = true
		c.form("plural", pairs[i+1], dot)
	}
	if !seen[plural.Other] {
		c.failf(name.Pos, `plural needs a form for category "other"`)
	}
	var missing []string
	for _, required := range c.required {
		if !seen[required] {
			missing = append(missing, categoryName(required))
		}
	}
	if len(missing) > 0 {
		c.failf(name.Pos, "locale %s selects the plural categories %s for 0 through 1000, and plural lacks %s",
			c.tag, joinWithAnd(categoryNames(c.required)), joinWithAnd(missing))
	}
}

func categoryNames(forms []plural.Form) []string {
	names := make([]string, len(forms))
	for i, f := range forms {
		names[i] = categoryName(f)
	}
	return names
}

func (c *checker) selectPairs(name *parse.IdentifierNode, value contractValue, pairs []parse.Node, dot contractValue) {
	if len(pairs) == 0 || len(pairs)%2 != 0 {
		c.failf(name.Pos, "select takes key and form pairs after the value")
	}
	last := len(pairs) - 2
	if c.literal("select", pairs[last]) != catchAllKey {
		c.failf(pairs[last].Position(), `the last select key must be "other"`)
	}
	seen := map[string]bool{}
	for i := 0; i < len(pairs); i += 2 {
		key := c.literal("select", pairs[i])
		if i < last {
			if seen[key] {
				c.failf(pairs[i].Position(), "select key %q appears twice", key)
			}
			seen[key] = true
			if value.closed != nil && !slices.Contains(value.closed, key) {
				c.failf(pairs[i].Position(), "select key %q is outside the values of %s, which are %s", key, value.name, joinWithAnd(value.closed))
			}
		}
		c.form("select", pairs[i+1], dot)
	}
}
