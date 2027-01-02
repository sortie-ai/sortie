import { ApiError } from "@/api/client";

/** How a dialog shows a failed request; `silent` shows nothing. */
export type Failure =
  | { kind: "silent" }
  | { kind: "field"; field: "name"; text: string }
  | { kind: "refused"; text: string }
  | { kind: "failed"; text: string };

// A code that is absent here reads as the server words it.
const REFUSALS: Partial<Record<string, { text: string; field?: "name" }>> = {
  last_administrator: {
    text: "This is the only administrator. Make another person an administrator first.",
  },
  user_disabled: { text: "This person has been disabled." },
  service_account_disabled: { text: "This service account has been disabled." },
  user_name_taken: {
    text: "This name is taken, possibly by a disabled person. Capital letters make no difference.",
    field: "name",
  },
  service_account_name_taken: {
    text: "This name is taken, possibly by a disabled service account. Capital letters make no difference.",
    field: "name",
  },
};

const NO_ANSWER = "Sortie did not answer. Try again.";
const NO_ANSWER_TO_CREATE =
  "Sortie did not answer. It may still have been created. Close this and check the list before you try again.";

/** Tells whether the server answered that it will not do what was asked, so nothing was done. */
export function isRefusedAnswer(error: unknown): boolean {
  return (
    error instanceof ApiError && error.code !== null && error.status >= 400 && error.status < 500
  );
}

/** Sorts a failed request by how a dialog shows it; `isCreate` says whether the request may have made something. */
export function sortFailure(error: unknown, isCreate: boolean): Failure {
  if (!(error instanceof ApiError) || error.code === null) {
    return { kind: "failed", text: isCreate ? NO_ANSWER_TO_CREATE : NO_ANSWER };
  }
  // The client has already moved the tab to sign-in.
  if (error.status === 401 && error.code === "authentication_required") {
    return { kind: "silent" };
  }
  if (!isRefusedAnswer(error)) {
    return { kind: "failed", text: error.message };
  }
  const refusal = REFUSALS[error.code];
  const text = refusal?.text ?? error.message;
  return refusal?.field === undefined
    ? { kind: "refused", text }
    : { kind: "field", field: refusal.field, text };
}

const NAME_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._@+-]{0,253}$/;
const RESERVED_NAMES = new Set(["host", "network", "sortie", "system"]);

/** Words what is wrong with the name of a person, a service account, or a token as the errors of its form, empty for a usable one. */
export function nameErrors(name: string): Record<string, string> {
  const isUsable = NAME_PATTERN.test(name) && !RESERVED_NAMES.has(name.toLowerCase());
  const problem =
    name === ""
      ? "Enter a name."
      : "A name has 1 to 254 characters from A-Z, a-z, 0-9, and ._@+-, starts with a letter or a digit, and is not host, network, sortie, or system.";
  return isUsable ? {} : { name: problem };
}
