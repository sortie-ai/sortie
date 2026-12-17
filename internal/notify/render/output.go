package render

import (
	"bytes"
	"errors"
	"fmt"
	"text/template"
	"text/template/parse"
	"unicode/utf8"
)

const (
	escapeCommand = "_escape"

	// builtinKey holds the built-in text in the executed view. It is not a
	// valid template identifier, so no checked template can name it.
	builtinKey = "@builtin"
)

var errOutputLimit = errors.New("template output reached its limit")

type limitWriter struct {
	buf bytes.Buffer
}

func (w *limitWriter) Write(p []byte) (int, error) {
	w.buf.Write(p)
	if w.buf.Len() <= OutputLimit {
		return len(p), nil
	}
	w.buf.Truncate(runeBoundary(w.buf.Bytes(), OutputLimit))
	return 0, errOutputLimit
}

func runeBoundary(b []byte, limit int) int {
	cut := limit
	for cut > 0 && !utf8.RuneStart(b[cut]) {
		cut--
	}
	return cut
}

func escapeFunc(escape func(string) string) func(any) string {
	return func(v any) string {
		text := fmt.Sprint(v)
		if escape == nil {
			return text
		}
		return escape(text)
	}
}

// addEscaping escapes at the action rather than at each argument, so the
// output of a function, an int, and the dot inside a range are escaped alike.
func addEscaping(list *parse.ListNode) {
	if list == nil {
		return
	}
	for _, node := range list.Nodes {
		switch n := node.(type) {
		case *parse.ActionNode:
			command := &parse.CommandNode{NodeType: parse.NodeCommand, Pos: n.Pos, Args: []parse.Node{parse.NewIdentifier(escapeCommand).SetPos(n.Pos)}}
			n.Pipe.Cmds = append(n.Pipe.Cmds, command)
		case *parse.IfNode:
			addEscaping(n.List)
			addEscaping(n.ElseList)
		case *parse.WithNode:
			addEscaping(n.List)
			addEscaping(n.ElseList)
		case *parse.RangeNode:
			addEscaping(n.List)
			addEscaping(n.ElseList)
		}
	}
}

func defaultTemplate() string {
	return `{{index . "` + builtinKey + `"}}`
}

// execute stores builtin in view for sortie.default to insert, so it mutates
// view.
func execute(tmpl *template.Template, view map[string]any, builtin string) (string, error) {
	view[builtinKey] = builtin
	var out limitWriter
	err := tmpl.Execute(&out, view)
	if err != nil && !errors.Is(err, errOutputLimit) {
		return "", err
	}
	return out.buf.String(), nil
}
