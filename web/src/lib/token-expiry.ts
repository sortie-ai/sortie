import { ROLES } from "@/lib/roles";
import { now } from "@/lib/server-clock";

import type { ApiTokenResponse } from "@/api/types.gen";
import type { Role } from "@/lib/roles";

const HOUR_MS = 60 * 60 * 1000;
const DAY_MS = 24 * HOUR_MS;

/** The lengths of validity a token form offers; a number is a count of days. */
export const EXPIRY_CHOICES: readonly { value: string; label: string }[] = [
  { value: "7", label: "7 days" },
  { value: "30", label: "30 days" },
  { value: "90", label: "90 days" },
  { value: "365", label: "1 year" },
  { value: "custom", label: "Custom date" },
  { value: "never", label: "Never" },
];

/** The expiry fields of a new token's form. */
export const DEFAULT_EXPIRY = { expires: "90", date: "" };

function dayOf(at: number): string {
  const day = new Date(at);
  const month = String(day.getMonth() + 1).padStart(2, "0");
  return `${day.getFullYear()}-${month}-${String(day.getDate()).padStart(2, "0")}`;
}

/** Returns the current day in the browser's time zone as a date field writes it. */
export function today(): string {
  return dayOf(now());
}

/** Words what is wrong with a chosen last day, `undefined` for today or later. */
export function lastDayProblem(lastDay: string): string | undefined {
  if (lastDay === "") {
    return "Enter a date.";
  }
  // A date field takes longer years, which the API refuses and which do not compare as text.
  if (!/^\d{4}-/.test(lastDay)) {
    return "Enter a year with four digits.";
  }
  return lastDay < today() ? "Enter today or a later date." : undefined;
}

/** Turns a choice into the `expires_at` to send, `undefined` for a token that never expires. */
export function expiryOf(choice: string, lastDay: string): string | undefined {
  if (choice === "never") {
    return undefined;
  }
  const at =
    choice === "custom" ? Date.parse(`${lastDay}T23:59:59`) : now() + Number(choice) * DAY_MS;
  return new Date(at).toISOString();
}

function sameExpiry(
  token: Pick<ApiTokenResponse, "created_at" | "expires_at">,
): typeof DEFAULT_EXPIRY {
  if (token.expires_at === null) {
    return { expires: "never", date: "" };
  }
  if (token.created_at === null) {
    return DEFAULT_EXPIRY;
  }
  const length = Date.parse(token.expires_at) - Date.parse(token.created_at);
  // A script computes its expiry a moment before the server records the creation.
  const preset = EXPIRY_CHOICES.find(
    ({ value }) => Math.abs(length - Number(value) * DAY_MS) < HOUR_MS,
  );
  return preset === undefined
    ? { expires: "custom", date: dayOf(now() + length) }
    : { expires: preset.value, date: "" };
}

/** Fills the form that replaces `token`: its name, a limit no higher than the owner's role, and the same length of validity from now. */
export function replacementOf(
  token: Pick<ApiTokenResponse, "name" | "role" | "created_at" | "expires_at">,
  ownerRole: Role | null,
): { name: string; role: Role | ""; expires: string; date: string } {
  const lower = ROLES.find(({ value }) => value === token.role || value === ownerRole)?.value;
  const role = token.role === null || ownerRole === null ? "" : (lower ?? "");
  return { name: token.name, role, ...sameExpiry(token) };
}
