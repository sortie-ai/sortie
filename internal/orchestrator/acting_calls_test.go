package orchestrator

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var recordedActingCalls = map[string]string{
	"DispatchIssue":                "HandleRetryTimer handleTick",
	"MergePR":                      "MergePR reconcileAutoMerge",
	"DeleteBranch":                 "DeleteBranch postAutoMergeSuccess",
	"TransitionIssue":              "HandleWorkerExit RunWorkerAttempt end processMergeCompletionEntry",
	"Cleanup":                      "runAgePass",
	"CleanupByPath":                "HandleWorkerExit",
	"CleanupTerminal":              "SweepWorkspaces",
	"AddLabel":                     "addCIEscalationLabel advanceStage applyAutoMergeEscalation applyBotReviewEscalation applyMergeCompletionEscalation applyMergeConflictEscalation applyReviewEscalation escalateMergeCompletionMissingSHA writeParkLabel",
	"RemoveLabel":                  "RemoveLabel advanceStage reconcileLabelCommand removeHoldLabel",
	"parkIssue":                    "HandleWorkerExit parkHandoffAbsence",
	"ScheduleRetry":                "HandleRetryTimer HandleWorkerExit reconcileOverdueRetries reconcileStalled scheduleReactionContinuation",
	"scheduleReactionContinuation": "dispatchMergeConflictContinuation handleCIFailure reconcileBotReviewComments reconcileLabelCommand reconcileReviewComments",
	"cancelRun":                    "drainRunningWorkers reconcileStalled reconcileTrackerState",
}

func TestActingCallsAreKnown(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("Glob: %v", err)
	}
	found := map[string][]string{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatalf("ParseFile(%q): %v", name, err)
		}
		for _, decl := range file.Decls {
			ast.Inspect(decl, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					callee := types.ExprString(call.Fun)
					callee = callee[strings.LastIndexByte(callee, '.')+1:]
					if fn, ok := decl.(*ast.FuncDecl); ok && recordedActingCalls[callee] != "" && !slices.Contains(found[callee], fn.Name.Name) {
						found[callee] = append(found[callee], fn.Name.Name)
					}
				}
				return true
			})
		}
	}
	for call, want := range recordedActingCalls {
		slices.Sort(found[call])
		if got := strings.Join(found[call], " "); got != want {
			t.Errorf("%s is called by [%s], recorded is [%s]; a new caller must first ask what holds the issue", call, got, want)
		}
	}
}
