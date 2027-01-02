// @vitest-environment happy-dom

import { act, type JSX, type ReactNode } from "react";
import { Link, MemoryRouter, useLocation } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import { create, type MessageInitShape } from "@bufbuild/protobuf";

import { ExecutionProfileSchema, ActionState, type ActionRequest } from "../../action_service/api/action_service_pb";
import { ExecutionProfileMode } from "../../action_service/api/execution_profile_mode_pb";
import { ActionsAttentionBar, ActionsSidebarSection } from "./sidebar";
import { ActionRequestsProvider } from "./requests";
import { ActionRenderingChunk, ActionRenderingContext } from "./rendering/dispatch";
import { actionRequest, installActionRpc, request, sendActionRequests, unmountLast } from "./testing/harness";
import { mount } from "./testing/registry_harness";

import { Code, ConnectError } from "@connectrpc/connect";
import { OperatorActionService } from "../../action_service/api/operator_action_service_pb";
import { rpcRoute } from "../testing/connect_fetch";
import { EnvironmentService } from "../../controlplane/environments/api/environment_service_pb";
import { SessionDispatcherService } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { rpcInvocation } from "./testing/rpc_fixtures";

function CurrentPath(): JSX.Element {
  const location = useLocation();
  return <div data-testid="current-path">{location.pathname}</div>;
}

function ActionsTestApp({ children }: { children: ReactNode }): JSX.Element {
  return (
    <MemoryRouter initialEntries={["/sessions/test-session"]}>
      <ActionRequestsProvider>{children}</ActionRequestsProvider>
    </MemoryRouter>
  );
}

/** The shell's placement: hidden, not unmounted, on the Actions pages. */
function StripOutsideActionPages(): JSX.Element {
  const location = useLocation();
  return (
    <>
      <ActionsAttentionBar visible={!location.pathname.startsWith("/actions")} />
      <Link to="/sessions/test-session">test return link</Link>
    </>
  );
}

afterEach(async () => {
  await unmountLast();
  sessionStorage.clear();
  localStorage.removeItem("agentplane-actions-sidebar-height");
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("resizes the open Actions area with the keyboard and remembers its height", async () => {
  const container = await mount(
    <ActionsTestApp>
      <CurrentPath />
      <ActionsSidebarSection />
    </ActionsTestApp>
  );
  await sendActionRequests([request(ActionState.DECISION_PENDING, 1)]);

  const separator = container.querySelector<HTMLElement>('[role="separator"][aria-label="Resize Actions area"]');
  if (!separator) throw new Error("missing Actions area resize separator");
  const originalHeight = Number(separator.getAttribute("aria-valuenow"));
  await act(async () => {
    separator.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true }));
  });

  expect(Number(separator.getAttribute("aria-valuenow"))).toBe(originalHeight + 16);
  expect(localStorage.getItem("agentplane-actions-sidebar-height")).toBe(String(originalHeight + 16));
});

it("keeps the Actions section available and suppresses auto-open until the pending queue clears", async () => {
  const container = await mount(
    <ActionsTestApp>
      <CurrentPath />
      <ActionsSidebarSection />
    </ActionsTestApp>
  );
  const first = request(ActionState.DECISION_PENDING, 1);
  const second = request(ActionState.DECISION_PENDING, 2);
  const toggle = container.querySelector<HTMLButtonElement>(".agentplane-actions-sidebar-toggle");
  if (!toggle) throw new Error("missing always-visible Actions section");

  await sendActionRequests([]);
  expect(toggle.getAttribute("aria-expanded")).toBe("false");
  await sendActionRequests([first]);
  expect(toggle.getAttribute("aria-expanded")).toBe("true");
  expect(container.textContent).toContain("1");

  await act(async () => toggle.click());
  expect(toggle.getAttribute("aria-expanded")).toBe("false");
  await sendActionRequests([first, second]);
  expect(toggle.getAttribute("aria-expanded")).toBe("false");
  expect(container.textContent).toContain("2");
  expect(container.textContent).not.toContain(second.title);
  await act(async () => toggle.click());
  expect(container.textContent).toContain(second.title);

  await sendActionRequests([]);
  await sendActionRequests([second]);
  expect(toggle.getAttribute("aria-expanded")).toBe("true");
  expect(container.querySelector('[data-testid="current-path"]')?.textContent).toBe("/sessions/test-session");
});

