import { Badge, Group, Paper, Progress, Stack, Table, Text, Title } from "@mantine/core";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { createContext, type JSX, type ReactNode, useContext, useCallback, useEffect, useState } from "react";

import {
  ResourceStatus,
  EnvironmentResourceWarning_Reason,
  type EnvironmentResourceSummary,
  type WatchEnvironmentResourcesResponse,
  type ResourceReading,
  type EnvironmentResourceWarning,
} from "../../controlplane/environments/api/environment_service_pb";
import type { EnvironmentRef } from "./client";
import { followConnect } from "../transport/connect";
import { environments } from "../transport/environments_client";
import { streamRegistry, useOptionalStreamStatus } from "../transport/stream_status";
import type { StreamConnection } from "../transport/stream_reader";
import { IconAlertTriangle, IconHardDrive, IconMemory } from "../ui/icons";
import { Placeholder } from "../ui/placeholder";
import { TimeAgo } from "../ui/time_ago";

type WarningObservation = { warning: EnvironmentResourceWarning; stale: boolean };
const ResourceWarningsContext = createContext<ReadonlyMap<string, WarningObservation[]>>(new Map());

export function nextWarnings(
  previous: WarningObservation[],
  item: EnvironmentResourceSummary | undefined
): WarningObservation[] {
  if (item?.status === ResourceStatus.NOT_FOUND || item?.status === ResourceStatus.NOT_CONFIGURED) return [];
  const warnings = item?.status === ResourceStatus.AVAILABLE ? item.warnings : [];
  const sampled = new Set(item?.status === ResourceStatus.AVAILABLE ? item.sampledResourceIds : []);
  for (const warning of warnings) sampled.add(warning.resourceId);
  return [
    ...warnings.map((warning) => ({ warning, stale: false })),
    ...previous
      .filter(({ warning }) => !sampled.has(warning.resourceId))
      .map(({ warning }) => ({ warning, stale: true })),
  ];
}
export function useResourceWarnings(): ReadonlyMap<string, WarningObservation[]> {
  return useContext(ResourceWarningsContext);
}

export function ResourceWarningsProvider({
  targets,
  children,
}: {
  targets: EnvironmentRef[];
  children: ReactNode;
}): JSX.Element {
  const key = JSON.stringify(targets.map((t) => t.uid));
  const [warnings, setWarnings] = useState(new Map<string, WarningObservation[]>());
  const [connection, setConnection] = useState<StreamConnection | null>(null);
  useOptionalStreamStatus("Environment resource summaries", targets.length ? connection : null);
  useEffect(() => {
    const uids: string[] = JSON.parse(key);
    const current = new Set(uids);
    setWarnings((previous) => new Map([...previous].filter(([id]) => current.has(id))));
    const states = new Map<number, StreamConnection>();
    const stops: (() => void)[] = [];
    for (let i = 0; i < uids.length; i += 100) {
      const batch = uids.slice(i, i + 100);
      const update = (items: EnvironmentResourceSummary[]) => {
        const byUid = new Map(items.map((item) => [item.environmentUid, item]));
        setWarnings((previous) => {
          const next = new Map(previous);
          for (const uid of batch) next.set(uid, nextWarnings(previous.get(uid) ?? [], byUid.get(uid)));
          return next;
        });
      };
      stops.push(
        followConnect(
          (options) => environments.watchEnvironmentResourceSummaries({ environmentUids: batch }, options),
          {
            onFrame: ({ items }) => update(items),
            onConnection: (next) => {
              if (next.phase !== "live") update([]);
              states.set(i, next);
              const all = [...states.values()];
              setConnection(
                all.find((c) => c.phase === "reconnecting") ?? all.find((c) => c.phase === "connecting") ?? next
              );
            },
            initialFrameTimeoutMs: 45000,
            idleTimeoutMs: 75000,
          }
        )
      );
    }
    return () => stops.forEach((stop) => stop());
  }, [key]);
  return <ResourceWarningsContext.Provider value={warnings}>{children}</ResourceWarningsContext.Provider>;
}

