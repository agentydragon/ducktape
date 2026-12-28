// @vitest-environment happy-dom
import { IDBFactory, IDBObjectStore } from "fake-indexeddb";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code } from "@connectrpc/connect";
import { afterEach, beforeEach, expect, it, type Mock, vi } from "vitest";

import { CommandSchema, type Command } from "../../../proto/command_pb";
import {
  DeliveryState,
  DispatchSchema,
  SessionDispatcherService,
  type Dispatch,
} from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { type ServedRpcWatch, stubRpcWatchFetch } from "../../testing/rpc_watch";
import { watchDispatches } from "./dispatch_watch";
import { watchDispatchWorkset, type WorksetView } from "./dispatch_workset";
import { LocalCommands } from "./local_commands";

const SESSION = "session-1";
const COMMAND_TARGET = { environmentUid: "20000000-0000-4000-8000-000000000001" };

let fetchMock: {
  fetch: Mock;
  served: ServedRpcWatch<typeof SessionDispatcherService.method.watchDispatches>[];
};
let stop: () => void = () => undefined;

beforeEach(() => {
  localStorage.clear();
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
  const watchFetch = stubRpcWatchFetch(SessionDispatcherService.method.watchDispatches);
  const fetch = vi.fn(watchFetch.fetch);
  vi.stubGlobal("fetch", fetch);
  fetchMock = { ...watchFetch, fetch };
});