it("expands a compact action preview and only offers a decision on the compact card to eligible actions", async () => {
  const container = await mount(
    <ActionsTestApp>
      <CurrentPath />
      <ActionsSidebarSection />
    </ActionsTestApp>
  );
  const pod = actionRequest(ActionState.DECISION_PENDING, 1, "kubernetes_admin", "pods_list_in_namespace", {
    arguments: { namespace: "test-namespace", labelSelector: "app=example" },
    title: "List pods in namespace test-namespace",
  });
  const ssh = actionRequest(ActionState.DECISION_PENDING, 2, "ssh", "exec", {
    arguments: { host: "test-host.example", user: "test-user", command: "systemctl restart backup" },
  });

  await sendActionRequests([pod, ssh]);
  const podLabel = [...container.querySelectorAll(".agentplane-actions-sidebar-name")].find((label) =>
    label.textContent?.includes("List pods in namespace test-namespace")
  );
  expect(podLabel).toBeDefined();
  expect(podLabel?.textContent).not.toContain("kubernetes_admin / pods_list_in_namespace");
  expect(container.textContent?.match(/List pods in namespace test-namespace/g)).toHaveLength(1);
  expect(container.textContent).not.toContain("app=example");
  expect(container.textContent).toContain("systemctl restart backup");
  expect(container.textContent).not.toContain("Requested by");
  expect(container.textContent).not.toContain("test description adding what the decision_pending title leaves out");
  const approveButton = container.querySelector<HTMLButtonElement>(`button[aria-label="Approve ${pod.title}"]`);
  const denyButton = container.querySelector<HTMLButtonElement>(`button[aria-label="Deny ${pod.title}"]`);
  expect(approveButton).not.toBeNull();
  expect(denyButton).not.toBeNull();
  expect(approveButton?.querySelector("svg")).not.toBeNull();
  expect(denyButton?.querySelector("svg")).not.toBeNull();
  expect(container.textContent).not.toContain("Exact arguments");

  const sshDisclosure = container.querySelector<HTMLButtonElement>(`button[aria-label="Expand ${ssh.title}"]`);
  if (!sshDisclosure) throw new Error("missing SSH action disclosure");
  await act(async () => sshDisclosure.click());
  expect(container.textContent).toContain("test-user@test-host.example");
  expect(container.querySelector(".agentplane-actions-sidebar-preview")?.textContent).toContain(
    "systemctl restart backup"
  );
  expect(container.querySelector<HTMLButtonElement>(`button[aria-label="Approve ${ssh.title}"]`)).toBeNull();
  expect(container.querySelector(`a[aria-label="View details for ${ssh.title}"]`)).not.toBeNull();
  expect(container.querySelector('[data-testid="current-path"]')?.textContent).toBe("/sessions/test-session");
  const podDetails = container.querySelector<HTMLAnchorElement>(`a[aria-label="View details for ${pod.title}"]`);
  if (!podDetails) throw new Error("missing separate action-details arrow");
  await act(async () => podDetails.click());
  expect(container.querySelector('[data-testid="current-path"]')?.textContent).toBe(`/actions/${pod.id}`);
});

it("offers a reload above compact cards whose decision buttons did not load", async () => {
  vi.spyOn(console, "warn").mockImplementation(() => {});
  const reload = vi.spyOn(window.location, "reload").mockImplementation(() => {});
  const missing = new ActionRenderingChunk(() => Promise.reject(new Error("chunk removed by a rollout")));
  const container = await mount(
    <ActionsTestApp>
      <ActionRenderingContext.Provider value={missing}>
        <ActionsSidebarSection />
      </ActionRenderingContext.Provider>
    </ActionsTestApp>
  );
  const pod = actionRequest(ActionState.DECISION_PENDING, 1, "kubernetes_admin", "pods_list_in_namespace", {
    arguments: { namespace: "test-namespace" },
    title: "List pods in namespace test-namespace",
  });

  await sendActionRequests([pod]);

  const reloadButton = await vi.waitFor(() => {
    const button = [...container.querySelectorAll("button")].find((candidate) => candidate.textContent === "Reload");
    if (!button) throw new Error("missing Reload button");
    return button;
  });
  expect(container.querySelector(`button[aria-label="Approve ${pod.title}"]`)).toBeNull();
  expect(container.querySelector(`a[aria-label="View details for ${pod.title}"]`)).not.toBeNull();
  await act(async () => reloadButton.click());
  expect(reload).toHaveBeenCalledOnce();
});