export function warningPresentation(reason: EnvironmentResourceWarning_Reason): {
  text: string;
  Icon: typeof IconMemory | typeof IconHardDrive;
} {
  switch (reason) {
    case EnvironmentResourceWarning_Reason.LOW_MEMORY:
      return { text: "Low memory", Icon: IconMemory };
    case EnvironmentResourceWarning_Reason.LOW_DISK_SPACE:
      return { text: "Low disk space", Icon: IconHardDrive };
    case EnvironmentResourceWarning_Reason.LOW_INODES:
      return { text: "Low inodes", Icon: IconHardDrive };
    default:
      return { text: "Resource pressure", Icon: IconAlertTriangle };
  }
}

export function ResourceWarningBadge({
  warning,
  scoped = false,
  stale = false,
}: {
  warning: EnvironmentResourceWarning;
  scoped?: boolean;
  stale?: boolean;
}): JSX.Element {
  const { text, Icon } = warningPresentation(warning.reason);
  return (
    <Badge
      color={warning.critical ? "red" : "orange"}
      style={{ opacity: stale ? 0.55 : undefined }}
      title={`${stale ? "Last seen: " : ""}${text} · ${warning.label}`}
      leftSection={<Icon aria-hidden="true" />}
    >
      {stale ? "Last seen: " : ""}
      {text}
      {scoped ? ` · ${warning.label}` : ""}
    </Badge>
  );
}

export function formatBytes(bytes: bigint): string {
  const mib = Number(bytes) / (1024 * 1024);
  if (mib === 0) return "0 B";
  if (mib < 1) return "<1 MiB";
  return mib < 1024 ? `${mib.toFixed(0)} MiB` : `${(mib / 1024).toFixed(1)} GiB`;
}

function usedFraction(used: bigint | undefined, total: bigint | undefined): number | null {
  return used !== undefined && total !== undefined && total > 0n ? Number(used) / Number(total) : null;
}

function usedFractionFromFree(free: bigint | undefined, total: bigint | undefined): number | null {
  return free !== undefined && total !== undefined ? usedFraction(total - free, total) : null;
}

function resourceUsedFraction({ resource }: ResourceReading): number | null {
  switch (resource.case) {
    case "containerMemory":
      return usedFraction(resource.value.workingSetBytes, resource.value.limitBytes);
    case "guestMemory":
      return usedFractionFromFree(resource.value.availableBytes, resource.value.totalBytes);
    case "backingFilesystem":
    case "guestFilesystem":
      return usedFractionFromFree(resource.value.availableBytes, resource.value.capacityBytes);
    default:
      return null;
  }
}

function Reading({ reading }: { reading: ResourceReading }): JSX.Element {
  const { resource, warning, sampledAt } = reading;
  const Icon =
    resource.case === "containerMemory" || resource.case === "guestMemory" || reading.id === "guest/memory"
      ? IconMemory
      : resource.case === "backingFilesystem" || resource.case === "guestFilesystem"
        ? IconHardDrive
        : null;
  const fraction = resourceUsedFraction(reading);
  let value = "No fresh reading";
  if (resource.case === "containerMemory") {
    const { workingSetBytes, limitBytes } = resource.value;
    if (workingSetBytes !== undefined) {
      value = `${formatBytes(workingSetBytes)} working set · ${limitBytes ? `${formatBytes(limitBytes)} limit` : "No container limit"}`;
    }
  } else if (resource.case === "guestMemory") {
    const { availableBytes, totalBytes } = resource.value;
    value = `${formatBytes(availableBytes)} available / ${formatBytes(totalBytes)}`;
  } else if (resource.case === "backingFilesystem" || resource.case === "guestFilesystem") {
    const { availableBytes, capacityBytes, inodesFree, inodesTotal } = resource.value;
    if (availableBytes !== undefined) {
      value = `${formatBytes(availableBytes)} available${capacityBytes ? ` / ${formatBytes(capacityBytes)}` : ""}`;
      if (inodesFree !== undefined && inodesTotal) {
        value += ` · ${inodesFree.toLocaleString()} of ${inodesTotal.toLocaleString()} inodes free`;
      }
    }
  }
  return (
    <Stack gap={4}>
      <Group justify="space-between">
        <Group gap={6} wrap="nowrap">
          {Icon && <Icon aria-hidden="true" />}
          <Text fw={500} size="sm">
            {reading.label}
          </Text>
        </Group>
        {warning && <ResourceWarningBadge warning={warning} />}
      </Group>
      {fraction !== null && (
        <Progress
          value={Math.max(0, Math.min(100, fraction * 100))}
          aria-label={`${reading.label} used`}
          color={warning ? (warning.critical ? "red" : "orange") : undefined}
        />
      )}
      <Text size="sm" c="dimmed">
        {value}
        {sampledAt && (
          <>
            {" "}
            · <TimeAgo value={timestampDate(sampledAt).toISOString()} />
          </>
        )}
      </Text>
    </Stack>
  );
}

