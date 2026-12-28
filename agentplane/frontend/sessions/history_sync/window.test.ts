// @vitest-environment happy-dom

import { create, toBinary, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it, vi } from "vitest";

import {
  BodyField,
  EventKind,
  FollowSessionResponseSchema,
  ListSessionTurnsResponseSchema,
  ReadEventBodiesResponseSchema,
  ReadSessionEventsResponseSchema,
  type FollowSessionRequestSchema,
  type FollowSessionResponse,
  type ReadEventBodiesRequestSchema,
  type ReadEventBodiesResponse,
  type ReadSessionEventsRequestSchema,
  type ReadSessionEventsResponse,
  type SessionViewEntity,
  type SessionViewPayloadReference,
} from "../../../history_service/api/history_service_pb";
import { type EventSchema, ItemKind } from "../../../proto/event_pb";
import { type EventEntry, EventEntrySchema } from "../../../proto/event_log_pb";
import type { FrameHandlers } from "../../transport/stream_reader";
import type { SavedEvents } from "./cache";
import { HistoryWindow, opening, type HistoryReads, type Opening } from "./window";

type Observation = NonNullable<MessageInitShape<typeof EventSchema>["observation"]>;
type ReadRequest = MessageInitShape<typeof ReadSessionEventsRequestSchema>;
type FollowRequest = MessageInitShape<typeof FollowSessionRequestSchema>;

function observed(cursor: number, observation: Observation): EventEntry {
  return create(EventEntrySchema, { cursor: BigInt(cursor), event: { observation } });
}

const started = (cursor: number, itemId: string, kind = ItemKind.ASSISTANT_TEXT) =>
  observed(cursor, { case: "itemStarted", value: { itemId, kind } });
const delta = (cursor: number, itemId: string, text: string) =>
  observed(cursor, { case: "textDelta", value: { itemId, text } });
const completed = (cursor: number, itemId: string, text: string) =>
  observed(cursor, { case: "itemCompleted", value: { itemId, outcome: { case: "text", value: text } } });
const textCut = (cursor: number, keptBytes: number, fullBytes: number) => ({
  cursor: BigInt(cursor),
  field: BodyField.TEXT,
  keptBytes: BigInt(keptBytes),
  fullBytes: BigInt(fullBytes),
});

interface Stream {
  request: () => FollowRequest;
  handlers: FrameHandlers<FollowSessionResponse>;
  stopped: boolean;
}

/** History behind a window: pages and bodies answer from the test's handlers; streams wait for frames. */
class FakeHistory implements HistoryReads {
  readonly reads: ReadRequest[] = [];
  readonly bodyReads: MessageInitShape<typeof ReadEventBodiesRequestSchema>[] = [];
  readonly streams: Stream[] = [];
  page: (request: ReadRequest) => MessageInitShape<typeof ReadSessionEventsResponseSchema> = () => ({});
  bodies: (request: MessageInitShape<typeof ReadEventBodiesRequestSchema>) => Promise<ReadEventBodiesResponse> = () =>
    Promise.resolve(create(ReadEventBodiesResponseSchema));

  listSessionTurns(): ReturnType<HistoryReads["listSessionTurns"]> {
    throw new Error("a window does not list turns");
  }

  readSessionEvents(request: ReadRequest, _signal: AbortSignal): Promise<ReadSessionEventsResponse> {
    this.reads.push(request);
    return Promise.resolve(create(ReadSessionEventsResponseSchema, this.page(request)));
  }

  readEventBodies(
    request: MessageInitShape<typeof ReadEventBodiesRequestSchema>,
    _signal: AbortSignal
  ): Promise<ReadEventBodiesResponse> {
    this.bodyReads.push(request);
    return this.bodies(request);
  }

  followSession(request: () => FollowRequest, handlers: FrameHandlers<FollowSessionResponse>): () => void {
    const stream: Stream = { request, handlers, stopped: false };
    this.streams.push(stream);
    handlers.onConnection({ phase: "live", since: 0 });
    return () => {
      stream.stopped = true;
    };
  }

  get stream(): Stream {
    const stream = this.streams.at(-1);
    if (stream === undefined || stream.stopped) throw new Error("no open stream");
    return stream;
  }

  send(frame: MessageInitShape<typeof FollowSessionResponseSchema>): void {
    void this.stream.handlers.onFrame(create(FollowSessionResponseSchema, frame));
  }

