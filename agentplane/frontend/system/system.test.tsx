// @vitest-environment happy-dom
import { MantineProvider } from "@mantine/core";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { create } from "@bufbuild/protobuf";
import { Code } from "@connectrpc/connect";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";

import {
  AppService,
  JournalStore,
  SystemComponentState,
  SystemComponentStatusSchema,
  WatchJournalStatsResponseSchema,
} from "../../app/api/app_service_pb";
import { MigrationService } from "../../postgres/migrationstatus/migrations_pb";
import { rpcFetch } from "../testing/connect_fetch";
import { rpcWatchRoute, type ServedRpcWatch } from "../testing/rpc_watch";
import { DEGRADED_AFTER_MS } from "../transport/stream_status";
import type { CheckedComponentStatus } from "./system_status_client";
import { SystemStatus } from "./system";

let health: ServedRpcWatch<typeof AppService.method.watchSystemStatus>[];
let initial: CheckedComponentStatus[] | null;
let journal: ReturnType<typeof makeStats>;
const makeStats = () => create(WatchJournalStatsResponseSchema);

const mounted: Array<{ root: ReturnType<typeof createRoot>; container: HTMLDivElement }> = [];
let migrationWatches: ServedRpcWatch<typeof MigrationService.method.watchMigrations>[];
let samplerMigrationWatches: ServedRpcWatch<typeof MigrationService.method.watchMigrations>[];
beforeEach(() => {
  vi.useFakeTimers();
  initial = [];
  journal = makeStats();
  const checks = rpcWatchRoute(AppService.method.watchSystemStatus, (w) =>
    initial ? w.send({ components: initial }) : w.refuse(Code.Unavailable, "test upstream unavailable")
  );
  health = checks.served;
  const stats = rpcWatchRoute(AppService.method.watchJournalStats, (w) => w.send(journal));
  const history = rpcWatchRoute(MigrationService.method.watchMigrations, undefined, "history");
  const sampler = rpcWatchRoute(MigrationService.method.watchMigrations, undefined, "sampler");
  const actions = rpcWatchRoute(
    MigrationService.method.watchMigrations,
    (w) => w.send({ schemaVersion: 30n, knownSchemaVersion: 30n }),
    "actions"
  );
  const dispatcher = rpcWatchRoute(
    MigrationService.method.watchMigrations,
    (w) => w.send({ schemaVersion: 65n, knownSchemaVersion: 65n }),
    "dispatcher"
  );
  vi.stubGlobal(
    "fetch",
    rpcFetch([actions.route, dispatcher.route, history.route, sampler.route, checks.route, stats.route])
  );
  migrationWatches = history.served;
  samplerMigrationWatches = sampler.served;
});
afterEach(async () => {
  for (const { root, container } of mounted.splice(0)) {
    await act(async () => root.unmount());
    container.remove();
  }
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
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

function answer(list: CheckedComponentStatus[]) {
  initial = list;
}

/** The section a service's own name heads. */
function sectionOf(container: HTMLElement, name: string): HTMLElement {
  const section = [...container.querySelectorAll("section")].find(
    (candidate) => candidate.querySelector("h2")?.textContent === name
  );
  if (section === undefined) throw new Error(`no section for ${name}`);
  return section;
}

/** Lets `ms` pass in steps, since React renders what a timer changed only as an `act` ends, and a placeholder
 * re-arms its timer from that render. */
async function elapse(ms: number): Promise<void> {
  for (let left = ms; left > 0; left -= 100) await act(async () => vi.advanceTimersByTimeAsync(Math.min(100, left)));
}

/** What the placeholder in `container` says it waits for, or null when there is none. */
function waitingIn(container: HTMLElement): string | null {
  return container.querySelector('[role="status"][aria-busy="true"]')?.getAttribute("aria-label") ?? null;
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

it("replaces a health snapshot on the same stream", async () => {
  answer([DOWN]);
  const container = await render();
  expect(rowOf(container, DOWN.name)).toBeDefined();
  await act(async () => health[0]!.send({ components: [HEALTHY] }));
  expect(health).toHaveLength(1);
  expect(rowOf(container, HEALTHY.name)).toBeDefined();
  expect(container.textContent).not.toContain(DOWN.name);
});

it("stands in for the health checks until they arrive, through a refused read, instead of an empty list", async () => {
  initial = null;
  const container = await render();
  expect(waitingIn(container)).toBe("Waiting for Health checks");
  // The table's header stays; no rows claim it is empty.
  expect(container.querySelector("thead")).not.toBeNull();
  expect(container.querySelectorAll('tbody:not([role="status"])')).toHaveLength(0);
  await elapse(DEGRADED_AFTER_MS);
  expect(container.textContent).toContain("Waiting for Health checks · 5 s");
});

it("shows each store's estimated blocks and disk size, and a store without a measurement", async () => {
  answer([
    { ...HEALTHY, journalStore: JournalStore.SAMPLER },
    { ...DOWN, journalStore: JournalStore.HISTORY },
  ]);
  journal = create(WatchJournalStatsResponseSchema, {
    sampler: { measuredAt: CHECKED_AT, sessions: 2n, estimatedBlocks: 3n, diskBytes: 1024n },
  });
  const view = await render();
  const sampler = sectionOf(view, HEALTHY.name);
  expect(sampler.textContent).toContain("about 3 blocks");
  expect(sampler.textContent).toContain("1.0 KiB on disk");
  expect(sectionOf(view, DOWN.name).textContent).toContain("No measurement available");
});

const HISTORY: CheckedComponentStatus = { ...HEALTHY, name: "History", journalStore: JournalStore.HISTORY };

function migrationsOf(container: HTMLElement, service = HISTORY.name): HTMLElement {
  const heading = [...sectionOf(container, service).querySelectorAll("h3")].find(
    (h3) => h3.textContent === "Migrations"
  );
  if (!(heading?.parentElement instanceof HTMLElement)) throw new Error("no Migrations section");
  return heading.parentElement;
}

it("shows independent migration watches for services without journals", async () => {
  const view = await render();
  expect(migrationsOf(view, "Action Service").textContent).toContain("30");
  expect(migrationsOf(view, "Session Dispatcher").textContent).toContain("65");
});

it("shows History's schema version, why batches wait, and each migration's state", async () => {
  answer([HISTORY]);
  const view = await render();
  expect(waitingIn(migrationsOf(view))).toBe("Waiting for History migrations");
  await act(async () =>
    migrationWatches[0]?.send({
      schemaVersion: 43n,
      knownSchemaVersion: 42n,
      pause: { reason: { case: "retainedWal", value: { retainedBytes: 2n * 1024n ** 3n, limitBytes: 1024n ** 3n } } },
      backgroundMigrations: [
        {
          name: "test_running",
          unknownToReplica: true,
          pass: 1,
          rowsDone: 1234n,
          cursor: '{"id": 7}',
          state: { case: "running", value: {} },
        },
        { name: "test_failing", pass: 2, state: { case: "failing", value: { error: "test batch refused" } } },
        { name: "test_waiting", pass: 1, state: { case: "waiting", value: {} } },
        {
          name: "test_finished",
          pass: 1,
          rowsDone: 3n,
          cursor: '{"id": 9}',
          state: { case: "finished", value: { finishedAt: CHECKED_AT } },
        },
      ],
    })
  );
  const section = migrationsOf(view);
  expect(section.textContent).toContain("Schema version 43, newer than the 42 this History replica knows");
  expect(section.textContent).toContain("Paused: a replication slot retains 2.0 GiB of WAL, over the 1.0 GiB limit");
  const table = section.querySelector('table[aria-label="History background migrations"]') as HTMLElement;
  const running = rowOf(table, "test_running").textContent;
  expect(running).toContain("Running");
  expect(running).toContain("Unknown to this replica");
  expect(running).toContain((1234).toLocaleString());
  expect(running).toContain('{"id": 7}');
  expect(rowOf(table, "test_failing").textContent).toContain("Failing, pass 2, retrying: test batch refused");
  const waiting = rowOf(table, "test_waiting").textContent;
  expect(waiting).toContain("Waiting");
  expect(waiting).not.toContain("Unknown to this replica");
  expect(waiting).toContain("Start of pass");
  const finished = rowOf(table, "test_finished").textContent;
  expect(finished).toContain("Finished");
  expect(finished).not.toContain('{"id": 9}');
  expect(section.textContent).not.toContain("Last seen");
});

it("keeps the last status as Last seen while the watch reconnects, until the new watch sends one", async () => {
  answer([HISTORY]);
  const view = await render();
  const running = { name: "test_backfill", pass: 1, rowsDone: 5n, state: { case: "running", value: {} } } as const;
  await act(async () =>
    migrationWatches[0]?.send({ schemaVersion: 2n, knownSchemaVersion: 2n, backgroundMigrations: [running] })
  );
  expect(rowOf(migrationsOf(view), "test_backfill").textContent).toContain("Running");

  await act(async () => migrationWatches[0]?.drop());
  // A drop within the grace changes nothing on screen.
  expect(migrationsOf(view).textContent).not.toContain("Last seen");
  expect(rowOf(migrationsOf(view), "test_backfill").textContent).toContain("Running");

  // The new watch opening is not a new status: the outage runs on from the drop.
  await act(async () => vi.advanceTimersByTimeAsync(1_000));
  expect(migrationWatches).toHaveLength(2);
  await act(async () => vi.advanceTimersByTimeAsync(DEGRADED_AFTER_MS - 1_000));
  expect(migrationsOf(view).textContent).toContain("Last seen 5 s ago");
  expect(rowOf(migrationsOf(view), "test_backfill").textContent).toContain("Running");

  await act(async () =>
    migrationWatches[1]?.send({
      schemaVersion: 2n,
      knownSchemaVersion: 2n,
      backgroundMigrations: [
        { ...running, rowsDone: 9n, state: { case: "finished", value: { finishedAt: CHECKED_AT } } },
      ],
    })
  );
  const section = migrationsOf(view);
  expect(section.textContent).not.toContain("Last seen");
  expect(rowOf(section, "test_backfill").textContent).toContain("Finished");
});

it("keeps waiting for a first status, named for its watch, when the first watch is refused", async () => {
  answer([HISTORY]);
  const view = await render();
  await act(async () => migrationWatches[0]?.refuse(Code.Unavailable, "test history unavailable"));
  await elapse(DEGRADED_AFTER_MS);
  expect(waitingIn(migrationsOf(view))).toBe("Waiting for History migrations");
  expect(migrationsOf(view).textContent).toContain("Waiting for History migrations · 5 s");
});

it("shows Sampler's migrations from Sampler's own watch, in Sampler's section", async () => {
  const sampler: CheckedComponentStatus = { ...HEALTHY, name: "Sampler", journalStore: JournalStore.SAMPLER };
  answer([HISTORY, sampler]);
  const view = await render();
  await act(async () =>
    samplerMigrationWatches[0]?.send({
      schemaVersion: 7n,
      knownSchemaVersion: 7n,
      backgroundMigrations: [
        { name: "test_sampler_rewrite", pass: 1, rowsDone: 12n, state: { case: "running", value: {} } },
      ],
    })
  );
  const section = migrationsOf(view, sampler.name);
  const table = section.querySelector('table[aria-label="Sampler background migrations"]') as HTMLElement;
  expect(rowOf(table, "test_sampler_rewrite").textContent).toContain("Running");
  expect(waitingIn(migrationsOf(view))).toBe("Waiting for History migrations");
  expect(migrationsOf(view).textContent).not.toContain("test_sampler_rewrite");
});
