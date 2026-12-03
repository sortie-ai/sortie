package opencode

import (
	"fmt"
	"slices"
	"strings"
)

// overlapMessage returns the message reported when allowed and denied name
// at least one common tool, or "" when they do not overlap.
func overlapMessage(allowed, denied []string) string {
	allowedSet := make(map[string]struct{}, len(allowed))
	for _, key := range allowed {
		allowedSet[key] = struct{}{}
	}

	var conflicts []string
	for _, key := range denied {
		if _, ok := allowedSet[key]; ok {
			conflicts = append(conflicts, key)
		}
	}
	if len(conflicts) == 0 {
		return ""
	}

	slices.Sort(conflicts)
	return fmt.Sprintf("allowed_tools and denied_tools overlap: %s", strings.Join(conflicts, ", "))
}
