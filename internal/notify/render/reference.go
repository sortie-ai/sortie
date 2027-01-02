package render

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"golang.org/x/text/language"
)

const viewVersion = 1

var (
	entryKeys      = []string{"locale", "templates"}
	namedTemplates = []string{defaultTemplateName}
	constructs     = []string{
		"and", "break", "comment", "continue", "else", "field", "if", "not", "or", "range", "root", "template", "text", "trim", "with",
	}
)

// Listing is the machine-readable contract of the template view.
type Listing struct {
	ViewVersion    int               `json:"view_version"`
	CLDRVersion    string            `json:"cldr_version"`
	EntryKeys      []string          `json:"entry_keys"`
	NamedTemplates []string          `json:"named_templates"`
	Constructs     []string          `json:"constructs"`
	Functions      []ListingFunction `json:"functions"`
	Common         []ListingValue    `json:"common"`
	OperatorOnly   []ListingValue    `json:"operator_only"`
	Events         []ListingEvent    `json:"events"`
}

// ListingFunction is one template function.
type ListingFunction struct {
	Name      string `json:"name"`
	Signature string `json:"signature"`
}

// ListingValue is one name of the view. For a list, Members describes each
// item.
type ListingValue struct {
	Name         string         `json:"name"`
	Kind         string         `json:"kind"`
	Unit         string         `json:"unit,omitempty"`
	Element      string         `json:"element,omitempty"`
	Members      []ListingValue `json:"members,omitempty"`
	Values       []string       `json:"values,omitempty"`
	MayBeEmpty   bool           `json:"may_be_empty,omitempty"`
	OperatorOnly bool           `json:"operator_only,omitempty"`
	Description  string         `json:"description"`
}

// ListingEvent is one event, with Cases instead of Values when its facts take
// variant shapes.
type ListingEvent struct {
	Event  string         `json:"event"`
	Values []ListingValue `json:"values,omitempty"`
	Cases  []ListingCase  `json:"cases,omitempty"`
}

// ListingCase is one case of an event.
type ListingCase struct {
	Case   string         `json:"case"`
	Values []ListingValue `json:"values"`
}

func currentListing() Listing {
	listing := Listing{
		ViewVersion:    viewVersion,
		CLDRVersion:    language.CLDRVersion,
		EntryKeys:      entryKeys,
		NamedTemplates: namedTemplates,
		Constructs:     constructs,
		Common:         listingValues(commonValues),
		OperatorOnly:   listingValues([]contractValue{runValue}),
	}
	for _, f := range functions {
		listing.Functions = append(listing.Functions, ListingFunction{Name: f.name, Signature: f.signature()})
	}
	for _, e := range contractEvents {
		event := ListingEvent{Event: string(e.event), Values: listingValues(e.values)}
		for _, c := range e.cases {
			event.Cases = append(event.Cases, ListingCase{Case: c.name, Values: listingValues(c.values)})
		}
		listing.Events = append(listing.Events, event)
	}
	return listing
}

func listingValues(values []contractValue) []ListingValue {
	if len(values) == 0 {
		return []ListingValue{}
	}
	listed := make([]ListingValue, len(values))
	for i, v := range values {
		listed[i] = ListingValue{
			Name:         v.name,
			Kind:         v.kind.String(),
			Unit:         v.unit,
			Values:       v.closed,
			MayBeEmpty:   v.mayBeEmpty,
			OperatorOnly: v.operatorOnly,
			Description:  v.doc,
		}
		if v.kind == kindList {
			listed[i].Element = v.element.String()
		}
		if len(v.members) > 0 {
			listed[i].Members = listingValues(v.members)
		}
	}
	return listed
}

// ListingJSON returns the contract listing as indented JSON.
func ListingJSON() ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(currentListing()); err != nil {
		return nil, fmt.Errorf("marshal notification template listing: %w", err)
	}
	return out.Bytes(), nil
}

