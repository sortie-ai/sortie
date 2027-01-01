import { useState } from "react";
import { useLocation } from "react-router";

import { ApiError } from "@/api/client";
import { useCanAct, useHistoryRunsQuery, useIssueQuery, useStateQuery } from "@/api/queries";
import { keyTip } from "@/app/key-tips";
import { useNow } from "@/app/live";
import { Link } from "@/components/carried-links";
import { ExternalLinkIcon } from "@/components/icons";
import {
  IssueMargin,
  NextOutcomes,
  agentRecordOf,
  lastReadingOf,
  modelNameOf,
} from "@/components/IssueMargin";
import { IssueStory, storyRunsOf } from "@/components/IssueStory";
import { Lane } from "@/components/Lane";
import { Panel } from "@/components/Panel";
import { ScreenHeader } from "@/components/ScreenHeader";
import { NotedFigure } from "@/components/NotedFigure";
import { NameText } from "@/components/NameText";
import { Parts } from "@/components/Parts";
import { ServedText } from "@/components/ServedText";
import { StallNotice } from "@/components/StallNotice";
import { StateBadge } from "@/components/StateBadge";
import { Beat, TIME_EDGE, Timeline } from "@/components/Timeline";
import { Button, buttonStyles } from "@/components/ui/button";
import { DrawerClose, DrawerTitle } from "@/components/ui/drawer";
import { MONO } from "@/components/ui/mono";
import { useAttentionActions } from "@/components/use-attention-actions";
import { budgetOf, moneyBudgetFigure } from "@/lib/budget";
import {
  NOT_MEASURED,
  issueCostFigure,
  liveCostFigure,
  liveTokensFigure,
  runningTokensText,
} from "@/lib/figures";
import { cn } from "@/lib/cn";
import { closingClock, hasHandoffReasonCard } from "@/lib/ended";
import {
  fmtClock,
  fmtDuration,
  fmtMoney,
  fmtStamp,
  lowerFirst,
  plural,
  upperFirst,
} from "@/lib/format";
import { issueLinkOf, latestSessionOf, sessionLinkOf } from "@/lib/issue-link";
import { agentLabel, hopLabel, modelLabel, ruleLabel } from "@/lib/labels";
import {
  decidingOf,
  holdOf,
  laneOf,
  lastStageRunOf,
  positionOf,
  stageProgressOf,
  standingOf,
  stationsOf,
} from "@/lib/lane";
import { safeHttpUrl } from "@/lib/links";
import { numberedRunsOf } from "@/lib/run-number";
import { runOutcome } from "@/lib/run-status";

import type { ReactNode } from "react";

import type {
  AttentionItemResponse,
  ConfigResponse,
  HandoffHoldResponse,
  IssueDetailResponse,
  PullRequestResponse,
  RunsResponse,
  StateResponse,
} from "@/api/types.gen";
import type { LaneStation, StagePosition, StageProgress } from "@/lib/lane";

const PEEK_RUNS = 4;

/** What a list already knows of an issue; shown until the issue's own response arrives. */
export interface IssueDetailRow {
  displayKey: string;
  title: string | null;
  statusTextFull: string;
  /** Set for an issue the issue endpoint does not know; stands in for its response. */
  detail?: IssueDetailResponse;
}

export interface IssueDetailProps {
  identifier: string;
  row?: IssueDetailRow;
  /** Renders the drawer layout with "Open page" and "Close" instead of the page. */
  peek?: boolean;
}

interface IssueView {
  lane: LaneStation[] | undefined;
  position: StagePosition | null;
  progress: StageProgress | null;
  isLive: boolean;
}

