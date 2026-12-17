package main

import (
	"strings"
	"testing"

	"github.com/sortie-ai/sortie/internal/notify/render"
)

func baseListing() render.Listing {
	return render.Listing{
		ViewVersion:    1,
		CLDRVersion:    "47",
		EntryKeys:      []string{"templates"},
		NamedTemplates: []string{"default"},
		Constructs:     []string{"if"},
		Functions:      []render.ListingFunction{{Name: "plural", Signature: "plural(n int) string"}},
		Common: []render.ListingValue{
			{Name: "severity", Kind: "string", Values: []string{"info", "error"}},
			{Name: "note", Kind: "string"},
			{Name: "issue", Kind: "object", Members: []render.ListingValue{{Name: "id", Kind: "string"}}},
		},
		Events: []render.ListingEvent{
			{Event: "session.failed", Values: []render.ListingValue{{Name: "error", Kind: "string"}}},
			{Event: "agent.message", Cases: []render.ListingCase{
				{Case: "a", Values: []render.ListingValue{{Name: "text", Kind: "string"}, {Name: "count", Kind: "int"}}},
				{Case: "b", Values: []render.ListingValue{{Name: "text", Kind: "string"}}},
			}},
		},
	}
}

func TestCompare(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		mutate func(l *render.Listing)
		want   string
	}{
		{name: "removed event", mutate: func(l *render.Listing) { l.Events = l.Events[:1] }, want: "agent.message"},
		{name: "removed case", mutate: func(l *render.Listing) { l.Events[1].Cases = l.Events[1].Cases[:1] }, want: "agent.message:b"},
		{name: "renamed value", mutate: func(l *render.Listing) { l.Common[1].Name = "memo" }, want: "common.note"},
		{name: "removed member", mutate: func(l *render.Listing) { l.Common[2].Members = nil }, want: "common.issue.id"},
		{name: "changed kind", mutate: func(l *render.Listing) { l.Common[1].Kind = "int" }, want: "common.note"},
		{name: "shrunk closed set", mutate: func(l *render.Listing) { l.Common[0].Values = []string{"info"} }, want: "error"},
		{name: "newly closed set", mutate: func(l *render.Listing) { l.Common[1].Values = []string{"x"} }, want: "common.note"},
		{name: "newly possibly empty", mutate: func(l *render.Listing) { l.Common[1].MayBeEmpty = true }, want: "common.note"},
		{name: "newly operator-only", mutate: func(l *render.Listing) { l.Common[1].OperatorOnly = true }, want: "common.note"},
		{
			name: "new case changing the kind of a value every old case offered",
			mutate: func(l *render.Listing) {
				l.Events[1].Cases = append(l.Events[1].Cases, render.ListingCase{Case: "c", Values: []render.ListingValue{{Name: "text", Kind: "int"}}})
			},
			want: "agent.message:c.text",
		},
		{
			name: "new case lacking a value every old case offered",
			mutate: func(l *render.Listing) {
				l.Events[1].Cases = append(l.Events[1].Cases, render.ListingCase{Case: "c", Values: []render.ListingValue{{Name: "count", Kind: "int"}}})
			},
			want: "agent.message:c",
		},
		{
			name: "new case on an event that had none lacking an old value",
			mutate: func(l *render.Listing) {
				l.Events[0].Cases = []render.ListingCase{{Case: "x"}}
			},
			want: "session.failed:x",
		},
		{name: "removed function", mutate: func(l *render.Listing) { l.Functions = nil }, want: "plural"},
		{name: "changed function", mutate: func(l *render.Listing) { l.Functions[0].Signature = "plural(n float) string" }, want: "plural"},
		{name: "removed construct", mutate: func(l *render.Listing) { l.Constructs = nil }, want: "if"},
		{name: "removed entry key", mutate: func(l *render.Listing) { l.EntryKeys = nil }, want: "templates"},
		{name: "removed named template", mutate: func(l *render.Listing) { l.NamedTemplates = nil }, want: "default"},
		{name: "changed view version", mutate: func(l *render.Listing) { l.ViewVersion = 2 }, want: "view_version"},
		{name: "changed cldr version", mutate: func(l *render.Listing) { l.CLDRVersion = "48" }, want: "cldr_version"},

		{name: "added value", mutate: func(l *render.Listing) {
			l.Common = append(l.Common, render.ListingValue{Name: "extra", Kind: "string"})
		}},
		{name: "added alias", mutate: func(l *render.Listing) {
			l.EntryKeys = append(l.EntryKeys, "tpl")
			l.NamedTemplates = append(l.NamedTemplates, "alias")
		}},
		{name: "grown closed set", mutate: func(l *render.Listing) { l.Common[0].Values = append(l.Common[0].Values, "warn") }},
		{name: "added event", mutate: func(l *render.Listing) {
			l.Events = append(l.Events, render.ListingEvent{Event: "run.started"})
		}},
		{name: "event gained cases that keep its values", mutate: func(l *render.Listing) {
			l.Events[0].Cases = []render.ListingCase{{Case: "x", Values: l.Events[0].Values}}
			l.Events[0].Values = nil
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			current := baseListing()
			tt.mutate(&current)

			got := compare(baseListing(), current)

			if tt.want == "" {
				if len(got) != 0 {
					t.Fatalf("compare(%s) = %q, want no differences", tt.name, got)
				}
				return
			}
			if len(got) != 1 || !strings.Contains(got[0], tt.want) {
				t.Errorf("compare(%s) = %q, want one line naming %q", tt.name, got, tt.want)
			}
		})
	}
}

func TestCompareNewCaseSkipsValueOldCasesOfferWithDifferentKinds(t *testing.T) {
	t.Parallel()

	old := baseListing()
	old.Events[1].Cases[1].Values = []render.ListingValue{{Name: "text", Kind: "int"}}
	current := baseListing()
	current.Events[1].Cases = append(old.Events[1].Cases, render.ListingCase{Case: "c"})

	if got := compare(old, current); len(got) != 0 {
		t.Errorf("compare() = %q, want no differences", got)
	}
}

func TestFindings(t *testing.T) {
	t.Parallel()

	const header = "# accepted template changes\n"
	const removedPlural = "removed function plural"

	tests := []struct {
		name        string
		differences []string
		file        string
		want        []string
	}{
		{name: "deprecated line acknowledges", differences: []string{removedPlural}, file: header + "deprecated: " + removedPlural + "\n"},
		{name: "defect line acknowledges", differences: []string{removedPlural}, file: header + "defect: " + removedPlural + "\n"},
		{name: "unacknowledged difference", differences: []string{removedPlural}, file: header, want: []string{removedPlural}},
		{name: "stale line", file: header + "deprecated: " + removedPlural + "\n", want: []string{removedPlural}},
		{name: "line without a reason word is reported once", file: header + removedPlural + "\n", want: []string{removedPlural}},
		{name: "blank line after the header", file: header + "\n", want: []string{"line 2"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			acks, err := parseAcknowledgements(strings.NewReader(tt.file))
			if err != nil {
				t.Fatalf("parseAcknowledgements(%q) error = %v", tt.file, err)
			}

			got := findings(tt.differences, acks)

			if len(got) != len(tt.want) {
				t.Fatalf("findings(%q, %q) = %q, want %d lines naming %q", tt.differences, tt.file, got, len(tt.want), tt.want)
			}
			for i, line := range got {
				if !strings.Contains(line, tt.want[i]) {
					t.Errorf("findings(%q, %q)[%d] = %q, want it to name %q", tt.differences, tt.file, i, line, tt.want[i])
				}
			}
		})
	}
}
