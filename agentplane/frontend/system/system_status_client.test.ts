// @vitest-environment happy-dom
import { expect, it } from "vitest";

import { create } from "@bufbuild/protobuf";
import { timestampDate, timestampFromDate } from "@bufbuild/protobuf/wkt";

import { AppService, SystemComponentState } from "../../app/api/app_service_pb";
import { checked } from "./system_status_client";

it("decodes a health observation", () => {
  const method = AppService.method.watchSystemStatus;
  const components = checked(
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
  );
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
});
it("accepts an empty health observation", () => {
  expect(checked(create(AppService.method.watchSystemStatus.output))).toEqual([]);
});
