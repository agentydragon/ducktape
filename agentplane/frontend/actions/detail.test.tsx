// @vitest-environment happy-dom

import { type JSX, act, useState } from "react";
import { MemoryRouter, Route, Routes, useLocation, useParams } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { clone, create, fromJson } from "@bufbuild/protobuf";
import { ValueSchema } from "@bufbuild/protobuf/wkt";
import { ConnectError, Code } from "@connectrpc/connect";
import { rpcRoute } from "../testing/connect_fetch";
import { useIsFetching, useQueryClient } from "@tanstack/react-query";
import { deferred } from "../../../util/frontend/testing/deferred";

import { TopbarContext } from "../shell/topbar";
import { ActionRequestDetail } from "./detail";
import {
  ActionService,
  ActionIdentitySchema,
  ActionGroupSchema,
  ActionRequestSchema,
  ActionState,
  ExecutionProfileSchema,
  type ActionGroup,
  type ActionRequest,
} from "../../action_service/api/action_service_pb";
import { OperatorActionService } from "../../action_service/api/operator_action_service_pb";
import { ExecutorKind } from "../../action_service/api/executor_kind_pb";
import { ExecutionProfileMode } from "../../action_service/api/execution_profile_mode_pb";
import { ActionsSidebarSection } from "./sidebar";
import { ActionRequestsProvider, actionRequestQuery } from "./requests";
import { IdentitySchema } from "../../proto/identity_pb";
import {
  button,
  installActionRpc,
  request,
  sendActionRequestUpserts,
  sendActionRequests,
  unmountLast,
} from "./testing/harness";
import { mount } from "./testing/registry_harness";

const ROW = request(ActionState.DECISION_PENDING, 21);
ROW.action = create(ActionIdentitySchema, { group: "ssh", name: "exec" });
ROW.arguments = { host: "test-host.example", user: "test-user", command: "echo exact-command" };

function decided(state: ActionState): ActionRequest {
  const row = request(state, 21);
  row.action = ROW.action;
  row.arguments = ROW.arguments;
  row.title = ROW.title;
  return row;
}
type DetailCalls = {
  reads: string[];
  previews: string[];
  decisions: Array<{ requestId: string; expectedVersion: bigint; verdict: number }>;
};

/** Serves the detail page's generated Action RPCs and records their typed inputs. */
function serve({ stored, decided }: { stored?: ActionRequest; decided?: ActionRequest | ConnectError }): DetailCalls {
  const calls: DetailCalls = { reads: [], previews: [], decisions: [] };
  installActionRpc([
    rpcRoute(ActionService.method.listActionGroups, () => ({ actionGroups: [] })),
    rpcRoute(ActionService.method.getActionRequest, ({ requestId }) => {
      calls.reads.push(requestId);
      return { actionRequest: requestId === ROW.id ? stored : undefined };
    }),
    rpcRoute(OperatorActionService.method.decideActionRequest, (input) => {
      calls.decisions.push(input);
      if (decided instanceof ConnectError) throw decided;
      return { actionRequest: input.requestId === ROW.id ? decided : undefined };
    }),
    rpcRoute(OperatorActionService.method.getShellCommandPreview, ({ requestId }) => {
      calls.previews.push(requestId);
      return {};
    }),
  ]);
  return calls;
}

/** How often the page read the request itself, apart from the command layout it also reads. */
const detailReads = (calls: DetailCalls): number => calls.reads.filter((requestId) => requestId === ROW.id).length;

/** How often the page asked the service to lay the recorded command out as a script. */
const commandLayoutReads = (calls: DetailCalls): number =>
  calls.previews.filter((requestId) => requestId === ROW.id).length;

const fetched = (calls: DetailCalls): boolean => calls.reads.includes(ROW.id);

function DetailRoute(): JSX.Element {
  const { requestId } = useParams();
  if (requestId === undefined) throw new Error("missing requestId");
  return <ActionRequestDetail requestId={requestId} />;
}

function CurrentPath(): JSX.Element {
  const location = useLocation();
  return <div data-testid="current-path">{location.pathname}</div>;
}