  entries(through: number, entries: EventEntry[], cuts: ReturnType<typeof textCut>[] = []): void {
    this.send({ frame: { case: "entries", value: { entries, cuts } }, throughCursor: BigInt(through) });
  }

  caughtUp(through: number): void {
    this.send({ frame: { case: "caughtUp", value: {} }, throughCursor: BigInt(through) });
  }
}

function untilCancelled(_request: unknown, signal: AbortSignal): Promise<never> {
  return new Promise((_, reject) => {
    signal.addEventListener("abort", () => reject(signal.reason), { once: true });
  });
}

function open(start: Opening = { case: "follow", afterCursor: 0n }): { history: FakeHistory; view: HistoryWindow } {
  const history = new FakeHistory();
  return { history, view: new HistoryWindow("test-session", history, null, start) };
}

function shown(view: HistoryWindow): string[] {
  return view.getState().rows.map((row) => `${row.entity.case}/${row.entityId}`);
}

function textOf(view: HistoryWindow, itemId: string): SessionViewPayloadReference {
  const row = view.getState().held.find((entity) => entity.entity.case === "item" && entity.entityId === itemId);
  const reference = row?.entity.case === "item" ? row.entity.value.textRef : undefined;
  if (reference === undefined) throw new Error(`no text of ${itemId}`);
  return reference;
}

function turn(firstCursor: number, counts: [EventKind, number][], completedCursor?: number) {
  return {
    turnId: `test-turn-${firstCursor}`,
    firstCursor: BigInt(firstCursor),
    completedCursor: completedCursor === undefined ? undefined : BigInt(completedCursor),
    counts: counts.map(([kind, count]) => ({ kind, count: BigInt(count) })),
  };
}

const SAVED: SavedEvents = { entries: [], cuts: [], start: "1", through: "100", olderAvailable: false };

describe("opening", () => {
  it.each<{ name: string; turns: ReturnType<typeof turn>[]; saved: SavedEvents | null; expected: Opening }>([
    {
      name: "a Session without turns opens whole",
      turns: [],
      saved: null,
      expected: { case: "follow", afterCursor: 0n },
    },
    {
      name: "a window opens with the completion of the turn before the ones filling a screen",
      turns: [turn(300, [[EventKind.ITEM_STARTED, 50]]), turn(200, [[EventKind.ITEM_STARTED, 50]]), turn(100, [], 180)],
      saved: null,
      expected: { case: "follow", afterCursor: 179n },
    },
    {
      name: "a window after a turn that never ended opens at the oldest turn filling a screen",
      turns: [turn(300, [[EventKind.ITEM_STARTED, 50]]), turn(200, [[EventKind.ITEM_STARTED, 50]]), turn(100, [])],
      saved: null,
      expected: { case: "follow", afterCursor: 199n },
    },
    {
      name: "every turn of a Session too short to fill a screen opens whole",
      turns: [turn(300, [[EventKind.ITEM_STARTED, 10]]), turn(200, [[EventKind.ITEM_STARTED, 10]], 290)],
      saved: null,
      expected: { case: "follow", afterCursor: 0n },
    },
    {
      name: "a listing at its limit leaves the turns before it a page away",
      turns: Array.from({ length: 20 }, (_, index) => turn(2000 - 10 * index, [[EventKind.ITEM_STARTED, 1]])),
      saved: null,
      expected: { case: "follow", afterCursor: 1809n },
    },
    {
      name: "a newest turn too long to show whole opens at its end",
      turns: [
        turn(10, [
          [EventKind.ITEM_STARTED, 600],
          [EventKind.ITEM_COMPLETED, 600],
        ]),
      ],
      saved: null,
      expected: { case: "tail", through: 2000n },
    },
    {
      name: "saved Events a few turns behind follow on",
      turns: [turn(150, [[EventKind.ITEM_STARTED, 10]]), turn(50, [])],
      saved: SAVED,
      expected: { case: "resume", saved: SAVED, tail: 2000n },
    },
    {
      name: "saved Events older than every listed turn show while checking the tail",
      turns: [turn(150, [[EventKind.ITEM_STARTED, 10]])],
      saved: SAVED,
      expected: { case: "resume", saved: SAVED, tail: 2000n },
    },
  ])("$name", ({ turns, saved, expected }) => {
    expect(opening(create(ListSessionTurnsResponseSchema, { turns, throughCursor: 2000n }), saved)).toEqual(expected);
  });
});

