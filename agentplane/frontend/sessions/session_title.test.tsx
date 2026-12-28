// @vitest-environment happy-dom
import { create, type MessageShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { cleanupMounted, mountWithMantine } from "../../../util/frontend/testing/react";
import { AppService, RenameThreadRequestSchema, ThreadMetadataSchema } from "../../app/api/app_service_pb";
import { rpcFetch, rpcRoute } from "../testing/connect_fetch";
import { createAppQueryClient } from "../transport/query";
import { type SessionListItem } from "./inventory";
import { ThreadRenameFailure, ThreadTitle } from "./session_title";
import { threadView } from "./testing/state";

const THREAD: SessionListItem = threadView({
  metadata: {
    threadId: "10000000-0000-4000-8000-000000000001",
    createdAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
    name: "Test stored name",
  },
  summary: { environment: { name: "title-test" } },
});
const renameRequests: MessageShape<typeof RenameThreadRequestSchema>[] = [];
let refusal: ConnectError | null = null;
let container: HTMLDivElement;
beforeEach(() => {
  renameRequests.length = 0;
  refusal = null;
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(AppService.method.renameThread, (body) => {
        renameRequests.push(body);
        if (refusal) throw refusal;
        return {
          metadata: create(ThreadMetadataSchema, { ...THREAD.metadata, threadId: body.threadId, name: body.name }),
        };
      }),
    ])
  );
});
afterEach(async () => {
  await cleanupMounted();
  vi.unstubAllGlobals();
});

async function render(thread: SessionListItem | null): Promise<{
  input: HTMLInputElement;
  onRenamed: ReturnType<typeof vi.fn>;
  rerender: (next: SessionListItem) => Promise<void>;
}> {
  const onRenamed = vi.fn();
  const client = createAppQueryClient();
  const view = (next: SessionListItem | null) => (
    <QueryClientProvider client={client}>
      <ThreadTitle threadId={THREAD.metadata.threadId} thread={next} onRenamed={onRenamed} />
      <ThreadRenameFailure threadId={THREAD.metadata.threadId} />
    </QueryClientProvider>
  );
  const mounted = await mountWithMantine(view(thread));
  container = mounted.container;
  const rerender = (next: SessionListItem | null): Promise<void> => mounted.rerender(view(next));
  return { input: container.querySelector<HTMLInputElement>('input[aria-label="Session name"]')!, onRenamed, rerender };
}

async function type(input: HTMLInputElement, text: string): Promise<void> {
  await act(async () => {
    input.focus();
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")?.set?.call(input, text);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

async function press(input: HTMLInputElement, key: string): Promise<void> {
  await act(async () => {
    input.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true }));
  });
}

it("waits for the thread before taking typing, with the thread id as its placeholder", async () => {
  const { input } = await render(null);

  expect(input.disabled).toBe(true);
  expect(input.placeholder).toBe(THREAD.metadata.threadId);
  expect(container.textContent).not.toContain(THREAD.metadata.threadId);
});

it("focuses the field when its frame is pressed", async () => {
  const { input } = await render(THREAD);

  expect(document.activeElement).not.toBe(input);
  await act(async () => {
    input.parentElement?.dispatchEvent(new MouseEvent("mousedown", { bubbles: true }));
  });

  expect(document.activeElement).toBe(input);
});

it("commits the trimmed name on Enter", async () => {
  const { input, onRenamed } = await render(THREAD);
  expect(container.textContent).not.toContain(THREAD.metadata.threadId);

  await type(input, "  Test typed name  ");
  await press(input, "Enter");

  expect(renameRequests).toEqual([
    create(RenameThreadRequestSchema, { threadId: THREAD.metadata.threadId, name: "Test typed name" }),
  ]);
  await vi.waitFor(() =>
    expect(onRenamed).toHaveBeenCalledWith(
      expect.objectContaining({ threadId: THREAD.metadata.threadId, name: "Test typed name" })
    )
  );
});

it("shows why a refused rename failed, and keeps the stored name", async () => {
  refusal = new ConnectError("Test rename refused", Code.FailedPrecondition);
  const { input, onRenamed } = await render(THREAD);

  await type(input, "Test refused name");
  await press(input, "Enter");

  await vi.waitFor(() =>
    expect(container.querySelector('[role="alert"]')?.textContent).toContain("Test rename refused")
  );
  expect(onRenamed).not.toHaveBeenCalled();
});

it("puts the stored name back on Escape and sends nothing", async () => {
  const { input } = await render(THREAD);

  await type(input, "Test discarded name");
  await press(input, "Escape");
  expect(input.value).toBe("Test stored name");
  await act(async () => input.blur());

  expect(renameRequests).toEqual([]);
});

it("sends nothing when the committed name is the stored one", async () => {
  const { input } = await render(THREAD);

  await type(input, " Test stored name ");
  await press(input, "Enter");

  expect(renameRequests).toEqual([]);
});

it("keeps historical Session names read only", async () => {
  const historical = threadView({
    metadata: { ...THREAD.metadata, name: "Historical name" },
    summary: { environment: undefined },
    historical: true,
    session: undefined,
  });
  const { input } = await render(historical);

  expect(input.disabled).toBe(true);
  await type(input, "Changed name");
  await press(input, "Enter");

  expect(renameRequests).toEqual([]);
});

it("clears the name when a blank one is committed by moving away", async () => {
  const { input, onRenamed } = await render(THREAD);

  await type(input, "   ");
  await act(async () => input.blur());

  expect(renameRequests).toEqual([create(RenameThreadRequestSchema, { threadId: THREAD.metadata.threadId })]);
  await vi.waitFor(() =>
    expect(onRenamed).toHaveBeenCalledWith(expect.objectContaining({ threadId: THREAD.metadata.threadId }))
  );
  expect(onRenamed.mock.calls[0]?.[0].name).toBeUndefined();
});

it("shows a rename from elsewhere unless a name is being typed", async () => {
  const { input, rerender } = await render(THREAD);

  await rerender(
    threadView({ metadata: { ...THREAD.metadata, name: "Test renamed elsewhere" }, summary: THREAD.summary })
  );
  expect(input.value).toBe("Test renamed elsewhere");

  await type(input, "Test typed name");
  await rerender(threadView({ metadata: { ...THREAD.metadata, name: "Test renamed again" }, summary: THREAD.summary }));
  expect(input.value).toBe("Test typed name");
});
