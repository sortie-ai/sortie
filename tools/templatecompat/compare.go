package main

import (
	"bufio"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/sortie-ai/sortie/internal/notify/render"
)

const acknowledgementFile = "accepted-template-changes.txt"

var reasonWords = []string{"deprecated:", "defect:"}

// acknowledgement is one line of the acknowledgement file; reason is empty
// when it opens with no reason word.
type acknowledgement struct {
	line       int
	reason     string
	difference string
	text       string
}

// compare returns one line per incompatible change from old to current;
// every other change is compatible.
func compare(old, current render.Listing) []string {
	var out []string
	if v, w := fmt.Sprint(old.ViewVersion), fmt.Sprint(current.ViewVersion); v != w {
		out = append(out, fmt.Sprintf("changed view_version from %s to %s", v, w))
	}
	if old.CLDRVersion != current.CLDRVersion {
		out = append(out, fmt.Sprintf("changed cldr_version from %s to %s", old.CLDRVersion, current.CLDRVersion))
	}
	out = append(out, removedNames("entry key", old.EntryKeys, current.EntryKeys)...)
	out = append(out, removedNames("named template", old.NamedTemplates, current.NamedTemplates)...)
	out = append(out, removedNames("construct", old.Constructs, current.Constructs)...)
	out = append(out, compareFunctions(old, current)...)
	out = append(out, compareValues("common", old.Common, current.Common)...)
	out = append(out, compareOperatorOnly(old, current)...)
	out = append(out, compareEvents(old, current)...)
	return out
}

func removedNames(what string, old, current []string) []string {
	var out []string
	for _, name := range old {
		if !slices.Contains(current, name) {
			out = append(out, fmt.Sprintf("removed %s %s", what, name))
		}
	}
	return out
}

func compareFunctions(old, current render.Listing) []string {
	var out []string
	for _, f := range old.Functions {
		i := slices.IndexFunc(current.Functions, func(g render.ListingFunction) bool { return g.Name == f.Name })
		switch {
		case i < 0:
			out = append(out, "removed function "+f.Name)
		case current.Functions[i].Signature != f.Signature:
			out = append(out, "changed function "+f.Name)
		}
	}
	return out
}

// compareValues compares values under the dotted path prefix, descending into
// members.
func compareValues(prefix string, old, current []render.ListingValue) []string {
	var out []string
	for _, o := range old {
		path := prefix + "." + o.Name
		c, ok := findValue(current, o.Name)
		if !ok {
			out = append(out, "removed value "+path)
			continue
		}
		out = append(out, compareValue(path, o, c)...)
	}
	return out
}

func compareValue(path string, old, current render.ListingValue) []string {
	if old.Kind != current.Kind || old.Unit != current.Unit || old.Element != current.Element {
		return []string{"changed kind of " + path}
	}
	var out []string
	switch {
	case len(old.Values) == 0 && len(current.Values) > 0:
		out = append(out, "closed the value set of "+path)
	default:
		for _, v := range old.Values {
			if !slices.Contains(current.Values, v) {
				out = append(out, fmt.Sprintf("removed closed-set value %s %s", path, v))
			}
		}
	}
	if current.MayBeEmpty && !old.MayBeEmpty {
		out = append(out, fmt.Sprintf("made %s possibly empty", path))
	}
	if current.OperatorOnly && !old.OperatorOnly {
		out = append(out, fmt.Sprintf("made %s operator-only", path))
	}
	return append(out, compareValues(path, old.Members, current.Members)...)
}

func findValue(values []render.ListingValue, name string) (render.ListingValue, bool) {
	i := slices.IndexFunc(values, func(v render.ListingValue) bool { return v.Name == name })
	if i < 0 {
		return render.ListingValue{}, false
	}
	return values[i], true
}

