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

/** The generated live list watches shared by Session home, thread page, and the shell sidebar tests. */
export function threadListWatchRoutes(
  threads: () => readonly SessionListItem[],
  sources: {
    sessions?: () => readonly SessionListItem[];
    historical?: () => readonly SessionListItem[];
  } = {}
): SessionListWatchRoutes {
  const sessions = rpcWatchRoute(SessionDispatcherService.method.watchSessions, (watch) => {
    for (const [index, thread] of (sources.sessions ?? threads)().entries()) {
      if (thread.session)
        watch.send({
          frame: { case: "session", value: thread.session },
          resumeToken: `test-session-${index}`,
        });
    }
    watch.send({ frame: { case: "caughtUp", value: {} }, resumeToken: "test-snapshot-token" });
  });
  const historical = rpcWatchRoute(SessionDispatcherService.method.watchHistoricalThreads, (watch) => {
    for (const thread of (sources.historical ?? threads)()) {
      if (!thread.historical) continue;
      watch.send({
        frame: {
          case: "thread",
          value: { sessionId: thread.metadata.sessionId, archived: thread.metadata.archived },
        },
        resumeToken: "test-historical-snapshot",
      });
    }
    watch.send({ frame: { case: "caughtUp", value: {} }, resumeToken: "test-historical-caught-up" });
  });
  const summaries = rpcWatchRoute(HistoryService.method.watchSessionSummaries, (watch) => {
    const selectedIds = watch.request.selected?.sessionIds ?? [];
    const fieldMask = watch.request.selected?.fieldMask?.paths ?? [];
    for (const thread of threads().filter((thread) => selectedIds.includes(thread.metadata.sessionId)))
      watch.send({ observation: { case: "upsert", value: maskSessionSummary(thread.summary, fieldMask) } });
    watch.send({ observation: { case: "caughtUp", value: {} } });
  });

  return {
    routes: [sessions.route, historical.route, summaries.route],
    sessions: sessions.served,
    summaries: summaries.served,
  };
}
