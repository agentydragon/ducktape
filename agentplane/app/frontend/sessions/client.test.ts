// @vitest-environment happy-dom
import { Code, ConnectError } from "@connectrpc/connect";
import { rpcFetch, rpcRoute } from "../testing/connect_fetch";
import { afterEach, expect, it, vi } from "vitest";
import { create, fromBinary, toBinary, type MessageInitShape } from "@bufbuild/protobuf";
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
  BatchGetDispatchesResponse_ResultSchema,
  DispatchSchema,
  ListSessionDispatchesRequestSchema,
  ListSessionDispatchesResponseSchema,
  ListSessionDispatchesResponse_Coverage,
  SessionSchema,
  SessionStatusSchema,
  SessionDispatcher,
  DeliveryState,
} from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import {
  HistoryService,
  FeedStatus,
  EntityKeySchema,
  ReadEntityEvidenceRequestSchema,
  ReadNativeFramesRequestSchema,
  ReadSessionEventsRequestSchema,
  ReadSessionObservationsRequestSchema,
  ThreadEntityKind,
  SessionSummarySchema,
} from "../../../history_service/api/history/history_service_pb";
import { Operation } from "../../../proto/command_pb";
import { Harness, HarnessState, LaunchOutcome, SetupState } from "../../../proto/session_pb";
import {
  AppService,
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
  let calls = 0;
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("app", AppService.method.listThreadMetadata, () => {
        calls += 1;
        return create(ListThreadMetadataResponseSchema, {
          threads: calls === 1 ? [{ threadId: "first" }] : [],
          nextPageToken: calls === 1 ? "a" : calls === 2 ? "b" : "a",
        });
      }),
    ])
  );
  await expect(listThreadMetadata()).rejects.toThrow("Thread metadata page token did not advance");
  expect(calls).toBe(3);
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
  const requests: unknown[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("history", HistoryService.method.readSessionObservations, (request) => {
        requests.push(request);
        const bound = direction === "before" ? request.beforeCursor! : request.afterCursor!;
        const cursors =
          direction === "before" ? Array.from({ length: 30 }, (_, index) => bound - 30n + BigInt(index)) : [bound + 1n];
        return create(HistoryService.method.readSessionObservations.output, {
          lastCursor: direction === "before" ? bound - 1n : bound + 1n,
          observations: cursors.map((cursor) => ({ cursor })),
        });
      }),
    ])
  );
  await threadObservations(
    create(ReadSessionObservationsRequestSchema, {
      sessionId: "test-thread",
      beforeCursor: direction === "before" ? 9007199254740993n : undefined,
      afterCursor: direction === "after" ? 9007199254740993n : undefined,
      limit: 30,
    })
  );
  expect(requests).toMatchObject([
    {
      sessionId: "test-thread",
      [direction === "before" ? "beforeCursor" : "afterCursor"]: 9007199254740993n,
      limit: 30,
    },
  ]);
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
      rpcFetch([
        rpcRoute("history", HistoryService.method.readSessionObservations, () =>
          create(HistoryService.method.readSessionObservations.output, {
            lastCursor: 34n,
            observations: observations.map(({ cursor }) => ({ cursor: BigInt(cursor) })),
            settled: settled.map(({ first, last }) => ({ first: BigInt(first), last: BigInt(last) })),
          })
        ),
      ])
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
    rpcFetch([
      rpcRoute("history", HistoryService.method.readSessionObservations, () =>
        create(HistoryService.method.readSessionObservations.output, {
          lastCursor: BigInt(lastCursor),
          observations: observations.map(({ cursor }) => ({ cursor: BigInt(cursor) })),
        })
      ),
    ])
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
  const requests: { method: string; request: unknown }[] = [];
  const cursor = 9007199254740993n;
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("history", HistoryService.method.getSessionSummary, (request) => {
        requests.push({ method: "GetSessionSummary", request });
        return create(SessionSummarySchema, { sessionId: "test-thread", foldedThrough: cursor });
      }),
      rpcRoute("history", HistoryService.method.readSessionObservations, (request) => {
        requests.push({ method: "ReadSessionObservations", request });
        return create(HistoryService.method.readSessionObservations.output, { lastCursor: cursor });
      }),
      rpcRoute("history", HistoryService.method.readSessionEvents, (request) => {
        requests.push({ method: "ReadSessionEvents", request });
        return create(HistoryService.method.readSessionEvents.output, {
          lastCursor: cursor,
          entries: [{ cursor, event: {} }],
        });
      }),
    ])
  );

  await expect(
    threadObservationEntry(
      create(ReadSessionEventsRequestSchema, {
        sessionId: "test-thread",
        afterCursor: cursor - 1n,
        limit: 1,
      })
    )
  ).resolves.toMatchObject({
    lastCursor: cursor,
    entries: [{ cursor }],
  });
  expect(requests.map(({ method }) => method)).toEqual([
    "GetSessionSummary",
    "ReadSessionObservations",
    "ReadSessionEvents",
  ]);
  expect(requests[2]!.request).toMatchObject({
    sessionId: "test-thread",
    afterCursor: 9007199254740992n,
    limit: 1,
  });
});

