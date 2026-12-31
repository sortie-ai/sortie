package orchestrator

import (
	"context"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/prompt"
	"github.com/sortie-ai/sortie/internal/storage"
)

type stopRecord struct{ plain, handoff, why string }

var recordedStops = map[string]stopRecord{
	"State.Running":                  {"poll retry ci-retry label-retry label move", "poll retry ci-retry label-retry ci conflict label merge move", "a fix and a merge wait for the run only with a handoff state"},
	"State.Claimed":                  {"poll move", "poll move", "a claim only keeps the poll from starting a second run"},
	"State.RetryAttempts":            {"ci conflict label move", "ci conflict label move", "a waiting retry holds a claim, which stops the poll; auto-merge does not wait"},
	spentInStore:                     {"poll retry ci-retry label-retry label", "poll retry ci-retry label-retry label", "the CI and conflict passes leave it to their timer; auto-merge runs no agent"},
	"State.BudgetExhausted":          {"ci conflict", "ci conflict", "the poll, the timers, and label commands read the store itself"},
	"State.Parked":                   {"poll retry ci conflict move", "poll retry ci conflict move", "a finished pull request needs no agent; commands and queued fixes pass a park"},
	"State.StageHops":                {"poll", "poll", "only the poll moves an issue to its next stage"},
	"State.HandoffHolds":             {"ci move", "poll ci move", "without a handoff state the poll drops the hold; other fixes run beside it"},
	"State.handoffReleased":          {"poll", "poll", "a hold just released skips one poll, whose listing may be stale"},
	"State.ReactionAttempts":         {"ci conflict merge", "ci conflict merge", "the try limit is read where a fix or a merge is created"},
	"State.UsageLimitHolds":          {"poll retry ci-retry label-retry", "poll retry ci-retry label-retry", "a fix may be queued during a limit; its timer holds it"},
	"State.AutoMergePreflightFailed": {"merge", "merge", "it is about auto-merge only"},
	"PendingReaction.EscalatedAt":    {"merge", "merge", "fix watches keep looking for a new commit after escalation"},
	"PendingReaction.Triage":         {"ci conflict", "ci conflict", "only fix watches are triaged"},
}

var recordedUnlisted = map[string]stopRecord{
	"State.Claimed":                  {"poll", "poll", "a claim stands beside a run or a retry, and those are listed"},
	"State.handoffReleased":          {"poll", "poll", "a released issue is work again only once a direct read shows it active"},
	"State.HandoffHolds":             {"", "poll", "with no CI feedback the poll ends the hold, which is a release"},
	"State.AutoMergePreflightFailed": {"merge", "merge", "a token without the merge scope drops the watch by design"},
}

const spentInStore = "budget spent in the store"

type startProbe struct {
	handoff, field string
	value          reflect.Value
	reached        bool
}

func (p *startProbe) set(roots ...any) {
	for _, root := range roots {
		if name, _, _ := strings.Cut(p.field, "."); reflect.TypeOf(root).Elem().Name() == name {
			p.reached = true
			probeSet(root, p.field, p.value)
		}
	}
}

var startPaths = []struct {
	name   string
	starts func(*testing.T, *startProbe) (*State, bool)
}{
	{"poll", pollStarts},
	{"retry", timerStarts("")},
	{"ci-retry", timerStarts(ReactionKindCI)},
	{"label-retry", timerStarts(ReactionKindLabelFix)},
	{"ci", passStarts(ReactionKindCI, reconcileCIStatus)},
	{"conflict", passStarts(ReactionKindMergeConflict, reconcileMergeConflicts)},
	{"label", passStarts(ReactionKindLabelFix, reconcileLabelCommands)},
	{"merge", passStarts(ReactionKindAutoMerge, reconcileAutoMerge)},
	{"move", func(_ *testing.T, p *startProbe) (*State, bool) {
		s := NewState(60000, 4, 0, nil, AgentTotals{})
		p.set(s)
		return nil, !issueIsDriven(s, "P")
	}},
}

