import { appActionRendering } from "../actions/rendering/index";
import { ActionRenderingContext } from "../actions/rendering/dispatch";
import type * as ThreadClientModule from "../sessions/client";
// @vitest-environment happy-dom
import { create, toJson } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  EnvironmentPhase,
  EnvironmentDescriptorSchema,
  OperatingMode,
  type EnvironmentDescriptor,
} from "../../../environments/v1/environment_service_pb";

import { changedSandbox, readySandbox, type SandboxChanges } from "../testing/sandbox";
import { type JSX, act } from "react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { cleanupMounted, renderWithMantine } from "../../../../util/frontend/testing/react";

import { connectFetch } from "../testing/connect_fetch";
import { threadMetadataListResponse, threadMetadataWatch } from "../testing/thread_metadata";
import { FeedStatus, SessionSummarySchema } from "../../../history_service/api/history/history_service_pb";
import { SessionSchema } from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { HarnessAttachment_State } from "../../../harness_host/harness_host_pb";
import { HarnessState, LaunchOutcome, SetupState } from "../../../proto/session_pb";
import { RoutedThreadsLiveProvider } from "../sessions/live";
import { SandboxesLiveProvider } from "../sandboxes/live";
import { Sidebar } from "./sidebar";
import { threadViewRecorder } from "../sessions/thread_view_recorder";
import { ConnectionIndicator, DEGRADED_AFTER_MS } from "../transport/stream_status";
import { latestOn, reconnected, ServedWatch, serveEventStreams } from "../testing/watch";
import {
  environmentDownSession,
  observedHostedSession,
  threadView,
  type ThreadViewInit,
} from "../sessions/testing/state";

type ThreadView = ThreadClientModule.ThreadView;

const DISPATCHER = "/upstream/dispatcher/agentplane.runner_gateway.dispatcher.SessionDispatcher/";
const HISTORY = "/upstream/history/agentplane.history_service.HistoryService/";
const ENVIRONMENTS = "/upstream/environments/agentplane.environments.v1.EnvironmentService/";

const fetchMock = vi.hoisted(() => {
  const fetch = vi.fn<(input: RequestInfo | URL, init?: RequestInit) => Promise<Response>>();
  vi.stubGlobal("fetch", fetch);
  return fetch;
});

let container: HTMLDivElement;
beforeEach(() => vi.stubGlobal("fetch", fetchMock));
afterEach(async () => {
  await cleanupMounted();
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.clearAllMocks();
  window.localStorage.clear();
  vi.unstubAllGlobals();
});

function sandbox(name: string, overrides: SandboxChanges = {}): EnvironmentDescriptor {
  const uid = `00000000-0000-4000-8000-${name.padStart(12, "0").slice(-12)}`;
  return changedSandbox(readySandbox(name, uid), overrides);
}

function thread({ metadata = {}, summary = {}, ...init }: ThreadViewInit): ThreadView {
  const sandboxName = summary.environment?.name ?? "test-sandbox";
  const uid = summary.environment?.uid ?? sandbox(sandboxName).uid;
  const environment = Object.hasOwn(summary, "environment")
    ? summary.environment === undefined
      ? undefined
      : { uid, ...summary.environment }
    : { name: sandboxName, uid };
  const attachment = Object.hasOwn(summary, "attached") ? summary.attached : {};
  const attached =
    attachment === undefined
      ? undefined
      : {
          harnessState: HarnessState.UNSPECIFIED,
          setupState: SetupState.UNSPECIFIED,
          launchOutcome: LaunchOutcome.UNSPECIFIED,
          ...attachment,
        };
  return threadView({
    ...init,
    metadata: { archived: false, ...metadata },
    summary: {
      ...summary,
      environment,
      feedStatus: FeedStatus.ACTIVE,
      attached,
    },
  });
}

function sandboxThread(threadId: string, name: string, sandboxName: string): ThreadView {
  return thread({ metadata: { threadId, name }, summary: { environment: { name: sandboxName } } });
}

function LocationProbe(): JSX.Element {
  const location = useLocation();
  return <div data-testid="location">{location.pathname}</div>;
}

/** The server's end of the streams on one path: it writes down the latest connection. */
interface ThreadWatchEnd {
  served: ServedWatch[];
  pathname: string;
}

let listedThreads: ThreadView[] = [];
let sessionWatches: ServedWatch[] = [];

async function pushThreadChange(stream: ThreadWatchEnd, connected = true): Promise<void> {
  await act(async () => latestOn(stream.served, stream.pathname).send({ changed: {}, updatesConnected: connected }));
}

async function pushSessionChange(session: NonNullable<ThreadViewInit["session"]>): Promise<void> {
  const sessionId = session.sessionId;
  if (!sessionId) throw new Error("Expected a Session id");
  const updated = threadView({
    metadata: { threadId: sessionId },
    session,
  }).session;
  if (!updated) throw new Error("Expected Dispatcher Session activity");
  await act(async () => {
    latestOn(sessionWatches, `${DISPATCHER}WatchSessions`).send({
      session: toJson(SessionSchema, updated),
      resumeToken: "pushed-session",
    });
  });
}

async function pushSandboxChanges(
  stream: { served: ServedWatch[]; pathname: string },
  upserts: EnvironmentDescriptor[],
  removed: EnvironmentDescriptor[] = []
): Promise<void> {
  await act(async () => {
    const watch = latestOn(stream.served, stream.pathname);
    for (const row of upserts) watch.send({ upsert: toJson(EnvironmentDescriptorSchema, row) });
    for (const row of removed) watch.send({ removed: { uid: row.uid } });
  });
}

