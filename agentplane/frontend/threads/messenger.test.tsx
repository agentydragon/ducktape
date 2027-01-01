// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { cleanupMounted } from "../../../util/frontend/testing/react";
import {
  DispatchSchema,
  WatchSubscriptionsResponseSchema,
  type WatchSubscriptionsResponse,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { MessageSchema, ThreadSchema, type Message, type Thread } from "../../thread_service/api/threads_pb";
import { liveStream } from "../testing/stream_status";
import { mountWithTopbar } from "../testing/topbar";
import type { FrameHandlers, StreamConnection } from "../transport/stream_reader";
import { createAppQueryClient } from "../transport/query";
import { DEGRADED_AFTER_MS } from "../transport/stream_status";
import type * as IndexProviderModule from "./index_provider";
import { ThreadRoute } from "./messenger";
import type * as AttachmentsModule from "../thread_sessions/attachments";
import { pendingThread } from "../thread_sessions/attachments";
import type * as AuthoredClientModule from "./client";
import type * as ComposerDraftsModule from "../composer/drafts";
import type * as ConnectModule from "../transport/connect";
import type * as DispatcherModule from "../sessions/dispatcher_client";
import type { SessionListItem } from "../sessions/inventory";
import { observedHostedSession, sessionListFixture } from "../sessions/testing/state";

const mocks = vi.hoisted(() => ({
  messages: [] as FrameHandlers<{ thread: Thread; messages: Message[] }>[],
  delivery: [] as (FrameHandlers<WatchSubscriptionsResponse> & { onOpen?: () => void })[],
  setup: vi.fn<() => Promise<void>>(),
  publish: vi.fn<typeof AuthoredClientModule.publish>(),
  interrupt: vi.fn<typeof DispatcherModule.interruptTurn>(async () => create(DispatchSchema)),
  activity: null as { activity_current: boolean; sessionItems: SessionListItem[] } | null,
}));
vi.mock("./client", async (importOriginal) => ({
  ...(await importOriginal<typeof AuthoredClientModule>()),
  publish: mocks.publish,
}));
vi.mock("./message_sync", () => ({
  followMessages: (_id: string, _account: string | null, handlers: (typeof mocks.messages)[number]) => {
    mocks.messages.push(handlers);
    return () => {};
  },
}));
vi.mock("../thread_sessions/attachments", async (importOriginal) => ({
  ...(await importOriginal<typeof AttachmentsModule>()),
  setupThread: mocks.setup,
}));
// Drive connection and checkpoint events on the shared Session attachment watch.
vi.mock("../transport/connect", async (importOriginal) => ({
  ...(await importOriginal<typeof ConnectModule>()),
  followConnect: (_open: unknown, handlers: (typeof mocks.delivery)[number]) => {
    mocks.delivery.push(handlers);
    return () => {};
  },
}));
vi.mock("./index_provider", async (importOriginal) => ({
  ...(await importOriginal<typeof IndexProviderModule>()),
  useThreadSessions: () => [{ sessionId: SESSION_ID }],
}));
vi.mock("../sessions/dispatcher_client", async (importOriginal) => ({
  ...(await importOriginal<typeof DispatcherModule>()),
  interruptTurn: mocks.interrupt,
}));
vi.mock("../sessions/live", () => ({
  useAttachedSession: vi.fn(),
  useRequiredSessionsLive: () => ({ snapshot: mocks.activity, health: null, stream: liveStream("Threads") }),
}));
vi.mock("../composer/drafts", async (importOriginal) => ({
  ...(await importOriginal<typeof ComposerDraftsModule>()),
  useComposerDrafts: (): ComposerDraftsModule.ComposerDraftState => ({
    drafts: [],
    editor: null,
    notice: null,
    problem: null,
    pendingSync: null,
    verified: true,
    posting: false,
    post: vi.fn(),
    pickerOpen: false,
    setPickerOpen: vi.fn(),
    open: vi.fn(),
    change: vi.fn(),
    sent: vi.fn(),
  }),
}));

const THREAD_ID = "fake-authored-thread";
const SESSION_ID = "fake-attached-session";

beforeEach(() => {
  vi.useFakeTimers();
  mocks.messages.length = 0;
  mocks.delivery.length = 0;
  mocks.activity = null;
  mocks.interrupt.mockClear();
});
afterEach(async () => {
  await cleanupMounted();
  vi.useRealTimers();
  sessionStorage.clear();
});

async function render(): Promise<View> {
  return mountWithTopbar(
    <QueryClientProvider client={createAppQueryClient()}>
      <MemoryRouter initialEntries={[`/threads/${THREAD_ID}`]}>
        <Routes>
          <Route path="/threads/:threadId" element={<ThreadRoute />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>
  );
}

interface View {
  container: HTMLElement;
  title: HTMLElement;
}

/** What the page's skeletons wait for: in the topbar title, or elsewhere on the page. */
function waitingFor({ container, title }: View, where: "page" | "title"): (string | null)[] {
  return [...container.querySelectorAll('[role="status"][aria-busy="true"]')]
    .filter((node) => title.contains(node) === (where === "title"))
    .map((node) => node.getAttribute("aria-label"));
}

function editButton({ container }: View): HTMLButtonElement {
  return container.querySelector<HTMLButtonElement>('button[aria-label="Edit"]')!;
}

const LIVE: StreamConnection = { phase: "live", since: 0 };
function outage(): StreamConnection {
  return { phase: "reconnecting", since: Date.now(), attempt: 1, lastError: "fake watch failure" };
}

async function deliverMessages(connection: StreamConnection, ...bodies: string[]): Promise<void> {
  const handlers = mocks.messages.at(-1)!;
  await act(async () => {
    handlers.onConnection(connection);
    if (connection.phase === "live")
      await handlers.onFrame({
        thread: create(ThreadSchema, { threadId: THREAD_ID, agent: { name: "fake-agent" } }),
        messages: bodies.map((body, index) =>
          create(MessageSchema, { messageId: `fake-message-${index}`, position: BigInt(index + 1), revision: 1n, body })
        ),
      });
  });
}

/** The subscription watch opens, sends this Thread's subscription (if `accepted` is not "none"), and catches up. */
async function deliverSubscription(accepted: boolean | undefined | "none"): Promise<void> {
  const handlers = mocks.delivery.at(-1)!;
  await act(async () => {
    handlers.onOpen?.();
    handlers.onConnection(LIVE);
    if (accepted !== "none")
      await handlers.onFrame(
        create(WatchSubscriptionsResponseSchema, {
          frame: {
            case: "upsert",
            value: {
              subscriptionId: "fake-subscription",
              sessionId: SESSION_ID,
              source: { provider: { case: "threads", value: { threadId: THREAD_ID } } },
              accepted,
            },
          },
        })
      );
    await handlers.onFrame(create(WatchSubscriptionsResponseSchema, { frame: { case: "caughtUp", value: {} } }));
  });
}

/** Whether the messages or the subscription's state show as Last seen; undefined where nothing is shown. */
function lastSeen({ container }: View, of: "messages" | "subscription"): string | null | undefined {
  const fill = of === "messages" ? '[data-fill="true"]' : '[data-fill="false"]';
  return container.querySelector(`.agentplane-last-seen${fill}`)?.getAttribute("data-stale");
}

it("waits for its setup, then its messages and subscription, under skeletons rather than an empty state", async () => {
  sessionStorage.setItem(pendingThread(SESSION_ID), THREAD_ID);
  let finish = (): void => {};
  mocks.setup.mockReturnValue(new Promise<void>((resolve) => (finish = resolve)));
  const view = await render();
  expect(waitingFor(view, "page")).toEqual(["Waiting for Thread setup"]);
  expect(waitingFor(view, "title")).toEqual(["Waiting for Thread delivery"]);

  await act(async () => finish());
  expect(waitingFor(view, "page")).toEqual(["Waiting for Thread messages"]);
  expect(view.container.textContent).not.toMatch(/subscription/i);

  await deliverMessages(LIVE, "A fake first message");
  await deliverSubscription(true);
  expect(waitingFor(view, "page")).toEqual([]);
  expect(waitingFor(view, "title")).toEqual([]);
  expect(view.container.textContent).toContain("A fake first message");
  expect(lastSeen(view, "subscription")).toBeUndefined();
});

it("keeps its messages and subscription state under Last seen through an outage, until both watches catch up", async () => {
  const view = await render();
  await deliverMessages(LIVE, "A fake message kept through the outage");
  await deliverSubscription(undefined);
  expect(view.container.textContent).toContain("Waiting for notifications");
  expect(editButton(view).disabled).toBe(false);

  await deliverMessages(outage());
  await act(async () => mocks.delivery.at(-1)!.onConnection(outage()));
  // Controls wait for a current read at once; the content dims only after the topbar's grace.
  expect(editButton(view).disabled).toBe(true);
  expect(lastSeen(view, "messages")).toBe("false");
  await act(async () => vi.advanceTimersByTimeAsync(DEGRADED_AFTER_MS));
  expect(lastSeen(view, "messages")).toBe("true");
  expect(lastSeen(view, "subscription")).toBe("true");
  expect(view.container.textContent).toContain("A fake message kept through the outage");
  expect(view.container.textContent).toContain("Waiting for notifications");

  // The subscription was accepted while its watch was out.
  await deliverSubscription(true);
  await deliverMessages(LIVE, "A fake message kept through the outage");
  expect(lastSeen(view, "messages")).toBe("false");
  expect(lastSeen(view, "subscription")).toBeUndefined();
  expect(view.container.textContent).not.toContain("Waiting for notifications");
  expect(editButton(view).disabled).toBe(false);
});

it("says the Thread has no subscription only once its watch has caught up without one", async () => {
  const view = await render();
  await deliverMessages(LIVE);
  expect(waitingFor(view, "title")).toEqual(["Waiting for Thread delivery"]);
  expect(view.container.textContent).not.toContain("No subscription");

  await deliverSubscription("none");
  expect(waitingFor(view, "title")).toEqual([]);
  expect(view.container.textContent).toContain("No subscription");
});

it("holds Save edit while the edit is sent, then leaves editing", async () => {
  let saved = (): void => {};
  mocks.publish.mockReturnValue(new Promise<void>((resolve) => (saved = resolve)));
  const view = await render();
  await deliverMessages(LIVE, "A fake message to edit");
  await act(async () => editButton(view).click());
  const save = view.container.querySelector<HTMLButtonElement>('button[aria-label="Save edit"]')!;
  await act(async () => save.click());
  expect(mocks.publish).toHaveBeenCalledWith(
    THREAD_ID,
    expect.any(String),
    "A fake message to edit",
    expect.objectContaining({ messageId: "fake-message-0" })
  );
  expect(save.hasAttribute("data-loading")).toBe(true);

  await act(async () => saved());
  expect(view.container.querySelector('button[aria-label="Save edit"]')).toBeNull();
  expect(view.container.querySelector('button[aria-label="Send"]')?.hasAttribute("data-loading")).toBe(false);
});

it("interrupts only while both the attachment and the observed turn are current", async () => {
  const turn = "fake-observed-turn";
  mocks.activity = {
    activity_current: true,
    sessionItems: [
      sessionListFixture({
        metadata: { sessionId: SESSION_ID },
        session: observedHostedSession(SESSION_ID, { activeTurnId: turn }),
      }),
    ],
  };
  const { container } = await render();
  const interrupt = () => container.querySelector<HTMLButtonElement>('button[aria-label="Interrupt"]')!;
  await deliverMessages(LIVE);
  await deliverSubscription(true);
  expect(interrupt().disabled).toBe(false);
  await act(async () => interrupt().click());
  expect(mocks.interrupt).toHaveBeenCalledWith(SESSION_ID, expect.any(String), turn);

  const watch = mocks.delivery.at(-1)!;
  await act(async () => watch.onConnection(outage()));
  expect(interrupt().disabled).toBe(true);
  await act(async () => {
    watch.onOpen?.();
    watch.onConnection(LIVE);
    await watch.onFrame(
      create(WatchSubscriptionsResponseSchema, {
        frame: {
          case: "upsert",
          value: {
            subscriptionId: "fake-subscription",
            sessionId: SESSION_ID,
            source: { provider: { case: "threads", value: { threadId: THREAD_ID } } },
            accepted: true,
            cancelled: true,
          },
        },
      })
    );
  });
  expect(interrupt().disabled).toBe(true);
  await act(async () =>
    watch.onFrame(create(WatchSubscriptionsResponseSchema, { frame: { case: "caughtUp", value: {} } }))
  );
  expect(container.textContent).toContain("Delivery stopped");
  expect(interrupt().disabled).toBe(true);
  await act(async () => interrupt().click());
  expect(mocks.interrupt).toHaveBeenCalledTimes(1);
});
