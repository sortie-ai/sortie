import { reportRefusal } from "@/api/access";
import { actedRecently } from "@/lib/activity";
import { isProtectedOrigin } from "@/lib/setup-address";

import type {
  AcknowledgeResponse,
  ApiTokensResponse,
  ChangeRoleRequest,
  CheckNowResponse,
  CreateServiceAccountRequest,
  CreateUserRequest,
  ErrorDetail,
  ExchangeRequest,
  IssueAPITokenRequest,
  IssueDetailResponse,
  IssuedAPITokenResponse,
  IssueGroupsResponse,
  LinkResponse,
  PricesResponse,
  RefreshResponse,
  Report,
  RetryNowResponse,
  RunsResponse,
  ServiceAccountResponse,
  ServiceAccountsResponse,
  SignInRequest,
  SpanReport,
  StateResponse,
  UserResponse,
  UsersResponse,
} from "@/api/types.gen";
import type { Role } from "@/lib/roles";

const API_ROOT = "/api/v1/";

/** Signals a failed API call; `status` is 0 when no response arrived. */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string | null;
  readonly serverMessage: string | null;

  readonly setup: "command" | "file" | null;
  readonly userName: string | null;

  constructor(
    status: number,
    code: string | null,
    serverMessage: string | null,
    setup: "command" | "file" | null = null,
    userName: string | null = null,
  ) {
    super(serverMessage ?? (status === 0 ? "No response" : `HTTP ${status}`));
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.serverMessage = serverMessage;
    this.setup = setup;
    this.userName = userName;
  }
}

async function readError(response: Response): Promise<ApiError> {
  try {
    const body: unknown = await response.json();
    const envelope = (body as { error?: Partial<Record<keyof ErrorDetail, unknown>> } | null)
      ?.error;
    return new ApiError(
      response.status,
      typeof envelope?.code === "string" ? envelope.code : null,
      typeof envelope?.message === "string" ? envelope.message : null,
      envelope?.setup === "command" || envelope?.setup === "file" ? envelope.setup : null,
      typeof envelope?.user_name === "string" ? envelope.user_name : null,
    );
  } catch {
    return new ApiError(response.status, null, null);
  }
}

async function errorFrom(response: Response, isStateRead = false): Promise<ApiError> {
  const error = await readError(response);
  reportRefusal(error, isStateRead);
  return error;
}

async function send(path: string, init: RequestInit): Promise<Response> {
  const headers = new Headers(init.headers);
  if (!actedRecently()) {
    headers.set("Sortie-Automatic", "1");
  }
  try {
    return await fetch(`${API_ROOT}${path}`, { ...init, headers });
  } catch (error) {
    if (init.signal?.aborted) {
      throw error;
    }
    throw new ApiError(0, null, null);
  }
}

async function getJson<T>(path: string, signal?: AbortSignal): Promise<T> {
  const response = await send(path, { signal });
  if (!response.ok) {
    throw await errorFrom(response);
  }
  return (await response.json()) as T;
}

async function postJson<T, S extends number>(
  path: string,
  accepted: readonly S[],
): Promise<{ status: S; body: T }> {
  const response = await send(path, { method: "POST" });
  const status = accepted.find((candidate) => candidate === response.status);
  if (status === undefined) {
    throw await errorFrom(response);
  }
  return { status, body: (await response.json()) as T };
}

// Over plain HTTP a secret has crossed the network by the time Sortie refuses it. The transport rule
// comes before the token is looked up, so only the refusal of an empty token shows that it passed.
async function requireAcceptedTransport(): Promise<void> {
  if (isProtectedOrigin()) {
    return;
  }
  try {
    await postCredential("auth/exchange", { token: "", password: "" });
  } catch (error) {
    if (!(error instanceof ApiError && error.code === "link_not_valid")) {
      throw error;
    }
  }
}

type RequestBody =
  | SignInRequest
  | ExchangeRequest
  | CreateUserRequest
  | CreateServiceAccountRequest
  | ChangeRoleRequest
  | IssueAPITokenRequest;