async function render(
  threads: ThreadView[],
  sandboxes: Record<string, EnvironmentDescriptor>,
  options: {
    initialPath?: string;
    settingsOpen?: boolean;
    open?: boolean;
    notices?: Record<
      string,
      {
        queued?: number;
        unacknowledged?: number;
        /** The delivery state of the latest notice, as the Dispatcher names it. */
        noticeState?: string;
        eligibleAt?: string;
        error?: string;
      }
    >;
  } = {}
): Promise<{
  onOpenSettings: ReturnType<typeof vi.fn>;
  onClose: ReturnType<typeof vi.fn>;
  stream: ThreadWatchEnd;
  sandboxStream: { served: ServedWatch[]; pathname: string };
  noticeSessionIds: string[];
}> {
  const noticeSessionIds: string[] = [];
  const threadServed: ServedWatch[] = [];
  sessionWatches = threadServed;
  const served = serveEventStreams(
    (stream) => {
      const { pathname } = stream.url;
      if (pathname === `${DISPATCHER}WatchMailboxStatus`) {
        const session = String(stream.request.sessionId ?? "");
        noticeSessionIds.push(session);
        const notice = options.notices?.[session];
        stream.send({
          status: notice
            ? {
                mailbox: { sessionId: session, mailboxId: session },
                unannouncedCount: String(notice.queued ?? 0),
                unacknowledgedCount: String((notice.queued ?? 0) + (notice.unacknowledged ?? 0)),
                ...(notice.eligibleAt && { noticeDueAt: notice.eligibleAt }),
                ...(notice.noticeState && {
                  latestNotice: { throughCursor: "1", state: notice.noticeState, reason: notice.error ?? "" },
                }),
              }
            : {},
        });
        return;
      }
      if (reconnected(served, stream)) return;
      if (pathname === `${ENVIRONMENTS}WatchEnvironments`) {
        stream.send({
          snapshot: {
            environments: Object.values(sandboxes).map((sandbox) => toJson(EnvironmentDescriptorSchema, sandbox)),
          },
        });
        stream.send({ snapshotComplete: {} });
        return;
      }
      throw new Error(`Unexpected event stream route: ${pathname}`);
    },
    undefined,
    (path) => path === `${DISPATCHER}WatchMailboxStatus` || path === `${ENVIRONMENTS}WatchEnvironments`
  );
  listedThreads = threads;
  const eventFetch = globalThis.fetch;
  vi.stubGlobal(
    "fetch",
    connectFetch((input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input), "http://test");
      if (url.pathname === "/upstream/app/agentplane.app.AppService/ListThreadMetadata" && init?.method === "POST") {
        return Promise.resolve(threadMetadataListResponse(listedThreads.map((row) => row.metadata)));
      }
      if (url.pathname === "/upstream/app/agentplane.app.AppService/WatchThreadMetadata" && init?.method === "POST") {
        const watch = threadMetadataWatch(String(input), init.signal ?? undefined);
        threadServed.push(watch);
        if (!reconnected(threadServed, watch)) watch.send({ changed: {}, updatesConnected: true });
        return Promise.resolve(watch.response);
      }
      if (url.pathname === `${ENVIRONMENTS}BatchGetEnvironmentResourceSummaries` && init?.method === "POST")
        return Promise.resolve(Response.json({ items: [] }));
      if (new Headers(init?.headers).get("Accept") === "application/connect+json") {
        const request = JSON.parse(String(init?.body)) as Record<string, unknown>;
        if (
          url.pathname === `${DISPATCHER}WatchSessions` ||
          url.pathname === `${DISPATCHER}WatchHistoricalThreads` ||
          url.pathname === `${HISTORY}WatchSessionSummaries`
        ) {
          const watch = new ServedWatch(String(input), init?.signal ?? undefined, { request });
          threadServed.push(watch);
          if (!reconnected(threadServed, watch)) {
            if (url.pathname === `${DISPATCHER}WatchSessions`) {
              for (const [index, candidate] of listedThreads.entries()) {
                if (candidate.session)
                  watch.send({
                    session: toJson(SessionSchema, candidate.session),
                    resumeToken: `test-session-${index}`,
                  });
              }
              watch.send({ caughtUp: {}, resumeToken: "test-snapshot-token" });
            } else if (url.pathname === `${DISPATCHER}WatchHistoricalThreads`) {
              watch.send({ caughtUp: {}, resumeToken: "test-historical-token" });
            } else {
              const selected = request.selected as { sessionIds?: string[] } | undefined;
              const ids = selected?.sessionIds ?? [];
              watch.send({
                snapshot: {
                  summaries: listedThreads
                    .filter((row) => ids.includes(row.metadata.threadId))
                    .map((row) => toJson(SessionSummarySchema, create(SessionSummarySchema, row.summary))),
                },
              });
            }
          }
          return Promise.resolve(watch.response);
        }
      }
      return eventFetch(input, init);
    })
  );
  fetchMock.mockImplementation((input: RequestInfo | URL, init?: RequestInit) => {
    const request = input instanceof Request ? input : new Request(new URL(String(input), "http://test"), init);
    const url = new URL(request.url);
    if (url.pathname === "/upstream/app/agentplane.app.AppService/ListModels") {
      return Promise.resolve(
        Response.json({
          models: [],
          harnesses: [
            { harness: "HARNESS_CLAUDE", models: [] },
            { harness: "HARNESS_CODEX", models: [] },
          ],
        })
      );
    }
    if (url.pathname === `${DISPATCHER}ArchiveSession` || url.pathname === `${DISPATCHER}UnarchiveSession`) {
      return Promise.resolve(new Response(null, { status: 204 }));
    }
    if (url.pathname === `${DISPATCHER}ListSubscriptions`) {
      return Promise.resolve(Response.json({ subscriptions: [] }));
    }
    throw new Error(`Unexpected request: ${request.method} ${url.pathname}`);
  });
  const onOpenSettings = vi.fn();
  const onClose = vi.fn();
  container = await renderWithMantine(
    <ActionRenderingContext.Provider value={appActionRendering}>
      <MemoryRouter initialEntries={[options.initialPath ?? "/"]}>
        <RoutedThreadsLiveProvider>
          <SandboxesLiveProvider>
            <ConnectionIndicator />
            <Sidebar
              settingsOpen={options.settingsOpen ?? false}
              onOpenSettings={onOpenSettings}
              open={options.open ?? false}
              onClose={onClose}
            />
            <Routes>
              <Route path="*" element={<LocationProbe />} />
            </Routes>
          </SandboxesLiveProvider>
        </RoutedThreadsLiveProvider>
      </MemoryRouter>
    </ActionRenderingContext.Provider>
  );
  return {
    onOpenSettings,
    onClose,
    stream: {
      served: threadServed,
      pathname: "/upstream/app/agentplane.app.AppService/WatchThreadMetadata",
    },
    sandboxStream: { served, pathname: `${ENVIRONMENTS}WatchEnvironments` },
    noticeSessionIds,
  };
}

