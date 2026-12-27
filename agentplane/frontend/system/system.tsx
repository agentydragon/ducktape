import { Badge, Code, Group, Paper, Stack, Table, Text, Title } from "@mantine/core";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { type JSX, useId } from "react";

import { followMigrations, type MigrationsBackend } from "../transport/migrations_client";
import { type StreamStatus, useStreamStatus } from "../transport/stream_status";
import { useWatchValue, type ValueWatchHandlers } from "../transport/watch_value";
import { followJournal, followHealth, type CheckedComponentStatus } from "./system_status_client";
import { JournalStore, SystemComponentState, type WatchJournalStatsResponse } from "../../app/api/app_service_pb";
import type {
  BackgroundMigration,
  BackgroundPause,
  WatchMigrationsResponse,
} from "../../postgres/migrationstatus/migrations_pb";
import { LastSeen } from "../ui/last_seen";
import { Placeholder, SkeletonOf, SkeletonText } from "../ui/placeholder";
import { TimeAgo } from "../ui/time_ago";
import { TopbarTitle } from "../shell/topbar";
import "./system.css";

const REFRESH_SECONDS = 15;

/** Whether each service the app depends on answers a health check, as the app itself sees it. */
export function SystemStatus(): JSX.Element {
  const journal = useJournalStats();
  const { value: components, connection } = useWatchValue(followHealth);
  const status = useStreamStatus("Health checks", connection);
  return (
    <Stack gap="lg">
      <TopbarTitle>
        <Title order={1} size="h4">
          System
        </Title>
      </TopbarTitle>
      <Stack gap="xs">
        <Title order={2} size="h4">
          Health checks
        </Title>
        <Text c="dimmed" size="sm">
          Whether each service the app depends on answers a health check. Refreshes every {REFRESH_SECONDS} seconds.
        </Text>
        {components === null ? (
          // On phones (system.css) the rows stack into one card, where each loaded component has its own.
          <Table className="agentplane-system-status-table">
            <ComponentTableHead />
            <Placeholder
              waitingFor={status.name}
              since={connection.since}
              shape="table"
              columns={4}
              count={2}
              row={(width) => (
                <>
                  <Table.Td className="agentplane-system-status-component">
                    <SkeletonText width={width} />
                  </Table.Td>
                  <Table.Td className="agentplane-system-status-state">
                    <SkeletonOf width="4rem">
                      <Badge />
                    </SkeletonOf>
                  </Table.Td>
                  <Table.Td className="agentplane-system-status-detail">
                    <SkeletonText width="80%" />
                  </Table.Td>
                  <Table.Td className="agentplane-system-status-checked">
                    <SkeletonText width="5rem" />
                  </Table.Td>
                </>
              )}
            />
          </Table>
        ) : (
          <LastSeen status={status}>
            <Table className="agentplane-system-status-table">
              <ComponentTableHead />
              {components.map((component) => (
                <Table.Tbody key={component.name}>
                  <Table.Tr>
                    <Table.Td className="agentplane-system-status-component">{component.name}</Table.Td>
                    <Table.Td className="agentplane-system-status-state">
                      <span className="agentplane-system-status-mobile-label">Status: </span>
                      <StateBadge state={component.state} />
                    </Table.Td>
                    <Table.Td
                      className="agentplane-system-status-detail"
                      data-empty={component.detail === undefined ? "true" : "false"}
                      style={{ overflowWrap: "anywhere" }}
                    >
                      {component.detail !== undefined && (
                        <>
                          <span className="agentplane-system-status-mobile-label">Detail: </span>
                          {component.detail}
                        </>
                      )}
                    </Table.Td>
                    <Table.Td className="agentplane-system-status-checked">
                      <span className="agentplane-system-status-mobile-label">Checked: </span>
                      <TimeAgo value={timestampDate(component.checkedAt)} />
                    </Table.Td>
                  </Table.Tr>
                </Table.Tbody>
              ))}
            </Table>
          </LastSeen>
        )}
      </Stack>
      {components?.map((component) => {
        const store =
          component.journalStore === JournalStore.HISTORY
            ? "history"
            : component.journalStore === JournalStore.SAMPLER
              ? "sampler"
              : undefined;
        return (
          store !== undefined && (
            <ServiceDetails key={component.name} component={component} store={store} journal={journal} />
          )
        );
      })}
      <ServiceDetails store="actions" />
      <ServiceDetails store="dispatcher" />
    </Stack>
  );
}

