/** Mock Session inventory: App metadata, History summaries and the Dispatcher's record of each Session. */
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { AppService, WatchSessionMetadataResponseSchema } from "../../../app/api/app_service_pb";
import { SessionDispatcherService } from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import {
  HistoryService,
  SessionSummarySchema,
  WatchSessionSummariesResponseSchema,
  type SessionViewEntity,
} from "../../../history_service/api/history_service_pb";
import type { SessionListItem } from "../inventory";
import { dispatcherInventoryRoutes, sessionFlags } from "../../testing/dispatcher_inventory_fixtures";
import { rpcRoute, UNANSWERED, type Route } from "../../testing/fetch_mock";
import { frontendConfigFlags } from "../../testing/frontend_config_routes";
import { liveRpcWatch, rpcWatch } from "../../testing/network";
import { sessionById, SESSIONS, SESSIONS_WITH_ENVIRONMENTS } from "./session_fixtures";
import { standardRows, statesRows } from "./session_rows";
import { maskSessionSummary } from "./session_summary_mask";

function fail(code: Code, message: string): never {
  throw new ConnectError(message, code);
}

/** How a scene changes the Sessions and rows the mock services hold. */
export type SessionScene = {
  sessionViewRows: (sessionId: string) => SessionViewEntity[];
  mapSession: (session: SessionListItem) => SessionListItem;
};
export const sessionFixtures: SessionScene = {
  mapSession: (session) => session,
  sessionViewRows: (sessionId) =>
    sessionId === SESSIONS[2].metadata.sessionId ? statesRows(sessionId) : standardRows(sessionId),
};

export const sessionRoutes: Route[] = [
  ...dispatcherInventoryRoutes(sessionFixtures),
  rpcRoute(AppService.method.getSessionMetadata, (input) => {
    const session = sessionById(input.sessionId);
    return session === undefined
      ? fail(Code.NotFound, "session not found")
      : { metadata: sessionFixtures.mapSession(session).metadata };
  }),
  rpcRoute(HistoryService.method.getSessionSummary, (input) => {
    const session = sessionById(input.sessionId);
    if (session === undefined) return fail(Code.NotFound, "session not found");
    return { summary: create(SessionSummarySchema, sessionFixtures.mapSession(session).summary) };
  }),
  rpcRoute(HistoryService.method.findSessions, ({ environmentUid, afterSessionId, limit }) => {
    const matching = SESSIONS_WITH_ENVIRONMENTS.map(sessionFixtures.mapSession)
      .filter(
        ({ metadata, summary }) =>
          metadata.sessionId > afterSessionId &&
          (summary.environmentUid === environmentUid || summary.executorEnvironmentUids.includes(environmentUid))
      )
      .map(({ metadata }) => metadata.sessionId)
      .sort();
    const page = matching.slice(0, limit);
    return {
      sessions: page.map((sessionId) => ({ sessionId, environmentUid })),
      nextAfterSessionId: matching.length > page.length ? page.at(-1) : undefined,
    };
  }),
  rpcRoute(AppService.method.watchSessionMetadata, (_input, signal) => {
    if (sessionFlags.has("sessionsWaiting")) return rpcWatch([], signal);
    // A reconnect stays unanswered: another snapshot would show the page as connected for a moment.
    if (sessionFlags.droppedBefore("sessionStreamDropped", AppService.method.watchSessionMetadata))
      return rpcWatch([], signal);
    // Each publish resends metadata for every Session, which is a valid batch of changes.
    const frames = () => {
      const updatesConnected = !sessionFlags.has("sessionDatabaseDisconnected");
      return [
        ...SESSIONS_WITH_ENVIRONMENTS.map((session) =>
          create(WatchSessionMetadataResponseSchema, {
            frame: { case: "upsert", value: sessionFixtures.mapSession(session).metadata },
            updatesConnected,
          })
        ),
        create(WatchSessionMetadataResponseSchema, { frame: { case: "caughtUp", value: {} }, updatesConnected }),
      ];
    };
    return liveRpcWatch(
      AppService.method.watchSessionMetadata,
      frames(),
      frames,
      signal,
      sessionFlags.has("sessionStreamDropped")
    );
  }),
  rpcRoute(HistoryService.method.watchSessionSummaries, (input, signal) => {
    const wanted = new Set(input.selected?.sessionIds);
    if (
      sessionFlags.droppedBefore(
        "sessionStreamDropped",
        HistoryService.method.watchSessionSummaries,
        [...wanted].sort().join()
      )
    )
      return rpcWatch([], signal);
    const fields = input.selected?.fieldMask?.paths ?? [];
    const frames = () => [
      ...SESSIONS_WITH_ENVIRONMENTS.map(sessionFixtures.mapSession)
        .filter((session) => wanted.has(session.metadata.sessionId))
        .map((session) =>
          create(WatchSessionSummariesResponseSchema, {
            observation: { case: "upsert", value: maskSessionSummary(session.summary, fields) },
          })
        ),
      create(WatchSessionSummariesResponseSchema, { observation: { case: "caughtUp", value: {} } }),
    ];
    return liveRpcWatch(
      HistoryService.method.watchSessionSummaries,
      frames(),
      frames,
      signal,
      sessionFlags.has("sessionStreamDropped")
    );
  }),
  rpcRoute(SessionDispatcherService.method.getSession, (input) => ({
    session: {
      sessionId: input.sessionId,
      status: { activity: { kind: { case: "observed" as const, value: { sessionId: input.sessionId } } } },
    },
  })),
  // An archive stays in flight, so a scene can show a change that nothing on screen holds any more.
  rpcRoute(SessionDispatcherService.method.archiveSession, () => UNANSWERED),
  rpcRoute(SessionDispatcherService.method.listSubscriptions, () => ({
    subscriptions: frontendConfigFlags.has("authoredThreads")
      ? [{ source: { provider: { case: "threads" as const, value: { threadId: "demo" } } }, accepted: true }]
      : [],
  })),
];
