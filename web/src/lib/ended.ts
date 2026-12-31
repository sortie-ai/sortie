import { fmtClock, parseInstant } from "@/lib/format";

import type {
  AttentionItemResponse,
  IssueDetailResponse,
  IssueOutcomeResponse,
  PrLoopStationResponse,
  RunResponse,
  RunsResponse,
  StateResponse,
} from "@/api/types.gen";

/** The tracker state the issue reached, exactly as the operator configured it, or Merged. */
export function endingWord(outcome: IssueOutcomeResponse): string {
  switch (outcome.kind) {
    case "merged":
      return "Merged";
    case "handed_off":
    case "terminal":
      return outcome.state === undefined || outcome.state === "" ? "Ended" : outcome.state;
    default:
      return "Ended";
  }
}

export function hasSeveralTerminalStates(
  terminalStates: readonly string[] | null | undefined,
): boolean {
  return (terminalStates ?? []).length >= 2;
}

/** Whether the issue's page shows a card that gives the reason a hold handed the issue off, acknowledged or not. */
export function hasHandoffReasonCard(
  attention: readonly AttentionItemResponse[],
  issueId: string,
): boolean {
  return attention.some(
    (item) =>
      item.issue_id === issueId &&
      item.kind === "reaction_escalated" &&
      Boolean(item.evidence.reason),
  );
}

// An issue stays watched after its handoff, so its status alone does not tell; the served texts are
// compared whole and never parsed.
function statesHandoff(sentence: string, outcome: IssueOutcomeResponse): boolean {
  return (
    outcome.kind === "handed_off" &&
    (sentence === outcome.status_text_full || sentence === outcome.handoff_checks?.text)
  );
}

/** Gives the clock time an issue's closing line carries: when its ending was observed, once it ended or `sentence` states its handoff, else now. */
export function closingClock(
  detail: Pick<IssueDetailResponse, "status" | "history">,
  sentence: string,
  now: number,
): string {
  const outcome = detail.history?.issue_outcome;
  const isStated =
    outcome !== null &&
    outcome !== undefined &&
    (detail.status === "history" || statesHandoff(sentence, outcome));
  return fmtClock(isStated ? outcome.observed_at : new Date(now));
}

/** An issue whose newest run today ended with an outcome and which Sortie no longer holds. */
export interface EndedIssue {
  issueId: string;
  identifier: string;
  displayKey: string;
  title: string | null;
  rule: string | null;
  agentKind: string | null;
  outcome: IssueOutcomeResponse;
  /** What each pull request reaction recorded in the pass of the issue's newest run. */
  prLoop: Record<string, PrLoopStationResponse> | null;
}

function activeIssueIds(state: StateResponse): Set<string> {
  const lists = [
    state.running,
    state.retrying,
    state.budget_exhausted,
    state.parked,
    state.pending_reactions,
    state.between_stages,
    state.handoff_holds,
    state.held,
  ];
  return new Set(lists.flatMap((list) => (list ?? []).map((entry) => entry.issue_id)));
}

/** Runs are served newest first; the newest run of each issue that has an outcome and is in no row list of the state, newest ending first. */
export function buildEnded(pages: RunsResponse[], state: StateResponse): EndedIssue[] {
  const active = activeIssueIds(state);
  const newest = new Map<string, RunResponse>();
  for (const run of pages.flatMap((page) => page.runs ?? [])) {
    if (!newest.has(run.issue_id)) {
      newest.set(run.issue_id, run);
    }
  }
  const ended: EndedIssue[] = [];
  for (const run of newest.values()) {
    if (run.issue_outcome !== null && !active.has(run.issue_id)) {
      ended.push({
        issueId: run.issue_id,
        identifier: run.issue_identifier,
        displayKey: run.display_identifier || run.issue_identifier,
        title: run.issue_title || null,
        rule: run.rule_name && run.rule_name !== "default" ? run.rule_name : null,
        agentKind: run.agent_kind || null,
        outcome: run.issue_outcome,
        prLoop: run.pr_loop,
      });
    }
  }
  const observed = (issue: EndedIssue): number => parseInstant(issue.outcome.observed_at) ?? 0;
  return ended.sort((a, b) => observed(b) - observed(a));
}