function rows(): HTMLElement[] {
  return [...container.querySelectorAll<HTMLElement>('[role="button"]')];
}

function row(name: string): HTMLElement {
  const found = rows().find((candidate) => candidate.textContent?.includes(name));
  if (!found) throw new Error(`missing row ${name}`);
  return found;
}

function location(): string | null | undefined {
  return container.querySelector('[data-testid="location"]')?.textContent;
}

it("applies pushed renames and Sandbox state without marking a suspended harness live", async () => {
  const running = thread({
    metadata: {
      threadId: "t-1",
      name: "Before rename",
    },
    summary: {
      environment: {
        name: "test-sandbox",
      },
      attached: {
        harnessState: HarnessState.RUNNING,
      },
    },
  });
  const sandboxes = { "test-sandbox": sandbox("test-sandbox") };
  const { stream, sandboxStream } = await render([running], sandboxes, { initialPath: "/threads/t-1" });
  expect(container.querySelectorAll(".agentplane-thread-status-indicator[data-status='idle']")).toHaveLength(1);

  const renamed = { ...running, metadata: { ...running.metadata, name: "Renamed in another replica" } };
  listedThreads = [renamed];
  await pushThreadChange(stream);
  await pushSandboxChanges(sandboxStream, [
    sandbox("test-sandbox", {
      observedState: { operatingMode: OperatingMode.SUSPENDED, phase: EnvironmentPhase.SUSPENDED },
      kubernetesDiagnostics: { pod: undefined, recordStatus: {} },
    }),
    sandbox("test-threadless", { kubernetesDiagnostics: { pod: undefined } }),
  ]);
  await pushSessionChange(environmentDownSession("t-1"));
  expect(container.textContent).not.toContain("Before rename");
  expect(row(renamed.metadata.name!).className).toContain("current");
  expect(container.querySelector(".agentplane-thread-list-state-icon[data-status='suspended']")).not.toBeNull();
  expect(container.querySelectorAll(".agentplane-thread-status-indicator[data-status='idle']")).toHaveLength(0);
  expect(container.textContent).toContain("test-threadless");
  expect(fetchMock).not.toHaveBeenCalled();

  await pushSandboxChanges(sandboxStream, [], [sandbox("test-sandbox"), sandbox("test-threadless")]);
  expect(container.querySelector('a[href="/sandboxes/test-sandbox"]')).toBeNull();
  await act(async () => row(renamed.metadata.name!).click());
  expect(location()).toBe("/threads/t-1");
});

it("labels the last complete Sandbox inventory through partial and rejected replays", async () => {
  vi.useFakeTimers();
  const {
    sandboxStream: { served, pathname },
  } = await render([], { original: sandbox("original") });
  const mark = () => container.querySelector("button.agentplane-thread-list-state-icon")?.getAttribute("aria-label");
  const first = latestOn(served, pathname);
  const label = mark();
  expect(label).toMatch(/^Sandbox status: /);
  await act(async () => first.drop());
  const stale = label?.replace("Sandbox status: ", "Sandbox status: Last seen: ");
  expect(mark()).toBe(stale);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5000);
  });
  const partial = latestOn(served, pathname);
  const snapshot = { snapshot: { environments: [toJson(EnvironmentDescriptorSchema, sandbox("replacement"))] } };
  await act(async () => partial.send(snapshot));
  expect(mark()).toBe(stale);
  expect(container.textContent).not.toContain("replacement");
  await act(async () => partial.send({ removed: { uid: sandbox("original").uid } }));
  expect(mark()).toBe(stale);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5000);
  });
  const complete = latestOn(served, pathname);
  await act(async () => {
    complete.send(snapshot);
    complete.send({ snapshotComplete: {} });
  });
  expect(mark()).toBe(label);
  expect(container.textContent).toContain("replacement");
  expect(container.textContent).not.toContain("original");
});

