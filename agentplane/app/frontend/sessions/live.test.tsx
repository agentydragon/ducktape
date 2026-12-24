// @vitest-environment happy-dom
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { WatchSessionSummariesResponseSchema } from "../../../history_service/api/history/history_service_pb";
import { act, type JSX } from "react";
import { afterEach, expect, it, vi } from "vitest";
import {
  HistoricalThreadSchema,
  SessionSchema,
  WatchHistoricalThreadsResponseSchema,
  WatchSessionsResponseSchema,
} from "../../../controlplane/session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { cleanupMounted, mountWithMantine } from "../../../../util/frontend/testing/react";
import { followSessions, followHistoricalThreads } from "../transport/session_dispatcher_client";
import { followThreadMetadata } from "../transport/thread_metadata";
import { type ThreadMetadata, WatchThreadMetadataResponseSchema } from "../../app_service_pb";
import { followSessionSummaries } from "../transport/history_service_client";
import { threadView } from "./testing/state";
import { combinedConnection, useThreadsLive } from "./live";

it.each([
  {
    history: "the harness dropped this stream",
    metadata: "the harness dropped this stream",
    expected: "the harness dropped this stream",
  },
  {
    history: "HTTP 503",
    metadata: "stream stopped sending frames",
    expected: "HTTP 503; stream stopped sending frames",
  },
])("names each distinct reason the watches dropped for once: $expected", ({ history, metadata, expected }) => {
  const combined = combinedConnection(
    { phase: "reconnecting", since: 2_000, attempt: 1, lastError: history },
    { phase: "reconnecting", since: 1_000, attempt: 3, lastError: metadata },
    { phase: "live", since: 0 }
  );
  expect(combined).toEqual({ phase: "reconnecting", since: 1_000, attempt: 3, lastError: expected });
});

vi.mock("../transport/session_dispatcher_client", () => ({
  followSessions: vi.fn(),
  followHistoricalThreads: vi.fn(),
}));
vi.mock("../transport/thread_metadata", () => ({ followThreadMetadata: vi.fn(() => () => {}) }));

/** Open the latest metadata watch connection with `rows`, through its caughtUp. */
function metadataOpening(rows: readonly ThreadMetadata[]): void {
  const metadata = vi.mocked(followThreadMetadata).mock.calls.at(-1)![0];
  metadata.onOpen();
  metadata.onConnection({ phase: "live", since: 0 });
  for (const row of rows)
    metadata.onFrame(
      create(WatchThreadMetadataResponseSchema, { frame: { case: "upsert", value: row }, updatesConnected: true })
    );
  metadata.onFrame(
    create(WatchThreadMetadataResponseSchema, { frame: { case: "caughtUp", value: {} }, updatesConnected: true })
  );
}

vi.mock("../transport/history_service_client", () => ({ followSessionSummaries: vi.fn() }));

type SummaryWatch = Parameters<typeof followSessionSummaries>;

afterEach(async () => {
  await cleanupMounted();
  vi.resetAllMocks();
});

/**
 * Mounts a probe of `useThreadsLive` over mocked watches, once the inventory, App metadata and selected
 * summaries watches have delivered one Thread. The probe shows what `read` makes of the live Threads.
 */
