package orchestrator

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/domain"
)

// SortForDispatch returns a copy of issues in dispatch order: the first entry
// of the candidate order each issue meets, then priority rank (none last),
// creation time (oldest first, empty last), and identifier. The input slice is
// not modified. Returns nil when issues is empty.
func SortForDispatch(issues []domain.Issue, dispatch config.DispatchConfig) []domain.Issue {
	if len(issues) == 0 {
		return nil
	}
	sorted := slices.Clone(issues)
	slices.SortStableFunc(sorted, func(a, b domain.Issue) int {
		return cmp.Or(
			cmp.Compare(orderEntryIndex(a, dispatch), orderEntryIndex(b, dispatch)),
			compareRank(a.PriorityRank, b.PriorityRank),
			compareCreatedAt(a.CreatedAt, b.CreatedAt),
			cmp.Compare(a.Identifier, b.Identifier),
		)
	})
	return sorted
}

// OrderEntryText describes the candidate order entry the issue meets: its
// index and conditions, or "rest" when no entry takes the issue and rest is
// not written. Returns the empty string when the workflow sets no candidate
// order.
func OrderEntryText(issue domain.Issue, dispatch config.DispatchConfig) string {
	if len(dispatch.CandidateOrder) == 0 {
		return ""
	}
	index := orderEntryIndex(issue, dispatch)
	if index == len(dispatch.CandidateOrder) {
		return config.RestEntry
	}
	return "[" + strconv.Itoa(index) + "] " + entryConditions(dispatch.CandidateOrder[index])
}

// DispatchOrderAttrs returns the log attributes that say why an issue stood
// where it did in the dispatch order, leaving out the ones that do not apply.
func DispatchOrderAttrs(issue domain.Issue, dispatch config.DispatchConfig) []any {
	var attrs []any
	if entry := OrderEntryText(issue, dispatch); entry != "" {
		attrs = append(attrs, slog.String("order_entry", entry))
	}
	if issue.PriorityName != "" {
		attrs = append(attrs, slog.String("priority_name", issue.PriorityName))
	}
	return attrs
}

// orderEntryIndex returns the index of the entry the issue belongs to, which
// is one past the last entry when none takes it and rest is not written.
func orderEntryIndex(issue domain.Issue, dispatch config.DispatchConfig) int {
	rest := len(dispatch.CandidateOrder)
	for i, entry := range dispatch.CandidateOrder {
		switch {
		case entry.Rest:
			rest = i
		case meetsEntry(issue, entry, dispatch):
			return i
		}
	}
	return rest
}

// meetsEntry reports whether every condition entry writes holds for the issue.
func meetsEntry(issue domain.Issue, entry config.CandidateEntry, dispatch config.DispatchConfig) bool {
	if len(entry.Rules) > 0 && !slices.ContainsFunc(entry.Rules, func(name string) bool {
		return meetsRuleConditions(issue, name, dispatch)
	}) {
		return false
	}
	if len(entry.Labels) > 0 && !matchLabels(entry.Labels, issue.Labels) {
		return false
	}
	if len(entry.States) > 0 && !config.ContainsName(entry.States, issue.State) {
		return false
	}
	return entry.Priority == nil || matchPriority(entry.Priority, issue)
}

// meetsRuleConditions reports whether the issue meets the conditions of the
// named rule, whichever rule would run it.
func meetsRuleConditions(issue domain.Issue, name string, dispatch config.DispatchConfig) bool {
	rule, found := dispatch.RuleByName(name)
	if !found {
		return false
	}
	if rule.Stage != "" {
		return carriesLabel(issue.Labels, rule.Stage)
	}
	return matchRule(rule.Match, issue)
}

func entryConditions(entry config.CandidateEntry) string {
	if entry.Rest {
		return config.RestEntry
	}
	var conditions []string
	add := func(condition, operands string) {
		if operands != "" {
			conditions = append(conditions, condition+": "+operands)
		}
	}
	add("rule", strings.Join(entry.Rules, ", "))
	add("labels", strings.Join(entry.Labels, ", "))
	add("state", strings.Join(entry.States, ", "))
	if entry.Priority != nil {
		add("priority", priorityOperands(*entry.Priority))
	}
	return strings.Join(conditions, "; ")
}

func priorityOperands(p config.PriorityPredicate) string {
	switch p.Op {
	case "name":
		return strings.Join(p.Names, ", ")
	case "in":
		values := make([]string, len(p.Values))
		for i, value := range p.Values {
			values[i] = strconv.Itoa(value)
		}
		return p.Op + " " + strings.Join(values, ", ")
	default:
		return p.Op + " " + strconv.Itoa(p.Value)
	}
}

// compareRank orders two priority ranks, lower first; nil sorts last.
func compareRank(a, b *int) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	default:
		return cmp.Compare(*a, *b)
	}
}

// compareCreatedAt compares two ISO-8601 timestamp strings. Non-empty values
// sort lexicographically (oldest first); empty values sort after all
// non-empty values.
func compareCreatedAt(a, b string) int {
	switch {
	case a == "" && b == "":
		return 0
	case a == "":
		return 1
	case b == "":
		return -1
	default:
		return cmp.Compare(a, b)
	}
}

// checkPriorityNames warns about each priority name the workflow writes that
// the tracker does not have, once for each set of written names. A tracker
// that does not know its names yet leaves the check for a later call.
func (o *Orchestrator) checkPriorityNames(ctx context.Context, dispatch config.DispatchConfig) {
	reader, ok := o.trackerAdapter.(domain.PriorityNameReader)
	if !ok {
		return
	}
	written := dispatch.WrittenPriorityNames()
	slices.Sort(written)
	if slices.Equal(written, o.checkedPriorityNames) {
		return
	}
	if len(written) == 0 {
		o.checkedPriorityNames = nil
		return
	}

	known, err := reader.PriorityNames(ctx)
	if err == nil && known == nil {
		return
	}
	o.checkedPriorityNames = written
	if err != nil {
		o.logger.Warn("failed to read tracker priorities for the priority name check",
			slog.Any("error", err))
		return
	}
	for _, name := range written {
		if !config.ContainsName(known, name) {
			o.logger.Warn("priority name missing from tracker priorities",
				slog.String("priority", name))
		}
	}
}