function useEnvironmentResources(target: EnvironmentRef, active: boolean) {
  const [connection, setConnection] = useState<StreamConnection>(() => ({
    phase: "connecting",
    since: streamRegistry.now(),
  }));
  const stream = useOptionalStreamStatus("Environment resources", active ? connection : null);
  const [state, setState] = useState<{
    uid: string;
    resources: WatchEnvironmentResourcesResponse | null;
    stale: Set<string>;
  }>();
  const receive = useCallback(
    (value: WatchEnvironmentResourcesResponse | null) => {
      setState((old) => {
        const prior = old?.uid === target.uid ? (old.resources?.readings ?? []) : [];
        const terminal = value?.status === ResourceStatus.NOT_FOUND || value?.status === ResourceStatus.NOT_CONFIGURED;
        const current = value?.readings ?? [];
        const sampled = new Set(current.filter((r) => r.sampledAt).map((r) => r.id));
        const retained = terminal ? [] : prior.filter((r) => r.sampledAt && !sampled.has(r.id));
        const stale = new Set(retained.map((r) => r.id));
        const base = value ?? (old?.uid === target.uid ? old.resources : null);
        return {
          uid: target.uid,
          resources: base
            ? {
                ...base,
                status: value?.status ?? ResourceStatus.UNAVAILABLE,
                readings: [...current.filter((r) => !stale.has(r.id)), ...retained],
              }
            : null,
          stale,
        };
      });
    },
    [target.uid]
  );
  useEffect(() => {
    if (!active || !target.uid) return;
    return followConnect((options) => environments.watchEnvironmentResources({ environmentUid: target.uid }, options), {
      onFrame: (frame) => {
        if (frame.environmentUid !== target.uid)
          throw new Error("EnvironmentService returned mismatched resource readings");
        receive(frame);
      },
      onConnection: (next) => {
        setConnection(next);
        if (next.phase !== "live") receive(null);
      },
      initialFrameTimeoutMs: 45000,
      idleTimeoutMs: 75000,
    });
  }, [active, target.uid, receive]);
  return { observation: state?.uid === target.uid && active ? state : undefined, stream };
}

const percent = new Intl.NumberFormat(undefined, { style: "percent", maximumFractionDigits: 1 });

