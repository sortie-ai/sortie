import { useSyncExternalStore } from "react";

/** What the tab shows: nothing yet, the dashboard, or a screen that stands in for it. */
export type Access =
  | { kind: "checking" }
  | { kind: "dashboard"; userName: string | null }
  | { kind: "sign-in"; hasEnded: boolean; message: string | null }
  | { kind: "first-start"; setup: "command" | "file" }
  | { kind: "unlisted-host" };

interface Refusal {
  status: number;
  code: string | null;
  serverMessage: string | null;
  setup: "command" | "file" | null;
}

const NO_ROLE_MESSAGE = "Your account has no access to Sortie. Ask your administrator for a role.";

let access: Access = { kind: "checking" };
let isSignOutUnderWay = false;
let signOutCount = 0;
const listeners = new Set<() => void>();

function enter(next: Access): void {
  access = next;
  for (const listener of listeners) {
    listener();
  }
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export function getAccess(): Access {
  return access;
}

export function useAccess(): Access {
  return useSyncExternalStore(subscribe, getAccess);
}

/** Takes a refused request; a `403` moves the tab only when the state read got it, because elsewhere it refuses one action. */
export function reportRefusal(refusal: Refusal, isStateRead: boolean): void {
  const { status, code, setup, serverMessage } = refusal;
  if (status === 401 && code === "authentication_required") {
    if (setup !== null) {
      enter({ kind: "first-start", setup });
    } else if (access.kind === "dashboard" && access.userName !== null) {
      enter({ kind: "sign-in", hasEnded: true, message: null });
    } else if (access.kind !== "sign-in") {
      enter({ kind: "sign-in", hasEnded: false, message: null });
    }
  } else if (status === 403 && code !== null && isStateRead) {
    if (code === "host_not_allowed") {
      enter({ kind: "unlisted-host" });
    } else {
      const message = code === "insufficient_role" ? NO_ROLE_MESSAGE : serverMessage;
      enter({ kind: "sign-in", hasEnded: false, message });
    }
  }
}

/** Takes the user of a served state. Loads the page again when the dashboard holds another user's data. */
export function reportServed(userName: string | null): void {
  if (access.kind === "dashboard" && access.userName !== null) {
    if (userName === null) {
      enter({ kind: "sign-in", hasEnded: true, message: null });
    } else if (userName !== access.userName) {
      window.location.reload();
    }
  } else if (userName !== null || (access.kind !== "sign-in" && access.kind !== "dashboard")) {
    // A sign-in screen stays through a state served to nobody, so a signed-out person is not let back in by the network.
    enter({ kind: "dashboard", userName });
  }
}

/** Takes a state read that decided nothing, which opens the dashboard only before the first answer. */
export function reportUnanswered(): void {
  if (access.kind === "checking") {
    enter({ kind: "dashboard", userName: null });
  }
}

/** Counts the sign-outs of this tab, by which a state read tells that its answer predates one. */
export function getSignOutCount(): number {
  return signOutCount;
}

export function reportSignedOut(): void {
  signOutCount += 1;
  enter({ kind: "sign-in", hasEnded: false, message: null });
}

/** Set it before the sign-out request leaves: the server ends the stream before it answers. */
export function setSigningOut(isUnderWay: boolean): void {
  isSignOutUnderWay = isUnderWay;
}

export function isSigningOut(): boolean {
  return isSignOutUnderWay;
}
