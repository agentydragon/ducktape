import { create, fromBinary, toBinary, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, expect, it, vi } from "vitest";
import { AppService, CreateSessionRequestSchema, CreateSessionResponseSchema } from "../../app/api/app_service_pb";
import { Harness, SessionSpecSchema } from "../../proto/session_pb";
import {
  type SessionSchema,
  SessionDispatcherService,
  SessionStatus_Materialization,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { rpcFetch, rpcRoute } from "../testing/connect_fetch";
import { connectProtoResponse } from "../testing/connect_proto";
import { createSession, sessionCreateRejected } from "./app_client";
import { getSession, listIdentitySessions, sessionNotVisible } from "./dispatcher_client";

const id = "b351b316-fdc4-4f50-a642-758992ae3323";
const target = { name: "test", uid: "uid" };
const placement = {
  kind: {
    case: "environmentHosted",
    value: { environmentUid: target.uid, harness: Harness.CODEX },
  },
} as const;
const createPath = "/upstream/app/agentplane.app.AppService/CreateSession";

afterEach(() => vi.unstubAllGlobals());

function created(session?: MessageInitShape<typeof SessionSchema>): Response {
  return connectProtoResponse(toBinary(CreateSessionResponseSchema, create(CreateSessionResponseSchema, { session })));
}

it.each([
  [undefined, undefined],
  [null, "clearSetupScript"],
  ["", "setupScript"],
  ["setup", "setupScript"],
] as const)("sends only typed Session overrides over binary Connect for setup %s", async (setup, setupCase) => {
  const fetchMock = vi.fn().mockResolvedValue(
    created({
      sessionId: id,
      placementGeneration: 9007199254740993n,
      status: { materialization: SessionStatus_Materialization.WAITING },
      placement,
    })
  );
  vi.stubGlobal("fetch", fetchMock);
  const session = await createSession(
    target,
    "test-identity-uid",
    id,
    create(SessionSpecSchema, { placement, model: "test-model" }),
    setup
  );
  expect(fetchMock).toHaveBeenCalledTimes(1);
  const [url, init] = fetchMock.mock.calls[0]!;
  expect(url).toBe(createPath);
  expect(init.method).toBe("POST");
  expect(new Headers(init.headers).get("Content-Type")).toBe("application/proto");
  const request = fromBinary(CreateSessionRequestSchema, init.body);
  expect(request).toMatchObject({
    sessionId: id,
    environmentUid: target.uid,
    identityUid: "test-identity-uid",
    overrides: {
      placementOverride: { case: "placement", value: placement },
      model: "test-model",
      cwd: "",
      reasoningEffort: "",
      instructions: "",
    },
  });
  expect(request.spec).toBeUndefined();
  expect(request.setupScript).toBeUndefined();
  const override = request.overrides?.setupScriptOverride;
  expect(override?.case).toBe(setupCase);
  expect(override?.case === "setupScript" ? override.value : undefined).toBe(setup ?? undefined);
  expect(session.sessionId).toBe(id);
  expect(session.placementGeneration).toBe(9007199254740993n);
  expect(session.status?.materialization).toBe(SessionStatus_Materialization.WAITING);
});

it("looks up the same Session identity without repeating an uncertain Create", async () => {
  const requests: string[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(AppService.method.createSession, () => {
        requests.push("CreateSession");
        throw new ConnectError("uncertain", Code.DeadlineExceeded);
      }),
      rpcRoute(SessionDispatcherService.method.getSession, () => {
        requests.push("GetSession");
        return create(SessionDispatcherService.method.getSession.output, {
          session: {
            sessionId: id,
            status: { materialization: SessionStatus_Materialization.ACCEPTED },
            placement,
          },
        });
      }),
    ])
  );
  await expect(createSession(target, "test-identity-uid", id, create(SessionSpecSchema))).rejects.toMatchObject({
    code: Code.DeadlineExceeded,
  });
  const session = await getSession(id);
  expect(session.status?.materialization).toBe(SessionStatus_Materialization.ACCEPTED);
  expect(requests).toEqual(["CreateSession", "GetSession"]);
});