it.each([
  {
    ...rpcInvocation(SessionDispatcherService.method.getSession, { sessionId: "test-session" }),
    scope: "test-ses",
  },
  {
    ...rpcInvocation(EnvironmentService.method.getEnvironment, { environmentUid: "uid-1" }),
    scope: "uid-1",
  },
  { ...rpcInvocation(EnvironmentService.method.listEnvironments, { limit: 25 }), scope: "All eligible environments" },
])(
  "shows the principal and decisions on a profiled $group/$name read",
  async ({ group, name, rpcMethod, args, scope }) => {
    const container = await mount(
      <ActionsTestApp>
        <ActionsSidebarSection />
      </ActionsTestApp>
    );
    const read = actionRequest(ActionState.DECISION_PENDING, 22, group, name, {
      rpcMethod,
      arguments: args,
      executionProfile: create(ExecutionProfileSchema, {
        id: "action_service",
        mode: ExecutionProfileMode.ACTION_SERVICE,
      }),
    });
    await sendActionRequests([read]);
    expect(container.textContent).toContain(scope);
    expect(container.textContent).toContain("Execution profile · action_service");
    expect(container.textContent).toContain("Selected principal · Agentplane Action Service workload");
    for (const label of ["Approve", "Deny"])
      expect(container.querySelector(`button[aria-label="${label} ${read.title}"]`)).not.toBeNull();
  }
);

it("requires full details before deciding on a profiled Action", async () => {
  const container = await mount(
    <ActionsTestApp>
      <CurrentPath />
      <ActionsSidebarSection />
    </ActionsTestApp>
  );
  const changeModel = rpcInvocation(SessionDispatcherService.method.changeModel, {
    sessionId: "test-session",
    model: "test-model",
  });
  const profiled = actionRequest(ActionState.DECISION_PENDING, 22, changeModel.group, changeModel.name, {
    rpcMethod: changeModel.rpcMethod,
    arguments: changeModel.args,
    executionProfile: create(ExecutionProfileSchema, {
      id: "action_service",
      description: "Use the Action Service workload authority.",
      mode: ExecutionProfileMode.ACTION_SERVICE,
    }),
  });

  await sendActionRequests([profiled]);

  expect(container.textContent).toContain("Execution profile · action_service. Review full details before deciding.");
  expect(container.querySelector(`button[aria-label="Approve ${profiled.title}"]`)).toBeNull();
  expect(container.querySelector(`button[aria-label="Deny ${profiled.title}"]`)).toBeNull();
  const expand = container.querySelector<HTMLButtonElement>(`button[aria-label="Expand ${profiled.title}"]`);
  if (!expand) throw new Error("missing profiled Action disclosure");
  await act(async () => expand.click());
  expect(container.textContent).toContain(
    "Review the selected profile and principal on the full details page before deciding."
  );
  expect(container.querySelector(`button[aria-label="Approve ${profiled.title}"]`)).toBeNull();
  expect(container.querySelector(`a[aria-label="View details for ${profiled.title}"]`)).not.toBeNull();
});

it("shows approval widgets for Kubernetes resource, pod-list, and log reads", async () => {
  const container = await mount(
    <ActionsTestApp>
      <ActionsSidebarSection />
    </ActionsTestApp>
  );
  const reads: { request: ActionRequest; visible: string[]; folded?: string[]; expands: boolean }[] = [
    {
      request: actionRequest(ActionState.DECISION_PENDING, 3, "kubernetes_admin", "resources_get", {
        arguments: { apiVersion: "apps/v1", kind: "Deployment", name: "api" },
        title: "inspect deployment",
      }),
      visible: ["Read with API version apps/v1"],
      expands: true,
    },
    {
      request: actionRequest(ActionState.DECISION_PENDING, 4, "kubernetes_admin", "pods_list_in_namespace", {
        arguments: {
          namespace: "test-namespace",
          labelSelector: "app=example",
          fieldSelector: "status.phase=Running",
        },
        title: "list namespace pods",
      }),
      visible: ["List pods in namespace", "test-namespace"],
      folded: ["app=example", "status.phase=Running"],
      expands: true,
    },
    {
      request: actionRequest(ActionState.DECISION_PENDING, 5, "kubernetes_admin", "pods_log", {
        arguments: { name: "api-0", container: "sidecar", previous: true, tail: -1 },
        title: "inspect pod logs",
      }),
      visible: ["container sidecar", "previous run"],
      folded: ["last 100 lines (default)"],
      expands: true,
    },
    {
      request: actionRequest(ActionState.DECISION_PENDING, 7, "mail-alias", "threads_list", {
        presentationContract: "gmail.threads_list",
        arguments: { q: "from:deployments@example.com", maxResults: 5 },
        title: "search deployment mail",
      }),
      visible: ["from:deployments@example.com"],
      folded: ["Up to 5 threads"],
      expands: true,
    },
  ];
  await sendActionRequests(reads.map(({ request: row }) => row));
  await vi.waitFor(() => expect(container.textContent).toContain("previous run"));
  for (const { request: read, visible, folded = [], expands } of reads) {
    const disclosure = container.querySelector<HTMLButtonElement>(`button[aria-label="Expand ${read.title}"]`);
    expect(disclosure !== null).toBe(expands);
    expect(container.querySelector<HTMLButtonElement>(`button[aria-label="Approve ${read.title}"]`)).not.toBeNull();
    for (const value of folded) expect(container.textContent).not.toContain(value);
    if (disclosure) await act(async () => disclosure.click());
    for (const value of [...visible, ...folded]) expect(container.textContent).toContain(value);
    expect(container.querySelector<HTMLButtonElement>(`button[aria-label="Approve ${read.title}"]`)).not.toBeNull();
    expect(container.textContent).not.toContain("Decisions require full review.");
  }
});