func pollStarts(t *testing.T, p *startProbe) (*State, bool) {
	t.Helper()
	wm, store := budgetTickConfig(0), &stubStore{}
	if p.field == spentInStore {
		wm, store.budgetExhaustedIDs = budgetTickConfig(1), map[string]int{"P": 1}
	}
	wm.config.Tracker.HandoffState, wm.config.Workspace.Root = p.handoff, t.TempDir()
	wm.template, _ = prompt.Parse("x", "WORKFLOW.md", 0)
	s, tracker := NewState(60000, 4, 0, nil, AgentTotals{}), &candidateTrackerAdapter{mockTrackerAdapter: &mockTrackerAdapter{},
		fetchCandidatesFn: func(context.Context) ([]domain.Issue, error) {
			return []domain.Issue{candidateIssue("P", "P", "To Do")}, nil
		}}
	o := budgetOrchestrator(s, wm, store, tracker)
	p.set(o, s)
	o.handleTick(context.Background())
	return s, probeStarted(s)
}

func timerStarts(kind string) func(*testing.T, *startProbe) (*State, bool) {
	return func(t *testing.T, p *startProbe) (*State, bool) {
		t.Helper()
		s, store := retryState(t, "P", "P", 1), &mockRetryStore{}
		s.RetryAttempts["P"].ReactionKind, s.RetryAttempts["P"].AgentKind = kind, "mock"
		p.set(s, s.RetryAttempts["P"])
		if p.field == spentInStore {
			store.tokenSum, store.tokenSessionCount = 1500, 2
		}
		params := defaultRetryParams(t, store, &mockRetryTracker{fetchedIssue: candidateIssue("P", "P", "To Do")})
		params.MaxTokens, params.HandoffState = 1000, p.handoff
		HandleRetryTimer(s, "P", params)
		return s, probeStarted(s)
	}
}

func passStarts(kind string, pass func(*State, ReconcileParams, *slog.Logger, context.Context, domain.Metrics)) func(*testing.T, *startProbe) (*State, bool) {
	return func(t *testing.T, p *startProbe) (*State, bool) {
		t.Helper()
		at, merged := retrySlotBaseTime(), false
		s := NewState(60000, 4, 0, nil, AgentTotals{})
		pending := watchOfKind(kind, pullRequestRef{Number: 1, Owner: "o", Repo: "r", Branch: "b", HeadSHA: "h"},
			PendingReaction{IssueID: "P", Identifier: "P", Attempt: 1, AgentKind: "mock", CreatedAt: at})
		s.PendingReactions[ReactionKey("P", kind)] = pending
		p.set(s, pending)
		var scm domain.SCMAdapter = &retrySlotSCM{mergeStatus: domain.PRMergeStatus{HeadSHA: "h", BaseBranch: "main", Mergeability: domain.MergeabilityDirty},
			labelEvents: []domain.LabelEvent{labelEvent("1", "sortie:fix", "a", true, at.Add(-time.Minute))}}
		if kind == ReactionKindAutoMerge {
			scm = &controlledSCMAdapter{mergePRFn: func(context.Context, int, string, string, domain.MergeStrategy, string, string, string) (domain.MergeResult, error) {
				merged = true
				return domain.MergeResult{SHA: "m"}, nil
			}}
		}
		ci := &retrySlotCI{result: domain.CIResult{Status: domain.CIStatusFailing, FailingCount: 1}}
		params := retrySlotParams(newLabelReviewFingerprintStore(), ci, scm, nil, retrySlotBaseTime)
		params.HandoffState, params.AutoMergeReactionConfigured = p.handoff, true
		params.AutoMergeConfig, params.AutoMergePendingTTL = defaultAutoMergeConfig(), params.ReviewPendingTTL
		if p.field == spentInStore {
			params.MaxSessions = 1
		}
		pass(s, params, discardLogger(), context.Background(), &domain.NoopMetrics{})
		s.TrackerOpsWg.Wait()
		entry := s.RetryAttempts["P"]
		return s, merged || (entry != nil && entry.ReactionKind == kind)
	}
}

