// @vitest-environment happy-dom
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { WatchSessionSummariesResponseSchema } from "../../history_service/api/history_service_pb";
import { act, type JSX } from "react";
import { afterEach, expect, it, vi } from "vitest";
import {
  HistoricalSessionSchema,
  SessionSchema,
  WatchHistoricalSessionsResponseSchema,
  WatchSessionsResponseSchema,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { cleanupMounted, mountWithMantine } from "../../../util/frontend/testing/react";
import { followSessions, followHistoricalSessions } from "../transport/session_dispatcher_client";
import { followSessionMetadata } from "../transport/session_metadata";
import { type SessionMetadata, WatchSessionMetadataResponseSchema } from "../../app/api/app_service_pb";
import { followSessionSummaries } from "../transport/history_service_client";
import { sessionListFixture } from "./testing/state";
import { combinedConnection, useSessionsLive } from "./live";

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
  followHistoricalSessions: vi.fn(),
}));
vi.mock("../transport/session_metadata", () => ({ followSessionMetadata: vi.fn(() => () => {}) }));

/** Open the latest metadata watch connection with `rows`, through its caughtUp. */
function metadataOpening(rows: readonly SessionMetadata[]): void {
  const metadata = vi.mocked(followSessionMetadata).mock.calls.at(-1)![0];
  metadata.onOpen();
  metadata.onConnection({ phase: "live", since: 0 });
  for (const row of rows)
    metadata.onFrame(
      create(WatchSessionMetadataResponseSchema, { frame: { case: "upsert", value: row }, updatesConnected: true })
    );
  metadata.onFrame(
    create(WatchSessionMetadataResponseSchema, { frame: { case: "caughtUp", value: {} }, updatesConnected: true })
  );
}

vi.mock("../transport/history_service_client", () => ({ followSessionSummaries: vi.fn() }));

type SummaryWatch = Parameters<typeof followSessionSummaries>;

afterEach(async () => {
  await cleanupMounted();
  vi.resetAllMocks();
});

/**
 * Mounts a probe of `useSessionsLive` over mocked watches, once the inventory, App metadata and selected
 * summaries watches have delivered one Session. The probe shows what `read` makes of the live Sessions.
 */
