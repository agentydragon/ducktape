// @vitest-environment happy-dom
import { appActionRendering } from "../actions/rendering/index";
import { ActionRenderingContext } from "../actions/rendering/dispatch";
import type { SessionListItem } from "../sessions/inventory";
import type { MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  EnvironmentPhase,
  EnvironmentService,
  OperatingMode,
  type EnvironmentDescriptor,
} from "../../controlplane/environments/api/environment_service_pb";

import { changedEnvironment, readyEnvironment, type EnvironmentChanges } from "../environments/testing/environment";
import { QueryClientProvider } from "@tanstack/react-query";
import { type JSX, act } from "react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import { cleanupMounted, renderWithMantine } from "../../../util/frontend/testing/react";
import { createAppQueryClient } from "../transport/query";

import { rpcRoute, rpcFetch } from "../testing/connect_fetch";
import { AppService } from "../../app/api/app_service_pb";
import { Code, ConnectError } from "@connectrpc/connect";
import { FeedStatus } from "../../history_service/api/history_service_pb";
import {
  SessionDispatcherService,
  DeliveryState,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { HarnessAttachment_State } from "../../harness_host/harness_host_pb";
import { HarnessState, LaunchOutcome, SetupState, Harness } from "../../proto/session_pb";
import { RoutedSessionsLiveProvider } from "../sessions/live";
import { EnvironmentsLiveProvider } from "../environments/live";
import { Sidebar } from "./sidebar";
import { sessionViewRecorder } from "../sessions/history/view_recorder";
import { sessionListWatchRoutes } from "../sessions/testing/session_list_watch_routes";
import { ConnectionIndicator } from "./connection_indicator";
import { DEGRADED_AFTER_MS } from "../transport/stream_status";
import { rpcWatchRoute, type ServedRpcWatch } from "../testing/rpc_watch";
import {
  environmentDownSession,
  observedHostedSession,
  sessionListFixture,
  type SessionListItemInit,
} from "../sessions/testing/state";

const dispatcher = SessionDispatcherService.method;
type SubscriptionList = MessageInitShape<typeof dispatcher.listSubscriptions.output>;
const listSubscriptions = vi.fn<() => Promise<SubscriptionList>>(async () => ({ subscriptions: [] }));
const archiveSession = vi.fn((_request: MessageInitShape<typeof dispatcher.archiveSession.input>) => ({}));
const acknowledgeMailbox = vi.fn(() => ({}));
const listModels = vi.fn(() => ({
  models: [],
  harnesses: [
    { harness: Harness.CLAUDE, models: [] },
    { harness: Harness.CODEX, models: [] },
  ],
}));
let container: HTMLDivElement;
afterEach(async () => {
  await cleanupMounted();
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.clearAllMocks();
  window.localStorage.clear();
  vi.unstubAllGlobals();
});

function makeEnvironment(name: string, overrides: EnvironmentChanges = {}): EnvironmentDescriptor {
  const uid = `00000000-0000-4000-8000-${name.padStart(12, "0").slice(-12)}`;
  return changedEnvironment(readyEnvironment(name, uid), overrides);
}

type SidebarSessionInit = Omit<SessionListItemInit, "summary"> & {
  summary?: Omit<NonNullable<SessionListItemInit["summary"]>, "environment"> & {
    /** The Session's Environment UID, or the name `makeEnvironment` derives it from. */
    environment?: { name?: string; uid?: string } | undefined;
  };
};

function sessionItem({ metadata = {}, summary = {}, ...init }: SidebarSessionInit): SessionListItem {
  const uid = summary.environment?.uid ?? makeEnvironment(summary.environment?.name ?? "test-environment").uid;
  const environment = Object.hasOwn(summary, "environment") && summary.environment === undefined ? undefined : { uid };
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
  return sessionListFixture({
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

function environmentSession(sessionId: string, name: string, environmentName: string): SessionListItem {
  return sessionItem({ metadata: { sessionId, name }, summary: { environment: { name: environmentName } } });
}

function LocationProbe(): JSX.Element {
  const location = useLocation();
  return <div data-testid="location">{location.pathname}</div>;
}

type SessionMetadataWatches = ServedRpcWatch<typeof AppService.method.watchSessionMetadata>[];
type InventoryWatches = ServedRpcWatch<typeof EnvironmentService.method.watchEnvironments>[];
let listedSessions: SessionListItem[] = [];
let sessionWatches: ServedRpcWatch<typeof dispatcher.watchSessions>[] = [];

/** Send every listed Session, then caughtUp: a connection's opening, or a batch of changes. */
function sendListedSessions(watch: SessionMetadataWatches[number], connected: boolean): void {
  for (const row of listedSessions)
    watch.send({ frame: { case: "upsert", value: row.metadata }, updatesConnected: connected });
  watch.send({ frame: { case: "caughtUp", value: {} }, updatesConnected: connected });
}

async function pushMetadataChange(stream: SessionMetadataWatches, connected = true): Promise<void> {
  await act(async () => sendListedSessions(stream.at(-1)!, connected));
}

async function pushSessionChange(session: NonNullable<SessionListItemInit["session"]>): Promise<void> {
  const sessionId = session.sessionId;
  if (!sessionId) throw new Error("Expected a Session id");
  const updated = sessionListFixture({
    metadata: { sessionId: sessionId },
    session,
  }).session;
  if (!updated) throw new Error("Expected Dispatcher Session activity");
  await act(async () => {
    sessionWatches.at(-1)!.send({
      frame: { case: "session", value: updated },
      resumeToken: "pushed-session",
    });
  });
}

async function pushEnvironmentChanges(
  stream: InventoryWatches,
  upserts: EnvironmentDescriptor[],
  removed: EnvironmentDescriptor[] = []
): Promise<void> {
  await act(async () => {
    const watch = stream.at(-1)!;
    for (const row of upserts) watch.send({ frame: { case: "upsert", value: row } });
    for (const row of removed) watch.send({ frame: { case: "removed", value: { uid: row.uid } } });
  });
}

async function render(
  sessions: SessionListItem[],
  environments: Record<string, EnvironmentDescriptor>,
  options: {
    initialPath?: string;
    pageSize?: number;
    settingsOpen?: boolean;
    open?: boolean;
    notices?: Record<
      string,
      {
        queued?: number;
        unacknowledged?: number;
        /** The delivery state of the latest notice, as the Dispatcher names it. */
        noticeState?: DeliveryState;
        eligibleAt?: string;
        error?: string;
      }
    >;
  } = {}
): Promise<{
  onOpenSettings: ReturnType<typeof vi.fn>;
  onClose: ReturnType<typeof vi.fn>;
  stream: SessionMetadataWatches;
  environmentStream: InventoryWatches;
  noticeSessionIds: string[];
}> {
  const noticeSessionIds: string[] = [];
  listedSessions = sessions;
  const mailboxes = rpcWatchRoute(dispatcher.watchMailboxStatus, (watch) => {
    const session = watch.request.sessionId;
    noticeSessionIds.push(session);
    const notice = options.notices?.[session];
    watch.send({
      frame: {
        case: "status",
        value: notice
          ? {
              mailbox: { sessionId: session, mailboxId: session },
              unannouncedCount: BigInt(notice.queued ?? 0),
              unacknowledgedCount: BigInt((notice.queued ?? 0) + (notice.unacknowledged ?? 0)),
              noticeDueAt: notice.eligibleAt ? timestampFromDate(new Date(notice.eligibleAt)) : undefined,
              latestNotice: notice.noticeState
                ? { throughCursor: 1n, state: notice.noticeState, reason: notice.error ?? "" }
                : undefined,
            }
          : {},
      },
    });
  });
  const inventory = rpcWatchRoute(EnvironmentService.method.watchEnvironments, (watch) => {
    if (inventory.served.some((previous) => previous.dropped)) return;
    for (const value of Object.values(environments)) watch.send({ frame: { case: "upsert", value } });
    watch.send({ frame: { case: "caughtUp", value: {} } });
  });
  const metadata = rpcWatchRoute(AppService.method.watchSessionMetadata, (watch) => {
    if (!metadata.served.some((previous) => previous.dropped)) sendListedSessions(watch, true);
  });
  const listRoutes = sessionListWatchRoutes(() => listedSessions);
  sessionWatches = listRoutes.sessions;
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      mailboxes.route,
      inventory.route,
      metadata.route,
      ...listRoutes.routes,
      rpcWatchRoute(EnvironmentService.method.watchEnvironmentResourceSummaries, (watch) => watch.send({ items: [] }))
        .route,
      rpcRoute(AppService.method.listModels, listModels),
      rpcRoute(dispatcher.archiveSession, archiveSession),
      rpcRoute(dispatcher.unarchiveSession, () => ({})),
      rpcRoute(dispatcher.listSubscriptions, listSubscriptions),
      rpcRoute(dispatcher.acknowledgeMailbox, acknowledgeMailbox),
    ])
  );
  const onOpenSettings = vi.fn();
  const onClose = vi.fn();
  container = await renderWithMantine(
    <QueryClientProvider client={createAppQueryClient()}>
      <ActionRenderingContext.Provider value={appActionRendering}>
        <MemoryRouter initialEntries={[options.initialPath ?? "/"]}>
          <RoutedSessionsLiveProvider pageSize={options.pageSize}>
            <EnvironmentsLiveProvider>
              <ConnectionIndicator changes={[]} />
              <Sidebar
                settingsOpen={options.settingsOpen ?? false}
                onOpenSettings={onOpenSettings}
                open={options.open ?? false}
                onClose={onClose}
              />
              <Routes>
                <Route path="*" element={<LocationProbe />} />
              </Routes>
            </EnvironmentsLiveProvider>
          </RoutedSessionsLiveProvider>
        </MemoryRouter>
      </ActionRenderingContext.Provider>
    </QueryClientProvider>
  );
  return {
    onOpenSettings,
    onClose,
    stream: metadata.served,
    environmentStream: inventory.served,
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

it("applies pushed renames and Environment state without marking a suspended harness live", async () => {
  const running = sessionItem({
    metadata: {
      sessionId: "t-1",
      name: "Before rename",
    },
    summary: {
      environment: {
        name: "test-environment",
      },
      attached: {
        harnessState: HarnessState.RUNNING,
      },
    },
  });
  const environments = { "test-environment": makeEnvironment("test-environment") };
  const { stream, environmentStream } = await render([running], environments, { initialPath: "/sessions/t-1" });
  expect(container.querySelectorAll(".agentplane-session-status-indicator[data-status='idle']")).toHaveLength(1);

  const renamed = { ...running, metadata: { ...running.metadata, name: "Renamed in another replica" } };
  listedSessions = [renamed];
  await pushMetadataChange(stream);
  await pushEnvironmentChanges(environmentStream, [
    makeEnvironment("test-environment", {
      observedState: { operatingMode: OperatingMode.SUSPENDED, phase: EnvironmentPhase.SUSPENDED, conditions: [] },
      kubernetesDiagnostics: { pod: undefined },
    }),
    makeEnvironment("test-sessionless", { kubernetesDiagnostics: { pod: undefined } }),
  ]);
  await pushSessionChange(environmentDownSession("t-1"));
  expect(container.textContent).not.toContain("Before rename");
  expect(row(renamed.metadata.name!).className).toContain("current");
  expect(container.querySelector(".agentplane-sidebar-list-state-icon[data-status='suspended']")).not.toBeNull();
  expect(container.querySelectorAll(".agentplane-session-status-indicator[data-status='idle']")).toHaveLength(0);
  expect(container.textContent).toContain("test-sessionless");
  expect(listModels).not.toHaveBeenCalled();
  expect(listSubscriptions).not.toHaveBeenCalled();
  expect(archiveSession).not.toHaveBeenCalled();

  await pushEnvironmentChanges(
    environmentStream,
    [],
    [makeEnvironment("test-environment"), makeEnvironment("test-sessionless")]
  );
  expect(container.querySelector('a[href="/environments/test-environment"]')).toBeNull();
  await act(async () => row(renamed.metadata.name!).click());
  expect(location()).toBe("/sessions/t-1");
});

it("labels the last complete Environment inventory through partial and rejected replays", async () => {
  vi.useFakeTimers();
  const { environmentStream: served } = await render([], { original: makeEnvironment("original") });
  const mark = () => container.querySelector("button.agentplane-sidebar-list-state-icon")?.getAttribute("aria-label");
  const first = served.at(-1)!;
  const label = mark();
  expect(label).toMatch(/^Environment status: /);
  await act(async () => first.drop());
  const stale = label?.replace("Environment status: ", "Environment status: Last seen: ");
  expect(mark()).toBe(stale);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5000);
  });
  const partial = served.at(-1)!;
  await act(async () => partial.send({ frame: { case: "upsert", value: makeEnvironment("replacement") } }));
  expect(mark()).toBe(stale);
  expect(container.textContent).not.toContain("replacement");
  await act(async () => partial.send({ frame: { case: "removed", value: { uid: makeEnvironment("original").uid } } }));
  expect(mark()).toBe(stale);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5000);
  });
  const complete = served.at(-1)!;
  await act(async () => {
    complete.send({ frame: { case: "upsert", value: makeEnvironment("replacement") } });
    complete.send({ frame: { case: "caughtUp", value: {} } });
  });
  expect(mark()).toBe(label);
  expect(container.textContent).toContain("replacement");
  expect(container.textContent).not.toContain("original");
});