// ReferencePage returns the Markdown reference page of the template contract.
func ReferencePage() []byte {
	var page strings.Builder
	page.WriteString("# Notification templates reference\n\n")
	page.WriteString("This page is generated from the contract table of the notification renderer. It lists every name a notification template can use, and the order of the entries follows the table.\n\n")
	fmt.Fprintf(&page, "The view version is %d. Plural rules follow CLDR version %s.\n\n", viewVersion, language.CLDRVersion)
	page.WriteString("## Entry keys\n\n")
	page.WriteString("An entry of a `notifications` list takes `templates`, a map from event type to a template, and `locale`, a BCP 47 language tag that selects the plural rules.\n\n")
	page.WriteString("## Common values\n\nEvery event offers these in the operator view and the public view.\n\n")
	writeValueTable(&page, commonValues)
	page.WriteString("An event whose facts take variant shapes also offers `case`, whose closed set is the case names of the event.\n\n")
	page.WriteString("## Operator-only values\n\nThe operator view of `slack`, `telegram`, and `discord` adds the object `run`. The public view of `tracker_comment` never holds it.\n\n")
	writeValueTable(&page, []contractValue{runValue})
	page.WriteString("No dispatch produces an escalation event, `auto_merge.merged`, `budget.held`, or `handoff.held`.\n\n")
	page.WriteString("## Events\n\n")
	for _, e := range contractEvents {
		writeEvent(&page, e)
	}
	page.WriteString("## Functions\n\n| Function | Meaning |\n| --- | --- |\n")
	for _, f := range functions {
		fmt.Fprintf(&page, "| `%s` | %s |\n", f.signature(), f.doc)
	}
	page.WriteString("\nEach function is total, so a checked call cannot fail.\n\n")
	page.WriteString("## Constructs\n\nA template is accepted when it uses only these constructs: ")
	page.WriteString(strings.Join(codeSpans(constructs), ", "))
	page.WriteString(".\n\n")
	page.WriteString("## Named templates\n\n")
	page.WriteString("`sortie.default` inserts the built-in text of the destination for the event and case, as written and unescaped. The only call a template can make is `template \"sortie.default\" $`.\n")
	return []byte(page.String())
}

func writeEvent(page *strings.Builder, e contractEvent) {
	fmt.Fprintf(page, "### `%s`\n\n", e.event)
	if len(e.cases) == 0 {
		if len(e.values) == 0 {
			page.WriteString("The event offers no values beyond the common ones.\n\n")
			return
		}
		writeValueTable(page, e.values)
		return
	}
	for _, c := range e.cases {
		fmt.Fprintf(page, "#### Case `%s`\n\n", c.name)
		writeValueTable(page, c.values)
	}
}

func writeValueTable(page *strings.Builder, values []contractValue) {
	page.WriteString("| Name | Kind | Values | May be empty | Meaning |\n| --- | --- | --- | --- | --- |\n")
	writeValueRows(page, "", values)
	page.WriteString("\n")
}

func writeValueRows(page *strings.Builder, prefix string, values []contractValue) {
	for _, v := range values {
		empty := ""
		if v.mayBeEmpty {
			empty = "yes"
		}
		meaning := v.doc
		if v.operatorOnly {
			meaning += ", operator view only"
		}
		fmt.Fprintf(page, "| `%s%s` | %s | %s | %s | %s |\n", prefix, v.name, kindLabel(v), strings.Join(codeSpans(v.closed), ", "), empty, meaning)
		if len(v.members) > 0 {
			writeValueRows(page, prefix+v.name+".", v.members)
		}
	}
}

func kindLabel(v contractValue) string {
	switch v.kind {
	case kindFloat:
		return "float (" + v.unit + ")"
	case kindList:
		return "list of " + v.element.String()
	}
	return v.kind.String()
}

func codeSpans(names []string) []string {
	spans := make([]string, len(names))
	for i, name := range names {
		spans[i] = "`" + name + "`"
	}
	return spans
}