it("shows its rows once it has caught up", () => {
  const { history, view } = open();
  history.entries(2, [started(1, "test-answer"), completed(2, "test-answer", "Test answer")]);
  expect(view.getState()).toMatchObject({ rows: [], shown: false });
  history.caughtUp(3);
  expect(view.getState()).toMatchObject({ shown: true, caughtUp: true });
  expect(shown(view)).toEqual(["item/test-answer", "viewState/current"]);
  expect(view.payload(textOf(view, "test-answer")).body).toBe("Test answer");
});

it("follows on from where the last connection reached", () => {
  const { history } = open({ case: "follow", afterCursor: 4n });
  expect(history.stream.request().start).toEqual({ case: "afterCursor", value: 4n });
  history.entries(9, [started(7, "test-answer")]);
  expect(history.stream.request().start).toEqual({ case: "afterCursor", value: 9n });
});

it("shows what its entries changed, but not what only the context before it made", () => {
  const { history, view } = open({ case: "follow", afterCursor: 10n });
  history.send({
    frame: {
      case: "context",
      value: {
        entries: [
          observed(3, { case: "turnStarted", value: { turnId: "test-turn" } }),
          started(4, "test-continued"),
          started(5, "test-finished"),
        ],
      },
    },
  });
  history.entries(11, [completed(11, "test-continued", "Test continued")]);
  history.caughtUp(11);
  expect(shown(view)).toEqual(["item/test-continued", "viewState/current"]);
});

it("reads the rest of a cut completion a view wants", async () => {
  const { history, view } = open();
  history.entries(2, [started(1, "test-answer"), completed(2, "test-answer", "Test")], [textCut(2, 4, 11)]);
  history.caughtUp(2);
  expect(view.payload(textOf(view, "test-answer")).body).toBe("Test");
  history.bodies = () =>
    Promise.resolve(
      create(ReadEventBodiesResponseSchema, {
        bodies: [{ cursor: 2n, field: BodyField.TEXT, offset: 4n, text: " answer", fullBytes: 11n }],
      })
    );
  view.want(textOf(view, "test-answer"));
  await vi.waitFor(() => expect(view.payload(textOf(view, "test-answer")).body).toBe("Test answer"));
  expect(history.bodyReads.map((request) => request.reads)).toEqual([
    [{ cursor: 2n, field: BodyField.TEXT, from: { case: "offset", value: 4n } }],
  ]);
});

it("reports a failed body read until it reads it again", async () => {
  const { history, view } = open();
  history.entries(2, [started(1, "test-answer"), completed(2, "test-answer", "Test")], [textCut(2, 4, 11)]);
  history.caughtUp(2);
  history.bodies = () => Promise.reject(new Error("test body read failed"));
  view.want(textOf(view, "test-answer"));
  await vi.waitFor(() => expect(view.payload(textOf(view, "test-answer")).error).toBe("test body read failed"));
  history.bodies = () =>
    Promise.resolve(
      create(ReadEventBodiesResponseSchema, {
        bodies: [{ cursor: 2n, field: BodyField.TEXT, offset: 4n, text: " answer", fullBytes: 11n }],
      })
    );
  view.retryBody(textOf(view, "test-answer"));
  await vi.waitFor(() =>
    expect(view.payload(textOf(view, "test-answer"))).toEqual({ body: "Test answer", error: null })
  );
});

it("follows a running item whole once a view wants its cut deltas", () => {
  const { history, view } = open();
  history.entries(
    2,
    [started(1, "test-reasoning", ItemKind.REASONING), delta(2, "test-reasoning", "Thin")],
    [textCut(2, 4, 8)]
  );
  history.caughtUp(2);
  const first = history.stream;
  view.want(textOf(view, "test-reasoning"));
  expect(first.stopped).toBe(true);
  expect(history.stream.request()).toMatchObject({
    start: { case: "afterCursor", value: 2n },
    view: { followItems: [{ itemId: "test-reasoning", heldThroughCursor: 1n }] },
  });
  history.send({ frame: { case: "context", value: { entries: [delta(2, "test-reasoning", "Thinking")] } } });
  expect(view.payload(textOf(view, "test-reasoning"))).toEqual({ body: "Thinking", error: null });
  expect(view.getState().connection.phase).toBe("live");
});