// compareOperatorOnly paths a value under its own name, so the members of
// run read run.<member>.
func compareOperatorOnly(old, current render.Listing) []string {
	var out []string
	for _, o := range old.OperatorOnly {
		c, ok := findValue(current.OperatorOnly, o.Name)
		if !ok {
			out = append(out, "removed value "+o.Name)
			continue
		}
		out = append(out, compareValue(o.Name, o, c)...)
	}
	return out
}

func compareEvents(old, current render.Listing) []string {
	var out []string
	for _, o := range old.Events {
		i := slices.IndexFunc(current.Events, func(e render.ListingEvent) bool { return e.Event == o.Event })
		if i < 0 {
			out = append(out, "removed event "+o.Event)
			continue
		}
		out = append(out, compareEvent(o, current.Events[i])...)
	}
	return out
}

func compareEvent(old, current render.ListingEvent) []string {
	event := old.Event
	var out []string
	for _, oc := range old.Cases {
		path := event + ":" + oc.Case
		i := slices.IndexFunc(current.Cases, func(c render.ListingCase) bool { return c.Case == oc.Case })
		if i < 0 {
			out = append(out, "removed case "+path)
			continue
		}
		out = append(out, compareValues(path, oc.Values, current.Cases[i].Values)...)
	}
	if len(old.Cases) == 0 && len(current.Cases) == 0 {
		out = append(out, compareValues(event, old.Values, current.Values)...)
	}
	offered := offeredByEveryOldCase(old)
	for _, c := range current.Cases {
		if slices.ContainsFunc(old.Cases, func(oc render.ListingCase) bool { return oc.Case == c.Case }) {
			continue
		}
		path := event + ":" + c.Case
		for _, v := range offered {
			kept, ok := findValue(c.Values, v.Name)
			if !ok {
				out = append(out, fmt.Sprintf("added case %s without %s", path, v.Name))
				continue
			}
			out = append(out, compareValue(path+"."+v.Name, v, kept)...)
		}
	}
	return out
}

// offeredByEveryOldCase returns the values every old case offered, or the
// old event's own values when it had no cases.
func offeredByEveryOldCase(old render.ListingEvent) []render.ListingValue {
	if len(old.Cases) == 0 {
		return old.Values
	}
	var offered []render.ListingValue
	for _, v := range old.Cases[0].Values {
		inEvery := true
		for _, c := range old.Cases[1:] {
			if kept, ok := findValue(c.Values, v.Name); !ok || kept.Kind != v.Kind {
				inEvery = false
				break
			}
		}
		if inEvery {
			offered = append(offered, v)
		}
	}
	return offered
}

// parseAcknowledgements skips the header line and keeps every other line.
func parseAcknowledgements(r io.Reader) ([]acknowledgement, error) {
	var acks []acknowledgement
	scanner := bufio.NewScanner(r)
	for n := 1; scanner.Scan(); n++ {
		if n == 1 {
			continue
		}
		text := scanner.Text()
		ack := acknowledgement{line: n, text: text}
		for _, word := range reasonWords {
			if rest, ok := strings.CutPrefix(text, word+" "); ok {
				ack.reason = word
				ack.difference = strings.TrimSpace(rest)
				break
			}
		}
		acks = append(acks, ack)
	}
	return acks, scanner.Err()
}

// findings returns every difference no acknowledgement names, then every
// acknowledgement that names no difference or opens with no reason word.
func findings(differences []string, acks []acknowledgement) []string {
	acknowledged := make(map[string]bool, len(acks))
	for _, a := range acks {
		if a.reason != "" {
			acknowledged[a.difference] = true
		}
	}
	var out []string
	for _, d := range differences {
		if !acknowledged[d] {
			out = append(out, d)
		}
	}
	for _, a := range acks {
		switch {
		case a.reason == "":
			out = append(out, fmt.Sprintf("%s line %d opens with no reason word (deprecated: or defect:): %s", acknowledgementFile, a.line, a.text))
		case !slices.Contains(differences, a.difference):
			out = append(out, fmt.Sprintf("%s line %d is stale, it names no current difference; delete it: %s", acknowledgementFile, a.line, a.text))
		}
	}
	return out
}
