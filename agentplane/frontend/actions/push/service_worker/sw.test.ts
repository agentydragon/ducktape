import { readFileSync } from "node:fs";
import { TextDecoder, TextEncoder } from "node:util";
import { URLSearchParams } from "node:url";
import { runInNewContext } from "node:vm";
import { create, toBinary, type JsonObject, type MessageInitShape, type Message } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";

import {
  ActionService,
  ActionState,
  ExecutionProfileSchema,
  Verdict as ProtoVerdict,
  type ActionRequest,
} from "../../../../action_service/api/action_service_pb";
import { ExecutionProfileMode } from "../../../../action_service/api/execution_profile_mode_pb";
import { OperatorActionService } from "../../../../action_service/api/operator_action_service_pb";
import { ApprovalPushSchema } from "../../../../action_service/api/web_push_service_pb";
import { AppService } from "../../../../app/api/app_service_pb";
import { rpcFetch, rpcRoute } from "../../../testing/connect_fetch";
import { actionRequest } from "../../testing/proto_fixtures";
import { rpcInvocation } from "../../testing/rpc_fixtures";
import {
  EnvironmentService,
  type VolumeSchema,
} from "../../../../controlplane/environments/api/environment_service_pb";
import { SessionDispatcherService } from "../../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { HistoryService } from "../../../../history_service/api/history_service_pb";
import { IdentitySchema } from "../../../../proto/identity_pb";
import { VolumePurpose } from "../../../../proto/volume_pb";

const environments = EnvironmentService.method;
const sessions = SessionDispatcherService.method;
const history = HistoryService.method;
const ACTION_SERVICE = "/upstream/actions/agentplane.action_service.ActionService/";
const OPERATOR_ACTION_SERVICE = "/upstream/actions/agentplane.action_service.OperatorActionService/";
const QUERY_ACTION_REQUESTS = `${ACTION_SERVICE}QueryActionRequests`;
const GET_ACTION_REQUEST = `${ACTION_SERVICE}GetActionRequest`;
const DECIDE_ACTION_REQUEST = `${OPERATOR_ACTION_SERVICE}DecideActionRequest`;
const GET_GMAIL_THREAD_SUMMARIES = `${OPERATOR_ACTION_SERVICE}GetGmailThreadSummaries`;
const GET_TANA_NODE_SUMMARIES = `${OPERATOR_ACTION_SERVICE}GetTanaNodeSummaries`;

type Notice = {
  title: string;
  body?: string;
  tag?: string;
  actions?: Array<{ action: string; title: string }>;
  data?: unknown;
  silent?: boolean;
  requireInteraction?: boolean;
};

type TestEvent = {
  action?: string;
  data?: string | { arrayBuffer(): ArrayBuffer } | null;
  notification?: { data: unknown; close(): void };
};

type TestWorker = {
  listeners: Map<string, (event: TestEvent & { waitUntil(promise: Promise<unknown>): void }) => void>;
  requests: Array<{ url: string; request: Message }>;
  queries: Array<{ limit: number; cursor?: string }>;
  windows: string[];
  notices: Notice[];
  closed: string[];
  setPending(actions: ActionRequest[] | null): void;
};

function transferRequest(): ActionRequest {
  return actionRequest({
    action: { group: "finance", name: "transfer" },
    title: "Transfer $400 to vendor",
    description: "Invoice 2026-04-18.",
    arguments: { recipient: "vendor", amount: 400, account: "checking" },
  });
}

type GmailReply = MessageInitShape<typeof OperatorActionService.method.getGmailThreadSummaries.output>;
type TanaReply = MessageInitShape<typeof OperatorActionService.method.getTanaNodeSummaries.output>;

