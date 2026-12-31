const RECENT_MS = 5_000;
const ACTION_EVENTS = ["pointerdown", "keydown", "click", "popstate"] as const;

let actedAt = Number.NEGATIVE_INFINITY;

function handleAction(event: Event): void {
  if (event.isTrusted) {
    actedAt = Date.now();
  }
}

/** Counts the load of the page as an action; call it before the first request. */
export function watchActivity(): void {
  actedAt = Date.now();
  // Capture puts this ahead of the listeners whose requests the action causes.
  for (const type of ACTION_EVENTS) {
    window.addEventListener(type, handleAction, { capture: true });
  }
}

// The wall clock runs on while the computer sleeps, which a monotonic clock may not.
export function actedRecently(): boolean {
  const age = Date.now() - actedAt;
  return age >= 0 && age <= RECENT_MS;
}
