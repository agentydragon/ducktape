import { Code, ConnectError, type CallOptions, type Client } from "@connectrpc/connect";

import {
  SessionDispatcherService,
  type WatchHistoricalSessionsResponse,
  type WatchSessionsResponse,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { binaryClient, followConnect } from "./connect";
import type { FrameHandlers } from "./stream_reader";

export const sessionDispatcherClient: Client<typeof SessionDispatcherService> = binaryClient(
  SessionDispatcherService,
  "/upstream/dispatcher"
);

type InventoryHandlers<T> = FrameHandlers<T> & { onOpen: (snapshot: boolean) => void };

export function isRejectedDispatcherWatchToken(reason: unknown): boolean {
  return reason instanceof ConnectError && (reason.code === Code.OutOfRange || reason.code === Code.InvalidArgument);
}

function followInventory<T extends WatchSessionsResponse | WatchHistoricalSessionsResponse>(
  watch: (request: { resumeToken: string }, options: CallOptions) => AsyncIterable<T>,
  handlers: InventoryHandlers<T>,
  replaceOnRenewal: boolean
): () => void {
  // A checkpoint belongs to one browser watch and its effective read scope.
  let token = "";
  return followConnect((options) => watch({ resumeToken: token }, options), {
    ...handlers,
    onOpen: () => handlers.onOpen(token === ""),
    onFrame: (frame) => {
      if (frame.frame.case === undefined) {
        throw new Error("Dispatcher returned an empty inventory watch frame");
      }
      // A failed apply must replay this frame on the next connection.
      handlers.onFrame(frame);
      // On lease renewal the historical inventory stages a replacement snapshot.
      token = replaceOnRenewal && frame.frame.case === "reconnectRequired" ? "" : frame.resumeToken;
    },
    onError: (reason) => {
      if (token && isRejectedDispatcherWatchToken(reason)) token = "";
      handlers.onError?.(reason);
    },
  });
}

export function followSessions(handlers: InventoryHandlers<WatchSessionsResponse>): () => void {
  return followInventory(sessionDispatcherClient.watchSessions, handlers, false);
}

export function followHistoricalSessions(handlers: InventoryHandlers<WatchHistoricalSessionsResponse>): () => void {
  return followInventory(sessionDispatcherClient.watchHistoricalSessions, handlers, true);
}