it("leaves the disclosure off a card whose opened version would add nothing", async () => {
  const container = await mount(
    <ActionsTestApp>
      <CurrentPath />
      <ActionsSidebarSection />
    </ActionsTestApp>
  );
  const read = actionRequest(ActionState.DECISION_PENDING, 8, "kubernetes_admin", "pods_get", {
    arguments: { name: "test-pod", namespace: "test-apps" },
    title: "inspect the test Pod",
  });
  const unparsed = actionRequest(ActionState.DECISION_PENDING, 9, "kubernetes_admin", "pods_get", {
    arguments: { name: "test-pod", namespace: "test-apps", test_extra: "shown on opening" },
    title: "inspect the test Pod with an unknown argument",
  });
  await sendActionRequests([read, unparsed]);

  expect(container.querySelector(`button[aria-label="Expand ${read.title}"]`)).toBeNull();
  expect(container.textContent).toContain("Get Pod test-apps/test-pod");
  expect(container.textContent).toContain(read.title);
  expect(container.querySelector(`button[aria-label="Approve ${read.title}"]`)).not.toBeNull();
  expect(container.querySelector(`button[aria-label="Deny ${read.title}"]`)).not.toBeNull();
  const details = container.querySelector<HTMLAnchorElement>(`a[aria-label="View details for ${read.title}"]`);
  if (!details) throw new Error("missing details arrow on a card without an expanded version");

  // Arguments the Action cannot draw keep the expanded version, which shows them as recorded.
  const disclosure = container.querySelector<HTMLButtonElement>(`button[aria-label="Expand ${unparsed.title}"]`);
  if (!disclosure) throw new Error("missing disclosure for undrawn arguments");
  await act(async () => disclosure.click());
  expect(container.querySelector(".agentplane-actions-sidebar-preview")?.textContent).toContain("shown on opening");

  await act(async () => details.click());
  expect(container.querySelector('[data-testid="current-path"]')?.textContent).toBe(`/actions/${read.id}`);
});

it("offers Approve and Deny on a collapsed card of an opted-in Action, including one from an external caller", async () => {
  const container = await mount(
    <ActionsTestApp>
      <ActionsSidebarSection />
    </ActionsTestApp>
  );
  const read = actionRequest(ActionState.DECISION_PENDING, 6, "kubernetes_admin", "resources_get", {
    arguments: { apiVersion: "v1", kind: "Pod", name: "api-0" },
    title: "inspect pod",
  });
  await sendActionRequests([read]);
  expect(container.querySelector(`button[aria-expanded="true"][aria-label^="Collapse"]`)).toBeNull();
  expect(container.querySelector(`button[aria-label="Approve ${read.title}"]`)).not.toBeNull();
  expect(container.querySelector(`button[aria-label="Deny ${read.title}"]`)).not.toBeNull();
});