it("treats a settled History cursor as an absent observation", async () => {
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("history", HistoryService.method.getSessionSummary, () =>
        create(SessionSummarySchema, { foldedThrough: 20n })
      ),
      rpcRoute("history", HistoryService.method.readSessionObservations, () =>
        create(HistoryService.method.readSessionObservations.output, { lastCursor: 20n })
      ),
      rpcRoute("history", HistoryService.method.readSessionEvents, () =>
        create(HistoryService.method.readSessionEvents.output, {
          lastCursor: 20n,
          entries: [{ cursor: 11n, event: {} }],
          settlements: [{ ranges: [{ first: 10n, last: 10n }] }],
        })
      ),
    ])
  );

  await expect(
    threadObservationEntry(
      create(ReadSessionEventsRequestSchema, { sessionId: "test-thread", afterCursor: 9n, limit: 1 })
    )
  ).rejects.toMatchObject({ code: Code.NotFound });
});

it("passes History protobuf evidence and native frame pages through unchanged", async () => {
  const requests: { method: string; request: unknown }[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("history", HistoryService.method.readEntityEvidence, (request) => {
        requests.push({ method: "ReadEntityEvidence", request });
        return create(HistoryService.method.readEntityEvidence.output, {
          observations: [{ observationCursor: 9007199254740993n, hasNative: true }],
          nextAfterCursor: 9007199254740993n,
        });
      }),
      rpcRoute("history", HistoryService.method.readNativeFrames, (request) => {
        requests.push({ method: "ReadNativeFrames", request });
        return create(HistoryService.method.readNativeFrames.output, {
          frames: [{ sourceSequence: 9007199254740994n, entry: { cursor: 9007199254740994n } }],
          nextAfterSequence: 9007199254740994n,
        });
      }),
    ])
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

  expect(requests).toMatchObject([
    {
      method: "ReadEntityEvidence",
      request: {
        sessionId: "session-id",
        projectionEpoch: "history-v1",
        entity: { entityKind: ThreadEntityKind.ITEM, entityId: "item-id" },
        afterCursor: 9007199254740992n,
        limit: 30,
      },
    },
    {
      method: "ReadNativeFrames",
      request: {
        sessionId: "session-id",
        projectionEpoch: "history-v1",
        entity: { entityKind: ThreadEntityKind.ITEM, entityId: "item-id" },
        observationCursor: 9007199254740993n,
        afterSequence: 9007199254740992n,
        limit: 30,
      },
    },
  ]);
});
const input = { commandId: "immutable-command", text: "keep this input" };
const target = { environmentUid: "original-uid" };

it.each([
  Code.DeadlineExceeded,
  Code.Unavailable,
  Code.Canceled,
  Code.NotFound,
  Code.FailedPrecondition,
  Code.ResourceExhausted,
])("keeps Dispatcher RPC failure %i without a receipt unconfirmed", async (code) => {
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("dispatcher", SessionDispatcher.method.submitInput, () => {
        throw new ConnectError("not confirmed", code);
      }),
    ])
  );
  const failure: unknown = await submitInput("thread", input.commandId, input.text).catch((error: unknown) => error);
  expect(failure).toBeInstanceOf(Error);
  expect(failure).not.toBeInstanceOf(CommandSubmissionRefused);
});