function ComponentTableHead(): JSX.Element {
  return (
    <Table.Thead>
      <Table.Tr>
        <Table.Th>Component</Table.Th>
        <Table.Th>Status</Table.Th>
        <Table.Th>Detail</Table.Th>
        <Table.Th>Checked</Table.Th>
      </Table.Tr>
    </Table.Thead>
  );
}

function StateBadge({ state }: { state: SystemComponentState }): JSX.Element {
  const ok = state === SystemComponentState.OK;
  // Keep the status readable if its table cell gets narrower than the badge label.
  return (
    <Badge color={ok ? "green" : "red"} miw="max-content">
      {ok ? "ok" : "down"}
    </Badge>
  );
}

/** One service's own storage and migrations, under its name so each table reads as that service's. */
function ServiceDetails({
  component,
  store,
  journal,
}: {
  component?: CheckedComponentStatus;
  store: MigrationsBackend;
  journal?: JournalRead;
}): JSX.Element {
  const heading = useId();
  return (
    <Paper component="section" aria-labelledby={heading} withBorder radius="md" p="md">
      <Stack gap="md">
        <Group gap="xs" wrap="nowrap">
          <Title id={heading} order={2} size="h4">
            {component?.name ?? SERVICE_NAMES[store]}
          </Title>
          {component && <StateBadge state={component.state} />}
        </Group>
        {journal && (store === "history" || store === "sampler") && <JournalStorage store={store} journal={journal} />}
        <Migrations backend={store} />
      </Stack>
    </Paper>
  );
}

// Keep byte totals exact, including beyond Number.MAX_SAFE_INTEGER.
function bytes(n: bigint): string {
  const units = ["B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB"];
  let scale = 1n;
  let unit = 0;
  while (unit + 1 < units.length && n >= scale * 1024n) {
    scale *= 1024n;
    unit++;
  }
  if (unit === 0) return `${n} B`;
  const tenths = (10n * n + scale / 2n) / scale;
  return `${tenths / 10n}.${tenths % 10n} ${units[unit]}`;
}

type JournalRead = { stats: WatchJournalStatsResponse | null; status: StreamStatus };
function useJournalStats(): JournalRead {
  const { value: stats, connection } = useWatchValue(followJournal);
  return { stats, status: useStreamStatus("Journal storage", connection) };
}

function JournalStorage({
  store,
  journal: { stats, status },
}: {
  store: "sampler" | "history";
  journal: JournalRead;
}): JSX.Element {
  const m = stats?.[store];
  const at = m?.measuredAt && timestampDate(m.measuredAt);
  return (
    <Stack gap="xs">
      <Title order={3} size="h6">
        Journal storage
      </Title>
      {stats === null ? (
        <Placeholder waitingFor={status.name} since={status.connection.since} shape="lines" count={1} />
      ) : (
        <LastSeen status={status}>
          {m === undefined || at === undefined ? (
            <Text size="sm" c="dimmed">
              No measurement available
            </Text>
          ) : (
            <Stack gap="xs">
              <Text size="sm">
                {m.sessions.toLocaleString()} sessions · about {m.estimatedBlocks.toLocaleString()} blocks ·{" "}
                <span title={m.diskBytes.toLocaleString() + " bytes"}>{bytes(m.diskBytes)}</span> on disk · Measured{" "}
                <TimeAgo value={at} />
                {Date.now() - at.getTime() > 10 * 60_000 && " (stale)"}
              </Text>
              <Text size="xs" c="dimmed">
                The block count is PostgreSQL&apos;s estimate. Disk size includes TOAST and indexes.
              </Text>
            </Stack>
          )}
        </LastSeen>
      )}
    </Stack>
  );
}

const SERVICE_NAMES: Record<MigrationsBackend, string> = {
  history: "History",
  sampler: "Sampler",
  actions: "Action Service",
  dispatcher: "Session Dispatcher",
};

type MigrationsFollow = (handlers: ValueWatchHandlers<WatchMigrationsResponse>) => () => void;
const followOf =
  (backend: MigrationsBackend): MigrationsFollow =>
  (handlers) =>
    followMigrations(backend, {
      onOpen: handlers.onOpen,
      onFrame: handlers.onValue,
      onConnection: handlers.onConnection,
    });
// One stable follow per service, so a re-render keeps its watch.
const FOLLOWS: Record<MigrationsBackend, MigrationsFollow> = {
  actions: followOf("actions"),
  dispatcher: followOf("dispatcher"),
  history: followOf("history"),
  sampler: followOf("sampler"),
};

