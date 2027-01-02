// @vitest-environment happy-dom

import { EmptySchema } from "@bufbuild/protobuf/wkt";
import { create } from "@bufbuild/protobuf";
import { AppService, type WriteDraftRequest } from "../../app/api/app_service_pb";
import {
  SessionDispatcherService,
  DeliveryState,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { Operation } from "../../proto/command_pb";
import { rpcRoute, rpcFetch } from "../testing/connect_fetch";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { Code, ConnectError } from "@connectrpc/connect";
import { readDraftReceipts } from "../sessions/commands/draft_receipts";
import { ComposerDrafts } from "./drafts";

const sessionId = "test-session";
const target = { kind: "session", id: sessionId, receipts: readDraftReceipts } as const;
let drafts: Map<string, string>;
let receipts: Map<string, string>;
let refuseWrites: boolean;
let writes: WriteDraftRequest[];
let rejectSequenceCode: Code | undefined;
let loseResponse: boolean;

beforeEach(() => {
  vi.useFakeTimers();
  localStorage.clear();
  sessionStorage.clear();
  drafts = new Map();
  receipts = new Map();
  refuseWrites = false;
  writes = [];
  rejectSequenceCode = undefined;
  loseResponse = false;
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(SessionDispatcherService.method.batchGetDispatches, ({ commandIds }) =>
        create(SessionDispatcherService.method.batchGetDispatches.output, {
          results: commandIds.map((commandId) => {
            const text = receipts.get(commandId);
            if (text === undefined)
              return { commandId, result: { case: "notFound" as const, value: create(EmptySchema) } };
            return {
              commandId,
              result: {
                case: "dispatch" as const,
                value: {
                  commandId,
                  sessionId,
                  state: DeliveryState.QUEUED_IN_DISPATCHER,
                  operation: Operation.SUBMIT_INPUT,
                  receiptVersion: 1n,
                  command: { commandId, operation: { case: "submitInput" as const, value: { text } } },
                },
              },
            };
          }),
        })
      ),
      rpcRoute(AppService.method.listDrafts, () =>
        create(AppService.method.listDrafts.output, {
          accountKey: "test-operator",
          drafts: [...drafts].map(([revisionId, text]) => ({ revisionId, text })),
        })
      ),
      rpcRoute(AppService.method.writeDraft, (edit) => {
        writes.push(edit);
        if (refuseWrites) throw new ConnectError("write refused", Code.FailedPrecondition);
        if (edit.sequence && rejectSequenceCode) throw new ConnectError("sequence refused", rejectSequenceCode);
        drafts.delete(edit.baseRevisionId);
        if (edit.text) drafts.set(edit.sequence?.lastRevisionId ?? edit.revisionId, edit.text);
        if (loseResponse) throw new TypeError("connection lost after commit");
        return create(AppService.method.writeDraft.output);
      }),
    ])
  );
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it("keeps a failed Thread post available for retry without replacing the next message", async () => {
  const store = new ComposerDrafts({ kind: "authoredThread", id: "thread" });
  store.change("first");
  await vi.runAllTimersAsync();
  const first = store.getSnapshot().editor!;
  const post = store.post(async () => {
    await vi.runAllTimersAsync();
    throw new Error("post failed");
  });
  expect(store.getSnapshot().editor).toBeNull();
  store.change("next");
  await expect(post).rejects.toThrow("post failed");
  await vi.runAllTimersAsync();
  expect(store.getSnapshot().editor?.text).toBe("next");
  expect(drafts.get(first.revisionId)).toBe(first.text);
});