async function liveThread(
  read: (live: ReturnType<typeof useThreadsLive>) => string,
  options: {
    open?: boolean;
    openId?: string;
    detailed?: boolean;
    includeArchived?: boolean;
    historical?: Array<{ sessionId: string; archived: boolean }>;
  } = {}
) {
  let inventory!: Parameters<typeof followSessions>[0];
  let historical!: Parameters<typeof followHistoricalThreads>[0];
  const watches: SummaryWatch[] = [];
  vi.mocked(followSessions).mockImplementation((handlers) => {
    inventory = handlers;
    return () => {};
  });
  vi.mocked(followHistoricalThreads).mockImplementation((handlers) => {
    historical = handlers;
    return () => {};
  });
  vi.mocked(followSessionSummaries).mockImplementation((request, handlers) => {
    watches.push([request, handlers]);
    return () => {};
  });
  const value = threadView();
  const observed = create(SessionSchema, { sessionId: value.metadata.threadId, createdAt: value.metadata.createdAt });
  const historicalMetadata = (options.historical ?? []).map((record) => {
    const item = threadView({
      metadata: { threadId: record.sessionId },
      summary: { environment: undefined },
      session: undefined,
      historical: true,
    });
    return item.metadata;
  });
  const listing = { limit: 50, search: null, includeArchived: options.includeArchived ?? false };
  function Probe(): JSX.Element {
    return (
      <span>
        {read(
          useThreadsLive(listing, options.openId ?? (options.open ? value.metadata.threadId : null), options.detailed)
        )}
      </span>
    );
  }
  const { container } = await mountWithMantine(<Probe />);
  await act(async () => {
    inventory.onOpen(true);
    inventory.onConnection({ phase: "live", since: 0 });
    inventory.onFrame(create(WatchSessionsResponseSchema, { frame: { case: "session", value: observed } }));
    inventory.onFrame(create(WatchSessionsResponseSchema, { frame: { case: "caughtUp", value: {} } }));
    historical.onOpen(true);
    historical.onConnection({ phase: "live", since: 0 });
    for (const record of options.historical ?? [])
      historical.onFrame(
        create(WatchHistoricalThreadsResponseSchema, {
          frame: { case: "thread", value: create(HistoricalThreadSchema, record) },
        })
      );
    historical.onFrame(create(WatchHistoricalThreadsResponseSchema, { frame: { case: "caughtUp", value: {} } }));
    metadataOpening([value.metadata, ...historicalMetadata]);
  });
  const [request, selected] = watches.find(([request]) => request.selected !== undefined)!;
  const sendSummary = (observation: MessageInitShape<typeof WatchSessionSummariesResponseSchema>["observation"]) =>
    act(async () => selected.onFrame(create(WatchSessionSummariesResponseSchema, { observation })));
  await sendSummary({ case: "snapshot", value: { summaries: [value.summary] } });
  const metadata = vi.mocked(followThreadMetadata).mock.calls.at(-1)![0];
  return { probe: container.querySelector("span")!, inventory, historical, metadata, sendSummary, value, request };
}

it("updates watched summaries without reopening the metadata watch", async () => {
  const { probe, sendSummary, value } = await liveThread(
    (live) => live.snapshot?.threads[0]?.summary.projectionEpoch ?? "missing"
  );
  await sendSummary({ case: "summary", value: { ...value.summary, projectionEpoch: "epoch-2" } });
  expect(probe.textContent).toBe("epoch-2");
  expect(followThreadMetadata).toHaveBeenCalledTimes(1);
});

it("keeps the last Thread names through a reconnect's replay until its caughtUp", async () => {
  const { probe, metadata, value } = await liveThread((live) => live.snapshot?.threads[0]?.metadata.name ?? "unnamed");
  const upsert = (name: string) =>
    metadata.onFrame(
      create(WatchThreadMetadataResponseSchema, {
        frame: { case: "upsert", value: { ...value.metadata, name } },
        updatesConnected: true,
      })
    );
  const caughtUp = () =>
    metadata.onFrame(
      create(WatchThreadMetadataResponseSchema, { frame: { case: "caughtUp", value: {} }, updatesConnected: true })
    );
  await act(async () => {
    upsert("test-renamed");
    caughtUp();
  });
  expect(probe.textContent).toBe("test-renamed");
  await act(async () => {
    metadata.onConnection({ phase: "reconnecting", since: 1, attempt: 1, lastError: null });
    metadata.onOpen();
    metadata.onConnection({ phase: "live", since: 2 });
    upsert("test-renamed-while-offline");
  });
  expect(probe.textContent).toBe("test-renamed");
  await act(async () => caughtUp());
  expect(probe.textContent).toBe("test-renamed-while-offline");
});

