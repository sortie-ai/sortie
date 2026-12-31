const LOOPBACK_HOST = /^(localhost|127\.\d+\.\d+\.\d+|\[::1\])$/;

/** Says whether Sortie takes a password or a token sent from this page whatever its settings are. */
export function isProtectedOrigin(): boolean {
  const { protocol, hostname } = window.location;
  return protocol === "https:" || LOOPBACK_HOST.test(hostname);
}

/**
 * Returns the address of the setup page to which a person adds the setup token.
 * Sortie refuses the token over plain HTTP from another machine, so such a page names `localhost`.
 */
export function setupAddress(): string {
  const { port, origin } = window.location;
  const local = port === "" ? "http://localhost" : `http://localhost:${port}`;
  return `${isProtectedOrigin() ? origin : local}/ui/setup#`;
}
