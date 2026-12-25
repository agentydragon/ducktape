import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  HistoryService,
  type ReadSessionObservationsRequest,
} from "../../../history_service/api/history/history_service_pb";
import { EventSchema, ItemKind } from "../../../proto/event_pb";
import { EventEntrySchema, type EventEntry } from "../../../proto/event_log_pb";
import { rpcRoute, type RpcRoute } from "./connect_fetch";
import {
  CONVERSATION_SOURCE,
  failedTurnEvent,
  fixtureStderr,
  interleavedInput,
  interruptedTurnEvent,
} from "./thread_rows";

// The drawer lists identities first and fetches the raw payload only on expansion.
// Derive both responses from the same sparse archive, in ascending cursor order.
function archivedEntry(cursor: bigint, event: MessageInitShape<typeof EventSchema>) {
  return create(EventEntrySchema, { cursor, origin: { sourceId: CONVERSATION_SOURCE, sequence: cursor }, event });
}

function assistantStart(cursor: bigint, itemId: string) {
  return archivedEntry(cursor, {
    observation: { case: "itemStarted", value: { itemId, kind: ItemKind.ASSISTANT_TEXT } },
  });
}

function eventKind({ event }: EventEntry) {
  const field = event?.observation.case;
  return field === undefined ? 0 : EventSchema.field[field].number;
}

// A sparse archive stands in for the retained journal. Return whole gaps intersecting
// the scanned window, even when a bound falls inside a gap.
function gaps(archive: EventEntry[], low: bigint, high: bigint) {
  if (low >= high) return [];
  return archive.flatMap(({ cursor }, i) => {
    const first = i === 0 ? 1n : archive[i - 1].cursor + 1n;
    const last = cursor - 1n;
    return first <= last && first <= high && last > low ? [{ first, last }] : [];
  });
}

function observationPage(archive: EventEntry[], { afterCursor, beforeCursor, limit }: ReadSessionObservationsRequest) {
  if (limit < 1 || limit > 200 || (afterCursor !== undefined && beforeCursor !== undefined)) {
    throw new ConnectError("invalid observation page", Code.InvalidArgument);
  }
  const lastCursor = archive.at(-1)!.cursor;
  let low = afterCursor ?? 0n;
  let high = beforeCursor === undefined ? lastCursor : beforeCursor - 1n;
  const matches = archive.filter(({ cursor }) => cursor > low && cursor <= high);
  const entries = afterCursor === undefined ? matches.slice(-limit) : matches.slice(0, limit);
  if (entries.length === limit) {
    if (afterCursor === undefined) low = entries[0].cursor - 1n;
    else high = entries.at(-1)!.cursor;
  }
  return {
    lastCursor,
    observations: entries.map((entry) => ({ cursor: entry.cursor, kind: eventKind(entry) })),
    settled: gaps(archive, low, high),
  };
}

export function historyArchive(): {
  routes: RpcRoute[];
  failedTurn(afterContent: boolean): void;
  interleavedEvents(): void;
  pendingCommands(): void;
} {
  const stderrEntry = archivedEntry(31n, fixtureStderr);
  let archive = [stderrEntry, assistantStart(34n, "m-2")];
  return {
    routes: [
      rpcRoute(HistoryService.method.readSessionObservations, (input) => observationPage(archive, input)),
      rpcRoute(HistoryService.method.readSessionEvents, ({ select, limit, kinds }) => {
        const lastCursor = archive.at(-1)!.cursor;
        if (select.case !== undefined && select.case !== "afterCursor")
          throw new ConnectError("the fake reads only after a cursor", Code.Unimplemented);
        const afterCursor = select.value ?? 0n;
        if (limit < 1 || limit > 1000 || afterCursor > lastCursor)
          throw new ConnectError("invalid history page", Code.InvalidArgument);
        const entries = archive
          .filter((entry) => entry.cursor > afterCursor && (!kinds.length || kinds.includes(eventKind(entry))))
          .slice(0, limit);
        const high = entries.length === limit ? entries.at(-1)!.cursor : lastCursor;
        return { lastCursor, entries, removed: gaps(archive, afterCursor, high) };
      }),
      rpcRoute(HistoryService.method.readEntityEvidence, ({ afterCursor }) => ({
        observations:
          archive.includes(stderrEntry) && afterCursor < stderrEntry.cursor
            ? [{ observationCursor: stderrEntry.cursor, hasNative: true }]
            : [],
      })),
      rpcRoute(HistoryService.method.readNativeFrames, ({ observationCursor, afterSequence }) => ({
        frames:
          archive.includes(stderrEntry) &&
          observationCursor === stderrEntry.cursor &&
          afterSequence < stderrEntry.cursor
            ? [{ sourceSequence: stderrEntry.cursor, entry: stderrEntry }]
            : [],
      })),
    ],
    failedTurn(afterContent: boolean): void {
      archive = [
        ...(afterContent ? [assistantStart(6n, "partial")] : []),
        archivedEntry(afterContent ? 8n : 6n, failedTurnEvent),
      ];
    },
    interleavedEvents(): void {
      archive = [
        assistantStart(8n, "before-input"),
        archivedEntry(10n, {
          observation: {
            case: "harnessUserMessageConfirmed",
            value: {
              harnessMessageId: "coalesced-message",
              originCommandIds: ["input-B", "input-C"],
              text: interleavedInput,
              turnId: "interleaved-turn",
            },
          },
        }),
        assistantStart(15n, "after-input"),
        archivedEntry(18n, interruptedTurnEvent),
      ];
    },
    pendingCommands(): void {
      archive = [
        archivedEntry(26n, {
          observation: {
            case: "commandAdmitted",
            value: {
              command: {
                commandId: "queued-submit",
                operation: { case: "submitInput", value: { text: "Continue past the failing test once it lands." } },
              },
            },
          },
        }),
        archivedEntry(27n, {
          observation: {
            case: "commandFailed",
            value: { commandId: "failed-submit", reason: "Runner could not start this turn." },
          },
        }),
        archivedEntry(28n, {
          observation: {
            case: "commandNoop",
            value: { commandId: "noop-submit", reason: "The harness was already stopping." },
          },
        }),
      ];
    },
  };
}
