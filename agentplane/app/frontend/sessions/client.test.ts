// @vitest-environment happy-dom
import { Code } from "@connectrpc/connect";
import { connectFetch } from "../testing/connect_fetch";
import { afterEach, expect, it, vi } from "vitest";
import { create, fromJson, fromBinary, toBinary, type MessageInitShape } from "@bufbuild/protobuf";
import { connectProtoResponse } from "../testing/connect_proto";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";

import {
  archiveThread,
  batchGetDispatches,
  dispatchFromJson,
  interruptTurn,
  setSessionAdmission,
  changeModel,
  changeReasoningEffort,
  submitInput,
  CommandSubmissionRefused,
  threadObservationEntry,
  threadEvidence,
  threadNativeFrames,
  threadObservations,
  listThreadMetadata,
  listSessionDispatches,
  selectThreadWindow,
} from "./client";
import {
  HistoricalThreadSchema,
  ListSessionDispatchesRequestSchema,
  ListSessionDispatchesResponseSchema,
  ListSessionDispatchesResponse_Coverage,
  SessionSchema,
  SessionStatusSchema,
  DeliveryState,
} from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import {
  FeedStatus,
  EntityKeySchema,
  ReadEntityEvidenceRequestSchema,
  ReadNativeFramesRequestSchema,
  ReadSessionEventsRequestSchema,
  ReadSessionObservationsRequestSchema,
  ThreadEntityKind,
  SessionSummarySchema,
} from "../../../history_service/api/history/history_service_pb";
import { Harness, HarnessState, LaunchOutcome, SetupState } from "../../../proto/session_pb";
import {
  ListThreadMetadataRequestSchema,
  ListThreadMetadataResponseSchema,
  ThreadMetadataSchema,
} from "../../app_service_pb";

function watchedSession(id = "thread-id", name = "sandbox", uid = "sandbox-uid") {
  return create(SessionSchema, {
    sessionId: id,
    createdAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
    placement: { kind: { case: "environmentHosted", value: { environment: { name, uid }, harness: Harness.CLAUDE } } },
  });
}

const listing = { limit: 20, search: null, includeArchived: false };

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("keeps app metadata and History SessionSummary in their generated message shapes", () => {
  const metadata = create(ThreadMetadataSchema, {
    threadId: "thread-id",
    createdAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
    name: "Generated pair",
  });
  const summary = create(SessionSummarySchema, {
    sessionId: "thread-id",
    environmentName: "sandbox",
    environmentUid: "sandbox-uid",
    attached: {
      sessionId: "thread-id",
      spec: {
        placement: {
          kind: {
            case: "environmentHosted",
            value: { environment: { name: "sandbox", uid: "sandbox-uid" }, harness: Harness.CLAUDE },
          },
        },
        model: "model",
      },
      harnessState: HarnessState.RUNNING,
      setupState: SetupState.NOT_REQUIRED,
      launchOutcome: LaunchOutcome.STARTED,
    },
  });

  const result = selectThreadWindow(
    { ...listing, limit: 1 },
    null,
    [watchedSession()],
    new Map([["thread-id", metadata]]),
    new Map([["thread-id", summary]])
  );

  expect(result.threads).toEqual([{ metadata: { ...metadata, archived: false }, summary, session: watchedSession() }]);
});

it("filters and counts archives from Dispatcher, not App metadata", () => {
  const session = watchedSession();
  session.status = create(SessionStatusSchema, { archived: true });
  const metadata = create(ThreadMetadataSchema, { threadId: session.sessionId, createdAt: session.createdAt });
  const rows = new Map([[session.sessionId, metadata]]);
  const hidden = selectThreadWindow(listing, null, [session], rows, new Map());
  expect(hidden.threads).toHaveLength(0);
  expect(hidden.archived_count).toBe(1);
  const shown = selectThreadWindow({ ...listing, includeArchived: true }, null, [session], rows, new Map());
  expect(shown.threads[0]?.metadata.archived).toBe(true);
  session.status.archived = false;
  const unarchived = selectThreadWindow(listing, null, [session], rows, new Map());
  expect(unarchived.threads[0]?.metadata.archived).toBe(false);
  expect(unarchived.archived_count).toBe(0);
});

