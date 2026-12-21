import { create, fromBinary, toBinary, toJson, type MessageInitShape } from "@bufbuild/protobuf";
import { ValueSchema } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, expect, it, vi } from "vitest";

import { CreateSessionRequestSchema, CreateSessionResponseSchema } from "../../app_service_pb";
import { Harness, SessionSpecSchema } from "../../../proto/session_pb";
import {
  GetSessionResponseSchema,
  ListSessionsRequestSchema,
  ListSessionsResponseSchema,
  type SessionSchema,
  SessionStatus_Materialization,
} from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { connectProtoResponse } from "../testing/connect_proto";
import {
  createSession,
  getSession,
  listIdentitySessions,
  sessionCreateRejected,
  sessionNotVisible,
} from "./session_client";

const id = "b351b316-fdc4-4f50-a642-758992ae3323";
const target = { name: "test", uid: "uid" };
const placement = {
  kind: {
    case: "environmentHosted",
    value: { environment: target, harness: Harness.CODEX },
  },
} as const;
const createPath = "/upstream/app/agentplane.app.AppService/CreateSession";
const getPath = "/upstream/dispatcher/agentplane.runner_gateway.dispatcher.SessionDispatcher/GetSession";

afterEach(() => vi.unstubAllGlobals());

function created(session?: MessageInitShape<typeof SessionSchema>): Response {
  return connectProtoResponse(toBinary(CreateSessionResponseSchema, create(CreateSessionResponseSchema, { session })));
}

function retrieved(session: MessageInitShape<typeof SessionSchema>): Response {
  return connectProtoResponse(toBinary(GetSessionResponseSchema, create(GetSessionResponseSchema, { session })));
}

function listed(data: MessageInitShape<typeof ListSessionsResponseSchema>): Response {
  return connectProtoResponse(toBinary(ListSessionsResponseSchema, create(ListSessionsResponseSchema, data)));
}

it.each([undefined, null, "", "setup"])(
  "preserves spec overrides and the setup-script state over binary Connect for setup %s",
  async (setup) => {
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
      sandboxUid: target.uid,
      identityUid: "test-identity-uid",
      spec: {
        placement: {
          environmentHosted: {
            environment: { name: "test", uid: "uid" },
            harness: "HARNESS_CODEX",
          },
        },
        model: "test-model",
        cwd: "",
        reasoningEffort: "",
        instructions: "",
      },
    });
    expect(request.setupScript === undefined ? undefined : toJson(ValueSchema, request.setupScript)).toBe(setup);
    expect(session.sessionId).toBe(id);
    expect(session.placementGeneration).toBe(9007199254740993n);
    expect(session.status?.materialization).toBe(SessionStatus_Materialization.WAITING);
  }
);

it("looks up the same Session identity without repeating an uncertain Create", async () => {
  const fetchMock = vi
    .fn()
    .mockResolvedValueOnce(Response.json({ code: "deadline_exceeded", message: "uncertain" }, { status: 504 }))
    .mockResolvedValueOnce(
      retrieved({
        sessionId: id,
        status: { materialization: SessionStatus_Materialization.ACCEPTED },
        placement,
      })
    );
  vi.stubGlobal("fetch", fetchMock);
  await expect(createSession(target, "test-identity-uid", id, create(SessionSpecSchema))).rejects.toMatchObject({
    code: Code.DeadlineExceeded,
  });
  const session = await getSession(id);
  expect(session.status?.materialization).toBe(SessionStatus_Materialization.ACCEPTED);
  expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([createPath, getPath]);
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
  const fetchMock = vi.fn().mockResolvedValue(
    created({
      sessionId,
      placement: { kind: { case: "environmentHosted", value: { environment: { name: target.name, uid } } } },
    })
  );
  vi.stubGlobal("fetch", fetchMock);
  const error: unknown = await createSession(target, "test-identity-uid", id, create(SessionSpecSchema)).catch(
    (reason: unknown) => reason
  );

  expect(error).toBeInstanceOf(Error);
  expect(error).toMatchObject({ message: expect.stringMatching(message) });
  expect(sessionCreateRejected(error)).toBe(false);
  expect(fetchMock).toHaveBeenCalledTimes(1);
});

it("keeps an empty creation acknowledgement uncertain", async () => {
  const fetchMock = vi.fn().mockResolvedValue(created());
  vi.stubGlobal("fetch", fetchMock);
  const error: unknown = await createSession(target, "test-identity-uid", id, create(SessionSpecSchema)).catch(
    (reason: unknown) => reason
  );

  expect(error).toBeInstanceOf(Error);
  expect(sessionCreateRejected(error)).toBe(false);
  expect(fetchMock).toHaveBeenCalledTimes(1);
});

it("rejects a different Session ID in the Dispatcher response", async () => {
  const fetchMock = vi.fn().mockResolvedValue(retrieved({ sessionId: "different-session", placement }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(getSession(id)).rejects.toThrow(
    `Dispatcher returned Session different-session for requested Session ${id}`
  );
  expect(fetchMock).toHaveBeenCalledTimes(1);
  expect(fetchMock.mock.calls[0]![0]).toBe(getPath);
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
  const fetch = vi
    .fn()
    .mockResolvedValueOnce(
      listed({
        sessions: [{ sessionId: "first", identity: { name: "fake agent", uid: "uid-1" } }],
        nextPageToken: "next",
      })
    )
    .mockResolvedValueOnce(listed({ sessions: [{ sessionId: "second", identity: { name: "other", uid: "uid-2" } }] }));
  vi.stubGlobal("fetch", fetch);
  expect((await listIdentitySessions()).map((session) => session.sessionId)).toEqual(["first", "second"]);
  expect(fromBinary(ListSessionsRequestSchema, fetch.mock.calls[1]?.[1].body)).toMatchObject({ pageToken: "next" });
});

it("refuses a repeated Session page token instead of assuming the inventory is complete", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn().mockImplementation(async () => listed({ nextPageToken: "repeat" }))
  );
  await expect(listIdentitySessions()).rejects.toThrow("repeated a Session page token");
});