it("replaces selected attachment fields together and clears missing values", async () => {
  const { probe, sendSummary, value } = await liveThread((live) => {
    const summary = live.snapshot?.threads[0]?.summary;
    return [summary?.projectionEpoch, summary?.attached?.spec?.model, summary?.attached?.spec?.reasoningEffort].join(
      "/"
    );
  });
  const sessionId = value.summary.sessionId;
  await sendSummary({
    case: "summaryUpdate",
    value: {
      summary: { sessionId, projectionEpoch: "epoch", attached: { spec: { model: "first", reasoningEffort: "high" } } },
      changedFields: ["projection_epoch", "attached"],
    },
  });
  expect(probe.textContent).toBe("epoch/first/high");
  await sendSummary({
    case: "summaryUpdate",
    value: { summary: { sessionId, attached: { spec: { model: "second" } } }, changedFields: ["attached"] },
  });
  expect(probe.textContent).toBe("epoch/second/");
  await sendSummary({ case: "summaryUpdate", value: { summary: { sessionId }, changedFields: ["attached"] } });
  expect(probe.textContent).toBe("epoch//");
});

it("joins historical catalog rows without requiring a Dispatcher Session", async () => {
  const id = "10000000-0000-4000-8000-000000000012";
  const { probe } = await liveThread(
    (live) =>
      live.snapshot?.threads
        .map(
          (thread) =>
            thread.metadata.threadId + ":" + (thread.historical === true) + ":" + (thread.session !== undefined)
        )
        .join("|") ?? "loading",
    { historical: [{ sessionId: id, archived: false }] }
  );

  expect(probe.textContent).toContain(id + ":true:false");
});

it("keeps the previous historical snapshot until a reconnect snapshot catches up", async () => {
  const id = "10000000-0000-4000-8000-000000000013";
  const { probe, historical } = await liveThread(
    (live) =>
      String(live.snapshot?.archived_count ?? "loading") + ":" + String(live.snapshot?.threads.length ?? "loading"),
    { historical: [{ sessionId: id, archived: false }], includeArchived: true }
  );
  expect(probe.textContent).toBe("0:2");

  await act(async () => {
    historical.onConnection({ phase: "reconnecting", since: 1, attempt: 1, lastError: "disconnected" });
    historical.onFrame(
      create(WatchHistoricalThreadsResponseSchema, { frame: { case: "reconnectRequired", value: {} } })
    );
    historical.onOpen(true);
    historical.onConnection({ phase: "live", since: 2 });
    historical.onFrame(
      create(WatchHistoricalThreadsResponseSchema, {
        frame: {
          case: "thread",
          value: create(HistoricalThreadSchema, { sessionId: id, archived: true }),
        },
      })
    );
  });
  expect(probe.textContent).toBe("0:2");

  await act(async () =>
    historical.onFrame(create(WatchHistoricalThreadsResponseSchema, { frame: { case: "caughtUp", value: {} } }))
  );
  expect(probe.textContent).toBe("1:2");
});

it.each([
  { options: {}, lastEvent: false, model: false },
  { options: { detailed: true }, lastEvent: true, model: false },
  { options: { open: true }, lastEvent: false, model: true },
])("requests activity fields only for the view that displays them: $options", async ({ options, lastEvent, model }) => {
  const { request } = await liveThread(() => "", options);
  const fields = request.selected!.fieldMask!.paths!;
  expect(fields).toContain("last_turn_status");
  expect(fields.includes("last_event_at")).toBe(lastEvent);
  expect(fields.includes("last_model_activity_at")).toBe(model);
  expect(fields.includes("idle_since")).toBe(model);
});