it("filters Sandbox membership from Dispatcher Sessions", () => {
  const sessions = [
    watchedSession("thread-id", "sandbox", "opaque-uid"),
    watchedSession("other-thread-id", "other-sandbox", "other-uid"),
  ];
  const result = selectThreadWindow({ ...listing, sandboxUID: "opaque-uid" }, null, sessions, new Map(), new Map());
  expect(result.threads.map((thread) => thread.metadata.threadId)).toEqual(["thread-id"]);
});

function metadataPage(page: MessageInitShape<typeof ListThreadMetadataResponseSchema>): Response {
  return connectProtoResponse(
    toBinary(ListThreadMetadataResponseSchema, create(ListThreadMetadataResponseSchema, page))
  );
}

it("pages through retained receipts over the Dispatcher Connect proxy", async () => {
  const fetchPage = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const request = new Request(input, init);
    expect(new URL(request.url).pathname).toBe(
      "/upstream/dispatcher/agentplane.runner_gateway.dispatcher.SessionDispatcher/ListSessionDispatches"
    );
    expect(request.headers.get("Connect-Protocol-Version")).toBe("1");
    expect(fromBinary(ListSessionDispatchesRequestSchema, new Uint8Array(await request.arrayBuffer()))).toMatchObject({
      sessionId: "session-a",
      pageToken: "cursor+/=",
      limit: 5,
    });
    const page = create(ListSessionDispatchesResponseSchema, {
      coverage: ListSessionDispatchesResponse_Coverage.RETAINED_DISPATCH_ROWS,
      nextPageToken: "next",
    });
    return connectProtoResponse(toBinary(ListSessionDispatchesResponseSchema, page));
  });
  vi.stubGlobal("fetch", fetchPage);
  const page = await listSessionDispatches("session-a", { pageToken: "cursor+/=", limit: 5 });
  expect(page.nextPageToken).toBe("next");
  expect(fetchPage).toHaveBeenCalledOnce();
});

it("reads every App metadata page over binary Connect", async () => {
  const requests: Request[] = [];
  vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit) => {
    requests.push(new Request(input, init));
    return Promise.resolve(
      metadataPage(
        requests.length === 1
          ? { threads: [{ threadId: "first", name: "Generated name" }], nextPageToken: "next+/=" }
          : { threads: [{ threadId: "second" }] }
      )
    );
  });
  const metadata = await listThreadMetadata();
  expect([...metadata.keys()]).toEqual(["first", "second"]);
  expect(metadata.get("first")?.name).toBe("Generated name");
  expect(requests).toHaveLength(2);
  for (const [index, request] of requests.entries()) {
    expect(new URL(request.url).pathname).toBe("/upstream/app/agentplane.app.AppService/ListThreadMetadata");
    expect(request.method).toBe("POST");
    expect(request.headers.get("Content-Type")).toBe("application/proto");
    expect(fromBinary(ListThreadMetadataRequestSchema, new Uint8Array(await request.arrayBuffer()))).toMatchObject({
      limit: 200,
      pageToken: index === 0 ? "" : "next+/=",
    });
  }
});

it("rejects incomplete App metadata when page tokens cycle", async () => {
  const fetch = vi
    .fn()
    .mockResolvedValueOnce(metadataPage({ threads: [{ threadId: "first" }], nextPageToken: "a" }))
    .mockResolvedValueOnce(metadataPage({ nextPageToken: "b" }))
    .mockResolvedValueOnce(metadataPage({ nextPageToken: "a" }));
  vi.stubGlobal("fetch", fetch);
  await expect(listThreadMetadata()).rejects.toThrow("Thread metadata page token did not advance");
  expect(fetch).toHaveBeenCalledTimes(3);
});

it.each([
  { label: "a retained harness", historicalHarness: Harness.CLAUDE },
  { label: "no retained harness provenance", historicalHarness: Harness.UNSPECIFIED },
])("uses $label when archived History has no live placement", ({ historicalHarness }) => {
  const metadata = create(ThreadMetadataSchema, {
    threadId: "archived-session",
    createdAt: timestampFromDate(new Date("2026-11-04T00:00:00Z")),
  });
  const summary = create(SessionSummarySchema, {
    sessionId: "archived-session",
    feedStatus: FeedStatus.ENDED,
    environmentName: "archived-sandbox",
    environmentUid: "archived-sandbox-uid",
    attached: {
      spec: { model: "archived-model" },
      historicalHarness,
      harnessState: HarnessState.STOPPED,
      setupState: SetupState.NOT_REQUIRED,
      launchOutcome: LaunchOutcome.STARTED,
    },
  });

  const result = selectThreadWindow(
    { ...listing, includeArchived: true },
    null,
    [watchedSession("archived-session", "archived-sandbox", "archived-sandbox-uid")],
    new Map([["archived-session", metadata]]),
    new Map([["archived-session", summary]])
  );
  expect(result.threads).toHaveLength(1);
  expect(result.threads[0]?.summary.attached?.historicalHarness).toBe(historicalHarness);
});

