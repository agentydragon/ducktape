// @vitest-environment happy-dom

import { IDBFactory, IDBObjectStore } from "fake-indexeddb";
import { create, equals, fromJson } from "@bufbuild/protobuf";
import { TimestampSchema } from "@bufbuild/protobuf/wkt";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { CommandSchema, Operation, type Command } from "../../../proto/command_pb";
import { EventEntrySchema, type EventEntry } from "../../../proto/event_log_pb";
import { watchCommandOwnership } from "./command_ownership";
import { LocalCommands, MAX_RETAINED_COMMANDS } from "./local_commands";
import {
  BatchGetDispatchesResponse_ResultSchema,
  DeliveryState,
  DispatchSchema,
  type Dispatch,
} from "../../../controlplane/session_dispatcher/dispatcher/api/session/session_dispatcher_pb";

const COMMAND = create(CommandSchema, {
  commandId: "input-1",
  operation: { case: "submitInput", value: { text: "  exact text\nsecond line  " } },
});
const COMMAND_TARGET = { environmentUid: "20000000-0000-4000-8000-000000000001" };

function admission(cursor = 9n, command: Command = COMMAND): EventEntry {
  return create(EventEntrySchema, {
    cursor,
    origin: { sourceId: "runner", sequence: cursor },
    event: { observation: { case: "commandAdmitted", value: { command } } },
  });
}

function dispatch(
  command: Command,
  state: DeliveryState,
  updatedAt: string,
  event: EventEntry | null = null
): Dispatch {
  return create(DispatchSchema, {
    commandId: command.commandId,
    sessionId: "thread",
    ...COMMAND_TARGET,
    state,
    updatedAt: fromJson(TimestampSchema, updatedAt),
    ...(event ? { admission: event } : {}),
  });
}

function admittedDispatch(event = admission()): Dispatch {
  return dispatch(COMMAND, DeliveryState.RUNNER_ADMITTED, "2026-10-14T12:00:02Z", event);
}

beforeEach(() => {
  vi.stubGlobal("indexedDB", new IDBFactory());
});
afterEach(() => vi.restoreAllMocks());

it("retains a Session-addressed command", async () => {
  await (await restoredStore("thread")).remember(COMMAND);
  const restored = (await restoredStore("thread")).getSnapshot().commands[0];
  expect(equals(CommandSchema, create(CommandSchema, restored.command), COMMAND)).toBe(true);
  expect((await stored("input-1"))?.command).toBeInstanceOf(Uint8Array);
});

it("retains the exact command in its Session across a new page owner", async () => {
  const store = await restoredStore("thread");
  await store.remember(COMMAND);
  const restored = (await restoredStore("thread")).getSnapshot().commands;
  expect(restored).toHaveLength(1);
  expect(equals(CommandSchema, create(CommandSchema, restored[0].command), COMMAND)).toBe(true);
  expect((await restoredStore("other-thread")).getSnapshot().commands).toEqual([]);
});

it("persists a watch cursor under the canonical Session and command filter", async () => {
  const store = await restoredStore("thread");
  expect(await store.saveDispatchWatchResumeToken("thread", ["b", "a", "a"], "opaque-cursor")).toBe(true);

  const restored = await restoredStore("thread");
  expect(restored.dispatchWatchResumeToken("thread", ["a", "b"])).toBe("opaque-cursor");
  expect(restored.dispatchWatchResumeToken("thread", ["a"])).toBeNull();
  expect((await restoredStore("other-thread")).dispatchWatchResumeToken("other-thread", ["a", "b"])).toBeNull();
  expect(() => restored.dispatchWatchResumeToken("other-thread", ["a", "b"])).toThrow("different Session");
});

it("leaves a cursor absent when local storage cannot persist it", async () => {
  const store = await restoredStore("thread");
  vi.spyOn(IDBObjectStore.prototype, "put").mockImplementationOnce(() => {
    throw new DOMException("storage full", "QuotaExceededError");
  });

  expect(await store.saveDispatchWatchResumeToken("thread", ["a"], "opaque-cursor")).toBe(false);
  expect((await restoredStore("thread")).dispatchWatchResumeToken("thread", ["a"])).toBeNull();
});