it("reads back a page at a time, and the earlier entries of an item a page continues", async () => {
  const { history, view } = open({ case: "follow", afterCursor: 100n });
  history.caughtUp(100);
  history.page = (request) =>
    request.select?.case === "beforeCursor"
      ? {
          entries: [delta(60, "test-long", " answer"), completed(61, "test-long", "Test long answer")],
          context: { entries: [started(50, "test-long")] },
        }
      : {
          entries: [started(50, "test-long"), delta(55, "test-long", "Test long"), delta(60, "test-long", " answer")],
        };
  view.loadOlder();
  await vi.waitFor(() => expect(view.getState().loadingOlderSince).toBeNull());
  expect(history.reads.map((request) => request.select)).toEqual([
    { case: "beforeCursor", value: 101n },
    { case: "items", value: { itemIds: ["test-long"], afterCursor: 0n } },
  ]);
  expect(view.getState().olderAvailable).toBe(false);
  expect(shown(view)).toEqual(["item/test-long", "viewState/current"]);
  expect(view.payload(textOf(view, "test-long")).body).toBe("Test long answer");
});

it("reads the commands it does not hold, however old", async () => {
  const { history, view } = open({ case: "follow", afterCursor: 100n });
  history.caughtUp(100);
  history.page = () => ({
    entries: [
      observed(5, {
        case: "commandAdmitted",
        value: { command: { commandId: "test-command", operation: { case: "submitInput", value: { text: "Test" } } } },
      }),
    ],
  });
  view.selectCommands(["test-command"]);
  await vi.waitFor(() =>
    expect(view.getState().held.map((row: SessionViewEntity) => `${row.entity.case}/${row.entityId}`)).toContain(
      "command/test-command"
    )
  );
  view.selectCommands(["test-command"]);
  expect(history.reads.map((request) => request.select)).toEqual([
    { case: "commands", value: { commandIds: ["test-command"], afterCursor: 0n } },
  ]);
});

it.each(["before", "after"])("recovers a command read cancelled %s resuming the Session", async (when) => {
  const { history, view } = open();
  const read = vi.spyOn(history, "readSessionEvents").mockImplementationOnce(untilCancelled);
  history.page = () => ({
    entries: [
      observed(1, {
        case: "commandAdmitted",
        value: { command: { commandId: "older", operation: { case: "submitInput", value: { text: "Test" } } } },
      }),
    ],
  });
  view.selectCommands(["older"]);
  view.suspend();
  if (when === "before") await vi.waitUntil(() => read.mock.settledResults[0]?.type === "rejected");
  view.resume();
  view.selectCommands(["older"]);
  await vi.waitFor(() => expect(view.getState().held.some((row) => row.entityId === "older")).toBe(true));
  expect(view.getState().error).toBeNull();
  expect(read).toHaveBeenCalledTimes(2);
});

it("retries every failed command read and drops recovered reads from the next retry", async () => {
  const { history, view } = open();
  const failing = new Set(["first", "second"]);
  history.page = ({ select }) => {
    if (select?.case !== "commands") throw new Error("expected command read");
    const id = select.value.commandIds?.[0];
    if (id && failing.has(id)) throw new Error("failed " + id);
    return {};
  };
  view.selectCommands(["first"]);
  view.selectCommands(["second"]);
  await vi.waitFor(() => expect(view.getState().error).toBe("failed second"));

  failing.delete("second");
  view.retry();
  await vi.waitFor(() => expect(view.getState().error).toBe("failed first"));
  failing.clear();
  view.retry();
  expect(history.reads.map(({ select }) => select?.case === "commands" && select.value.commandIds)).toEqual([
    ["first"],
    ["second"],
    ["first"],
    ["second"],
    ["first"],
  ]);
  expect(view.getState().error).toBeNull();
});

it("drops what History removes", () => {
  const { history, view } = open();
  history.entries(2, [started(1, "test-answer"), observed(2, { case: "harnessStarted", value: {} })]);
  history.caughtUp(2);
  history.send({ frame: { case: "removed", value: { first: 2n, last: 2n } }, throughCursor: 2n });
  expect(shown(view)).toEqual(["item/test-answer", "viewState/current"]);
});

