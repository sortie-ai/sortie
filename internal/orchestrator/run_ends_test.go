package orchestrator

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/workspace"
)

var recordedRunEnds = map[[2]string]struct{ ends, why string }{
	{"first", "watches=[bot-review ci label-fix label-review merge merge-completion merge-conflict review] retry=none claimed=false park=none"}: {"normal, needs-human-review, no-change-needed", "the handoff succeeded, so every watch on the pull request starts"},
	{"first", "watches=[] retry=error/ claimed=true park=none"}:                                                                                 {"plain error, absence, agent_not_found, invalid_workspace_cwd, response_timeout, turn_timeout, port_exit, response_error, turn_failed, turn_incomplete, turn_request_limit, credential_unverified, usage_limit", "a failed or withheld run is retried with backoff"},
	{"first", "watches=[] retry=none claimed=false park=none"}:                                                                                  {"cancelled, turn_cancelled", "cancelled is Sortie's own stop; only the mock agent ends a live run turn_cancelled"},
	{"first", "watches=[] retry=none claimed=false park=agent_blocked"}:                                                                         {"blocked", "the issue waits for a person"},
	{"first", "watches=[] retry=none claimed=false park=input_required"}:                                                                        {"turn_input_required", "the issue waits for a person"},
	{"first", "watches=[] retry=none claimed=false park=agent_refused"}:                                                                         {"turn_refused", "the issue waits for a person"},
	{"first", "watches=[] retry=none claimed=false park=outcome_unknown"}:                                                                       {"turn_outcome_unknown", "the issue waits for a person"},
	{"first", "watches=[] retry=none claimed=false park=turn_token_limit"}:                                                                      {"turn_token_limit", "the same turn would spend the limit again"},
	{"first", "watches=[] retry=none claimed=false park=handoff_absence"}:                                                                       {"last absence", "the limit of runs without work is reached"},
	{"fix", "watches=[bot-review ci merge merge-conflict review] retry=none claimed=false park=none"}:                                           {"normal, needs-human-review, no-change-needed", "a push may have moved the head; label and merge-completion watches are not renewed"},
	{"fix", "watches=[queued:own] retry=error/own claimed=true park=none"}:                                                                      {"plain error, agent_not_found, invalid_workspace_cwd, response_timeout, turn_timeout, port_exit, response_error, turn_failed, turn_incomplete, turn_request_limit, credential_unverified, usage_limit", "the fix is retried and its watch waits beside the retry"},
	{"fix", "watches=[own] retry=none claimed=false park=none"}:                                                                                 {"cancelled, absence, last absence, turn_cancelled, turn_input_required, turn_refused, turn_outcome_unknown", "a refused or unclear fix only uses up its try; absence is not judged for a fix"},
	{"fix", "watches=[own] retry=none claimed=false park=agent_blocked"}:                                                                        {"blocked", "the issue waits for a person"},
	{"fix", "watches=[own] retry=none claimed=false park=turn_token_limit"}:                                                                     {"turn_token_limit", "the same turn would spend the limit again"},
}

type runEnd struct {
	name   string
	result WorkerResult
}

func runEnds(t *testing.T) []runEnd {
	t.Helper()
	absence := WorkerResult{ExitKind: WorkerExitNormal, HandoffEvidencePolicy: config.HandoffEvidenceObserved}
	ends := []runEnd{{"normal", WorkerResult{ExitKind: WorkerExitNormal}}, {"cancelled", WorkerResult{ExitKind: WorkerExitCancelled}},
		{"plain error", WorkerResult{ExitKind: WorkerExitError, Error: errors.New("boom")}}, {"absence", absence}, {"last absence", absence}}
	for _, status := range []workspace.StatusSignal{workspace.StatusBlocked, workspace.StatusNeedsHumanReview, workspace.StatusNoChangeNeeded} {
		ends = append(ends, runEnd{string(status), WorkerResult{ExitKind: WorkerExitNormal, SoftStop: true, SoftStopReason: string(status)}})
	}
	source, err := os.ReadFile("../domain/errors.go")
	if err != nil {
		t.Fatalf("ReadFile(errors.go): %v", err)
	}
	for _, match := range regexp.MustCompile(`AgentErrorKind = "(\w+)"`).FindAllStringSubmatch(string(source), -1) {
		failure := &domain.AgentError{Kind: domain.AgentErrorKind(match[1]), UsageLimit: &domain.UsageLimit{}}
		ends = append(ends, runEnd{match[1], WorkerResult{ExitKind: WorkerExitError, Error: failure}})
	}
	return ends
}

