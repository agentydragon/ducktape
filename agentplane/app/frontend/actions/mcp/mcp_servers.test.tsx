// @vitest-environment happy-dom
import { act } from "react";
import { expect, it, onTestFinished, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { ConnectError, Code } from "@connectrpc/connect";
import { rpcRoute } from "../../testing/connect_fetch";
import { DEGRADED_AFTER_MS } from "../../transport/stream_status";

import {
  sendActionGroups,
  sendActionGroupUpserts,
  sendMcpLinkages,
  installActionRpc,
  mount,
  groupWatch,
} from "../testing/harness";
import {
  ActionGroupSchema,
  InputSchemaValidationStatus,
  InputSchemaValidationReason,
  McpLifecycle,
  McpUnavailableReason,
  WatchActionGroupsResponseSchema,
  type ActionGroup,
} from "../../../../action_service/api/contracts/action_service_pb";
import { ExecutorKind } from "../../../../action_service/api/contracts/executor_kind_pb";
import {
  OperatorActionService,
  McpLinkageStatus,
  McpRefreshAction,
  McpServerLinkageSchema,
  type McpServerLinkage,
} from "../../../../action_service/api/contracts/operator_action_service_pb";
import { McpServers } from "./mcp_servers";

/** Mounts the page, then pushes `linkages` and `groups` down its two streams. */
async function render(linkages: McpServerLinkage[] = [], groups: ActionGroup[] = []): Promise<HTMLDivElement> {
  const container = await mount(<McpServers />);
  await sendMcpLinkages(linkages);
  await sendActionGroups(groups);
  return container;
}

function linkage(
  serverId: string,
  status: McpLinkageStatus = McpLinkageStatus.LINKED,
  refreshFailure?: { action: McpRefreshAction; error: string; attempts: number }
): McpServerLinkage {
  return create(McpServerLinkageSchema, {
    serverId,
    serverUrl: "https://mcp.example.test",
    status,
    scopes: [],
    refreshFailure,
  });
}

it.each(["Reconnect", "Disconnect"] as const)(
  "spins only the clicked %s button and holds only its server until the operation fails there",
  async (label) => {
    const rows = [linkage("github"), linkage("second-server")];
    let fail!: () => void;
    const failed = new Promise<never>((_answer, reject) => {
      fail = () => reject(new ConnectError("Operation failed", Code.Unavailable));
    });
    const requests: unknown[] = [];
    installActionRpc([
      label === "Reconnect"
        ? rpcRoute(OperatorActionService.method.startMcpServerLinkage, (request) => {
            requests.push(request);
            return failed;
          })
        : rpcRoute(OperatorActionService.method.disconnectMcpServer, (request) => {
            requests.push(request);
            return failed;
          }),
    ]);
    const container = await render(rows);
    const server = (id: string): HTMLElement => {
      const found = container.querySelector<HTMLElement>(`[data-mcp-server="linkage:${id}"]`);
      if (!found) throw new Error(`Missing server ${id}`);
      return found;
    };
    const buttons = (id: string): HTMLButtonElement[] => [...server(id).querySelectorAll("button")];
    const clicked = buttons("github").find((button) => button.textContent === label);
    if (!clicked) throw new Error(`Missing ${label}`);
    await act(async () => clicked.click());
    await vi.waitFor(() => expect(clicked.hasAttribute("data-loading")).toBe(true));
    expect(container.querySelectorAll("button[data-loading]")).toHaveLength(1);
    expect(buttons("github").every((button) => button.disabled)).toBe(true);
    expect(buttons("second-server").some((button) => button.disabled)).toBe(false);
    await vi.waitFor(() => expect(requests).toEqual([expect.objectContaining({ serverId: "github" })]));

    await act(async () => fail());
    await vi.waitFor(() => expect(server("github").textContent).toContain("Operation failed"));
    expect(server("second-server").textContent).not.toContain("Operation failed");
    expect(container.querySelectorAll("button[data-loading]")).toHaveLength(0);
    expect([...buttons("github"), ...buttons("second-server")].every((button) => !button.disabled)).toBe(true);
  }
);

it("renders independent linkage and health snapshots, then updates either without a refresh button", async () => {
  const container = await mount(<McpServers />);
  const waiting = () =>
    container.querySelector('[role="status"][aria-label^="Waiting for "]')?.getAttribute("aria-label");
  expect(waiting()).toBe("Waiting for MCP OAuth linkages");
  expect(container.textContent).not.toContain("No MCP servers are configured");
  await sendMcpLinkages([linkage("example")]);
  expect(waiting()).toBe("Waiting for MCP server health");
  await sendActionGroups([
    create(ActionGroupSchema, {
      key: "example",
      title: "Example",
      description: "",
      executorKind: ExecutorKind.MCP,
      executorDescription: "Example",
      available: true,
      health: {
        state: McpLifecycle.AVAILABLE,
        failures: 0,
      },
    }),
  ]);
  expect(container.textContent).toContain("OAuth linklinked");
  expect(container.textContent).toContain("Connectionavailable");
  await sendActionGroupUpserts([
    create(ActionGroupSchema, {
      key: "example",
      title: "Example",
      description: "",
      executorKind: ExecutorKind.MCP,
      executorDescription: "Example",
      available: false,
      health: {
        state: McpLifecycle.DISCONNECTED,
        reason: McpUnavailableReason.CONNECT_FAILED,
        detail: "Connection refused",
        failures: 1,
      },
    }),
  ]);
  expect(container.textContent).toContain("Connectionconnect_failed");
  expect(container.textContent).toContain("Connection refused");
  expect(container.textContent).not.toContain("Refresh");
});

it("shows a bearer-auth group with a live health badge and no link/disconnect buttons", async () => {
  const container = await render(
    [],
    [
      create(ActionGroupSchema, {
        key: "tana",
        title: "Tana",
        description: "Tana MCP tools",
        executorKind: ExecutorKind.MCP,
        executorDescription: "Tana MCP tools",
        available: true,
        actions: [
          {
            name: "search_nodes",
            inputSchemaValidation: {
              status: InputSchemaValidationStatus.NOT_ENFORCED,
              reason: InputSchemaValidationReason.SCHEMA_COMPILE_FAILED,
              detail: "Agentplane cannot validate arguments",
            },
          },
        ],
        health: {
          state: McpLifecycle.AVAILABLE,
          failures: 0,
        },
      }),
    ]
  );
  expect(container.textContent).toContain("tana");
  expect(container.textContent).toContain("available");
  expect(container.textContent).toContain("search_nodes: Agentplane cannot validate arguments");
  const buttons = [...container.querySelectorAll("button")].map((button) => button.textContent);
  expect(buttons).not.toContain("Link account");
  expect(buttons).not.toContain("Disconnect");
});

it("labels a linked-but-disconnected server's two states and says why it cannot connect", async () => {
  const container = await render(
    [linkage("github")],
    [
      create(ActionGroupSchema, {
        key: "github",
        title: "GitHub",
        description: "Read access to public GitHub repositories.",
        executorKind: ExecutorKind.MCP,
        executorDescription: "Connected as Rai's GitHub account.",
        available: true,
        health: {
          state: McpLifecycle.DISCONNECTED,
          reason: McpUnavailableReason.CONNECT_FAILED,
          detail: "RuntimeError: Client failed to connect: All connection attempts failed",
          failures: 3,
        },
      }),
    ]
  );
  expect(container.textContent).toContain("OAuth linklinked");
  expect(container.textContent).toContain("Connectionconnect_failed");
  expect(container.textContent).toContain("RuntimeError: Client failed to connect: All connection attempts failed");
});

it("renders an oauth linkage with no matching health row exactly as before", async () => {
  const container = await render([linkage("kubernetes", McpLinkageStatus.UNLINKED)]);
  expect(container.textContent).toContain("kubernetes");
  expect(container.textContent).toContain("unlinked");
  const buttons = [...container.querySelectorAll("button")].map((button) => button.textContent);
  expect(buttons).toContain("Link account");
});

it("excludes a non-mcp (e.g. sandbox-kind) group from the list", async () => {
  const container = await render(
    [],
    [
      create(ActionGroupSchema, {
        key: "sandbox",
        title: "Sandbox",
        description: "Runs in-process, not over MCP.",
        executorKind: ExecutorKind.POD,
        executorDescription: "Stamped and exec'd by this service.",
        available: true,
      }),
    ]
  );
  expect(container.textContent).not.toContain("sandbox");
  expect(container.textContent).toContain("No MCP servers are configured");
});

it("shows a refused token refresh with the provider's error and what to do next", async () => {
  const container = await render([
    linkage("github", McpLinkageStatus.DEGRADED, {
      action: McpRefreshAction.RECONNECT,
      error: "the OAuth provider refused the token request: invalid_grant: Token is not active",
      attempts: 1,
    }),
  ]);
  expect(container.textContent).toContain(
    "Token refresh failed once, link the account again:the OAuth provider refused the token request: invalid_grant: Token is not active"
  );
});

it("does not repeat a linkage wait under a refresh failure that already explains it", async () => {
  const container = await render(
    [
      linkage("github", McpLinkageStatus.DEGRADED, {
        action: McpRefreshAction.RECONNECT,
        error: "test-only refusal",
        attempts: 1,
      }),
    ],
    [
      create(ActionGroupSchema, {
        key: "github",
        title: "GitHub",
        description: "Test MCP backend.",
        executorKind: ExecutorKind.MCP,
        executorDescription: "Linked operator account.",
        available: false,
        health: {
          state: McpLifecycle.DISCONNECTED,
          reason: McpUnavailableReason.LINKAGE_UNAVAILABLE,
          detail: "test-only linkage wait",
          failures: 1,
        },
      }),
    ]
  );
  expect(container.textContent).toContain("test-only refusal");
  expect(container.textContent).not.toContain("test-only linkage wait");
});

it("keeps the last health snapshot through a reconnect's replay, under Last seen past the grace, until its caughtUp", async () => {
  const group = (key: string): ActionGroup =>
    create(ActionGroupSchema, {
      key,
      title: key,
      description: "",
      executorKind: ExecutorKind.MCP,
      executorDescription: key,
      available: true,
      health: { state: McpLifecycle.AVAILABLE, failures: 0 },
    });
  vi.useFakeTimers();
  onTestFinished(() => void vi.useRealTimers());
  const container = await render([], [group("test-kept-group")]);
  const replay = await groupWatch.reopen();
  // The replay opens with upserts, which show only at its caughtUp.
  await act(async () => {
    replay.send(
      create(WatchActionGroupsResponseSchema, { frame: { case: "upsert", value: group("test-added-group") } })
    );
  });
  expect(container.textContent).toContain("test-kept-group");
  expect(container.textContent).not.toContain("test-added-group");
  expect(container.textContent).not.toContain("Last seen");
  await act(async () => vi.advanceTimersByTimeAsync(DEGRADED_AFTER_MS));
  expect(container.textContent).toContain("Last seen");
  expect(container.textContent).toContain("test-kept-group");
  await act(async () => {
    replay.send(create(WatchActionGroupsResponseSchema, { frame: { case: "caughtUp", value: {} } }));
  });
  expect(container.textContent).toContain("test-added-group");
  expect(container.textContent).not.toContain("test-kept-group");
  expect(container.textContent).not.toContain("Last seen");
});
