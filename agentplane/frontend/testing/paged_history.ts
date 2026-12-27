import { create, type MessageInitShape } from "@bufbuild/protobuf";
import {
  EventKind,
  FollowSessionResponseSchema,
  ListSessionTurnsResponseSchema,
  ReadSessionEventsResponseSchema,
} from "../../history_service/api/history_service_pb";
import { type EventSchema, ItemKind, TurnStatus } from "../../proto/event_pb";
import { type EventEntry, EventEntrySchema } from "../../proto/event_log_pb";
import type { HistoryReads } from "../sessions/history_sync/window";

export const PAGED_TURN = "paged-newest-turn";

type Observation = NonNullable<MessageInitShape<typeof EventSchema>["observation"]>;

/** Two turns of stored messages. The browser decides where to open and when to read back. */
export function pagedHistory(
  earlier: string[],
  latest: string[]
): {
  reads: HistoryReads;
  hold: (held: boolean) => void;
} {
  const entries: EventEntry[] = [];
  function append(observation: Observation): bigint {
    const cursor = BigInt(entries.length + 1);
    entries.push(create(EventEntrySchema, { cursor, event: { observation } }));
    return cursor;
  }
  function turn(turnId: string, messages: string[], finished: boolean) {
    const firstCursor = append({ case: "turnStarted", value: { turnId } });
    for (const text of messages) {
      const itemId = `message-${entries.length + 1}`;
      append({ case: "itemStarted", value: { itemId, kind: ItemKind.ASSISTANT_TEXT } });
      append({ case: "itemCompleted", value: { itemId, outcome: { case: "text", value: text } } });
    }
    const status = finished ? TurnStatus.COMPLETED : TurnStatus.UNSPECIFIED;
    const completedCursor = finished ? append({ case: "turnCompleted", value: { turnId, status } }) : undefined;
    const count = BigInt(messages.length);
    return {
      turnId,
      firstCursor,
      completedCursor,
      status,
      counts: [
        { kind: EventKind.ITEM_STARTED, count },
        { kind: EventKind.ITEM_COMPLETED, count },
        { kind: EventKind.TURN_STARTED, count: 1n },
        ...(finished ? [{ kind: EventKind.TURN_COMPLETED, count: 1n }] : []),
      ],
    };
  }
  const olderTurn = turn("paged-earlier-turn", earlier, true);
  const latestTurn = turn(PAGED_TURN, latest, false);
  const throughCursor = BigInt(entries.length);
  const listing = create(ListSessionTurnsResponseSchema, { turns: [latestTurn, olderTurn], throughCursor });

  let gate: Promise<void> | undefined;
  let release: (() => void) | undefined;

  const reads: HistoryReads = {
    listSessionTurns: () => Promise.resolve({ listing, cacheAccount: null }),
    followSession(request, handlers) {
      const start = request().start;
      if (start?.case !== "afterCursor") throw new Error("the fixture follows from a cursor");
      handlers.onConnection({ phase: "live", since: Date.now() });
      const following = entries.filter((entry) => entry.cursor > start.value);
      void handlers.onFrame(
        create(FollowSessionResponseSchema, {
          frame: { case: "entries", value: { entries: following } },
          throughCursor,
        })
      );
      void handlers.onFrame(
        create(FollowSessionResponseSchema, { frame: { case: "caughtUp", value: {} }, throughCursor })
      );
      return () => {};
    },
    async readSessionEvents({ select, limit }, signal) {
      if ((select?.case !== "beforeCursor" && select?.case !== "afterCursor") || limit === undefined || limit < 1)
        throw new Error("the fixture only reads limited cursor pages");
      await gate;
      signal.throwIfAborted();
      const selected =
        select.case === "beforeCursor"
          ? entries.filter((entry) => entry.cursor < select.value).slice(-limit)
          : entries.filter((entry) => entry.cursor > select.value).slice(0, limit);
      return create(ReadSessionEventsResponseSchema, { lastCursor: throughCursor, entries: selected });
    },
    readEventBodies: () => {
      throw new Error("the fixture sends whole message bodies");
    },
  };
  return {
    reads,
    hold(held) {
      if (held === (gate !== undefined)) return;
      if (held) {
        gate = new Promise((resolve) => {
          release = resolve;
        });
      } else {
        release?.();
        gate = undefined;
        release = undefined;
      }
    },
  };
}