it("lists a Dispatcher Session without History or App metadata and excludes History-only metadata", () => {
  const session = watchedSession("test-unrecorded-session");
  const historyOnly = create(ThreadMetadataSchema, {
    threadId: "test-history-only",
    createdAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
    name: "History-only thread",
  });
  const result = selectThreadWindow(listing, null, [session], new Map([["test-history-only", historyOnly]]), new Map());
  expect(result.threads.map((thread) => thread.metadata.threadId)).toEqual([session.sessionId]);
  expect(result.threads[0]?.session).toEqual(session);
  expect(result.threads[0]?.summary.attached).toBeUndefined();
});

it("keeps historical catalog rows visible without App metadata or a History summary", () => {
  const id = "10000000-0000-4000-8000-000000000009";
  const record = create(HistoricalThreadSchema, { sessionId: id, archived: false });

  const result = selectThreadWindow(listing, null, [], new Map(), new Map(), new Map([[id, record]]));

  expect(result.threads).toHaveLength(1);
  expect(result.threads[0]).toMatchObject({
    metadata: { threadId: id, archived: false },
    summary: { sessionId: id },
    historical: true,
  });
  expect(result.threads[0]?.session).toBeUndefined();
});

it("includes historical archives in search, count and filtering while live Sessions win duplicate IDs", () => {
  const historicalId = "10000000-0000-4000-8000-000000000010";
  const liveId = "10000000-0000-4000-8000-000000000011";
  const archived = create(HistoricalThreadSchema, { sessionId: historicalId, archived: true });
  const duplicate = create(HistoricalThreadSchema, { sessionId: liveId, archived: true });
  const archivedMetadata = create(ThreadMetadataSchema, {
    threadId: historicalId,
    name: "Old investigation",
    createdAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
  });
  const live = watchedSession(liveId);
  const liveMetadata = create(ThreadMetadataSchema, { threadId: liveId, createdAt: live.createdAt });
  const historicalRows = new Map([
    [historicalId, archived],
    [liveId, duplicate],
  ]);
  const rows = new Map([
    [historicalId, archivedMetadata],
    [liveId, liveMetadata],
  ]);

  const filtered = selectThreadWindow({ ...listing, search: "old" }, null, [live], rows, new Map(), historicalRows);
  expect(filtered.threads).toHaveLength(0);
  expect(filtered.archived_count).toBe(1);
  const shown = selectThreadWindow(
    { ...listing, search: "old", includeArchived: true },
    null,
    [live],
    rows,
    new Map(),
    historicalRows
  );
  expect(shown.threads.map((thread) => thread.metadata.threadId)).toEqual([historicalId]);
  const liveWins = selectThreadWindow(
    { ...listing, includeArchived: true },
    null,
    [live],
    rows,
    new Map(),
    historicalRows
  );
  expect(liveWins.threads.find((thread) => thread.metadata.threadId === liveId)).toMatchObject({
    session: live,
    metadata: { archived: false },
  });
  expect(liveWins.threads.find((thread) => thread.metadata.threadId === liveId)?.historical).toBeUndefined();
});

