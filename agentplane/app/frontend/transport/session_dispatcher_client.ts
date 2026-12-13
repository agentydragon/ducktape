import { fromJson, type JsonValue } from "@bufbuild/protobuf";

import {
  WatchSessionsResponseSchema,
  WatchHistoricalThreadsResponseSchema,
  type WatchSessionsResponse,
  type WatchHistoricalThreadsResponse,
} from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { fetchWithLogin, HttpError } from "./client";
import { followWatch, WatchStreamError, type WatchHandlers } from "./watch_stream";

export const DISPATCHER_BASE = "/upstream/dispatcher/v1";

export function dispatcherSessionPath(sessionId: string): string {
  return `${DISPATCHER_BASE}/sessions/${encodeURIComponent(sessionId)}`;
}

type InventoryHandlers<T> = Omit<WatchHandlers, "onOpen" | "onFrame" | "onError"> & {
  onOpen: (snapshot: boolean) => void;
  onFrame: (frame: T) => void;
};

function followInventory<T extends WatchSessionsResponse | WatchHistoricalThreadsResponse>(
  collection: "sessions" | "historicalThreads",
  decode: (value: JsonValue) => T,
  handlers: InventoryHandlers<T>
): () => void {
  // A checkpoint belongs to one browser watch and its effective read scope.
  let token = "";
  return followWatch(() => `${DISPATCHER_BASE}/${collection}:watch?${new URLSearchParams({ resume_token: token })}`, {
    ...handlers,
    onOpen: () => handlers.onOpen(token === ""),
    onFrame: (value) => {
      const frame = decode(value);
      if (frame.frame.case === undefined) {
        const kind = collection === "sessions" ? "Session" : "historical Thread";
        throw new Error(`Dispatcher returned an empty ${kind} watch frame`);
      }
      // A failed apply must replay this frame on the next connection.
      handlers.onFrame(frame);
      // On lease renewal the historical inventory stages a replacement snapshot.
      token = collection === "historicalThreads" && frame.frame.case === "reconnectRequired" ? "" : frame.resumeToken;
    },
    onError: (reason) => {
      if ((reason instanceof WatchStreamError || reason instanceof HttpError) && reason.code === 3) token = "";
    },
  });
}

/** One browser client for the generated SessionDispatcher facade, through the App proxy. */
export const sessionDispatcherClient = {
  post(path: string, body: string): Promise<Response> {
    return fetchWithLogin(new URL(`${DISPATCHER_BASE}${path}`, window.location.href), {
      method: "POST",
      headers: { "Content-Type": "application/json", Accept: "application/json" },
      body,
    });
  },
  watchDispatches(query: URLSearchParams | (() => URLSearchParams), handlers: WatchHandlers): () => void {
    return followWatch(
      () => `${DISPATCHER_BASE}/dispatches:watch?${typeof query === "function" ? query() : query}`,
      handlers
    );
  },
  watchSessions(handlers: InventoryHandlers<WatchSessionsResponse>): () => void {
    return followInventory("sessions", (value) => fromJson(WatchSessionsResponseSchema, value), handlers);
  },
  watchHistoricalThreads(handlers: InventoryHandlers<WatchHistoricalThreadsResponse>): () => void {
    return followInventory(
      "historicalThreads",
      (value) => fromJson(WatchHistoricalThreadsResponseSchema, value),
      handlers
    );
  },
};
