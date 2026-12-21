// @vitest-environment happy-dom
import { rpcFetch } from "../testing/connect_fetch";
import { create } from "@bufbuild/protobuf";
import type { AppService } from "../../app_service_pb";
import { EnvironmentService } from "../../../environments/v1/environment_service_pb";
import { readySandbox } from "../testing/sandbox";
import { act } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";

import { cleanupMounted, renderWithMantine } from "../../../../util/frontend/testing/react";
import { threadMetadataRoutes } from "../testing/thread_metadata";
import { SessionDispatcher } from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { HistoryService, SessionSummarySchema } from "../../../history_service/api/history/history_service_pb";
import { Home } from "./home";
import { RoutedThreadsLiveProvider } from "./live";
import { SandboxesLiveProvider } from "../sandboxes/live";
import { Sidebar } from "../shell/sidebar";
import { rpcWatchRoute, type ServedRpcWatch } from "../testing/rpc_watch";
import { threadView } from "./testing/state";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";

let container: HTMLDivElement;
let summaryWatch: ServedRpcWatch<typeof HistoryService.method.watchSessionSummaries> | undefined;
afterEach(async () => {
  await cleanupMounted();
  vi.useRealTimers();
  vi.clearAllMocks();
  vi.unstubAllGlobals();
  summaryWatch = undefined;
});

const SANDBOX = readySandbox("test-sandbox", "00000000-0000-4000-8000-000000000001");
SANDBOX.kubernetesDiagnostics!.pod = undefined;

const THREADS = [
  threadView({
    metadata: { threadId: "t-1", name: "Alpha thread" },
    summary: {
      environment: { name: SANDBOX.name, uid: SANDBOX.uid },
      lastEventAt: timestampFromDate(new Date("2026-01-01T11:58:00Z")),
    },
  }),
  threadView({
    metadata: { threadId: "t-2", name: "Beta thread" },
    summary: { environment: { name: SANDBOX.name, uid: SANDBOX.uid } },
  }),
];

/** Renders Home beside the Sidebar, the way the shell lays them out on desktop. */
async function render() {
  const mailboxRoute = rpcWatchRoute("dispatcher", SessionDispatcher.method.watchMailboxStatus, (watch) => {
    watch.send({ frame: { case: "status", value: {} } });
  });
  const environmentsRoute = rpcWatchRoute("environments", EnvironmentService.method.watchEnvironments, (watch) => {
    watch.send({ frame: { case: "snapshot", value: { environments: [SANDBOX] } } });
    watch.send({ frame: { case: "snapshotComplete", value: {} } });
  });
  const sessionsRoute = rpcWatchRoute("dispatcher", SessionDispatcher.method.watchSessions, (watch) => {
    for (const candidate of THREADS)
      if (candidate.session)
        watch.send({ frame: { case: "session", value: candidate.session }, resumeToken: "test-session" });
    watch.send({ frame: { case: "caughtUp", value: {} }, resumeToken: "test-snapshot-token" });
  });
  const historicalRoute = rpcWatchRoute("dispatcher", SessionDispatcher.method.watchHistoricalThreads, (watch) => {
    watch.send({ frame: { case: "caughtUp", value: {} }, resumeToken: "test-historical-token" });
  });
  const summariesRoute = rpcWatchRoute("history", HistoryService.method.watchSessionSummaries, (watch) => {
    summaryWatch = watch;
    const ids = watch.request.selected?.sessionIds ?? [];
    watch.send({
      observation: {
        case: "snapshot",
        value: {
          summaries: THREADS.filter((row) => ids.includes(row.metadata.threadId)).map((row) =>
            create(SessionSummarySchema, row.summary)
          ),
        },
      },
    });
  });
  const listThreads = vi.fn(() => THREADS.map((row) => row.metadata));
  const metadataOpened = vi.fn((watch: ServedRpcWatch<typeof AppService.method.watchThreadMetadata>) => {
    watch.send({ changed: {}, updatesConnected: true });
  });
  const metadataRoutes = threadMetadataRoutes(listThreads, metadataOpened);
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      ...metadataRoutes,
      mailboxRoute.route,
      environmentsRoute.route,
      sessionsRoute.route,
      historicalRoute.route,
      summariesRoute.route,
    ])
  );
  container = await renderWithMantine(
    <MemoryRouter>
      <RoutedThreadsLiveProvider>
        <SandboxesLiveProvider>
          <Sidebar settingsOpen={false} onOpenSettings={() => undefined} open onClose={() => undefined} />
          <Home />
        </SandboxesLiveProvider>
      </RoutedThreadsLiveProvider>
    </MemoryRouter>
  );
  return {
    watchCounts: () => ({
      sessions: sessionsRoute.served.length,
      metadata: metadataOpened.mock.calls.length,
      summaries: summariesRoute.served.length,
    }),
    listThreads,
  };
}