function loadWorker(
  options: {
    pending?: ActionRequest[];
    previews?: boolean;
    gmail?: () => Promise<GmailReply>;
    tana?: () => Promise<TanaReply>;
    // Current records by ID, for naming the target of a notification.
    records?: {
      environments?: Record<string, string>;
      volumes?: Record<string, MessageInitShape<typeof VolumeSchema>>;
      sessions?: Record<string, string>;
      pools?: Record<string, string>;
    };
  } = {}
): TestWorker {
  const listeners: TestWorker["listeners"] = new Map();
  const requests: TestWorker["requests"] = [];
  const queries: TestWorker["queries"] = [];
  const windows: TestWorker["windows"] = [];
  const notices: TestWorker["notices"] = [];
  const closed: string[] = [];
  let pending: ActionRequest[] | null = options.pending ?? [transferRequest()];

  const self = {
    addEventListener: (
      kind: string,
      handler: (event: TestEvent & { waitUntil(promise: Promise<unknown>): void }) => void
    ) => listeners.set(kind, handler),
    registration: {
      showNotification: async (title: string, options: Omit<Notice, "title">) => {
        notices.push({ title, ...options });
      },
      getNotifications: async (filter: { tag: string }) =>
        notices
          .filter((notice) => notice.tag === filter.tag)
          .map((notice) => ({ close: () => closed.push(notice.tag ?? "") })),
    },
    clients: { openWindow: async (url: string) => windows.push(url), claim: async () => {} },
    skipWaiting: async () => {},
  };

  runInNewContext(readFileSync(new URL("./bundled/sw.js", import.meta.url), "utf8"), {
    self,
    Headers,
    Request,
    Response,
    ReadableStream,
    TransformStream,
    TextDecoder,
    TextDecoderStream,
    TextEncoder,
    AbortController,
    URL,
    URLSearchParams,
    AbortSignal,
    ArrayBuffer,
    Uint8Array,
    setTimeout,
    clearTimeout,
    caches: { match: async () => (options.previews ? new Response() : undefined) },
    fetch: rpcFetch([
      rpcRoute(ActionService.method.getActionRequest, (request) => {
        requests.push({ url: GET_ACTION_REQUEST, request });
        const action = pending?.find((candidate) => candidate.id === request.requestId);
        if (action === undefined) throw new ConnectError("Action request not found", Code.NotFound);
        return { actionRequest: action };
      }),
      rpcRoute(ActionService.method.queryActionRequests, (request) => {
        requests.push({ url: QUERY_ACTION_REQUESTS, request });
        const cursor = request.page.case === "cursor" ? request.page.value : undefined;
        const limit = request.limit ?? 50;
        queries.push({ limit, ...(cursor === undefined ? {} : { cursor }) });
        if (pending === null) throw new ConnectError("Action request list unavailable", Code.PermissionDenied);
        const offset = cursor === undefined ? 0 : Number(cursor);
        const actionRequests = pending.slice(offset, offset + limit);
        const nextOffset = offset + actionRequests.length;
        return {
          actionRequests,
          ...(nextOffset < pending.length ? { nextCursor: String(nextOffset) } : {}),
        };
      }),
      rpcRoute(OperatorActionService.method.decideActionRequest, (request) => {
        requests.push({ url: DECIDE_ACTION_REQUEST, request });
        return { actionRequest: pending?.[0] };
      }),
      rpcRoute(OperatorActionService.method.getGmailThreadSummaries, async (request) => {
        requests.push({ url: GET_GMAIL_THREAD_SUMMARIES, request });
        if (!options.gmail) throw new ConnectError("Preview unavailable", Code.Unavailable);
        return options.gmail();
      }),
      rpcRoute(EnvironmentService.method.getEnvironment, ({ environmentUid }) => {
        const name = options.records?.environments?.[environmentUid];
        if (name === undefined) throw new ConnectError("Environment not found", Code.NotFound);
        return { environment: { uid: environmentUid, name } };
      }),
      rpcRoute(EnvironmentService.method.getVolume, ({ uid }) => {
        const volume = options.records?.volumes?.[uid];
        if (volume === undefined) throw new ConnectError("Volume not found", Code.NotFound);
        return { volume: { uid, ...volume } };
      }),
      rpcRoute(EnvironmentService.method.listStoragePools, ({ afterUid }) => {
        const pools = Object.entries(options.records?.pools ?? {}).map(([uid, name]) => ({ uid, name }));
        return afterUid ? { pools } : { pools: [], nextAfterUid: "first-test-page" };
      }),
      rpcRoute(AppService.method.getSessionMetadata, ({ sessionId }) => {
        const name = options.records?.sessions?.[sessionId];
        if (name === undefined) throw new ConnectError("Session not found", Code.NotFound);
        return { metadata: { sessionId, name } };
      }),
      rpcRoute(OperatorActionService.method.getTanaNodeSummaries, async (request) => {
        requests.push({ url: GET_TANA_NODE_SUMMARIES, request });
        if (!options.tana) throw new ConnectError("Preview unavailable", Code.Unavailable);
        return options.tana();
      }),
    ]),
    crypto: { randomUUID: () => "test-intent" },
    console,
  });

  return { listeners, requests, queries, windows, notices, closed, setPending: (actions) => (pending = actions) };
}