it.each(["before", "after"] as const)("preserves %s archive cursors above JS integer precision", async (direction) => {
  const requests: Request[] = [];
  vi.stubGlobal(
    "fetch",
    connectFetch((input: RequestInfo | URL, init?: RequestInit) => {
      const request = new Request(input, init);
      requests.push(request);
      const body = JSON.parse(String(init?.body)) as Record<string, string>;
      const bound = BigInt(body[`${direction}Cursor`]!);
      const cursors =
        direction === "before"
          ? Array.from({ length: 30 }, (_, index) => (bound - 30n + BigInt(index)).toString())
          : [(bound + 1n).toString()];
      return Promise.resolve(
        Response.json({
          lastCursor: (direction === "before" ? bound - 1n : bound + 1n).toString(),
          observations: cursors.map((cursor) => ({ cursor, kind: "EVENT_KIND_NATIVE" })),
          settled: [],
        })
      );
    })
  );
  await threadObservations(
    create(ReadSessionObservationsRequestSchema, {
      sessionId: "test-thread",
      beforeCursor: direction === "before" ? 9007199254740993n : undefined,
      afterCursor: direction === "after" ? 9007199254740993n : undefined,
      limit: 30,
    })
  );
  expect(requests).toHaveLength(1);
  const url = new URL(requests[0]!.url);
  expect(url.pathname).toBe("/upstream/history/agentplane.history_service.HistoryService/ReadSessionObservations");
  expect(await requests[0]!.json()).toEqual({
    sessionId: "test-thread",
    [`${direction}Cursor`]: "9007199254740993",
    limit: 30,
  });
});

it.each([
  {
    label: "latest",
    request: {},
    observations: [
      { cursor: "31", kind: "EVENT_KIND_HARNESS_STDERR" },
      { cursor: "34", kind: "EVENT_KIND_ITEM_COMPLETED" },
    ],
    settled: [
      { first: "1", last: "30" },
      { first: "32", last: "33" },
    ],
    cursors: ["31", "34"],
  },
  {
    label: "older",
    request: { before: "32" },
    observations: [{ cursor: "31", kind: "EVENT_KIND_HARNESS_STDERR" }],
    settled: [{ first: "1", last: "30" }],
    cursors: ["31"],
  },
  {
    label: "newer",
    request: { after: "31" },
    observations: [{ cursor: "34", kind: "EVENT_KIND_ITEM_COMPLETED" }],
    settled: [{ first: "32", last: "33" }],
    cursors: ["34"],
  },
])(
  "accepts short $label History pages when settlements cover missing cursors",
  async ({ request, observations, settled, cursors }) => {
    vi.stubGlobal(
      "fetch",
      connectFetch(() => Promise.resolve(Response.json({ lastCursor: "34", observations, settled })))
    );
    const bounds = request as { before?: string; after?: string };
    await expect(
      threadObservations(
        create(ReadSessionObservationsRequestSchema, {
          sessionId: "test-thread",
          beforeCursor: bounds.before === undefined ? undefined : BigInt(bounds.before),
          afterCursor: bounds.after === undefined ? undefined : BigInt(bounds.after),
          limit: 30,
        })
      )
    ).resolves.toMatchObject({
      lastCursor: 34n,
      observations: cursors.map((cursor) => ({ cursor: BigInt(cursor) })),
      settled: settled.map((range) => ({ first: BigInt(range.first), last: BigInt(range.last) })),
    });
  }
);

it.each([
  { label: "an uncovered gap", cursor: {}, lastCursor: "3", observations: [{ cursor: "1" }, { cursor: "3" }] },
  { label: "an entry past the watermark", cursor: {}, lastCursor: "0", observations: [{ cursor: "1" }] },
  { label: "missing entries", cursor: {}, lastCursor: "3", observations: [] },
  { label: "a cursor past the watermark", cursor: { after: "1" }, lastCursor: "0", observations: [] },
  {
    label: "entries before the requested cursor",
    cursor: { after: "2" },
    lastCursor: "7",
    observations: [{ cursor: "1" }, { cursor: "2" }],
  },
])("rejects an observation page with $label", async ({ cursor, lastCursor, observations }) => {
  vi.stubGlobal(
    "fetch",
    connectFetch(() => Promise.resolve(Response.json({ lastCursor, observations, settled: [] })))
  );
  const bounds = cursor as { before?: string; after?: string };
  await expect(
    threadObservations(
      create(ReadSessionObservationsRequestSchema, {
        sessionId: "test-thread",
        beforeCursor: bounds.before === undefined ? undefined : BigInt(bounds.before),
        afterCursor: bounds.after === undefined ? undefined : BigInt(bounds.after),
        limit: 30,
      })
    )
  ).rejects.toThrow();
});

