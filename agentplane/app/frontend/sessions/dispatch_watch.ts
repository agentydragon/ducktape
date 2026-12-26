import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  DeliveryState,
  DispatchSchema,
} from "../../../controlplane/session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { followConnect } from "../transport/connect";
import type { StreamConnection } from "../transport/stream_reader";
import { sessionDispatcherClient } from "../transport/session_dispatcher_client";
import { canonicalDispatchCommandIds, type LocalCommands } from "./local_commands";

/** `DispatchFilter.command_ids`' bound; the commands past it go unwatched. */
const MAX_WATCHED_COMMANDS = 1000;

const INITIAL_CATCH_UP_TIMEOUT_MS = 60_000;

async function saveCursor(
  store: LocalCommands,
  sessionId: string,
  commandIds: readonly string[],
  token: string
): Promise<void> {
  if (!(await store.saveDispatchWatchResumeToken(sessionId, commandIds, token))) {
    throw new Error("Dispatcher watch progress could not be saved locally");
  }
}

/** Keeps `store` current with the Dispatcher's rows for `commandIds` of one Session,
 * through the App's plain Dispatcher proxy. Returns the function that stops it. */
export function watchDispatches(store: LocalCommands, sessionId: string, commandIds: readonly string[]): () => void {
  const asked = canonicalDispatchCommandIds(commandIds).slice(0, MAX_WATCHED_COMMANDS);
  let resumeToken = store.dispatchWatchResumeToken(sessionId, asked);
  // A fresh snapshot is only complete at its first CaughtUp. Until then, don't persist per-row
  // cursors: if the stream ends partway through, the next connection must repeat the snapshot.
  let snapshotPending = resumeToken === null;
  let held = new Set<string>();
  // A connection is current only once it applies a CaughtUp: until then it stands as connecting, and an outage's
  // clock runs on from the drop. The topbar's grace absorbs a lease renewal's clean close.
  let caughtUp = false;
  let confirmed = false;
  let reported: StreamConnection = { phase: "connecting", since: Date.now() };
  const report = (connection: StreamConnection) => {
    reported = connection;
    store.setDispatchWatch({ connection, confirmed });
  };
  report(reported);
  const stopWatch = followConnect(
    (options) =>
      sessionDispatcherClient.watchDispatches(
        {
          filter: { scope: { case: "sessionId", value: sessionId }, commandIds: asked },
          resumeToken: resumeToken ?? "",
        },
        options
      ),
    {
      initialFrameTimeoutMs: INITIAL_CATCH_UP_TIMEOUT_MS,
      initialFrameReady: ({ frame }) => frame.case === "caughtUp",
      onOpen: () => {
        held = new Set();
      },
      onFrame: async ({ frame, resumeToken: checkpoint }) => {
        try {
          if (!checkpoint) throw new Error("Dispatcher watch frame omitted its resume token");
          if (frame.case === "dispatch") {
            const receipt = frame.value;
            if (receipt.sessionId !== sessionId || !asked.includes(receipt.commandId)) {
              throw new Error("Dispatcher returned a Dispatch outside the watch filter");
            }
            if (receipt.state === DeliveryState.UNSPECIFIED) {
              throw new Error("Dispatcher watch frame omitted the delivery state");
            }
            if (snapshotPending) held.add(receipt.commandId);
            // The row reaches durable storage before its token can advance. A failed write ends this
            // connection so the next attempt replays from the last durable cursor.
            if (!(await store.updateDispatch(receipt.commandId, receipt))) {
              throw new Error("Dispatcher state could not be saved locally");
            }
            if (!snapshotPending) {
              await saveCursor(store, sessionId, asked, checkpoint);
              resumeToken = checkpoint;
            }
          } else if (frame.case === "caughtUp") {
            if (snapshotPending) {
              // Only a completed fresh snapshot can identify local commands with no current receipt.
              // Resumed and recurring checkpoints carry changes only, so absence there says nothing.
              for (const commandId of asked.filter((id) => !held.has(id))) {
                const missing = create(DispatchSchema, {
                  commandId,
                  sessionId,
                  state: DeliveryState.UNKNOWN,
                  reason: "dispatcher_receipt_unavailable",
                });
                if (!(await store.updateDispatch(commandId, missing))) {
                  throw new Error("Missing Dispatcher state could not be saved locally");
                }
              }
            }
            await saveCursor(store, sessionId, asked, checkpoint);
            resumeToken = checkpoint;
            snapshotPending = false;
            if (!caughtUp) {
              caughtUp = confirmed = true;
              report({ phase: "live", since: Date.now() });
            }
          } else {
            throw new Error("Dispatcher returned a watch frame without a result");
          }
        } catch (reason) {
          console.warn("a dispatch frame could not be applied", reason);
          throw reason;
        }
      },
      onConnection: (connection) => {
        if (connection.phase === "reconnecting") {
          caughtUp = false;
          report({ ...connection, since: reported.phase === "live" ? connection.since : reported.since });
        } else if (!caughtUp && reported.phase !== "connecting") {
          report({ phase: "connecting", since: reported.since });
        }
      },
      onError: (reason) => {
        if (!(reason instanceof ConnectError) || reason.code !== Code.OutOfRange) return;

        resumeToken = null;
        snapshotPending = true;
        held = new Set();
        void store.recordDispatchWatchCoverageLoss(asked);
      },
    }
  );
  return stopWatch;
}