it("shows compact decisions for a simple Calendar creation", async () => {
  const container = await mount(
    <ActionsTestApp>
      <ActionsSidebarSection />
    </ActionsTestApp>
  );
  const simple = { summary: "Office closure", start: { date: "2026-11-26" }, end: { date: "2026-11-27" } };
  const makeRequest = (i: number, args: ActionRequest["arguments"]) =>
    actionRequest(ActionState.DECISION_PENDING, i, "google_calendar", "create_event", {
      presentationContract: "google_calendar.create_event",
      arguments: args,
    });
  const requests = [
    makeRequest(1, simple),
    makeRequest(2, { ...simple, calendar_id: "shared@example.test" }),
    makeRequest(3, { ...simple, description: "Agenda to review" }),
    makeRequest(4, { ...simple, send_updates: "all" }),
  ];
  await sendActionRequests(requests);

  const cards = container.querySelectorAll(".agentplane-actions-sidebar-request");
  expect(cards[0]?.textContent).toContain("Office closure");
  expect(cards[0]?.textContent).toContain("Primary calendar");
  expect(cards[0]?.textContent).not.toContain("Use calendar defaults");
  expect(cards[0]?.querySelector('button[aria-label^="Approve "]')).not.toBeNull();
  expect(cards[0]?.querySelector('button[aria-label^="Deny "]')).not.toBeNull();
  expect(cards[0]?.querySelector("button[aria-expanded]")).toBeNull();

  for (const card of [...cards].slice(1)) {
    expect(card.querySelector('button[aria-label^="Approve "]')).toBeNull();
    const disclosure = card.querySelector<HTMLButtonElement>('button[aria-expanded="false"]');
    if (!disclosure) throw new Error("missing disclosure for a request requiring review");
    await act(async () => disclosure.click());
    expect(card.querySelector('button[aria-label^="Approve "]')).toBeNull();
  }
  expect(cards[3]?.textContent).toContain("send_updates");
});

it("offers draft creation decisions while keeping the full message one expansion away", async () => {
  const container = await mount(
    <ActionsTestApp>
      <ActionsSidebarSection />
    </ActionsTestApp>
  );
  const args = {
    to: ["reviewer@example.test"],
    bcc: ["archive@example.test"],
    subject: "Release notes",
    body: "First line\nSecond line\nThird line\nLast line",
  };
  const drafts: NonNullable<ActionRequest["arguments"]>[] = [
    args,
    { ...args, thread_id: "thread-123" },
    { ...args, unknown: true },
  ];
  await sendActionRequests(
    drafts.map((draft, index) =>
      actionRequest(ActionState.DECISION_PENDING, index + 1, "mail-alias", "drafts_create", {
        presentationContract: "gmail.drafts_create",
        arguments: draft,
      })
    )
  );
  const cards = container.querySelectorAll(".agentplane-actions-sidebar-request");
  expect(cards).toHaveLength(3);
  expect(cards[1]?.querySelector('a[href="https://mail.google.com/mail/u/0/#all/thread-123"]')?.textContent).toBe(
    "thread-123"
  );
  for (const card of [...cards].slice(0, 2)) {
    expect(card.textContent).toContain("Create unsent draft");
    expect(card.textContent).toContain("archive@example.test");
  }
  for (const [index, card] of cards.entries()) {
    const supported = index < 2;
    const expectDecisions = (element: Element | null) => {
      expect(!!element?.querySelector('button[aria-label^="Approve "]')).toBe(supported);
      expect(!!element?.querySelector('button[aria-label^="Deny "]')).toBe(supported);
    };
    expectDecisions(card);
    const disclosure = card.querySelector<HTMLButtonElement>('button[aria-expanded="false"]');
    if (!disclosure) throw new Error("missing draft disclosure");
    await act(async () => disclosure.click());
    const preview = card.querySelector(".agentplane-actions-sidebar-preview");
    expectDecisions(preview);
    expect(preview?.textContent).toContain(supported ? "Last line" : "unknown");
  }
});

const shoppingTarget = {
  key: "shopping_list/52",
  name: "Kefir",
  shoppingItemCurrent: { listName: "Weekly groceries", amount: 2, unitName: "Bottle", done: false, note: "Plain" },
};
const tanaTarget = { nodeId: "task-1", name: "Plan review" };
const tanaTag = { nodeId: "tag-1", name: "Task" };
const shoppingAddArgs = { items: [{ shopping_list: 3, product: 21, amount: 2, note: "Plain" }] };
const tagArgs = { nodeId: "task-1", action: "add", tagIds: ["tag-1"] };

type PreviewMethod =
  | typeof OperatorActionService.method.getGrocyReferenceSummaries
  | typeof OperatorActionService.method.getGmailThreadSummaries
  | typeof OperatorActionService.method.getTanaNodeSummaries;
type PreviewReply = MessageInitShape<PreviewMethod["output"]>;
interface Preview {
  group: "gmail" | "grocy_sf" | "tana";
  name: string;
  args: NonNullable<ActionRequest["arguments"]>;
  method: PreviewMethod;
  response: PreviewReply;
  partial: PreviewReply;
}

