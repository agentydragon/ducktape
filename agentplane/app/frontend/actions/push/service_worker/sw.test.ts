import { readFileSync } from "node:fs";
import { TextDecoder, TextEncoder } from "node:util";
import { URLSearchParams } from "node:url";
import { runInNewContext } from "node:vm";
import { create, fromJson } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  ExecutionProfileSchema,
  ExecutionProfileMode,
  Verdict as ProtoVerdict,
  type ActionRequest,
} from "../../../../../action_service/api/contracts/action_service_pb";
import { DecideActionRequestRequestSchema } from "../../../../../action_service/api/contracts/operator_action_service_pb";
import {
  actionRequest,
  decideActionRequestProtoJson,
  getActionRequestProtoJson,
  listActionRequestsProtoJson,
} from "../../testing/proto_fixtures";

type PushMessage =
  | {
      kind: "show";
      action_id: string;
      action_group: string;
      action_name: string;
      version: string;
      url: string;
    }
  | { kind: "retract"; action_id: string };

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
  data?: { json(): unknown } | null;
  notification?: { data: unknown; close(): void };
};

type TestWorker = {
  listeners: Map<string, (event: TestEvent & { waitUntil(promise: Promise<unknown>): void }) => void>;
  requests: Array<{ url: string; options?: RequestInit }>;
  windows: string[];
  notices: Notice[];
  closed: string[];
  setPending(actions: ActionRequest[] | null): void;
};

function loadWorker(options: { previews?: boolean; lookup?: () => Promise<Response> } = {}): TestWorker {
  const { lookup } = options;
  const listeners: TestWorker["listeners"] = new Map();
  const requests: TestWorker["requests"] = [];
  const windows: TestWorker["windows"] = [];
  const notices: TestWorker["notices"] = [];
  const closed: string[] = [];
  let pending: ActionRequest[] | null = [
    actionRequest({
      action: { group: "finance", name: "transfer" },
      title: "Transfer $400 to vendor",
      description: "Invoice 2026-04-18.",
      arguments: { recipient: "vendor", amount: 400, account: "checking" },
    }),
  ];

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
    TextDecoder,
    TextEncoder,
    URLSearchParams,
    AbortSignal,
    caches: { match: async () => (options.previews ? new Response() : undefined) },
    fetch: async (url: string, options?: RequestInit) => {
      requests.push({ url, options });
      if (url.endsWith("-summaries")) return lookup ? lookup() : Response.json({}, { status: 503 });
      if (url.includes("/action-requests/") && options?.method !== "POST") {
        const requestId = url.split("/").at(-1);
        const action = pending?.find((request) => request.id === requestId);
        return action === undefined
          ? Response.json({}, { status: 404 })
          : Response.json(getActionRequestProtoJson(action));
      }
      const action = pending?.[0];
      const body =
        options?.method === "POST"
          ? action === undefined
            ? {}
            : decideActionRequestProtoJson(action)
          : listActionRequestsProtoJson(pending ?? []);
      return Response.json(body, { status: options?.method === "POST" || pending !== null ? 200 : 403 });
    },
    crypto: { randomUUID: () => "test-intent" },
  });

  return { listeners, requests, windows, notices, closed, setPending: (actions) => (pending = actions) };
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

const showMessage: PushMessage = {
  kind: "show",
  action_id: "00000000-0000-4000-8000-000000000001",
  action_group: "finance",
  action_name: "transfer",
  version: "1",
  url: "/#/actions",
};

async function show(worker: TestWorker, message = showMessage): Promise<Notice> {
  await dispatch(worker, "push", { data: { json: () => message } });
  const notice = worker.notices.at(-1);
  if (!notice) throw new Error("service worker did not show a notification");
  return notice;
}

