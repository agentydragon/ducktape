import { Badge, Box, Code, Group, Paper, Stack, Table, Text, Title } from "@mantine/core";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { type JSX, type ReactNode, useEffect, useId, useState } from "react";

import { displayableError } from "../transport/client";
import { followMigrations, type MigrationsBackend } from "../transport/migrations_client";
import { useStreamStatus } from "../transport/stream_status";
import { useWatchValue, type ValueWatchHandlers } from "../transport/watch_value";
import { getJournalStats, getSystemStatus, type CheckedComponentStatus } from "./system_status_client";
import { JournalStore, SystemComponentState, type GetJournalStatsResponse } from "../../app_service_pb";
import type { BackgroundMigration, BackgroundPause, WatchMigrationsResponse } from "../../../proto/migrations_pb";
import { TimeAgo } from "../ui/time_ago";
import { TopbarTitle } from "../shell/topbar";
import "./system.css";

const REFRESH_SECONDS = 15;

/** Whether each service the app depends on answers a health check, as the app itself sees it. */
export function SystemStatus(): JSX.Element {
  const journal = useJournalStats();
  const [components, setComponents] = useState<CheckedComponentStatus[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    async function refresh(): Promise<void> {
      try {
        const next = await getSystemStatus();
        if (cancelled) return;
        setComponents(next);
        setError(null);
      } catch (reason) {
        if (!cancelled) setError(displayableError(reason));
      }
    }
    void refresh();
    const timer = window.setInterval(() => void refresh(), REFRESH_SECONDS * 1000);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, []);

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
        {error !== null && (
          <Text c="red" size="sm" role="alert">
            Could not read the system status: {error}
          </Text>
        )}
        {components === null ? (
          error === null && (
            <Text c="dimmed" size="sm">
              Checking…
            </Text>
          )
        ) : (
          <Table className="agentplane-system-status-table">
            <Table.Thead>
              <Table.Tr>
                <Table.Th>Component</Table.Th>
                <Table.Th>Status</Table.Th>
                <Table.Th>Detail</Table.Th>
                <Table.Th>Checked</Table.Th>
              </Table.Tr>
            </Table.Thead>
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
    </Stack>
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
  component: CheckedComponentStatus;
  store: "sampler" | "history";
  journal: JournalRead;
}): JSX.Element {
  const heading = useId();
  return (
    <Paper component="section" aria-labelledby={heading} withBorder radius="md" p="md">
      <Stack gap="md">
        <Group gap="xs" wrap="nowrap">
          <Title id={heading} order={2} size="h4">
            {component.name}
          </Title>
          <StateBadge state={component.state} />
        </Group>
        <JournalStorage store={store} journal={journal} />
        <Migrations backend={store} />
      </Stack>
    </Paper>
  );
}

// Keep counts and byte totals exact, including beyond Number.MAX_SAFE_INTEGER.
function bytes(n: bigint | undefined): string {
  if (n === undefined) return "Unknown";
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

type JournalRead = { stats: GetJournalStatsResponse | undefined; error: string | undefined };
function useJournalStats(): JournalRead {
  const [stats, setStats] = useState<GetJournalStatsResponse>();
  const [error, setError] = useState<string>();
  useEffect(() => {
    let cancelled = false;
    let timer: number;
    async function refresh() {
      try {
        const next = await getJournalStats();
        if (!cancelled) {
          setStats(next);
          setError(undefined);
        }
      } catch (reason) {
        if (!cancelled) setError(displayableError(reason));
      } finally {
        if (!cancelled) timer = window.setTimeout(() => void refresh(), 60_000);
      }
    }
    void refresh();
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, []);
  return { stats, error };
}

function JournalStorage({
  store,
  journal: { stats, error },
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
      {error !== undefined && (
        <Text size="sm" c="red" role="alert">
          Could not refresh journal storage: {error}
        </Text>
      )}
      {stats === undefined ? (
        error === undefined && <Text size="sm">Loading journal storage…</Text>
      ) : m === undefined || at === undefined ? (
        <Text size="sm" c="dimmed">
          No measurement available
        </Text>
      ) : (
        <>
          <Text size="sm">
            {m.sessions.toLocaleString()} sessions · Measured <TimeAgo value={at} />
            {Date.now() - at.getTime() > 10 * 60_000 && " (stale)"}
          </Text>
          <Table horizontalSpacing="xs" aria-label={store + " journal storage"}>
            <Table.Thead>
              <Table.Tr>
                {["Format", "Blocks", "Stored", "Uncompressed"].map((h) => (
                  <Table.Th key={h}>{h}</Table.Th>
                ))}
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {(
                [
                  ["APB v1", m.apbBlocks, m.apbBytes, m.apbUncompressedBytes],
                  [
                    "All formats",
                    m.blocks,
                    m.storedBytes,
                    m.apbBlocks === m.blocks && m.apbUncompressedBytes !== undefined
                      ? m.apbUncompressedBytes
                      : undefined,
                  ],
                ] as const
              ).map(([format, count, stored, raw]) => (
                <Table.Tr key={format}>
                  <Table.Th>{format}</Table.Th>
                  <Table.Td>{count.toLocaleString()}</Table.Td>
                  <Table.Td title={stored.toLocaleString() + " bytes"}>{bytes(stored)}</Table.Td>
                  <Table.Td title={raw === undefined ? undefined : raw.toLocaleString() + " bytes"}>
                    {bytes(raw)}
                  </Table.Td>
                </Table.Tr>
              ))}
            </Table.Tbody>
          </Table>
        </>
      )}
    </Stack>
  );
}

const SERVICE_NAMES: Record<MigrationsBackend, string> = { history: "History", sampler: "Sampler" };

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
  history: followOf("history"),
  sampler: followOf("sampler"),
};

/** A service's schema version and background migrations, from that service's own watch. */
function Migrations({ backend }: { backend: MigrationsBackend }): JSX.Element {
  const service = SERVICE_NAMES[backend];
  const { value: status, connection } = useWatchValue(FOLLOWS[backend]);
  useStreamStatus(`${service} migrations`, connection);
  let body: ReactNode;
  if (status === null)
    body =
      connection.phase === "reconnecting" ? (
        <Text size="sm" c="red" role="alert">
          Could not watch migrations: {connection.lastError ?? "the watch ended"}
        </Text>
      ) : (
        <Text size="sm" c="dimmed">
          Waiting for migration status…
        </Text>
      );
  else if (connection.phase === "live") body = <MigrationStatus service={service} status={status} />;
  else
    body = (
      <Box opacity={0.65}>
        <Text size="sm" role="status">
          Last seen migration status. Waiting for an update…
        </Text>
        <MigrationStatus service={service} status={status} />
      </Box>
    );
  return (
    <Stack gap="xs">
      <Title order={3} size="h6">
        Migrations
      </Title>
      {body}
    </Stack>
  );
}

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

function MigrationState({ migration: { state, pass } }: { migration: BackgroundMigration }): JSX.Element {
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
      return at === undefined ? (
        <>Finished</>
      ) : (
        <>
          Finished <TimeAgo value={timestampDate(at)} />
        </>
      );
    }
    case undefined:
      return <>Unknown state{passText}</>;
  }
}