func endRun(t *testing.T, store WorkerExitStore, run string, end runEnd) *State {
	t.Helper()
	result, state := end.result, exitStateWithIssue(t, "RX", "In Progress")
	result.IssueID, result.Identifier, result.AgentAdapter = "RX", "RX", "mock"
	if result.HandoffEvidencePolicy == "" {
		result.WorkspacePath = t.TempDir()
		writePRSCMMetadata(t, result.WorkspacePath, 7, "corp", "api", "feature/RX", "beef")
	} else {
		result.WorkspacePath, result.HandoffEvidenceBaseline = handoffEvidenceGitWorkspace(t)
	}
	if run != "first" {
		state.Running["RX"].Issue.State, state.Running["RX"].ReactionKind = "Human Review", run
		state.Running["RX"].Continuation = ContinuationTarget{PRNumber: 7, Owner: "corp", Repo: "api", Branch: "feature/RX"}
	}
	params := workerExitParams(store)
	params.TrackerAdapter, params.CIProvider, params.SCMAdapter = &mockTrackerAdapter{}, &ciProviderStubExit{}, &scmAdapterStubExit{}
	params.HandoffState, params.TerminalStates = "Human Review", []string{"Done"}
	params.ReviewReactionConfigured, params.BotReviewReactionConfigured, params.MergeConflictReactionConfigured = true, true, true
	params.LabelReviewReactionConfigured, params.LabelFixReactionConfigured = true, true
	params.AutoMergeReactionConfigured, params.MergeCompletionReactionConfigured = true, true
	if end.name == "last absence" {
		params.MaxConsecutiveAbsences = 1
	}
	HandleWorkerExit(state, result, params)
	state.TrackerOpsWg.Wait()
	return state
}

func leftAfter(state *State, run string) string {
	var watches []string
	for _, pending := range state.PendingReactions {
		watches = append(watches, pending.Kind)
	}
	for _, pending := range state.QueuedWatches {
		watches = append(watches, "queued:"+pending.Kind)
	}
	slices.Sort(watches)
	_, claimed := state.Claimed["RX"]
	retry, park := "none", "none"
	if entry := state.RetryAttempts["RX"]; entry != nil {
		retry = entry.Trigger + "/" + entry.ReactionKind
	}
	if parked := state.Parked["RX"]; parked != nil {
		park = parked.Reason
	}
	left := fmt.Sprintf("watches=%v retry=%s claimed=%t park=%s", watches, retry, claimed, park)
	return strings.NewReplacer("["+run+"]", "[own]", ":"+run, ":own", "/"+run, "/own").Replace(left)
}

func TestRunEndsLeaveTheRecordedState(t *testing.T) {
	t.Parallel()
	for kind := range reactionKinds {
		if !slices.Contains(watchedKinds, kind) {
			t.Errorf("watchedKinds = %v, want it to hold %q from reactionKinds", watchedKinds, kind)
		}
	}
	ends := runEnds(t)
	for _, run := range append([]string{"first"}, fixKinds...) {
		group, got := "fix", map[string][]string{}
		if run == "first" {
			group = run
		}
		for key := range recordedRunEnds {
			if key[0] == group {
				got[key[1]] = nil
			}
		}
		for _, end := range ends {
			left := leftAfter(endRun(t, &mockExitStore{}, run, end), run)
			got[left] = append(got[left], end.name)
		}
		for left, names := range got {
			record := recordedRunEnds[[2]string{group, left}]
			if joined := strings.Join(names, ", "); joined != record.ends || record.why == "" {
				t.Errorf("a %s run leaves {%s} when it ends as [%s]; recorded for that: [%s], reason %q", run, left, joined, record.ends, record.why)
			}
		}
	}
}