it("reads one History event with generated requests and keeps the 64-bit cursor exact", async () => {
  const requests: Request[] = [];
  const cursor = "9007199254740993";
  vi.stubGlobal(
    "fetch",
    connectFetch((input: RequestInfo | URL, init?: RequestInit) => {
      const request = new Request(input, init);
      requests.push(request);
      const path = new URL(request.url).pathname;
      if (path.endsWith("/GetSessionSummary")) {
        return Promise.resolve(Response.json({ sessionId: "test-thread", foldedThrough: cursor }));
      }
      if (path.endsWith("/ReadSessionObservations")) {
        return Promise.resolve(Response.json({ lastCursor: cursor, observations: [], settled: [] }));
      }
      return Promise.resolve(
        Response.json({
          lastCursor: cursor,
          entries: [{ cursor, event: {} }],
          settlements: [],
          removed: [],
        })
      );
    })
  );

  await expect(
    threadObservationEntry(
      create(ReadSessionEventsRequestSchema, {
        sessionId: "test-thread",
        afterCursor: BigInt(cursor) - 1n,
        limit: 1,
      })
    )
  ).resolves.toMatchObject({
    lastCursor: BigInt(cursor),
    entries: [{ cursor: BigInt(cursor) }],
  });
  expect(requests.map((request) => new URL(request.url).pathname)).toEqual([
    "/upstream/history/agentplane.history_service.HistoryService/GetSessionSummary",
    "/upstream/history/agentplane.history_service.HistoryService/ReadSessionObservations",
    "/upstream/history/agentplane.history_service.HistoryService/ReadSessionEvents",
  ]);
  expect(await requests[2]!.json()).toMatchObject({
    sessionId: "test-thread",
    afterCursor: "9007199254740992",
    limit: 1,
  });
});

it("treats a settled History cursor as an absent observation", async () => {
  vi.stubGlobal(
    "fetch",
    connectFetch((input: RequestInfo | URL, init?: RequestInit) => {
      const request = new Request(input, init);
      const path = new URL(request.url).pathname;
      if (path.endsWith("/GetSessionSummary")) return Promise.resolve(Response.json({ foldedThrough: 20 }));
      if (path.endsWith("/ReadSessionObservations")) {
        return Promise.resolve(Response.json({ lastCursor: 20, observations: [], settled: [] }));
      }
      return Promise.resolve(
        Response.json({
          lastCursor: 20,
          entries: [{ cursor: "11", event: {} }],
          settlements: [{ ranges: [{ first: "10", last: "10" }] }],
          removed: [],
        })
      );
    })
  );

  await expect(
    threadObservationEntry(
      create(ReadSessionEventsRequestSchema, { sessionId: "test-thread", afterCursor: 9n, limit: 1 })
    )
  ).rejects.toMatchObject({ code: Code.NotFound });
});

it("passes History protobuf evidence and native frame pages through unchanged", async () => {
  const requests: Request[] = [];
  vi.stubGlobal(
    "fetch",
    connectFetch((input: RequestInfo | URL, init?: RequestInit) => {
      const request = new Request(input, init);
      requests.push(request);
      return Promise.resolve(
        request.url.endsWith("/ReadEntityEvidence")
          ? Response.json({
              observations: [{ observationCursor: "9007199254740993", hasNative: true }],
              nextAfterCursor: "9007199254740993",
            })
          : Response.json({
              frames: [{ sourceSequence: "9007199254740994", entry: { cursor: "9007199254740994" } }],
              nextAfterSequence: "9007199254740994",
            })
      );
    })
  );

  await expect(
    threadEvidence(
      create(ReadEntityEvidenceRequestSchema, {
        sessionId: "session-id",
        projectionEpoch: "history-v1",
        entity: create(EntityKeySchema, { entityKind: ThreadEntityKind.ITEM, entityId: "item-id" }),
        afterCursor: 9007199254740992n,
        limit: 30,
      })
    )
  ).resolves.toMatchObject({
    observations: [{ observationCursor: 9007199254740993n, hasNative: true }],
    nextAfterCursor: 9007199254740993n,
  });
  await expect(
    threadNativeFrames(
      create(ReadNativeFramesRequestSchema, {
        sessionId: "session-id",
        projectionEpoch: "history-v1",
        entity: create(EntityKeySchema, { entityKind: ThreadEntityKind.ITEM, entityId: "item-id" }),
        observationCursor: 9007199254740993n,
        afterSequence: 9007199254740992n,
        limit: 30,
      })
    )
  ).resolves.toMatchObject({
    frames: [{ sourceSequence: 9007199254740994n, entry: { cursor: 9007199254740994n } }],
    nextAfterSequence: 9007199254740994n,
  });

  for (const [request, route] of [
    [requests[0]!, "/upstream/history/agentplane.history_service.HistoryService/ReadEntityEvidence"],
    [requests[1]!, "/upstream/history/agentplane.history_service.HistoryService/ReadNativeFrames"],
  ] as const) {
    expect(request.method).toBe("POST");
    expect(new URL(request.url).pathname).toBe(route);
    const body = await request.clone().json();
    expect(body.sessionId).toBe("session-id");
    expect(body).toMatchObject({
      projectionEpoch: "history-v1",
      limit: 30,
    });
    const entity = fromJson(EntityKeySchema, body.entity);
    expect(entity.entityKind).toBe(ThreadEntityKind.ITEM);
    expect(entity.entityId).toBe("item-id");
  }
  expect(await requests[0]!.clone().json()).toMatchObject({ afterCursor: "9007199254740992" });
  expect(await requests[1]!.clone().json()).toMatchObject({
    observationCursor: "9007199254740993",
    afterSequence: "9007199254740992",
  });
});
const input = { commandId: "immutable-command", text: "keep this input" };
const target = { environmentUid: "original-uid" };

