import { Code, ConnectError } from "@connectrpc/connect";
import type {
  MailboxEntry,
  MailboxStatus,
} from "../../../controlplane/session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { followConnect } from "../transport/connect";
import { sessionDispatcherClient } from "../transport/session_dispatcher_client";
import type { StreamConnection } from "../transport/stream_reader";

/** gRPC codes of a Session the Dispatcher cannot show a mailbox for: unknown, or created before mailboxes. */
const NO_MAILBOX_CODES = new Set([Code.NotFound, Code.FailedPrecondition]);

/**
 * A Session's mailbox status from the Dispatcher's `WatchMailboxStatus`: the counters, the latest notice with its
 * delivery state and why the next one waits. The first frame is the current status and later ones follow changes;
 * a Session without a mailbox reports `null`. Reading never acknowledges an entry.
 */
export function followMailboxStatus(
  sessionId: string,
  onStatus: (status: MailboxStatus | null) => void,
  onConnection: (connection: StreamConnection) => void
): () => void {
  return followConnect((options) => sessionDispatcherClient.watchMailboxStatus({ sessionId }, options), {
    onConnection,
    onError: (reason) => {
      if (reason instanceof ConnectError && NO_MAILBOX_CODES.has(reason.code)) onStatus(null);
    },
    onFrame: ({ frame }) => {
      // The server ends a long watch after this frame; the reader reconnects for a fresh status.
      if (frame.case === "status") onStatus(frame.value);
    },
    initialFrameTimeoutMs: 5000,
  });
}

/**
 * A Session's mailbox entries after `afterCursor`, in cursor order, then new ones, as the Dispatcher's `FollowMailbox`
 * sends them with their stored content. A reconnect resumes after the last entry the consumer accepted.
 */
export function followMailboxEntries(
  sessionId: string,
  afterCursor: bigint,
  onEntry: (entry: MailboxEntry) => void,
  onConnection: (connection: StreamConnection) => void
): () => void {
  let last = afterCursor;
  return followConnect((options) => sessionDispatcherClient.followMailbox({ sessionId, afterCursor: last }, options), {
    onConnection,
    onFrame: ({ frame }) => {
      if (frame.case !== "entry") return;
      onEntry(frame.value);
      last = frame.value.cursor;
    },
    initialFrameTimeoutMs: 5000,
  });
}
