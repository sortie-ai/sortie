package orchestrator

type answer uint8

const (
	passes answer = iota
	stops
	elsewhere
)

// The unused argument makes the compiler check the named function.
func decidedBy[F any](F) answer { return elsewhere }

type ownership bool

const (
	sortiesOwn ownership = true
	notOwned   ownership = false
)

// Entries are unkeyed so that the compiler rejects an unanswered act.
type holdReason struct {
	wait  string
	holds func(*State, string) bool
	owned ownership

	newRun       answer
	waitingRetry answer
	queuedFix    answer
	fix          answer
	command      answer
	merge        answer
}

// The first reason that stops an act names the wait, and a park outranks a spent
// budget. This is a function because some deciders read the list.
func holdReasons() []holdReason {
	return []holdReason{
		{waitParked, isParked, sortiesOwn, stops, stops, decidedBy(parkIssue), stops, passes, passes},
		{waitBudget, isOverBudget, notOwned, stops, decidedBy(readIssueBudget), decidedBy(readIssueBudget), stops, decidedBy(commandWaitsForBudget), passes},
		{"handoff_hold", handoffHeld, sortiesOwn, stops, decidedBy(releaseAfterHandoff), decidedBy(reconcileHandoffHolds), decidedBy((*heldCheck).run), passes, passes},
	}
}

func isParked(state *State, issueID string) bool { return state.Parked[issueID] != nil }

func isOverBudget(state *State, issueID string) bool {
	_, exhausted := state.BudgetExhausted[issueID]
	return exhausted
}

func onNewRun(r holdReason) answer       { return r.newRun }
func onWaitingRetry(r holdReason) answer { return r.waitingRetry }
func onQueuedFix(r holdReason) answer    { return r.queuedFix }
func onFix(r holdReason) answer          { return r.fix }
func onCommand(r holdReason) answer      { return r.command }
func onMerge(r holdReason) answer        { return r.merge }

func holdOn(state *State, issueID string, act func(holdReason) answer) (wait string, held bool) {
	for _, r := range holdReasons() {
		if act(r) == stops && r.holds(state, issueID) {
			return r.wait, true
		}
	}
	return "", false
}

func heldBySortie(state *State, issueID string) bool {
	for _, r := range holdReasons() {
		if r.owned == sortiesOwn && r.holds(state, issueID) {
			return true
		}
	}
	return false
}