it.each([
  [504, 4],
  [502, 14],
  [408, undefined],
  [404, 5],
  [400, 9],
  [429, 8],
])("keeps HTTP %i / gRPC %s without a receipt unconfirmed", async (status, code) => {
  vi.stubGlobal(
    "fetch",
    connectFetch(async () => Response.json({ code, message: "not confirmed" }, { status }))
  );
  const failure: unknown = await submitInput("thread", input.commandId, input.text).catch((error: unknown) => error);
  expect(failure).toBeInstanceOf(Error);
  expect(failure).not.toBeInstanceOf(CommandSubmissionRefused);
});

it.each([
  [400, 3],
  [409, 6],
  [403, 7],
  [403, undefined],
])("recognizes HTTP %i / gRPC %s invariant or authorization rejection", async (status, code) => {
  vi.stubGlobal(
    "fetch",
    connectFetch(async () => Response.json({ code, message: "refused" }, { status }))
  );
  await expect(submitInput("thread", input.commandId, input.text)).rejects.toBeInstanceOf(CommandSubmissionRefused);
});

it.each([
  {
    operation: "SubmitInput",
    fields: { text: input.text },
    call: () => submitInput("thread", input.commandId, input.text),
  },
  {
    operation: "ChangeModel",
    fields: { model: "vendor/model" },
    call: () => changeModel("thread", input.commandId, "vendor/model"),
  },
  {
    operation: "ChangeReasoningEffort",
    fields: { effort: "high" },
    call: () => changeReasoningEffort("thread", input.commandId, "high"),
  },
  {
    operation: "InterruptTurn",
    fields: { turnId: "turn-id" },
    call: () => interruptTurn("thread", input.commandId, "turn-id"),
  },
])("uses the generated $operation route and preserves a queued Dispatch", async ({ operation, fields, call }) => {
  const requests: Request[] = [];
  vi.stubGlobal(
    "fetch",
    connectFetch(async (url: RequestInfo | URL, init?: RequestInit) => {
      requests.push(new Request(url, init));
      return Response.json({
        dispatch: {
          commandId: input.commandId,
          sessionId: "thread",
          ...target,
          state: "DELIVERY_STATE_QUEUED_IN_DISPATCHER",
          reason: "sandbox_resuming",
          updatedAt: "2026-10-14T12:00:00Z",
        },
      });
    })
  );
  const result = await call();
  expect(result).toMatchObject({
    commandId: input.commandId,
    sessionId: "thread",
    ...target,
    state: DeliveryState.QUEUED_IN_DISPATCHER,
    reason: "sandbox_resuming",
    updatedAt: { seconds: BigInt(Date.parse("2026-10-14T12:00:00Z") / 1000), nanos: 0 },
  });
  expect(result.admission).toBeUndefined();
  expect(requests).toHaveLength(1);
  expect(new URL(requests[0]!.url).pathname).toBe(
    `/upstream/dispatcher/agentplane.runner_gateway.dispatcher.SessionDispatcher/${operation}`
  );
  expect(requests[0]!.method).toBe("POST");
  expect(await requests[0]!.json()).toEqual({
    sessionId: "thread",
    commandId: input.commandId,
    ...fields,
  });
});