function App({ initialPath }: { initialPath: string }): JSX.Element {
  const [title, setTitle] = useState<HTMLElement | null>(null);
  return (
    <MemoryRouter initialEntries={[initialPath]}>
      <TopbarContext.Provider value={{ title, actions: null }}>
        <header ref={setTitle} />
        <ActionRequestsProvider>
          <ActionsSidebarSection />
          <CurrentPath />
          <Routes>
            <Route path="/sessions/:sessionId" element={<div>Thread contents remain open</div>} />
            <Route path="/actions/:requestId" element={<DetailRoute />} />
            <Route path="/actions" element={<div>All actions</div>} />
          </Routes>
        </ActionRequestsProvider>
      </TopbarContext.Provider>
    </MemoryRouter>
  );
}

beforeEach(() => {
  sessionStorage.clear();
});

async function openPendingActionDetails(container: HTMLDivElement): Promise<void> {
  await sendActionRequests([ROW]);

  const disclosure = container.querySelector<HTMLButtonElement>(`button[aria-label="Expand ${ROW.title}"]`);
  if (!disclosure) throw new Error("missing pending action disclosure");
  await act(async () => disclosure.click());
  const detailsLink = container.querySelector<HTMLAnchorElement>(`a[aria-label="View details for ${ROW.title}"]`);
  if (!detailsLink) throw new Error("missing action details link");
  await act(async () => detailsLink.click());
}

it("opens cached stream details without a reload and Back returns to the original in-app route", async () => {
  const sent = serve({});
  const container = await mount(<App initialPath="/sessions/example-thread" />);
  await openPendingActionDetails(container);

  expect(container.querySelector('[data-testid="current-path"]')?.textContent).toBe(`/actions/${ROW.id}`);
  expect(fetched(sent)).toBe(false);
  expect(container.querySelector(".agentplane-command-call")).not.toBeNull();
  expect(container.textContent).toContain("exact-command");

  expect(container.querySelector('header [role="heading"][aria-level="1"]')?.textContent).toBe("Action details");
  const back = container.querySelector<HTMLButtonElement>('header button[aria-label="Back to the previous page"]');
  if (!back) throw new Error("missing action detail Back button");
  await act(async () => back.click());
  expect(container.querySelector('[data-testid="current-path"]')?.textContent).toBe("/sessions/example-thread");
  expect(container.textContent).toContain("Thread contents remain open");
});

it("uses the operation heading once and keeps the caller's justification and stored arguments", async () => {
  const row = clone(ActionRequestSchema, ROW);
  row.action = create(ActionIdentitySchema, { group: "kubernetes_admin", name: "pods_list_in_namespace" });
  row.arguments = { namespace: "tofu-controller" };
  row.title = "List pods in namespace tofu-controller";
  row.description = "Check whether the controller restarted after the rollout.";
  serve({ stored: row });
  const container = await mount(<App initialPath={`/actions/${row.id}`} />);

  await vi.waitFor(() => expect(container.textContent).toContain(row.title));
  expect(container.textContent?.split(row.title)).toHaveLength(2);
  expect(container.textContent).toContain(row.description);
  expect(container.textContent).not.toContain("kubernetes_admin / pods_list_in_namespace");
  expect(container.textContent).not.toContain("Exact arguments");

  const raw = container.querySelector<HTMLInputElement>('input[type="checkbox"]');
  if (!raw) throw new Error("missing the Raw switch");
  await act(async () => raw.click());
  expect(container.textContent).toContain("Exact arguments");
  expect(container.textContent).toContain('"namespace": "tofu-controller"');
});

