import { useSyncExternalStore } from "react";

const STORAGE_KEY = "sortie.exposure";
const STORAGE_VERSION = 1;

const listeners = new Set<() => void>();
// Holds the dismissal for as long as the page lives where the browser refuses the write.
let unstored: readonly string[] | null = null;

function parseStored(raw: string | null): string[] | null {
  if (raw === null) {
    return null;
  }
  try {
    const parsed: unknown = JSON.parse(raw);
    if (typeof parsed !== "object" || parsed === null) {
      return null;
    }
    const { v, hosts } = parsed as { v?: unknown; hosts?: unknown };
    if (v !== STORAGE_VERSION || !Array.isArray(hosts)) {
      return null;
    }
    return hosts.filter((host): host is string => typeof host === "string");
  } catch {
    return null;
  }
}

// `null` means never dismissed, which differs from a dismissal that named no host.
function dismissedHosts(): readonly string[] | null {
  if (unstored !== null) {
    return unstored;
  }
  try {
    return parseStored(localStorage.getItem(STORAGE_KEY));
  } catch {
    return null;
  }
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  const handleStorage = (event: StorageEvent) => {
    if (event.key === STORAGE_KEY || event.key === null) {
      listener();
    }
  };
  window.addEventListener("storage", handleStorage);
  return () => {
    listeners.delete(listener);
    window.removeEventListener("storage", handleStorage);
  };
}

/** Adds the host names to those dismissed before. */
export function dismissExposure(hosts: readonly string[]): void {
  const next = [...new Set([...(dismissedHosts() ?? []), ...hosts])];
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify({ v: STORAGE_VERSION, hosts: next }));
    unstored = null;
  } catch {
    unstored = next;
  }
  for (const listener of listeners) {
    listener();
  }
}

/** Says whether this browser has dismissed the warning for every one of the host names. */
export function useIsExposureDismissed(hosts: readonly string[]): boolean {
  return useSyncExternalStore(subscribe, () => {
    const dismissed = dismissedHosts();
    return dismissed !== null && hosts.every((host) => dismissed.includes(host));
  });
}