it("keeps an untyped intermediary failure uncertain", async () => {
  const fetchMock = vi.fn().mockResolvedValue(new Response("temporary edge failure", { status: 429 }));
  vi.stubGlobal("fetch", fetchMock);
  const error: unknown = await createSession(target, "test-identity-uid", id, create(SessionSpecSchema)).catch(
    (reason: unknown) => reason
  );
  expect(error).toBeInstanceOf(ConnectError);
  expect(sessionCreateRejected(error)).toBe(false);
  expect(fetchMock).toHaveBeenCalledTimes(1);
});

it.each([
  { sessionId: "other-session", uid: target.uid, message: /requested Session/ },
  { sessionId: id, uid: "other-environment", message: /different Environment identity/ },
])("keeps a mismatched creation acknowledgement uncertain", async ({ sessionId, uid, message }) => {
  let calls = 0;
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(AppService.method.createSession, () => {
        calls += 1;
        return create(CreateSessionResponseSchema, {
          session: {
            sessionId,
            placement: { kind: { case: "environmentHosted", value: { environmentUid: uid } } },
          },
        });
      }),
    ])
  );
  const error: unknown = await createSession(target, "test-identity-uid", id, create(SessionSpecSchema)).catch(
    (reason: unknown) => reason
  );

  expect(error).toBeInstanceOf(Error);
  expect(error).toMatchObject({ message: expect.stringMatching(message) });
  expect(sessionCreateRejected(error)).toBe(false);
  expect(calls).toBe(1);
});

it("keeps an empty creation acknowledgement uncertain", async () => {
  let calls = 0;
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(AppService.method.createSession, () => {
        calls += 1;
        return create(CreateSessionResponseSchema);
      }),
    ])
  );
  const error: unknown = await createSession(target, "test-identity-uid", id, create(SessionSpecSchema)).catch(
    (reason: unknown) => reason
  );

  expect(error).toBeInstanceOf(Error);
  expect(sessionCreateRejected(error)).toBe(false);
  expect(calls).toBe(1);
});

it("rejects a different Session ID in the Dispatcher response", async () => {
  let calls = 0;
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(SessionDispatcherService.method.getSession, () => {
        calls += 1;
        return create(SessionDispatcherService.method.getSession.output, {
          session: { sessionId: "different-session", placement },
        });
      }),
    ])
  );

  await expect(getSession(id)).rejects.toThrow(
    `Dispatcher returned Session different-session for requested Session ${id}`
  );
  expect(calls).toBe(1);
});

it.each([
  Code.InvalidArgument,
  Code.NotFound,
  Code.AlreadyExists,
  Code.PermissionDenied,
  Code.FailedPrecondition,
  Code.Aborted,
  Code.Unauthenticated,
])("classifies RPC outcome %s as a rejection", (code) => {
  expect(sessionCreateRejected(new ConnectError("request rejected", code))).toBe(true);
});

it.each([
  Code.Canceled,
  Code.Unknown,
  Code.DeadlineExceeded,
  Code.ResourceExhausted,
  Code.Internal,
  Code.Unavailable,
  Code.DataLoss,
])("keeps RPC outcome %s uncertain", (code) => {
  expect(sessionCreateRejected(new ConnectError("outcome unknown", code))).toBe(false);
});

it.each([Code.NotFound, Code.Unavailable])("recognizes an unobserved Session from RPC status %s", (code) => {
  expect(sessionNotVisible(new ConnectError("unobserved", code))).toBe(true);
});

it("reads every Session page before deciding an identity has no Session references", async () => {
  const pageTokens: string[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(SessionDispatcherService.method.listSessions, ({ pageToken }) => {
        pageTokens.push(pageToken);
        return create(SessionDispatcherService.method.listSessions.output, {
          sessions:
            pageTokens.length === 1
              ? [{ sessionId: "first", identity: { name: "fake agent", uid: "uid-1" } }]
              : [{ sessionId: "second", identity: { name: "other", uid: "uid-2" } }],
          nextPageToken: pageTokens.length === 1 ? "next" : "",
        });
      }),
    ])
  );
  expect((await listIdentitySessions()).map((session) => session.sessionId)).toEqual(["first", "second"]);
  expect(pageTokens).toEqual(["", "next"]);
});

it("refuses a repeated Session page token instead of assuming the inventory is complete", async () => {
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(SessionDispatcherService.method.listSessions, () =>
        create(SessionDispatcherService.method.listSessions.output, { nextPageToken: "repeat" })
      ),
    ])
  );
  await expect(listIdentitySessions()).rejects.toThrow("repeated a Session page token");
});
