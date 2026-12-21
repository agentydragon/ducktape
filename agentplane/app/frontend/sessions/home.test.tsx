// @vitest-environment happy-dom
import { connectFetch } from "../testing/connect_fetch";
import { create, toJson } from "@bufbuild/protobuf";
import { EnvironmentDescriptorSchema } from "../../../environments/v1/environment_service_pb";
import { readySandbox } from "../testing/sandbox";
import { act } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";

import { cleanupMounted, renderWithMantine } from "../../../../util/frontend/testing/react";
import { threadMetadataListResponse, threadMetadataWatch } from "../testing/thread_metadata";
import { SessionSchema } from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { SessionSummarySchema } from "../../../history_service/api/history/history_service_pb";
import { Home } from "./home";
import { RoutedThreadsLiveProvider } from "./live";
import { SandboxesLiveProvider } from "../sandboxes/live";
import { Sidebar } from "../shell/sidebar";
import { ServedWatch, serveEventStreams } from "../testing/watch";
import { threadView } from "./testing/state";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";

const DISPATCHER = "/upstream/dispatcher/agentplane.runner_gateway.dispatcher.SessionDispatcher/";
const HISTORY = "/upstream/history/agentplane.history_service.HistoryService/";
const ENVIRONMENTS = "/upstream/environments/agentplane.environments.v1.EnvironmentService/";

let container: HTMLDivElement;
let summaryWatch: ServedWatch | undefined;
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

/** Renders Home beside the Sidebar, the way the shell lays them out on desktop; returns the URL of
 * every threads stream opened, in order. */
async function render(): Promise<{ threadStreams: string[]; listRequests: string[] }> {
  const threadStreams: string[] = [];
  const listRequests: string[] = [];
  const otherFetch = globalThis.fetch;
  serveEventStreams(
    (stream) => {
      const { pathname, searchParams } = stream.url;
      if (pathname === `${DISPATCHER}WatchMailboxStatus`) {
        stream.send({ status: {} });
        return;
      }
      if (pathname === `${ENVIRONMENTS}WatchEnvironments`) {
        stream.send({ snapshot: { environments: [toJson(EnvironmentDescriptorSchema, SANDBOX)] } });
        stream.send({ snapshotComplete: {} });
        return;
      }
      throw new Error(`Unexpected event stream route: ${pathname}${searchParams}`);
    },
    otherFetch,
    (path) => path === `${DISPATCHER}WatchMailboxStatus` || path === `${ENVIRONMENTS}WatchEnvironments`
  );
  const eventFetch = globalThis.fetch;
  vi.stubGlobal(
    "fetch",
    connectFetch((input: RequestInfo | URL, init?: RequestInit) => {
      const pathname = new URL(String(input), window.location.href).pathname;
      if (pathname === "/upstream/app/agentplane.app.AppService/ListThreadMetadata" && init?.method === "POST") {
        listRequests.push(pathname);
        return Promise.resolve(threadMetadataListResponse(THREADS.map((row) => row.metadata)));
      }
      if (pathname === "/upstream/app/agentplane.app.AppService/WatchThreadMetadata" && init?.method === "POST") {
        const watch = threadMetadataWatch(String(input), init.signal ?? undefined);
        threadStreams.push(pathname);
        watch.send({ changed: {}, updatesConnected: true });
        return Promise.resolve(watch.response);
      }
      if (new Headers(init?.headers).get("Accept") === "application/connect+json") {
        const request = JSON.parse(String(init?.body)) as Record<string, unknown>;
        const watch = new ServedWatch(String(input), init?.signal ?? undefined, { request });
        const pathname = watch.url.pathname;
        if (pathname === `${ENVIRONMENTS}WatchEnvironments` || pathname === `${DISPATCHER}WatchMailboxStatus`)
          return eventFetch(input, init);
        if (
          pathname !== `${DISPATCHER}WatchSessions` &&
          pathname !== `${DISPATCHER}WatchHistoricalThreads` &&
          pathname !== `${HISTORY}WatchSessionSummaries`
        ) {
          throw new Error(`Unexpected Thread watch route: ${pathname}`);
        }
        threadStreams.push(pathname);
        if (pathname === `${DISPATCHER}WatchSessions`) {
          for (const candidate of THREADS)
            if (candidate.session)
              watch.send({ session: toJson(SessionSchema, candidate.session), resumeToken: "test-session" });
          watch.send({ caughtUp: {}, resumeToken: "test-snapshot-token" });
        } else if (pathname === `${DISPATCHER}WatchHistoricalThreads`) {
          watch.send({ caughtUp: {}, resumeToken: "test-historical-token" });
        } else {
          summaryWatch = watch;
          const selected = watch.request.selected as { sessionIds?: string[] } | undefined;
          const ids = selected?.sessionIds ?? [];
          watch.send({
            snapshot: {
              summaries: THREADS.filter((row) => ids.includes(row.metadata.threadId)).map((row) =>
                toJson(SessionSummarySchema, create(SessionSummarySchema, row.summary))
              ),
            },
          });
        }
        return Promise.resolve(watch.response);
      }
      return eventFetch(input, init);
    })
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
  return { threadStreams, listRequests };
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
  const selected = summaryWatch?.request.selected as { fieldMask?: string; fieldUpdates?: boolean } | undefined;
  const fields = selected?.fieldMask?.split(",") ?? [];
  expect(fields).toContain("lastEventAt");
  expect(fields).not.toContain("lastModelActivityAt");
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
  const selected = summaryWatch?.request.selected as { fieldMask?: string; fieldUpdates?: boolean } | undefined;
  expect(selected?.fieldUpdates).toBe(true);
  await act(async () => {
    summaryWatch?.send({
      summaryUpdate: {
        summary: { sessionId: "t-1", lastEventAt: "2026-01-01T12:00:00Z" },
        changedFields: ["last_event_at"],
      },
    });
  });
  const detail = row(home(), "Alpha thread").querySelector(".agentplane-thread-list-row-detail");
  expect(detail?.textContent).toContain("test-model");
  expect(detail?.querySelector("time")?.dateTime).toBe("2026-01-01T12:00:00.000Z");
  await act(async () => {
    summaryWatch?.send({ summaryUpdate: { summary: { sessionId: "t-1" }, changedFields: ["last_event_at"] } });
  });
  expect(row(home(), "Alpha thread").querySelector(".agentplane-thread-list-row-detail time")).toBeNull();
  expect(row(home(), "Alpha thread").textContent).toContain("test-model");
});

it("shares one search with the sidebar while reusing the generated update watches", async () => {
  const { threadStreams, listRequests } = await render();
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  const input = searchBox(home());
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")?.set?.call(input, "beta");
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  expect(searchBox(sidebar()).value).toBe("beta");
  await act(async () => vi.runAllTimers());
  expect(threadStreams.filter((path) => path === `${DISPATCHER}WatchSessions`)).toHaveLength(1);
  expect(
    threadStreams.filter((path) => path === "/upstream/app/agentplane.app.AppService/WatchThreadMetadata")
  ).toHaveLength(1);
  expect(threadStreams.filter((path) => path === `${HISTORY}WatchSessionSummaries`)).toHaveLength(2);
  expect(listRequests).toHaveLength(1);
  for (const scope of [home(), sidebar()]) {
    expect(row(scope, "Beta thread")).toBeDefined();
    expect(scope.textContent).not.toContain("Alpha thread");
  }
});