it.each([true, false])("sends archive=%s to the Dispatcher", async (archived) => {
  const requests: Request[] = [];
  vi.stubGlobal(
    "fetch",
    connectFetch(async (url: RequestInfo | URL, init?: RequestInit) => {
      requests.push(new Request(url, init));
      return Response.json({});
    })
  );
  await archiveThread("thread", archived);
  expect(new URL(requests[0]!.url).pathname).toBe(
    `/upstream/dispatcher/agentplane.runner_gateway.dispatcher.SessionDispatcher/${archived ? "Archive" : "Unarchive"}Session`
  );
  expect(await requests[0]!.json()).toEqual({ sessionId: "thread" });
});

it.each([true, false])("uses the historical archive route when archived=%s", async (archived) => {
  const requests: Request[] = [];
  vi.stubGlobal(
    "fetch",
    connectFetch(async (url: RequestInfo | URL, init?: RequestInit) => {
      requests.push(new Request(url, init));
      return Response.json({ thread: { sessionId: "thread", archived } });
    })
  );
  const result = await archiveThread("thread", archived, true);
  expect(new URL(requests[0]!.url).pathname).toBe(
    `/upstream/dispatcher/agentplane.runner_gateway.dispatcher.SessionDispatcher/${archived ? "Archive" : "Unarchive"}HistoricalThread`
  );
  expect(await requests[0]!.json()).toEqual({ sessionId: "thread" });
  expect(result).toMatchObject({ sessionId: "thread", archived });
});

it.each(["close", "reopen"] as const)(
  "sends a Session %s to the Dispatcher over Connect and refuses a rejected one",
  async (action) => {
    const requests: Request[] = [];
    let status = 200;
    vi.stubGlobal(
      "fetch",
      connectFetch(async (url: RequestInfo | URL, init?: RequestInit) => {
        requests.push(new Request(url, init));
        return Response.json(status === 200 ? { session: { sessionId: "thread" } } : { code: 9, message: "no" }, {
          status,
        });
      })
    );
    await setSessionAdmission("thread", action);
    expect(new URL(requests[0]!.url).pathname).toBe(
      `/upstream/dispatcher/agentplane.runner_gateway.dispatcher.SessionDispatcher/${action === "close" ? "CloseSession" : "ReopenSession"}`
    );
    expect(await requests[0]!.json()).toEqual({ sessionId: "thread" });
    expect(requests[0]!.method).toBe("POST");
    status = 400;
    await expect(setSessionAdmission("thread", action)).rejects.toThrow(`Session ${action} refused`);
  }
);

it.each([
  {},
  { dispatch: { commandId: input.commandId, sessionId: "thread", ...target } },
  {
    dispatch: {
      commandId: "other-command",
      sessionId: "thread",
      ...target,
      state: "DELIVERY_STATE_QUEUED_IN_DISPATCHER",
    },
  },
  {
    dispatch: {
      commandId: input.commandId,
      sessionId: "other-session",
      ...target,
      state: "DELIVERY_STATE_QUEUED_IN_DISPATCHER",
    },
  },
])("does not acknowledge a missing or mismatched generated receipt: %j", async (body) => {
  vi.stubGlobal(
    "fetch",
    connectFetch(async () => Response.json(body))
  );
  const failure: unknown = await submitInput("thread", input.commandId, input.text).catch((error: unknown) => error);
  expect(failure).toBeInstanceOf(Error);
  expect(failure).not.toBeInstanceOf(CommandSubmissionRefused);
});

it("retries the same Session command and payload after a lost transport reply", async () => {
  const requests: Request[] = [];
  vi.stubGlobal(
    "fetch",
    connectFetch(async (url: RequestInfo | URL, init?: RequestInit) => {
      requests.push(new Request(url, init));
      throw new TypeError("connection lost");
    })
  );
  for (let attempt = 0; attempt < 2; attempt++) {
    const failure: unknown = await submitInput("thread", input.commandId, input.text).catch((error: unknown) => error);
    expect(failure).toBeInstanceOf(Error);
    expect(failure).not.toBeInstanceOf(CommandSubmissionRefused);
  }
  expect(requests).toHaveLength(2);
  for (const request of requests) {
    expect(new URL(request.url).pathname).toBe(
      "/upstream/dispatcher/agentplane.runner_gateway.dispatcher.SessionDispatcher/SubmitInput"
    );
    expect(await request.json()).toEqual({ sessionId: "thread", ...input });
  }
});