it("shows chevrons in the shared status indicator when a fresh sidebar thread has an active turn", async () => {
  const active = thread({
    metadata: {
      threadId: "t-1",
      name: "Active thread",
    },
    summary: {
      environment: {
        name: "test-sandbox",
      },
      attached: {
        harnessState: HarnessState.STOPPED,
        activeTurnId: "",
      },
    },
    session: observedHostedSession("t-1", { activeTurnId: "turn-1" }),
  });
  const { stream } = await render([active], { "test-sandbox": sandbox("test-sandbox") });
  const indicator = container.querySelector('.agentplane-thread-status-indicator[aria-label^="Turn running"]');
  expect(indicator?.getAttribute("data-status")).toBe("running");
  expect(indicator?.querySelector("svg")).not.toBeNull();

  await pushThreadChange(stream, false);
  const stillCurrent = container.querySelector('.agentplane-thread-status-indicator[aria-label="Turn running"]');
  expect(stillCurrent?.getAttribute("data-status")).toBe("running");
});

it("keeps Dispatcher activity live while retained History rows reconnect", async () => {
  const threads = [
    thread({
      metadata: {
        threadId: "t-1",
        name: "Retained thread",
      },
      summary: {
        environment: {
          name: "test-sandbox",
        },
        attached: {
          harnessState: HarnessState.RUNNING,
        },
      },
    }),
  ];
  const sandboxes = { "test-sandbox": sandbox("test-sandbox") };
  vi.useFakeTimers({ now: new Date(2026, 0, 1, 17, 21, 4) });
  const { stream } = await render(threads, sandboxes);
  // A drop shorter than the grace is a blip, and changes nothing on screen.
  await act(async () => latestOn(stream.served, stream.pathname).drop());
  expect(container.querySelector("[data-connection]")).toBeNull();
  expect(container.querySelectorAll(".agentplane-thread-status-indicator[data-status='idle']")).toHaveLength(1);
  await act(async () => vi.advanceTimersByTime(DEGRADED_AFTER_MS));
  expect(container.querySelector('[data-connection="degraded"]')?.getAttribute("aria-label")).toMatch(
    /^Threads: reconnecting since 5 s ago \(.+\) · attempt 1 · test stream dropped$/
  );
  expect(container.textContent).toContain("Retained thread");
  expect(container.querySelectorAll(".agentplane-thread-status-indicator[data-status='idle']")).toHaveLength(1);

  await pushThreadChange(stream, false);
  expect(container.querySelector('[data-connection="stale"]')?.getAttribute("aria-label")).toContain(
    "thread updates disconnected"
  );
  expect(container.querySelectorAll(".agentplane-thread-status-indicator[data-status='idle']")).toHaveLength(1);

  listedThreads = [{ ...threads[0], metadata: { ...threads[0].metadata, name: "Current thread" } }];
  await pushThreadChange(stream, true);
  expect(container.textContent).not.toContain("Retained thread");
  expect(container.querySelector("[data-connection]")).toBeNull();
  expect(container.querySelectorAll(".agentplane-thread-status-indicator[data-status='idle']")).toHaveLength(1);
});

it("groups threads by sandbox, showing each group's state and name", async () => {
  await render(
    [
      sandboxThread("t-1", "List the repository files", "demo-a1b2"),
      sandboxThread("t-2", "Clean up the stale branch", "demo-a1b2"),
      thread({
        metadata: {
          threadId: "t-3",
          name: "Investigate flaky CI",
        },
        summary: {
          environment: {
            name: "prod-x7f2",
          },
        },
        session: environmentDownSession("t-3"),
      }),
    ],
    {
      "demo-a1b2": sandbox("demo-a1b2"),
      "prod-x7f2": sandbox("prod-x7f2", {
        observedState: { operatingMode: OperatingMode.SUSPENDED, phase: EnvironmentPhase.SUSPENDED },
        kubernetesDiagnostics: { pod: undefined },
      }),
    }
  );

  expect(container.textContent).toContain("demo-a1b2");
  expect(container.textContent).toContain("prod-x7f2");
  expect(container.textContent).toContain("List the repository files");
  expect(container.textContent).toContain("Investigate flaky CI");
  expect(
    row("Investigate flaky CI").querySelector(".agentplane-thread-status-indicator")?.getAttribute("aria-label")
  ).toBe("Environment down · Sandbox suspended");
});

it("opens retained Thread history even when its Sandbox is gone", async () => {
  await render([sandboxThread("t-1", "Why did the migration hang", "old-debug-3f9c")], {});

  const label = [...container.querySelectorAll(".agentplane-thread-list-group-name")].find(
    (node) => node.textContent === "old-debug-3f9c"
  );
  expect(label).toBeDefined();
  expect(container.querySelector('a[href="/sandboxes/old-debug-3f9c"]')).toBeNull();

  const readonlyRow = [...container.querySelectorAll(".agentplane-thread-list-row.readonly")].find((node) =>
    node.textContent?.includes("Why did the migration hang")
  );
  expect(readonlyRow).toBeDefined();
  expect(readonlyRow?.getAttribute("role")).toBe("button");
  await act(async () => (readonlyRow as HTMLElement).click());
  expect(location()).toBe("/threads/t-1");
});

it.each([
  ["a running Pod", {}, "ready"],
  [
    "a suspended Sandbox",
    {
      observedState: { operatingMode: OperatingMode.SUSPENDED, phase: EnvironmentPhase.SUSPENDED },
      kubernetesDiagnostics: { pod: undefined },
    },
    "suspended",
  ],
  [
    "a running Sandbox with no Pod yet",
    { observedState: { phase: EnvironmentPhase.CREATING }, kubernetesDiagnostics: { pod: undefined } },
    "pending",
  ],
  ["a Sandbox being deleted", { observedState: { phase: EnvironmentPhase.TEARING_DOWN } }, "gone"],
] as const)("marks a group's Sandbox by its status: %s", async (_name, overrides, status) => {
  const box = sandbox("test-marked", overrides);
  await render([], { [box.name]: box });
  expect(container.querySelector(`.agentplane-thread-list-state-icon[data-status='${status}']`)).not.toBeNull();
});

