package orchestrator

// answer is what a hold says about one act.
type answer uint8

const (
	passes answer = iota
	stops
	elsewhere
)

// decidedBy marks an act that the named function decides on its own terms.
// The argument exists so that the compiler checks the name.
func decidedBy[F any](F) answer { return elsewhere }

type ownership bool

const (
	sortiesOwn ownership = true
	notOwned   ownership = false
)

// holdReason is one thing that keeps an issue waiting. Entries are unkeyed so
// that the compiler rejects a reason that leaves an act unanswered.
type holdReason struct {
	wait  string
	holds func(*State, string) bool
	// Whether a tracker reading of a held issue is Sortie's own work rather
	// than a person's move.
	owned ownership

	newRun       answer
	waitingRetry answer
	queuedFix    answer
	fix          answer
	command      answer
	merge        answer
}

// holdReasons is ordered: the first reason that stops an act names the wait,
// and a park outranks a spent budget because only a release lifts it. It is a
// function because some deciders ask the list themselves.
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

// holdOn returns the wait of the first reason that stops the act for the
// issue.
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
