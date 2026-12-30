/** Mock health checks, journal sizes and background migrations. */
import { Code, ConnectError } from "@connectrpc/connect";
import { AppService, JournalStore, SystemComponentState } from "../../../app/api/app_service_pb";
import { MigrationService } from "../../../postgres/migrationstatus/migrations_pb";
import { timestampAgo } from "../../testing/clock";
import { rpcRoute, type Route } from "../../testing/fetch_mock";
import { liveRpcWatch, rpcWatch } from "../../testing/network";
import { SceneFlags } from "../../testing/scene_flags";

export const systemFlags: SceneFlags<"healthChecksWaiting"> = new SceneFlags();

let migrationWatchOpened = 0;

function fail(code: Code, message: string): never {
  throw new ConnectError(message, code);
}

export const systemRoutes: Route[] = [
  rpcRoute(AppService.method.watchJournalStats, (_, signal) =>
    rpcWatch(
      [
        {
          sampler: {
            measuredAt: timestampAgo(60000),
            sessions: 10n,
            estimatedBlocks: 25n,
            diskBytes: 1536n,
          },
        },
      ],
      signal
    )
  ),
  rpcRoute(AppService.method.watchSystemStatus, (_, signal) =>
    rpcWatch(
      systemFlags.has("healthChecksWaiting")
        ? []
        : [
            {
              components: [
                {
                  name: "Sampler",
                  journalStore: JournalStore.SAMPLER,
                  state: SystemComponentState.OK,
                  checkedAt: timestampAgo(4000),
                },
                {
                  name: "History Service",
                  journalStore: JournalStore.HISTORY,
                  state: SystemComponentState.DOWN,
                  detail: "UNAVAILABLE: connection refused",
                  checkedAt: timestampAgo(4000),
                },
              ],
            },
          ],
      signal
    )
  ),
  // History is down in this mock: the first watch delivers one status and drops, and later ones are refused, so the
  // System page keeps that status as Last seen.
  rpcRoute(
    MigrationService.method.watchMigrations,
    (_input, signal) =>
      migrationWatchOpened++ > 0
        ? fail(Code.Unavailable, "connection refused")
        : liveRpcWatch(
            MigrationService.method.watchMigrations,
            [
              {
                schemaVersion: 42n,
                knownSchemaVersion: 42n,
                backgroundMigrations: [
                  {
                    name: "running_backfill",
                    pass: 1,
                    rowsDone: 1204311n,
                    cursor: '{"session_id": "5f1c4a2e-0000-4000-8000-00000000abcd", "first_cursor": 41}',
                    state: { case: "running", value: {} },
                  },
                  {
                    name: "failing_backfill",
                    pass: 2,
                    rowsDone: 80n,
                    cursor: '{"id": 512}',
                    state: { case: "failing", value: { error: "canceling statement due to lock timeout" } },
                  },
                  {
                    name: "finished_backfill",
                    pass: 1,
                    rowsDone: 3500n,
                    state: { case: "finished", value: { finishedAt: timestampAgo(3_600_000) } },
                  },
                ],
              },
            ],
            () => [],
            signal,
            true
          ),
    "history"
  ),
  ...(["actions", "dispatcher"] as const).map((backend) =>
    rpcRoute(
      MigrationService.method.watchMigrations,
      (_input, signal) => {
        const version = backend === "actions" ? 30n : 65n;
        return liveRpcWatch(
          MigrationService.method.watchMigrations,
          [{ schemaVersion: version, knownSchemaVersion: version }],
          () => [],
          signal
        );
      },
      backend
    )
  ),
  // Sampler answers: its selected executor batch has finished.
  rpcRoute(
    MigrationService.method.watchMigrations,
    (_input, signal) =>
      liveRpcWatch(
        MigrationService.method.watchMigrations,
        [
          {
            schemaVersion: 80n,
            knownSchemaVersion: 80n,
            backgroundMigrations: [
              {
                name: "running_rewrite",
                unknownToReplica: true,
                pass: 1,
                rowsDone: 115410n,
                cursor: '{"session_id": "5f1c4a2e-0000-4000-8000-00000000ef01", "first_cursor": 7}',
                state: { case: "running", value: {} },
              },
              {
                name: "finished_backfill",
                pass: 1,
                rowsDone: 0n,
                state: { case: "finished", value: {} },
              },
            ],
          },
        ],
        () => [],
        signal
      ),
    "sampler"
  ),
];