it("keeps lost deletion coverage visible across receipt storage failures and reloads", async () => {
  const store = await restoredStore("thread");
  await store.remember(COMMAND);
  await store.recordDispatchWatchCoverageLoss();
  vi.spyOn(IDBObjectStore.prototype, "put").mockImplementationOnce(() => {
    throw new DOMException("storage full", "QuotaExceededError");
  });

  expect(
    await store.acknowledgeDispatch(COMMAND, dispatch(COMMAND, DeliveryState.FAILED, "2026-10-14T12:00:02Z"))
  ).toBe(false);
  expect(store.getSnapshot().dispatchWatchCoverageLost).toBe(true);
  expect(store.getSnapshot().error).toContain("storage full");

  const unsubscribe = store.subscribe(() => {});
  expect(store.getSnapshot().dispatchWatchCoverageLost).toBe(true);
  unsubscribe();
  expect((await restoredStore("thread")).getSnapshot().dispatchWatchCoverageLost).toBe(true);
});

it("does not resurrect local input when replay wins the race with its HTTP response", async () => {
  const store = await restoredStore("thread");
  await store.remember(COMMAND);
  await store.observeCommandIds(new Set([COMMAND.commandId]));
  await store.acknowledgeDispatch(COMMAND, admittedDispatch());
  expect(store.getSnapshot().commands).toEqual([]);
  expect(store.getSnapshot().inputEchoes).toEqual([
    { commandId: COMMAND.commandId, text: "  exact text\nsecond line  " },
  ]);
  expect((await restoredStore("thread")).getSnapshot().inputEchoes).toHaveLength(1);
});

it("keeps a projected local input available until its echo body is fetched", async () => {
  const store = await restoredStore("thread");
  await store.remember(COMMAND);
  await store.observeCommandIds(new Set([COMMAND.commandId]));

  expect(store.getSnapshot().commands).toEqual([]);
  expect(store.getSnapshot().inputEchoes).toEqual([
    { commandId: COMMAND.commandId, text: "  exact text\nsecond line  " },
  ]);
  expect((await restoredStore("thread")).getSnapshot().inputEchoes).toEqual([
    { commandId: COMMAND.commandId, text: "  exact text\nsecond line  " },
  ]);

  await store.acknowledgeEcho(COMMAND.commandId);
  expect(store.getSnapshot().inputEchoes).toEqual([]);
  expect((await restoredStore("thread")).getSnapshot().inputEchoes).toHaveLength(0);
});

it("rejects mismatched admission without removing the original input", async () => {
  const store = await restoredStore("thread");
  await store.remember(COMMAND);
  const changed = create(CommandSchema, {
    commandId: COMMAND.commandId,
    operation: { case: "submitInput", value: { text: "changed" } },
  });
  await expect(store.acknowledgeDispatch(COMMAND, admittedDispatch(admission(9n, changed)))).rejects.toThrow(
    "does not confirm"
  );
  expect(create(CommandSchema, store.getSnapshot().commands[0].command)).toEqual(COMMAND);
  expect(store.getSnapshot().commands[0].admission).toBeNull();
});

it("rejects conflicting Dispatcher admissions and keeps the saved record inspectable", async () => {
  const store = await restoredStore("thread");
  await store.remember(COMMAND);
  await store.acknowledgeDispatch(COMMAND, admittedDispatch());
  await expect(store.acknowledgeDispatch(COMMAND, admittedDispatch(admission(10n)))).rejects.toThrow("Conflicting");
  expect((await restoredStore("thread")).getSnapshot().commands[0].admission).toEqual(admission());
});

it("does not overwrite another tab's distinct pending commands", async () => {
  const first = await restoredStore("thread");
  const second = await restoredStore("thread");
  const unsubscribe = first.subscribe(() => {});
  await first.remember(COMMAND);
  const model = create(CommandSchema, {
    commandId: "model",
    operation: { case: "changeModel", value: { model: "next" } },
  });
  await second.remember(model);
  await vi.waitFor(() => expect(first.getSnapshot().commands).toHaveLength(2));
  expect(
    first
      .getSnapshot()
      .commands.map((value) => value.command.commandId)
      .sort()
  ).toEqual(["input-1", "model"]);
  expect((await restoredStore("thread")).getSnapshot().commands).toHaveLength(2);
  unsubscribe();
});