it("watches activity only for the open Thread and switches it when navigation changes", async () => {
  let inventory!: Parameters<typeof followSessions>[0];
  let historical!: Parameters<typeof followHistoricalThreads>[0];
  const watches: { request: SummaryWatch[0]; handlers: SummaryWatch[1]; stopped: boolean }[] = [];
  vi.mocked(followSessions).mockImplementation((handlers) => {
    inventory = handlers;
    return () => {};
  });
  vi.mocked(followHistoricalThreads).mockImplementation((handlers) => {
    historical = handlers;
    return () => {};
  });
  vi.mocked(followSessionSummaries).mockImplementation((request, handlers) => {
    const watch = { request, handlers, stopped: false };
    watches.push(watch);
    return () => {
      watch.stopped = true;
    };
  });
  const first = threadView({ metadata: { threadId: "first" } });
  const second = threadView({ metadata: { threadId: "second" } });
  const threads = [first, second];
  const listing = { limit: 50, search: null, includeArchived: false };
  function Probe({ open }: { open: string | null }): JSX.Element {
    const live = useThreadsLive(listing, open);
    return (
      <span>
        {live.snapshot?.threads
          .map((thread) => `${thread.metadata.threadId}:${thread.summary.lastModelActivityAt?.seconds ?? "none"}`)
          .join(",") ?? "loading"}
      </span>
    );
  }
  const mounted = await mountWithMantine(<Probe open="first" />);
  await act(async () => {
    inventory.onOpen(true);
    inventory.onConnection({ phase: "live", since: 0 });
    for (const thread of threads)
      inventory.onFrame(
        create(WatchSessionsResponseSchema, {
          frame: {
            case: "session",
            value: create(SessionSchema, {
              sessionId: thread.metadata.threadId,
              createdAt: thread.metadata.createdAt,
            }),
          },
        })
      );
    inventory.onFrame(create(WatchSessionsResponseSchema, { frame: { case: "caughtUp", value: {} } }));
    historical.onOpen(true);
    historical.onConnection({ phase: "live", since: 0 });
    historical.onFrame(create(WatchHistoricalThreadsResponseSchema, { frame: { case: "caughtUp", value: {} } }));
    metadataOpening(threads.map((thread) => thread.metadata));
  });
  const active = () => watches.filter((watch) => !watch.stopped && watch.request.selected !== undefined);
  const byId = (id: string) => active().find((watch) => watch.request.selected!.sessionIds!.includes(id))!;
  const fields = (id: string) => byId(id).request.selected!.fieldMask!.paths;
  expect(active()).toHaveLength(2);
  expect(fields("first")).toContain("last_model_activity_at");
  expect(fields("second")).not.toContain("last_model_activity_at");
  const sendSnapshots = async () =>
    act(async () => {
      for (const watch of active()) {
        const ids = watch.request.selected!.sessionIds!;
        watch.handlers.onFrame(
          create(WatchSessionSummariesResponseSchema, {
            observation: {
              case: "snapshot",
              value: {
                summaries: threads
                  .filter((thread) => ids.includes(thread.metadata.threadId))
                  .map((thread) => thread.summary),
              },
            },
          })
        );
      }
    });
  await sendSnapshots();
  expect(mounted.container.textContent).toContain("first");
  await act(async () => {
    byId("first").handlers.onFrame(
      create(WatchSessionSummariesResponseSchema, {
        observation: {
          case: "summaryUpdate",
          value: {
            summary: { sessionId: "first", lastModelActivityAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")) },
            changedFields: ["last_model_activity_at"],
          },
        },
      })
    );
  });
  expect(mounted.container.textContent).toContain("first:1767225600");
  await mounted.rerender(<Probe open="second" />);
  expect(mounted.container.textContent).toContain("first");
  expect(fields("first")).not.toContain("last_model_activity_at");
  expect(fields("second")).toContain("last_model_activity_at");
  await sendSnapshots();
  expect(mounted.container.textContent).toContain("second");
});

it("marks Dispatcher activity stale when the inventory watch reconnects", async () => {
  const { probe, inventory, value } = await liveThread((live) =>
    [
      live.snapshot?.activity_current,
      live.snapshot?.threads[0]?.session?.identity?.name ??
        (live.snapshot?.threads[0]?.session ? "original" : "missing"),
    ].join(":")
  );
  expect(probe.textContent).toBe("true:original");
  await act(async () =>
    inventory.onConnection({ phase: "reconnecting", since: 0, attempt: 1, lastError: "disconnected" })
  );
  expect(probe.textContent).toBe("false:original");
  await act(async () => {
    inventory.onOpen(true);
    inventory.onConnection({ phase: "live", since: 1 });
  });
  await act(async () =>
    inventory.onFrame(
      create(WatchSessionsResponseSchema, {
        frame: { case: "session", value: { sessionId: value.metadata.threadId, identity: { name: "updated" } } },
      })
    )
  );
  expect(probe.textContent).toBe("false:original");
  await act(async () =>
    inventory.onFrame(create(WatchSessionsResponseSchema, { frame: { case: "caughtUp", value: {} } }))
  );
  expect(probe.textContent).toBe("true:updated");
});