it("shows the recorded pod argv through the existing Raw switch", async () => {
  const row = clone(ActionRequestSchema, ROW);
  row.action = create(ActionIdentitySchema, { group: "kubernetes_admin", name: "pods_exec" });
  row.presentationContract = "shell.pods_exec";
  row.arguments = { name: "test-pod", namespace: "test", command: ["bash", "-c", "echo one; echo two"] };
  installActionRpc([
    rpcRoute(ActionService.method.listActionGroups, () => ({ actionGroups: [] })),
    rpcRoute(ActionService.method.getActionRequest, () => ({ actionRequest: row })),
    rpcRoute(OperatorActionService.method.getShellCommandPreview, () => ({
      preview: { program: "bash -c", shellText: "echo one\necho two\n", changed: true },
    })),
  ]);
  const container = await mount(<App initialPath={"/actions/" + row.id} />);
  await vi.waitFor(() => expect(container.textContent).toContain("Formatted preview · bash -c"));

  const raw = container.querySelector<HTMLInputElement>('input[type="checkbox"]');
  if (!raw) throw new Error("missing the Raw switch");
  await act(async () => raw.click());
  expect(container.textContent).toContain("Exact arguments");
  expect(container.textContent).toContain('"echo one; echo two"');
  expect(container.textContent).not.toContain("Formatted preview");
});

it("keeps an Identity caller's pending detail reviewable", async () => {
  const row = clone(ActionRequestSchema, ROW);
  row.caller = undefined;
  row.callerIdentity = create(IdentitySchema, { name: "fake-detail-workload", uid: "fake-detail-workload-uid" });
  serve({ stored: row });
  const container = await mount(<App initialPath={`/actions/${row.id}`} />);

  await vi.waitFor(() => expect(container.textContent).toContain("Requested by Identity fake-detail-workload"));
  expect(container.textContent).not.toContain("fake-detail-workload-uid");
  expect(button(container, "Approve").disabled).toBe(false);
  expect(button(container, "Deny").disabled).toBe(false);
});

it("shows the selected Action Service principal on full review", async () => {
  const row = clone(ActionRequestSchema, ROW);
  row.executionProfile = create(ExecutionProfileSchema, {
    id: "action_service",
    description: "Use the Action Service workload authority.",
    mode: ExecutionProfileMode.ACTION_SERVICE,
  });
  serve({ stored: row });
  const container = await mount(<App initialPath={`/actions/${row.id}`} />);

  await vi.waitFor(() =>
    expect(container.textContent).toContain("Selected principal · Agentplane Action Service workload")
  );
  expect(container.textContent).toContain("Execution profile · action_service");
  expect(container.textContent).not.toContain("Operator decision required");
  expect(button(container, "Approve").disabled).toBe(false);
  expect(button(container, "Deny").disabled).toBe(false);
});

it("shows the recorded calling Identity and requires review when a profile principal is unknown", async () => {
  const row = clone(ActionRequestSchema, ROW);
  row.caller = undefined;
  row.callerIdentity = create(IdentitySchema, { name: "profile-caller", uid: "profile-caller-uid" });
  row.executionProfile = create(ExecutionProfileSchema, {
    id: "caller_identity",
    description: "Use the Identity that submitted this Action request.",
    mode: ExecutionProfileMode.CALLER_IDENTITY,
  });
  serve({ stored: row });
  const container = await mount(<App initialPath={`/actions/${row.id}`} />);

  await vi.waitFor(() =>
    expect(container.textContent).toContain("Selected principal · Calling Identity profile-caller")
  );
  expect(button(container, "Approve").disabled).toBe(false);
  expect(button(container, "Deny").disabled).toBe(false);
});

it("does not allow approving a profiled request when its execution principal is unknown", async () => {
  const row = clone(ActionRequestSchema, ROW);
  row.executionProfile = create(ExecutionProfileSchema, {
    id: "unknown_profile",
    description: "Profile metadata from a newer server.",
    mode: ExecutionProfileMode.UNSPECIFIED,
  });
  serve({ stored: row });
  const unknown = await mount(<App initialPath={`/actions/${row.id}`} />);
  await vi.waitFor(() => expect(unknown.textContent).toContain("Selected principal · Unknown execution principal"));
  expect(button(unknown, "Approve").disabled).toBe(true);
  expect(button(unknown, "Deny").disabled).toBe(false);
  expect(unknown.textContent).toContain("This request cannot be approved until its execution context is clear.");
});

