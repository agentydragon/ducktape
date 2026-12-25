/** Runs in a managed application page. Keep account identifiers local to Attendant. */
export type SessionCheck =
  { state: "ready"; accountId?: string } | { state: "sign_in_needed" | "challenge_required" | "upstream_unavailable" };

export interface Provider {
  checkSession(): Promise<SessionCheck>;
  /** Omit to use the page's credentialed fetch. Preserve HTTP errors as Responses. */
  fetch?(request: Request): Promise<Response>;
}

/** Tie listeners and background work to the lifetime of this document and provider. */
export type CreateProvider = (signal: AbortSignal) => Provider;
