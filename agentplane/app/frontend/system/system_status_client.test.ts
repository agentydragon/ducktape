// @vitest-environment happy-dom
import { afterEach, expect, it, vi } from "vitest";

import { create } from "@bufbuild/protobuf";
import { timestampDate, timestampFromDate } from "@bufbuild/protobuf/wkt";

import { AppService, SystemComponentState } from "../../app_service_pb";
import { getSystemStatus } from "./system_status_client";
import { rpcFetch, rpcRoute } from "../testing/connect_fetch";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("decodes the generated AppService response", async () => {
  const method = AppService.method.getSystemStatus;
  const fetch = vi.fn(
    rpcFetch([
      rpcRoute("app", method, () =>
        create(method.output, {
          components: [
            {
              name: "Healthy component",
              state: SystemComponentState.OK,
              checkedAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
            },
            {
              name: "Down component",
              state: SystemComponentState.DOWN,
              detail: "UNAVAILABLE: fixture connection refused",
              checkedAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
            },
          ],
        })
      ),
    ])
  );
  vi.stubGlobal("fetch", fetch);

  const components = await getSystemStatus();
  expect(
    components.map(({ name, state, detail, checkedAt }) => ({
      name,
      state,
      detail,
      checkedAt: timestampDate(checkedAt),
    }))
  ).toEqual([
    {
      name: "Healthy component",
      state: SystemComponentState.OK,
      detail: undefined,
      checkedAt: new Date("2026-01-01T00:00:00Z"),
    },
    {
      name: "Down component",
      state: SystemComponentState.DOWN,
      detail: "UNAVAILABLE: fixture connection refused",
      checkedAt: new Date("2026-01-01T00:00:00Z"),
    },
  ]);
  expect(
    fetch.mock.calls.map(
      ([input]) => new URL(input instanceof Request ? input.url : String(input), "http://test").pathname
    )
  ).toEqual(["/upstream/app/agentplane.app.AppService/GetSystemStatus"]);
});

it("treats an omitted components field as an empty list", async () => {
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("app", AppService.method.getSystemStatus, () => create(AppService.method.getSystemStatus.output)),
    ])
  );
  await expect(getSystemStatus()).resolves.toEqual([]);
});