it.each([
  { verdict: "allow" as const, resultState: ActionState.ALLOWED, buttonName: "Approve" },
  { verdict: "deny" as const, resultState: ActionState.DENIED, buttonName: "Deny" },
])(
  "returns to the originating page after a successful $verdict decision",
  async ({ verdict, resultState, buttonName }) => {
    const sent = serve({
      decided: decided(resultState),
    });
    const container = await mount(<App initialPath="/sessions/example-thread" />);
    await openPendingActionDetails(container);

    const decisionButton = container.querySelector<HTMLButtonElement>(`button[aria-label="${buttonName}"]`);
    if (!decisionButton) throw new Error(`missing ${buttonName} button`);
    await act(async () => decisionButton.click());
    expect(sent.decisions).toContainEqual(
      expect.objectContaining({
        verdict: verdict === "allow" ? 1 : 2,
        expectedVersion: ROW.version,
      })
    );
    await vi.waitFor(() =>
      expect(container.querySelector('[data-testid="current-path"]')?.textContent).toBe("/sessions/example-thread")
    );
    expect(container.textContent).toContain("Thread contents remain open");
  }
);

it("stays on action details when a decision fails", async () => {
  serve({ decided: new ConnectError("decision was rejected", Code.Aborted) });
  const container = await mount(<App initialPath="/sessions/example-thread" />);
  await openPendingActionDetails(container);
  const approve = container.querySelector<HTMLButtonElement>('button[aria-label="Approve"]');
  if (!approve) throw new Error("missing Approve button");

  await act(async () => {
    approve.click();
    await vi.waitFor(() => expect(container.textContent).toContain("decision was rejected"));
  });

  expect(container.querySelector('[data-testid="current-path"]')?.textContent).toBe(`/actions/${ROW.id}`);
  expect(container.querySelector(".agentplane-command-call")).not.toBeNull();
});

it("keeps a direct action link on its terminal receipt after a successful decision", async () => {
  serve({
    stored: ROW,
    decided: decided(ActionState.ALLOWED),
  });
  const container = await mount(<App initialPath={`/actions/${ROW.id}`} />);
  const approve = await vi.waitFor(() => {
    const button = container.querySelector<HTMLButtonElement>('button[aria-label="Approve"]');
    if (!button) throw new Error("missing Approve button");
    return button;
  });

  await act(async () => approve.click());
  await vi.waitFor(() => expect(container.textContent).toContain("Allowed"));

  expect(container.querySelector('[data-testid="current-path"]')?.textContent).toBe(`/actions/${ROW.id}`);
  expect(container.textContent).toContain("Action details");
});

it("loads uncached deep links and falls back to the Actions page on Back", async () => {
  const sent = serve({ stored: ROW });
  const container = await mount(<App initialPath={`/actions/${ROW.id}`} />);
  await sendActionRequests([]);
  await vi.waitFor(() => expect(fetched(sent)).toBe(true));
  await vi.waitFor(() => expect(container.textContent).toContain("exact-command"));

  const back = container.querySelector<HTMLButtonElement>('header button[aria-label="Back to Actions"]');
  if (!back) throw new Error("missing action detail Back button");
  await act(async () => back.click());
  expect(container.querySelector('[data-testid="current-path"]')?.textContent).toBe("/actions");
  expect(container.textContent).toContain("All actions");
});

it("keeps a decided receipt on screen while it is read again", async () => {
  const allowed = decided(ActionState.ALLOWED);
  const held: Array<() => void> = [];
  installActionRpc([
    rpcRoute(ActionService.method.listActionGroups, () => ({ actionGroups: [] })),
    rpcRoute(ActionService.method.getActionRequest, () =>
      held.length === 0
        ? (held.push(() => undefined), { actionRequest: allowed })
        : new Promise((resolve) => held.push(() => resolve({ actionRequest: allowed })))
    ),
    rpcRoute(OperatorActionService.method.getShellCommandPreview, () => ({})),
  ]);
  const { queryKey } = actionRequestQuery(ROW.id);
  function ReadAgain(): JSX.Element {
    const client = useQueryClient();
    const reading = useIsFetching({ queryKey });
    return (
      <button data-reading={reading} onClick={() => void client.invalidateQueries({ queryKey })}>
        Test read again
      </button>
    );
  }
  const container = await mount(
    <>
      <App initialPath={`/actions/${ROW.id}`} />
      <ReadAgain />
    </>
  );
  await sendActionRequests([]);
  await vi.waitFor(() => expect(container.textContent).toContain("exact-command"));

  const again = [...container.querySelectorAll("button")].find((node) => node.textContent === "Test read again")!;
  await act(async () => again.click());
  await vi.waitFor(() => expect(again.dataset.reading).toBe("1"));
  expect(held).toHaveLength(2);
  expect(container.textContent).toContain("exact-command");
  expect(container.querySelector('[role="status"][aria-label="Waiting for Action Service"]')).toBeNull();
  await act(async () => held[1]!());
});

