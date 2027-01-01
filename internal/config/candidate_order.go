package config

import (
	"fmt"
	"maps"
	"slices"
)

const candidateOrderField = "dispatch.candidate_order"

// RestEntry is the candidate order entry that stands for the issues no other
// entry takes.
const RestEntry = "rest"

var candidateConditionAllowed = map[string]bool{
	"labels":   true,
	"state":    true,
	"priority": true,
	"rule":     true,
}

// CandidateEntry is one entry of dispatch.candidate_order. An issue meets
// it when every condition it writes holds; the names within one condition
// are alternatives.
type CandidateEntry struct {
	// Rest is true for the word rest, which has no condition and takes the
	// issues no other entry takes.
	Rest bool

	// Rules holds names of dispatch rules, whose conditions the entry uses.
	Rules []string

	// Labels holds label patterns as written.
	Labels []string

	// States holds tracker state names.
	States []string

	// Priority is nil when the entry writes no priority condition.
	Priority *PriorityPredicate
}

// CandidateOrderPath returns the configuration path of the candidate order
// entry at index.
func CandidateOrderPath(index int) string {
	return fmt.Sprintf("%s[%d]", candidateOrderField, index)
}

// WrittenLabelNames returns the label names dispatch.candidate_order
// writes, each once ignoring letter case; glob patterns are left out.
func (d DispatchConfig) WrittenLabelNames() []string {
	var names []string
	for _, entry := range d.CandidateOrder {
		for _, label := range entry.Labels {
			if !isGlobPattern(label) {
				names = appendNewName(names, label)
			}
		}
	}
	return names
}

// WrittenPriorityNames returns the priority names that dispatch rules and
// dispatch.candidate_order write, each once ignoring letter case.
func (d DispatchConfig) WrittenPriorityNames() []string {
	var names []string
	add := func(predicate *PriorityPredicate) {
		if predicate == nil {
			return
		}
		for _, name := range predicate.Names {
			names = appendNewName(names, name)
		}
	}
	for _, rule := range d.Rules {
		add(rule.Match.Priority)
	}
	for _, entry := range d.CandidateOrder {
		add(entry.Priority)
	}
	return names
}