function installPreviews(example: Preview, ...variants: Preview["args"][]) {
  const { args, group, name } = example;
  const contract = group === "grocy_sf" ? "grocy" : group;
  const fixtures = [args, args, args, ...variants].map((value, index) =>
    actionRequest(ActionState.DECISION_PENDING, index + 1, group, name, {
      presentationContract: `${contract}.${name}`,
      arguments: value,
    })
  );
  const sent: string[] = [];
  let completeLookup!: (data: PreviewReply) => void;
  const pending = new Promise<PreviewReply>((resolve) => {
    completeLookup = resolve;
  });
  installActionRpc([
    rpcRoute(example.method, ({ requestId }) => {
      sent.push(requestId);
      const index = fixtures.findIndex(({ id }) => id === requestId);
      if (index === 1) throw new ConnectError("Lookup failed", Code.Unavailable);
      if (index === 0) return pending;
      return index === 2 ? example.partial : example.response;
    }),
  ]);
  return { fixtures, sent, completeLookup };
}

const collapsedDecisionCases: (Preview & {
  unsupported?: NonNullable<ActionRequest["arguments"]>;
  visible: readonly string[];
})[] = [
  {
    group: "grocy_sf",
    name: "shopping_list_item_edit",
    method: OperatorActionService.method.getGrocyReferenceSummaries,
    args: { item_id: 52, done: true, amount: 3, clear_fields: ["note"] },
    unsupported: { item_id: 52, note: "New", clear_fields: ["note"] },
    response: { references: [shoppingTarget] },
    partial: {
      references: [{ ...shoppingTarget, shoppingItemCurrent: { ...shoppingTarget.shoppingItemCurrent, unitName: "" } }],
    },
    visible: ["Kefir · Weekly groceries", "Set quantity to 3 Bottle", "Mark done · Clear note"],
  },
  {
    group: "grocy_sf",
    name: "shopping_list_item_edit",
    method: OperatorActionService.method.getGrocyReferenceSummaries,
    args: { item_id: 52, note: "" },
    unsupported: { item_id: 52, note: "line one\nline two" },
    response: { references: [shoppingTarget] },
    partial: { references: [{ ...shoppingTarget, key: "shopping_list/53" }] },
    visible: ["Kefir · Weekly groceries", "Replace note", "New note · (empty text)"],
  },
  {
    group: "grocy_sf",
    name: "shopping_list_items_add",
    method: OperatorActionService.method.getGrocyReferenceSummaries,
    args: shoppingAddArgs,
    unsupported: { items: [...shoppingAddArgs.items, { shopping_list: 3, note: "Check supplies" }] },
    response: {
      references: [
        { key: "products/21", name: "Kefir" },
        { key: "shopping_lists/3", name: "Weekly groceries" },
      ],
    },
    partial: { references: [{ key: "products/21", name: "Kefir" }] },
    visible: ["2 stock units of Kefir for Weekly groceries", "Note · Plain"],
  },
  {
    group: "tana",
    name: "check_node",
    method: OperatorActionService.method.getTanaNodeSummaries,
    args: { nodeId: "task-1" },
    response: { nodes: [tanaTarget] },
    partial: { nodes: [{ nodeId: "task-2", name: "Different node" }] },
    visible: ["Complete Tana node", "Plan review", "Syncs the mapped field if configured"],
  },
  {
    group: "tana",
    name: "uncheck_node",
    method: OperatorActionService.method.getTanaNodeSummaries,
    args: { nodeId: "task-1" },
    response: { nodes: [tanaTarget] },
    partial: { nodes: [{ nodeId: "task-1", name: " " }] },
    visible: ["Reopen Tana node", "Plan review", "Syncs the mapped field if configured"],
  },
  {
    group: "tana",
    name: "tag",
    method: OperatorActionService.method.getTanaNodeSummaries,
    args: tagArgs,
    unsupported: { ...tagArgs, tagIds: ["tag-1", "tag-2"] },
    response: { nodes: [tanaTarget, tanaTag, { nodeId: "tag-2", name: "Milestone" }] },
    partial: { nodes: [tanaTarget] },
    visible: ["Add Task to Plan review"],
  },
  {
    group: "tana",
    name: "tag",
    method: OperatorActionService.method.getTanaNodeSummaries,
    args: { ...tagArgs, action: "remove" },
    response: { nodes: [tanaTarget, tanaTag] },
    partial: { nodes: [tanaTag] },
    visible: ["Remove Task from Plan review"],
  },
];