async function postCredential<T = void>(
  path: string,
  body?: RequestBody,
  accepted: 201 | 204 = 204,
): Promise<T> {
  const response = await send(path, {
    method: "POST",
    headers: body === undefined ? undefined : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (response.status !== accepted) {
    throw await errorFrom(response);
  }
  return (accepted === 204 ? undefined : await response.json()) as T;
}

function withQuery(path: string, query: Record<string, string | number | undefined>): string {
  const params = new URLSearchParams();
  for (const [name, value] of Object.entries(query)) {
    if (value !== undefined) {
      params.set(name, String(value));
    }
  }
  const text = params.toString();
  return text === "" ? path : `${path}?${text}`;
}

export async function signIn(name: string, password: string): Promise<void> {
  await requireAcceptedTransport();
  return postCredential("auth/sign-in", { name, password });
}

/** Spends a setup, invite, or reset token; an empty password spends nothing and is refused. */
export async function exchange(body: ExchangeRequest): Promise<void> {
  await requireAcceptedTransport();
  return postCredential("auth/exchange", body);
}

export function signOut(): Promise<void> {
  return postCredential("auth/sign-out");
}

export async function getState(signal?: AbortSignal): Promise<StateResponse> {
  const response = await send("state", { signal });
  if (!response.ok) {
    throw await errorFrom(response, true);
  }
  return (await response.json()) as StateResponse;
}

export function getIssue(identifier: string, signal?: AbortSignal): Promise<IssueDetailResponse> {
  return getJson<IssueDetailResponse>(encodeURIComponent(identifier), signal);
}

/** The History filters as the API takes them; an absent member is no filter. */
export interface HistoryFilter {
  issue?: string;
  rule?: string;
  status?: string;
  stage?: string;
}

export function getRuns(
  q: {
    issue_id?: string;
    rule?: string;
    status?: string;
    stage?: string;
    ended_since?: string;
    limit?: number;
    cursor?: string;
  },
  signal?: AbortSignal,
): Promise<RunsResponse> {
  return getJson<RunsResponse>(withQuery("runs", q), signal);
}

export function getIssueGroups(
  q: HistoryFilter & { q?: string; text?: string; cursor?: string; limit?: number },
  signal?: AbortSignal,
): Promise<IssueGroupsResponse> {
  return getJson<IssueGroupsResponse>(withQuery("runs/issues", { ...q }), signal);
}

/** Fetches the run statistics report; an absent `since` or `until` leaves that bound open. */
export function getStats(
  q: { since?: string; until?: string },
  signal?: AbortSignal,
): Promise<Report> {
  return getJson<Report>(withQuery("stats", q), signal);
}

/** Fetches the report of one span of runs; an absent `until` leaves the span open. */
export function getStatsSpan(
  q: { since: string; until?: string },
  signal?: AbortSignal,
): Promise<SpanReport> {
  return getJson<SpanReport>(withQuery("stats/span", q), signal);
}

export function getPrices(signal?: AbortSignal): Promise<PricesResponse> {
  return getJson<PricesResponse>("prices", signal);
}

/** Requests a poll and reconcile; `202` queued it, `409` is the server's refusal. */
export function postRefresh(): Promise<{ status: 202 | 409; body: RefreshResponse }> {
  return postJson<RefreshResponse, 202 | 409>("refresh", [202, 409]);
}

/** Acknowledges an attention item; `409` is the server's refusal, with its own wording. */
export function postAcknowledge(
  id: string,
): Promise<{ status: 200 | 409; body: AcknowledgeResponse }> {
  return postJson<AcknowledgeResponse, 200 | 409>(
    `attention/${encodeURIComponent(id)}/acknowledge`,
    [200, 409],
  );
}

/** Starts a scheduled retry now; `409` is the server's refusal, with its own wording. */
export function postRetryNow(
  identifier: string,
): Promise<{ status: 202 | 409; body: RetryNowResponse }> {
  return postJson<RetryNowResponse, 202 | 409>(
    `retries/${encodeURIComponent(identifier)}/run`,
    [202, 409],
  );
}

/** Checks a pending pull request reaction now; `409` is the server's refusal, with its own wording. */
export function postCheckNow(
  identifier: string,
  kind: string,
): Promise<{ status: 202 | 409; body: CheckNowResponse }> {
  return postJson<CheckNowResponse, 202 | 409>(
    `reactions/${encodeURIComponent(identifier)}/${encodeURIComponent(kind)}/check`,
    [202, 409],
  );
}

/** A person or a service account, as its routes are addressed. */
export type Owner = { collection: "users" | "service-accounts"; id: string };

function ownerPath({ collection, id }: Owner): string {
  return `${collection}/${encodeURIComponent(id)}`;
}

export function getUsers(signal?: AbortSignal): Promise<UsersResponse> {
  return getJson<UsersResponse>("users", signal);
}

export function createUser(body: CreateUserRequest): Promise<UserResponse> {
  return postCredential<UserResponse>("users", body, 201);
}

/** Issues an invite to a person who has not joined and a reset link to any other; the link is a complete address. */
export async function issueUserLink(
  user: Pick<UserResponse, "id" | "joined">,
): Promise<LinkResponse> {
  const owner = ownerPath({ collection: "users", id: user.id });
  const purpose = user.joined ? "reset" : "invite";
  const answer = await postCredential<LinkResponse>(`${owner}/${purpose}`, undefined, 201);
  // Without `server.public_url` the server knows only the path.
  return { ...answer, link: new URL(answer.link, window.location.origin).href };
}

export function changeRole(owner: Owner, role: Role): Promise<void> {
  return postCredential(`${ownerPath(owner)}/role`, { role });
}

export function disableOwner(owner: Owner): Promise<void> {
  return postCredential(`${ownerPath(owner)}/disable`);
}

export function getServiceAccounts(signal?: AbortSignal): Promise<ServiceAccountsResponse> {
  return getJson<ServiceAccountsResponse>("service-accounts", signal);
}

export function createServiceAccount(
  body: CreateServiceAccountRequest,
): Promise<ServiceAccountResponse> {
  return postCredential<ServiceAccountResponse>("service-accounts", body, 201);
}

function tokensPath(accountId: string): string {
  return `${ownerPath({ collection: "service-accounts", id: accountId })}/tokens`;
}

export function getServiceAccountTokens(
  accountId: string,
  signal?: AbortSignal,
): Promise<ApiTokensResponse> {
  return getJson<ApiTokensResponse>(tokensPath(accountId), signal);
}

export function createServiceAccountToken(
  accountId: string,
  body: IssueAPITokenRequest,
): Promise<IssuedAPITokenResponse> {
  return postCredential<IssuedAPITokenResponse>(tokensPath(accountId), body, 201);
}

export function revokeServiceAccountToken(accountId: string, tokenId: string): Promise<void> {
  return postCredential(`${tokensPath(accountId)}/${encodeURIComponent(tokenId)}/revoke`);
}
