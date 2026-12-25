/** Evidence from one check in the managed page. Attendant compares account identities. */
export type SessionCheck =
  { state: "ready"; accountId?: string } | { state: "sign_in_needed" | "challenge_required" | "upstream_unavailable" };

export interface CheckContext {
  /** Cancel work specific to this check, such as waiting for the app to load. */
  readonly signal: AbortSignal;
  /** Same API base and authentication as attendant.fetch, scoped to this check. */
  fetch(path: string, init?: RequestInit): Promise<Response>;
}

/** Default export of a provider module, running in the managed page's main JS world. */
export interface Provider {
  /** Inspect the page or make a cheap authenticated read. Any retries share the check signal. */
  checkSession(context: CheckContext): Promise<SessionCheck>;

  /**
   * Override credentialed browser fetch when the site needs its own client.
   * Preserve request.signal and return HTTP errors as Responses.
   */
  fetch?(request: Request): Promise<Response>;

  /**
   * Subscribe once per installation. Ask for a fresh check on change.
   * Return a synchronous cleanup function for takeover or replacement.
   */
  watch?(requestCheck: () => void): () => void;
}
