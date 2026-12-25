/** One observation in the managed page. */
export type SessionCheck = {
  /** Owner-visible labels and values. Never include credentials. These do not affect reads. */
  metadata?: Readonly<Record<string, string>>;
} & (
  { state: "ready"; accountId?: string } | { state: "sign_in_needed" | "challenge_required" | "upstream_unavailable" }
);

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
}

/** Default export of a provider module. Each call owns one managed document's state. */
export type Install = (context: InstallContext) => Promise<Installation>;
