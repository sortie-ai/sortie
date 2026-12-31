const LOOPBACK_HOST = /^(localhost|127\.\d+\.\d+\.\d+|\[::1\])$/;

/**
 * Returns the address of the setup page to which a person adds the setup token.
 * Sortie refuses the token over plain HTTP from another machine, so such a page names `localhost`.
 */
export function setupAddress(): string {
  const { protocol, hostname, port, origin } = window.location;
  const isAccepted = protocol === "https:" || LOOPBACK_HOST.test(hostname);
  const local = port === "" ? "http://localhost" : `http://localhost:${port}`;
  return `${isAccepted ? origin : local}/ui/setup#`;
}