it("keeps the picker copy through missing and mismatched receipts, then retires only the exact sent draft", async () => {
  const store = new ComposerDrafts(target);
  store.change(" first input ");
  const first = store.getSnapshot().editor!;
  store.sent();
  expect(store.getSnapshot().editor).toBeNull();
  await vi.runOnlyPendingTimersAsync();
  expect([...drafts.values()]).toEqual([first.text]);
  receipts.set(first.revisionId, first.text.trim());
  store.change("different unsent draft");
  await vi.runOnlyPendingTimersAsync();
  expect([...drafts.values()]).toEqual([first.text, "different unsent draft"]);
  receipts.set(first.revisionId, first.text);
  store.refresh();
  await vi.runAllTimersAsync();
  expect([...drafts.values()]).toEqual(["different unsent draft"]);
  expect(store.getSnapshot().editor?.text).toBe("different unsent draft");
});

it("reconciles an already queued input after the local command and its echo are gone", async () => {
  const prior = crypto.randomUUID();
  drafts.set(prior, "already queued");
  receipts.set(prior, "already queued");
  const store = new ComposerDrafts(target);
  store.refresh();
  await vi.runAllTimersAsync();
  expect(writes).toMatchObject([{ baseRevisionId: prior, text: "" }]);
  expect(drafts.size).toBe(0);
});

it("rechecks receipts for outbox IDs observed after startup without looping on fresh arrays", async () => {
  const prior = crypto.randomUUID();
  drafts.set(prior, "already queued");
  let checks = 0;
  const store = new ComposerDrafts({
    kind: "session",
    id: sessionId,
    receipts: async function* (_sessionId, candidates) {
      checks++;
      for (const candidate of candidates) if (receipts.has(candidate.revisionId)) yield candidate.revisionId;
    },
  });
  store.refresh();
  await vi.runAllTimersAsync();
  expect(checks).toBe(1);
  expect(drafts.size).toBe(1);

  receipts.set(prior, "already queued");
  store.observeOutbox([prior]);
  store.observeOutbox([...new Set([prior])]);
  store.observeOutbox([prior]);
  await vi.runAllTimersAsync();

  expect(checks).toBe(2);
  expect(drafts.size).toBe(0);

  store.observeOutbox([prior]);
  store.observeOutbox([...new Set([prior])]);
  await vi.runAllTimersAsync();
  expect(checks).toBe(2);
});

it("rechecks an outbox ID that arrives while receipt reconciliation is in flight", async () => {
  const late = crypto.randomUUID();
  let releaseFirstCheck!: () => void;
  let markFirstCheckStarted!: () => void;
  const firstCheckGate = new Promise<void>((resolve) => {
    releaseFirstCheck = resolve;
  });
  const firstCheckStarted = new Promise<void>((resolve) => {
    markFirstCheckStarted = resolve;
  });
  let checks = 0;
  const store = new ComposerDrafts({
    kind: "session",
    id: sessionId,
    receipts: async function* (_sessionId, candidates) {
      checks++;
      if (checks === 1) {
        markFirstCheckStarted();
        await firstCheckGate;
      }
      for (const candidate of candidates) if (receipts.has(candidate.revisionId)) yield candidate.revisionId;
    },
  });

  store.refresh();
  await vi.advanceTimersByTimeAsync(0);
  await firstCheckStarted;
  drafts.set(late, "late outbox draft");
  receipts.set(late, "late outbox draft");
  store.observeOutbox([late]);
  releaseFirstCheck();
  await vi.runAllTimersAsync();

  expect(checks).toBe(2);
  expect(drafts.size).toBe(0);
});

it("replays a refused edit after a reload and starts a fresh writer for new edits", async () => {
  const first = new ComposerDrafts(target);
  first.change("one");
  const root = first.getSnapshot().editor!.revisionId;
  refuseWrites = true;
  await vi.runOnlyPendingTimersAsync();
  first.change("unsent");
  const child = first.getSnapshot().editor!.revisionId;
  expect(root[14]).toBe("8");
  expect(root.slice(0, -8)).toBe(child.slice(0, -8));
  expect(root).not.toBe(child);
  expect(first.getSnapshot().pendingSync).toBe("local");
  const restored = new ComposerDrafts(target);
  refuseWrites = false;
  rejectSequenceCode = Code.InvalidArgument;
  restored.refresh();
  await vi.runAllTimersAsync();
  expect(writes).toMatchObject([
    { revisionId: root },
    { sequence: { firstRevisionId: root, lastRevisionId: child } },
    { revisionId: root, text: "one" },
    { revisionId: child, baseRevisionId: root, text: "unsent" },
  ]);
  expect(restored.getSnapshot().editor?.text).toBe("unsent");
  restored.change("another edit");
  expect(restored.getSnapshot().editor!.revisionId.slice(0, -8)).not.toBe(root.slice(0, -8));
});

