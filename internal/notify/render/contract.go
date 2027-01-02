package render

import (
	"slices"

	"github.com/sortie-ai/sortie/internal/domain"
)

// Role selects which view and which built-in rendering a destination uses.
type Role uint8

const (
	// RoleOperator is the role of slack, telegram, and discord.
	RoleOperator Role = iota

	// RolePublic is the role of tracker_comment.
	RolePublic
)

// Profile selects the synthetic values a template is rendered against.
type Profile uint8

const (
	// ProfileFull gives every value its example.
	ProfileFull Profile = iota

	// ProfileBare empties every bool, number, list, and possibly empty string.
	ProfileBare

	// ProfileUnknown is the full profile with every closed-set string set to
	// a value outside its set.
	ProfileUnknown
)

const (
	// Placeholder is what sortie.default renders in a synthetic render.
	Placeholder = "[sortie.default]"

	// OutputLimit is the most bytes a template's output holds.
	OutputLimit = 16384
)

// unknownValue stands for a closed-set member a later release may add.
const unknownValue = "unknown_value"

type valueKind uint8

const (
	kindString valueKind = iota
	kindInt
	kindFloat
	kindBool
	kindList
	kindObject
)

func (k valueKind) String() string {
	return [...]string{"string", "int", "float", "bool", "list", "object"}[k]
}

type contractValue struct {
	name         string
	kind         valueKind
	unit         string
	element      valueKind
	members      []contractValue
	closed       []string
	mayBeEmpty   bool
	operatorOnly bool
	example      any
	doc          string
}

type contractEvent struct {
	event  domain.EventType
	values []contractValue
	cases  []contractCase
}

type contractCase struct {
	name   string
	values []contractValue
}

func str(name, example, doc string) contractValue {
	return contractValue{name: name, kind: kindString, example: example, doc: doc}
}

func closedStr(name, doc string, members ...string) contractValue {
	return contractValue{name: name, kind: kindString, closed: members, example: members[0], doc: doc}
}

func count(name, doc string) contractValue {
	return contractValue{name: name, kind: kindInt, example: 3, doc: doc}
}

func seconds(name string, example float64, doc string) contractValue {
	return contractValue{name: name, kind: kindFloat, unit: "seconds", example: example, doc: doc}
}

func dollars(name string, example float64, doc string) contractValue {
	return contractValue{name: name, kind: kindFloat, unit: "usd", example: example, doc: doc}
}

func flag(name, doc string) contractValue {
	return contractValue{name: name, kind: kindBool, example: true, doc: doc}
}

func strList(name string, example []string, doc string) contractValue {
	return contractValue{name: name, kind: kindList, element: kindString, example: example, doc: doc}
}

func objList(name, doc string, members ...contractValue) contractValue {
	return contractValue{name: name, kind: kindList, element: kindObject, members: members, doc: doc}
}

func object(name, doc string, members ...contractValue) contractValue {
	return contractValue{name: name, kind: kindObject, members: members, doc: doc}
}

func (v contractValue) empty() contractValue {
	v.mayBeEmpty = true
	return v
}

func (v contractValue) operatorView() contractValue {
	v.operatorOnly = true
	return v
}

var commonValues = []contractValue{
	str("event", "session.completed", "The event type"),
	closedStr("severity", "The severity of the event", "info", "warning", "critical"),
	str("issue", "PROJ-123", "The display form of the issue identifier"),
}

var runValue = object("run", "The run that produced the event",
	str("session_id", "sess-1", "The session identifier, empty until one is accepted and on an event no dispatch produced").empty(),
	str("dispatch_id", "disp-1", "The dispatch identifier, empty on an event no dispatch produced").empty(),
	count("attempt", "The retry or continuation attempt, 0 on the first run and on an event no dispatch produced"),
	flag("has_attempt", "Whether the notification carries an attempt, false on the first run and on an event no dispatch produced"),
	str("agent", "claude-code", "The dispatch-frozen agent kind, empty when none is resolved and on an event no dispatch produced").empty(),
	str("source", "sortie-host", "The Sortie instance, the host name by default, empty when the host name is unknown").empty(),
	str("sent_at", "2026-06-10T14:03:05Z", "The send time"),
	str("chain_id", "chain-1", "The stage chain identifier, empty except on a stage event").empty(),
)

