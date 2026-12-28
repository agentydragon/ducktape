import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  DeliveryState,
  DispatchWorksetItemSchema,
  type Dispatch,
  type DispatchWorkset,
  type DispatchWorksetItem,
} from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { displayableError } from "../../transport/client";
import { followConnect } from "../../transport/connect";
import { sessionDispatcherClient } from "../../transport/session_dispatcher_client";
import type { StreamConnection } from "../../transport/stream_reader";
import { batchGetDispatches } from "../dispatcher_client";

const LEASE_RENEWAL_GRACE_MS = 3_000;
const INITIAL_WORKSET_TIMEOUT_MS = 60_000;
const RECEIPT_LOOKUP_TIMEOUT_MS = 15_000;

export interface WorksetView {
  snapshot: DispatchWorkset | null;
  /** Lifetime of the connection that supplied this snapshot, including clean lease renewal. */
  connection: AbortSignal | null;
  /** The watch's connection, as the topbar reports it; null without a watch. */
  stream: StreamConnection | null;
  /** Whether the snapshot may be out of date, for what acts on it: set at once on an error, and after a lease
   * renewal's grace on a clean close. */
  stale: boolean;
  coverageLost: boolean;
}

export const EMPTY_WORKSET: WorksetView = {
  snapshot: null,
  connection: null,
  stream: null,
  stale: false,
  coverageLost: false,
};

export function worksetItemFromReceipt(row: Dispatch): DispatchWorksetItem {
  return create(DispatchWorksetItemSchema, {
    commandId: row.commandId,
    operation: row.operation,
    state: row.state,
    reason: row.reason,
    updatedAt: row.updatedAt,
    receiptVersion: row.receiptVersion,
    journalAdmitted: row.admission !== undefined,
  });
}

export type ReadDispatchReceipts = (
  commandIds: readonly string[],
  signal: AbortSignal
) => ReturnType<typeof batchGetDispatches>;

/** Keep current and missing results distinct at the Session boundary. */
export function readDispatchReceipts(
  sessionId: string,
  commandIds: readonly string[],
  signal: AbortSignal
): ReturnType<ReadDispatchReceipts> {
  return batchGetDispatches(
    sessionId,
    commandIds,
    AbortSignal.any([signal, AbortSignal.timeout(RECEIPT_LOOKUP_TIMEOUT_MS)])
  );
}

/** Diagnostics can use the metadata in a current receipt. */
export async function readSelectedDispatchReceipts(
  readReceipts: ReadDispatchReceipts,
  commandIds: readonly string[],
  signal: AbortSignal
): Promise<Dispatch[]> {
  const results = await readReceipts(commandIds, signal);
  return results.flatMap(({ result }) => (result.case === "dispatch" ? [result.value] : []));
}

function checkWorkset(snapshot: DispatchWorkset, sessionId: string): void {
  if (snapshot.sessionId !== sessionId) throw new Error("Dispatcher returned another Session's workset");
  const ids = new Set<string>();
  // Older Dispatchers omit both bounds. Re-evaluate on each replacement, including lease renewals.
  const activeLimit = snapshot.activeLimit ?? 1024;
  const recentLimit = snapshot.recentPerCategoryLimit ?? 20;
  const groups = [
    {
      rows: snapshot.active,
      limit: activeLimit,
      states: [DeliveryState.QUEUED_IN_DISPATCHER, DeliveryState.DELIVERING_TO_RUNNER],
    },
    { rows: snapshot.recentIssues, limit: recentLimit, states: [DeliveryState.FAILED, DeliveryState.UNKNOWN] },
    {
      rows: snapshot.recentAdmittedOrCancelled,
      limit: recentLimit,
      states: [DeliveryState.RUNNER_ADMITTED, DeliveryState.CANCELLED_IN_DISPATCHER],
    },
  ];
  for (const { rows, limit, states } of groups) {
    if (limit <= 0 || rows.length > limit) throw new Error("Dispatcher workset exceeded its limit");
    for (const item of rows) {
      if (!item.commandId || ids.has(item.commandId) || !states.includes(item.state)) {
        throw new Error("Dispatcher returned an invalid workset item");
      }
      ids.add(item.commandId);
    }
  }
}

export function watchDispatchWorkset(sessionId: string, publish: (view: WorksetView) => void): () => void {
  let token = "";
  let view = EMPTY_WORKSET;
  let connectionScope: AbortController | undefined;
  let renewal: number | undefined;
  const update = (next: WorksetView) => {
    view = next;
    publish(view);
  };
  const stop = followConnect(
    (options) =>
      sessionDispatcherClient.watchDispatches(
        { worksetSessionId: sessionId, resumeToken: token, acceptDispatchLimits: true },
        options
      ),
    {
      initialFrameTimeoutMs: INITIAL_WORKSET_TIMEOUT_MS,
      onFrame: (frame) => {
        if (!frame.resumeToken) throw new Error("Dispatcher omitted the watch checkpoint");
        if (frame.frame.case !== "workset") throw new Error("Dispatcher omitted the Session workset");
        checkWorkset(frame.frame.value, sessionId);
        token = frame.resumeToken;
        window.clearTimeout(renewal);
        connectionScope ??= new AbortController();
        update({ ...view, snapshot: frame.frame.value, connection: connectionScope.signal, stale: false });
      },
      onConnection: (connection) => {
        update({ ...view, stream: connection });
        if (connection.phase !== "reconnecting") return;
        connectionScope?.abort();
        connectionScope = undefined;
        window.clearTimeout(renewal);
        if (connection.lastError !== null) {
          update({ ...view, stale: true });
        } else {
          renewal = window.setTimeout(() => update({ ...view, stale: true }), LEASE_RENEWAL_GRACE_MS);
        }
      },
      onError: (reason) => {
        if (!(reason instanceof ConnectError) || reason.code !== Code.OutOfRange) return;
        connectionScope?.abort();
        connectionScope = undefined;
        token = "";
        update({ ...view, stale: true, coverageLost: true });
      },
    }
  );
  return () => {
    connectionScope?.abort();
    stop();
    window.clearTimeout(renewal);
  };
}

export type ReasonLookup = { reason: string } | { error: string };

export function readFullDispatchReason(
  readReceipts: ReadDispatchReceipts,
  item: DispatchWorksetItem,
  publish: (result: ReasonLookup) => void
): () => void {
  const controller = new AbortController();
  void readSelectedDispatchReceipts(readReceipts, [item.commandId], controller.signal).then(
    ([row]) => {
      if (controller.signal.aborted) return;
      const sameUpdate =
        item.updatedAt?.seconds === row?.updatedAt?.seconds && item.updatedAt?.nanos === row?.updatedAt?.nanos;
      const sameVersion = item.receiptVersion === undefined || item.receiptVersion === row?.receiptVersion;
      if (
        row &&
        sameVersion &&
        row.state === item.state &&
        row.operation === item.operation &&
        sameUpdate &&
        row.reason?.startsWith(item.reason ?? "")
      ) {
        publish({ reason: row.reason });
      } else {
        publish({ error: "Dispatcher could not return the original reason." });
      }
    },
    (error: unknown) => {
      if (!controller.signal.aborted) publish({ error: displayableError(error) });
    }
  );
  return () => controller.abort();
}
