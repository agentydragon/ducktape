import { fromJson } from "@bufbuild/protobuf";

import {
  WatchMailboxStatusResponseSchema,
  type MailboxStatus,
} from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { followWatch, WatchStreamError, type WatchHandlers } from "../transport/watch_stream";

/** gRPC codes of a Session the Dispatcher cannot show a mailbox for: unknown, or created before mailboxes. */
const NO_MAILBOX_CODES: ReadonlySet<number> = new Set([5, 9]);

/**
 * A Session's mailbox status from the Dispatcher's `WatchMailboxStatus`: the counters, the latest notice with its
 * delivery state and why the next one waits. The first frame is the current status and later ones follow changes;
 * a Session without a mailbox reports `null`. Reading never acknowledges an entry.
 */
export function followMailboxStatus(
  sessionId: string,
  onStatus: (status: MailboxStatus | null) => void,
  onConnection: WatchHandlers["onConnection"]
): () => void {
  return followWatch(`/upstream/dispatcher/v1/sessions/${encodeURIComponent(sessionId)}/mailbox/status:watch`, {
    onOpen: () => undefined,
    onConnection,
    onError: (reason) => {
      if (reason instanceof WatchStreamError && NO_MAILBOX_CODES.has(reason.code)) onStatus(null);
    },
    onFrame: (json) => {
      const { frame } = fromJson(WatchMailboxStatusResponseSchema, json);
      // The server ends a long watch after this frame; the reader reconnects for a fresh status.
      if (frame.case === "status") onStatus(frame.value);
    },
    initialFrameTimeoutMs: 5000,
  });
}
