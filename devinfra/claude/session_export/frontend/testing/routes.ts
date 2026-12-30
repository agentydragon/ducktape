import type { Event, SessionEventPage, SessionSummary, SyncStatus } from "../schema";

declare global {
  interface Window {
    /** Read by the visual runner: a violation fails the test. */
    __visualNetworkLedger__?: { pending: string[]; violations: string[] };
  }
}

type EventPages = SessionEventPage | ((cursor: string | null) => SessionEventPage);

/** Every event of a session in one page. */
export function wholeSession(events: Event[]): SessionEventPage {
  return {
    data: events,
    has_more: false,
    first_id: events[0]?.event_id ?? null,
    last_id: events.at(-1)?.event_id ?? null,
  };
}

/** Answers the page's requests. Any other request fails the test that made it. */
export function serve(status: SyncStatus, sessions: SessionSummary[] = [], events?: EventPages): void {
  const violations: string[] = [];
  window.__visualNetworkLedger__ = { pending: [], violations };

  function respond(url: URL): unknown {
    if (url.pathname === "/api/status") return status;
    if (url.pathname === "/v1/code/sessions") return { data: sessions, next_cursor: null, resume_token: null };
    if (events && /^\/v1\/code\/sessions\/[^/]+\/events$/.test(url.pathname)) {
      return typeof events === "function" ? events(url.searchParams.get("cursor")) : events;
    }
    violations.push(`Unmocked session sync request: ${url.pathname}`);
    return undefined;
  }

  window.fetch = (input) => {
    const requested = input instanceof Request ? input.url : input instanceof URL ? input.href : input;
    const body = respond(new URL(requested, "https://session-sync.test"));
    return Promise.resolve(body === undefined ? new Response(null, { status: 503 }) : Response.json(body));
  };
}
