/** One observation in the managed page. Attendant compares account identities. */
export type SessionCheck =
  { state: "ready"; accountId?: string } | { state: "sign_in_needed" | "challenge_required" | "upstream_unavailable" };

export interface InstallContext {
  /** Aborted when Attendant retires this installation, including during setup. */
  readonly signal: AbortSignal;
}

export interface Installation {
  /**
   * Yield the current state promptly, then observations from page events or polling.
   * Attendant may start a new stream after the previous one ends.
   */
  observeSession(): AsyncIterable<SessionCheck>;

  /**
   * Override credentialed browser fetch. Forward request.signal, which includes
   * both request cancellation and retirement. Preserve HTTP errors as Responses.
   */
  fetch?(request: Request): Promise<Response>;

  /**
   * Serve a delegated GET on the configured API origin. Check the requested
   * path before sending it. Return 403 for every unapproved path. Only return
   * successful JSON that may be disclosed to every read-token holder.
   * Omitting this method denies all delegated reads, even with a fetch override.
   */
  read?(request: Request): Promise<Response>;
}

/** Default export of a provider module. Each call owns one managed document's state. */
export type Install = (context: InstallContext) => Promise<Installation>;
