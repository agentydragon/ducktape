// @vitest-environment happy-dom
import { rpcFetch } from "../testing/connect_fetch";
import { EnvironmentService } from "../../controlplane/environments/api/environment_service_pb";
import { readyEnvironment } from "../environments/testing/environment";
import { act } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";

import { QueryClientProvider } from "@tanstack/react-query";
import { cleanupMounted, renderWithMantine } from "../../../util/frontend/testing/react";
import { createAppQueryClient } from "../transport/query";
import { sessionMetadataRoute } from "./testing/session_metadata";
import { SessionDispatcherService } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { Home } from "./home";
import { RoutedSessionsLiveProvider } from "./live";
import { EnvironmentsLiveProvider } from "../environments/live";
import { Sidebar } from "../shell/sidebar";
import { rpcWatchRoute } from "../testing/rpc_watch";
import { sessionListWatchRoutes } from "./testing/session_list_watch_routes";
import { maskSessionSummary } from "./testing/session_summary_mask";
import { sessionListFixture } from "./testing/state";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";

let container: HTMLDivElement;
afterEach(async () => {
  await cleanupMounted();
  vi.useRealTimers();
  vi.clearAllMocks();
  vi.unstubAllGlobals();
});

const ENVIRONMENT = readyEnvironment("test-environment", "00000000-0000-4000-8000-000000000001");
ENVIRONMENT.kubernetesDiagnostics!.pod = undefined;

const SESSIONS = [
  sessionListFixture({
    metadata: { sessionId: "t-1", name: "Alpha Session" },
    summary: {
      environment: { name: ENVIRONMENT.name, uid: ENVIRONMENT.uid },
      lastEventAt: timestampFromDate(new Date("2026-01-01T11:58:00Z")),
    },
  }),
  sessionListFixture({
    metadata: { sessionId: "t-2", name: "Beta Session" },
    summary: { environment: { name: ENVIRONMENT.name, uid: ENVIRONMENT.uid } },
  }),
];

/** Renders Home beside the Sidebar, the way the shell lays them out on desktop. */
async function render() {
  const mailboxRoute = rpcWatchRoute(SessionDispatcherService.method.watchMailboxStatus, (watch) => {
    watch.send({ frame: { case: "status", value: {} } });
  });
  const environmentsRoute = rpcWatchRoute(EnvironmentService.method.watchEnvironments, (watch) => {
    for (const value of [ENVIRONMENT]) watch.send({ frame: { case: "upsert", value } });
    watch.send({ frame: { case: "caughtUp", value: {} } });
  });
  const sessionWatches = sessionListWatchRoutes(() => SESSIONS);
  const metadata = sessionMetadataRoute(() => SESSIONS.map((row) => row.metadata));
  vi.stubGlobal(
    "fetch",
    rpcFetch([metadata.route, mailboxRoute.route, environmentsRoute.route, ...sessionWatches.routes])
  );
  container = await renderWithMantine(
    <QueryClientProvider client={createAppQueryClient()}>
      <MemoryRouter>
        <RoutedSessionsLiveProvider>
          <EnvironmentsLiveProvider>
            <Sidebar settingsOpen={false} onOpenSettings={() => undefined} open onClose={() => undefined} />
            <Home />
          </EnvironmentsLiveProvider>
        </RoutedSessionsLiveProvider>
      </MemoryRouter>
    </QueryClientProvider>
  );
  return {
    watchCounts: () => ({
      sessions: sessionWatches.sessions.length,
      metadata: metadata.served.length,
      summaries: sessionWatches.summaries.length,
    }),
    summaryWatch: () => sessionWatches.summaries.at(-1),
  };
}

function home(): HTMLElement {
  const found = container.querySelector<HTMLElement>('section[aria-label="Environments and sessions"]');
  if (!found) throw new Error("missing Home");
  return found;
}

function sidebar(): HTMLElement {
  const found = container.querySelector<HTMLElement>("nav.agentplane-sidebar");
  if (!found) throw new Error("missing sidebar");
  return found;
}

function row(scope: HTMLElement, name: string): HTMLElement {
  const found = [...scope.querySelectorAll<HTMLElement>(".agentplane-sidebar-list-row")].find((candidate) =>
    candidate.textContent?.includes(name)
  );
  if (!found) throw new Error(`missing row ${name}`);
  return found;
}

function searchBox(scope: HTMLElement): HTMLInputElement {
  const found = scope.querySelector('input[aria-label="Search sessions"]');
  if (!(found instanceof HTMLInputElement)) throw new Error("missing search box");
  return found;
}

it("adds each Session's harness, model and last activity to its row, which the sidebar leaves out", async () => {
  const { summaryWatch } = await render();
  const selected = summaryWatch()?.request.selected;
  const fields = selected?.fieldMask?.paths ?? [];
  expect(fields).toContain("last_event_at");
  expect(fields).not.toContain("last_model_activity_at");
  expect(fields).not.toContain("idle_since");
  const alpha = row(home(), "Alpha Session").querySelector(".agentplane-sidebar-list-row-detail");
  expect(alpha?.textContent).toContain("Claude");
  expect(alpha?.textContent).toContain("test-model");
  expect(alpha?.querySelector("time")?.dateTime).toBe("2026-01-01T11:58:00.000Z");
  expect(row(home(), "Beta Session").querySelector(".agentplane-sidebar-list-row-detail time")).toBeNull();
  expect(sidebar().querySelector(".agentplane-sidebar-list-row-detail")).toBeNull();
});

it("shows each summary frame's values in the row, clearing absent ones", async () => {
  const { summaryWatch } = await render();
  const summary = (lastEventAt?: Date) =>
    maskSessionSummary(
      { ...SESSIONS[0]!.summary, lastEventAt: lastEventAt && timestampFromDate(lastEventAt) },
      summaryWatch()?.request.selected?.fieldMask?.paths ?? []
    );
  await act(async () => {
    summaryWatch()?.send({ observation: { case: "upsert", value: summary(new Date("2026-01-01T12:00:00Z")) } });
  });
  const detail = row(home(), "Alpha Session").querySelector(".agentplane-sidebar-list-row-detail");
  expect(detail?.textContent).toContain("test-model");
  expect(detail?.querySelector("time")?.dateTime).toBe("2026-01-01T12:00:00.000Z");
  await act(async () => {
    summaryWatch()?.send({ observation: { case: "upsert", value: summary() } });
  });
  expect(row(home(), "Alpha Session").querySelector(".agentplane-sidebar-list-row-detail time")).toBeNull();
  expect(row(home(), "Alpha Session").textContent).toContain("test-model");
});

it("shares one search with the sidebar while reusing the generated update watches", async () => {
  const { watchCounts } = await render();
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  const input = searchBox(home());
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")?.set?.call(input, "beta");
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  expect(searchBox(sidebar()).value).toBe("beta");
  await act(async () => vi.runAllTimers());
  expect(watchCounts()).toEqual({ sessions: 1, metadata: 1, summaries: 2 });
  for (const scope of [home(), sidebar()]) {
    expect(row(scope, "Beta Session")).toBeDefined();
    expect(scope.textContent).not.toContain("Alpha Session");
  }
});