describe("service worker notifications", () => {
  it("renders the generic Action title and body", async () => {
    const worker = loadWorker();

    const notice = await show(worker);

    expect({ title: notice.title, body: notice.body }).toMatchInlineSnapshot(`
      {
        "body": "Invoice 2026-04-18.",
        "title": "Transfer $400 to vendor · finance / transfer",
      }
    `);
    expect(notice.actions).toHaveLength(2);
  });

  it("keeps Gmail subjects out of notifications until the browser opts in", async () => {
    const pending = actionRequest({
      action: { group: "mail-alias", name: "threads_modify_labels" },
      presentationContract: "gmail.threads_modify_labels",
      title: "Mark deployment review as read",
      arguments: { thread_ids: ["thread-1", "thread-2"], add: ["Reviewed"] },
    });
    const lookup = async () => Response.json({ threads: [{ threadId: "thread-1", subject: "Deployment review" }] });
    const disabled = loadWorker({ lookup });
    disabled.setPending([pending]);
    expect((await show(disabled)).body).toBe("2 threads");
    expect(disabled.requests).toHaveLength(1);

    const enabled = loadWorker({ previews: true, lookup });
    enabled.setPending([pending]);
    expect((await show(enabled)).body).toBe("Deployment review · +1 thread");
    expect(enabled.requests[1]?.url).toContain(`/operator/action-requests/${pending.id}/gmail-thread-summaries`);
  });

  it("shows Tana names when available and falls back if the lookup fails", async () => {
    const pending = actionRequest({
      action: { group: "tana", name: "move_node" },
      presentationContract: "tana.move_node",
      title: "Organize draft",
      description: "Move the draft into the project.",
      arguments: { nodeId: "draft", targetNodeId: "project" },
    });
    const lookup = async () =>
      Response.json({
        nodes: [
          { nodeId: "draft", name: "Draft notes" },
          { nodeId: "project", name: "Website project" },
        ],
      });
    const enabled = loadWorker({ previews: true, lookup });
    enabled.setPending([pending]);
    expect((await show(enabled)).body).toBe("Draft notes → Website project");
    expect(enabled.requests[1]?.url).toContain(`/operator/action-requests/${pending.id}/tana-node-summaries`);

    const unavailable = loadWorker({ previews: true });
    unavailable.setPending([pending]);
    expect((await show(unavailable)).body).toBe("Move the draft into the project.");
  });

  it("discards a preview whose notification was superseded during the lookup", async () => {
    let releaseLookup: (result: Response) => void = () => {};
    let lookupStarted: () => void = () => {};
    const waiting = new Promise<void>((resolve) => {
      lookupStarted = resolve;
    });
    const lookup = () =>
      new Promise<Response>((resolve) => {
        releaseLookup = resolve;
        lookupStarted();
      });
    const worker = loadWorker({ previews: true, lookup });
    worker.setPending([
      actionRequest({
        action: { group: "mail-alias", name: "threads_modify_labels" },
        presentationContract: "gmail.threads_modify_labels",
        title: "Relabel archived thread",
        arguments: { thread_ids: ["stale"] },
      }),
    ]);
    const firstPush = dispatch(worker, "push", { data: { json: () => showMessage } });
    await waiting;

    worker.setPending([]);
    await show(worker, { kind: "retract", action_id: "request" });
    releaseLookup(Response.json({ threads: [{ threadId: "stale", subject: "Old subject" }] }));
    await firstPush;
    expect(worker.notices).toHaveLength(1);
    expect(worker.notices[0]?.silent).toBe(true);
  });

  it("renders SSH exec with its target, command, and timeout", async () => {
    const worker = loadWorker();
    worker.setPending([
      actionRequest({
        action: { group: "ssh", name: "exec" },
        title: "Check disk space",
        description: "Run the disk usage check on the build host.",
        arguments: { user: "deploy", host: "build-01", command: "df -h", timeout_seconds: 30 },
      }),
    ]);

    const notice = await show(worker, {
      ...showMessage,
      action_group: "ssh",
      action_name: "exec",
    });

    expect({ title: notice.title, body: notice.body }).toMatchInlineSnapshot(`
      {
        "body": "$ df -h · Timeout 30 s",
        "title": "Check disk space · Run command on deploy@build-01",
      }
    `);
  });

  it("only decides on explicit buttons and removes stale decision buttons", async () => {
    const worker = loadWorker();
    const notification = { data: showMessage, close: () => {} };

    await dispatch(worker, "notificationclick", { action: "", notification });
    expect(worker.requests).toHaveLength(0);
    expect(worker.windows).toEqual(["/#/actions"]);

    await dispatch(worker, "notificationclick", { action: "approve", notification });
    const approved = fromJson(DecideActionRequestRequestSchema, JSON.parse(String(worker.requests[1]?.options?.body)));
    expect(approved.verdict).toBe(ProtoVerdict.ALLOW);
    expect(approved.expectedVersion).toBe(1n);
    expect(worker.requests[0]?.url).toBe(`/upstream/actions/v1/action-requests/${showMessage.action_id}`);
    expect(worker.requests[1]?.url).toBe(
      `/upstream/actions/v1/operator/action-requests/${showMessage.action_id}/decision`
    );
    expect(approved.idempotencyKey).toEqual(expect.any(String));
    expect(approved.decisionNote).toBeUndefined();
    expect(worker.requests[1]?.options?.credentials).toBeUndefined();

    await dispatch(worker, "notificationclick", { action: "deny", notification });
    const denied = fromJson(DecideActionRequestRequestSchema, JSON.parse(String(worker.requests[3]?.options?.body)));
    expect(denied.verdict).toBe(ProtoVerdict.DENY);
    expect(denied.expectedVersion).toBe(1n);
    expect(worker.requests[2]?.url).toBe(`/upstream/actions/v1/action-requests/${showMessage.action_id}`);
    expect(worker.requests[3]?.url).toBe(
      `/upstream/actions/v1/operator/action-requests/${showMessage.action_id}/decision`
    );
    expect(denied.idempotencyKey).toEqual(expect.any(String));
    expect(worker.windows).toEqual(["/#/actions"]);

    const retracted = await show(worker, { kind: "retract", action_id: "request" });
    expect(retracted.silent).toBe(true);
  });

  it("opens request details when a notification version cannot be parsed", async () => {
    const worker = loadWorker();
    const notification = { data: { ...showMessage, version: "invalid" }, close: () => {} };

    await dispatch(worker, "notificationclick", { action: "approve", notification });

    expect(worker.requests).toHaveLength(1);
    expect(worker.requests[0]?.url).toBe(`/upstream/actions/v1/action-requests/${showMessage.action_id}`);
    expect(worker.windows).toEqual([`/#/actions/${showMessage.action_id}`]);
  });

  it("shows the exact Environment before approval and rechecks it on click", async () => {
    const target = { namespace: "test", name: "box", uid: "uid-1" };
    const pending = actionRequest({
      action: { group: "environments", name: "get" },
      title: "Inspect environment",
      description: "Read its configuration",
      arguments: { target },
    });
    pending.executionProfile = create(ExecutionProfileSchema, {
      id: "inventory",
      mode: ExecutionProfileMode.ACTION_SERVICE,
    });
    const worker = loadWorker();
    worker.setPending([pending]);
    const notice = await show(worker);
    expect(notice.body).toContain("test/box · UID uid-1");
    expect(notice.body).toContain("inventory · Agentplane Action Service workload");
    expect(notice.actions).toBeDefined();
    const notification = { data: notice.data, close: () => {} };
    await dispatch(worker, "notificationclick", { action: "approve", notification });
    expect(worker.requests.filter((r) => r.options?.method === "POST")).toHaveLength(1);
    pending.arguments = { target: { ...target, other: true } };
    await dispatch(worker, "notificationclick", { action: "approve", notification });
    expect(worker.requests.filter((r) => r.options?.method === "POST")).toHaveLength(1);
  });

  it("shows the inventory limit without revealing the opaque cursor", async () => {
    const pending = actionRequest({
      action: { group: "environments", name: "list" },
      title: "List",
      description: "Read a page",
      arguments: { limit: 25, page_token: "opaque-token" },
    });
    pending.executionProfile = create(ExecutionProfileSchema, {
      id: "inventory",
      mode: ExecutionProfileMode.ACTION_SERVICE,
    });
    const worker = loadWorker();
    worker.setPending([pending]);
    const notice = await show(worker);
    expect(notice.body).toContain("Up to 25 environments · next page");
    expect(notice.body).not.toContain("opaque-token");
    expect(notice.actions).toBeDefined();
    pending.arguments = { limit: 101 };
    expect((await show(worker)).actions).toBeUndefined();
  });

  it("requires full review for a resume even without a profile", async () => {
    const pending = actionRequest({
      action: { group: "environments", name: "resume" },
      title: "Resume",
      description: "Wake the environment",
      arguments: { target: { namespace: "test", name: "box", uid: "uid-1" }, resume_token: "wake" },
    });
    const worker = loadWorker();
    worker.setPending([pending]);
    expect((await show(worker)).actions).toBeUndefined();
  });

  it("approves a profiled History page only while its complete scope is understood", async () => {
    const pending = actionRequest({
      action: { group: "history", name: "read_session_events" },
      title: "Inspect events",
      description: "Check progress",
      arguments: { session_id: "session-1", limit: 30, after_cursor: "9007199254740993" },
    });
    pending.executionProfile = create(ExecutionProfileSchema, {
      id: "action_service",
      mode: ExecutionProfileMode.ACTION_SERVICE,
    });
    const worker = loadWorker();
    worker.setPending([pending]);
    const notice = await show(worker);
    expect(notice.body).toContain("Session session-1 · up to 30 events after 9007199254740993");
    expect(notice.body).toContain("action_service · Agentplane Action Service workload");
    expect(notice.actions).toBeDefined();
    const notification = { data: notice.data, close: () => {} };
    await dispatch(worker, "notificationclick", { action: "approve", notification });
    expect(worker.requests.filter((r) => r.options?.method === "POST")).toHaveLength(1);
    pending.arguments = { ...pending.arguments, all_sessions: true };
    expect((await show(worker)).actions).toBeUndefined();
    await dispatch(worker, "notificationclick", { action: "approve", notification });
    expect(worker.requests.filter((r) => r.options?.method === "POST")).toHaveLength(1);
  });

  it("approves a profiled Session read only while its complete scope is understood", async () => {
    const pending = actionRequest({
      action: { group: "sessions", name: "list_sessions" },
      title: "Review Sessions",
      description: "Check the visible Session records.",
      arguments: { limit: 0, page_token: "opaque-next-page" },
    });
    pending.executionProfile = create(ExecutionProfileSchema, {
      id: "action_service",
      mode: ExecutionProfileMode.ACTION_SERVICE,
    });
    const worker = loadWorker();
    worker.setPending([pending]);

    const notice = await show(worker);
    expect(notice.body).toContain("sessions/list_sessions · Sessions · up to 50 · next page");
    expect(notice.actions).toBeDefined();

    pending.arguments = { limit: 0, page_token: "opaque-next-page", all_sessions: true };
    expect((await show(worker)).actions).toBeUndefined();
  });

  it("shows profile approvals without push decision buttons and opens that request for full review", async () => {
    const pending = actionRequest({
      action: { group: "sessions", name: "change_model" },
      title: "Use the operator model",
      description: "Set the Session model for the next turns.",
      arguments: { session_id: "session-1", model: "model-1" },
    });
    pending.executionProfile = create(ExecutionProfileSchema, {
      id: "action_service",
      description: "Use the Action Service workload authority.",
      mode: ExecutionProfileMode.ACTION_SERVICE,
    });
    const worker = loadWorker();
    worker.setPending([pending]);

    const notice = await show(worker);
    expect(notice.actions).toBeUndefined();
    expect(notice.body).toContain("Execution profile: action_service");
    expect(notice.body).toContain("review the selected principal before deciding");
    const notification = { data: notice.data, close: () => {} };
    await dispatch(worker, "notificationclick", { action: "", notification });

    expect(worker.requests).toHaveLength(1);
    expect(worker.windows).toEqual([`/#/actions/${pending.id}`]);
  });

  it.each([
    ["change_model", { model: "model-1" }],
    ["change_reasoning_effort", { effort: "high" }],
  ])("keeps unprofiled sessions/%s writes on the full review path", async (name, change) => {
    const pending = actionRequest({
      action: { group: "sessions", name },
      title: "Change a Session setting",
      description: "Apply a setting to future turns.",
      arguments: {
        target: { name: "review-box", namespace: "agentplane", uid: "sandbox-uid" },
        session_id: "81000000-0000-4000-8000-000000000001",
        command_id: "81000000-0000-4000-8000-000000000002",
        ...change,
      },
    });
    const worker = loadWorker();
    worker.setPending([pending]);

    const notice = await show(worker);
    expect(notice.actions).toBeUndefined();
    expect(notice.body).toBe("Open Agentplane to review the full request");
    expect(notice.data).toEqual({ kind: "review", url: `/#/actions/${pending.id}` });

    const notification = { data: notice.data, close: () => {} };
    await dispatch(worker, "notificationclick", { action: "approve", notification });
    expect(worker.requests.filter((request) => request.options?.method === "POST")).toHaveLength(0);
    expect(worker.windows).toEqual([`/#/actions/${pending.id}`]);
  });

  it("routes an old profile notification to full review instead of posting its stale decision", async () => {
    const pending = actionRequest({
      action: { group: "sessions", name: "change_model" },
      title: "Use the operator model",
      description: "Set the Session model for the next turns.",
      arguments: { session_id: "session-1", model: "model-1" },
    });
    pending.executionProfile = create(ExecutionProfileSchema, {
      id: "action_service",
      description: "Use the Action Service workload authority.",
      mode: ExecutionProfileMode.ACTION_SERVICE,
    });
    const worker = loadWorker();
    worker.setPending([pending]);
    const notification = {
      data: { ...showMessage, action_id: pending.id },
      close: () => {},
    };

    await dispatch(worker, "notificationclick", { action: "approve", notification });

    expect(worker.requests).toHaveLength(1);
    expect(worker.requests[0]?.url).toBe(`/upstream/actions/v1/action-requests/${pending.id}`);
    expect(worker.windows).toEqual([`/#/actions/${pending.id}`]);
  });

  it("keeps one notification for any number of waiting Actions", async () => {
    const worker = loadWorker();
    const first = actionRequest({
      action: { group: "finance", name: "transfer" },
      title: "First",
      description: null,
      arguments: {},
    });
    const second = { ...first, id: "00000000-0000-4000-8000-000000000002", title: "Second" };
    worker.setPending([first, second]);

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

  it("clears the notification once nothing waits, and degrades without session authority", async () => {
    const worker = loadWorker();
    worker.setPending([]);
    await show(worker, { kind: "retract", action_id: "request" });
    expect(worker.closed).toEqual(["agentplane-pending"]);

    worker.setPending(null);
    expect((await show(worker)).actions).toBeUndefined();
  });
});