it("only cancels a command that has never been attempted", async () => {
  const store = await restoredStore("thread");
  await store.remember(COMMAND);
  expect((await restoredStore("thread")).getSnapshot().commands[0].attempted).toBe(false);
  expect(await store.cancelUnsent(COMMAND.commandId)).toBe(true);
  expect((await restoredStore("thread")).getSnapshot().commands).toEqual([]);
  await store.remember(COMMAND);
  expect(await store.markAttempted(COMMAND.commandId)).toBe(true);
  expect(await store.markAttempted(COMMAND.commandId)).toBe(false);
  expect((await restoredStore("thread")).getSnapshot().commands[0].attempted).toBe(true);
  expect(await store.cancelUnsent(COMMAND.commandId)).toBe(false);
  expect((await restoredStore("thread")).getSnapshot().commands).toHaveLength(1);
});

it("refuses payload changes under an existing local command id", async () => {
  const store = await restoredStore("thread");
  const existing = await store.remember(COMMAND);
  expect(await store.remember(COMMAND)).toEqual(existing);
  await expect(
    store.remember(
      create(CommandSchema, {
        commandId: COMMAND.commandId,
        operation: { case: "changeModel", value: { model: "other-model" } },
      })
    )
  ).rejects.toThrow("cannot be reused");
});

it("fails persistence before a caller can claim submission when storage is full", async () => {
  const store = await restoredStore("thread");
  vi.spyOn(IDBObjectStore.prototype, "put").mockImplementationOnce(() => {
    throw new DOMException("storage full", "QuotaExceededError");
  });
  await expect(store.remember(COMMAND)).rejects.toThrow("storage full");
  expect(store.getSnapshot().commands).toEqual([]);
});

it("refuses to retain more commands than the bounded server selection can reconcile", async () => {
  const store = await restoredStore("thread");
  for (let index = 0; index < MAX_RETAINED_COMMANDS; index += 1) {
    await store.remember(
      create(CommandSchema, {
        commandId: `command-${index}`,
        operation: { case: "changeModel", value: { model: `model-${index}` } },
      })
    );
  }
  await expect(
    store.remember(
      create(CommandSchema, {
        commandId: "one-too-many",
        operation: { case: "changeModel", value: { model: "last-model" } },
      })
    )
  ).rejects.toThrow(`maximum ${MAX_RETAINED_COMMANDS}`);
  expect(store.getSnapshot().commands).toHaveLength(MAX_RETAINED_COMMANDS);
});

it("preserves undecodable stored data and reports the problem instead of starting empty", async () => {
  const store = await restoredStore("thread");
  await store.remember(COMMAND);
  await stored("input-1", true);
  const restored = await restoredStore("thread");
  expect(restored.getSnapshot().error).not.toBeNull();
  await expect(restored.remember(COMMAND)).rejects.toThrow();
  expect((await stored("input-1"))?.command).toEqual(new Uint8Array([255]));
});

it("keeps observed admission visible if persisting its receipt fails", async () => {
  const store = await restoredStore("thread");
  await store.remember(COMMAND);
  vi.spyOn(IDBObjectStore.prototype, "put").mockImplementationOnce(() => {
    throw new DOMException("receipt storage full", "QuotaExceededError");
  });
  await store.acknowledgeDispatch(COMMAND, admittedDispatch());
  expect(store.getSnapshot().commands[0].admission).toEqual(admission());
  expect(store.getSnapshot().error).toContain("receipt storage full");
  await expect(store.acknowledgeDispatch(COMMAND, admittedDispatch(admission(10n)))).rejects.toThrow("Conflicting");
  const unsubscribe = store.subscribe(() => {});

  expect(store.getSnapshot().commands[0].admission).toEqual(admission());
  await store.observeCommandIds(new Set([COMMAND.commandId]));
  expect(store.getSnapshot().commands).toEqual([]);
  unsubscribe();
});

