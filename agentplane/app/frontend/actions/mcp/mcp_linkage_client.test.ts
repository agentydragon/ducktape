// @vitest-environment happy-dom
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import type { StreamConnection } from "../../transport/stream_reader";
import { disconnectMcpLinkage, followMcpLinkages, startMcpLinkage } from "./mcp_linkage_client";
import { type ServedRpcWatch, stubRpcWatchFetch } from "../../testing/rpc_watch";
import { rpcFetch, rpcRoute } from "../../testing/connect_fetch";
import {
  OperatorActionService,
  McpLinkageStatus,
  McpRefreshAction,
  McpServerLinkageSchema,
  WatchMcpServersResponseSchema,
  type WatchMcpServersResponse,
} from "../../../../action_service/api/contracts/operator_action_service_pb";
import { create, toJson } from "@bufbuild/protobuf";

let fetchMock: { served: ServedRpcWatch<typeof OperatorActionService.method.watchMcpServers>[] };
let frames: WatchMcpServersResponse["frame"][];
let connections: StreamConnection[];
let stop: () => void = () => undefined;

beforeEach(() => {
  vi.useFakeTimers();
  fetchMock = stubRpcWatchFetch("actions", OperatorActionService.method.watchMcpServers);
  frames = [];
  connections = [];
});

afterEach(() => {
  stop();
  frames = [];
  connections = [];
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

function watch(index = 0): ServedRpcWatch<typeof OperatorActionService.method.watchMcpServers> {
  const served = fetchMock.served[index];
  if (served === undefined) throw new Error(`watch ${index} was not opened`);
  return served;
}

async function settle(): Promise<void> {
  await vi.advanceTimersByTimeAsync(0);
}

it("starts linkage through Connect and returns its authorization URL", async () => {
  const method = OperatorActionService.method.startMcpServerLinkage;
  const authorizationUrl = "https://provider.example/authorize?state=flow";
  const start = vi.fn(() => ({ authorizationUrl }));
  const fetcher = rpcFetch([rpcRoute("actions", method, start)]);
  await expect(startMcpLinkage("example docs", ["openid", "read"], fetcher)).resolves.toBe(authorizationUrl);
  expect(start).toHaveBeenCalledWith(
    create(method.input, { serverId: "example docs", scopes: ["openid", "read"] }),
    expect.any(AbortSignal)
  );
});

it("returns disconnect's generated linkage", async () => {
  const method = OperatorActionService.method.disconnectMcpServer;
  const linkage = create(McpServerLinkageSchema, {
    serverId: "example",
    serverUrl: "https://mcp.example.test",
    status: McpLinkageStatus.DEGRADED,
    scopes: ["openid"],
    refreshFailure: { action: McpRefreshAction.RECONNECT, error: "invalid_grant", attempts: 1 },
  });
  const disconnect = vi.fn(() => ({ linkage }));
  const fetcher = rpcFetch([rpcRoute("actions", method, disconnect)]);
  await expect(disconnectMcpLinkage("example", fetcher)).resolves.toEqual(linkage);
  expect(disconnect).toHaveBeenCalledWith(create(method.input, { serverId: "example" }), expect.any(AbortSignal));
});

it("replays generated linkage snapshots and upserts", async () => {
  let opens = 0;
  stop = followMcpLinkages({
    onOpen: () => opens++,
    onFrame: (frame) => frames.push(frame),
    onConnection: (connection) => connections.push(connection),
  });
  await settle();

  watch().send({
    frame: {
      case: "snapshot",
      value: {
        linkages: [
          {
            serverId: "example",
            serverUrl: "https://mcp.example.test",
            status: McpLinkageStatus.LINKED,
            scopes: ["openid"],
          },
        ],
      },
    },
  });
  watch().send({
    frame: {
      case: "snapshot",
      value: {
        linkages: [{ serverId: "second", serverUrl: "https://second.example.test", status: McpLinkageStatus.UNLINKED }],
      },
    },
  });
  watch().send({ frame: { case: "snapshotComplete", value: {} } });
  watch().send({
    frame: {
      case: "upsert",
      value: {
        serverId: "example",
        serverUrl: "https://mcp.example.test",
        status: McpLinkageStatus.EXPIRED,
        scopes: ["openid"],
      },
    },
  });
  await settle();

  expect(
    frames.map((frame) => toJson(WatchMcpServersResponseSchema, create(WatchMcpServersResponseSchema, { frame })))
  ).toEqual([
    {
      snapshot: {
        linkages: [
          {
            serverId: "example",
            serverUrl: "https://mcp.example.test",
            status: "MCP_LINKAGE_STATUS_LINKED",
            scopes: ["openid"],
          },
        ],
      },
    },
    {
      snapshot: {
        linkages: [
          { serverId: "second", serverUrl: "https://second.example.test", status: "MCP_LINKAGE_STATUS_UNLINKED" },
        ],
      },
    },
    { snapshotComplete: {} },
    {
      upsert: {
        serverId: "example",
        serverUrl: "https://mcp.example.test",
        status: "MCP_LINKAGE_STATUS_EXPIRED",
        scopes: ["openid"],
      },
    },
  ]);
  expect(opens).toBe(1);
  expect(connections.map(({ phase }) => phase)).toEqual(["connecting", "live"]);
});

it("preserves an unknown linkage enum value for presentation", async () => {
  const fetcher = rpcFetch([
    rpcRoute("actions", OperatorActionService.method.disconnectMcpServer, () => ({
      linkage: { serverId: "example", serverUrl: "https://mcp.example.test", status: 91 as McpLinkageStatus },
    })),
  ]);
  expect((await disconnectMcpLinkage("example", fetcher)).status).toBe(91);
});

it("rejects a missing disconnect linkage", async () => {
  const fetcher = rpcFetch([rpcRoute("actions", OperatorActionService.method.disconnectMcpServer, () => ({}))]);
  await expect(disconnectMcpLinkage("example", fetcher)).rejects.toThrow("omitted disconnected MCP linkage");
});