it("refreshes the durable receipt when a watch snapshot removes an action that was pending", async () => {
  const allowed = decided(ActionState.ALLOWED);
  const sent = serve({ stored: allowed });
  const container = await mount(<App initialPath="/sessions/example-thread" />);
  await openPendingActionDetails(container);
  expect(fetched(sent)).toBe(false);

  await sendActionRequests([]);
  await vi.waitFor(() => expect(fetched(sent)).toBe(true));
  await vi.waitFor(() => expect(container.querySelector('button[aria-label="Approve"]')).toBeNull());
  expect(container.querySelector('button[aria-label="Deny"]')).toBeNull();
});

it("shares a pending detail read between observers", async () => {
  const response = deferred<ActionRequest>();
  const calls: DetailCalls = { reads: [], previews: [], decisions: [] };
  installActionRpc([
    rpcRoute(ActionService.method.getActionRequest, ({ requestId }) => {
      calls.reads.push(requestId);
      return response.promise.then((actionRequest) => ({ actionRequest }));
    }),
    rpcRoute(OperatorActionService.method.getShellCommandPreview, ({ requestId }) => {
      calls.previews.push(requestId);
      return {};
    }),
  ]);
  const container = await mount(
    <MemoryRouter>
      <ActionRequestsProvider>
        <ActionRequestDetail requestId={ROW.id} />
        <ActionRequestDetail requestId={ROW.id} />
      </ActionRequestsProvider>
    </MemoryRouter>
  );
  expect(calls.reads).toEqual([ROW.id]);
  expect(container.querySelectorAll('[role="status"]')).toHaveLength(2);

  await act(async () => response.resolve(ROW));
  await vi.waitFor(() => expect(container.querySelectorAll('button[aria-label="Approve"]')).toHaveLength(2));
  expect(detailReads(calls)).toBe(1);
  await vi.waitFor(() => expect(commandLayoutReads(calls)).toBe(1));
  expect(detailReads(calls)).toBe(1);
});

function RefreshCatalog(): JSX.Element {
  const client = useQueryClient();
  return (
    <button onClick={() => void client.invalidateQueries({ queryKey: ["action-groups"] })}>Refresh catalog</button>
  );
}

it("shares metadata reads and applies a refreshed executor catalog to both receipts", async () => {
  const row = decided(ActionState.SUCCEEDED);
  if (row.execution === undefined) throw new Error("missing execution fixture");
  row.execution.result = fromJson(ValueSchema, {
    content: [{ type: "text", text: "test tool failure" }],
    isError: true,
  });
  const initialGroups = deferred<ActionGroup[]>();
  let catalog: ActionGroup[] | Promise<ActionGroup[]> = initialGroups.promise;
  let groupReads = 0;
  installActionRpc([
    rpcRoute(ActionService.method.listActionGroups, async () => {
      groupReads += 1;
      return { actionGroups: await catalog };
    }),
    rpcRoute(ActionService.method.getActionRequest, () => ({ actionRequest: row })),
    rpcRoute(OperatorActionService.method.getShellCommandPreview, () => ({})),
  ]);
  const container = await mount(
    <MemoryRouter>
      <ActionRequestsProvider>
        <ActionRequestDetail requestId={row.id} />
        <ActionRequestDetail requestId={row.id} />
        <RefreshCatalog />
      </ActionRequestsProvider>
    </MemoryRouter>
  );
  await vi.waitFor(() => expect(groupReads).toBe(1));
  await act(async () =>
    initialGroups.resolve([create(ActionGroupSchema, { key: "ssh", executorKind: ExecutorKind.POD })])
  );
  await vi.waitFor(() =>
    expect(
      [...container.querySelectorAll('[data-testid="action-execution-state"]')].map((node) => node.textContent)
    ).toEqual(["succeeded", "succeeded"])
  );

  catalog = [create(ActionGroupSchema, { key: "ssh", executorKind: ExecutorKind.MCP })];
  const refresh = [...container.querySelectorAll("button")].find((node) => node.textContent === "Refresh catalog");
  if (refresh === undefined) throw new Error("missing catalog refresh control");
  await act(async () => refresh.click());
  await vi.waitFor(() =>
    expect(
      [...container.querySelectorAll('[data-testid="action-execution-state"]')].map((node) => node.textContent)
    ).toEqual(["Tool error", "Tool error"])
  );
  expect(groupReads).toBe(2);
});

