import { HistoryService } from "../../../history_service/api/history_service_pb";
import { SessionDispatcherService } from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { type SessionListItem } from "../inventory";
import { rpcWatchRoute, type ServedRpcWatch } from "../../testing/rpc_watch";
import type { RpcRoute } from "../../testing/connect_fetch";
import { maskSessionSummary } from "./session_summary_mask";

export interface SessionListWatchRoutes {
  routes: RpcRoute[];
  sessions: ServedRpcWatch<typeof SessionDispatcherService.method.watchSessions>[];
  summaries: ServedRpcWatch<typeof HistoryService.method.watchSessionSummaries>[];
}

/** The generated live list watches shared by Session home, Session page, and the shell sidebar tests. */
export function sessionListWatchRoutes(
  sessionItems: () => readonly SessionListItem[],
  sources: {
    sessions?: () => readonly SessionListItem[];
    historical?: () => readonly SessionListItem[];
  } = {}
): SessionListWatchRoutes {
  const sessions = rpcWatchRoute(SessionDispatcherService.method.watchSessions, (watch) => {
    for (const [index, sessionItem] of (sources.sessions ?? sessionItems)().entries()) {
      if (sessionItem.session)
        watch.send({
          frame: { case: "session", value: sessionItem.session },
          resumeToken: `test-session-${index}`,
        });
    }
    watch.send({ frame: { case: "caughtUp", value: {} }, resumeToken: "test-snapshot-token" });
  });
  const historical = rpcWatchRoute(SessionDispatcherService.method.watchHistoricalSessions, (watch) => {
    for (const sessionItem of (sources.historical ?? sessionItems)()) {
      if (!sessionItem.historical) continue;
      watch.send({
        frame: {
          case: "session",
          value: { sessionId: sessionItem.metadata.sessionId, archived: sessionItem.metadata.archived },
        },
        resumeToken: "test-historical-snapshot",
      });
    }
    watch.send({ frame: { case: "caughtUp", value: {} }, resumeToken: "test-historical-caught-up" });
  });
  const summaries = rpcWatchRoute(HistoryService.method.watchSessionSummaries, (watch) => {
    const selectedIds = watch.request.selected?.sessionIds ?? [];
    const fieldMask = watch.request.selected?.fieldMask?.paths ?? [];
    for (const sessionItem of sessionItems().filter((sessionItem) =>
      selectedIds.includes(sessionItem.metadata.sessionId)
    ))
      watch.send({ observation: { case: "upsert", value: maskSessionSummary(sessionItem.summary, fieldMask) } });
    watch.send({ observation: { case: "caughtUp", value: {} } });
  });

  return {
    routes: [sessions.route, historical.route, summaries.route],
    sessions: sessions.served,
    summaries: summaries.served,
  };
}
