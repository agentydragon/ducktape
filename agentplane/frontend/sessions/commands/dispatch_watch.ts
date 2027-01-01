import { create } from "@bufbuild/protobuf";
import { DeliveryState, DispatchSchema } from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { followConnect } from "../../transport/connect";
import type { StreamConnection } from "../../transport/stream_reader";
import { isRejectedDispatcherWatchToken, sessionDispatcherClient } from "../../transport/session_dispatcher_client";
import { canonicalDispatchCommandIds, type LocalCommands } from "./local_commands";

const INITIAL_CATCH_UP_TIMEOUT_MS = 60_000;

async function saveCursor(
  store: LocalCommands,
  sessionId: string,
  commandIds: readonly string[],
  token: string,
  filters: ReadonlySet<string>
): Promise<void> {
  if (!(await store.saveDispatchWatchResumeToken(sessionId, commandIds, token, filters))) {
    throw new Error("Dispatcher watch progress could not be saved locally");
  }
}

/** Keeps `store` current with the Dispatcher's rows for `commandIds` of one Session,
 * through the App's plain Dispatcher proxy. Returns the function that stops it. */
export function watchDispatches(store: LocalCommands, sessionId: string, commandIds: readonly string[]): () => void {
  const ids = canonicalDispatchCommandIds(commandIds);
  let stops: (() => void)[] = [];
  let confirmed = false;
  let generation = 0;
  function stop() {
    generation++;
    for (const close of stops) close();
    stops = [];
  }
  function start(limit: number) {
    stop();
    const current = generation;
    const batches: string[][] = [];
    for (let i = 0; i < ids.length; i += limit) batches.push(ids.slice(i, i + limit));
    const filters = new Set(batches.map((batch) => JSON.stringify(batch)));
    const states: StreamConnection[] = batches.map(() => ({ phase: "connecting", since: Date.now() }));
    stops = batches.map((batch, index) =>
      watchBatch(
        store,
        sessionId,
        batch,
        filters,
        (connection) => {
          if (generation !== current) return;
          states[index] = connection;
          const aggregate =
            states.find((state) => state.phase === "reconnecting") ??
            states.find((state) => state.phase === "connecting") ??
            connection;
          if (aggregate.phase === "live") confirmed = true;
          store.setDispatchWatch({ connection: aggregate, confirmed });
        },
        (smaller) => {
          if (generation === current) start(smaller);
        }
      )
    );
  }
  // One filter until the Dispatcher answers with its limit.
  start(Math.max(1, ids.length));
  return stop;
}

function watchBatch(
  store: LocalCommands,
  sessionId: string,
  asked: string[],
  filters: ReadonlySet<string>,
  publish: (connection: StreamConnection) => void,
  split: (limit: number) => void
): () => void {
  let resumeToken = store.dispatchWatchResumeToken(sessionId, asked);
  // A fresh snapshot is only complete at its first CaughtUp. Until then, don't persist per-row
  // cursors: if the stream ends partway through, the next connection must repeat the snapshot.
  let snapshotPending = resumeToken === null;
  let held = new Set<string>();
  // A connection is current only once it applies a CaughtUp: until then it stands as connecting, and an outage's
  // clock runs on from the drop. The topbar's grace absorbs a lease renewal's clean close.
  let caughtUp = false;
  let reported: StreamConnection = { phase: "connecting", since: Date.now() };
  const report = (connection: StreamConnection) => {
    reported = connection;
    publish(connection);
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
      onError: (reason) => {
        if (resumeToken === null || !isRejectedDispatcherWatchToken(reason)) return;
        const rejectedToken = resumeToken;
        resumeToken = null;
        snapshotPending = true;
        void store.discardDispatchWatchResumeToken(sessionId, asked, rejectedToken);
      },
      onFrame: async ({ frame, resumeToken: checkpoint }) => {
        try {
          // A planned end does not apply a receipt or advance the durable cursor.
          if (frame.case === "reconnectRequired") return;
          if (frame.case === "filterLimit") {
            if (checkpoint || frame.value < 1 || frame.value >= asked.length)
              throw new Error("Invalid Dispatcher filter limit");
            split(frame.value);
            return;
          }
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
              await saveCursor(store, sessionId, asked, checkpoint, filters);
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
            await saveCursor(store, sessionId, asked, checkpoint, filters);
            resumeToken = checkpoint;
            snapshotPending = false;
            if (!caughtUp) {
              caughtUp = true;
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
    }
  );
  return stopWatch;
}