func probeStarted(s *State) bool {
	e := s.Running["P"]
	if e == nil || e.DispatchID == "" {
		return false
	}
	e.CancelFunc()
	s.WorkerWg.Wait()
	return true
}

func probeValue(typ reflect.Type) (reflect.Value, bool) {
	if typ == nil {
		return reflect.Value{}, false
	}
	far := time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
	real := map[reflect.Type]any{
		reflect.TypeFor[time.Time]():         far,
		reflect.TypeFor[*RunningEntry]():     &RunningEntry{Identifier: "P", Issue: candidateIssue("P", "P", "To Do"), CancelFunc: func() {}},
		reflect.TypeFor[*RunEventLog]():      NewRunEventLog(),
		reflect.TypeFor[*onceState]():        newOnceState(),
		reflect.TypeFor[*HandoffHoldEntry](): &HandoffHoldEntry{Record: storage.HandoffHold{IssueID: "P", PRNumber: 50, PROwner: "acme", PRRepo: "widgets"}},
		reflect.TypeFor[UsageLimitHold]():    UsageLimitHold{ResetsAt: far},
		reflect.TypeFor[UsageLimitHoldKey](): UsageLimitHoldKey{AgentKind: "mock"},
	}[typ]
	kind := typ.Kind()
	if real == nil {
		real = map[reflect.Kind]any{reflect.Bool: true, reflect.String: "x", reflect.Int: 1000, reflect.Int64: 1000, reflect.Float64: 1000}[kind]
	}
	switch {
	case real != nil:
		return reflect.ValueOf(real).Convert(typ), true
	case kind == reflect.Pointer && strings.HasSuffix(typ.Elem().PkgPath(), "orchestrator"):
		return reflect.New(typ.Elem()), true
	case kind == reflect.Slice && typ.Elem().Kind() != reflect.Interface:
		return reflect.MakeSlice(typ, 1, 1), true
	case kind == reflect.Map:
		m, keys, elem := reflect.MakeMap(typ), []any{"P"}, reflect.Zero(typ.Elem())
		if value, ok := probeValue(typ.Elem()); ok {
			elem = value
		}
		for reaction := range reactionKinds {
			keys = append(keys, ReactionKey("P", reaction))
		}
		if key, ok := probeValue(typ.Key()); ok && typ.Key().Kind() != reflect.String {
			keys = []any{key.Interface()}
		}
		for _, key := range keys {
			m.SetMapIndex(reflect.ValueOf(key), elem)
		}
		return m, true
	}
	return reflect.Value{}, false
}

func probeFields(fields map[string]reflect.Type, typ reflect.Type, prefix string) {
	for f := range typ.Fields() {
		fields[prefix+"."+f.Name] = f.Type
		if f.Type.Kind() == reflect.Struct && strings.HasSuffix(f.Type.PkgPath(), "orchestrator") {
			probeFields(fields, f.Type, prefix+"."+f.Name)
		}
	}
}

func probeSet(root any, path string, v reflect.Value) {
	target := reflect.ValueOf(root).Elem()
	for _, name := range strings.Split(path, ".")[1:] {
		f := target.FieldByName(name)
		target = reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem()
	}
	if v.Kind() != reflect.Map || target.IsNil() {
		target.Set(v)
		return
	}
	for it := v.MapRange(); it.Next(); {
		if !target.MapIndex(it.Key()).IsValid() {
			target.SetMapIndex(it.Key(), it.Value())
		}
	}
}