it("opens the next stream at once when History asks it to reconnect", async () => {
  const { history } = open();
  history.caughtUp(5);
  const first = history.stream;
  history.send({ frame: { case: "reconnectRequired", value: {} }, throughCursor: 5n });
  await vi.waitFor(() => expect(first.stopped).toBe(true));
  expect(history.stream.request().start).toEqual({ case: "afterCursor", value: 5n });
});

it.each<{ name: string; start: Opening }>([
  { name: "a window followed from a cursor", start: { case: "follow", afterCursor: 4n } },
  { name: "a window opened at the tail", start: { case: "tail", through: 9n } },
  { name: "a window from saved Events, which may no longer match History", start: { case: "resume", saved: SAVED } },
])("$name asks for the whole window until a stream of its own has caught up", async ({ start }) => {
  const { history } = open(start);
  await vi.waitFor(() => expect(history.streams).toHaveLength(1));
  expect(history.stream.request().windowHeld).toBe(false);
  history.send({ frame: { case: "context", value: { entries: [started(3, "test-continued")] } } });
  // A connection lost before catching up may not have brought all of the window.
  expect(history.stream.request().windowHeld).toBe(false);
  history.caughtUp(100);
  expect(history.stream.request()).toMatchObject({ start: { case: "afterCursor", value: 100n }, windowHeld: true });
});

it.each(["before", "after"])("restores the initial page when cancellation arrives %s resume", async (when) => {
  const history = new FakeHistory();
  const page = vi.spyOn(history, "readSessionEvents").mockImplementationOnce(untilCancelled);
  history.page = () => ({ entries: [started(8, "answer"), completed(9, "answer", "Recent answer")] });
  const view = new HistoryWindow("test-session", history, null, { case: "tail", through: 9n });
  view.suspend();
  if (when === "before") await vi.waitUntil(() => page.mock.settledResults[0]?.type === "rejected");
  view.resume();
  await vi.waitFor(() => expect(history.streams).toHaveLength(1));
  history.caughtUp(9);
  expect(shown(view)).toContain("item/answer");
  expect(view.getState().error).toBeNull();
  expect(history.stream.request().start).toEqual({ case: "afterCursor", value: 9n });
});

it("resumes the initial page independently of a failed command lookup", async () => {
  const history = new FakeHistory();
  vi.spyOn(history, "readSessionEvents").mockImplementationOnce(untilCancelled);
  history.page = ({ select }) => {
    if (select?.case === "commands") throw new Error("command unavailable");
    return { entries: [started(9, "answer")] };
  };
  const view = new HistoryWindow("test-session", history, null, { case: "tail", through: 9n });
  view.selectCommands(["older"]);
  await vi.waitFor(() => expect(view.getState().error).toBe("command unavailable"));
  view.suspend();
  view.resume();
  await vi.waitFor(() => expect(history.streams).toHaveLength(1));
  history.caughtUp(9);
  expect(shown(view)).toContain("item/answer");
  expect(view.getState().error).toBe("command unavailable");
});

it("pauses interrupted body downloads until the reader returns", async () => {
  vi.useFakeTimers();
  const { history, view } = open();
  try {
    history.entries(2, [started(1, "answer"), completed(2, "answer", "Test")], [textCut(2, 4, 11)]);
    history.caughtUp(2);
    const body = vi.spyOn(history, "readEventBodies").mockImplementationOnce(untilCancelled);
    history.bodies = async () =>
      create(ReadEventBodiesResponseSchema, {
        bodies: [{ cursor: 2n, field: BodyField.TEXT, offset: 4n, text: " answer", fullBytes: 11n }],
      });
    const ref = textOf(view, "answer");
    view.want(ref);
    await vi.advanceTimersByTimeAsync(0);
    expect(body).toHaveBeenCalledTimes(1);
    view.suspend();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(body).toHaveBeenCalledTimes(1);
    expect(view.payload(ref)).toEqual({ body: "Test", error: null });
    view.resume();
    await vi.advanceTimersByTimeAsync(0);
    expect(view.payload(ref)).toEqual({ body: "Test answer", error: null });
    expect(body).toHaveBeenCalledTimes(2);
  } finally {
    view.close();
    vi.useRealTimers();
  }
});