it("marks a group whose Environment the inventory has not shown with a dot named for its watch, until it answers", async () => {
  vi.useFakeTimers();
  const { environmentStream: served } = await render(
    [environmentSession("t-1", "Test unlisted session", "test-unlisted-environment")],
    {}
  );
  const group = () => container.querySelector(".agentplane-sidebar-list-group-label")!;
  const waiting = () => group().querySelector('[role="status"][aria-label="Waiting for Environments"]');
  expect(group().querySelector('[data-status="gone"]')).not.toBeNull();
  expect(waiting()).toBeNull();

  await act(async () => served.at(-1)!.drop());
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5000);
  });
  expect(waiting()).not.toBeNull();
  expect(group().querySelector('[data-status="gone"]')).toBeNull();
  expect(container.textContent).toContain("Test unlisted session");
});

it("shows chevrons in the shared status indicator when a fresh sidebar session has an active turn", async () => {
  const active = sessionItem({
    metadata: {
      sessionId: "t-1",
      name: "Active session",
    },
    summary: {
      environment: {
        name: "test-environment",
      },
      attached: {
        harnessState: HarnessState.STOPPED,
        activeTurnId: "",
      },
    },
    session: observedHostedSession("t-1", { activeTurnId: "turn-1" }),
  });
  const { stream } = await render([active], { "test-environment": makeEnvironment("test-environment") });
  const indicator = container.querySelector('.agentplane-session-status-indicator[aria-label^="Turn running"]');
  expect(indicator?.getAttribute("data-status")).toBe("running");
  expect(indicator?.querySelector("svg")).not.toBeNull();

  await pushMetadataChange(stream, false);
  const stillCurrent = container.querySelector('.agentplane-session-status-indicator[aria-label="Turn running"]');
  expect(stillCurrent?.getAttribute("data-status")).toBe("running");
});