func snapshotLists(s *State) bool {
	snap := captureSnapshot(s).at(retrySlotBaseTime())
	return slices.ContainsFunc(snap.Running, func(e SnapshotRunningEntry) bool { return e.IssueID == "P" }) ||
		slices.ContainsFunc(snap.Retrying, func(e SnapshotRetryEntry) bool { return e.IssueID == "P" }) ||
		slices.ContainsFunc(snap.Parked, func(e SnapshotParkedEntry) bool { return e.IssueID == "P" }) ||
		slices.ContainsFunc(snap.BudgetExhausted, func(e SnapshotBudgetEntry) bool { return e.IssueID == "P" }) ||
		slices.ContainsFunc(snap.Held, func(e SnapshotHeldEntry) bool { return e.IssueID == "P" }) ||
		slices.ContainsFunc(snap.BetweenStages, func(e SnapshotStageHop) bool { return e.IssueID == "P" && e.Hold != nil }) ||
		slices.ContainsFunc(snap.HandoffHolds, func(e SnapshotHandoffHold) bool { return e.IssueID == "P" }) ||
		slices.ContainsFunc(snap.PendingReactions, func(e SnapshotPendingReaction) bool {
			return e.IssueID == "P" && (e.Wait != "" || e.EscalatedAt != nil)
		})
}

func stoppedPaths(t *testing.T, handoff, field string, typ reflect.Type) (stopped, unlisted string) {
	t.Helper()
	value, ok := probeValue(typ)
	if !ok && field != spentInStore {
		return "", ""
	}
	for _, path := range startPaths {
		p := &startProbe{handoff: handoff, field: field, value: value}
		if s, started := path.starts(t, p); !started && (p.reached || field == spentInStore) {
			stopped += path.name + " "
			if s != nil && !snapshotLists(s) {
				unlisted += path.name + " "
			}
		}
	}
	return strings.TrimSpace(stopped), strings.TrimSpace(unlisted)
}

func assertRecorded(t *testing.T, what string, record stopRecord, plain, handoff string) {
	t.Helper()
	if plain != record.plain || handoff != record.handoff || plain+handoff != "" && record.why == "" {
		t.Errorf("%s [%s], with a handoff state [%s]; recorded [%s] and [%s], reason %q", what, plain, handoff, record.plain, record.handoff, record.why)
	}
}

func TestStartPathsAgree(t *testing.T) {
	t.Parallel()
	for _, path := range startPaths {
		for _, handoff := range []string{"", "Review"} {
			if _, started := path.starts(t, &startProbe{handoff: handoff}); !started {
				t.Fatalf("path %q with handoff state %q starts nothing for an issue that nothing holds", path.name, handoff)
			}
		}
	}
	both := NewState(60000, 4, 0, nil, AgentTotals{})
	both.Parked["P"], both.BudgetExhausted["P"] = &ParkedEntry{}, &BudgetExhaustedEntry{}
	if wait, _ := holdOn(both, "P", onFix); wait != waitParked {
		t.Errorf("holdOn(parked and out of budget, onFix) = %q, want %q", wait, waitParked)
	}
	fields := map[string]reflect.Type{}
	for _, root := range []any{Orchestrator{}, State{}, RetryEntry{}, PendingReaction{}} {
		probeFields(fields, reflect.TypeOf(root), reflect.TypeOf(root).Name())
	}
	for _, skipped := range []string{"Orchestrator.state", "PendingReaction.IssueID", "PendingReaction.Kind", "RetryEntry.scheduledAt",
		"PendingReaction.PendingRetryAt", "PendingReaction.CreatedAt", "PendingReaction.HeadRecordedAt", "PendingReaction.WatchRestartedAt"} {
		delete(fields, skipped)
	}
	for field := range recordedStops {
		if _, ok := fields[field]; !ok {
			fields[field] = nil
		}
	}
	for field, typ := range fields {
		t.Run(field, func(t *testing.T) {
			t.Parallel()
			plain, plainUnlisted := stoppedPaths(t, "", field, typ)
			handoff, handoffUnlisted := stoppedPaths(t, "Review", field, typ)
			assertRecorded(t, field+" stops", recordedStops[field], plain, handoff)
			assertRecorded(t, field+" stops an issue the snapshot does not list after", recordedUnlisted[field], plainUnlisted, handoffUnlisted)
		})
	}
}