it("keeps holding its window across a suspension", () => {
  const { history, view } = open();
  history.caughtUp(5);
  view.suspend();
  view.resume();
  expect(history.stream.request()).toMatchObject({ start: { case: "afterCursor", value: 5n }, windowHeld: true });
});

it("folds saved Events at once, then follows on from where they end", () => {
  const { history, view } = open({
    case: "resume",
    saved: {
      entries: [started(1, "test-answer"), completed(2, "test-answer", "Test answer")].map((entry) =>
        toBinary(EventEntrySchema, entry)
      ),
      cuts: [],
      start: "1",
      through: "2",
      olderAvailable: false,
    },
  });
  expect(view.getState()).toMatchObject({ shown: true, caughtUp: false });
  expect(shown(view)).toEqual(["item/test-answer", "viewState/current"]);
  expect(history.stream.request().start).toEqual({ case: "afterCursor", value: 2n });
});

// Rows read before a window catches up are not current, whatever its stream: the wait runs from when it opened or resumed.
it("stands as connecting until it catches up, from when it opened or last resumed", () => {
  vi.useFakeTimers({ now: 1_000 });
  try {
    const { history, view } = open();
    expect(view.getState().connection).toEqual({ phase: "connecting", since: 1_000 });
    history.caughtUp(0);
    expect(view.getState().connection).toEqual({ phase: "live", since: 0 });
    view.suspend();
    vi.setSystemTime(5_000);
    view.resume();
    expect(view.getState().connection).toEqual({ phase: "connecting", since: 5_000 });
    history.caughtUp(0);
    expect(view.getState().connection.phase).toBe("live");
  } finally {
    vi.useRealTimers();
  }
});

function returning(gap: number) {
  const { history, view } = open();
  history.entries(2, [started(1, "original"), completed(2, "original", "Before leaving")]);
  history.caughtUp(2);
  view.suspend();
  vi.spyOn(history, "listSessionTurns").mockResolvedValue({
    listing: create(ListSessionTurnsResponseSchema, { throughCursor: BigInt(2 + gap) }),
    cacheAccount: null,
  });
  history.page = () => ({ entries: Array.from({ length: 300 }, (_, i) => started(gap - 297 + i, "recent-" + i)) });
  view.resume(true);
  return { view, history };
}

it("keeps a short absence incremental", async () => {
  const { history, view } = returning(300);
  await vi.waitFor(() => expect(history.streams).toHaveLength(2));
  expect(history.reads).toEqual([]);
  expect(history.stream.request().start).toEqual({ case: "afterCursor", value: 2n });
  expect(shown(view)).toContain("item/original");
});

it("returns to a bounded tail, previews the old range, and joins only after reading the gap", async () => {
  const { history, view } = returning(500);
  expect(shown(view)).toContain("item/original");
  await vi.waitFor(() => expect(history.streams).toHaveLength(2));
  expect(history.stream.request().start).toEqual({ case: "afterCursor", value: 502n });
  expect(shown(view)).not.toContain("item/original");
  view.togglePrevious();
  expect(view.previousRows?.some((r) => r.entityId === "original")).toBe(true);
  view.togglePrevious();
  history.page = () => ({ entries: [started(3, "middle")] });
  view.loadOlder();
  await vi.waitFor(() => expect(shown(view)).toContain("item/middle"));
  expect(shown(view)).toContain("item/original");
  expect(view.hasPrevious).toBe(false);
});

it("keeps a reader who scrolls during the return on the original range", async () => {
  const { history, view } = returning(50000);
  await Promise.resolve();
  view.position.anchor = { box: { kind: "row", entity: "original" }, offset: 0, inset: 0, targetKey: null };
  await vi.waitFor(() => expect(history.streams).toHaveLength(2));
  expect(history.stream.request().start).toEqual({ case: "afterCursor", value: 2n });
  expect(shown(view)).toContain("item/original");
});

it("keeps disjoint ranges across a reload and forgets cleaned-up snapshots", () => {
  const range = (n: number, id: string) => ({
    start: String(n),
    through: String(n + 1),
    olderAvailable: n > 1,
    cuts: [],
    entries: [started(n, id), completed(n + 1, id, id)].map((e) => toBinary(EventEntrySchema, e)),
  });
  const { view, history } = open({ case: "resume", saved: { ...range(501, "latest"), earlier: [range(1, "before")] } });
  expect(history.stream.request().start).toEqual({ case: "afterCursor", value: 502n });
  expect(shown(view)).not.toContain("item/before");
  view.togglePrevious();
  expect(view.previousRows?.some((r) => r.entityId === "before")).toBe(true);
  history.send({ frame: { case: "removed", value: { first: 1n, last: 2n } }, throughCursor: 502n });
  expect(view.hasPrevious).toBe(false);
  expect(view.previousRows).toBeNull();
  expect(shown(view)).toContain("item/latest");
});

