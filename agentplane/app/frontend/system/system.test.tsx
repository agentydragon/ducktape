// @vitest-environment happy-dom
import { MantineProvider } from "@mantine/core";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";

import {
  JournalStore,
  GetJournalStatsResponseSchema,
  SystemComponentState,
  SystemComponentStatusSchema,
} from "../../app_service_pb";
import type { CheckedComponentStatus } from "./system_status_client";
import * as systemStatusClient from "./system_status_client";
import { SystemStatus } from "./system";

const mounted: Array<{ root: ReturnType<typeof createRoot>; container: HTMLDivElement }> = [];
beforeEach(() => {
  vi.useFakeTimers();
  vi.spyOn(systemStatusClient, "getJournalStats").mockResolvedValue(create(GetJournalStatsResponseSchema));
});
afterEach(async () => {
  for (const { root, container } of mounted.splice(0)) {
    await act(async () => root.unmount());
    container.remove();
  }
  vi.useRealTimers();
  vi.restoreAllMocks();
});

const CHECKED_AT = timestampFromDate(new Date("2026-01-01T00:00:00Z"));
const HEALTHY: CheckedComponentStatus = {
  ...create(SystemComponentStatusSchema, { name: "Healthy component", state: SystemComponentState.OK }),
  checkedAt: CHECKED_AT,
};
const DOWN: CheckedComponentStatus = {
  ...create(SystemComponentStatusSchema, {
    name: "Down component",
    state: SystemComponentState.DOWN,
    detail: "UNAVAILABLE: test connection refused",
  }),
  checkedAt: CHECKED_AT,
};

async function render(): Promise<HTMLDivElement> {
  const container = document.createElement("div");
  document.body.append(container);
  const root = createRoot(container);
  mounted.push({ root, container });
  await act(async () =>
    root.render(
      <MantineProvider>
        <SystemStatus />
      </MantineProvider>
    )
  );
  return container;
}

/** `getSystemStatus` answering its successive calls with the given lists. */
function answer(...lists: CheckedComponentStatus[][]) {
  const get = vi.spyOn(systemStatusClient, "getSystemStatus");
  for (const data of lists) get.mockResolvedValueOnce(data);
  return get;
}

function rowOf(container: HTMLElement, name: string): HTMLElement {
  const row = [...container.querySelectorAll("tbody tr")].find((candidate) => candidate.textContent?.includes(name));
  if (!(row instanceof HTMLElement)) throw new Error(`no row for ${name}`);
  return row;
}

it("lists each component with its state and why it is down", async () => {
  answer([HEALTHY, DOWN]);
  const container = await render();
  expect(rowOf(container, HEALTHY.name).textContent).toContain("ok");
  const down = rowOf(container, DOWN.name).textContent;
  expect(down).toContain("down");
  expect(down).toContain(DOWN.detail);
});

it("asks again every 15 seconds and shows the newer answer", async () => {
  const get = answer([DOWN], [HEALTHY]);
  const container = await render();
  expect(rowOf(container, DOWN.name)).toBeDefined();
  await act(async () => vi.advanceTimersByTimeAsync(15_000));
  expect(get).toHaveBeenCalledTimes(2);
  expect(rowOf(container, HEALTHY.name)).toBeDefined();
  expect(container.textContent).not.toContain(DOWN.name);
});

it("reports a failed read instead of an empty list", async () => {
  vi.spyOn(systemStatusClient, "getSystemStatus").mockRejectedValue(new Error("test upstream unavailable"));
  const container = await render();
  expect(container.querySelector('[role="alert"]')?.textContent).toContain("test upstream unavailable");
});

it("keeps APB sizes, unknown metadata, and a missing store distinct", async () => {
  answer([
    { ...HEALTHY, journalStore: JournalStore.SAMPLER },
    { ...DOWN, journalStore: JournalStore.HISTORY },
  ]);
  vi.mocked(systemStatusClient.getJournalStats).mockResolvedValue(
    create(GetJournalStatsResponseSchema, {
      sampler: {
        measuredAt: CHECKED_AT,
        blocks: 3n,
        apbBlocks: 2n,
        apbBytes: 1024n,
        apbUncompressedBytes: 8192n,
      },
    })
  );
  const view = await render();
  const sampler = rowOf(view, HEALTHY.name).closest("tbody")!;
  const history = rowOf(view, DOWN.name).closest("tbody")!;
  expect(history.textContent).toContain("No measurement available");
  expect(history.textContent).not.toContain("APB v1");
  const apb = rowOf(sampler.querySelector("table")!, "APB v1");
  expect(apb.textContent).toContain("1.0 KiB");
  expect(apb.textContent).toContain("8.0 KiB");
  expect(rowOf(view, "All formats").textContent).toContain("Unknown");
  expect(view.textContent).not.toContain("Legacy gzip");
  expect(view.textContent).not.toContain("with legacy gzip");
  expect(view.textContent).toContain("No measurement available");
  expect(view.textContent).toContain(HEALTHY.name);
});