it("persists Dispatcher queue state and accepts a newer retry transition without regressing on stale reads", async () => {
  const store = await restoredStore("thread");
  await store.remember(COMMAND);
  await store.markAttempted(COMMAND.commandId);
  await store.acknowledgeDispatch(
    COMMAND,
    dispatch(COMMAND, DeliveryState.DELIVERING_TO_RUNNER, "2026-10-14T12:00:02Z")
  );
  const restored = await restoredStore("thread");
  expect(restored.getSnapshot().commands[0].dispatch?.state).toBe(DeliveryState.DELIVERING_TO_RUNNER);

  await restored.updateDispatch(
    COMMAND.commandId,
    dispatch(COMMAND, DeliveryState.QUEUED_IN_DISPATCHER, "2026-10-14T12:00:03Z")
  );
  expect(restored.getSnapshot().commands[0].dispatch?.state).toBe(DeliveryState.QUEUED_IN_DISPATCHER);
  await restored.updateDispatch(
    COMMAND.commandId,
    dispatch(COMMAND, DeliveryState.DELIVERING_TO_RUNNER, "2026-10-14T12:00:01Z")
  );
  expect(restored.getSnapshot().commands[0].dispatch?.state).toBe(DeliveryState.QUEUED_IN_DISPATCHER);
});

it("keeps a Dispatcher admission until History projects its command", async () => {
  const store = await restoredStore("thread");
  await store.remember(COMMAND);
  const admitted = admission();
  await store.acknowledgeDispatch(COMMAND, admittedDispatch(admitted));
  const restored = await restoredStore("thread");
  await restored.observeCommandIds(new Set(["another-command"]));
  expect(restored.getSnapshot().commands[0].admission).toEqual(admitted);
  await restored.observeCommandIds(new Set([COMMAND.commandId]));
  expect(restored.getSnapshot().commands).toEqual([]);
  expect(restored.getSnapshot().inputEchoes).toEqual([
    { commandId: COMMAND.commandId, text: "  exact text\nsecond line  " },
  ]);
});

it("roundtrips an UNKNOWN Dispatcher state through local binary persistence", async () => {
  const store = await restoredStore("thread");
  await store.remember(COMMAND);
  await store.acknowledgeDispatch(COMMAND, dispatch(COMMAND, DeliveryState.UNKNOWN, "2026-10-14T12:00:02Z"));

  const restored = (await restoredStore("thread")).getSnapshot().commands;
  expect(restored).toHaveLength(1);
  expect(restored[0].command.commandId).toBe(COMMAND.commandId);
  expect(restored[0].dispatch?.state).toBe(DeliveryState.UNKNOWN);
});

it("normalizes an unrecognized Dispatcher enum number before retaining its receipt", async () => {
  const store = await restoredStore("thread");
  await store.remember(COMMAND);
  await store.acknowledgeDispatch(COMMAND, dispatch(COMMAND, 99 as DeliveryState, "2026-10-14T12:00:02Z"));

  expect(store.getSnapshot().commands[0].dispatch?.state).toBe(DeliveryState.UNKNOWN);
});

function currentReceipt(dispatch: Dispatch) {
  return create(BatchGetDispatchesResponse_ResultSchema, {
    commandId: dispatch.commandId,
    result: { case: "dispatch", value: dispatch },
  });
}

it.each(["leave the thread", "renew the workset"])(
  "keeps the original when a matching receipt arrives after we %s",
  async (cause) => {
    const store = await restoredStore("thread");
    await store.remember(COMMAND);
    await store.markAttempted(COMMAND.commandId);
    const key = "input-1";
    const saved = await stored(key);
    const member = dispatch(COMMAND, DeliveryState.FAILED, "2026-10-14T12:00:00Z");
    const row = currentReceipt({ ...member, operation: Operation.SUBMIT_INPUT, command: COMMAND, receiptVersion: 3n });
    let release: () => void = () => undefined;
    const held = new Promise<void>((resolve) => (release = resolve));
    const lookup = vi.fn(async (_ids: readonly string[], _signal: AbortSignal) => {
      await held;
      return [row];
    });
    const connection = new AbortController();
    const stop = watchCommandOwnership(store, lookup, connection.signal);
    await vi.waitFor(() => expect(lookup).toHaveBeenCalledOnce());
    const [ids, signal] = lookup.mock.calls[0];
    expect(ids).toEqual([COMMAND.commandId]);
    if (cause === "renew the workset") connection.abort();
    else stop();
    expect(signal.aborted).toBe(true);
    release();
    await lookup.mock.results[0].value;
    stop();
    expect(await stored(key)).toEqual(saved);
  }
);