it("renders only a suspended Sandbox's name in its icon's gray, not the link blue", async () => {
  const running = sandbox("test-running");
  const suspended = sandbox("test-suspended", {
    observedState: { operatingMode: OperatingMode.SUSPENDED, phase: EnvironmentPhase.SUSPENDED },
    kubernetesDiagnostics: { pod: undefined },
  });
  await render([], { [running.name]: running, [suspended.name]: suspended });
  const link = (name: string): HTMLElement => {
    const node = container.querySelector<HTMLElement>(`a[href="/sandboxes/${name}"]`);
    if (!node) throw new Error(`missing Sandbox link ${name}`);
    return node;
  };
  const icon = container.querySelector<HTMLElement>(
    ".agentplane-thread-list-state-icon[data-status='suspended'] .agentplane-mark"
  );
  expect(icon?.style.color).toBeTruthy();
  expect(link("test-suspended").style.color).toBe(icon?.style.color);
  expect(link("test-running").style.color).toBe("");
});

it("dims only the rows of threads whose harness is stopped", async () => {
  await render(
    [
      thread({
        metadata: { threadId: "t-1", name: "Idle thread" },
        summary: {
          environment: { name: "test-sandbox" },
          attached: { harnessState: HarnessState.RUNNING },
          feedStatus: FeedStatus.ACTIVE,
        },
      }),
      thread({
        metadata: { threadId: "t-2", name: "Stopped thread" },
        summary: {
          environment: { name: "test-sandbox" },
          attached: { harnessState: HarnessState.RUNNING },
          feedStatus: FeedStatus.ACTIVE,
        },
        session: observedHostedSession("t-2", { harnessState: HarnessAttachment_State.DETACHED }),
      }),
    ],
    { "test-sandbox": sandbox("test-sandbox") }
  );
  expect(row("Stopped thread").className).toContain("stopped");
  expect(row("Idle thread").className).not.toContain("stopped");
});

it("opens the details of a provisioning Sandbox with no Threads", async () => {
  const pending = sandbox("test-provisioning", { kubernetesDiagnostics: { pod: undefined } });
  await render([], { [pending.name]: pending });
  expect(container.querySelector(".agentplane-thread-list-state-icon[data-status='pending']")).not.toBeNull();
  const link = container.querySelector('a[href="/sandboxes/test-provisioning"]');
  if (!(link instanceof HTMLAnchorElement)) throw new Error("missing provisioning Sandbox link");
  await act(async () => link.click());
  expect(location()).toBe("/sandboxes/test-provisioning");
});

it("links a Sandbox name to its details without changing Thread navigation", async () => {
  await render(
    [sandboxThread("t-1", "First thread", "demo-a1b2")],
    { "demo-a1b2": sandbox("demo-a1b2") },
    { initialPath: "/threads/t-1" }
  );
  const link = container.querySelector('a[href="/sandboxes/demo-a1b2"]');
  if (!(link instanceof HTMLAnchorElement)) throw new Error("missing Sandbox details link");
  expect(link.querySelector(".agentplane-thread-list-group-name")?.textContent).toBe("demo-a1b2");

  await act(async () => link.click());
  expect(location()).toBe("/sandboxes/demo-a1b2");

  await act(async () => row("First thread").click());
  expect(location()).toBe("/threads/t-1");
});

it("highlights only the current Sandbox group on its details route", async () => {
  const name = "demo a1b2";
  await render(
    [sandboxThread("t-1", "First thread", name)],
    { [name]: sandbox(name), other: sandbox("other") },
    { initialPath: "/sandboxes/demo%20a1b2?tab=status" }
  );
  const selected = container.querySelector<HTMLAnchorElement>('a[href="/sandboxes/demo%20a1b2"]');
  const other = container.querySelector<HTMLAnchorElement>('a[href="/sandboxes/other"]');
  expect(selected?.getAttribute("aria-current")).toBe("page");
  expect(selected?.closest(".agentplane-thread-list-group-label")?.classList.contains("current")).toBe(true);
  expect(other?.hasAttribute("aria-current")).toBe(false);
  expect(other?.closest(".agentplane-thread-list-group-label")?.classList.contains("current")).toBe(false);
  expect(row("First thread").classList.contains("current")).toBe(false);

  await act(async () => row("First thread").click());
  expect(selected?.hasAttribute("aria-current")).toBe(false);
  expect(selected?.closest(".agentplane-thread-list-group-label")?.classList.contains("current")).toBe(false);
  expect(row("First thread").classList.contains("current")).toBe(true);
});

it("opens the stable Thread route and highlights that Thread", async () => {
  await render(
    [sandboxThread("t-1", "First thread", "demo-a1b2"), sandboxThread("t-2", "Second thread", "demo-a1b2")],
    { "demo-a1b2": sandbox("demo-a1b2") },
    { initialPath: "/threads/t-2" }
  );

  expect(row("Second thread").className).toContain("current");
  expect(row("First thread").className).not.toContain("current");

  await act(async () => row("First thread").click());
  expect(location()).toBe("/threads/t-1");
});