function viewOf(
  detail: IssueDetailResponse,
  state: StateResponse | undefined,
  now: number,
  olderPages: readonly RunsResponse[],
): IssueView {
  const active = (state?.active ?? []).find((entry) => entry.issue_id === detail.issue_id);
  const deciding = decidingOf(detail, active);
  const position = positionOf(detail, deciding);
  const stations = state?.config === undefined ? undefined : stationsOf(state.config);
  const standing =
    stations === undefined
      ? null
      : standingOf(
          {
            deciding,
            outcome: detail.history?.issue_outcome ?? null,
            issueId: detail.issue_id,
            attention: state?.attention ?? [],
            now,
          },
          stations,
        );
  const station = stations?.find((candidate) => candidate.key === standing?.station)?.kind ?? null;
  return {
    lane:
      stations === undefined
        ? undefined
        : laneOf(
            stations,
            standing,
            detail.pending_reactions ?? [],
            detail.pr_loop,
            holdOf(detail) !== null,
          ),
    position,
    progress:
      position === null
        ? null
        : stageProgressOf(
            position,
            deciding !== null,
            station,
            lastStageRunOf(storyRunsOf(detail.history?.runs ?? [], olderPages), position.current),
          ),
    isLive: deciding !== null,
  };
}

function pullRequestOf(detail: IssueDetailResponse): PullRequestResponse | undefined {
  return (
    detail.pending_reactions?.[0]?.pull_request ??
    holdOf(detail)?.pull_request ??
    detail.history?.issue_outcome?.pull_request
  );
}

/** The page gives the outcome's sentence while its card gives the reason, so the reason is not said twice. */
function pageSentenceOf(detail: IssueDetailResponse, state: StateResponse | undefined): string {
  const outcome = detail.history?.issue_outcome;
  return outcome && hasHandoffReasonCard(state?.attention ?? [], detail.issue_id)
    ? outcome.status_text_full
    : detail.status_text_full;
}

interface ExternalButtonProps {
  href: string;
  title?: string;
  children: ReactNode;
}

function ExternalButton({ href, title, children }: ExternalButtonProps) {
  return (
    <a
      href={href}
      target="_blank"
      rel="noopener noreferrer"
      title={title}
      className={buttonStyles("secondary")}
    >
      <ExternalLinkIcon />
      {children}
    </a>
  );
}

interface ActionsProps {
  detail: IssueDetailResponse;
  /** The open attention items the peek acknowledges from its action row; the page acknowledges them in its margin. */
  attention?: readonly AttentionItemResponse[];
}

function Actions({ detail, attention = [] }: ActionsProps) {
  const actions = useAttentionActions();
  const canAct = useCanAct();
  const location = useLocation();
  const trackerUrl = safeHttpUrl(detail.issue.url);
  const pullRequest = pullRequestOf(detail);
  const pullRequestUrl = safeHttpUrl(pullRequest?.url);
  const session = latestSessionOf(detail);
  if (
    trackerUrl === null &&
    pullRequestUrl === null &&
    attention.length === 0 &&
    session === null
  ) {
    return undefined;
  }
  const sessionLink =
    session === null
      ? undefined
      : sessionLinkOf(detail.issue_identifier, session.dispatchId, location);
  return (
    <div className="flex flex-wrap gap-xs">
      {(canAct ? attention : []).map((item) => (
        <Button
          key={item.id}
          variant="primary"
          disabled={actions.pending.has(item.id)}
          title={keyTip("Acknowledge", "E")}
          onClick={() => void actions.acknowledge(item)}
        >
          {actions.pending.has(item.id) ? "Acknowledging" : "Acknowledge"}
        </Button>
      ))}
      {session === null || sessionLink === undefined ? undefined : (
        <Link
          to={sessionLink.to}
          state={sessionLink.state}
          className={buttonStyles("secondary")}
          title={keyTip("Open session", "O")}
        >
          {session.isLive ? "Open live session" : "Last session"}
        </Link>
      )}
      {trackerUrl === null ? undefined : (
        <ExternalButton href={trackerUrl} title="Open the issue in the tracker">
          Issue
        </ExternalButton>
      )}
      {pullRequest === undefined || pullRequestUrl === null ? undefined : (
        <ExternalButton href={pullRequestUrl} title={`Open PR #${pullRequest.number}`}>
          PR
        </ExternalButton>
      )}
    </div>
  );
}

function agentParts(detail: IssueDetailResponse): ReactNode[] {
  const kind = agentRecordOf(detail)?.agent_kind;
  const model = modelNameOf(detail);
  if (!kind) {
    return [];
  }
  const agent = <NameText key="agent" name={kind} label={agentLabel(kind)} />;
  return model ? [agent, <NameText key="model" name={model} label={modelLabel(model)} />] : [agent];
}

