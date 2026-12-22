import { HistoryService } from "../../../../history_service/api/history/history_service_pb";
import { SessionDispatcher } from "../../../../controlplane/session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import type { ThreadView } from "../client";
import { rpcWatchRoute, type ServedRpcWatch } from "../../testing/rpc_watch";
import type { RpcRoute } from "../../testing/connect_fetch";
import { maskSessionSummary } from "./session_summary_mask";

export interface ThreadListWatchRoutes {
  routes: RpcRoute[];
  sessions: ServedRpcWatch<typeof SessionDispatcher.method.watchSessions>[];
  summaries: ServedRpcWatch<typeof HistoryService.method.watchSessionSummaries>[];
}

/** The generated live list watches shared by Session home, thread page, and the shell sidebar tests. */
export function threadListWatchRoutes(
  threads: () => readonly ThreadView[],
  sources: {
    sessions?: () => readonly ThreadView[];
    historical?: () => readonly ThreadView[];
  } = {}
): ThreadListWatchRoutes {
  const sessions = rpcWatchRoute(SessionDispatcher.method.watchSessions, (watch) => {
    for (const [index, thread] of (sources.sessions ?? threads)().entries()) {
      if (thread.session)
        watch.send({
          frame: { case: "session", value: thread.session },
          resumeToken: `test-session-${index}`,
        });
    }
    watch.send({ frame: { case: "caughtUp", value: {} }, resumeToken: "test-snapshot-token" });
  });
  const historical = rpcWatchRoute(SessionDispatcher.method.watchHistoricalThreads, (watch) => {
    for (const thread of (sources.historical ?? threads)()) {
      if (!thread.historical) continue;
      watch.send({
        frame: {
          case: "thread",
          value: { sessionId: thread.metadata.threadId, archived: thread.metadata.archived },
        },
        resumeToken: "test-historical-snapshot",
      });
    }
    watch.send({ frame: { case: "caughtUp", value: {} }, resumeToken: "test-historical-caught-up" });
  });
  const summaries = rpcWatchRoute(HistoryService.method.watchSessionSummaries, (watch) => {
    const selectedIds = watch.request.selected?.sessionIds ?? [];
    const fieldMask = watch.request.selected?.fieldMask?.paths ?? [];
    watch.send({
      observation: {
        case: "snapshot",
        value: {
          summaries: threads()
            .filter((thread) => selectedIds.includes(thread.metadata.threadId))
            .map((thread) => maskSessionSummary(thread.summary, fieldMask)),
        },
      },
    });
  });

  return {
    routes: [sessions.route, historical.route, summaries.route],
    sessions: sessions.served,
    summaries: summaries.served,
  };
}