var (
	vElapsed       = seconds("elapsed_seconds", 3723, "Run time")
	vTurns         = count("turns", "Turns taken")
	vFixTurns      = count("turns", "Continuation turns run")
	vRef           = refValue("The commit under test")
	vPR            = count("pr_number", "The pull request")
	vOwner         = str("owner", "acme", "The repository owner")
	vRepo          = str("repo", "widgets", "The repository name")
	vTargetState   = str("target_state", "Done", "The tracker state the transition targeted")
	vStageFrom     = str("from_stage", "todo", "The source stage rule")
	vStageTo       = str("to_stage", "review", "The target stage rule")
	vHopCount      = count("hop_count", "The hop count")
	vAgentTextBody = str("agent_text", "Waiting for a decision on the schema.", "The agent's statement, masked of registered secrets, empty when the agent gave none").empty()
)

func refValue(doc string) contractValue {
	return str("ref", "9f2c1ab", doc)
}

func retryScheduled(doc string) contractValue {
	return flag("retry_scheduled", doc)
}

func stageReason(doc string) contractValue {
	return closedStr("stage_reason", doc, "failed", "ceiling").empty()
}

func ciFailureValues(ref contractValue) []contractValue {
	return []contractValue{
		ref,
		count("attempts", "CI-fix continuations run"),
		count("failing_count", "Failing checks"),
		flag("has_failing_checks", "failing_count is above zero"),
		objList("checks", "Every check run, in result order",
			str("name", "build", "The check name"),
			str("conclusion", "failure", "The conclusion the forge reports, an open set"),
			str("details_url", "https://ci.example.com/runs/1", "The details link, empty when none").empty(),
			flag("failing", "Whether the check failed"),
		),
		strList("failing_check_names", []string{"build", "lint"}, "The names of the failing checks"),
	}
}

var contractEvents = []contractEvent{
	{event: domain.EventTypeSessionStarted},
	{event: domain.EventSessionCompleted, values: []contractValue{
		vElapsed, vTurns, retryScheduled("The issue is re-queued"),
	}},
	{event: domain.EventSessionStopped, values: []contractValue{
		vElapsed, vTurns,
		closedStr("stop_reason", "The soft stop the agent signaled", "blocked", "needs-human-review", "no-change-needed"),
		vAgentTextBody,
	}},
	{event: domain.EventSessionFailed, values: []contractValue{
		vElapsed, retryScheduled("A retry is scheduled"),
		count("next_attempt", "The scheduled attempt, 0 when no retry is scheduled"),
	}},
	{event: domain.EventEscalationCIFailure, cases: []contractCase{
		{name: "exhausted", values: ciFailureValues(vRef)},
		{name: "triage", values: []contractValue{vRef}},
		{name: "handoff", values: append(ciFailureValues(refValue("The commit under test, or the branch when no commit is known")),
			closedStr("reason", "Why the handoff needs a person",
				"limit_reached", "fixes_used_up", "fix_refused", "triage", "merge_conflict", "checks_unreadable",
				"other_app_failed", "commit_missing", "pull_request_closed", domain.HandoffReasonWriteRefused),
		)},
	}},
	{event: domain.EventEscalationReviewComments, cases: []contractCase{
		{name: "exhausted", values: []contractValue{vPR, str("branch", "feature/login", "The pull request branch"), vFixTurns}},
		{name: "triage", values: []contractValue{vPR}},
	}},
	{event: domain.EventEscalationBotReview, cases: []contractCase{
		{name: "exhausted", values: []contractValue{vPR, vFixTurns}},
		{name: "triage", values: []contractValue{vPR}},
	}},
	{event: domain.EventEscalationMergeConflicts, cases: []contractCase{
		{name: "exhausted", values: []contractValue{
			vPR,
			count("attempts", "Conflict observations that counted against the budget"),
			count("dispatched_turns", "Resolution turns actually dispatched, attempts less one"),
		}},
		{name: "triage", values: []contractValue{vPR}},
	}},
	{event: domain.EventEscalationAutoMerge, values: []contractValue{vPR, count("turns", "Merge tries made")}},
	{event: domain.EventEscalationMergeCompletion, cases: []contractCase{
		{name: "transition_failed", values: []contractValue{
			vOwner, vRepo, vPR, vTargetState,
			count("attempts", "Transition calls made"),
		}},
		{name: "missing_sha", values: []contractValue{
			vOwner, vRepo, vPR, vTargetState,
			seconds("waited_seconds", 125, "Time waited for the merge commit"),
		}},
	}},
	{event: domain.EventAutoMergeMerged, values: []contractValue{
		vOwner, vRepo, vPR,
		closedStr("strategy", "The merge strategy", "merge", "squash", "rebase"),
		str("sha", "4be7d20", "The merge commit, empty when none was reported").empty(),
	}},
	{event: domain.EventBudgetHeld, values: []contractValue{
		closedStr("reason", "What bounded the issue", "money_budget", "token_budget", "session_budget"),
		str("ceiling_setting", "budget.max_usd_per_issue", "The setting that bounds reason, empty when none is known").empty(),
		str("exhausted_at", "2026-06-10T14:03:05Z", "When the hold was recorded"),
		count("used_sessions", "Sessions used"),
		count("budget_sessions", "The session ceiling"),
		flag("has_session_budget", "budget_sessions is above zero"),
		count("used_tokens", "Tokens used"),
		count("budget_tokens", "The token ceiling"),
		flag("has_token_figure", "The token ceiling is above zero and a token total was recorded"),
		flag("used_tokens_complete", "The token total is exact"),
		flag("used_tokens_known", "The token total is exact or a lower bound above zero"),
		dollars("used_usd", 12.5, "Estimated cost"),
		dollars("budget_usd", 25, "The cost ceiling"),
		flag("has_money_figure", "The cost ceiling is above zero and a cost was recorded"),
		flag("used_usd_complete", "The cost is exact"),
		flag("used_usd_known", "The cost is exact or a lower bound above zero"),
		count("stopped_in_flight", "Sessions stopped in flight"),
		flag("has_stopped_in_flight", "stopped_in_flight is above zero"),
	}},
	{event: domain.EventHandoffHeld, values: []contractValue{
		refValue("The pushed commit, empty when it is not known").empty(), vPR,
		seconds("limit_seconds", 7200, "The longest the handoff waits"),
	}},
	{event: domain.EventStageAdvanced, values: []contractValue{
		vStageFrom, vStageTo, vHopCount, stageReason("Always empty on this event"),
	}},
	{event: domain.EventStageNotAdvanced, values: []contractValue{
		vStageFrom, vStageTo, vHopCount, stageReason("Why the issue was not advanced: the next label could not be added, or the hop ceiling was reached"),
	}},
	{event: domain.EventAgentMessage, values: []contractValue{
		str("title", "Schema decision", "The agent's title").operatorView(),
		str("body", "Which column type should hold the amount?", "The agent's body").operatorView(),
		closedStr("category", "The agent's category, empty when none",
			"decision_needed", "progress", "blocked", "completed", "other").empty().operatorView(),
	}},
}