it.each(collapsedDecisionCases)("offers compact $group $name decisions for a clear single target", async (example) => {
  const container = await mount(
    <ActionsTestApp>
      <ActionsSidebarSection />
    </ActionsTestApp>
  );
  const unknown = { ...example.args, unknown: true };
  const { fixtures, completeLookup } = installPreviews(example, example.unsupported ?? unknown, unknown);
  await sendActionRequests(fixtures);

  const cards = [...container.querySelectorAll(".agentplane-actions-sidebar-request")];
  expect(cards).toHaveLength(fixtures.length);
  const [eligible] = cards;
  if (!eligible) throw new Error("missing eligible card");
  function expectDecisions(card: Element, visible: boolean) {
    for (const label of ["Approve", "Deny"]) {
      expect(!!card.querySelector(`button[aria-label^="${label} "]`)).toBe(visible);
    }
  }
  async function open(card: Element) {
    const toggle = card.querySelector<HTMLButtonElement>('button[aria-expanded="false"]');
    if (!toggle) throw new Error("missing action disclosure");
    await act(async () => toggle.click());
  }
  expectDecisions(eligible, false);
  await act(async () => completeLookup(example.response));
  await vi.waitFor(() => expectDecisions(eligible, true));
  for (const text of example.visible) expect(eligible.textContent).toContain(text);
  await open(eligible);
  expectDecisions(eligible, true);

  for (const card of cards.slice(1)) {
    expectDecisions(card, false);
    await open(card);
    expectDecisions(card, false);
    expect(card.textContent).toContain("Decisions require full review.");
  }
  expect(cards.at(-1)?.textContent).toContain("unknown");
});

const expandedDecisionCases: (Preview & {
  bulk: NonNullable<ActionRequest["arguments"]>;
  hidden: NonNullable<ActionRequest["arguments"]>;
  completeText: string[];
  partialText: string;
})[] = [
  {
    group: "gmail",
    name: "threads_modify_labels",
    method: OperatorActionService.method.getGmailThreadSummaries,
    args: { thread_ids: ["thread-123"], add: ["Reviewed"], remove: ["Needs review"] },
    bulk: { thread_ids: ["thread-123", "thread-456"], add: ["Reviewed"] },
    hidden: { thread_ids: ["thread-123"], add: ["Needs review, Reviewed"] },
    response: {
      threads: [
        { threadId: "thread-123", subject: "Deployment review" },
        { threadId: "thread-456", subject: "Quarterly review" },
      ],
    },
    partial: { threads: [{ threadId: "thread-456", subject: "Unrelated thread" }] },
    completeText: ["Deployment review", "Add Reviewed", "Remove Needs review"],
    partialText: "thread-123",
  },
  {
    group: "grocy_sf",
    name: "products_edit",
    method: OperatorActionService.method.getGrocyReferenceSummaries,
    args: { items: [{ product: 2, name: "Rolled oats", location: 5 }] },
    bulk: {
      items: [
        { product: 2, location: 5 },
        { product: 3, name: "Rice" },
      ],
    },
    hidden: { items: [{ product: 2, stock_qu: 6 }] },
    response: {
      references: [
        { key: "product_edits/2", name: "Oats", productEditCurrent: { locationId: 4n, stockUnitId: 7n } },
        { key: "product_edits/3", name: "Brown rice", productEditCurrent: {} },
        { key: "locations/4", name: "Cupboard" },
        { key: "locations/5", name: "Pantry" },
        { key: "quantity_units/6", name: "Kilogram" },
        { key: "quantity_units/7", name: "Bag" },
      ],
    },
    partial: {
      references: [
        { key: "product_edits/2", name: "Oats", productEditCurrent: { locationId: 4n } },
        { key: "locations/4", name: "Cupboard" },
      ],
    },
    completeText: ["Oats → Rolled oats", "Cupboard → Pantry"],
    partialText: "Cupboard → Location #5",
  },
];

