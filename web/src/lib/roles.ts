import type { CallerResponse } from "@/api/types.gen";

/** What a person, a service account, or a token may do. */
export type Role = CallerResponse["role"];

/** Every role from the least to the most able, with the words that offer it. */
export const ROLES: readonly { value: Role; label: string; line: string }[] = [
  { value: "viewer", label: "Viewer", line: "Reads everything except access" },
  { value: "operator", label: "Operator", line: "Also acts on runs and issues" },
  { value: "admin", label: "Administrator", line: "Also manages access" },
];

/** Words a role; the absence of one reads "No role". */
export function roleLabel(role: Role | null): string {
  return ROLES.find((entry) => entry.value === role)?.label ?? "No role";
}

/** Places a role in the order of `ROLES` for sorting; `null` for no role, so it sorts last in both directions. */
export function roleRank(role: Role | null): number | null {
  return role === null ? null : ROLES.findIndex((entry) => entry.value === role);
}