it("reads the Environment UID of a Dispatch from an older app or local record", () => {
  const dispatch = dispatchFromJson({
    commandId: input.commandId,
    sessionId: "thread",
    sandbox: "original-sandbox",
    sandboxUid: "original-uid",
    state: "DELIVERY_STATE_QUEUED_IN_DISPATCHER",
  });
  expect(dispatch.environmentUid).toBe("original-uid");
});

const batchSessionId = "5c35dc98-6f98-45f4-a536-506abe79c8af";
const legacyReceipt = {
  commandId: "legacy",
  sessionId: batchSessionId,
  operation: "OPERATION_SUBMIT_INPUT",
  state: "DELIVERY_STATE_UNKNOWN",
  reason: "Original reason from the retained deletion record.",
  receiptVersion: "9007199254740993",
};

it("reads current receipts, legacy deletion receipts, and misses in exact command ID order", async () => {
  const ids = ["current", "legacy", "missing"];
  const current = { ...legacyReceipt, commandId: "current", environmentUid: "sandbox-id" };
  const fetch = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), window.location.href);
    expect(url.pathname).toBe(
      "/upstream/dispatcher/agentplane.runner_gateway.dispatcher.SessionDispatcher/BatchGetDispatches"
    );
    expect(JSON.parse(String(init?.body))).toEqual({ sessionId: batchSessionId, commandIds: ids });
    return Promise.resolve(
      Response.json({
        results: [
          { commandId: "current", dispatch: current },
          { commandId: "legacy", legacyDeletionReceipt: legacyReceipt },
          { commandId: "missing", notFound: {} },
        ],
      })
    );
  });
  vi.stubGlobal("fetch", connectFetch(fetch));
  const results = await batchGetDispatches(batchSessionId, ids, new AbortController().signal);
  expect(results.map((row) => [row.commandId, row.result.case])).toEqual([
    ["current", "dispatch"],
    ["legacy", "legacyDeletionReceipt"],
    ["missing", "notFound"],
  ]);
  expect(results[1]?.result.value).toMatchObject({
    reason: legacyReceipt.reason,
    receiptVersion: 9007199254740993n,
  });
  expect(fetch).toHaveBeenCalledOnce();
});

it.each([
  { result: {}, error: "Missing Dispatcher result" },
  {
    result: { legacyDeletionReceipt: { ...legacyReceipt, receiptVersion: undefined } },
    error: "Dispatcher omitted a receipt revision",
  },
  {
    result: { legacyDeletionReceipt: { ...legacyReceipt, sessionId: "another-session" } },
    error: "mismatched Dispatcher destination or command",
  },
  {
    result: { legacyDeletionReceipt: { ...legacyReceipt, environmentUid: "sandbox-id" } },
    error: "Invalid legacy deletion receipt",
  },
  {
    result: { legacyDeletionReceipt: { ...legacyReceipt, commandId: "another-command" } },
    error: "mismatched Dispatcher destination or command",
  },
])("rejects a batch whose selected deletion receipt is unconfirmed ($error)", async ({ result, error }) => {
  vi.stubGlobal(
    "fetch",
    connectFetch(() => Promise.resolve(Response.json({ results: [{ commandId: "legacy", ...result }] })))
  );
  await expect(batchGetDispatches(batchSessionId, ["legacy"], new AbortController().signal)).rejects.toThrow(error);
});

it("splits a receipt read when the complete batch exceeds the server's byte limit", async () => {
  const seen: string[][] = [];
  vi.stubGlobal(
    "fetch",
    connectFetch((_input, init) => {
      const { commandIds: ids } = JSON.parse(String(init?.body)) as { commandIds: string[] };
      seen.push(ids);
      return Promise.resolve(
        ids.length > 1
          ? Response.json({ code: 8, message: "Dispatch batch exceeds 4 MiB" }, { status: 429 })
          : Response.json({ results: ids.map((commandId) => ({ commandId, notFound: {} })) })
      );
    })
  );
  const results = await batchGetDispatches(batchSessionId, ["first", "second"], new AbortController().signal);
  expect(results.map((row) => row.commandId)).toEqual(["first", "second"]);
  expect(seen).toEqual([["first", "second"], ["first"], ["second"]]);
});