/** A service's schema version and background migrations, from that service's own watch. */
function Migrations({ backend }: { backend: MigrationsBackend }): JSX.Element {
  const service = SERVICE_NAMES[backend];
  const { value: migrations, connection } = useWatchValue(FOLLOWS[backend]);
  const status = useStreamStatus(`${service} migrations`, connection);
  return (
    <Stack gap="xs">
      <Title order={3} size="h6">
        Migrations
      </Title>
      {migrations === null ? (
        <Placeholder waitingFor={status.name} since={connection.since} shape="lines" count={2} />
      ) : (
        <LastSeen status={status}>
          <MigrationStatus service={service} status={migrations} />
        </LastSeen>
      )}
    </Stack>
  );
}

const EXECUTOR_UIDS = "session_executor_uids";

function MigrationStatus({ service, status }: { service: string; status: WatchMigrationsResponse }): JSX.Element {
  const { schemaVersion: applied, knownSchemaVersion: known } = status;
  return (
    <Stack gap={4}>
      <Text size="sm">
        Schema version {applied.toLocaleString()}
        {applied > known && `, newer than the ${known.toLocaleString()} this ${service} replica knows`}
        {applied < known && ` of ${known.toLocaleString()}`}
      </Text>
      {status.pause !== undefined && (
        <Text size="sm" c="orange" role="status">
          {pauseText(status.pause)}
        </Text>
      )}
      {status.backgroundMigrations.length === 0 ? (
        <Text size="sm" c="dimmed">
          No background migrations
        </Text>
      ) : (
        <Table horizontalSpacing="xs" aria-label={`${service} background migrations`}>
          <Table.Thead>
            <Table.Tr>
              {["Migration", "State", "Rows updated", "Position"].map((h) => (
                <Table.Th key={h}>{h}</Table.Th>
              ))}
            </Table.Tr>
          </Table.Thead>
          <Table.Tbody>
            {status.backgroundMigrations.map((migration) => (
              <Table.Tr key={migration.name}>
                <Table.Th>{migration.name}</Table.Th>
                <Table.Td>
                  <MigrationState migration={migration} />
                  {migration.unknownToReplica && (
                    <Text size="xs" c="dimmed">
                      Unknown to this replica
                    </Text>
                  )}
                </Table.Td>
                <Table.Td>{migration.rowsDone.toLocaleString()}</Table.Td>
                <Table.Td style={{ overflowWrap: "anywhere" }}>
                  {migration.state.case === "finished" ? null : migration.cursor === undefined ? (
                    "Start of pass"
                  ) : (
                    <Code>{migration.cursor}</Code>
                  )}
                </Table.Td>
              </Table.Tr>
            ))}
          </Table.Tbody>
        </Table>
      )}
      {status.backgroundMigrations.some((job) => job.name === EXECUTOR_UIDS && job.state.case === "finished") && (
        <Text size="xs" c="dimmed">
          Check the retained-data census for remaining legacy executors.
        </Text>
      )}
    </Stack>
  );
}

function pauseText({ reason }: BackgroundPause): string {
  switch (reason.case) {
    case "losingSlots": {
      const names = reason.value.slotNames;
      return `Paused: replication slot${names.length === 1 ? "" : "s"} ${names.join(", ")} ${names.length === 1 ? "is" : "are"} losing WAL`;
    }
    case "retainedWal":
      return `Paused: a replication slot retains ${bytes(reason.value.retainedBytes)} of WAL, over the ${bytes(reason.value.limitBytes)} limit`;
    case undefined:
      return "Paused for a reason this app does not know";
  }
}

function MigrationState({ migration: { name, state, pass } }: { migration: BackgroundMigration }): JSX.Element {
  const passText = pass > 1 && state.case !== "finished" ? `, pass ${pass}` : "";
  switch (state.case) {
    case "waiting":
      return <>Waiting{passText}</>;
    case "running":
      return <>Running{passText}</>;
    case "failing":
      return (
        <Text span size="sm" c="red" style={{ overflowWrap: "anywhere" }}>
          Failing{passText}, retrying: {state.value.error}
        </Text>
      );
    case "finished": {
      const at = state.value.finishedAt;
      const selectedBatch = name === EXECUTOR_UIDS;
      return (
        <>
          {selectedBatch ? "Selected batch finished" : "Finished"}
          {at !== undefined && (
            <>
              {" "}
              <TimeAgo value={timestampDate(at)} />
            </>
          )}
        </>
      );
    }
    case undefined:
      return <>Unknown state{passText}</>;
  }
}