it.each([403, 408, 429])("classifies a plain HTTP %i when no RPC status arrives", async (status) => {
  vi.stubGlobal("fetch", async () => new Response("proxy failure", { status }));
  const failure: unknown = await submitInput("thread", input.commandId, input.text).catch((error: unknown) => error);
  expect(failure).toBeInstanceOf(Error);
  expect(failure instanceof CommandSubmissionRefused).toBe(status === 403);
});

it.each([Code.InvalidArgument, Code.AlreadyExists, Code.PermissionDenied])(
  "recognizes Dispatcher RPC code %i as an invariant or authorization rejection",
  async (code) => {
    vi.stubGlobal(
      "fetch",
      rpcFetch([
        rpcRoute("dispatcher", SessionDispatcher.method.submitInput, () => {
          throw new ConnectError("refused", code);
        }),
      ])
    );
    await expect(submitInput("thread", input.commandId, input.text)).rejects.toBeInstanceOf(CommandSubmissionRefused);
  }
);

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
  const requests: { operation: string; request: unknown }[] = [];
  const queued = create(DispatchSchema, {
    commandId: input.commandId,
    sessionId: "thread",
    ...target,
    state: DeliveryState.QUEUED_IN_DISPATCHER,
    reason: "sandbox_resuming",
    updatedAt: timestampFromDate(new Date("2026-10-14T12:00:00Z")),
  });
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("dispatcher", SessionDispatcher.method.submitInput, (request) => {
        requests.push({ operation: "SubmitInput", request });
        return create(SessionDispatcher.method.submitInput.output, { dispatch: queued });
      }),
      rpcRoute("dispatcher", SessionDispatcher.method.changeModel, (request) => {
        requests.push({ operation: "ChangeModel", request });
        return create(SessionDispatcher.method.changeModel.output, { dispatch: queued });
      }),
      rpcRoute("dispatcher", SessionDispatcher.method.changeReasoningEffort, (request) => {
        requests.push({ operation: "ChangeReasoningEffort", request });
        return create(SessionDispatcher.method.changeReasoningEffort.output, { dispatch: queued });
      }),
      rpcRoute("dispatcher", SessionDispatcher.method.interruptTurn, (request) => {
        requests.push({ operation: "InterruptTurn", request });
        return create(SessionDispatcher.method.interruptTurn.output, { dispatch: queued });
      }),
    ])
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
  expect(requests).toMatchObject([
    {
      operation,
      request: {
        sessionId: "thread",
        commandId: input.commandId,
        ...fields,
      },
    },
  ]);
});

it.each([true, false])("sends archive=%s to the Dispatcher", async (archived) => {
  const requests: { method: string; request: unknown }[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("dispatcher", SessionDispatcher.method.archiveSession, (request) => {
        requests.push({ method: "ArchiveSession", request });
        return create(SessionDispatcher.method.archiveSession.output, {});
      }),
      rpcRoute("dispatcher", SessionDispatcher.method.unarchiveSession, (request) => {
        requests.push({ method: "UnarchiveSession", request });
        return create(SessionDispatcher.method.unarchiveSession.output, {});
      }),
    ])
  );
  await archiveThread("thread", archived);
  expect(requests).toMatchObject([
    { method: archived ? "ArchiveSession" : "UnarchiveSession", request: { sessionId: "thread" } },
  ]);
});

it.each([true, false])("uses the historical archive route when archived=%s", async (archived) => {
  const requests: { method: string; request: unknown }[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("dispatcher", SessionDispatcher.method.archiveHistoricalThread, (request) => {
        requests.push({ method: "ArchiveHistoricalThread", request });
        return create(SessionDispatcher.method.archiveHistoricalThread.output, {
          thread: create(HistoricalThreadSchema, { sessionId: "thread", archived }),
        });
      }),
      rpcRoute("dispatcher", SessionDispatcher.method.unarchiveHistoricalThread, (request) => {
        requests.push({ method: "UnarchiveHistoricalThread", request });
        return create(SessionDispatcher.method.unarchiveHistoricalThread.output, {
          thread: create(HistoricalThreadSchema, { sessionId: "thread", archived }),
        });
      }),
    ])
  );
  const result = await archiveThread("thread", archived, true);
  expect(requests).toMatchObject([
    {
      method: archived ? "ArchiveHistoricalThread" : "UnarchiveHistoricalThread",
      request: { sessionId: "thread" },
    },
  ]);
  expect(result).toMatchObject({ sessionId: "thread", archived });
});

