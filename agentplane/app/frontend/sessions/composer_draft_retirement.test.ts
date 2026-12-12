// @vitest-environment happy-dom

import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { ComposerDrafts } from "./composer_drafts";

interface Saved {
  revisionId: string;
  text: string;
}

const threadId = "test-thread";
let drafts: Map<string, string>;
let receipts: Map<string, string>;
let refuseWrites: boolean;
let writes: Array<Saved & { baseRevisionId: string }>;

beforeEach(() => {
  vi.useFakeTimers();
  localStorage.clear();
  sessionStorage.clear();
  drafts = new Map();
  receipts = new Map();
  refuseWrites = false;
  writes = [];
  vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), window.location.href);
    if (url.pathname.endsWith("/dispatches:batchGet")) {
      const results = url.searchParams.getAll("commandIds").map((commandId) => {
        const text = receipts.get(commandId);
        if (text === undefined) return { commandId, notFound: {} };
        return {
          commandId,
          dispatch: {
            commandId,
            sessionId: threadId,
            state: "DELIVERY_STATE_QUEUED_IN_DISPATCHER",
            operation: "OPERATION_SUBMIT_INPUT",
            receiptVersion: "1",
            command: { commandId, submitInput: { text } },
          },
        };
      });
      return Promise.resolve(Response.json({ results }));
    }
    if (!url.pathname.endsWith("/drafts")) throw new Error("Unexpected request");
    if (init?.method === "POST") {
      const edit = JSON.parse(String(init.body)) as (typeof writes)[number];
      writes.push(edit);
      if (refuseWrites) return Promise.resolve(Response.json({ code: 9 }, { status: 400 }));
      drafts.delete(edit.baseRevisionId);
      if (edit.text) drafts.set(edit.revisionId, edit.text);
      return Promise.resolve(Response.json({}));
    }
    return Promise.resolve(
      Response.json({
        accountKey: "test-operator",
        drafts: [...drafts].map(([revisionId, text]) => ({ revisionId, text })),
      })
    );
  });
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it("keeps the picker copy through missing and mismatched receipts, then retires only the exact sent draft", async () => {
  const store = new ComposerDrafts(threadId);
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
  const store = new ComposerDrafts(threadId);
  store.refresh();
  await vi.runAllTimersAsync();
  expect(writes).toMatchObject([{ baseRevisionId: prior, text: "" }]);
  expect(drafts.size).toBe(0);
});

it("replays a refused edit after a reload and starts a fresh writer for new edits", async () => {
  const first = new ComposerDrafts(threadId);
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
  const restored = new ComposerDrafts(threadId);
  refuseWrites = false;
  restored.refresh();
  await vi.runAllTimersAsync();
  expect(writes.map((edit) => edit.revisionId)).toEqual([root, root, child]);
  expect(restored.getSnapshot().editor?.text).toBe("unsent");
  restored.change("another edit");
  expect(restored.getSnapshot().editor!.revisionId.slice(0, -8)).not.toBe(root.slice(0, -8));
});