// parseCandidateOrder decodes dispatch.candidate_order, resolving rule
// names against rules. A nil raw, an absent or null key, yields nil.
func parseCandidateOrder(raw any, rules []DispatchRule) ([]CandidateEntry, error) {
	if raw == nil {
		return nil, nil
	}
	seq, ok := raw.([]any)
	if !ok || len(seq) == 0 {
		return nil, &ConfigError{Field: candidateOrderField, Message: "expected a non-empty list"}
	}

	dispatch := DispatchConfig{Rules: rules}
	entries := make([]CandidateEntry, 0, len(seq))
	for i, elem := range seq {
		field := CandidateOrderPath(i)
		entry, err := parseCandidateEntry(elem, field, dispatch)
		if err != nil {
			return nil, err
		}
		shadowing := slices.IndexFunc(entries, func(earlier CandidateEntry) bool {
			return dispatch.takesEvery(earlier, entry)
		})
		if shadowing >= 0 {
			return nil, &ConfigError{
				Field:   field,
				Message: fmt.Sprintf("no issue reaches this entry, because entry %d takes them all", shadowing),
			}
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func parseCandidateEntry(elem any, field string, dispatch DispatchConfig) (CandidateEntry, error) {
	if elem == RestEntry {
		return CandidateEntry{Rest: true}, nil
	}
	conditions, ok := elem.(map[string]any)
	if !ok || len(conditions) == 0 {
		return CandidateEntry{}, &ConfigError{
			Field:   field,
			Message: "expected labels, state, priority or rule, or the word rest",
		}
	}
	for _, key := range slices.Sorted(maps.Keys(conditions)) {
		if !candidateConditionAllowed[key] {
			return CandidateEntry{}, &ConfigError{
				Field:   field + "." + key,
				Message: "unknown condition; expected labels, state, priority or rule",
			}
		}
	}

	var entry CandidateEntry
	var err error
	if raw, ok := conditions["rule"]; ok {
		if entry.Rules, err = parseRuleNames(raw, field+".rule", dispatch); err != nil {
			return CandidateEntry{}, err
		}
	}
	if raw, ok := conditions["labels"]; ok {
		if entry.Labels, err = parseNameList(raw, field+".labels"); err != nil {
			return CandidateEntry{}, err
		}
		if err := validateGlobPatterns(entry.Labels, field+".labels"); err != nil {
			return CandidateEntry{}, err
		}
	}
	if raw, ok := conditions["state"]; ok {
		if entry.States, err = parseNameList(raw, field+".state"); err != nil {
			return CandidateEntry{}, err
		}
	}
	if raw, ok := conditions["priority"]; ok {
		if entry.Priority, err = parsePriorityPredicate(raw, field+".priority"); err != nil {
			return CandidateEntry{}, err
		}
	}
	return entry, nil
}

func parseRuleNames(raw any, field string, dispatch DispatchConfig) ([]string, error) {
	names, err := parseNameList(raw, field)
	if err != nil {
		return nil, err
	}
	for i, name := range names {
		if dispatch.ruleIndex(name) < 0 {
			return nil, &ConfigError{
				Field:   fmt.Sprintf("%s[%d]", field, i),
				Message: fmt.Sprintf("%q names no dispatch rule", name),
			}
		}
	}
	return names, nil
}

// parseNameList decodes one name or a list of names, and rejects a value
// that holds no name or a blank one.
func parseNameList(raw any, field string) ([]string, error) {
	names, err := parseStringList(raw, field)
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, &ConfigError{Field: field, Message: "needs at least one name"}
	}
	if err := rejectBlank(names, field, "name"); err != nil {
		return nil, err
	}
	return names, nil
}

// takesEvery reports whether every issue that meets later also meets
// earlier, judged by the written names alone: a pattern that covers another
// is not detected.
func (d DispatchConfig) takesEvery(earlier, later CandidateEntry) bool {
	if earlier.Rest {
		return later.Rest
	}
	return allowsAll(d.narrowingRules(earlier), d.narrowingRules(later), slices.Contains[[]string]) &&
		allowsAll(earlier.Labels, later.Labels, ContainsName) &&
		allowsAll(earlier.States, later.States, ContainsName) &&
		allowsAllPriorities(earlier.Priority, later.Priority)
}

// narrowingRules returns the rule names of entry, or nil when one of them
// takes every issue, so that the condition excludes none.
func (d DispatchConfig) narrowingRules(entry CandidateEntry) []string {
	takesEveryIssue := func(name string) bool {
		rule, ok := d.RuleByName(name)
		return ok && rule.IsCatchAll
	}
	if slices.ContainsFunc(entry.Rules, takesEveryIssue) {
		return nil
	}
	return entry.Rules
}

// allowsAll reports whether the condition that lists earlier holds wherever
// the one that lists later does. An empty list is no condition.
func allowsAll(earlier, later []string, has func([]string, string) bool) bool {
	if len(earlier) == 0 {
		return true
	}
	return len(later) > 0 && !slices.ContainsFunc(later, func(name string) bool { return !has(earlier, name) })
}

func allowsAllPriorities(earlier, later *PriorityPredicate) bool {
	if earlier == nil {
		return true
	}
	if later == nil || earlier.Op != later.Op {
		return false
	}
	if earlier.Op == "name" {
		return allowsAll(earlier.Names, later.Names, ContainsName)
	}
	return earlier.Value == later.Value && slices.Equal(earlier.Values, later.Values)
}

func appendNewName(names []string, name string) []string {
	if ContainsName(names, name) {
		return names
	}
	return append(names, name)
}