it("ignores a late attachment lookup after selecting a different Session", async () => {
  await render(
    [sandboxThread("t-1", "First thread", "demo-a1b2"), sandboxThread("t-2", "Second thread", "demo-a1b2")],
    { "demo-a1b2": sandbox("demo-a1b2") }
  );
  let finish!: (value: Response) => void;
  fetchMock.mockReturnValueOnce(new Promise((resolve) => (finish = resolve)));
  await act(async () => row("First thread").click());
  expect(location()).toBe("/");
  await act(async () => row("Second thread").click());
  await act(async () => {
    finish(Response.json({ subscriptions: [{ source: { threads: { threadId: "late" } }, accepted: true }] }));
  });
  expect(location()).toBe("/threads/t-2");
});

it("hides archived threads until the switch is toggled, and archives a thread from its row action", async () => {
  await render(
    [
      sandboxThread("t-1", "Active thread", "demo-a1b2"),
      thread({
        metadata: {
          threadId: "t-2",
          name: "Old spike",
          archived: true,
        },
        summary: {
          environment: {
            name: "demo-a1b2",
          },
        },
      }),
    ],
    { "demo-a1b2": sandbox("demo-a1b2") }
  );

  expect(container.textContent).not.toContain("Old spike");
  expect(container.textContent).toContain("Show archived (1)");

  const toggle = container.querySelector('input[aria-label="Show archived threads"]');
  if (!(toggle instanceof HTMLInputElement)) throw new Error("missing archived switch");
  await act(async () => toggle.click());
  expect(container.textContent).toContain("Old spike");
  expect(container.querySelectorAll(".agentplane-thread-status-indicator[data-status='archived']")).toHaveLength(1);

  const archiveButton = container.querySelector('button[aria-label="Archive Active thread"]');
  if (!(archiveButton instanceof HTMLButtonElement)) throw new Error("missing archive button");
  await act(async () => archiveButton.click());
  const archiveCall = fetchMock.mock.calls.find(
    ([input, init]) =>
      new URL((input instanceof Request ? input : new Request(new URL(String(input), "http://test"), init)).url)
        .pathname === `${DISPATCHER}ArchiveSession`
  );
  expect(archiveCall).toBeDefined();
  if (!archiveCall) throw new Error("missing archive request");
  const archiveRequest =
    archiveCall[0] instanceof Request
      ? archiveCall[0]
      : new Request(new URL(String(archiveCall[0]), "http://test"), archiveCall[1]);
  expect(archiveRequest.method).toBe("POST");
  expect(await archiveRequest.json()).toEqual({ sessionId: "t-1" });
});

it("grows the window a page at a time and narrows it to a search", async () => {
  const threads = Array.from({ length: 51 }, (_, index) => {
    const row = sandboxThread(`t-${index}`, `Listed thread ${index}`, "demo");
    row.session!.createdAt = timestampFromDate(new Date(Date.parse("2026-01-01T00:00:00Z") - index * 1000));
    return row;
  });
  await render(threads, { demo: sandbox("demo") });
  expect(container.textContent).not.toContain("Listed thread 50");

  const more = [...container.querySelectorAll("button")].find((button) => button.textContent === "Show more threads");
  if (!more) throw new Error("missing show-more button");
  await act(async () => more.click());
  expect(container.textContent).toContain("Listed thread 50");
  expect(container.textContent).not.toContain("Show more threads");

  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  const search = container.querySelector('input[aria-label="Search threads"]');
  if (!(search instanceof HTMLInputElement)) throw new Error("missing search box");
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")?.set?.call(search, "thread 50");
    search.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await act(async () => vi.advanceTimersByTimeAsync(300));
  expect(container.textContent).toContain("Listed thread 50");
  expect(container.textContent).not.toContain("Listed thread 49");
});

it("keeps the open Thread in the list while it is archived and the archived switch is off", async () => {
  await render(
    [
      sandboxThread("t-1", "Active thread", "demo-a1b2"),
      thread({
        metadata: {
          threadId: "t-2",
          name: "Open archive",
          archived: true,
        },
        summary: {
          environment: {
            name: "demo-a1b2",
          },
        },
      }),
      thread({
        metadata: {
          threadId: "t-3",
          name: "Other archive",
          archived: true,
        },
        summary: {
          environment: {
            name: "demo-a1b2",
          },
        },
      }),
    ],
    { "demo-a1b2": sandbox("demo-a1b2") },
    { initialPath: "/threads/t-2" }
  );

  expect(row("Open archive").className).toContain("current");
  expect(container.textContent).not.toContain("Other archive");
  expect(container.textContent).toContain("Show archived (2)");

  await act(async () => row("Active thread").click());
  expect(container.textContent).not.toContain("Open archive");
});

it.each([
  {
    scenario: "an idle Session while its harness process remains running",
    name: "Live thread",
    attached: { harnessState: HarnessState.RUNNING },
    session: observedHostedSession("t-1"),
  },
  {
    scenario: "a reserved dormant Session before its first input",
    name: "Reserved thread",
    attached: { harnessState: HarnessState.STOPPED, launchOutcome: LaunchOutcome.PENDING },
    session: observedHostedSession("t-1", { harnessState: HarnessAttachment_State.DETACHED }),
  },
])("archives $scenario", async ({ name, attached, session }) => {
  await render(
    [
      thread({
        metadata: {
          threadId: "t-1",
          name,
        },
        summary: {
          environment: {
            name: "demo",
          },
          attached,
        },
        session,
      }),
    ],
    { demo: sandbox("demo") }
  );
  const archiveButton = container.querySelector(`button[aria-label="Archive ${name}"]`);
  if (!(archiveButton instanceof HTMLButtonElement)) throw new Error("missing archive button");
  expect(archiveButton.disabled).toBe(false);
  await act(async () => archiveButton.click());
  const archiveCall = fetchMock.mock.calls.find(
    ([input, init]) =>
      new URL((input instanceof Request ? input : new Request(new URL(String(input), "http://test"), init)).url)
        .pathname === `${DISPATCHER}ArchiveSession`
  );
  expect(archiveCall).toBeDefined();
});