afterEach(() => {
  stop();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

async function queued(store: LocalCommands, commandId: string): Promise<Command> {
  const command = create(CommandSchema, {
    commandId,
    operation: { case: "submitInput", value: { text: commandId } },
  });
  await store.remember(command);
  await store.acknowledgeDispatch(
    command,
    create(DispatchSchema, {
      commandId,
      sessionId: SESSION,
      ...COMMAND_TARGET,
      state: DeliveryState.QUEUED_IN_DISPATCHER,
    })
  );
  return command;
}

function stateOf(store: LocalCommands, commandId: string): Dispatch["state"] | undefined {
  return store.getSnapshot().commands.find((value) => value.command.commandId === commandId)?.dispatch?.state;
}

function dispatchFrame(
  commandId: string,
  state: DeliveryState,
  resumeToken: string,
  updatedAt = "2026-10-19T12:00:00Z"
) {
  return {
    frame: {
      case: "dispatch" as const,
      value: create(DispatchSchema, {
        commandId,
        sessionId: SESSION,
        ...COMMAND_TARGET,
        state,
        updatedAt: timestampFromDate(new Date(updatedAt)),
      }),
    },
    resumeToken,
  };
}

function caughtUp(resumeToken: string) {
  return { frame: { case: "caughtUp" as const, value: {} }, resumeToken };
}

async function settle(): Promise<void> {
  await vi.advanceTimersByTimeAsync(0);
}

it("sorts and deduplicates the filter, applies its snapshot, and reuses the cursor after recreation", async () => {
  const store = await restoredStore(SESSION);
  await queued(store, "a");
  await queued(store, "b");
  stop = watchDispatches(store, SESSION, ["b", "a", "a"]);
  await settle();
  const [watch] = fetchMock.served;
  watch.send(dispatchFrame("a", DeliveryState.RUNNER_ADMITTED, "snapshot-row-a"));
  watch.send(dispatchFrame("b", DeliveryState.QUEUED_IN_DISPATCHER, "snapshot-row-b"));
  watch.send(caughtUp("snapshot-checkpoint"));
  await vi.waitFor(() => expect(store.dispatchWatchResumeToken(SESSION, ["a", "b"])).toBe("snapshot-checkpoint"));
  await settle();

  expect(watch.request.filter).toMatchObject({
    scope: { case: "sessionId", value: SESSION },
    commandIds: ["a", "b"],
  });
  expect(watch.request.resumeToken).toBe("");
  expect(stateOf(store, "a")).toBe(DeliveryState.RUNNER_ADMITTED);

  stop();
  stop = watchDispatches(store, SESSION, ["a", "b", "a"]);
  await settle();
  expect(fetchMock.served[1].request.resumeToken).toBe("snapshot-checkpoint");
  fetchMock.served[1].send(caughtUp("next-checkpoint"));
  await vi.waitFor(() => expect(store.dispatchWatchResumeToken(SESSION, ["a", "b"])).toBe("next-checkpoint"));
  await settle();
  expect(stateOf(store, "b")).toBe(DeliveryState.QUEUED_IN_DISPATCHER);
});

it("marks an absent command unknown only after a complete fresh snapshot", async () => {
  const store = await restoredStore(SESSION);
  await queued(store, "kept");
  await queued(store, "deleted");
  stop = watchDispatches(store, SESSION, ["kept", "deleted"]);
  await settle();
  const [watch] = fetchMock.served;
  watch.send(dispatchFrame("kept", DeliveryState.QUEUED_IN_DISPATCHER, "row-kept"));
  await settle();
  expect(stateOf(store, "deleted")).toBe(DeliveryState.QUEUED_IN_DISPATCHER);
  watch.send(caughtUp("fresh-checkpoint"));
  await vi.waitFor(() => expect(store.dispatchWatchResumeToken(SESSION, ["deleted", "kept"])).toBe("fresh-checkpoint"));
  await settle();

  expect(stateOf(store, "deleted")).toBe(DeliveryState.UNKNOWN);
  expect(stateOf(store, "kept")).toBe(DeliveryState.QUEUED_IN_DISPATCHER);
});

it("does not infer deletion from a resumed or recurring CaughtUp checkpoint", async () => {
  const store = await restoredStore(SESSION);
  await queued(store, "unchanged");
  await store.saveDispatchWatchResumeToken(SESSION, ["unchanged"], "previous-checkpoint");
  stop = watchDispatches(store, SESSION, ["unchanged"]);
  await settle();
  const [watch] = fetchMock.served;
  watch.send(caughtUp("resumed-checkpoint"));
  watch.send(caughtUp("recurring-checkpoint"));
  await vi.waitFor(() => expect(store.dispatchWatchResumeToken(SESSION, ["unchanged"])).toBe("recurring-checkpoint"));
  await settle();

  expect(stateOf(store, "unchanged")).toBe(DeliveryState.QUEUED_IN_DISPATCHER);
  expect(watch.request.resumeToken).toBe("previous-checkpoint");
});

it("restarts a partial fresh snapshot from the beginning instead of resuming before CaughtUp", async () => {
  const store = await restoredStore(SESSION);
  await queued(store, "a");
  await queued(store, "b");
  stop = watchDispatches(store, SESSION, ["a", "b"]);
  await settle();
  fetchMock.served[0].send(dispatchFrame("a", DeliveryState.RUNNER_ADMITTED, "partial-snapshot-cursor"));
  fetchMock.served[0].end();
  await vi.waitFor(() => expect(stateOf(store, "a")).toBe(DeliveryState.RUNNER_ADMITTED));
  await settle();
  await vi.advanceTimersByTimeAsync(1_000);

  expect(fetchMock.served[1].request.resumeToken).toBe("");
  expect(stateOf(store, "a")).toBe(DeliveryState.RUNNER_ADMITTED);
});

it.each([false, true])("times out before the initial checkpoint with partial rows: %s", async (partialRows) => {
  const store = await restoredStore(SESSION);
  await queued(store, "a");
  stop = watchDispatches(store, SESSION, ["a"]);
  await settle();
  const [first] = fetchMock.served;
  if (partialRows) first.send(dispatchFrame("a", DeliveryState.QUEUED_IN_DISPATCHER, "partial-row"));

  const start = Date.now();
  await vi.waitFor(() => expect(store.getSnapshot().commands[0].dispatch?.updatedAt !== undefined).toBe(partialRows));
  await vi.advanceTimersByTimeAsync(59_999 - (Date.now() - start));
  expect(store.getSnapshot().dispatchWatch?.connection.phase).toBe("connecting");
  expect(first.signal?.aborted).toBe(false);
  await vi.advanceTimersByTimeAsync(1);
  expect(first.signal?.aborted).toBe(true);
  expect(store.getSnapshot().dispatchWatch).toMatchObject({
    connection: { phase: "reconnecting", lastError: "stream did not reach its initial checkpoint" },
    confirmed: false,
  });

  await vi.advanceTimersByTimeAsync(1_000);
  const retry = fetchMock.served[1];
  expect(retry.request.resumeToken).toBe("");
  retry.send(dispatchFrame("a", DeliveryState.QUEUED_IN_DISPATCHER, "retried-row"));
  retry.send(caughtUp("retried-checkpoint"));
  await vi.waitFor(() => expect(store.dispatchWatchResumeToken(SESSION, ["a"])).toBe("retried-checkpoint"));
  await vi.advanceTimersByTimeAsync(60_000);
  expect(retry.signal?.aborted).toBe(false);
  expect(store.getSnapshot().dispatchWatch?.connection.phase).toBe("live");
  expect(stateOf(store, "a")).toBe(DeliveryState.QUEUED_IN_DISPATCHER);
});

// A lease renewal's clean close is an outage like any other; the topbar's grace keeps a prompt one off the screen.
it("stands as reconnecting from a clean lease renewal until the next connection catches up", async () => {
  const store = await restoredStore(SESSION);
  await queued(store, "a");
  await store.saveDispatchWatchResumeToken(SESSION, ["a"], "previous-checkpoint");
  stop = watchDispatches(store, SESSION, ["a"]);
  await settle();
  expect(store.getSnapshot().dispatchWatch?.connection.phase).toBe("connecting");
  fetchMock.served[0].send(caughtUp("initial-checkpoint"));
  await vi.waitFor(() => expect(store.dispatchWatchResumeToken(SESSION, ["a"])).toBe("initial-checkpoint"));
  await settle();
  expect(store.getSnapshot().dispatchWatch?.connection.phase).toBe("live");

  const closedAt = Date.now();
  fetchMock.served[0].end();
  await settle();
  expect(store.getSnapshot().dispatchWatch?.connection).toMatchObject({
    phase: "reconnecting",
    since: closedAt,
    lastError: null,
  });
  await vi.advanceTimersByTimeAsync(1_000);
  fetchMock.served[1].send(caughtUp("renewed-checkpoint"));
  await vi.waitFor(() => expect(store.dispatchWatchResumeToken(SESSION, ["a"])).toBe("renewed-checkpoint"));
  expect(store.getSnapshot().dispatchWatch?.connection.phase).toBe("live");
});

it("keeps an outage's clock and the receipt through a partial catch-up after a clean disconnect", async () => {
  const store = await restoredStore(SESSION);
  await queued(store, "a");
  stop = watchDispatches(store, SESSION, ["a"]);
  await settle();
  const [first] = fetchMock.served;
  first.send(dispatchFrame("a", DeliveryState.QUEUED_IN_DISPATCHER, "initial-row"));
  first.send(caughtUp("initial-checkpoint"));
  await vi.waitFor(() => expect(store.dispatchWatchResumeToken(SESSION, ["a"])).toBe("initial-checkpoint"));
  await settle();
  expect(store.getSnapshot().dispatchWatch?.connection.phase).toBe("live");

  const closedAt = Date.now();
  first.end();
  await settle();
  expect(stateOf(store, "a")).toBe(DeliveryState.QUEUED_IN_DISPATCHER);
  await vi.advanceTimersByTimeAsync(1_000);
  const resumed = fetchMock.served[1];
  expect(resumed.request.resumeToken).toBe("initial-checkpoint");

  resumed.send(dispatchFrame("a", DeliveryState.DELIVERING_TO_RUNNER, "resumed-row"));
  await vi.waitFor(() => expect(store.dispatchWatchResumeToken(SESSION, ["a"])).toBe("resumed-row"));
  // A row is not a checkpoint: the outage runs on from the close.
  expect(store.getSnapshot().dispatchWatch).toEqual({
    connection: { phase: "connecting", since: closedAt },
    confirmed: true,
  });
  expect(stateOf(store, "a")).toBe(DeliveryState.DELIVERING_TO_RUNNER);
  resumed.send(caughtUp("resumed-checkpoint"));
  await vi.waitFor(() => expect(store.dispatchWatchResumeToken(SESSION, ["a"])).toBe("resumed-checkpoint"));
  await settle();
  expect(store.getSnapshot().dispatchWatch?.connection.phase).toBe("live");
  expect(store.dispatchWatchResumeToken(SESSION, ["a"])).toBe("resumed-checkpoint");
});

it("surfaces active-stream OUT_OF_RANGE, clears its cursor, and keeps the warning after resnapshot", async () => {
  const store = await restoredStore(SESSION);
  await queued(store, "a");
  stop = watchDispatches(store, SESSION, ["a"]);
  await settle();
  const first = fetchMock.served[0];
  first.send(dispatchFrame("a", DeliveryState.QUEUED_IN_DISPATCHER, "snapshot-row"));
  first.send(caughtUp("initial-checkpoint"));
  await vi.waitFor(() => expect(store.dispatchWatchResumeToken(SESSION, ["a"])).toBe("initial-checkpoint"));
  first.send(dispatchFrame("a", DeliveryState.DELIVERING_TO_RUNNER, "advanced-checkpoint"));
  first.send(caughtUp("caught-up-checkpoint"));
  first.refuse(Code.OutOfRange, "dispatch cursor predates retained legacy floor");
  await vi.waitFor(() => expect(store.getSnapshot().dispatchWatchCoverageLost).toBe(true));
  await settle();
  await vi.advanceTimersByTimeAsync(1_000);

  const fresh = fetchMock.served[1];
  expect(first.request.resumeToken).toBe("");
  expect(fresh.request.resumeToken).toBe("");
  expect(store.getSnapshot().dispatchWatch?.connection).toMatchObject({
    phase: "reconnecting",
    lastError: expect.stringContaining("dispatch cursor predates retained legacy floor"),
  });
  expect(store.getSnapshot().dispatchWatchCoverageLost).toBe(true);
  fresh.send(dispatchFrame("a", DeliveryState.FAILED, "fresh-row", "2026-10-19T12:00:02Z"));
  fresh.send(caughtUp("fresh-checkpoint"));
  await vi.waitFor(() => expect(store.dispatchWatchResumeToken(SESSION, ["a"])).toBe("fresh-checkpoint"));
  await settle();

  expect(stateOf(store, "a")).toBe(DeliveryState.FAILED);
  expect(store.getSnapshot().dispatchWatch?.connection.phase).toBe("live");
  expect((await restoredStore(SESSION)).getSnapshot().dispatchWatchCoverageLost).toBe(true);
  expect(store.dispatchWatchResumeToken(SESSION, ["a"])).toBe("fresh-checkpoint");
});

it("preserves coverage and the resume token when the proxy is unavailable", async () => {
  const store = await restoredStore(SESSION);
  await queued(store, "a");
  await store.saveDispatchWatchResumeToken(SESSION, ["a"], "saved-checkpoint");
  const fetch = vi.fn(fetchMock.fetch);
  fetch.mockResolvedValueOnce(new Response("test proxy unavailable", { status: 503 }));
  vi.stubGlobal("fetch", fetch);
  stop = watchDispatches(store, SESSION, ["a"]);
  await settle();
  await vi.advanceTimersByTimeAsync(1_000);

  expect(fetchMock.served[0].request.resumeToken).toBe("saved-checkpoint");
  expect(store.getSnapshot().dispatchWatchCoverageLost).toBe(false);
});

it("does not advance a saved cursor when persisting a changed receipt fails", async () => {
  const store = await restoredStore(SESSION);
  await queued(store, "a");
  await store.saveDispatchWatchResumeToken(SESSION, ["a"], "durable-checkpoint");
  stop = watchDispatches(store, SESSION, ["a"]);
  await settle();
  vi.spyOn(IDBObjectStore.prototype, "put").mockImplementationOnce(() => {
    throw new DOMException("storage full", "QuotaExceededError");
  });
  fetchMock.served[0].send(dispatchFrame("a", DeliveryState.FAILED, "must-not-advance"));
  await vi.waitFor(() => expect(store.getSnapshot().error).toContain("storage full"));
  await settle();
  await vi.advanceTimersByTimeAsync(1_000);

  expect(fetchMock.served[1].request.resumeToken).toBe("durable-checkpoint");
});

it.each([
  ["destination", { commandId: "a", state: DeliveryState.FAILED }],
  ["state", { commandId: "a", sessionId: SESSION }],
])("reconnects before a receipt missing %s can advance the cursor", async (_field, dispatch) => {
  vi.spyOn(console, "warn").mockImplementation(() => undefined);
  const store = await restoredStore(SESSION);
  await queued(store, "a");
  stop = watchDispatches(store, SESSION, ["a"]);
  await settle();
  fetchMock.served[0].send({ frame: { case: "dispatch", value: dispatch }, resumeToken: "malformed-row-cursor" });
  fetchMock.served[0].send(dispatchFrame("a", DeliveryState.FAILED, "later-row-cursor"));
  await settle();
  await vi.advanceTimersByTimeAsync(1_000);

  expect(stateOf(store, "a")).toBe(DeliveryState.QUEUED_IN_DISPATCHER);
  expect(fetchMock.served[1].request.resumeToken).toBe("");
});

async function restoredStore(session: string) {
  const store = new LocalCommands(session);
  await store.ready;
  return store;
}

it("keeps the tail past 1000 live through reconnect and restores both exact cursors", async () => {
  const store = await restoredStore(SESSION);
  const prefix = Array.from({ length: 1000 }, (_, i) => String(i).padStart(4, "0"));
  await queued(store, "tail");
  // An old tab persisted only the truncated filter.
  await store.saveDispatchWatchResumeToken(SESSION, prefix, "legacy");
  const ids = ["tail", ...prefix, "tail"];
  stop = watchDispatches(store, SESSION, ids);
  await settle();
  const [head, tail] = fetchMock.served;
  expect(head.request.filter?.commandIds).toEqual(prefix);
  expect(head.request.resumeToken).toBe("legacy");
  expect(tail.request.filter?.commandIds).toEqual(["tail"]);
  expect(tail.request.resumeToken).toBe("");
  head.send(caughtUp("head-current"));
  await vi.waitFor(() => expect(store.dispatchWatchResumeToken(SESSION, prefix)).toBe("head-current"));
  expect(store.getSnapshot().dispatchWatch?.connection.phase).toBe("connecting");
  tail.send(dispatchFrame("tail", DeliveryState.QUEUED_IN_DISPATCHER, "row"));
  tail.send(caughtUp("tail-current"));
  await vi.waitFor(() => expect(store.getSnapshot().dispatchWatch?.connection.phase).toBe("live"));
  tail.end();
  await settle();
  expect(store.getSnapshot().dispatchWatch?.connection.phase).toBe("reconnecting");
  await vi.advanceTimersByTimeAsync(1000);
  const resumed = fetchMock.served[2];
  expect(resumed.request.resumeToken).toBe("tail-current");
  resumed.send(dispatchFrame("tail", DeliveryState.RUNNER_ADMITTED, "changed"));
  await vi.waitFor(() => expect(stateOf(store, "tail")).toBe(DeliveryState.RUNNER_ADMITTED));
  expect(store.getSnapshot().dispatchWatch?.connection.phase).toBe("connecting");
  resumed.send(caughtUp("tail-next"));
  await vi.waitFor(() => expect(store.getSnapshot().dispatchWatch?.connection.phase).toBe("live"));
  stop();
  const restored = await restoredStore(SESSION);
  expect(restored.dispatchWatchResumeToken(SESSION, prefix)).toBe("head-current");
  expect(restored.dispatchWatchResumeToken(SESSION, ["tail"])).toBe("tail-next");
  expect(restored.dispatchWatchResumeToken(SESSION, ids)).toBeNull();
});

it("repartitions on a smaller replica without reusing the old filter checkpoint", async () => {
  const store = await restoredStore(SESSION);
  for (const id of ["a", "b", "c"]) await queued(store, id);
  stop = watchDispatches(store, SESSION, ["b", "c", "a"]);
  await settle();
  const first = fetchMock.served[0];
  for (const id of ["a", "b", "c"]) first.send(dispatchFrame(id, DeliveryState.QUEUED_IN_DISPATCHER, id));
  first.send(caughtUp("all"));
  await vi.waitFor(() => expect(store.getSnapshot().dispatchWatch?.connection.phase).toBe("live"));
  first.end();
  await vi.advanceTimersByTimeAsync(1000);
  const retry = fetchMock.served[1];
  expect(retry.request.resumeToken).toBe("all");
  expect(retry.request.acceptDispatchLimits).toBe(true);
  retry.send({ frame: { case: "filterLimit", value: 2 } });
  await settle();
  const [, , pair, last] = fetchMock.served;
  expect(pair.request.filter?.commandIds).toEqual(["a", "b"]);
  expect(last.request.filter?.commandIds).toEqual(["c"]);
  expect([pair.request.resumeToken, last.request.resumeToken]).toEqual(["", ""]);
  last.send(dispatchFrame("c", DeliveryState.FAILED, "c-new"));
  last.send(caughtUp("last"));
  await vi.waitFor(() => expect(store.dispatchWatchResumeToken(SESSION, ["c"])).toBe("last"));
  expect(store.getSnapshot().dispatchWatch?.connection.phase).toBe("connecting");
  expect(stateOf(store, "a")).toBe(DeliveryState.QUEUED_IN_DISPATCHER);
  pair.send(dispatchFrame("a", DeliveryState.DELIVERING_TO_RUNNER, "a-new"));
  pair.send(caughtUp("pair"));
  await vi.waitFor(() => expect(store.getSnapshot().dispatchWatch?.connection.phase).toBe("live"));
  expect(stateOf(store, "b")).toBe(DeliveryState.UNKNOWN);
  expect(stateOf(store, "c")).toBe(DeliveryState.FAILED);
});

it("uses each replacement's bounds and falls back to legacy bounds on reconnect", async () => {
  const views: WorksetView[] = [];
  stop = watchDispatchWorkset(SESSION, (view) => views.push(view));
  await settle();
  const [first] = fetchMock.served;
  expect(first.request.acceptDispatchLimits).toBe(true);
  const recentIssues = Array.from({ length: 21 }, (_, i) => ({ commandId: String(i), state: DeliveryState.FAILED }));
  first.send({
    frame: { case: "workset", value: { sessionId: SESSION, recentIssues, activeLimit: 1, recentPerCategoryLimit: 21 } },
    resumeToken: "large",
  });
  await settle();
  expect(views.at(-1)?.snapshot?.recentIssues).toHaveLength(21);
  first.end();
  await vi.advanceTimersByTimeAsync(1000);
  const legacy = fetchMock.served[1];
  expect(legacy.request.resumeToken).toBe("large");
  legacy.send({
    frame: { case: "workset", value: { sessionId: SESSION, recentIssues: recentIssues.slice(0, 20) } },
    resumeToken: "legacy",
  });
  await settle();
  expect(views.at(-1)?.snapshot?.recentIssues).toHaveLength(20);
  legacy.send({
    frame: {
      case: "workset",
      value: { sessionId: SESSION, recentIssues: recentIssues.slice(0, 2), recentPerCategoryLimit: 1 },
    },
    resumeToken: "invalid",
  });
  await settle();
  expect(views.at(-1)?.stale).toBe(true);
  expect(views.at(-1)?.snapshot?.recentIssues).toHaveLength(20);
});