async function finishOlderReadAfterWatch(
  newer: ActionRequest
): Promise<{ container: HTMLDivElement; calls: DetailCalls }> {
  const response = deferred<ActionRequest>();
  const calls: DetailCalls = { reads: [], previews: [], decisions: [] };
  installActionRpc([
    rpcRoute(ActionService.method.listActionGroups, () => ({ actionGroups: [] })),
    rpcRoute(ActionService.method.getActionRequest, ({ requestId }) => {
      calls.reads.push(requestId);
      return response.promise.then((actionRequest) => ({ actionRequest }));
    }),
    rpcRoute(OperatorActionService.method.decideActionRequest, (input) => {
      calls.decisions.push(input);
      throw new ConnectError("decision was rejected", Code.Aborted);
    }),
    rpcRoute(OperatorActionService.method.getShellCommandPreview, ({ requestId }) => {
      calls.previews.push(requestId);
      return {};
    }),
  ]);
  const container = await mount(<App initialPath={`/actions/${ROW.id}`} />);
  await sendActionRequests([]);
  await act(async () => {
    await sendActionRequestUpserts([newer]);
  });
  await act(async () => response.resolve(ROW));
  return { container, calls };
}

it("uses a newer watch version for a decision after an older detail read finishes", async () => {
  const { container, calls } = await finishOlderReadAfterWatch({ ...ROW, version: 9_007_199_254_740_993n });
  expect(fetched(calls)).toBe(true);
  const approve = await vi.waitFor(() => {
    const button = container.querySelector<HTMLButtonElement>('button[aria-label="Approve"]');
    if (!button) throw new Error("missing Approve button");
    return button;
  });
  await act(async () => approve.click());
  await vi.waitFor(() => expect(container.textContent).toContain("decision was rejected"));
  expect(calls.decisions).toHaveLength(1);
  expect(calls.decisions[0]).toMatchObject({ requestId: ROW.id, expectedVersion: 9_007_199_254_740_993n });
});

it("keeps a newer terminal watch receipt when an older pending detail read finishes", async () => {
  const { container, calls } = await finishOlderReadAfterWatch({
    ...decided(ActionState.ALLOWED),
    version: 9_007_199_254_740_993n,
  });
  expect(fetched(calls)).toBe(true);
  await vi.waitFor(() => expect(container.textContent).toContain("Allowed"));
  expect(container.querySelector('button[aria-label="Approve"]')).toBeNull();
});

it("shows a failed detail read without retrying and accepts a later watch update", async () => {
  const reads: string[] = [];
  installActionRpc([
    rpcRoute(ActionService.method.getActionRequest, ({ requestId }) => {
      reads.push(requestId);
      throw new ConnectError("detail unavailable", Code.Unavailable);
    }),
    rpcRoute(OperatorActionService.method.getShellCommandPreview, () => ({})),
  ]);
  const container = await mount(<App initialPath={`/actions/${ROW.id}`} />);
  await vi.waitFor(() => expect(container.textContent).toContain("detail unavailable"));
  await sendActionRequests([ROW]);
  await vi.waitFor(() => expect(container.querySelector('button[aria-label="Approve"]')).not.toBeNull());
  expect(container.textContent).not.toContain("detail unavailable");
  expect(reads).toEqual([ROW.id]);
});

afterEach(async () => {
  await unmountLast();
  sessionStorage.clear();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});
