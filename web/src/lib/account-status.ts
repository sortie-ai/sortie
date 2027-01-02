import { fmtStampYear } from "@/lib/format";
import { now } from "@/lib/server-clock";

import type { ApiTokenResponse, ServiceAccountResponse, UserResponse } from "@/api/types.gen";

const STATUSES = ["Active", "Invited", "Expired", "Disabled", "Revoked"] as const;

/** Where a person, a service account, or a token stands, in the word its badge shows. */
export type Status = (typeof STATUSES)[number];

/** Places a status in the order a column sorts by. */
export function statusRank(status: Status): number {
  return STATUSES.indexOf(status);
}

export function personStatus(user: Pick<UserResponse, "disabled" | "joined">): Status {
  if (user.disabled) {
    return "Disabled";
  }
  return user.joined ? "Active" : "Invited";
}

export function accountStatus(account: Pick<ServiceAccountResponse, "disabled">): Status {
  return account.disabled ? "Disabled" : "Active";
}

/** Tells whether an account cannot be changed here, so that its tokens can only be revoked. */
export function isFixedAccount(
  account: Pick<ServiceAccountResponse, "declared" | "disabled">,
): boolean {
  return account.declared || account.disabled;
}

export function tokenStatus(token: Pick<ApiTokenResponse, "revoked_at" | "expires_at">): Status {
  if (token.revoked_at !== null) {
    return "Revoked";
  }
  return token.expires_at !== null && Date.parse(token.expires_at) <= now() ? "Expired" : "Active";
}

const SOON_MS = 7 * 24 * 60 * 60 * 1000;

/** Tells whether an expiry is at most 7 days ahead; meaningful for an active token only. */
function expiresSoon(expiry: string): boolean {
  return Date.parse(expiry) - now() <= SOON_MS;
}

/** What an expiry cell shows and sorts by; `mark` is set when it needs attention. */
export interface Expiry {
  text: string;
  mark?: "soon" | "expired";
  sortsBy: number | null;
}

function datedExpiry(at: string, isActive: boolean): Expiry {
  return {
    text: fmtStampYear(at),
    mark: isActive && expiresSoon(at) ? "soon" : undefined,
    sortsBy: Date.parse(at),
  };
}

const NO_EXPIRY: Expiry = { text: "Never", sortsBy: null };

/** The expiry cell of a token, which is marked only while the token is active. */
export function tokenExpiry(token: Pick<ApiTokenResponse, "revoked_at" | "expires_at">): Expiry {
  return token.expires_at === null
    ? NO_EXPIRY
    : datedExpiry(token.expires_at, tokenStatus(token) === "Active");
}

/** Says when an account loses access by itself; empty for a disabled one, which has none to lose. */
export function accountExpiry(
  account: Pick<
    ServiceAccountResponse,
    "disabled" | "active_token_count" | "next_token_expires_at" | "last_token_expired_at"
  >,
): Expiry {
  if (account.disabled) {
    return { text: "", sortsBy: null };
  }
  if (account.next_token_expires_at !== null) {
    return datedExpiry(account.next_token_expires_at, true);
  }
  if (account.active_token_count > 0) {
    return NO_EXPIRY;
  }
  const expiredAt = account.last_token_expired_at;
  return expiredAt === null
    ? { text: "No token", sortsBy: null }
    : {
        text: `Expired ${fmtStampYear(expiredAt)}`,
        mark: "expired",
        sortsBy: Date.parse(expiredAt),
      };
}

function statusFilter<Row>(
  statusOf: (row: Row) => Status,
  options: readonly { value: string; label: string; word: string; shows: readonly Status[] }[],
) {
  return {
    param: "status",
    label: "Status",
    options: options.map(({ shows, ...option }) => ({
      ...option,
      matches: (row: Row) => shows.includes(statusOf(row)),
    })),
  };
}

export const PEOPLE_STATUS_FILTER = statusFilter(personStatus, [
  {
    value: "current",
    label: "Active and invited",
    word: "active or invited",
    shows: ["Active", "Invited"],
  },
  { value: "invited", label: "Invited", word: "invited", shows: ["Invited"] },
  { value: "disabled", label: "Disabled", word: "disabled", shows: ["Disabled"] },
  { value: "all", label: "All", word: "", shows: STATUSES },
]);

export const ACCOUNT_STATUS_FILTER = statusFilter(accountStatus, [
  { value: "active", label: "Active", word: "active", shows: ["Active"] },
  { value: "disabled", label: "Disabled", word: "disabled", shows: ["Disabled"] },
  { value: "all", label: "All", word: "", shows: STATUSES },
]);

export const TOKEN_STATUS_FILTER = statusFilter(tokenStatus, [
  {
    value: "unrevoked",
    label: "Active and expired",
    word: "active or expired",
    shows: ["Active", "Expired"],
  },
  { value: "revoked", label: "Revoked", word: "revoked", shows: ["Revoked"] },
  { value: "all", label: "All", word: "", shows: STATUSES },
]);
