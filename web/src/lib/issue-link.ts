import type { IssueDetailResponse } from "@/api/types.gen";

/** The list of service accounts, which each account's page belongs to. */
export const SERVICE_ACCOUNTS_PATH = "/service-accounts";

const ISSUE_ROUTE_PREFIX = "/issues/";
const ACCOUNT_ROUTE_PREFIX = `${SERVICE_ACCOUNTS_PATH}/`;
const FALLBACK_BACK = "/";

export interface BackState {
  back: string;
}

function isIssueRoute(pathname: string): boolean {
  return pathname.startsWith(ISSUE_ROUTE_PREFIX);
}

function isAccountRoute(pathname: string): boolean {
  return pathname.startsWith(ACCOUNT_ROUTE_PREFIX);
}

/** A detail page is opened from a screen and goes back to it. */
function isDetailRoute(pathname: string): boolean {
  return isIssueRoute(pathname) || isAccountRoute(pathname);
}

function withoutPeek(pathname: string, search: string): string {
  const params = new URLSearchParams(search);
  params.delete("peek");
  const text = params.toString();
  return text === "" ? pathname : `${pathname}?${text}`;
}

/** History state is writable by any script of the origin and by the address bar of a restored session, so a target that leaves the dashboard falls back to the account list on an account's page and to `/` elsewhere. */
export function backOf(state: unknown, pathname: string): string {
  const back = (state as { back?: unknown } | null | undefined)?.back;
  if (
    typeof back === "string" &&
    back.startsWith("/") &&
    !back.startsWith("//") &&
    !isDetailRoute(back)
  ) {
    return back;
  }
  return isAccountRoute(pathname) ? SERVICE_ACCOUNTS_PATH : FALLBACK_BACK;
}

/** An issue page opened from an issue's or an account's page keeps that page's back target, so `Esc` never walks a chain of pages. */
export function issueLinkOf(
  identifier: string,
  from: { pathname: string; search: string; state: unknown },
): { to: string; state: BackState } {
  const back = isDetailRoute(from.pathname)
    ? backOf(from.state, from.pathname)
    : withoutPeek(from.pathname, from.search);
  return { to: `${ISSUE_ROUTE_PREFIX}${encodeURIComponent(identifier)}`, state: { back } };
}

export function sessionLinkOf(
  identifier: string,
  dispatchId: string,
  from: { pathname: string; search: string; state: unknown },
): { to: string; state: BackState } {
  const { to, state } = issueLinkOf(identifier, from);
  return { to: `${to}/sessions/${dispatchId}`, state };
}

/** The page of a service account, which goes back to the list as it was left: search, filter, sort, and page. */
export function accountLinkOf(
  id: string,
  from: { pathname: string; search: string },
): { to: string; state: BackState } {
  return {
    to: `${ACCOUNT_ROUTE_PREFIX}${encodeURIComponent(id)}`,
    // With its trailing slash the list's own address would read as an account's page.
    state: { back: withoutPeek(from.pathname.replace(/(.)\/$/, "$1"), from.search) },
  };
}

/** The running session, else the newest run that recorded a dispatch ID; `null` for an issue with neither. */
export function latestSessionOf(
  detail: IssueDetailResponse,
): { dispatchId: string; isLive: boolean } | null {
  if (detail.running !== null) {
    return { dispatchId: detail.running.dispatch_id, isLive: true };
  }
  const run = (detail.history?.runs ?? []).find(
    (candidate) => candidate.dispatch_id !== null && candidate.dispatch_id !== "",
  );
  return run?.dispatch_id ? { dispatchId: run.dispatch_id, isLive: false } : null;
}
