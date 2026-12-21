import { appActionRendering } from "../rendering/index";
import { ActionRenderingContext } from "../rendering/dispatch";
import { MantineProvider } from "@mantine/core";
import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { type ReactNode, act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, vi } from "vitest";
import { create, fromJson, type JsonObject, type MessageInitShape } from "@bufbuild/protobuf";
import { TimestampSchema, ValueSchema } from "@bufbuild/protobuf/wkt";
import { rpcFetch, type RpcRoute } from "../../testing/connect_fetch";

import { rpcWatchRoute, type ServedRpcWatch } from "../../testing/rpc_watch";
import { createAppQueryClient } from "../../transport/query";
import {
  ActionService,
  ActionRequestSchema,
  ActionState,
  ActionIdentitySchema,
  DecisionSchema,
  ExecutionErrorKind,
  ExecutionSchema,
  ExecutionState,
  Verdict,
  WatchActionGroupsResponseSchema,
  WatchActionRequestsResponseSchema,
  type ActionGroup,
  type ActionRequest,
} from "../../../../action_service/api/contracts/action_service_pb";
import {
  OperatorActionService,
  WatchMcpServersResponseSchema,
  type McpServerLinkage,
} from "../../../../action_service/api/contracts/operator_action_service_pb";
import { parseCallToolResult, type CallToolResult } from "../call_tool_result";

/** Shared fixtures, stand-ins for the network, and mounting for the Action views' suites. */

export const DECISION_NOTE = "test decision note";
function stateName(state: ActionState): string {
  return ActionState[state].replace("ACTION_STATE_", "").toLowerCase();
}

export function request(state: ActionState, index: number): ActionRequest {
  const name = stateName(state);
  const decided = state !== ActionState.DECISION_PENDING;
  const executionState = new Map<ActionState, ExecutionState>([
    [ActionState.DISPATCHING, ExecutionState.DISPATCHING],
    [ActionState.RUNNING, ExecutionState.RUNNING],
    [ActionState.SUCCEEDED, ExecutionState.SUCCEEDED],
    [ActionState.FAILED, ExecutionState.FAILED],
    [ActionState.CANCELLED, ExecutionState.CANCELLED],
    [ActionState.EXECUTION_UNKNOWN, ExecutionState.EXECUTION_UNKNOWN],
  ]).get(state);
  return create(ActionRequestSchema, {
    id: `00000000-0000-4000-8000-${String(index).padStart(12, "0")}`,
    action: create(ActionIdentitySchema, { group: "agentplane", name: `state-${name}` }),
    arguments: {
      state: name,
      token: "test-exact-token",
      nested: { password: "test-exact-password" },
    },
    title: `test title for the ${name} fixture`,
    description: `test description adding what the ${name} title leaves out`,
    idempotencyKey: `request-${index}`,
    caller: { namespace: "agentplane-test", name: "test-agent" },
    state,
    version: decided ? 2n : 1n,
    createdAt: fromJson(TimestampSchema, "2026-09-05T12:00:00Z"),
    updatedAt: fromJson(TimestampSchema, "2026-09-05T12:00:00Z"),
    decision: decided
      ? create(DecisionSchema, {
          id: `20000000-0000-4000-8000-${String(index).padStart(12, "0")}`,
          verdict: state === ActionState.DENIED ? Verdict.DENY : Verdict.ALLOW,
          decider: {
            case: "operator",
            value: {
              operator: { issuer: "https://test-operator.example/oidc", subject: "test-operator" },
              decisionNote: DECISION_NOTE,
            },
          },
          idempotencyKey: `decision-${index}`,
          decidedAt: fromJson(TimestampSchema, "2026-09-05T12:00:00Z"),
        })
      : undefined,
    execution:
      executionState === undefined
        ? undefined
        : create(ExecutionSchema, {
            id: `30000000-0000-4000-8000-${String(index).padStart(12, "0")}`,
            state: executionState,
            result: state === ActionState.SUCCEEDED ? fromJson(ValueSchema, { ok: true }) : undefined,
            error: [ActionState.FAILED, ActionState.CANCELLED, ActionState.EXECUTION_UNKNOWN].includes(state)
              ? { kind: ExecutionErrorKind.INVALID_ARGUMENTS, message: name }
              : undefined,
            createdAt: fromJson(TimestampSchema, "2026-09-05T12:00:00Z"),
            startedAt: fromJson(TimestampSchema, "2026-09-05T12:00:01Z"),
            completedAt:
              state === ActionState.RUNNING || state === ActionState.DISPATCHING
                ? undefined
                : fromJson(TimestampSchema, "2026-09-05T12:00:02Z"),
          }),
  });
}

