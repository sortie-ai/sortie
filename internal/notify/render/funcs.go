package render

import (
	"math"
	"strings"
	"text/template"
	"time"

	"golang.org/x/text/feature/plural"
	"golang.org/x/text/language"

	"github.com/sortie-ai/sortie/internal/pricing"
)

const (
	defaultTemplateName = "sortie.default"
	catchAllKey         = "other"
)

type argRule uint8

const (
	argSecondsName argRule = iota
	argUSDName
	argStringListName
	argIntName
	argStringName
	argLiteral
)

func (a argRule) label() string {
	return [...]string{"<float seconds>", "<float usd>", "<list of string>", "<int>", "<string>", `<string literal>`}[a]
}

func (a argRule) shape() (valueKind, string) {
	switch a {
	case argSecondsName:
		return kindFloat, "seconds"
	case argUSDName:
		return kindFloat, "usd"
	case argStringListName:
		return kindList, ""
	case argIntName:
		return kindInt, ""
	default:
		return kindString, ""
	}
}

type pairRule uint8

const (
	pairsNone pairRule = iota
	pairsPlural
	pairsSelect
)

type function struct {
	name  string
	fixed []argRule
	pairs pairRule
	doc   string
}

func (f function) signature() string {
	parts := []string{f.name}
	for _, a := range f.fixed {
		parts = append(parts, a.label())
	}
	switch f.pairs {
	case pairsPlural:
		parts = append(parts, "(<category literal> <form>)...")
	case pairsSelect:
		parts = append(parts, `(<key literal> <form>)... "other" <form>`)
	}
	return strings.Join(parts, " ")
}

var functions = []function{
	{name: "duration", fixed: []argRule{argSecondsName},
		doc: "Prints a seconds value truncated to whole seconds in Go duration notation: 0s, 59s, 1m0s, 1h2m3s. Hours do not roll into days."},
	{name: "usd", fixed: []argRule{argUSDName},
		doc: "Prints a usd value rounded to whole cents with a dollar sign, comma-grouped thousands, and two decimals: $3.20, $1,234.50."},
	{name: "join", fixed: []argRule{argStringListName, argLiteral},
		doc: "Prints the elements of a list of strings in order with the separator between them, and nothing for an empty list."},
	{name: "plural", fixed: []argRule{argIntName}, pairs: pairsPlural,
		doc: "Prints the form of the CLDR cardinal category the entry's locale selects for the count. The category other is mandatory, every category the locale selects for the integers 0 through 1000 is required, and a count whose category has no form prints the other form."},
	{name: "select", fixed: []argRule{argStringName}, pairs: pairsSelect,
		doc: "Prints the form of the key equal to the value by code-point comparison without case folding, else the other form. The last key is always other and is the catch-all."},
}

func functionByName(name string) (function, bool) {
	for _, f := range functions {
		if f.name == name {
			return f, true
		}
	}
	return function{}, false
}

var pluralCategories = []struct {
	name string
	form plural.Form
}{
	{"zero", plural.Zero},
	{"one", plural.One},
	{"two", plural.Two},
	{"few", plural.Few},
	{"many", plural.Many},
	{"other", plural.Other},
}

func categoryForm(name string) (plural.Form, bool) {
	for _, c := range pluralCategories {
		if c.name == name {
			return c.form, true
		}
	}
	return plural.Other, false
}

func categoryName(form plural.Form) string {
	for _, c := range pluralCategories {
		if c.form == form {
			return c.name
		}
	}
	return catchAllKey
}

func selectedCategory(tag language.Tag, count int) plural.Form {
	if count < 0 {
		count = -count
	}
	if count < 0 {
		count = math.MaxInt
	}
	return plural.Cardinal.MatchPlural(tag, count, 0, 0, 0, 0)
}

// Every plural call must carry a form for each category the locale selects
// for 0 through 1000.
func requiredCategories(tag language.Tag) []plural.Form {
	var forms []plural.Form
	seen := map[plural.Form]bool{}
	for n := range 1001 {
		form := selectedCategory(tag, n)
		if !seen[form] {
			seen[form] = true
			forms = append(forms, form)
		}
	}
	return forms
}

func formatDuration(seconds float64) string {
	return (time.Duration(int64(seconds)) * time.Second).String()
}

func joinStrings(list []string, separator string) string {
	return strings.Join(list, separator)
}

func pluralFunc(tag language.Tag) func(count int, pairs ...string) string {
	return func(count int, pairs ...string) string {
		selected := categoryName(selectedCategory(tag, count))
		return formFor(selected, pairs)
	}
}

func selectFunc(value string, pairs ...string) string {
	return formFor(value, pairs)
}

// The check guarantees every call carries the catch-all pair.
func formFor(key string, pairs []string) string {
	catchAll := ""
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i] == key {
			return pairs[i+1]
		}
		if pairs[i] == catchAllKey {
			catchAll = pairs[i+1]
		}
	}
	return catchAll
}

func funcMap(tag language.Tag, escape func(string) string) template.FuncMap {
	return template.FuncMap{
		"duration":    formatDuration,
		"usd":         pricing.FormatUSD,
		"join":        joinStrings,
		"plural":      pluralFunc(tag),
		"select":      selectFunc,
		escapeCommand: escapeFunc(escape),
	}
}