async function liveSession(
  read: (live: ReturnType<typeof useSessionsLive>) => string,
  options: {
    open?: boolean;
    openId?: string;
    detailed?: boolean;
    includeArchived?: boolean;
    historical?: Array<{ sessionId: string; archived: boolean }>;
  } = {}
) {
  let inventory!: Parameters<typeof followSessions>[0];
  let historical!: Parameters<typeof followHistoricalSessions>[0];
  const watches: SummaryWatch[] = [];
  vi.mocked(followSessions).mockImplementation((handlers) => {
    inventory = handlers;
    return () => {};
  });
  vi.mocked(followHistoricalSessions).mockImplementation((handlers) => {
    historical = handlers;
    return () => {};
  });
  vi.mocked(followSessionSummaries).mockImplementation((request, handlers) => {
    watches.push([request, handlers]);
    return () => {};
  });
  const value = sessionListFixture();
  const observed = create(SessionSchema, { sessionId: value.metadata.sessionId, createdAt: value.metadata.createdAt });
  const historicalMetadata = (options.historical ?? []).map((record) => {
    const item = sessionListFixture({
      metadata: { sessionId: record.sessionId },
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
          useSessionsLive(listing, options.openId ?? (options.open ? value.metadata.sessionId : null), options.detailed)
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
        create(WatchHistoricalSessionsResponseSchema, {
          frame: { case: "session", value: create(HistoricalSessionSchema, record) },
        })
      );
    historical.onFrame(create(WatchHistoricalSessionsResponseSchema, { frame: { case: "caughtUp", value: {} } }));
    metadataOpening([value.metadata, ...historicalMetadata]);
  });
  const [request, selected] = watches.find(([request]) => request.selected !== undefined)!;
  const sendSummary = (observation: MessageInitShape<typeof WatchSessionSummariesResponseSchema>["observation"]) =>
    act(async () => selected.onFrame(create(WatchSessionSummariesResponseSchema, { observation })));
  await sendSummary({ case: "upsert", value: value.summary });
  await sendSummary({ case: "caughtUp", value: {} });
  const metadata = vi.mocked(followSessionMetadata).mock.calls.at(-1)![0];
  return {
    probe: container.querySelector("span")!,
    inventory,
    historical,
    metadata,
    selected,
    sendSummary,
    value,
    request,
  };
}

it("updates watched summaries without reopening the metadata watch", async () => {
  const { probe, sendSummary, value } = await liveSession(
    (live) => live.snapshot?.sessionItems[0]?.summary.projectionEpoch ?? "missing"
  );
  await sendSummary({ case: "upsert", value: { ...value.summary, projectionEpoch: "epoch-2" } });
  expect(probe.textContent).toBe("epoch-2");
  expect(followSessionMetadata).toHaveBeenCalledTimes(1);
});

it("keeps a summary group's rows until its reconnect catches up", async () => {
  const { probe, selected, sendSummary, value } = await liveSession(
    (live) => live.snapshot?.sessionItems[0]?.summary.projectionEpoch ?? "missing"
  );
  await sendSummary({ case: "upsert", value: { ...value.summary, projectionEpoch: "epoch-2" } });
  await act(async () => selected.onOpen?.());
  await sendSummary({ case: "upsert", value: { ...value.summary, projectionEpoch: "epoch-3" } });
  expect(probe.textContent).toBe("epoch-2");
  await sendSummary({ case: "caughtUp", value: {} });
  expect(probe.textContent).toBe("epoch-3");
  // A reconnect that opens without the Session drops its summary.
  await act(async () => selected.onOpen?.());
  await sendSummary({ case: "caughtUp", value: {} });
  expect(probe.textContent).toBe("missing");
});

it("keeps the last Session names through a reconnect's replay until its caughtUp", async () => {
  const { probe, metadata, value } = await liveSession(
    (live) => live.snapshot?.sessionItems[0]?.metadata.name ?? "unnamed"
  );
  const upsert = (name: string) =>
    metadata.onFrame(
      create(WatchSessionMetadataResponseSchema, {
        frame: { case: "upsert", value: { ...value.metadata, name } },
        updatesConnected: true,
      })
    );
  const caughtUp = () =>
    metadata.onFrame(
      create(WatchSessionMetadataResponseSchema, { frame: { case: "caughtUp", value: {} }, updatesConnected: true })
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

it("joins historical catalog rows without requiring a Dispatcher Session", async () => {
  const id = "10000000-0000-4000-8000-000000000012";
  const { probe } = await liveSession(
    (live) =>
      live.snapshot?.sessionItems
        .map(
          (sessionItem) =>
            sessionItem.metadata.sessionId +
            ":" +
            (sessionItem.historical === true) +
            ":" +
            (sessionItem.session !== undefined)
        )
        .join("|") ?? "loading",
    { historical: [{ sessionId: id, archived: false }] }
  );

  expect(probe.textContent).toContain(id + ":true:false");
});

it("keeps the previous historical snapshot until a reconnect snapshot catches up", async () => {
  const id = "10000000-0000-4000-8000-000000000013";
  const { probe, historical } = await liveSession(
    (live) =>
      String(live.snapshot?.archived_count ?? "loading") +
      ":" +
      String(live.snapshot?.sessionItems.length ?? "loading"),
    { historical: [{ sessionId: id, archived: false }], includeArchived: true }
  );
  expect(probe.textContent).toBe("0:2");

  await act(async () => {
    historical.onConnection({ phase: "reconnecting", since: 1, attempt: 1, lastError: "disconnected" });
    historical.onFrame(
      create(WatchHistoricalSessionsResponseSchema, { frame: { case: "reconnectRequired", value: {} } })
    );
    historical.onOpen(true);
    historical.onConnection({ phase: "live", since: 2 });
    historical.onFrame(
      create(WatchHistoricalSessionsResponseSchema, {
        frame: {
          case: "session",
          value: create(HistoricalSessionSchema, { sessionId: id, archived: true }),
        },
      })
    );
  });
  expect(probe.textContent).toBe("0:2");

  await act(async () =>
    historical.onFrame(create(WatchHistoricalSessionsResponseSchema, { frame: { case: "caughtUp", value: {} } }))
  );
  expect(probe.textContent).toBe("1:2");
});

it.each([
  { options: {}, lastEvent: false, model: false },
  { options: { detailed: true }, lastEvent: true, model: false },
  { options: { open: true }, lastEvent: false, model: true },
])("requests activity fields only for the view that displays them: $options", async ({ options, lastEvent, model }) => {
  const { request } = await liveSession(() => "", options);
  const fields = request.selected!.fieldMask!.paths!;
  expect(fields).toContain("last_turn_status");
  expect(fields.includes("last_event_at")).toBe(lastEvent);
  expect(fields.includes("last_model_activity_at")).toBe(model);
  expect(fields.includes("idle_since")).toBe(model);
});

it("watches activity only for the open Session and switches it when navigation changes", async () => {
  let inventory!: Parameters<typeof followSessions>[0];
  let historical!: Parameters<typeof followHistoricalSessions>[0];
  const watches: { request: SummaryWatch[0]; handlers: SummaryWatch[1]; stopped: boolean }[] = [];
  vi.mocked(followSessions).mockImplementation((handlers) => {
    inventory = handlers;
    return () => {};
  });
  vi.mocked(followHistoricalSessions).mockImplementation((handlers) => {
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
  const first = sessionListFixture({ metadata: { sessionId: "first" } });
  const second = sessionListFixture({ metadata: { sessionId: "second" } });
  const sessionItems = [first, second];
  const listing = { limit: 50, search: null, includeArchived: false };
  function Probe({ open }: { open: string | null }): JSX.Element {
    const live = useSessionsLive(listing, open);
    return (
      <span>
        {live.snapshot?.sessionItems
          .map(
            (sessionItem) =>
              `${sessionItem.metadata.sessionId}:${sessionItem.summary.lastModelActivityAt?.seconds ?? "none"}`
          )
          .join(",") ?? "loading"}
      </span>
    );
  }
  const mounted = await mountWithMantine(<Probe open="first" />);
  await act(async () => {
    inventory.onOpen(true);
    inventory.onConnection({ phase: "live", since: 0 });
    for (const sessionItem of sessionItems)
      inventory.onFrame(
        create(WatchSessionsResponseSchema, {
          frame: {
            case: "session",
            value: create(SessionSchema, {
              sessionId: sessionItem.metadata.sessionId,
              createdAt: sessionItem.metadata.createdAt,
            }),
          },
        })
      );
    inventory.onFrame(create(WatchSessionsResponseSchema, { frame: { case: "caughtUp", value: {} } }));
    historical.onOpen(true);
    historical.onConnection({ phase: "live", since: 0 });
    historical.onFrame(create(WatchHistoricalSessionsResponseSchema, { frame: { case: "caughtUp", value: {} } }));
    metadataOpening(sessionItems.map((sessionItem) => sessionItem.metadata));
  });
  const active = () => watches.filter((watch) => !watch.stopped && watch.request.selected !== undefined);
  const byId = (id: string) => active().find((watch) => watch.request.selected!.sessionIds!.includes(id))!;
  const fields = (id: string) => byId(id).request.selected!.fieldMask!.paths;
  expect(active()).toHaveLength(2);
  expect(fields("first")).toContain("last_model_activity_at");
  expect(fields("second")).not.toContain("last_model_activity_at");
  const sendOpenings = async () =>
    act(async () => {
      for (const watch of active()) {
        const ids = watch.request.selected!.sessionIds!;
        for (const sessionItem of sessionItems.filter((sessionItem) => ids.includes(sessionItem.metadata.sessionId)))
          watch.handlers.onFrame(
            create(WatchSessionSummariesResponseSchema, { observation: { case: "upsert", value: sessionItem.summary } })
          );
        watch.handlers.onFrame(
          create(WatchSessionSummariesResponseSchema, { observation: { case: "caughtUp", value: {} } })
        );
      }
    });
  await sendOpenings();
  expect(mounted.container.textContent).toContain("first");
  await act(async () => {
    byId("first").handlers.onFrame(
      create(WatchSessionSummariesResponseSchema, {
        observation: {
          case: "upsert",
          value: { ...first.summary, lastModelActivityAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")) },
        },
      })
    );
  });
  expect(mounted.container.textContent).toContain("first:1767225600");
  await mounted.rerender(<Probe open="second" />);
  expect(mounted.container.textContent).toContain("first");
  expect(fields("first")).not.toContain("last_model_activity_at");
  expect(fields("second")).toContain("last_model_activity_at");
  await sendOpenings();
  expect(mounted.container.textContent).toContain("second");
});

it("marks Dispatcher activity stale when the inventory watch reconnects", async () => {
  const { probe, inventory, value } = await liveSession((live) =>
    [
      live.snapshot?.activity_current,
      live.snapshot?.sessionItems[0]?.session?.identity?.name ??
        (live.snapshot?.sessionItems[0]?.session ? "original" : "missing"),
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
        frame: { case: "session", value: { sessionId: value.metadata.sessionId, identity: { name: "updated" } } },
      })
    )
  );
  expect(probe.textContent).toBe("false:original");
  await act(async () =>
    inventory.onFrame(create(WatchSessionsResponseSchema, { frame: { case: "caughtUp", value: {} } }))
  );
  expect(probe.textContent).toBe("true:updated");
});