/** Arguments the ssh group's `exec` Action takes. */
export const SSH_EXEC_ARGUMENTS: JsonObject = {
  host: "test-host.example",
  user: "test-user",
  command: "echo test-output",
};

/** The ssh group's `exec` Action in `state`. Once it ran, its result is stored as the Action Service
 * keeps an MCP tool's answer: the whole CallToolResult, where FastMCP writes the `ExecResult` the tool
 * returned twice, as structured content and as one JSON text block. `returned` overrides fields of
 * that `ExecResult`. */
export function sshExec(state: ActionState, returned: Record<string, unknown> = {}): ActionRequest {
  const row = request(state, 1);
  const value = {
    host: "test-host.example",
    user: "test-user",
    exit_code: 0,
    stdout: "test-output\n",
    stderr: "",
    stdout_truncated: false,
    stderr_truncated: false,
    ...returned,
  };
  row.action = create(ActionIdentitySchema, { group: "ssh", name: "exec" });
  row.arguments = SSH_EXEC_ARGUMENTS;
  if (row.execution?.result !== undefined) {
    row.execution.result = fromJson(ValueSchema, {
      content: [{ type: "text", text: JSON.stringify(value) }],
      structuredContent: value,
      isError: false,
    });
  }
  return row;
}

/** `value` as a `CallToolResult`, throwing for a fixture that is not one. */
export function toolResult(value: unknown): CallToolResult {
  const result = parseCallToolResult(value);
  if (result === null) throw new Error("the fixture is not a CallToolResult");
  return result;
}

const mounted: Array<{ root: ReturnType<typeof createRoot>; container: HTMLDivElement; queryClient: QueryClient }> = [];

type ActionWatchMethod =
  | typeof ActionService.method.watchActionRequests
  | typeof ActionService.method.watchActionGroups
  | typeof OperatorActionService.method.watchMcpServers;
/** Action lists replay a fresh snapshot on each planned renewal. */
class ActionWatch<M extends ActionWatchMethod> {
  readonly route: RpcRoute;
  current: ServedRpcWatch<M> | undefined;
  private snapshotSent = false;
  private readonly waiters: Array<(watch: ServedRpcWatch<M>) => void> = [];

  constructor(
    method: M,
    private readonly reconnect: MessageInitShape<M["output"]>
  ) {
    this.route = rpcWatchRoute("actions", method, (watch) => {
      this.current = watch;
      this.snapshotSent = false;
      for (const resolve of this.waiters.splice(0)) resolve(watch);
    }).route;
  }

  private next(): Promise<ServedRpcWatch<M>> {
    return new Promise((resolve) => this.waiters.push(resolve));
  }

  async reopen(): Promise<ServedRpcWatch<M>> {
    const ended = this.current;
    if (!ended) throw new Error("No watch is open");
    const next = this.next();
    return act(async () => {
      ended.send(this.reconnect);
      ended.end();
      await vi.waitFor(() => {
        if (!ended.signal.aborted) throw new Error("The ended watch was not released.");
      });
      window.dispatchEvent(new Event("online"));
      return next;
    });
  }

  async snapshot(send: (watch: ServedRpcWatch<M>) => void): Promise<void> {
    const watch = this.snapshotSent ? await this.reopen() : (this.current ?? (await this.next()));
    await act(async () => {
      send(watch);
      this.snapshotSent = true;
    });
  }
}

const reconnect = { frame: { case: "reconnectRequired", value: {} } } as const;
export let requestWatch: ActionWatch<typeof ActionService.method.watchActionRequests>;
export let groupWatch: ActionWatch<typeof ActionService.method.watchActionGroups>;
let linkageWatch: ActionWatch<typeof OperatorActionService.method.watchMcpServers>;
let actionFetchInstalled = false;

export function installActionRpc(routes: readonly RpcRoute[] = []): void {
  if (!actionFetchInstalled) {
    requestWatch = new ActionWatch(ActionService.method.watchActionRequests, reconnect);
    groupWatch = new ActionWatch(ActionService.method.watchActionGroups, reconnect);
    linkageWatch = new ActionWatch(OperatorActionService.method.watchMcpServers, reconnect);
    actionFetchInstalled = true;
  }
  vi.stubGlobal("fetch", rpcFetch([requestWatch.route, groupWatch.route, linkageWatch.route, ...routes]));
}