function holdFactsOf(
  detail: IssueDetailResponse,
  hold: HandoffHoldResponse,
  config: ConfigResponse | undefined,
): [string, ReactNode][] {
  const since = fmtStamp(hold.started_at);
  const facts: [string, ReactNode][] = [
    detail.status === "handoff_held"
      ? ["Waiting since", since]
      : ["Handoff", `waiting since ${since}`],
  ];
  if (hold.ends_at !== null) {
    facts.push([
      "Handoff limit",
      `${fmtDuration(hold.limit_seconds)}, ends at ${fmtStamp(hold.ends_at)}`,
    ]);
  }
  if (detail.running === null) {
    const max = config?.reactions.ci_failure?.max_retries;
    facts.push([
      "CI fixes",
      max === undefined ? String(hold.used_fixes) : `${hold.used_fixes} of ${max}`,
    ]);
  }
  const reading = lastReadingOf(hold.last_check);
  if (reading !== undefined) {
    facts.push(["Checks", reading]);
  }
  return facts;
}

interface PeekFactsProps {
  detail: IssueDetailResponse;
  state: StateResponse | undefined;
  position: StagePosition | null;
}

function PeekFacts({ detail, state, position }: PeekFactsProps) {
  const config = state?.config;
  const figures = budgetOf(detail, state);
  const { sessions, tokens, money, uncachedTokens, cost } = figures;
  const moneyFigure = moneyBudgetFigure(figures);
  const { running } = detail;
  const pullRequest = pullRequestOf(detail);
  const hold = holdOf(detail);
  const agent = agentParts(detail);
  const facts: [string, ReactNode][] = [];
  if (position !== null) {
    const k = position.chain.indexOf(position.current) + 1;
    facts.push([
      "Route",
      <Parts
        key="route"
        parts={[
          <NameText key="rule" name={position.current} label={ruleLabel(position.current)} />,
          `${k} of ${position.chain.length}`,
        ]}
      />,
    ]);
  }
  if (agent.length > 0) {
    facts.push(["Agent", <Parts key="agent" parts={agent} />]);
  }
  if (running !== null) {
    const tokensText = runningTokensText(running);
    const sessionCost = liveCostFigure(running.cost_status, running.estimated_cost_usd, "session");
    const parts = [
      config === undefined
        ? `turn ${running.turn_count}`
        : `turn ${running.turn_count} of ${config.agent.max_turns}`,
      tokensText === NOT_MEASURED ? "tokens not measured" : `${tokensText} tokens`,
    ];
    facts.push([
      "This session",
      <Parts
        key="session"
        parts={[
          ...parts,
          ...(cost === null || sessionCost.text === NOT_MEASURED
            ? []
            : [
                <span key="cost">
                  <NotedFigure figure={sessionCost} /> est.
                </span>,
              ]),
        ]}
      />,
    ]);
  }
  facts.push([
    "Sessions",
    sessions.limit === null
      ? String(sessions.used ?? 0)
      : `${sessions.used ?? 0} of ${sessions.limit}`,
  ]);
  if (uncachedTokens === null) {
    facts.push([
      "Tokens",
      <span key="tokens" className="text-ink-muted italic">
        {NOT_MEASURED}
      </span>,
    ]);
  } else if (cost !== null) {
    facts.push([
      "Spent",
      <>
        <NotedFigure figure={issueCostFigure(detail, cost)} />
        {moneyFigure === undefined || money.limit === null
          ? undefined
          : ` of ${fmtMoney(money.limit)}`}
        {" estimated, "}
        <NotedFigure figure={liveTokensFigure(uncachedTokens, tokens.complete)} />
        {" tokens"}
      </>,
    ]);
  } else {
    facts.push([
      "Tokens",
      <NotedFigure key="tokens" figure={liveTokensFigure(uncachedTokens, tokens.complete)} />,
    ]);
  }
  if (pullRequest !== undefined) {
    facts.push([
      "Pull request",
      pullRequest.branch ? (
        <Parts
          key="pull-request"
          parts={[
            `#${pullRequest.number}`,
            <span key="branch" className={MONO}>
              {pullRequest.branch}
            </span>,
          ]}
        />
      ) : (
        `#${pullRequest.number}`
      ),
    ]);
  }
  if (hold !== null) {
    facts.push(...holdFactsOf(detail, hold, config));
  }
  return (
    <dl className="grid grid-cols-[120px_minmax(0,1fr)] gap-x-md gap-y-xs text-body-md">
      {facts.map(([label, value]) => (
        <div key={label} className="contents">
          <dt className="text-ink-muted">{label}</dt>
          <dd className="text-ink">{value}</dd>
        </div>
      ))}
    </dl>
  );
}