async function dispatch(worker: TestWorker, kind: string, event: TestEvent): Promise<void> {
  const handler = worker.listeners.get(kind);
  if (!handler) throw new Error(`service worker did not register ${kind}`);

  let work: Promise<unknown> | undefined;
  handler({
    ...event,
    waitUntil: (promise) => {
      work = promise;
    },
  });
  await work;
}

type PushChange = "show" | "retract";

function pushData(change: PushChange): TestEvent["data"] {
  const bytes = toBinary(ApprovalPushSchema, create(ApprovalPushSchema, { change: { case: change, value: {} } }));
  return { arrayBuffer: () => new Uint8Array(bytes).buffer };
}

async function show(worker: TestWorker, change: PushChange = "show"): Promise<Notice> {
  const index = worker.notices.length;
  await dispatch(worker, "push", { data: pushData(change) });
  expect(worker.notices).toHaveLength(index + 1);
  return worker.notices[index];
}

// Notifications saved by previous worker versions can outlive an update.
function oldDecision(request: ActionRequest, version = request.version.toString()) {
  return {
    kind: "show",
    action_id: request.id,
    action_group: request.action?.group,
    action_name: request.action?.name,
    version,
    url: `/#/actions/${request.id}`,
  };
}

function click(worker: TestWorker, data: unknown, action: string): Promise<void> {
  return dispatch(worker, "notificationclick", { action, notification: { data, close: () => {} } });
}

