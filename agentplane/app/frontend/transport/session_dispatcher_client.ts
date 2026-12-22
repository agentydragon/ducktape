import { Code, ConnectError, type CallOptions, type Client } from "@connectrpc/connect";

import {
  SessionDispatcher,
  type WatchHistoricalThreadsResponse,
  type WatchSessionsResponse,
} from "../../../controlplane/session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { binaryClient, followConnect } from "./connect";
import type { FrameHandlers } from "./stream_reader";

export const sessionDispatcherClient: Client<typeof SessionDispatcher> = binaryClient(
  SessionDispatcher,
  "/upstream/dispatcher"
);

type InventoryHandlers<T> = FrameHandlers<T> & { onOpen: (snapshot: boolean) => void };

function followInventory<T extends WatchSessionsResponse | WatchHistoricalThreadsResponse>(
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
      if (reason instanceof ConnectError && reason.code === Code.InvalidArgument) token = "";
      handlers.onError?.(reason);
    },
  });
}

export function followSessions(handlers: InventoryHandlers<WatchSessionsResponse>): () => void {
  return followInventory(sessionDispatcherClient.watchSessions, handlers, false);
}

export function followHistoricalThreads(handlers: InventoryHandlers<WatchHistoricalThreadsResponse>): () => void {
  return followInventory(sessionDispatcherClient.watchHistoricalThreads, handlers, true);
}