it.each([
  [observedHostedSession("t-1", { activeTurnId: "turn-1" }), "Wait for the active turn to finish before archiving"],
  [observedHostedSession("t-1", { pendingCommands: 1 }), "Wait for pending commands to finish before archiving"],
  [observedHostedSession("t-1", { setup: SetupState.RUNNING }), "Wait for setup to finish before archiving"],
  [
    observedHostedSession("t-1", { harnessState: HarnessAttachment_State.STARTING }),
    "Wait for the harness to start before archiving",
  ],
  [{ sessionId: "t-1", status: { activity: undefined } }, "Wait for Session activity to be known before archiving"],
] as const)("blocks archiving while Dispatcher Session work is visible: %o", async (session, reason) => {
  await render(
    [
      thread({
        metadata: { threadId: "t-1", name: "Live thread" },
        summary: {
          environment: { name: "demo" },
          attached: { harnessState: HarnessState.STOPPED },
        },
        session,
      }),
    ],
    { demo: sandbox("demo") }
  );
  const archiveButton = container.querySelector(`button[aria-label="${reason} · Live thread"]`);
  if (!(archiveButton instanceof HTMLButtonElement)) throw new Error("missing blocked archive button");
  expect(archiveButton.disabled).toBe(true);
});

it("keeps the last snapshot when archiving fails and reports the error", async () => {
  await render([sandboxThread("t-1", "Keep this thread", "demo")], { demo: sandbox("demo") });
  fetchMock.mockResolvedValueOnce(Response.json({ detail: "Archive unavailable" }, { status: 503 }));
  const archiveButton = container.querySelector('button[aria-label="Archive Keep this thread"]');
  if (!(archiveButton instanceof HTMLButtonElement)) throw new Error("missing archive button");
  await act(async () => archiveButton.click());
  expect(row("Keep this thread")).toBeDefined();
  expect(container.textContent).toContain("Archive unavailable");
  expect(container.textContent).not.toContain("Show archived (1)");
});

function footerButton(label: string): HTMLButtonElement {
  const found = container.querySelector(`button[aria-label="${label}"]`);
  if (!(found instanceof HTMLButtonElement)) throw new Error(`missing ${label} button`);
  return found;
}

it("routes the footer icons to Sandboxes, All actions, and Settings", async () => {
  const { onOpenSettings } = await render([], {});

  await act(async () => footerButton("Sandboxes").click());
  expect(location()).toBe("/sandboxes");

  await act(async () => footerButton("All actions").click());
  expect(location()).toBe("/actions");

  await act(async () => footerButton("Settings").click());
  expect(onOpenSettings).toHaveBeenCalledOnce();
});

function sidebarWidth(): number {
  const nav = container.querySelector("nav.agentplane-sidebar");
  if (!(nav instanceof HTMLElement)) throw new Error("missing sidebar nav");
  return Number.parseInt(nav.style.width, 10);
}

function resizeHandle(): HTMLElement {
  const found = container.querySelector('[aria-label="Resize sidebar"]');
  if (!(found instanceof HTMLElement)) throw new Error("missing resize handle");
  return found;
}

it("defaults to 240px and widens on ArrowRight, narrows on ArrowLeft, from the resize handle", async () => {
  await render([], {});
  expect(sidebarWidth()).toBe(240);

  const handle = resizeHandle();
  await act(async () => handle.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true })));
  expect(sidebarWidth()).toBe(256);

  await act(async () => {
    handle.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowLeft", bubbles: true }));
    handle.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowLeft", bubbles: true }));
  });
  expect(sidebarWidth()).toBe(224);
});

it("clamps a dragged width to the [180, 480] range", async () => {
  await render([], {});
  const handle = resizeHandle();

  await act(async () => {
    handle.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, pointerId: 1, clientX: 0 }));
    handle.dispatchEvent(new PointerEvent("pointermove", { bubbles: true, pointerId: 1, clientX: -1000 }));
  });
  expect(sidebarWidth()).toBe(180);

  await act(async () => {
    handle.dispatchEvent(new PointerEvent("pointermove", { bubbles: true, pointerId: 1, clientX: 1000 }));
  });
  expect(sidebarWidth()).toBe(480);
});

it("persists the resized width across a remount", async () => {
  await render([], {});
  await act(async () =>
    resizeHandle().dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true }))
  );
  expect(sidebarWidth()).toBe(256);

  await cleanupMounted();
  await render([], {});
  expect(sidebarWidth()).toBe(256);
});

function closeButton(): HTMLElement {
  const found = container.querySelector('button[aria-label="Close navigation"]');
  if (!(found instanceof HTMLButtonElement)) throw new Error("missing close button");
  return found;
}

/** `Sidebar` reads the phone breakpoint itself via `matchMedia`, independent of the fixed 1024px
 * width happy-dom reports for `window.innerWidth` -- so a test picks phone-vs-desktop behavior by
 * stubbing this, not by resizing anything. */
function stubPhoneWidth(phone: boolean): void {
  vi.stubGlobal(
    "matchMedia",
    (query: string) =>
      ({
        matches: phone,
        media: query,
        addEventListener: () => {},
        removeEventListener: () => {},
      }) as unknown as MediaQueryList
  );
}