it.each(["close", "reopen"] as const)(
  "sends a Session %s to the Dispatcher over Connect and refuses a rejected one",
  async (action) => {
    const requests: { method: string; request: unknown }[] = [];
    let refused = false;
    vi.stubGlobal(
      "fetch",
      rpcFetch([
        rpcRoute("dispatcher", SessionDispatcher.method.closeSession, (request) => {
          requests.push({ method: "CloseSession", request });
          if (refused) throw new ConnectError("no", Code.InvalidArgument);
          return create(SessionDispatcher.method.closeSession.output, {
            session: create(SessionSchema, { sessionId: "thread" }),
          });
        }),
        rpcRoute("dispatcher", SessionDispatcher.method.reopenSession, (request) => {
          requests.push({ method: "ReopenSession", request });
          if (refused) throw new ConnectError("no", Code.InvalidArgument);
          return create(SessionDispatcher.method.reopenSession.output, {
            session: create(SessionSchema, { sessionId: "thread" }),
          });
        }),
      ])
    );
    await setSessionAdmission("thread", action);
    expect(requests).toMatchObject([
      { method: action === "close" ? "CloseSession" : "ReopenSession", request: { sessionId: "thread" } },
    ]);
    refused = true;
    await expect(setSessionAdmission("thread", action)).rejects.toThrow(`Session ${action} refused`);
  }
);

it.each([
  { label: "missing Dispatch", dispatch: undefined },
  { label: "missing state", dispatch: { commandId: input.commandId, sessionId: "thread", ...target } },
  {
    label: "wrong command",
    dispatch: {
      commandId: "other-command",
      sessionId: "thread",
      ...target,
      state: DeliveryState.QUEUED_IN_DISPATCHER,
    },
  },
  {
    label: "wrong Session",
    dispatch: {
      commandId: input.commandId,
      sessionId: "other-session",
      ...target,
      state: DeliveryState.QUEUED_IN_DISPATCHER,
    },
  },
])("does not acknowledge a $label generated receipt", async ({ dispatch }) => {
  const receipt = dispatch ? create(DispatchSchema, dispatch) : undefined;
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("dispatcher", SessionDispatcher.method.submitInput, () =>
        create(SessionDispatcher.method.submitInput.output, { dispatch: receipt })
      ),
    ])
  );
  const failure: unknown = await submitInput("thread", input.commandId, input.text).catch((error: unknown) => error);
  expect(failure).toBeInstanceOf(Error);
  expect(failure).not.toBeInstanceOf(CommandSubmissionRefused);
});

it("retries the same Session command and payload after a lost transport reply", async () => {
  const requests: Request[] = [];
  const fetcher = vi.fn<typeof fetch>(async (url, init) => {
    requests.push(new Request(url, init));
    throw new TypeError("connection lost");
  });
  vi.stubGlobal("fetch", fetcher);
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
    expect(fromBinary(SessionDispatcher.method.submitInput.input, new Uint8Array(await request.arrayBuffer()))).toEqual(
      create(SessionDispatcher.method.submitInput.input, { sessionId: "thread", ...input })
    );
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
const legacyReceipt = create(DispatchSchema, {
  commandId: "legacy",
  sessionId: batchSessionId,
  operation: Operation.SUBMIT_INPUT,
  state: DeliveryState.UNKNOWN,
  reason: "Original reason from the retained deletion record.",
  receiptVersion: 9007199254740993n,
});

it("reads current receipts, legacy deletion receipts, and misses in exact command ID order", async () => {
  const ids = ["current", "legacy", "missing"];
  const current = create(DispatchSchema, {
    commandId: "current",
    sessionId: batchSessionId,
    environmentUid: "sandbox-id",
    operation: Operation.SUBMIT_INPUT,
    state: DeliveryState.UNKNOWN,
    reason: legacyReceipt.reason,
    receiptVersion: legacyReceipt.receiptVersion,
  });
  const requests: unknown[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("dispatcher", SessionDispatcher.method.batchGetDispatches, (request) => {
        requests.push(request);
        return create(SessionDispatcher.method.batchGetDispatches.output, {
          results: [
            create(BatchGetDispatchesResponse_ResultSchema, {
              commandId: "current",
              result: { case: "dispatch", value: current },
            }),
            create(BatchGetDispatchesResponse_ResultSchema, {
              commandId: "legacy",
              result: { case: "legacyDeletionReceipt", value: legacyReceipt },
            }),
            create(BatchGetDispatchesResponse_ResultSchema, {
              commandId: "missing",
              result: { case: "notFound", value: {} },
            }),
          ],
        });
      }),
    ])
  );
  const results = await batchGetDispatches(batchSessionId, ids, new AbortController().signal);
  expect(results.map((row) => [row.commandId, row.result.case])).toEqual([
    ["current", "dispatch"],
    ["legacy", "legacyDeletionReceipt"],
    ["missing", "notFound"],
  ]);
  expect(results[1]?.result.value).toMatchObject({
    reason: legacyReceipt.reason,
    receiptVersion: legacyReceipt.receiptVersion,
  });
  expect(requests).toMatchObject([{ sessionId: batchSessionId, commandIds: ids }]);
});

