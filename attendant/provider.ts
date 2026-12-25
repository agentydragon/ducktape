/** Attendant interprets this closed set to determine readiness. */
export type SessionState = "ready" | "sign_in_needed" | "challenge_required" | "upstream_unavailable";

export type JsonValue = null | boolean | number | string | readonly JsonValue[] | { readonly [key: string]: JsonValue };

export interface SessionCheck {
  state: SessionState;
  /** Optional identity for explicit account_id checks and detecting a switch during a read. */
  accountId?: string;
  /** Owner-visible JSON. Never include credentials. Attendant does not interpret these fields. */
  metadata?: Readonly<Record<string, JsonValue>>;
}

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