interface PeekRunsProps {
  detail: IssueDetailResponse;
  now: number;
}

function PeekRuns({ detail, now }: PeekRunsProps) {
  const served = detail.history?.runs ?? [];
  const total = detail.history?.totals.run_count ?? served.length;
  const shown = numberedRunsOf(served, total).slice(-PEEK_RUNS);
  const earlier = total - shown.length;
  return (
    <div className={cn(TIME_EDGE, "-ml-(--edge)")}>
      <Timeline>
        {earlier > 0 ? (
          <Beat time="" node="open">
            <span className="text-ink-muted">{plural(earlier, "earlier run", "earlier runs")}</span>
          </Beat>
        ) : undefined}
        {shown.map(({ run, number }) => (
          <Beat key={run.run_id} time={fmtClock(run.started_at)} node="solid">
            {/* Every run reads alike: which run on its first line, how it ended under it. */}
            <span className="text-ink-body">
              <Parts
                parts={[
                  `Run ${number}`,
                  ...(run.rule_name
                    ? [
                        <NameText
                          key="rule"
                          name={run.rule_name}
                          label={ruleLabel(run.rule_name)}
                        />,
                      ]
                    : []),
                ]}
              />
              <span className="block text-body-sm text-ink-muted">
                <Parts
                  parts={[
                    `${upperFirst(runOutcome(run).word)} at ${fmtClock(run.completed_at)}`,
                    ...(run.stage_target && run.stage_result
                      ? [lowerFirst(hopLabel(run.stage_target, run.stage_result))]
                      : []),
                  ]}
                />
              </span>
            </span>
          </Beat>
        ))}
        <Beat time={closingClock(detail, detail.status_text_full, now)} node="now">
          <span className="text-ink">
            <ServedText text={detail.status_text_full} />
          </span>
        </Beat>
      </Timeline>
    </div>
  );
}

