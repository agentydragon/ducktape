import {
  longCommandActivitySessionEvents,
  narrationSession,
  narrationSessionEvents,
  noisySession,
  noisySessionEvents,
} from "./noisy-session";
import {
  eventPage,
  latestFirstOlderEvents,
  latestFirstPageEvents,
  latestFirstSessionEventPage,
  localCommandEventPage,
  markdownEventPage,
  markdownSession,
  pairedStatus,
  peerHoldEventPage,
  peerMessageEventPage,
  readFileEventPage,
  sessionPage,
  sidebarSessions,
  subagentEventPage,
  toolResultEventPage,
  unpairedStatus,
} from "./pages";

export function createMockFetch(fixture: string): (input: RequestInfo | URL) => Promise<Response> {
  return (input) => {
    const requestUrl = input instanceof Request ? input.url : input instanceof URL ? input.href : input;
    const url = new URL(requestUrl, window.location.href);
    const json = (body: unknown): Response =>
      new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });

    if (url.pathname === "/api/status") {
      return Promise.resolve(json(fixture === "sync" || fixture === "viewer-unpaired" ? unpairedStatus : pairedStatus));
    }
    if (url.pathname === "/api/pairing") return Promise.resolve(json({ authorization_url: "https://claude.ai/code" }));
    if (url.pathname === "/api/pairing/complete") return Promise.resolve(json(pairedStatus));
    if (url.pathname === "/api/sync") return Promise.resolve(new Response(null, { status: 202 }));
    if (url.pathname === "/v1/code/sessions") {
      if (fixture === "markdown")
        return Promise.resolve(json({ data: [markdownSession], next_cursor: null, resume_token: null }));
      return Promise.resolve(
        json(
          fixture === "sidebar"
            ? { data: sidebarSessions, next_cursor: null, resume_token: null }
            : fixture === "narration"
              ? {
                  data: [
                    { ...narrationSession, git_branch: "feature/narration-fixture", repo_path: "~/code/sample-format" },
                  ],
                  next_cursor: null,
                  resume_token: null,
                }
              : fixture === "completed-activity" || fixture === "noisy"
                ? { data: [noisySession], next_cursor: null, resume_token: null }
                : sessionPage
        )
      );
    }
    if (/^\/v1\/code\/sessions\/[^/]+\/events$/.test(url.pathname)) {
      if (fixture === "markdown") return Promise.resolve(json(markdownEventPage));
      if (fixture === "history") {
        const cursor = url.searchParams.get("cursor");
        return Promise.resolve(
          json(
            cursor === latestFirstPageEvents[0]?.event_id
              ? latestFirstSessionEventPage([...latestFirstOlderEvents].reverse(), false)
              : latestFirstSessionEventPage([...latestFirstPageEvents].reverse(), true)
          )
        );
      }
      if (fixture === "completed-activity") {
        return Promise.resolve(
          json({
            data: longCommandActivitySessionEvents,
            has_more: false,
            first_id: longCommandActivitySessionEvents[0]?.event_id,
            last_id: longCommandActivitySessionEvents.at(-1)?.event_id,
          })
        );
      }
      if (fixture === "narration") {
        return Promise.resolve(
          json({
            data: narrationSessionEvents,
            has_more: false,
            first_id: narrationSessionEvents[0]?.event_id,
            last_id: narrationSessionEvents.at(-1)?.event_id,
          })
        );
      }
      if (fixture === "noisy" || fixture === "sidebar")
        return Promise.resolve(
          json({
            data: noisySessionEvents,
            has_more: false,
            first_id: noisySessionEvents[0]?.event_id,
            last_id: noisySessionEvents.at(-1)?.event_id,
          })
        );
      const events =
        fixture === "file-result"
          ? readFileEventPage
          : fixture === "tool-result"
            ? toolResultEventPage
            : fixture === "subagent"
              ? subagentEventPage
              : fixture === "peer-message"
                ? peerMessageEventPage
                : fixture === "peer-hold"
                  ? peerHoldEventPage
                  : fixture === "local-commands"
                    ? localCommandEventPage
                    : eventPage;
      return Promise.resolve(json(events));
    }
    return Promise.reject(new Error(`Unmocked session sync request: ${url.pathname}`));
  };
}
