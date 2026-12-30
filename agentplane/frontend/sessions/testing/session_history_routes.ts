/** Mock saved Session history: the rows a scene serves, in the sync state it names. */
import { create } from "@bufbuild/protobuf";
import {
  HistoryService,
  ReadSessionViewEntitiesResponseSchema,
  SessionViewEntityKind,
} from "../../../history_service/api/history_service_pb";
import { rpcRoute, type Route } from "../../testing/fetch_mock";
import { fixtureSessionHistorySync, type FixtureSyncState } from "../../testing/fixture_history_sync";
import { historyArchive } from "./history_archive";
import { CONVERSATION_EPOCH } from "./session_fixture";
import { sessionFixtures } from "./session_routes";
import { inSession, payloadBodies, payloadKey } from "./session_rows";

let historyState: FixtureSyncState = "live";
export const sessionHistorySync: ReturnType<typeof fixtureSessionHistorySync> = fixtureSessionHistorySync({
  rows: (sessionId) => sessionFixtures.sessionViewRows(sessionId),
  body: ({ ownerId, field, generation, chunkCount }) =>
    payloadBodies
      .get(payloadKey(ownerId, field, String(generation)))
      ?.chunks.slice(0, Number(chunkCount))
      .join("") ?? null,
  state: () => historyState,
});
export function setHistoryState(state: FixtureSyncState): void {
  historyState = state;
  sessionHistorySync.changed();
}

export const archive: ReturnType<typeof historyArchive> = historyArchive();

export const sessionHistoryRoutes: Route[] = [
  // The delivery history reads old commands' rows from History's own fold.
  rpcRoute(HistoryService.method.readSessionViewEntities, ({ sessionId, window }) => {
    if (window.case !== "keys") throw new Error("the app reads History's fold only by command key");
    const ids = new Set(
      window.value.keys
        .filter(({ entityKind }) => entityKind === SessionViewEntityKind.COMMAND)
        .map(({ entityId }) => entityId)
    );
    const rows = sessionFixtures.sessionViewRows(sessionId);
    return create(ReadSessionViewEntitiesResponseSchema, {
      projectionEpoch: CONVERSATION_EPOCH,
      throughCursor: rows.find((row) => row.entity.case === "viewState")?.revisionCursor ?? 0n,
      entities: rows
        .filter((row) => row.entity.case === "command" && ids.has(row.entityId))
        .map((row) => inSession(sessionId, row)),
    });
  }),
  ...archive.routes,
];