it.each(expandedDecisionCases)("keeps $group decisions behind the fully resolved expanded preview", async (example) => {
  const container = await mount(
    <ActionsTestApp>
      <ActionsSidebarSection />
    </ActionsTestApp>
  );
  const { args, bulk, hidden, response } = example;
  const { fixtures, sent, completeLookup } = installPreviews(example, bulk, hidden, { ...args, unknown: true });
  await sendActionRequests(fixtures);

  const cards = [...container.querySelectorAll(".agentplane-actions-sidebar-request")];
  expect(cards).toHaveLength(fixtures.length);
  function decision(card: Element) {
    return card.querySelector('button[aria-label^="Approve "]');
  }
  async function open(card: Element) {
    const toggle = card.querySelector<HTMLButtonElement>('button[aria-expanded="false"]');
    if (!toggle) throw new Error("missing action disclosure");
    await act(async () => toggle.click());
  }
  const [matching, failed, incomplete, multiple, undisplayed, unknown] = cards as [
    Element,
    Element,
    Element,
    Element,
    Element,
    Element,
  ];
  expect(decision(matching)).toBeNull();
  await open(matching);
  expect(decision(matching)).toBeNull();
  await act(async () => completeLookup(response));
  await vi.waitFor(() => expect(decision(matching)).not.toBeNull());
  for (const text of example.completeText) expect(matching.textContent).toContain(text);

  for (const card of [failed, incomplete, multiple, undisplayed, unknown]) {
    await open(card);
    expect(decision(card)).toBeNull();
  }
  await vi.waitFor(() => {
    expect(new Set(sent)).toEqual(new Set(fixtures.slice(0, 5).map(({ id }) => id)));
  });
  await open(incomplete);
  await vi.waitFor(() => expect(incomplete.textContent).toContain(example.partialText));
  expect(decision(incomplete)).toBeNull();
});

it("shows the first two pending requests in the closed-sidebar strip and the rest behind its expansion", async () => {
  const container = await mount(
    <ActionsTestApp>
      <ActionsAttentionBar visible />
    </ActionsTestApp>
  );
  const [first, second, third] = [1, 2, 3].map((index) => request(ActionState.DECISION_PENDING, index)) as [
    ActionRequest,
    ActionRequest,
    ActionRequest,
  ];
  const shown = (): (string | undefined)[] =>
    Array.from(container.querySelectorAll<HTMLAnchorElement>(".agentplane-actions-sidebar-request-heading a"), (link) =>
      link.getAttribute("href")?.split("/").at(-1)
    );
  const expansion = (): HTMLButtonElement | null =>
    container.querySelector<HTMLButtonElement>('button[aria-controls="agentplane-actions-attention-content"]');

  await sendActionRequests([]);
  expect(container.querySelector(".agentplane-actions-attention")).toBeNull();
  await sendActionRequests([first, second]);
  expect(shown()).toEqual([first.id, second.id]);
  expect(expansion()).toBeNull();

  await sendActionRequests([first, second, third]);
  expect(shown()).toEqual([first.id, second.id]);
  const more = expansion();
  if (!more) throw new Error("missing expansion for the hidden pending request");
  expect(more.getAttribute("aria-expanded")).toBe("false");
  await act(async () => more.click());
  expect(more.getAttribute("aria-expanded")).toBe("true");
  expect(shown()).toEqual([first.id, second.id, third.id]);

  // Once the queue fits again, a later overflow starts collapsed.
  await sendActionRequests([first]);
  expect(expansion()).toBeNull();
  await sendActionRequests([first, second, third]);
  expect(shown()).toEqual([first.id, second.id]);
  await sendActionRequests([]);
  expect(container.querySelector(".agentplane-actions-attention")).toBeNull();
});

it("keeps the strip's expansion across a visit to a details page that decides one request", async () => {
  const container = await mount(
    <ActionsTestApp>
      <StripOutsideActionPages />
    </ActionsTestApp>
  );
  const pending = [1, 2, 3, 4].map((index) => request(ActionState.DECISION_PENDING, index));
  const decided = pending[2]!;
  await sendActionRequests(pending);
  const expansion = (): HTMLButtonElement | null =>
    container.querySelector<HTMLButtonElement>('button[aria-controls="agentplane-actions-attention-content"]');
  await act(async () => expansion()?.click());
  expect(expansion()?.getAttribute("aria-expanded")).toBe("true");

  const details = container.querySelector<HTMLAnchorElement>(`a[href="/actions/${decided.id}"]`);
  if (!details) throw new Error("missing details link for the request to decide");
  await act(async () => details.click());
  expect(container.querySelector(".agentplane-actions-attention")).toBeNull();
  await sendActionRequests(pending.filter((request) => request.id !== decided.id));
  const back = container.querySelector<HTMLAnchorElement>('a[href="/sessions/test-session"]');
  if (!back) throw new Error("missing return link");
  await act(async () => back.click());

  expect(expansion()?.getAttribute("aria-expanded")).toBe("true");
  expect(container.querySelectorAll(".agentplane-actions-sidebar-request")).toHaveLength(3);
});