function home(): HTMLElement {
  const found = container.querySelector<HTMLElement>('section[aria-label="Sandboxes and threads"]');
  if (!found) throw new Error("missing Home");
  return found;
}

function sidebar(): HTMLElement {
  const found = container.querySelector<HTMLElement>("nav.agentplane-sidebar");
  if (!found) throw new Error("missing sidebar");
  return found;
}

function row(scope: HTMLElement, name: string): HTMLElement {
  const found = [...scope.querySelectorAll<HTMLElement>(".agentplane-thread-list-row")].find((candidate) =>
    candidate.textContent?.includes(name)
  );
  if (!found) throw new Error(`missing row ${name}`);
  return found;
}

function searchBox(scope: HTMLElement): HTMLInputElement {
  const found = scope.querySelector('input[aria-label="Search threads"]');
  if (!(found instanceof HTMLInputElement)) throw new Error("missing search box");
  return found;
}

it("adds each Thread's harness, model and last activity to its row, which the sidebar leaves out", async () => {
  await render();
  const selected = summaryWatch?.request.selected;
  const fields = selected?.fieldMask?.paths ?? [];
  expect(fields).toContain("last_event_at");
  expect(fields).not.toContain("last_model_activity_at");
  expect(fields).not.toContain("idle_since");
  const alpha = row(home(), "Alpha thread").querySelector(".agentplane-thread-list-row-detail");
  expect(alpha?.textContent).toContain("Claude");
  expect(alpha?.textContent).toContain("test-model");
  expect(alpha?.querySelector("time")?.dateTime).toBe("2026-01-01T11:58:00.000Z");
  expect(row(home(), "Beta thread").querySelector(".agentplane-thread-list-row-detail time")).toBeNull();
  expect(sidebar().querySelector(".agentplane-thread-list-row-detail")).toBeNull();
});

it("merges changed summary fields and clears absent values", async () => {
  await render();
  const selected = summaryWatch?.request.selected;
  expect(selected?.fieldUpdates).toBe(true);
  await act(async () => {
    summaryWatch?.send({
      observation: {
        case: "summaryUpdate",
        value: {
          summary: { sessionId: "t-1", lastEventAt: timestampFromDate(new Date("2026-01-01T12:00:00Z")) },
          changedFields: ["last_event_at"],
        },
      },
    });
  });
  const detail = row(home(), "Alpha thread").querySelector(".agentplane-thread-list-row-detail");
  expect(detail?.textContent).toContain("test-model");
  expect(detail?.querySelector("time")?.dateTime).toBe("2026-01-01T12:00:00.000Z");
  await act(async () => {
    summaryWatch?.send({
      observation: {
        case: "summaryUpdate",
        value: { summary: { sessionId: "t-1" }, changedFields: ["last_event_at"] },
      },
    });
  });
  expect(row(home(), "Alpha thread").querySelector(".agentplane-thread-list-row-detail time")).toBeNull();
  expect(row(home(), "Alpha thread").textContent).toContain("test-model");
});

it("shares one search with the sidebar while reusing the generated update watches", async () => {
  const { watchCounts, listThreads } = await render();
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  const input = searchBox(home());
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")?.set?.call(input, "beta");
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  expect(searchBox(sidebar()).value).toBe("beta");
  await act(async () => vi.runAllTimers());
  expect(watchCounts()).toEqual({ sessions: 1, metadata: 1, summaries: 2 });
  expect(listThreads).toHaveBeenCalledTimes(1);
  for (const scope of [home(), sidebar()]) {
    expect(row(scope, "Beta thread")).toBeDefined();
    expect(scope.textContent).not.toContain("Alpha thread");
  }
});