it("persists each keystroke and posts only the final text while a sibling pins the middle", async () => {
  const store = new ComposerDrafts(target);
  store.refresh();
  await vi.runAllTimersAsync();
  store.change("f");
  const first = store.getSnapshot().editor!;
  store.change("fi");
  const middle = store.getSnapshot().editor!;
  const sibling = new ComposerDrafts(target);
  sibling.open(middle);
  store.change("final");
  const last = store.getSnapshot().editor!;
  for (const draft of [first, middle, last]) {
    const key = `agentplane:drafts:test-operator:${sessionId}:${draft.revisionId}`;
    expect(JSON.parse(localStorage.getItem(key)!)).toMatchObject(draft);
  }
  await vi.runAllTimersAsync();
  expect(writes).toMatchObject([
    {
      sequence: { firstRevisionId: first.revisionId, lastRevisionId: last.revisionId },
      baseRevisionId: "",
      text: last.text,
    },
  ]);
  expect(writes[0]!.revisionId).toBe("");
  expect(store.getSnapshot().pendingSync).toBeNull();
  expect(sibling.getSnapshot().editor).toEqual(middle);
  sibling.change("fork");
  await vi.runAllTimersAsync();
  expect(writes[1]).toMatchObject({ baseRevisionId: middle.revisionId, text: "fork" });
  expect([...drafts.values()]).toEqual(["final", "fork"]);
});

it("retains a lost sequence and replays every original edge on overlap", async () => {
  const store = new ComposerDrafts(target);
  store.change("a");
  const first = store.getSnapshot().editor!;
  store.change("ab");
  const last = store.getSnapshot().editor!;
  loseResponse = true;
  await vi.runAllTimersAsync();
  expect(store.getSnapshot().pendingSync).toBe("local");
  expect(writes).toHaveLength(1);
  loseResponse = false;
  rejectSequenceCode = Code.Aborted;
  store.refresh();
  await vi.runAllTimersAsync();
  expect(writes[1]).toEqual(writes[0]);
  expect(writes.slice(2)).toMatchObject([
    { baseRevisionId: "", revisionId: first.revisionId, text: first.text },
    { baseRevisionId: first.revisionId, revisionId: last.revisionId, text: last.text },
  ]);
  expect(store.getSnapshot().pendingSync).toBeNull();
  expect([...drafts.values()]).toEqual(["ab"]);
});

it("never coalesces across roots, discarded drafts or branches", async () => {
  const store = new ComposerDrafts(target);
  store.change("one");
  const root = store.getSnapshot().editor!;
  store.open(null);
  store.change("another");
  const other = store.getSnapshot().editor!;
  store.change("");
  store.open(root);
  store.change("successor");
  await vi.runAllTimersAsync();
  expect(writes).toMatchObject([
    { revisionId: root.revisionId, text: root.text },
    { revisionId: other.revisionId, text: other.text },
    { baseRevisionId: other.revisionId, text: "" },
    { baseRevisionId: root.revisionId, text: "successor" },
  ]);
  expect([...drafts.values()]).toEqual(["successor"]);
});

it("keeps a newer edit when an earlier outbox transaction commits", () => {
  const store = new ComposerDrafts(target);
  store.change("sending");
  const first = store.getSnapshot().editor!;
  store.change("new edit");
  store.sent(first.revisionId);
  expect(store.getSnapshot().editor?.text).toBe("new edit");
});
