// @vitest-environment happy-dom
import { create, type MessageShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { cleanupMounted, mountWithMantine } from "../../../util/frontend/testing/react";
import { AppService, RenameSessionRequestSchema, SessionMetadataSchema } from "../../app/api/app_service_pb";
import { rpcFetch, rpcRoute } from "../testing/connect_fetch";
import { createAppQueryClient } from "../transport/query";
import { type SessionListItem } from "./inventory";
import { SessionRenameFailure, SessionTitle } from "./session_title";
import { sessionListFixture } from "./testing/state";

const SESSION: SessionListItem = sessionListFixture({
  metadata: {
    sessionId: "10000000-0000-4000-8000-000000000001",
    createdAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
    name: "Test stored name",
  },
  summary: { environment: { name: "title-test" } },
});
const renameRequests: MessageShape<typeof RenameSessionRequestSchema>[] = [];
let refusal: ConnectError | null = null;
let container: HTMLDivElement;
beforeEach(() => {
  renameRequests.length = 0;
  refusal = null;
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(AppService.method.renameSession, (body) => {
        renameRequests.push(body);
        if (refusal) throw refusal;
        return {
          metadata: create(SessionMetadataSchema, { ...SESSION.metadata, sessionId: body.sessionId, name: body.name }),
        };
      }),
    ])
  );
});
afterEach(async () => {
  await cleanupMounted();
  vi.unstubAllGlobals();
});

async function render(sessionItem: SessionListItem | null): Promise<{
  input: HTMLInputElement;
  onRenamed: ReturnType<typeof vi.fn>;
  rerender: (next: SessionListItem) => Promise<void>;
}> {
  const onRenamed = vi.fn();
  const client = createAppQueryClient();
  const view = (next: SessionListItem | null) => (
    <QueryClientProvider client={client}>
      <SessionTitle sessionId={SESSION.metadata.sessionId} sessionItem={next} onRenamed={onRenamed} />
      <SessionRenameFailure sessionId={SESSION.metadata.sessionId} />
    </QueryClientProvider>
  );
  const mounted = await mountWithMantine(view(sessionItem));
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

it("waits for the Session before taking typing, with the Session id as its placeholder", async () => {
  const { input } = await render(null);

  expect(input.disabled).toBe(true);
  expect(input.placeholder).toBe(SESSION.metadata.sessionId);
  expect(container.textContent).not.toContain(SESSION.metadata.sessionId);
});

it("focuses the field when its frame is pressed", async () => {
  const { input } = await render(SESSION);

  expect(document.activeElement).not.toBe(input);
  await act(async () => {
    input.parentElement?.dispatchEvent(new MouseEvent("mousedown", { bubbles: true }));
  });

  expect(document.activeElement).toBe(input);
});

it("commits the trimmed name on Enter", async () => {
  const { input, onRenamed } = await render(SESSION);
  expect(container.textContent).not.toContain(SESSION.metadata.sessionId);

  await type(input, "  Test typed name  ");
  await press(input, "Enter");

  expect(renameRequests).toEqual([
    create(RenameSessionRequestSchema, { sessionId: SESSION.metadata.sessionId, name: "Test typed name" }),
  ]);
  await vi.waitFor(() =>
    expect(onRenamed).toHaveBeenCalledWith(
      expect.objectContaining({ sessionId: SESSION.metadata.sessionId, name: "Test typed name" })
    )
  );
});

it("shows why a refused rename failed, and keeps the stored name", async () => {
  refusal = new ConnectError("Test rename refused", Code.FailedPrecondition);
  const { input, onRenamed } = await render(SESSION);

  await type(input, "Test refused name");
  await press(input, "Enter");

  await vi.waitFor(() =>
    expect(container.querySelector('[role="alert"]')?.textContent).toContain("Test rename refused")
  );
  expect(onRenamed).not.toHaveBeenCalled();
});

it("puts the stored name back on Escape and sends nothing", async () => {
  const { input } = await render(SESSION);

  await type(input, "Test discarded name");
  await press(input, "Escape");
  expect(input.value).toBe("Test stored name");
  await act(async () => input.blur());

  expect(renameRequests).toEqual([]);
});

it("sends nothing when the committed name is the stored one", async () => {
  const { input } = await render(SESSION);

  await type(input, " Test stored name ");
  await press(input, "Enter");

  expect(renameRequests).toEqual([]);
});

it("keeps historical Session names read only", async () => {
  const historical = sessionListFixture({
    metadata: { ...SESSION.metadata, name: "Historical name" },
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
  const { input, onRenamed } = await render(SESSION);

  await type(input, "   ");
  await act(async () => input.blur());

  expect(renameRequests).toEqual([create(RenameSessionRequestSchema, { sessionId: SESSION.metadata.sessionId })]);
  await vi.waitFor(() =>
    expect(onRenamed).toHaveBeenCalledWith(expect.objectContaining({ sessionId: SESSION.metadata.sessionId }))
  );
  expect(onRenamed.mock.calls[0]?.[0].name).toBeUndefined();
});

it("shows a rename from elsewhere unless a name is being typed", async () => {
  const { input, rerender } = await render(SESSION);

  await rerender(
    sessionListFixture({ metadata: { ...SESSION.metadata, name: "Test renamed elsewhere" }, summary: SESSION.summary })
  );
  expect(input.value).toBe("Test renamed elsewhere");

  await type(input, "Test typed name");
  await rerender(
    sessionListFixture({ metadata: { ...SESSION.metadata, name: "Test renamed again" }, summary: SESSION.summary })
  );
  expect(input.value).toBe("Test typed name");
});