it.each([
  {
    error: "Missing Dispatcher result",
    result: create(BatchGetDispatchesResponse_ResultSchema, { commandId: "legacy" }),
  },
  {
    error: "Dispatcher omitted a receipt revision",
    result: create(BatchGetDispatchesResponse_ResultSchema, {
      commandId: "legacy",
      result: {
        case: "legacyDeletionReceipt",
        value: create(DispatchSchema, {
          commandId: "legacy",
          sessionId: batchSessionId,
          operation: Operation.SUBMIT_INPUT,
          state: DeliveryState.UNKNOWN,
          reason: legacyReceipt.reason,
        }),
      },
    }),
  },
  {
    error: "mismatched Dispatcher destination or command",
    result: create(BatchGetDispatchesResponse_ResultSchema, {
      commandId: "legacy",
      result: {
        case: "legacyDeletionReceipt",
        value: create(DispatchSchema, { ...legacyReceipt, sessionId: "another-session" }),
      },
    }),
  },
  {
    error: "Invalid legacy deletion receipt",
    result: create(BatchGetDispatchesResponse_ResultSchema, {
      commandId: "legacy",
      result: {
        case: "legacyDeletionReceipt",
        value: create(DispatchSchema, { ...legacyReceipt, environmentUid: "sandbox-id" }),
      },
    }),
  },
  {
    error: "mismatched Dispatcher destination or command",
    result: create(BatchGetDispatchesResponse_ResultSchema, {
      commandId: "legacy",
      result: {
        case: "legacyDeletionReceipt",
        value: create(DispatchSchema, { ...legacyReceipt, commandId: "another-command" }),
      },
    }),
  },
])("rejects a batch whose selected deletion receipt is unconfirmed ($error)", async ({ result, error }) => {
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("dispatcher", SessionDispatcher.method.batchGetDispatches, () =>
        create(SessionDispatcher.method.batchGetDispatches.output, { results: [result] })
      ),
    ])
  );
  await expect(batchGetDispatches(batchSessionId, ["legacy"], new AbortController().signal)).rejects.toThrow(error);
});

it("splits a receipt read when the complete batch exceeds the server's byte limit", async () => {
  const seen: string[][] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("dispatcher", SessionDispatcher.method.batchGetDispatches, (request) => {
        seen.push([...request.commandIds]);
        if (request.commandIds.length > 1)
          throw new ConnectError("Dispatch batch exceeds 4 MiB", Code.ResourceExhausted);
        return create(SessionDispatcher.method.batchGetDispatches.output, {
          results: request.commandIds.map((commandId) =>
            create(BatchGetDispatchesResponse_ResultSchema, {
              commandId,
              result: { case: "notFound", value: {} },
            })
          ),
        });
      }),
    ])
  );
  const results = await batchGetDispatches(batchSessionId, ["first", "second"], new AbortController().signal);
  expect(results.map((row) => row.commandId)).toEqual(["first", "second"]);
  expect(seen).toEqual([["first", "second"], ["first"], ["second"]]);
});