func eventRow(event domain.EventType) (contractEvent, bool) {
	i := slices.IndexFunc(contractEvents, func(e contractEvent) bool { return e.event == event })
	if i < 0 {
		return contractEvent{}, false
	}
	return contractEvents[i], true
}

// Cases returns the case names of event in table order, and nil for an event
// without cases.
func Cases(event domain.EventType) []string {
	row, _ := eventRow(event)
	names := make([]string, 0, len(row.cases))
	for _, c := range row.cases {
		names = append(names, c.name)
	}
	if len(names) == 0 {
		return nil
	}
	return names
}

func caseValue(event domain.EventType) contractValue {
	names := Cases(event)
	return contractValue{name: "case", kind: kindString, closed: names, example: names[0], doc: "The shape of the event's facts"}
}

// An empty caseName on an event with cases selects the values every case
// offers, which is what a plain string template sees.
func offered(role Role, event domain.EventType, caseName string) ([]contractValue, bool) {
	row, ok := eventRow(event)
	if !ok {
		return nil, false
	}
	own := row.values
	hasCases := len(row.cases) > 0
	switch {
	case hasCases && caseName == "":
		own = sharedValues(row.cases)
	case hasCases:
		i := slices.IndexFunc(row.cases, func(c contractCase) bool { return c.name == caseName })
		if i < 0 {
			return nil, false
		}
		own = row.cases[i].values
	case caseName != "":
		return nil, false
	}

	values := slices.Clone(commonValues)
	if hasCases {
		values = append(values, caseValue(event))
	}
	for _, v := range own {
		if role == RoleOperator || !v.operatorOnly {
			values = append(values, v)
		}
	}
	if role == RoleOperator {
		values = append(values, runValue)
	}
	return values, true
}

func sharedValues(cases []contractCase) []contractValue {
	var shared []contractValue
	for _, v := range cases[0].values {
		inAll := true
		for _, c := range cases[1:] {
			if !slices.ContainsFunc(c.values, func(o contractValue) bool { return o.name == v.name && o.kind == v.kind }) {
				inAll = false
				break
			}
		}
		if inAll {
			shared = append(shared, v)
		}
	}
	return shared
}

func hasValue(values []contractValue, name string) bool {
	return slices.ContainsFunc(values, func(v contractValue) bool { return v.name == name })
}