export function IssueDetail({ identifier, row, peek = false }: IssueDetailProps) {
  const { data: served, error, failureReason } = useIssueQuery(identifier);
  const { data: state } = useStateQuery();
  const now = useNow();
  const location = useLocation();
  const key = row?.displayKey ?? identifier;
  const failure = error instanceof ApiError ? error : undefined;
  // A 404 is kept, because every refetch clears it from the query and the page would lose its details until the next one.
  const [unknownIdentifier, setUnknownIdentifier] = useState<string>();
  if (
    unknownIdentifier !== identifier &&
    failureReason instanceof ApiError &&
    failureReason.status === 404
  ) {
    setUnknownIdentifier(identifier);
  }
  const data = served ?? (unknownIdentifier === identifier ? row?.detail : undefined);
  // Disabled here: IssueStory enables the same cached query, and this reads the pages it loaded.
  const { data: older } = useHistoryRunsQuery(data?.issue_id ?? "", {}, false);
  // The issue endpoint knows an issue only once it has run; a row from the lists keeps a waiting one.
  const isGone = failure?.status === 404 && row === undefined;
  const isHistoryDown = failure?.status === 503 && failure.code === "history_unavailable";
  const title = data?.issue.title || row?.title;
  const sentence =
    (data === undefined || peek ? data?.status_text_full : pageSentenceOf(data, state)) ||
    row?.statusTextFull;
  const view = data === undefined ? undefined : viewOf(data, state, now, older?.pages ?? []);
  const needsAttention = (state?.attention ?? []).some(
    (item) => item.issue_id === data?.issue_id && item.acknowledged_at === null,
  );
  const link = issueLinkOf(identifier, location);
  const stallText = data?.running?.stall_text_full ?? null;

  if (peek) {
    return (
      <div className="flex flex-col p-lg max-md:p-md">
        {/* The key, its state, and the buttons' words stand on one baseline. */}
        <div className="mb-md flex items-baseline gap-sm text-body-sm text-ink-muted">
          <DrawerTitle className="text-body-sm font-normal text-ink-body tabular-nums">
            {key}
          </DrawerTitle>
          {data?.issue.state ? <StateBadge state={data.issue.state} /> : undefined}
          <span className="flex-1" />
          <Link
            to={link.to}
            state={link.state}
            className={buttonStyles("secondary")}
            title={keyTip("Open page", "Enter")}
          >
            Open page
          </Link>
          <DrawerClose title={keyTip("Close", "Esc")}>Close</DrawerClose>
        </div>
        {isGone ? (
          <p className="text-body-md text-ink-body">Sortie no longer knows {key}.</p>
        ) : (
          <>
            {title ? (
              <p className="mb-xs font-heading text-h6 font-semibold text-ink">{title}</p>
            ) : undefined}
            {sentence ? (
              <p className="mb-lg text-body-md text-ink-body">
                <ServedText text={sentence} />
              </p>
            ) : undefined}
            {/* The line runs midway between the sentence's last baseline and the actions. */}
            {view?.lane === undefined ? undefined : (
              <div className="mb-xl">
                <Lane
                  stations={view.lane}
                  position={view.position}
                  progress={view.progress}
                  live={view.isLive}
                  variant="peek"
                />
              </div>
            )}
            {data === undefined ? undefined : (
              <>
                <div className="mb-xl">
                  <Actions
                    detail={data}
                    attention={(state?.attention ?? []).filter(
                      (item) => item.issue_id === data.issue_id && item.acknowledged_at === null,
                    )}
                  />
                </div>
                {/* Spaced and ruled as the issue page's margin is. */}
                <div className="flex flex-col gap-xl">
                  <Panel isRuled title="Details">
                    <PeekFacts detail={data} state={state} position={view?.position ?? null} />
                  </Panel>
                  {(data.next_outcomes ?? []).length === 0 ? undefined : (
                    <Panel isRuled title="What happens next">
                      <NextOutcomes outcomes={data.next_outcomes ?? []} />
                    </Panel>
                  )}
                  <Panel isRuled title="What happened so far">
                    <PeekRuns detail={data} now={now} />
                  </Panel>
                </div>
              </>
            )}
          </>
        )}
      </div>
    );
  }

  return (
    <div className="flex flex-col">
      {isGone ? (
        <ScreenHeader title={key} standfirst={`Sortie no longer knows ${key}.`} />
      ) : (
        <>
          <ScreenHeader
            title={title ?? key}
            standfirst={sentence ? <ServedText text={sentence} /> : undefined}
            actions={data === undefined ? undefined : <Actions detail={data} />}
          />
          {stallText === null ? undefined : <StallNotice text={stallText} isStalled />}
          {isHistoryDown ? (
            <p className="mb-lg text-body-md text-ink-body">Run history could not be read.</p>
          ) : undefined}
          {view?.lane === undefined ? undefined : (
            <div className="mb-xl">
              <Lane
                stations={view.lane}
                position={view.position}
                progress={view.progress}
                live={view.isLive}
              />
            </div>
          )}
          {data === undefined || view === undefined ? undefined : (
            <div className="flex flex-col gap-xl xl:grid xl:grid-cols-[minmax(0,1fr)_var(--size-margin)] xl:items-start xl:gap-xxxl">
              <div className="min-w-0">
                <IssueStory
                  detail={data}
                  position={view.position}
                  progress={view.progress}
                  needsAttention={needsAttention}
                  sentence={pageSentenceOf(data, state)}
                />
              </div>
              <div className="flex min-w-0 flex-col gap-xl">
                <IssueMargin detail={data} state={state} position={view.position} />
              </div>
            </div>
          )}
        </>
      )}
    </div>
  );
}