it("transfers a protected UNKNOWN receipt while keeping its exact text and subsequent observations in memory", async () => {
  const store = await restoredStore("thread");
  await store.remember(COMMAND);
  await store.markAttempted(COMMAND.commandId);
  const member = dispatch(COMMAND, DeliveryState.UNKNOWN, "2026-10-14T12:00:00Z");
  const check = vi
    .fn()
    .mockResolvedValue([
      currentReceipt({ ...member, command: COMMAND, operation: Operation.SUBMIT_INPUT, receiptVersion: 3n }),
    ]);
  const stop = watchCommandOwnership(store, check, new AbortController().signal);
  try {
    await vi.waitFor(async () => expect((await restoredStore("thread")).getSnapshot().commands).toEqual([]));
    expect(store.getSnapshot().commands[0]?.command).toMatchObject({
      operation: { value: { text: COMMAND.operation.case === "submitInput" && COMMAND.operation.value.text } },
    });
    expect(store.getSnapshot().commands[0]?.dispatch?.state).toBe(DeliveryState.UNKNOWN);
    expect(await store.markAttempted(COMMAND.commandId, COMMAND)).toBe(false);
    expect(await store.updateDispatch(COMMAND.commandId, { ...member, state: DeliveryState.FAILED })).toBe(true);
    expect(store.getSnapshot().commands[0]?.dispatch?.state).toBe(DeliveryState.FAILED);
    await store.observeCommandIds(new Set([COMMAND.commandId]));
    expect(store.getSnapshot().inputEchoes[0]?.commandId).toBe(COMMAND.commandId);
    expect((await restoredStore("thread")).getSnapshot().inputEchoes).toEqual([]);
    await store.acknowledgeEcho(COMMAND.commandId);
    expect(store.getSnapshot().inputEchoes).toEqual([]);
    expect((await restoredStore("thread")).getSnapshot().inputEchoes).toHaveLength(0);
  } finally {
    stop();
  }
});

it("transfers only current originals in a mixed batch and keeps authored bytes for missing and legacy receipts", async () => {
  const store = await restoredStore("thread");
  const live = create(CommandSchema, { ...COMMAND, commandId: "live" });
  const legacy = create(CommandSchema, { ...COMMAND, commandId: "legacy" });
  const missing = create(CommandSchema, { ...COMMAND, commandId: "missing" });
  for (const command of [live, legacy, missing]) {
    await store.remember(command);
    await store.markAttempted(command.commandId);
  }
  const legacyKey = "legacy";
  const missingKey = "missing";
  const legacyBytes = await stored(legacyKey);
  const missingBytes = await stored(missingKey);
  const read = vi.fn().mockResolvedValue([
    currentReceipt({
      ...dispatch(live, DeliveryState.UNKNOWN, "2026-10-14T12:00:00Z"),
      operation: Operation.SUBMIT_INPUT,
      command: live,
      receiptVersion: 3n,
    }),
    create(BatchGetDispatchesResponse_ResultSchema, {
      commandId: legacy.commandId,
      result: {
        case: "legacyDeletionReceipt",
        value: {
          commandId: legacy.commandId,
          sessionId: "thread",
          operation: Operation.SUBMIT_INPUT,
          state: DeliveryState.UNKNOWN,
          receiptVersion: 4n,
          admission: admission(9n, legacy),
        },
      },
    }),
    create(BatchGetDispatchesResponse_ResultSchema, {
      commandId: missing.commandId,
      result: { case: "notFound", value: {} },
    }),
  ]);
  const stop = watchCommandOwnership(store, read, new AbortController().signal);
  try {
    await vi.waitFor(async () => expect(await stored("live")).toBeUndefined());
    expect(await stored(legacyKey)).toEqual(legacyBytes);
    expect(await stored(missingKey)).toEqual(missingBytes);
    expect(
      (await restoredStore("thread"))
        .getSnapshot()
        .commands.map((item) => item.command.commandId)
        .sort()
    ).toEqual(["legacy", "missing"]);
    expect(read).toHaveBeenCalledOnce();
  } finally {
    stop();
  }
});