it("reads forward only through the gap while live updates keep arriving", async () => {
  const { history, view } = returning(1000);
  await vi.waitFor(() => expect(history.streams).toHaveLength(2));
  history.caughtUp(1002);
  view.togglePrevious();
  history.page = () => ({ entries: Array.from({ length: 300 }, (_, i) => started(i + 3, "gap-" + i)) });
  view.loadNewer();
  view.loadNewer();
  await vi.waitFor(() => expect(view.newerSince).toBeNull());
  expect(history.reads).toHaveLength(2);
  expect(history.reads[1].select).toEqual({ case: "afterCursor", value: 2n });
  expect(view.previousRows?.some((row) => row.entityId === "gap-299")).toBe(true);
  history.entries(1003, [started(1003, "live")]);
  expect(view.previousRows?.some((row) => row.entityId === "live")).toBe(false);
  history.page = () => ({ entries: [started(650, "filtered"), started(703, "recent-0")] });
  view.loadNewer();
  await vi.waitFor(() => expect(view.newerSince).toBeNull());
  expect(history.reads[2].select).toEqual({ case: "afterCursor", value: 302n });
  expect(view.leftAt).toBe(2n);
  expect(view.hasPrevious).toBe(false);
  expect(shown(view)).toEqual(expect.arrayContaining(["item/original", "item/filtered", "item/recent-0", "item/live"]));
  expect(shown(view).filter((row) => row === "item/recent-0")).toHaveLength(1);
});

it("can retry a forward read or leave its failure behind", async () => {
  const { history, view } = returning(500);
  await vi.waitFor(() => expect(history.streams).toHaveLength(2));
  view.togglePrevious();
  const read = vi.spyOn(history, "readSessionEvents").mockRejectedValue(new Error("offline"));
  view.loadNewer();
  await vi.waitFor(() => expect(view.getState().error).toContain("offline"));
  view.retry();
  await vi.waitFor(() => expect(view.getState().error).toContain("offline"));
  expect(read).toHaveBeenCalledTimes(2);
  view.togglePrevious();
  expect(view.getState().error).toBeNull();
});

it("ignores a page that arrives after jumping back to latest", async () => {
  const { history, view } = returning(500);
  await vi.waitFor(() => expect(history.streams).toHaveLength(2));
  view.togglePrevious();
  history.page = () => ({ entries: [started(3, "late")] });
  view.loadNewer();
  view.togglePrevious();
  await vi.waitFor(() => expect(view.newerSince).toBeNull());
  expect(view.leftAt).toBeUndefined();
  expect(view.hasPrevious).toBe(true);
  expect(shown(view)).not.toContain("item/late");
});

it("expands a cut completion in the earlier range without inserting it in the live range", async () => {
  const { history, view } = open();
  history.entries(2, [started(1, "before"), completed(2, "before", "Test")], [textCut(2, 4, 11)]);
  history.caughtUp(2);
  const ref = textOf(view, "before");
  view.suspend();
  vi.spyOn(history, "listSessionTurns").mockResolvedValue({
    listing: create(ListSessionTurnsResponseSchema, { throughCursor: 502n }),
    cacheAccount: null,
  });
  history.page = () => ({ entries: Array.from({ length: 300 }, (_, i) => started(203 + i, "recent-" + i)) });
  view.resume(true);
  await vi.waitFor(() => expect(view.hasPrevious).toBe(true));
  view.togglePrevious();
  history.bodies = () =>
    Promise.resolve(
      create(ReadEventBodiesResponseSchema, {
        bodies: [{ cursor: 2n, field: BodyField.TEXT, offset: 4n, text: " answer", fullBytes: 11n }],
      })
    );
  view.want(ref);
  await vi.waitFor(() => expect(view.payload(ref).body).toBe("Test answer"));
  expect(view.getState().held.some((row) => row.entityId === "before")).toBe(false);
});