export function ResourcePreview({
  target,
  warnings,
}: {
  target: EnvironmentRef;
  warnings: WarningObservation[];
}): JSX.Element | null {
  const { observation } = useEnvironmentResources(target, true);
  const resources = observation?.resources;
  const readings = resources?.readings ?? [];
  const known = new Map(warnings.map((entry) => [entry.warning.resourceId, entry]));
  if (resources?.status === ResourceStatus.NOT_FOUND || resources?.status === ResourceStatus.NOT_CONFIGURED)
    known.clear();
  for (const reading of readings) {
    if (!reading.sampledAt) continue;
    if (reading.warning)
      known.set(reading.id, { warning: reading.warning, stale: observation?.stale.has(reading.id) ?? false });
    else if (!observation?.stale.has(reading.id)) known.delete(reading.id);
  }
  const sorted = [...known.values()].sort((a, b) => Number(b.warning.critical) - Number(a.warning.critical));
  const rows = sorted
    .slice(0, 2)
    .map<{ id: string; label: string; fraction: number | null; reason?: EnvironmentResourceWarning_Reason }>(
      ({ warning, stale }) => {
        const reading = readings.find(({ id }) => id === warning.resourceId);
        const resource = reading?.resource;
        const fraction =
          warning.reason === EnvironmentResourceWarning_Reason.LOW_INODES &&
          (resource?.case === "guestFilesystem" || resource?.case === "backingFilesystem")
            ? usedFractionFromFree(resource.value.inodesFree, resource.value.inodesTotal)
            : reading
              ? resourceUsedFraction(reading)
              : null;
        return {
          id: warning.resourceId,
          label:
            (stale ? "Last seen: " : "") +
            (warning.reason === EnvironmentResourceWarning_Reason.LOW_INODES
              ? `${warning.label} (inodes)`
              : warning.label),
          reason: warning.reason,
          fraction,
        };
      }
    );
  if (!rows.length) {
    const workspace =
      readings.find(({ id }) => id === "guest/fs/state/workspaces") ??
      readings.find(({ id }) => id === "volume/workspace");
    const fraction = workspace ? resourceUsedFraction(workspace) : null;
    if (workspace && fraction !== null)
      rows.push({
        id: workspace.id,
        label: (observation?.stale.has(workspace.id) ? "Last seen: " : "") + workspace.label,
        fraction,
      });
    else if (resources === null || resources?.status === ResourceStatus.UNAVAILABLE)
      return (
        <Text size="xs" c="dimmed">
          Resource readings unavailable
        </Text>
      );
    else return null;
  }
  return (
    <>
      <Table aria-label="Resource usage" fz="xs" verticalSpacing={1} horizontalSpacing={0}>
        <Table.Thead>
          <Table.Tr>
            <Table.Th>Resource</Table.Th>
            <Table.Th ta="right">Used</Table.Th>
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {rows.map(({ id, label, fraction, reason }) => {
            const warning = reason === undefined ? null : warningPresentation(reason);
            return (
              <Table.Tr key={id}>
                <Table.Td>
                  <Group gap={4} wrap="nowrap">
                    {warning && (
                      <warning.Icon
                        color="var(--mantine-color-red-6)"
                        style={{ flexShrink: 0 }}
                        role="img"
                        aria-label={warning.text}
                      />
                    )}
                    <Text size="xs" lineClamp={2}>
                      {label}
                    </Text>
                  </Group>
                </Table.Td>
                <Table.Td ta="right" pl="xs" style={{ fontVariantNumeric: "tabular-nums" }}>
                  {fraction === null ? "—" : percent.format(fraction)}
                </Table.Td>
              </Table.Tr>
            );
          })}
        </Table.Tbody>
      </Table>
      {sorted.length > 2 && <Text size="xs">+{sorted.length - 2} more warnings</Text>}
    </>
  );
}

export function EnvironmentResources({ target, active }: { target: EnvironmentRef; active: boolean }): JSX.Element {
  const { observation, stream } = useEnvironmentResources(target, active);
  // `null` until the first frame for this Environment.
  const resources = observation?.resources;
  return (
    <Paper withBorder p="md">
      <Stack gap="sm">
        <Title order={3} size="h5">
          Resources
        </Title>
        {!resources ? (
          stream && <Placeholder waitingFor={stream.name} since={stream.connection.since} shape="lines" count={3} />
        ) : resources.status === ResourceStatus.NOT_CONFIGURED ? (
          <Text c="dimmed" size="sm">
            Resource monitoring is not configured.
          </Text>
        ) : resources.readings.length ? (
          <>
            <Text c="dimmed" size="sm">
              Guest, Kubernetes container, and backing filesystem readings are measured separately.
            </Text>
            {resources.readings.map((reading) => (
              <div key={reading.id} style={{ opacity: observation?.stale.has(reading.id) ? 0.6 : undefined }}>
                {observation?.stale.has(reading.id) && <Text size="xs">Last seen · reading unavailable</Text>}
                <Reading reading={reading} />
              </div>
            ))}
          </>
        ) : (
          <Text c="dimmed" size="sm">
            No fresh resource readings.
          </Text>
        )}
      </Stack>
    </Paper>
  );
}