it("requires protected page membership and an exact original before removing local bytes", async () => {
  const store = await restoredStore("thread");
  await store.remember(COMMAND);
  await store.markAttempted(COMMAND.commandId);
  const member = {
    ...dispatch(COMMAND, DeliveryState.FAILED, "2026-10-14T12:00:00Z"),
    operation: Operation.SUBMIT_INPUT,
  };
  const saved = await stored("input-1");
  const lookup = vi.fn().mockResolvedValue([]);
  const waitCheck = async (times: number) => {
    await vi.waitFor(() => expect(lookup).toHaveBeenCalledTimes(times));
    await new Promise((resolve) => setTimeout(resolve, 0));
  };
  const stop = watchCommandOwnership(store, lookup, new AbortController().signal);
  try {
    await waitCheck(1);
    for (const [i, receipt] of [
      member,
      {
        ...member,
        command: create(CommandSchema, {
          commandId: COMMAND.commandId,
          operation: { case: "submitInput", value: { text: "another" } },
        }),
      },
      { ...member, command: COMMAND, sessionId: "other" },
      { ...member, command: COMMAND, environmentUid: "" },
      { ...member, command: COMMAND, operation: Operation.COMPACT },
      null,
    ].entries()) {
      lookup.mockResolvedValue(receipt ? [currentReceipt({ ...receipt, receiptVersion: 3n })] : []);
      window.dispatchEvent(new Event("online"));
      await waitCheck(i + 2);
      expect(await stored("input-1")).toEqual(saved);
    }
    const nextCheck = lookup.mock.calls.length + 1;
    lookup.mockRejectedValue(new Error("offline"));
    window.dispatchEvent(new Event("online"));
    await waitCheck(nextCheck);
    expect(await stored("input-1")).toEqual(saved);
  } finally {
    stop();
  }
});

it("releases a projected input echo only when its exact text is verified", async () => {
  const store = await restoredStore("thread");
  await store.remember(COMMAND);
  await store.markAttempted(COMMAND.commandId);
  await store.observeCommandIds(new Set([COMMAND.commandId]));
  const fresh = await restoredStore("thread");
  expect(fresh.ownershipCandidates().get(COMMAND.commandId)).toBe(true);
  const row = dispatch(COMMAND, DeliveryState.UNKNOWN, "2026-10-14T12:00:00Z");
  expect(
    await fresh.transferToDispatcher(
      currentReceipt({ ...row, operation: Operation.SUBMIT_INPUT, command: COMMAND, receiptVersion: 3n })
    )
  ).toBe(true);
  expect((await restoredStore("thread")).getSnapshot().inputEchoes).toEqual([]);
  expect(fresh.getSnapshot().inputEchoes[0]?.text).toBe("  exact text\nsecond line  ");
});

it("does not replay commands from the old local storage namespace", async () => {
  localStorage.setItem(
    "agentplane.pending:thread:input-1",
    JSON.stringify({ submittedAt: 1, command: COMMAND, attempted: false, admission: null, dispatch: null })
  );
  expect((await restoredStore("thread")).getSnapshot().commands).toEqual([]);
});

async function stored(id: string, corrupt = false) {
  const db = await new Promise<IDBDatabase>((resolve) => {
    const open = indexedDB.open("agentplane-command-recovery");
    open.onsuccess = () => resolve(open.result);
  });
  const tx = db.transaction("pending_commands", "readwrite");
  const table = tx.objectStore("pending_commands");
  const row = await new Promise<{ command: Uint8Array } | undefined>((resolve) => {
    const req = table.get(["thread", id]);
    req.onsuccess = () => resolve(req.result);
  });
  if (corrupt) table.put({ ...row, command: new Uint8Array([255]) });
  db.close();
  return row;
}

async function restoredStore(session: string) {
  const store = new LocalCommands(session);
  await store.ready;
  return store;
}

it("allows only one tab to claim a first attempt", async () => {
  const first = await restoredStore("thread");
  const second = await restoredStore("thread");
  await first.remember(COMMAND);
  const claims = await Promise.all([first.markAttempted(COMMAND.commandId), second.markAttempted(COMMAND.commandId)]);
  expect(claims.sort()).toEqual([false, true]);
  expect(await second.cancelUnsent(COMMAND.commandId)).toBe(false);
});

it("retains the original when writing the projected echo fails", async () => {
  const store = await restoredStore("thread");
  await store.remember(COMMAND);
  vi.spyOn(IDBObjectStore.prototype, "put").mockImplementationOnce(() => {
    throw new DOMException("echo full", "QuotaExceededError");
  });
  await store.observeCommandIds(new Set([COMMAND.commandId]));
  const restored = await restoredStore("thread");
  expect(restored.getSnapshot().commands[0].command).toEqual(COMMAND);
  expect(restored.getSnapshot().inputEchoes).toEqual([]);
});