it("applies the open class only while open is true", async () => {
  await render([], {}, { open: false });
  expect(container.querySelector("nav.agentplane-sidebar")?.className).not.toContain("agentplane-sidebar-open");

  await cleanupMounted();
  await render([], {}, { open: true });
  expect(container.querySelector("nav.agentplane-sidebar")?.className).toContain("agentplane-sidebar-open");
});

it("closes on its own close button regardless of width, but on Escape only at phone width", async () => {
  stubPhoneWidth(false);
  const { onClose: desktopClose } = await render([], {}, { open: true });
  await act(async () => closeButton().click());
  expect(desktopClose).toHaveBeenCalledOnce();
  await act(async () => window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" })));
  expect(desktopClose).toHaveBeenCalledOnce();

  await cleanupMounted();
  stubPhoneWidth(true);
  const { onClose: phoneClose } = await render([], {}, { open: true });
  await act(async () => window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" })));
  expect(phoneClose).toHaveBeenCalledOnce();
});

it("closes the phone-width overlay, but leaves the desktop column open, on opening a thread, the Sandboxes stub, or a footer icon", async () => {
  for (const phone of [true, false]) {
    stubPhoneWidth(phone);
    const { onClose: closeOnOpenThread } = await render(
      [sandboxThread("t-1", "First thread", "demo-a1b2")],
      { "demo-a1b2": sandbox("demo-a1b2") },
      { open: true }
    );
    await act(async () => row("First thread").click());
    expect(closeOnOpenThread).toHaveBeenCalledTimes(phone ? 1 : 0);

    await cleanupMounted();
    const { onClose: closeOnFooter } = await render([], {}, { open: true });
    await act(async () => footerButton("Sandboxes").click());
    expect(closeOnFooter).toHaveBeenCalledTimes(phone ? 1 : 0);

    await cleanupMounted();
  }
});

it("keeps the scroll recorder in the lower-left sidebar across a threadless route", async () => {
  const startRecording = vi.spyOn(threadViewRecorder, "startRecording").mockImplementation(() => {});
  const stopRecording = vi.spyOn(threadViewRecorder, "stopRecording").mockReturnValue(null);
  await render([], {}, { initialPath: "/sandboxes", open: true });
  const footer = container.querySelector(".agentplane-sidebar-footer");
  const debug = footer?.querySelector<HTMLButtonElement>(
    '.agentplane-sidebar-recorder button[aria-label="Thread view recorder"]'
  );
  expect(debug).toBeTruthy();
  expect(debug?.querySelector("svg.tabler-icon-bug")).toBeTruthy();
  const clickMenu = async (text: string) => {
    const item = [...document.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].find(
      (element) => element.textContent === text
    );
    if (!item) throw new Error(`Missing ${text}`);
    await act(async () => item.click());
  };
  await act(async () => debug?.click());
  await clickMenu("Start recording");
  expect(startRecording).toHaveBeenCalledOnce();
  await act(async () =>
    footer?.querySelector<HTMLButtonElement>('button[aria-label="Thread view recorder (recording)"]')?.click()
  );
  await clickMenu("Mark a jump");
  await act(async () =>
    footer?.querySelector<HTMLButtonElement>('button[aria-label="Thread view recorder (recording)"]')?.click()
  );
  await clickMenu("Stop and download recording");
  expect(stopRecording).toHaveBeenCalledOnce();
});

it("counts each listed thread's unprocessed notifications and flags failed delivery without acknowledging any", async () => {
  const sandboxes = { box: sandbox("box") };
  const threads = [
    sandboxThread("00000000-0000-4000-8000-000000000001", "Three unprocessed thread", "box"),
    sandboxThread("00000000-0000-4000-8000-000000000002", "One unprocessed thread", "box"),
    sandboxThread("00000000-0000-4000-8000-000000000003", "Delivery-failed thread", "box"),
    sandboxThread("00000000-0000-4000-8000-000000000004", "Empty-inbox thread", "box"),
  ];
  const { noticeSessionIds } = await render(threads, sandboxes, {
    notices: {
      "00000000-0000-4000-8000-000000000001": {
        queued: 2,
        unacknowledged: 1,
        eligibleAt: "2026-01-01T00:05:00Z",
      },
      "00000000-0000-4000-8000-000000000002": { unacknowledged: 1, noticeState: "DELIVERY_STATE_RUNNER_ADMITTED" },
      "00000000-0000-4000-8000-000000000003": {
        queued: 1,
        noticeState: "DELIVERY_STATE_FAILED",
        error: "runner unreachable",
      },
      "00000000-0000-4000-8000-000000000004": { noticeState: "DELIVERY_STATE_RUNNER_ADMITTED" },
    },
  });
  await act(async () => {});
  expect(noticeSessionIds.sort()).toEqual(threads.map(({ metadata }) => metadata.threadId).sort());
  const badge = (name: string): [string | null, string | null] | undefined => {
    const element = row(name).querySelector(".agentplane-thread-list-row-notices");
    return element === null ? undefined : [element.getAttribute("data-state"), element.textContent];
  };
  // Queued and delivered-but-unacknowledged entries count alike: both still wait on the agent.
  expect(badge("Three unprocessed thread")).toEqual(["pending", "3"]);
  expect(badge("One unprocessed thread")).toEqual(["pending", "1"]);
  expect(badge("Delivery-failed thread")).toEqual(["error", "1"]);
  expect(badge("Empty-inbox thread")).toBeUndefined();
  // Viewing the list sends nothing back: only the agent acknowledges its inbox.
  expect(
    fetchMock.mock.calls.map(
      ([input]) => new URL(input instanceof Request ? input.url : String(input), "http://test").pathname
    )
  ).not.toContain(`${DISPATCHER}AcknowledgeMailbox`);
});
