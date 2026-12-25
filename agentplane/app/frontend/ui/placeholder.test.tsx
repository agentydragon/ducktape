// @vitest-environment happy-dom
import { Checkbox, Table } from "@mantine/core";
import { act } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { cleanupMounted, mountWithMantine, renderWithMantine } from "../../../../util/frontend/testing/react";

import { DEGRADED_AFTER_MS, streamRegistry } from "../transport/stream_status";
import { Placeholder, SHOW_AFTER_MS, SkeletonOf, SkeletonText } from "./placeholder";

const clock = streamRegistry.now;

beforeEach(() => vi.useFakeTimers({ now: new Date(2026, 0, 1, 9, 0, 0) }));

afterEach(async () => {
  await cleanupMounted();
  streamRegistry.now = clock;
  vi.useRealTimers();
});

function skeletons(container: HTMLElement): Element[] {
  return [...container.querySelectorAll(".mantine-Skeleton-root")];
}

/** Lets `ms` pass in steps, since React renders what a timer changed only as an `act` ends, and the
 * placeholder re-arms its timer from that render. */
async function elapse(ms: number): Promise<void> {
  for (let left = ms; left > 0; left -= 100) await act(async () => vi.advanceTimersByTimeAsync(Math.min(100, left)));
}

function caption(container: HTMLElement): string | null | undefined {
  return container.querySelector('[role="status"]')?.textContent;
}

/** Skeletons whose space is kept but not painted. */
function hidden(container: HTMLElement): Element[] {
  return skeletons(container).filter((skeleton) => skeleton.closest('[style*="visibility: hidden"]'));
}

it.each([
  {
    name: "items",
    mount: (since: number) => (
      <Placeholder
        waitingFor="Test watch"
        since={since}
        shape="items"
        count={3}
        item={(width) => <SkeletonText width={width} />}
      />
    ),
  },
  {
    name: "table rows",
    mount: (since: number) => (
      <Table>
        <Placeholder
          waitingFor="Test watch"
          since={since}
          shape="table"
          count={3}
          columns={2}
          row={(width) => (
            <>
              <Table.Td>
                <SkeletonText width={width} />
              </Table.Td>
              <Table.Td>
                <SkeletonOf>
                  <Checkbox />
                </SkeletonOf>
              </Table.Td>
            </>
          )}
        />
      </Table>
    ),
  },
])("keeps the space of its $name but shows nothing for the first moment, then names its source", async ({ mount }) => {
  const view = await renderWithMantine(mount(Date.now()));
  const status = view.querySelector('[role="status"]');
  expect(status?.getAttribute("aria-label")).toBe("Waiting for Test watch");
  expect(skeletons(view).length).toBeGreaterThanOrEqual(3);
  expect(hidden(view)).toEqual(skeletons(view));

  await elapse(SHOW_AFTER_MS);
  expect(hidden(view)).toEqual([]);
  expect(caption(view)).toBe("");
});

it("gives each skeleton row the cells it is given, and the caption the table's width", async () => {
  streamRegistry.now = () => Date.now() + DEGRADED_AFTER_MS;
  const view = await renderWithMantine(
    <Table>
      <Placeholder
        waitingFor="Test watch"
        since={Date.now()}
        shape="table"
        count={2}
        columns={3}
        row={(width) => (
          <>
            <Table.Td>
              <SkeletonText width={width} />
            </Table.Td>
            <Table.Td />
            <Table.Td />
          </>
        )}
      />
    </Table>
  );
  const rows = [...view.querySelectorAll('tbody[role="status"] > tr')];
  expect(rows.map((row) => row.querySelectorAll("td").length)).toEqual([1, 3, 3]);
  expect(rows[0].querySelector("td")?.getAttribute("colspan")).toBe("3");
});

it("stands a skeleton in for a control without showing the control", async () => {
  const view = await renderWithMantine(
    <SkeletonOf>
      <Checkbox aria-label="Stand-in" />
    </SkeletonOf>
  );
  expect(skeletons(view)).toHaveLength(1);
  expect(view.querySelector('input[type="checkbox"]')?.closest('[style*="visibility: hidden"]')).not.toBeNull();
});

it("names the source and how long it has waited once the wait passes the topbar's grace", async () => {
  const since = Date.now();
  const view = await renderWithMantine(<Placeholder waitingFor="Test watch" since={since} shape="lines" count={2} />);
  await elapse(DEGRADED_AFTER_MS - 100);
  expect(caption(view)).toBe("");

  await elapse(100);
  expect(caption(view)).toBe("Waiting for Test watch · 5 s");
  await elapse(1_000);
  expect(caption(view)).toBe("Waiting for Test watch · 6 s");
  expect(view.querySelector('[role="status"]')?.getAttribute("aria-label")).toBe("Waiting for Test watch");
});

it("measures the wait on the stream registry's clock", async () => {
  streamRegistry.now = () => Date.now() + 10_000;
  const view = await renderWithMantine(
    <Placeholder waitingFor="Test watch" since={Date.now()} shape="lines" count={1} />
  );
  expect(caption(view)).toBe("Waiting for Test watch · 10 s");
});

it("keeps its clock running when the clock has not moved by the time its timer fires", async () => {
  // A stepped-back clock, or the visual harness's frozen one, which `app.age_outage` moves.
  const since = Date.now();
  streamRegistry.now = () => since;
  const view = await renderWithMantine(<Placeholder waitingFor="Test watch" since={since} shape="lines" count={1} />);
  await elapse(SHOW_AFTER_MS + 100);
  streamRegistry.now = () => since + DEGRADED_AFTER_MS;
  await elapse(1_000);
  expect(caption(view)).toBe("Waiting for Test watch · 5 s");
});

it("stands a dot in for a status mark, naming its source only on hover, tap or focus", async () => {
  streamRegistry.now = () => Date.now() + DEGRADED_AFTER_MS;
  const view = await renderWithMantine(<Placeholder waitingFor="Test watch" since={Date.now()} shape="dot" />);
  const status = view.querySelector('[role="status"]');
  expect(status?.getAttribute("aria-label")).toBe("Waiting for Test watch");
  expect(skeletons(view)).toHaveLength(1);
  expect(caption(view)).toBe("");
});

it("holds the space of what it stands in for and names nothing until its wait begins", async () => {
  // A history's first row while earlier rows exist: in place before the reader asks for them.
  const mounted = await mountWithMantine(<Placeholder waitingFor="Test watch" since={null} shape="lines" count={2} />);
  const view = mounted.container;
  await elapse(DEGRADED_AFTER_MS);
  expect(view.querySelector('[role="status"]')).toBeNull();
  expect(skeletons(view)).toHaveLength(2);
  expect(hidden(view)).toEqual(skeletons(view));

  const since = Date.now();
  await mounted.rerender(<Placeholder waitingFor="Test watch" since={since} shape="lines" count={2} />);
  expect(view.querySelector('[role="status"]')?.getAttribute("aria-label")).toBe("Waiting for Test watch");
  expect(hidden(view)).toEqual(skeletons(view));
  await elapse(SHOW_AFTER_MS);
  expect(hidden(view)).toEqual([]);
});