it("keeps Dispatcher activity live while retained History rows reconnect", async () => {
  const sessions = [
    sessionItem({
      metadata: {
        sessionId: "t-1",
        name: "Retained session",
      },
      summary: {
        environment: {
          name: "test-environment",
        },
        attached: {
          harnessState: HarnessState.RUNNING,
        },
      },
    }),
  ];
  const environments = { "test-environment": makeEnvironment("test-environment") };
  vi.useFakeTimers({ now: new Date(2026, 0, 1, 17, 21, 4) });
  const { stream } = await render(sessions, environments);
  // A drop shorter than the grace is a blip, and changes nothing on screen.
  await act(async () => stream.at(-1)!.drop());
  expect(container.querySelector("[data-connection]")).toBeNull();
  expect(container.querySelectorAll(".agentplane-session-status-indicator[data-status='idle']")).toHaveLength(1);
  await act(async () => vi.advanceTimersByTime(DEGRADED_AFTER_MS));
  expect(container.querySelector('[data-connection="degraded"]')?.getAttribute("aria-label")).toMatch(
    /^Sessions: reconnecting since 5 s ago \(.+\) · attempt 1 · \[unavailable\] test stream dropped$/
  );
  expect(container.textContent).toContain("Retained session");
  expect(container.querySelectorAll(".agentplane-session-status-indicator[data-status='idle']")).toHaveLength(1);

  await pushMetadataChange(stream, false);
  expect(container.querySelector('[data-connection="stale"]')?.getAttribute("aria-label")).toContain(
    "Session updates disconnected"
  );
  expect(container.querySelectorAll(".agentplane-session-status-indicator[data-status='idle']")).toHaveLength(1);

  listedSessions = [{ ...sessions[0], metadata: { ...sessions[0].metadata, name: "Current session" } }];
  await pushMetadataChange(stream, true);
  expect(container.textContent).not.toContain("Retained session");
  expect(container.querySelector("[data-connection]")).toBeNull();
  expect(container.querySelectorAll(".agentplane-session-status-indicator[data-status='idle']")).toHaveLength(1);
});