/** Mounts `node` in the app's Mantine provider, until the test ends. */
export async function mount(node: ReactNode): Promise<HTMLDivElement> {
  if (!actionFetchInstalled) installActionRpc();
  const container = document.createElement("div");
  document.body.append(container);
  const root = createRoot(container);
  const queryClient = createAppQueryClient();
  mounted.push({ root, container, queryClient });
  await act(async () => {
    root.render(
      <QueryClientProvider client={queryClient}>
        <ActionRenderingContext.Provider value={appActionRendering}>
          <MantineProvider env="test">{node}</MantineProvider>
        </ActionRenderingContext.Provider>
      </QueryClientProvider>
    );
  });
  return container;
}

export async function sendActionRequests(value: readonly ActionRequest[]): Promise<void> {
  await requestWatch.snapshot((watch) => {
    watch.send(
      create(WatchActionRequestsResponseSchema, { frame: { case: "snapshot", value: { actionRequests: [...value] } } })
    );
    watch.send(create(WatchActionRequestsResponseSchema, { frame: { case: "snapshotComplete", value: {} } }));
  });
}

export async function sendActionGroups(value: readonly ActionGroup[]): Promise<void> {
  await groupWatch.snapshot((watch) => {
    watch.send(
      create(WatchActionGroupsResponseSchema, { frame: { case: "snapshot", value: { actionGroups: [...value] } } })
    );
    watch.send(create(WatchActionGroupsResponseSchema, { frame: { case: "snapshotComplete", value: {} } }));
  });
}

export async function sendMcpLinkages(value: readonly McpServerLinkage[]): Promise<void> {
  await linkageWatch.snapshot((watch) => {
    watch.send(create(WatchMcpServersResponseSchema, { frame: { case: "snapshot", value: { linkages: [...value] } } }));
    watch.send(create(WatchMcpServersResponseSchema, { frame: { case: "snapshotComplete", value: {} } }));
  });
}

/** Sends typed upsert responses from the service after a snapshot. */
export async function sendActionRequestUpserts(values: readonly ActionRequest[]): Promise<void> {
  const watch = requestWatch.current;
  if (watch === undefined) throw new Error("No Action request watch is open");
  await act(async () => {
    for (const value of values) {
      watch.send(create(WatchActionRequestsResponseSchema, { frame: { case: "upsert", value } }));
    }
  });
}

export async function sendActionGroupUpserts(values: readonly ActionGroup[]): Promise<void> {
  const watch = groupWatch.current;
  if (watch === undefined) throw new Error("No Action group watch is open");
  await act(async () => {
    for (const value of values) {
      watch.send(create(WatchActionGroupsResponseSchema, { frame: { case: "upsert", value } }));
    }
  });
}

export async function sendMcpLinkageUpserts(values: readonly McpServerLinkage[]): Promise<void> {
  const watch = linkageWatch.current;
  if (watch === undefined) throw new Error("No MCP linkage watch is open");
  await act(async () => {
    for (const value of values) {
      watch.send(create(WatchMcpServersResponseSchema, { frame: { case: "upsert", value } }));
    }
  });
}

/** Mounts `node` with the Action stream stubbed, then pushes `pending` down it. */
export async function renderLive(node: ReactNode, pending: readonly ActionRequest[] = []): Promise<HTMLDivElement> {
  const container = await mount(node);
  await sendActionRequests(pending);
  return container;
}

/** The lines in the expanded command block, including a final empty line if present. */
export function shownCommand(view: HTMLElement): string[] {
  return [...view.querySelectorAll(".ui-code-block .cm-line")].map((line) => line.textContent ?? "");
}

export function button(container: HTMLElement, label: string): HTMLButtonElement {
  const found = [...container.querySelectorAll("button")].find(
    (candidate) => candidate.getAttribute("aria-label") === label || candidate.textContent?.includes(label)
  );
  if (!(found instanceof HTMLButtonElement)) throw new Error(`missing ${label} button`);
  return found;
}

/** Unmounts the most recently `render()`ed view now, for a test that asserts cleanup behavior
 * (e.g. a live stream's `close()`) rather than waiting for the automatic `afterEach` below. */
export async function unmountLast(): Promise<void> {
  const item = mounted.pop();
  if (!item) return;
  await act(async () => item.root.unmount());
  item.queryClient.clear();
  item.container.remove();
}

afterEach(async () => {
  for (const item of mounted.splice(0)) {
    await act(async () => item.root.unmount());
    item.queryClient.clear();
    item.container.remove();
  }

  actionFetchInstalled = false;
  vi.unstubAllGlobals();
});
