// @vitest-environment happy-dom
import { Code, ConnectError } from "@connectrpc/connect";
import { rpcFetch, rpcRoute } from "../testing/connect_fetch";
import { afterEach, expect, it, vi } from "vitest";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { connectProtoResponse } from "../testing/connect_proto";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";

import {
  archiveSession,
  batchGetDispatches,
  interruptTurn,
  setSessionAdmission,
  changeModel,
  changeReasoningEffort,
  submitInput,
  CommandSubmissionRefused,
  listSessionDispatches,
} from "./dispatcher_client";
import { sessionObservationEntry, sessionEvidence, sessionNativeFrames, sessionObservations } from "./history_client";
import { selectSessionListPage } from "./inventory";
import {
  HistoricalSessionSchema,
  BatchGetDispatchesResponse_ResultSchema,
  DispatchSchema,
  ListSessionDispatchesRequestSchema,
  ListSessionDispatchesResponseSchema,
  ListSessionDispatchesResponse_Coverage,
  SessionSchema,
  SessionStatusSchema,
  SessionDispatcherService,
  DeliveryState,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import {
  HistoryService,
  FeedStatus,
  EntityKeySchema,
  ReadEntityEvidenceRequestSchema,
  ReadNativeFramesRequestSchema,
  ReadSessionEventsRequestSchema,
  ReadSessionObservationsRequestSchema,
  SessionViewEntityKind,
  SessionSummarySchema,
} from "../../history_service/api/history_service_pb";
import { Operation } from "../../proto/command_pb";
import { Harness, HarnessState, LaunchOutcome, SetupState } from "../../proto/session_pb";
import { SessionMetadataSchema } from "../../app/api/app_service_pb";

function watchedSession(id = "session-id", uid = "environment-uid") {
  return create(SessionSchema, {
    sessionId: id,
    createdAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
    placement: { kind: { case: "environmentHosted", value: { environmentUid: uid, harness: Harness.CLAUDE } } },
  });
}

const listing = { limit: 20, search: null, includeArchived: false };

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("keeps app metadata and History SessionSummary in their generated message shapes", () => {
  const metadata = create(SessionMetadataSchema, {
    sessionId: "session-id",
    createdAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
    name: "Generated pair",
  });
  const summary = create(SessionSummarySchema, {
    sessionId: "session-id",
    environmentUid: "environment-uid",
    attached: {
      sessionId: "session-id",
      spec: {
        placement: {
          kind: {
            case: "environmentHosted",
            value: { environmentUid: "environment-uid", harness: Harness.CLAUDE },
          },
        },
        model: "model",
      },
      harnessState: HarnessState.RUNNING,
      setupState: SetupState.NOT_REQUIRED,
      launchOutcome: LaunchOutcome.STARTED,
    },
  });

  const result = selectSessionListPage(
    { ...listing, limit: 1 },
    null,
    [watchedSession()],
    new Map([["session-id", metadata]]),
    new Map([["session-id", summary]]),
    new Map()
  );

  expect(result.sessionItems).toEqual([
    { metadata: { ...metadata, archived: false }, summary, session: watchedSession() },
  ]);
});

it("filters and counts archives from Dispatcher, not App metadata", () => {
  const session = watchedSession();
  session.status = create(SessionStatusSchema, { archived: true });
  const metadata = create(SessionMetadataSchema, { sessionId: session.sessionId, createdAt: session.createdAt });
  const rows = new Map([[session.sessionId, metadata]]);
  const hidden = selectSessionListPage(listing, null, [session], rows, new Map(), new Map());
  expect(hidden.sessionItems).toHaveLength(0);
  expect(hidden.archived_count).toBe(1);
  const shown = selectSessionListPage(
    { ...listing, includeArchived: true },
    null,
    [session],
    rows,
    new Map(),
    new Map()
  );
  expect(shown.sessionItems[0]?.metadata.archived).toBe(true);
  session.status.archived = false;
  const unarchived = selectSessionListPage(listing, null, [session], rows, new Map(), new Map());
  expect(unarchived.sessionItems[0]?.metadata.archived).toBe(false);
  expect(unarchived.archived_count).toBe(0);
});

it("combines live placement and History hits for the selected Environment", () => {
  const sessions = [
    watchedSession("hosted-session-id", "opaque-uid"),
    watchedSession("hosted-session-without-history", "opaque-uid"),
    watchedSession("other-session-id", "other-uid"),
    watchedSession("session-that-used-environment", "other-uid"),
  ];
  const result = selectSessionListPage(
    {
      ...listing,
      environmentUID: "opaque-uid",
      environmentHistory: {
        sessionIds: new Set(["hosted-session-id", "session-that-used-environment"]),
        hasMore: true,
      },
    },
    null,
    sessions,
    new Map(),
    new Map(),
    new Map()
  );
  expect(result.sessionItems.map((sessionItem) => sessionItem.metadata.sessionId).sort()).toEqual([
    "hosted-session-id",
    "hosted-session-without-history",
    "session-that-used-environment",
  ]);
  expect(result.more).toBe(true);
});

it("matches search against the live name of a Session's Environment", () => {
  const sessions = [watchedSession("session-id", "opaque-uid"), watchedSession("other-session-id", "other-uid")];
  const result = selectSessionListPage(
    { ...listing, search: "review" },
    null,
    sessions,
    new Map(),
    new Map(),
    new Map([["opaque-uid", "test-review-box"]])
  );
  expect(result.sessionItems.map((sessionItem) => sessionItem.metadata.sessionId)).toEqual(["session-id"]);
});

it("pages through retained receipts over the Dispatcher Connect proxy", async () => {
  const fetchPage = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const request = new Request(input, init);
    expect(new URL(request.url).pathname).toBe(
      "/upstream/dispatcher/agentplane.runner_gateway.dispatcher.SessionDispatcherService/ListSessionDispatches"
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

it.each([
  { label: "a retained harness", historicalHarness: Harness.CLAUDE },
  { label: "no retained harness provenance", historicalHarness: Harness.UNSPECIFIED },
])("uses $label when archived History has no live placement", ({ historicalHarness }) => {
  const metadata = create(SessionMetadataSchema, {
    sessionId: "archived-session",
    createdAt: timestampFromDate(new Date("2026-11-04T00:00:00Z")),
  });
  const summary = create(SessionSummarySchema, {
    sessionId: "archived-session",
    feedStatus: FeedStatus.ENDED,
    environmentUid: "archived-environment-uid",
    attached: {
      spec: { model: "archived-model" },
      historicalHarness,
      harnessState: HarnessState.STOPPED,
      setupState: SetupState.NOT_REQUIRED,
      launchOutcome: LaunchOutcome.STARTED,
    },
  });

  const result = selectSessionListPage(
    { ...listing, includeArchived: true },
    null,
    [watchedSession("archived-session", "archived-environment-uid")],
    new Map([["archived-session", metadata]]),
    new Map([["archived-session", summary]]),
    new Map()
  );
  expect(result.sessionItems).toHaveLength(1);
  expect(result.sessionItems[0]?.summary.attached?.historicalHarness).toBe(historicalHarness);
});

it("lists a Dispatcher Session without History or App metadata and excludes History-only metadata", () => {
  const session = watchedSession("test-unrecorded-session");
  const historyOnly = create(SessionMetadataSchema, {
    sessionId: "test-history-only",
    createdAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
    name: "History-only Session",
  });
  const result = selectSessionListPage(
    listing,
    null,
    [session],
    new Map([["test-history-only", historyOnly]]),
    new Map(),
    new Map()
  );
  expect(result.sessionItems.map((sessionItem) => sessionItem.metadata.sessionId)).toEqual([session.sessionId]);
  expect(result.sessionItems[0]?.session).toEqual(session);
  expect(result.sessionItems[0]?.summary.attached).toBeUndefined();
});

it("keeps historical catalog rows visible without App metadata or a History summary", () => {
  const id = "10000000-0000-4000-8000-000000000009";
  const record = create(HistoricalSessionSchema, { sessionId: id, archived: false });

  const result = selectSessionListPage(listing, null, [], new Map(), new Map(), new Map(), new Map([[id, record]]));

  expect(result.sessionItems).toHaveLength(1);
  expect(result.sessionItems[0]).toMatchObject({
    metadata: { sessionId: id, archived: false },
    summary: { sessionId: id },
    historical: true,
  });
  expect(result.sessionItems[0]?.session).toBeUndefined();
});

it("includes historical archives in search, count and filtering while live Sessions win duplicate IDs", () => {
  const historicalId = "10000000-0000-4000-8000-000000000010";
  const liveId = "10000000-0000-4000-8000-000000000011";
  const archived = create(HistoricalSessionSchema, { sessionId: historicalId, archived: true });
  const duplicate = create(HistoricalSessionSchema, { sessionId: liveId, archived: true });
  const archivedMetadata = create(SessionMetadataSchema, {
    sessionId: historicalId,
    name: "Old investigation",
    createdAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
  });
  const live = watchedSession(liveId);
  const liveMetadata = create(SessionMetadataSchema, { sessionId: liveId, createdAt: live.createdAt });
  const historicalRows = new Map([
    [historicalId, archived],
    [liveId, duplicate],
  ]);
  const rows = new Map([
    [historicalId, archivedMetadata],
    [liveId, liveMetadata],
  ]);

  const filtered = selectSessionListPage(
    { ...listing, search: "old" },
    null,
    [live],
    rows,
    new Map(),
    new Map(),
    historicalRows
  );
  expect(filtered.sessionItems).toHaveLength(0);
  expect(filtered.archived_count).toBe(1);
  const shown = selectSessionListPage(
    { ...listing, search: "old", includeArchived: true },
    null,
    [live],
    rows,
    new Map(),
    new Map(),
    historicalRows
  );
  expect(shown.sessionItems.map((sessionItem) => sessionItem.metadata.sessionId)).toEqual([historicalId]);
  const liveWins = selectSessionListPage(
    { ...listing, includeArchived: true },
    null,
    [live],
    rows,
    new Map(),
    new Map(),
    historicalRows
  );
  expect(liveWins.sessionItems.find((sessionItem) => sessionItem.metadata.sessionId === liveId)).toMatchObject({
    session: live,
    metadata: { archived: false },
  });
  expect(
    liveWins.sessionItems.find((sessionItem) => sessionItem.metadata.sessionId === liveId)?.historical
  ).toBeUndefined();
});

it.each(["before", "after"] as const)("preserves %s archive cursors above JS integer precision", async (direction) => {
  const requests: unknown[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(HistoryService.method.readSessionObservations, (request) => {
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
  await sessionObservations(
    create(ReadSessionObservationsRequestSchema, {
      sessionId: "test-session",
      beforeCursor: direction === "before" ? 9007199254740993n : undefined,
      afterCursor: direction === "after" ? 9007199254740993n : undefined,
      limit: 30,
    })
  );
  expect(requests).toMatchObject([
    {
      sessionId: "test-session",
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
        rpcRoute(HistoryService.method.readSessionObservations, () =>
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
      sessionObservations(
        create(ReadSessionObservationsRequestSchema, {
          sessionId: "test-session",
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
      rpcRoute(HistoryService.method.readSessionObservations, () =>
        create(HistoryService.method.readSessionObservations.output, {
          lastCursor: BigInt(lastCursor),
          observations: observations.map(({ cursor }) => ({ cursor: BigInt(cursor) })),
        })
      ),
    ])
  );
  const bounds = cursor as { before?: string; after?: string };
  await expect(
    sessionObservations(
      create(ReadSessionObservationsRequestSchema, {
        sessionId: "test-session",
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
      rpcRoute(HistoryService.method.getSessionSummary, (request) => {
        requests.push({ method: "GetSessionSummary", request });
        return { summary: create(SessionSummarySchema, { sessionId: "test-session", foldedThrough: cursor }) };
      }),
      rpcRoute(HistoryService.method.readSessionObservations, (request) => {
        requests.push({ method: "ReadSessionObservations", request });
        return create(HistoryService.method.readSessionObservations.output, { lastCursor: cursor });
      }),
      rpcRoute(HistoryService.method.readSessionEvents, (request) => {
        requests.push({ method: "ReadSessionEvents", request });
        return create(HistoryService.method.readSessionEvents.output, {
          lastCursor: cursor,
          entries: [{ cursor, event: {} }],
        });
      }),
    ])
  );

  await expect(
    sessionObservationEntry(
      create(ReadSessionEventsRequestSchema, {
        sessionId: "test-session",
        select: { case: "afterCursor", value: cursor - 1n },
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
    sessionId: "test-session",
    select: { case: "afterCursor", value: 9007199254740992n },
    limit: 1,
  });
});

it("treats a settled History cursor as an absent observation", async () => {
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(HistoryService.method.getSessionSummary, () => ({
        summary: create(SessionSummarySchema, { foldedThrough: 20n }),
      })),
      rpcRoute(HistoryService.method.readSessionObservations, () =>
        create(HistoryService.method.readSessionObservations.output, { lastCursor: 20n })
      ),
      rpcRoute(HistoryService.method.readSessionEvents, () =>
        create(HistoryService.method.readSessionEvents.output, {
          lastCursor: 20n,
          entries: [{ cursor: 11n, event: {} }],
          settlements: [{ ranges: [{ first: 10n, last: 10n }] }],
        })
      ),
    ])
  );

  await expect(
    sessionObservationEntry(
      create(ReadSessionEventsRequestSchema, {
        sessionId: "test-session",
        select: { case: "afterCursor", value: 9n },
        limit: 1,
      })
    )
  ).rejects.toMatchObject({ code: Code.NotFound });
});

it("passes History protobuf evidence and native frame pages through unchanged", async () => {
  const requests: { method: string; request: unknown }[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(HistoryService.method.readEntityEvidence, (request) => {
        requests.push({ method: "ReadEntityEvidence", request });
        return create(HistoryService.method.readEntityEvidence.output, {
          observations: [{ observationCursor: 9007199254740993n, hasNative: true }],
          nextAfterCursor: 9007199254740993n,
        });
      }),
      rpcRoute(HistoryService.method.readNativeFrames, (request) => {
        requests.push({ method: "ReadNativeFrames", request });
        return create(HistoryService.method.readNativeFrames.output, {
          frames: [{ sourceSequence: 9007199254740994n, entry: { cursor: 9007199254740994n } }],
          nextAfterSequence: 9007199254740994n,
        });
      }),
    ])
  );

  await expect(
    sessionEvidence(
      create(ReadEntityEvidenceRequestSchema, {
        sessionId: "session-id",
        projectionEpoch: "history-v1",
        entity: create(EntityKeySchema, { entityKind: SessionViewEntityKind.ITEM, entityId: "item-id" }),
        afterCursor: 9007199254740992n,
        limit: 30,
      })
    )
  ).resolves.toMatchObject({
    observations: [{ observationCursor: 9007199254740993n, hasNative: true }],
    nextAfterCursor: 9007199254740993n,
  });
  await expect(
    sessionNativeFrames(
      create(ReadNativeFramesRequestSchema, {
        sessionId: "session-id",
        projectionEpoch: "history-v1",
        entity: create(EntityKeySchema, { entityKind: SessionViewEntityKind.ITEM, entityId: "item-id" }),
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
        entity: { entityKind: SessionViewEntityKind.ITEM, entityId: "item-id" },
        afterCursor: 9007199254740992n,
        limit: 30,
      },
    },
    {
      method: "ReadNativeFrames",
      request: {
        sessionId: "session-id",
        projectionEpoch: "history-v1",
        entity: { entityKind: SessionViewEntityKind.ITEM, entityId: "item-id" },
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
      rpcRoute(SessionDispatcherService.method.submitInput, () => {
        throw new ConnectError("not confirmed", code);
      }),
    ])
  );
  const failure: unknown = await submitInput("session", input.commandId, input.text).catch((error: unknown) => error);
  expect(failure).toBeInstanceOf(Error);
  expect(failure).not.toBeInstanceOf(CommandSubmissionRefused);
});

it.each([403, 408, 429])("classifies a plain HTTP %i when no RPC status arrives", async (status) => {
  vi.stubGlobal("fetch", async () => new Response("proxy failure", { status }));
  const failure: unknown = await submitInput("session", input.commandId, input.text).catch((error: unknown) => error);
  expect(failure).toBeInstanceOf(Error);
  expect(failure instanceof CommandSubmissionRefused).toBe(status === 403);
});

it.each([Code.InvalidArgument, Code.AlreadyExists, Code.PermissionDenied])(
  "recognizes Dispatcher RPC code %i as an invariant or authorization rejection",
  async (code) => {
    vi.stubGlobal(
      "fetch",
      rpcFetch([
        rpcRoute(SessionDispatcherService.method.submitInput, () => {
          throw new ConnectError("refused", code);
        }),
      ])
    );
    await expect(submitInput("session", input.commandId, input.text)).rejects.toBeInstanceOf(CommandSubmissionRefused);
  }
);

it.each([
  {
    operation: "SubmitInput",
    fields: { text: input.text },
    call: () => submitInput("session", input.commandId, input.text),
  },
  {
    operation: "ChangeModel",
    fields: { model: "vendor/model" },
    call: () => changeModel("session", input.commandId, "vendor/model"),
  },
  {
    operation: "ChangeReasoningEffort",
    fields: { effort: "high" },
    call: () => changeReasoningEffort("session", input.commandId, "high"),
  },
  {
    operation: "InterruptTurn",
    fields: { turnId: "turn-id" },
    call: () => interruptTurn("session", input.commandId, "turn-id"),
  },
])("uses the generated $operation route and preserves a queued Dispatch", async ({ operation, fields, call }) => {
  const requests: { operation: string; request: unknown }[] = [];
  const queued = create(DispatchSchema, {
    commandId: input.commandId,
    sessionId: "session",
    ...target,
    state: DeliveryState.QUEUED_IN_DISPATCHER,
    reason: "environment_resuming",
    updatedAt: timestampFromDate(new Date("2026-10-14T12:00:00Z")),
  });
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(SessionDispatcherService.method.submitInput, (request) => {
        requests.push({ operation: "SubmitInput", request });
        return create(SessionDispatcherService.method.submitInput.output, { dispatch: queued });
      }),
      rpcRoute(SessionDispatcherService.method.changeModel, (request) => {
        requests.push({ operation: "ChangeModel", request });
        return create(SessionDispatcherService.method.changeModel.output, { dispatch: queued });
      }),
      rpcRoute(SessionDispatcherService.method.changeReasoningEffort, (request) => {
        requests.push({ operation: "ChangeReasoningEffort", request });
        return create(SessionDispatcherService.method.changeReasoningEffort.output, { dispatch: queued });
      }),
      rpcRoute(SessionDispatcherService.method.interruptTurn, (request) => {
        requests.push({ operation: "InterruptTurn", request });
        return create(SessionDispatcherService.method.interruptTurn.output, { dispatch: queued });
      }),
    ])
  );
  const result = await call();
  expect(result).toMatchObject({
    commandId: input.commandId,
    sessionId: "session",
    ...target,
    state: DeliveryState.QUEUED_IN_DISPATCHER,
    reason: "environment_resuming",
    updatedAt: { seconds: BigInt(Date.parse("2026-10-14T12:00:00Z") / 1000), nanos: 0 },
  });
  expect(result.admission).toBeUndefined();
  expect(requests).toMatchObject([
    {
      operation,
      request: {
        sessionId: "session",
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
      rpcRoute(SessionDispatcherService.method.archiveSession, (request) => {
        requests.push({ method: "ArchiveSession", request });
        return create(SessionDispatcherService.method.archiveSession.output, {});
      }),
      rpcRoute(SessionDispatcherService.method.unarchiveSession, (request) => {
        requests.push({ method: "UnarchiveSession", request });
        return create(SessionDispatcherService.method.unarchiveSession.output, {});
      }),
    ])
  );
  await archiveSession("session", archived);
  expect(requests).toMatchObject([
    { method: archived ? "ArchiveSession" : "UnarchiveSession", request: { sessionId: "session" } },
  ]);
});

it.each([true, false])("uses the historical archive route when archived=%s", async (archived) => {
  const requests: { method: string; request: unknown }[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(SessionDispatcherService.method.archiveHistoricalSession, (request) => {
        requests.push({ method: "ArchiveHistoricalSession", request });
        return create(SessionDispatcherService.method.archiveHistoricalSession.output, {
          session: create(HistoricalSessionSchema, { sessionId: "session", archived }),
        });
      }),
      rpcRoute(SessionDispatcherService.method.unarchiveHistoricalSession, (request) => {
        requests.push({ method: "UnarchiveHistoricalSession", request });
        return create(SessionDispatcherService.method.unarchiveHistoricalSession.output, {
          session: create(HistoricalSessionSchema, { sessionId: "session", archived }),
        });
      }),
    ])
  );
  const result = await archiveSession("session", archived, true);
  expect(requests).toMatchObject([
    {
      method: archived ? "ArchiveHistoricalSession" : "UnarchiveHistoricalSession",
      request: { sessionId: "session" },
    },
  ]);
  expect(result).toMatchObject({ sessionId: "session", archived });
});

it.each(["close", "reopen"] as const)(
  "sends a Session %s to the Dispatcher over Connect and refuses a rejected one",
  async (action) => {
    const requests: { method: string; request: unknown }[] = [];
    let refused = false;
    vi.stubGlobal(
      "fetch",
      rpcFetch([
        rpcRoute(SessionDispatcherService.method.closeSession, (request) => {
          requests.push({ method: "CloseSession", request });
          if (refused) throw new ConnectError("no", Code.InvalidArgument);
          return create(SessionDispatcherService.method.closeSession.output, {
            session: create(SessionSchema, { sessionId: "session" }),
          });
        }),
        rpcRoute(SessionDispatcherService.method.reopenSession, (request) => {
          requests.push({ method: "ReopenSession", request });
          if (refused) throw new ConnectError("no", Code.InvalidArgument);
          return create(SessionDispatcherService.method.reopenSession.output, {
            session: create(SessionSchema, { sessionId: "session" }),
          });
        }),
      ])
    );
    await setSessionAdmission("session", action);
    expect(requests).toMatchObject([
      { method: action === "close" ? "CloseSession" : "ReopenSession", request: { sessionId: "session" } },
    ]);
    refused = true;
    await expect(setSessionAdmission("session", action)).rejects.toThrow(`Session ${action} refused`);
  }
);

it.each([
  { label: "missing Dispatch", dispatch: undefined },
  { label: "missing state", dispatch: { commandId: input.commandId, sessionId: "session", ...target } },
  {
    label: "wrong command",
    dispatch: {
      commandId: "other-command",
      sessionId: "session",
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
      rpcRoute(SessionDispatcherService.method.submitInput, () =>
        create(SessionDispatcherService.method.submitInput.output, { dispatch: receipt })
      ),
    ])
  );
  const failure: unknown = await submitInput("session", input.commandId, input.text).catch((error: unknown) => error);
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
    const failure: unknown = await submitInput("session", input.commandId, input.text).catch((error: unknown) => error);
    expect(failure).toBeInstanceOf(Error);
    expect(failure).not.toBeInstanceOf(CommandSubmissionRefused);
  }
  expect(requests).toHaveLength(2);
  for (const request of requests) {
    expect(new URL(request.url).pathname).toBe(
      "/upstream/dispatcher/agentplane.runner_gateway.dispatcher.SessionDispatcherService/SubmitInput"
    );
    expect(
      fromBinary(SessionDispatcherService.method.submitInput.input, new Uint8Array(await request.arrayBuffer()))
    ).toEqual(create(SessionDispatcherService.method.submitInput.input, { sessionId: "session", ...input }));
  }
});

const batchSessionId = "5c35dc98-6f98-45f4-a536-506abe79c8af";
const currentReceipt = create(DispatchSchema, {
  commandId: "current",
  sessionId: batchSessionId,
  environmentUid: "environment-id",
  operation: Operation.SUBMIT_INPUT,
  state: DeliveryState.UNKNOWN,
  reason: "Current delivery receipt.",
  receiptVersion: 9007199254740993n,
});

it("reads current receipts and misses in exact command ID order", async () => {
  const ids = ["current", "missing"];
  const requests: unknown[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(SessionDispatcherService.method.batchGetDispatches, (request) => {
        requests.push(request);
        return create(SessionDispatcherService.method.batchGetDispatches.output, {
          results: [
            create(BatchGetDispatchesResponse_ResultSchema, {
              commandId: "current",
              result: { case: "dispatch", value: currentReceipt },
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
    ["missing", "notFound"],
  ]);
  expect(results[0]?.result.value).toMatchObject({
    reason: currentReceipt.reason,
    receiptVersion: currentReceipt.receiptVersion,
  });
  expect(requests).toMatchObject([{ sessionId: batchSessionId, commandIds: ids }]);
});

it.each([
  {
    error: "Missing Dispatcher result",
    result: create(BatchGetDispatchesResponse_ResultSchema, { commandId: "current" }),
  },
  {
    error: "Dispatcher omitted a receipt revision",
    result: create(BatchGetDispatchesResponse_ResultSchema, {
      commandId: "current",
      result: {
        case: "dispatch",
        value: create(DispatchSchema, {
          commandId: "current",
          sessionId: batchSessionId,
          operation: Operation.SUBMIT_INPUT,
          state: DeliveryState.UNKNOWN,
        }),
      },
    }),
  },
  {
    error: "mismatched Dispatcher destination or command",
    result: create(BatchGetDispatchesResponse_ResultSchema, {
      commandId: "current",
      result: {
        case: "dispatch",
        value: create(DispatchSchema, { ...currentReceipt, sessionId: "another-session" }),
      },
    }),
  },
  {
    error: "mismatched Dispatcher destination or command",
    result: create(BatchGetDispatchesResponse_ResultSchema, {
      commandId: "current",
      result: {
        case: "dispatch",
        value: create(DispatchSchema, { ...currentReceipt, commandId: "another-command" }),
      },
    }),
  },
])("rejects an incomplete or mismatched Dispatcher result ($error)", async ({ result, error }) => {
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(SessionDispatcherService.method.batchGetDispatches, () =>
        create(SessionDispatcherService.method.batchGetDispatches.output, { results: [result] })
      ),
    ])
  );
  await expect(batchGetDispatches(batchSessionId, ["current"], new AbortController().signal)).rejects.toThrow(error);
});

it("splits a receipt read when the complete batch exceeds the server's byte limit", async () => {
  const seen: string[][] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(SessionDispatcherService.method.batchGetDispatches, (request) => {
        seen.push([...request.commandIds]);
        if (request.commandIds.length > 1)
          throw new ConnectError("Dispatch batch exceeds 4 MiB", Code.ResourceExhausted);
        return create(SessionDispatcherService.method.batchGetDispatches.output, {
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