it("groups sessions by environment, showing each group's state and name", async () => {
  await render(
    [
      environmentSession("t-1", "List the repository files", "demo-a1b2"),
      environmentSession("t-2", "Clean up the stale branch", "demo-a1b2"),
      sessionItem({
        metadata: {
          sessionId: "t-3",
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
      "demo-a1b2": makeEnvironment("demo-a1b2"),
      "prod-x7f2": makeEnvironment("prod-x7f2", {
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
    row("Investigate flaky CI").querySelector(".agentplane-session-status-indicator")?.getAttribute("aria-label")
  ).toBe("Environment suspended");
});

it("opens retained Session history even when its Environment is gone, naming it by short UID", async () => {
  await render([environmentSession("t-1", "Why did the migration hang", "old-debug-3f9c")], {});

  const label = [...container.querySelectorAll(".agentplane-sidebar-list-group-name")].find(
    (node) => node.textContent === makeEnvironment("old-debug-3f9c").uid.slice(0, 8)
  );
  expect(label).toBeDefined();
  expect(container.querySelector('a[href="/environments/old-debug-3f9c"]')).toBeNull();

  const readonlyRow = [...container.querySelectorAll(".agentplane-sidebar-list-row.readonly")].find((node) =>
    node.textContent?.includes("Why did the migration hang")
  );
  expect(readonlyRow).toBeDefined();
  expect(readonlyRow?.getAttribute("role")).toBe("button");
  await act(async () => (readonlyRow as HTMLElement).click());
  expect(location()).toBe("/sessions/t-1");
});

it.each([
  ["a running Pod", {}, "ready"],
  [
    "a suspended Environment",
    {
      observedState: { operatingMode: OperatingMode.SUSPENDED, phase: EnvironmentPhase.SUSPENDED },
      kubernetesDiagnostics: { pod: undefined },
    },
    "suspended",
  ],
  [
    "a running Environment with no Pod yet",
    { observedState: { phase: EnvironmentPhase.CREATING }, kubernetesDiagnostics: { pod: undefined } },
    "pending",
  ],
  ["an Environment being deleted", { observedState: { phase: EnvironmentPhase.TEARING_DOWN } }, "gone"],
] as const)("marks a group's Environment by its status: %s", async (_name, overrides, status) => {
  const box = makeEnvironment("test-marked", overrides);
  await render([], { [box.name]: box });
  expect(container.querySelector(`.agentplane-sidebar-list-state-icon[data-status='${status}']`)).not.toBeNull();
});

it("renders only a suspended Environment's name in its icon's gray, not the link blue", async () => {
  const running = makeEnvironment("test-running");
  const suspended = makeEnvironment("test-suspended", {
    observedState: { operatingMode: OperatingMode.SUSPENDED, phase: EnvironmentPhase.SUSPENDED },
    kubernetesDiagnostics: { pod: undefined },
  });
  await render([], { [running.name]: running, [suspended.name]: suspended });
  const link = (name: string): HTMLElement => {
    const node = container.querySelector<HTMLElement>(`a[href="/environments/${name}"]`);
    if (!node) throw new Error(`missing Environment link ${name}`);
    return node;
  };
  const icon = container.querySelector<HTMLElement>(
    ".agentplane-sidebar-list-state-icon[data-status='suspended'] .agentplane-mark"
  );
  expect(icon?.style.color).toBeTruthy();
  expect(link("test-suspended").style.color).toBe(icon?.style.color);
  expect(link("test-running").style.color).toBe("");
});

it("dims only the rows of sessions whose harness is stopped", async () => {
  await render(
    [
      sessionItem({
        metadata: { sessionId: "t-1", name: "Idle session" },
        summary: {
          environment: { name: "test-environment" },
          attached: { harnessState: HarnessState.RUNNING },
          feedStatus: FeedStatus.ACTIVE,
        },
      }),
      sessionItem({
        metadata: { sessionId: "t-2", name: "Stopped session" },
        summary: {
          environment: { name: "test-environment" },
          attached: { harnessState: HarnessState.RUNNING },
          feedStatus: FeedStatus.ACTIVE,
        },
        session: observedHostedSession("t-2", { harnessState: HarnessAttachment_State.DETACHED }),
      }),
    ],
    { "test-environment": makeEnvironment("test-environment") }
  );
  expect(row("Stopped session").className).toContain("stopped");
  expect(row("Idle session").className).not.toContain("stopped");
});

it("opens the details of a provisioning Environment with no Sessions", async () => {
  const pending = makeEnvironment("test-provisioning", { kubernetesDiagnostics: { pod: undefined } });
  await render([], { [pending.name]: pending });
  expect(container.querySelector(".agentplane-sidebar-list-state-icon[data-status='pending']")).not.toBeNull();
  const link = container.querySelector('a[href="/environments/test-provisioning"]');
  if (!(link instanceof HTMLAnchorElement)) throw new Error("missing provisioning Environment link");
  await act(async () => link.click());
  expect(location()).toBe("/environments/test-provisioning");
});

it("links an Environment name to its details without changing Session navigation", async () => {
  await render(
    [environmentSession("t-1", "First session", "demo-a1b2")],
    { "demo-a1b2": makeEnvironment("demo-a1b2") },
    { initialPath: "/sessions/t-1" }
  );
  const link = container.querySelector('a[href="/environments/demo-a1b2"]');
  if (!(link instanceof HTMLAnchorElement)) throw new Error("missing Environment details link");
  expect(link.querySelector(".agentplane-sidebar-list-group-name")?.textContent).toBe("demo-a1b2");

  await act(async () => link.click());
  expect(location()).toBe("/environments/demo-a1b2");

  await act(async () => row("First session").click());
  expect(location()).toBe("/sessions/t-1");
});

it("highlights only the current Environment group on its details route", async () => {
  const name = "demo a1b2";
  await render(
    [environmentSession("t-1", "First session", name)],
    { [name]: makeEnvironment(name), other: makeEnvironment("other") },
    { initialPath: "/environments/demo%20a1b2?tab=status" }
  );
  const selected = container.querySelector<HTMLAnchorElement>('a[href="/environments/demo%20a1b2"]');
  const other = container.querySelector<HTMLAnchorElement>('a[href="/environments/other"]');
  expect(selected?.getAttribute("aria-current")).toBe("page");
  expect(selected?.closest(".agentplane-sidebar-list-group-label")?.classList.contains("current")).toBe(true);
  expect(other?.hasAttribute("aria-current")).toBe(false);
  expect(other?.closest(".agentplane-sidebar-list-group-label")?.classList.contains("current")).toBe(false);
  expect(row("First session").classList.contains("current")).toBe(false);

  await act(async () => row("First session").click());
  expect(selected?.hasAttribute("aria-current")).toBe(false);
  expect(selected?.closest(".agentplane-sidebar-list-group-label")?.classList.contains("current")).toBe(false);
  expect(row("First session").classList.contains("current")).toBe(true);
});

it("opens the stable Session route and highlights that Session", async () => {
  await render(
    [environmentSession("t-1", "First session", "demo-a1b2"), environmentSession("t-2", "Second session", "demo-a1b2")],
    { "demo-a1b2": makeEnvironment("demo-a1b2") },
    { initialPath: "/sessions/t-2" }
  );

  expect(row("Second session").className).toContain("current");
  expect(row("First session").className).not.toContain("current");

  await act(async () => row("First session").click());
  expect(location()).toBe("/sessions/t-1");
});

it("opens the Session inspector without looking up a Session attachment", async () => {
  await render([environmentSession("t-1", "Review", "demo")], { demo: makeEnvironment("demo") });
  await act(async () => row("Review").click());
  expect(location()).toBe("/sessions/t-1");
  expect(listSubscriptions).not.toHaveBeenCalled();
});

async function openSessionFilters(): Promise<void> {
  const filters = container.querySelector('button[aria-label="Session filters"]');
  if (!(filters instanceof HTMLButtonElement)) throw new Error("missing Session filters button");
  await act(async () => filters.click());
}

it("shows archived sessions through the expanded filters and archives a session from its row action", async () => {
  await render(
    [
      environmentSession("t-1", "Active session", "demo-a1b2"),
      sessionItem({
        metadata: {
          sessionId: "t-2",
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
    { "demo-a1b2": makeEnvironment("demo-a1b2") }
  );

  expect(container.textContent).not.toContain("Old spike");
  const archivedSwitch = () => document.querySelector('input[aria-label="Show archived sessions"]');
  expect(archivedSwitch()).toBeNull();

  await openSessionFilters();
  const toggle = archivedSwitch();
  if (!(toggle instanceof HTMLInputElement)) throw new Error("missing Show archived switch");
  expect(toggle.checked).toBe(false);
  await act(async () => toggle.click());
  expect(toggle.checked).toBe(true);
  expect(container.textContent).toContain("Old spike");
  expect(container.querySelectorAll(".agentplane-session-status-indicator[data-status='archived']")).toHaveLength(1);

  const archiveButton = container.querySelector('button[aria-label="Archive Active session"]');
  if (!(archiveButton instanceof HTMLButtonElement)) throw new Error("missing archive button");
  await act(async () => archiveButton.click());
  expect(archiveSession.mock.calls[0]?.[0].sessionId).toBe("t-1");
});

it("grows the window a page at a time and narrows it to a search", async () => {
  const sessions = Array.from({ length: 4 }, (_, index) => {
    const row = environmentSession(`t-${index}`, `Listed session ${index}`, "demo");
    row.session!.createdAt = timestampFromDate(new Date(Date.parse("2026-01-01T00:00:00Z") - index * 1000));
    return row;
  });
  await render(sessions, { demo: makeEnvironment("demo") }, { pageSize: 2 });
  expect(container.textContent).toContain("Listed session 1");
  expect(container.textContent).not.toContain("Listed session 3");

  const more = [...container.querySelectorAll("button")].find((button) => button.textContent === "Show more sessions");
  if (!more) throw new Error("missing show-more button");
  await act(async () => more.click());
  expect(container.textContent).toContain("Listed session 3");
  expect(container.textContent).not.toContain("Show more sessions");

  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  const search = container.querySelector('input[aria-label="Search sessions"]');
  if (!(search instanceof HTMLInputElement)) throw new Error("missing search box");
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")?.set?.call(search, "session 3");
    search.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await act(async () => vi.advanceTimersByTimeAsync(300));
  expect(container.textContent).toContain("Listed session 3");
  expect(container.textContent).not.toContain("Listed session 2");
});

it("keeps the open Session in the list while it is archived and the archive filter is off", async () => {
  await render(
    [
      environmentSession("t-1", "Active session", "demo-a1b2"),
      sessionItem({
        metadata: {
          sessionId: "t-2",
          name: "Open archive",
          archived: true,
        },
        summary: {
          environment: {
            name: "demo-a1b2",
          },
        },
      }),
      sessionItem({
        metadata: {
          sessionId: "t-3",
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
    { "demo-a1b2": makeEnvironment("demo-a1b2") },
    { initialPath: "/sessions/t-2" }
  );

  expect(row("Open archive").className).toContain("current");
  expect(container.textContent).not.toContain("Other archive");

  await act(async () => row("Active session").click());
  expect(container.textContent).not.toContain("Open archive");
});

it.each([
  {
    scenario: "an idle Session while its harness process remains running",
    name: "Live session",
    attached: { harnessState: HarnessState.RUNNING },
    session: observedHostedSession("t-1"),
  },
  {
    scenario: "a reserved dormant Session before its first input",
    name: "Reserved session",
    attached: { harnessState: HarnessState.STOPPED, launchOutcome: LaunchOutcome.PENDING },
    session: observedHostedSession("t-1", { harnessState: HarnessAttachment_State.DETACHED }),
  },
])("archives $scenario", async ({ name, attached, session }) => {
  await render(
    [
      sessionItem({
        metadata: {
          sessionId: "t-1",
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
    { demo: makeEnvironment("demo") }
  );
  const archiveButton = container.querySelector(`button[aria-label="Archive ${name}"]`);
  if (!(archiveButton instanceof HTMLButtonElement)) throw new Error("missing archive button");
  expect(archiveButton.disabled).toBe(false);
  await act(async () => archiveButton.click());
  expect(archiveSession.mock.calls[0]?.[0].sessionId).toBe("t-1");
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
      sessionItem({
        metadata: { sessionId: "t-1", name: "Live session" },
        summary: {
          environment: { name: "demo" },
          attached: { harnessState: HarnessState.STOPPED },
        },
        session,
      }),
    ],
    { demo: makeEnvironment("demo") }
  );
  const archiveButton = container.querySelector(`button[aria-label="${reason} · Live session"]`);
  if (!(archiveButton instanceof HTMLButtonElement)) throw new Error("missing blocked archive button");
  expect(archiveButton.disabled).toBe(true);
});

it("keeps the last snapshot when archiving fails and reports the error", async () => {
  await render([environmentSession("t-1", "Keep this session", "demo")], { demo: makeEnvironment("demo") });
  archiveSession.mockImplementationOnce(() => {
    throw new ConnectError("Archive unavailable", Code.Unavailable);
  });
  const archiveButton = container.querySelector('button[aria-label="Archive Keep this session"]');
  if (!(archiveButton instanceof HTMLButtonElement)) throw new Error("missing archive button");
  await act(async () => archiveButton.click());
  expect(row("Keep this session")).toBeDefined();
  expect(container.textContent).toContain("Archive unavailable");
});

it("holds and reports only the Session whose archive is being sent", async () => {
  await render(
    [
      environmentSession("t-1", "First archived session", "demo"),
      environmentSession("t-2", "Second archived session", "demo"),
    ],
    { demo: makeEnvironment("demo") }
  );
  let refuse!: (reason: ConnectError) => void;
  archiveSession.mockImplementationOnce(() => new Promise<never>((_, reject) => (refuse = reject)));
  const archiveButton = (name: string) => {
    const found = container.querySelector(`button[aria-label="Archive ${name}"]`);
    if (!(found instanceof HTMLButtonElement)) throw new Error(`missing archive button for ${name}`);
    return found;
  };
  const failure = (name: string) => row(name).querySelector('[role="alert"]')?.textContent;

  await act(async () => archiveButton("First archived session").click());
  await vi.waitFor(() => expect(archiveButton("First archived session").dataset.loading).toBe("true"));
  expect(archiveButton("Second archived session").disabled).toBe(false);
  await act(async () => archiveButton("Second archived session").click());
  await act(async () => refuse(new ConnectError("Test archive refused", Code.FailedPrecondition)));

  await vi.waitFor(() => expect(failure("First archived session")).toContain("Test archive refused"));
  expect(failure("Second archived session")).toBeUndefined();
  expect(archiveSession.mock.calls.map(([request]) => request.sessionId)).toEqual(["t-1", "t-2"]);
});

function footerButton(label: string): HTMLButtonElement {
  const found = container.querySelector(`button[aria-label="${label}"]`);
  if (!(found instanceof HTMLButtonElement)) throw new Error(`missing ${label} button`);
  return found;
}

it("routes the footer icons to Environments, All actions, and Settings", async () => {
  const { onOpenSettings } = await render([], {});

  await act(async () => footerButton("Environments").click());
  expect(location()).toBe("/environments");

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

it("closes the phone-width overlay, but leaves the desktop column open, on opening a session, the Environments stub, or a footer icon", async () => {
  for (const phone of [true, false]) {
    stubPhoneWidth(phone);
    const { onClose: closeOnOpenSession } = await render(
      [environmentSession("t-1", "First session", "demo-a1b2")],
      { "demo-a1b2": makeEnvironment("demo-a1b2") },
      { open: true }
    );
    await act(async () => row("First session").click());
    expect(closeOnOpenSession).toHaveBeenCalledTimes(phone ? 1 : 0);

    await cleanupMounted();
    const { onClose: closeOnFooter } = await render([], {}, { open: true });
    await act(async () => footerButton("Environments").click());
    expect(closeOnFooter).toHaveBeenCalledTimes(phone ? 1 : 0);

    await cleanupMounted();
  }
});

it("keeps the scroll recorder in the lower-left sidebar across a sessionless route", async () => {
  const startRecording = vi.spyOn(sessionViewRecorder, "startRecording").mockImplementation(() => {});
  const stopRecording = vi.spyOn(sessionViewRecorder, "stopRecording").mockReturnValue(null);
  await render([], {}, { initialPath: "/environments", open: true });
  const footer = container.querySelector(".agentplane-sidebar-footer");
  const debug = footer?.querySelector<HTMLButtonElement>(
    '.agentplane-sidebar-recorder button[aria-label="Session view recorder"]'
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
    footer?.querySelector<HTMLButtonElement>('button[aria-label="Session view recorder (recording)"]')?.click()
  );
  await clickMenu("Mark a jump");
  await act(async () =>
    footer?.querySelector<HTMLButtonElement>('button[aria-label="Session view recorder (recording)"]')?.click()
  );
  await clickMenu("Stop and download recording");
  expect(stopRecording).toHaveBeenCalledOnce();
});

it("counts each listed session's unprocessed notifications and flags failed delivery without acknowledging any", async () => {
  const environments = { box: makeEnvironment("box") };
  const sessions = [
    environmentSession("00000000-0000-4000-8000-000000000001", "Three unprocessed session", "box"),
    environmentSession("00000000-0000-4000-8000-000000000002", "One unprocessed session", "box"),
    environmentSession("00000000-0000-4000-8000-000000000003", "Delivery-failed session", "box"),
    environmentSession("00000000-0000-4000-8000-000000000004", "Empty-inbox session", "box"),
  ];
  const { noticeSessionIds } = await render(sessions, environments, {
    notices: {
      "00000000-0000-4000-8000-000000000001": {
        queued: 2,
        unacknowledged: 1,
        eligibleAt: "2026-01-01T00:05:00Z",
      },
      "00000000-0000-4000-8000-000000000002": { unacknowledged: 1, noticeState: DeliveryState.RUNNER_ADMITTED },
      "00000000-0000-4000-8000-000000000003": {
        queued: 1,
        noticeState: DeliveryState.FAILED,
        error: "runner unreachable",
      },
      "00000000-0000-4000-8000-000000000004": { noticeState: DeliveryState.RUNNER_ADMITTED },
    },
  });
  await act(async () => {});
  expect(noticeSessionIds.sort()).toEqual(sessions.map(({ metadata }) => metadata.sessionId).sort());
  const badge = (name: string): [string | null, string | null] | undefined => {
    const element = row(name).querySelector(".agentplane-sidebar-list-row-notices");
    return element === null ? undefined : [element.getAttribute("data-state"), element.textContent];
  };
  // Queued and delivered-but-unacknowledged entries count alike: both still wait on the agent.
  expect(badge("Three unprocessed session")).toEqual(["pending", "3"]);
  expect(badge("One unprocessed session")).toEqual(["pending", "1"]);
  expect(badge("Delivery-failed session")).toEqual(["error", "1"]);
  expect(badge("Empty-inbox session")).toBeUndefined();
  // Viewing the list sends nothing back: only the agent acknowledges its inbox.
  expect(acknowledgeMailbox).not.toHaveBeenCalled();
});
