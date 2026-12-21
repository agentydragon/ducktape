// @vitest-environment happy-dom
import { create, fromBinary, toBinary, toJson } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { act } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { cleanupMounted, mountWithMantine } from "../../../../util/frontend/testing/react";
import { RenameThreadRequestSchema, ThreadMetadataSchema } from "../../app_service_pb";
import { connectProtoResponse } from "../testing/connect_proto";
import type { ThreadView } from "./client";
import { ThreadTitle } from "./thread_title";
import { threadView } from "./testing/state";

const fetchMock = vi.fn<(input: RequestInfo | URL, init?: RequestInit) => Promise<Response>>();

const renamePath = "/upstream/app/agentplane.app.AppService/RenameThread";
const THREAD: ThreadView = threadView({
  metadata: {
    threadId: "10000000-0000-4000-8000-000000000001",
    createdAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
    name: "Test stored name",
  },
  summary: { environment: { name: "title-test" } },
});
let container: HTMLDivElement;
beforeEach(() => {
  vi.stubGlobal("fetch", fetchMock);
  fetchMock.mockImplementation(async (input, init) => {
    const request = new Request(input, init);
    const body = fromBinary(RenameThreadRequestSchema, new Uint8Array(await request.arrayBuffer()));
    const metadata = create(ThreadMetadataSchema, { ...THREAD.metadata, threadId: body.threadId, name: body.name });
    return connectProtoResponse(toBinary(ThreadMetadataSchema, metadata));
  });
});
afterEach(async () => {
  await cleanupMounted();
  vi.clearAllMocks();
  vi.unstubAllGlobals();
});

async function render(thread: ThreadView | null): Promise<{
  input: HTMLInputElement;
  onRenamed: ReturnType<typeof vi.fn>;
  rerender: (next: ThreadView) => Promise<void>;
}> {
  const onRenamed = vi.fn();
  const view = (next: ThreadView | null) => (
    <ThreadTitle threadId={THREAD.metadata.threadId} thread={next} onRenamed={onRenamed} onError={() => {}} />
  );
  const mounted = await mountWithMantine(view(thread));
  container = mounted.container;
  const rerender = (next: ThreadView | null): Promise<void> => mounted.rerender(view(next));
  return { input: container.querySelector<HTMLInputElement>('input[aria-label="Thread name"]')!, onRenamed, rerender };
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

async function renames(): Promise<Array<{ path: string; method: string; body: unknown }>> {
  return Promise.all(
    fetchMock.mock.calls.map(async ([input, init]) => {
      const request = new Request(input, init);
      const body = fromBinary(RenameThreadRequestSchema, new Uint8Array(await request.arrayBuffer()));
      return {
        path: new URL(request.url).pathname,
        method: request.method,
        body: toJson(RenameThreadRequestSchema, body),
      };
    })
  );
}

it("waits for the thread before taking typing, with the thread id as its placeholder", async () => {
  const { input } = await render(null);

  expect(input.disabled).toBe(true);
  expect(input.placeholder).toBe(THREAD.metadata.threadId);
  expect(container.textContent).not.toContain(THREAD.metadata.threadId);
});

it("commits the trimmed name on Enter", async () => {
  const { input, onRenamed } = await render(THREAD);
  expect(container.textContent).not.toContain(THREAD.metadata.threadId);

  await type(input, "  Test typed name  ");
  await press(input, "Enter");

  expect(await renames()).toEqual([
    {
      path: renamePath,
      method: "POST",
      body: { threadId: THREAD.metadata.threadId, name: "Test typed name" },
    },
  ]);
  expect(onRenamed).toHaveBeenCalledWith(
    expect.objectContaining({ threadId: THREAD.metadata.threadId, name: "Test typed name" })
  );
});

it("puts the stored name back on Escape and sends nothing", async () => {
  const { input } = await render(THREAD);

  await type(input, "Test discarded name");
  await press(input, "Escape");
  expect(input.value).toBe("Test stored name");
  await act(async () => input.blur());

  expect(fetchMock).not.toHaveBeenCalled();
});

it("sends nothing when the committed name is the stored one", async () => {
  const { input } = await render(THREAD);

  await type(input, " Test stored name ");
  await press(input, "Enter");

  expect(fetchMock).not.toHaveBeenCalled();
});

it("keeps historical Thread names read only", async () => {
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

  expect(fetchMock).not.toHaveBeenCalled();
});

it("clears the name when a blank one is committed by moving away", async () => {
  const { input, onRenamed } = await render(THREAD);

  await type(input, "   ");
  await act(async () => input.blur());

  expect(await renames()).toEqual([
    {
      path: renamePath,
      method: "POST",
      body: { threadId: THREAD.metadata.threadId },
    },
  ]);
  expect(onRenamed).toHaveBeenCalledWith(expect.objectContaining({ threadId: THREAD.metadata.threadId }));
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
