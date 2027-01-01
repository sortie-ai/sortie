package orchestrator

import "strings"

// GlobalAvailableSlots returns the number of dispatch slots available under
// the global concurrency limit. The result is never negative.
func GlobalAvailableSlots(maxConcurrentAgents, runningCount int) int {
	return max(maxConcurrentAgents-runningCount, 0)
}

// StateAvailableSlots returns the number of dispatch slots available for the
// given issue state. If a per-state limit exists in maxConcurrentByState, it
// returns max(limit - stateRunningCount, 0). If no per-state limit exists,
// it returns globalAvailable as a fallback. The state parameter is normalized
// to lowercase before lookup.
func StateAvailableSlots(state string, maxConcurrentByState map[string]int, stateRunningCount, globalAvailable int) int {
	normalized := strings.ToLower(state)
	if limit, ok := maxConcurrentByState[normalized]; ok {
		return max(limit-stateRunningCount, 0)
	}
	return globalAvailable
}

// HasAvailableSlots reports whether dispatch is permitted for an issue in
// the given state, considering both global and per-state limits.
func HasAvailableSlots(s *State, issueState string) bool {
	return hasSlotBeyond(s, slotCount{}, issueState)
}

// slotCount counts agent slots, in total and by lowercased issue state.
type slotCount struct {
	total   int
	byState map[string]int
}

// add counts one slot. A slot with an empty issueState counts in the total
// only.
func (c *slotCount) add(issueState string) {
	c.total++
	if issueState == "" {
		return
	}
	if c.byState == nil {
		c.byState = make(map[string]int)
	}
	c.byState[strings.ToLower(issueState)]++
}

// globalSlotsBeyond returns the global slots free once the running sessions
// and the taken slots are counted. The result is never negative.
func globalSlotsBeyond(s *State, taken slotCount) int {
	return max(GlobalAvailableSlots(s.MaxConcurrentAgents, len(s.Running))-taken.total, 0)
}

// hasSlotBeyond reports whether a slot for an issue in issueState is free
// under both limits once the running sessions and the taken slots are counted.
func hasSlotBeyond(s *State, taken slotCount, issueState string) bool {
	globalAvail := globalSlotsBeyond(s, taken)
	if globalAvail == 0 {
		return false
	}
	stateTaken := RunningCountByState(s.Running, issueState) + taken.byState[strings.ToLower(issueState)]
	return StateAvailableSlots(issueState, s.MaxConcurrentByState, stateTaken, globalAvail) > 0
}