describe("service worker notifications", () => {
  it.each(["show", "retract"] as const)("refreshes pending Actions after a binary %s push", async (change) => {
    const worker = loadWorker();
    await dispatch(worker, "push", { data: pushData(change) });

    expect(worker.requests.map(({ url }) => url)).toContain(QUERY_ACTION_REQUESTS);
    expect(worker.notices[0]).toMatchObject({ silent: change === "retract" });
  });

  it("announces an unprofiled Action for review without offering a decision", async () => {
    const worker = loadWorker();

    const notice = await show(worker);

    expect({ title: notice.title, body: notice.body }).toMatchInlineSnapshot(`
      {
        "body": "Invoice 2026-04-18.
      Open Agentplane to review the full request.",
        "title": "Transfer $400 to vendor · finance / transfer",
      }
    `);
    expect(notice.actions).toBeUndefined();
  });

  it("keeps Gmail subjects out of notifications until the browser opts in", async () => {
    const pending = actionRequest({
      action: { group: "mail-alias", name: "threads_modify_labels" },
      presentationContract: "gmail.threads_modify_labels",
      title: "Mark deployment review as read",
      arguments: { thread_ids: ["thread-1", "thread-2"], add: ["Reviewed"] },
    });
    const gmail = async () => ({ threads: [{ threadId: "thread-1", subject: "Deployment review" }] });
    const disabled = loadWorker({ pending: [pending], gmail });
    expect((await show(disabled)).body).toBe("2 threads\nOpen Agentplane to review the full request.");
    expect(disabled.requests).toHaveLength(1);

    const enabled = loadWorker({ pending: [pending], previews: true, gmail });
    expect((await show(enabled)).body).toBe(
      "Deployment review · +1 thread\nOpen Agentplane to review the full request."
    );
    expect(enabled.requests[1]?.url).toBe(GET_GMAIL_THREAD_SUMMARIES);
    expect(enabled.requests[1]?.request).toMatchObject({ requestId: pending.id });
  });

  it("shows Tana names when available and falls back if the lookup fails", async () => {
    const pending = actionRequest({
      action: { group: "tana", name: "move_node" },
      presentationContract: "tana.move_node",
      title: "Organize draft",
      description: "Move the draft into the project.",
      arguments: { nodeId: "draft", targetNodeId: "project" },
    });
    const tana = async () => ({
      nodes: [
        { nodeId: "draft", name: "Draft notes" },
        { nodeId: "project", name: "Website project" },
      ],
    });
    const enabled = loadWorker({ pending: [pending], previews: true, tana });
    expect((await show(enabled)).body).toBe(
      "Draft notes → Website project\nOpen Agentplane to review the full request."
    );
    expect(enabled.requests[1]?.url).toBe(GET_TANA_NODE_SUMMARIES);
    expect(enabled.requests[1]?.request).toMatchObject({ requestId: pending.id });

    const unavailable = loadWorker({ pending: [pending], previews: true });
    expect((await show(unavailable)).body).toBe(
      "Move the draft into the project.\nOpen Agentplane to review the full request."
    );
  });

  it.each([
    [rpcInvocation(environments.resumeEnvironment, { environmentUid: "uid-1" }), "Resume Environment box"],
    [rpcInvocation(environments.deleteVolume, { uid: "unattached" }), "Delete the unattached 1.0 GiB workspace volume"],
    [rpcInvocation(environments.getVolume, { uid: "attached" }), "Inspect the harness store volume of Environment box"],
    [
      rpcInvocation(environments.createVolume, {
        poolUid: "ssd-pool",
        capacityBytes: 1024n ** 3n,
        purpose: VolumePurpose.WORKSPACE,
      }),
      "Create a 1.0 GiB workspace volume in Storage pool test-ssd",
    ],
    [
      rpcInvocation(sessions.readMailbox, { sessionId: "session-1" }),
      "Read the inbox of Session “Fix the export button”",
    ],
  ])("names the records %o touches by their current names", async ({ group, name, rpcMethod, args }, title) => {
    const records = {
      environments: { "uid-1": "box" },
      volumes: {
        unattached: { purpose: VolumePurpose.WORKSPACE, capacityBytes: 1024n ** 3n },
        attached: { purpose: VolumePurpose.HARNESS_STORE, environmentUid: "uid-1" },
      },
      sessions: { "session-1": "Fix the export button" },
      pools: { "hdd-pool": "test-hdd", "ssd-pool": "test-ssd" },
    };
    const pending = actionRequest({ action: { group, name }, rpcMethod, title: "", arguments: args });
    expect((await show(loadWorker({ pending: [pending], records }))).title).toBe(title);
  });

  it("names a record by the start of its UID when it is gone", async () => {
    const { group, name, rpcMethod, args } = rpcInvocation(environments.deleteVolume, { uid: "deleted-volume" });
    const pending = actionRequest({ action: { group, name }, rpcMethod, title: "", arguments: args });
    expect((await show(loadWorker({ pending: [pending] }))).title).toBe("Delete Volume deleted-");
  });

  it("discards a preview whose notification was superseded during the lookup", async () => {
    let releaseLookup: (result: GmailReply) => void = () => {};
    let lookupStarted: () => void = () => {};
    const waiting = new Promise<void>((resolve) => {
      lookupStarted = resolve;
    });
    const lookup = () =>
      new Promise<GmailReply>((resolve) => {
        releaseLookup = resolve;
        lookupStarted();
      });
    const worker = loadWorker({
      previews: true,
      gmail: lookup,
      pending: [
        actionRequest({
          action: { group: "mail-alias", name: "threads_modify_labels" },
          presentationContract: "gmail.threads_modify_labels",
          title: "Relabel archived thread",
          arguments: { thread_ids: ["stale"] },
        }),
      ],
    });
    const firstPush = dispatch(worker, "push", { data: pushData("show") });
    await waiting;

    worker.setPending([]);
    await dispatch(worker, "message", { data: "agentplane-actions-empty" });
    releaseLookup({ threads: [{ threadId: "stale", subject: "Old subject" }] });
    await firstPush;
    expect(worker.notices).toHaveLength(0);
  });

  it("renders SSH exec with its target, command, and timeout", async () => {
    const worker = loadWorker({
      pending: [
        actionRequest({
          action: { group: "ssh", name: "exec" },
          title: "Check disk space",
          description: "Run the disk usage check on the build host.",
          arguments: { user: "deploy", host: "build-01", command: "df -h", timeout_seconds: 30 },
        }),
      ],
    });

    const notice = await show(worker);

    expect({ title: notice.title, body: notice.body }).toMatchInlineSnapshot(`
      {
        "body": "$ df -h · Timeout 30 s
      Open Agentplane to review the full request.",
        "title": "Check disk space · Run command on deploy@build-01",
      }
    `);
  });

  function profiledEnvironmentRead(): ActionRequest {
    const { group, name, rpcMethod, args } = rpcInvocation(environments.getEnvironment, { environmentUid: "env-1" });
    const request = actionRequest({
      action: { group, name },
      rpcMethod,
      title: "Inspect a test Environment",
      arguments: args,
    });
    request.executionProfile = create(ExecutionProfileSchema, {
      id: "inventory",
      mode: ExecutionProfileMode.ACTION_SERVICE,
    });
    return request;
  }

  it("opens the Actions list without deciding when a decision notification body is clicked", async () => {
    const worker = loadWorker({ pending: [profiledEnvironmentRead()] });
    const notice = await show(worker);
    await click(worker, notice.data, "");
    expect(worker.requests).toHaveLength(1);
    expect(worker.windows).toEqual(["/#/actions"]);
  });

  it.each([
    ["approve", ProtoVerdict.ALLOW],
    ["deny", ProtoVerdict.DENY],
  ] as const)("rechecks the request and posts the %s decision", async (button, verdict) => {
    const pending = profiledEnvironmentRead();
    pending.version = 9007199254740993n;
    const worker = loadWorker({ pending: [pending] });
    const notice = await show(worker);
    await click(worker, notice.data, button);

    expect(worker.requests).toHaveLength(3);
    const [, read, write] = worker.requests;
    expect(read.url).toBe(GET_ACTION_REQUEST);
    expect(read.request).toMatchObject({ requestId: pending.id });
    expect(write.url).toBe(DECIDE_ACTION_REQUEST);
    expect(write.request).toMatchObject({
      verdict,
      requestId: pending.id,
      expectedVersion: pending.version,
      idempotencyKey: expect.any(String),
    });
    expect(write.request).not.toHaveProperty("decisionNote");
    expect(worker.windows).toEqual([]);
  });

  it.each(["invalid", "2"])("opens request details without deciding on saved version %s", async (version) => {
    const pending = profiledEnvironmentRead();
    const worker = loadWorker({ pending: [pending] });
    await click(worker, oldDecision(pending, version), "approve");
    expect(worker.requests).toHaveLength(1);
    expect(worker.requests[0]?.url).toBe(GET_ACTION_REQUEST);
    expect(worker.requests[0]?.request).toMatchObject({ requestId: pending.id });
    expect(worker.windows).toEqual([`/#/actions/${pending.id}`]);
  });

  it("opens details if the Action is no longer pending at the same version", async () => {
    const pending = profiledEnvironmentRead();
    const worker = loadWorker({ pending: [pending] });
    const notice = await show(worker);
    pending.state = ActionState.CANCELLED;
    await click(worker, notice.data, "deny");
    expect(worker.requests.some((request) => request.url === DECIDE_ACTION_REQUEST)).toBe(false);
    expect(worker.windows).toEqual([`/#/actions/${pending.id}`]);
  });

  it("silently refreshes a remaining Action after another is retracted", async () => {
    const worker = loadWorker({ pending: [profiledEnvironmentRead()] });
    const retracted = await show(worker, "retract");
    expect(retracted.silent).toBe(true);
    expect(retracted.actions).toHaveLength(2);
  });

  it.each(["first", "second"])("checks the recorded History RPC on mount %s at display and approval", async (group) => {
    const { name, args } = rpcInvocation(history.getSessionSummary, { sessionId: "session-1" });
    const pending = actionRequest({ action: { group, name }, title: "Check progress", arguments: args });
    pending.rpcMethod = `/${HistoryService.typeName}/${name}`;
    pending.executionProfile = create(ExecutionProfileSchema, { id: "svc", mode: ExecutionProfileMode.ACTION_SERVICE });
    const worker = loadWorker({ pending: [pending] });
    const notice = await show(worker);
    expect(notice.title).toContain("Read the summary of");
    expect(notice.body).toContain("Summary of Session session-1");
    expect(notice.actions).toHaveLength(2);

    pending.rpcMethod = `/other.Service/${name}`;
    expect((await show(worker)).actions).toBeUndefined();
    await click(worker, notice.data, "approve");
    expect(worker.requests.some((request) => request.url === DECIDE_ACTION_REQUEST)).toBe(false);
  });

  const pageToken = "opaque-token";
  it.each<{
    group: string;
    name: string;
    rpcMethod: string;
    args: JsonObject;
    profile: string;
    change: JsonObject;
    scope: string;
  }>([
    {
      ...rpcInvocation(environments.getEnvironment, { environmentUid: "uid-1" }),
      profile: "inventory",
      // Fields the request message does not have.
      change: { target: { name: "box", uid: "uid-1" } },
      scope: "Environment uid-1",
    },
    {
      ...rpcInvocation(environments.listEnvironments, { limit: 25, pageToken }),
      profile: "inventory",
      change: { all_environments: true },
      scope: "All eligible environments",
    },
    {
      ...rpcInvocation(history.readSessionEvents, {
        sessionId: "session-1",
        limit: 30,
        select: { case: "afterCursor", value: 9007199254740993n },
      }),
      profile: "action_service",
      change: { all_sessions: true },
      scope: "Events of Session session-1",
    },
    {
      ...rpcInvocation(sessions.listSessions, { limit: 0, pageToken }),
      profile: "action_service",
      change: { all_sessions: true },
      scope: "All Sessions",
    },
  ])(
    "rechecks the full scope of $group/$name on approval",
    async ({ group, name, rpcMethod, args, profile, change, scope }) => {
      const pending = actionRequest({ action: { group, name }, rpcMethod, title: "Check progress", arguments: args });
      pending.executionProfile = create(ExecutionProfileSchema, {
        id: profile,
        mode: ExecutionProfileMode.ACTION_SERVICE,
      });
      const worker = loadWorker({ pending: [pending] });
      const notice = await show(worker);
      expect(notice.body).toBe(`${scope}\nRuns as Agentplane Action Service workload, under profile ${profile}`);
      expect(notice.actions).toHaveLength(2);

      const decisions = () => worker.requests.filter((request) => request.url === DECIDE_ACTION_REQUEST);
      await click(worker, notice.data, "approve");
      expect(decisions()).toHaveLength(1);
      expect(worker.windows).toEqual([]);

      pending.arguments = { ...args, ...change };
      expect((await show(worker)).actions).toBeUndefined();
      await click(worker, notice.data, "approve");
      expect(decisions()).toHaveLength(1);
      expect(worker.windows).toEqual([`/#/actions/${pending.id}`]);
    }
  );

  it("shows the named Identity and opens full review for an otherwise quick-approvable read", async () => {
    const { group, name, rpcMethod, args } = rpcInvocation(environments.getEnvironment, { environmentUid: "uid-1" });
    const pending = actionRequest({
      action: { group, name },
      rpcMethod,
      title: "Review the test Environment",
      arguments: args,
    });
    pending.caller = undefined;
    pending.callerIdentity = create(IdentitySchema, { name: "test-agent", uid: "test-agent-uid" });
    pending.executionProfile = create(ExecutionProfileSchema, {
      id: "operator",
      mode: ExecutionProfileMode.CALLER_IDENTITY,
    });
    const worker = loadWorker({ pending: [pending] });
    const previous = await show(worker);
    expect(previous.actions).toHaveLength(2);

    const operatorUid = "135ba4e5-f2a8-43a3-a73c-ea818b62a718";
    pending.runAsIdentityUid = operatorUid;
    const notice = await show(worker);
    expect(notice.body).toContain(`Runs as Identity UID ${operatorUid}.`);
    expect(notice.body).not.toContain("test-agent");
    expect(notice.actions).toBeUndefined();
    await click(worker, previous.data, "approve");
    expect(worker.requests.some((request) => request.url === DECIDE_ACTION_REQUEST)).toBe(false);
    expect(worker.windows).toEqual([`/#/actions/${pending.id}`]);
  });

  it("requires full review for a resume even without a profile", async () => {
    const { group, name, rpcMethod, args } = rpcInvocation(environments.resumeEnvironment, {
      environmentUid: "uid-1",
      resumeToken: "wake",
    });
    const pending = actionRequest({
      action: { group, name },
      rpcMethod,
      title: "Resume",
      description: "Wake the environment",
      arguments: args,
    });
    const worker = loadWorker({ pending: [pending] });
    expect((await show(worker)).actions).toBeUndefined();
  });

  function profiledModelChange(): ActionRequest {
    const { group, name, rpcMethod, args } = rpcInvocation(sessions.changeModel, {
      sessionId: "session-1",
      model: "model-1",
    });
    const pending = actionRequest({
      action: { group, name },
      rpcMethod,
      title: "Use the operator model",
      description: "Set the Session model for the next turns.",
      arguments: args,
    });
    pending.executionProfile = create(ExecutionProfileSchema, {
      id: "action_service",
      description: "Use the Action Service workload authority.",
      mode: ExecutionProfileMode.ACTION_SERVICE,
    });
    return pending;
  }

  it("shows profile approvals without push decision buttons and opens that request for full review", async () => {
    const pending = profiledModelChange();
    const worker = loadWorker({ pending: [pending] });

    const notice = await show(worker);
    expect(notice.actions).toBeUndefined();
    expect(notice.body).toContain("Execution profile: action_service");
    expect(notice.body).toContain("review the selected principal before deciding");
    await click(worker, notice.data, "");

    expect(worker.requests).toHaveLength(1);
    expect(worker.windows).toEqual([`/#/actions/${pending.id}`]);
  });

  const setting = {
    sessionId: "81000000-0000-4000-8000-000000000001",
    commandId: "81000000-0000-4000-8000-000000000002",
  };
  it.each([
    rpcInvocation(sessions.changeModel, { ...setting, model: "model-1" }),
    rpcInvocation(sessions.changeReasoningEffort, { ...setting, effort: "high" }),
  ])("keeps unprofiled $group/$name writes on the full review path", async ({ group, name, rpcMethod, args }) => {
    const pending = actionRequest({
      action: { group, name },
      rpcMethod,
      title: "Change a Session setting",
      description: "Apply a setting to future turns.",
      arguments: args,
    });
    const worker = loadWorker({ pending: [pending] });

    const notice = await show(worker);
    expect(notice.actions).toBeUndefined();
    expect(notice.body).toBe("Open Agentplane to review the full request");
    expect(notice.data).toEqual({ kind: "review", url: `/#/actions/${pending.id}` });

    await click(worker, notice.data, "approve");
    expect(worker.requests.filter((request) => request.url === DECIDE_ACTION_REQUEST)).toHaveLength(0);
    expect(worker.windows).toEqual([`/#/actions/${pending.id}`]);
  });

  it.each<Omit<Parameters<typeof actionRequest>[0], "title">>([
    {
      action: { group: "github", name: "issue_write" },
      presentationContract: "github.issue_write",
      arguments: { method: "update", owner: "test-owner", repo: "test-repo", issue_number: 19, state: "closed" },
    },
    {
      action: { group: "kubernetes_admin", name: "events_list" },
      arguments: { namespace: "test-apps", fieldSelector: "type=Warning" },
    },
  ])("opens full review for any old $action.name decision without a recorded principal", async (input) => {
    const pending = actionRequest({ ...input, title: "Review the test request" });
    const worker = loadWorker({ pending: [pending] });

    const notice = await show(worker);
    expect(notice.actions).toBeUndefined();
    expect(notice.data).toEqual({ kind: "review", url: `/#/actions/${pending.id}` });

    await click(worker, oldDecision(pending), "approve");
    expect(worker.requests.map(({ url }) => url)).toContain(GET_ACTION_REQUEST);
    expect(worker.requests.map(({ url }) => url)).not.toContain(DECIDE_ACTION_REQUEST);
    expect(worker.windows).toEqual([`/#/actions/${pending.id}`]);
  });

  it("routes an old profile notification to full review instead of posting its stale decision", async () => {
    const pending = profiledModelChange();
    const worker = loadWorker({ pending: [pending] });
    await click(worker, oldDecision(pending), "approve");

    expect(worker.requests).toHaveLength(1);
    expect(worker.requests[0]?.url).toBe(GET_ACTION_REQUEST);
    expect(worker.windows).toEqual([`/#/actions/${pending.id}`]);
  });

  it("keeps one notification for any number of waiting Actions", async () => {
    const first = actionRequest({
      action: { group: "finance", name: "transfer" },
      title: "First",
      description: null,
      arguments: {},
    });
    const second = { ...first, id: "00000000-0000-4000-8000-000000000002", title: "Second" };
    const worker = loadWorker({ pending: [first, second] });

    const notice = await show(worker);
    await show(worker);

    expect(new Set(worker.notices.map((each) => each.tag)).size).toBe(1);
    expect({ title: notice.title, body: notice.body, actions: notice.actions }).toMatchInlineSnapshot(`
      {
        "actions": undefined,
        "body": "First · finance / transfer
      Second · finance / transfer",
        "title": "2 Actions waiting",
      }
    `);
    expect(notice.requireInteraction).toBe(true);
  });

  it("counts every pending page while listing only the first three Actions", async () => {
    const first = actionRequest({
      action: { group: "finance", name: "transfer" },
      title: "Pending 1",
      description: "Request detail",
      arguments: {},
    });
    const pending = Array.from({ length: 130 }, (_, index) => ({
      ...first,
      id: `00000000-0000-4000-8000-${String(index + 1).padStart(12, "0")}`,
      title: `Pending ${index + 1}`,
    }));
    const worker = loadWorker({ pending });

    const notice = await show(worker);

    expect(notice.title).toBe("130 Actions waiting");
    expect(notice.body).toBe(
      ["Pending 1", "Pending 2", "Pending 3"].map((title) => `${title} · finance / transfer`).join("\n")
    );
    expect(worker.queries).toHaveLength(2);
    expect(worker.queries.map(({ limit }) => limit)).toEqual([128, 128]);
    expect(worker.queries[1]?.cursor).toBe("128");
  });

  it("dismisses the last notice without a replacement when the live watch empties", async () => {
    const worker = loadWorker();
    await show(worker);
    await dispatch(worker, "message", { data: "agentplane-actions-empty" });
    expect(worker.closed).toEqual([]);

    worker.setPending([]);
    await dispatch(worker, "message", { data: "agentplane-actions-empty" });
    expect(worker.notices).toHaveLength(1);
    expect(worker.closed).toEqual(["agentplane-pending"]);
    expect(worker.queries.slice(1).map(({ limit }) => limit)).toEqual([1, 1]);
  });

  it("does not post an empty notification for a late push", async () => {
    const worker = loadWorker({ pending: [] });
    for (const change of ["show", "retract"] as const) {
      await dispatch(worker, "push", { data: pushData(change) });
    }
    expect(worker.notices).toHaveLength(0);
  });

  it("distinguishes a failed refresh from an empty queue and keeps retractions quiet", async () => {
    const worker = loadWorker();
    worker.setPending(null);
    const notice = await show(worker, "retract");
    expect(notice.body).toContain("Could not check");
    expect(notice.actions).toBeUndefined();
    expect(notice.silent).toBe(true);
    expect(notice.requireInteraction).toBe(false);
    expect(worker.closed).toEqual([]);

    const arrival = await show(worker);
    expect(arrival.actions).toBeUndefined();
    expect(arrival.requireInteraction).toBe(true);

    await dispatch(worker, "message", { data: "agentplane-actions-empty" });
    expect(worker.closed).toEqual([]);
    expect(worker.queries.at(-1)?.limit).toBe(1);
  });
});
