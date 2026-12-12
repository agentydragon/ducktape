import { Badge, Group, Paper, Progress, Stack, Table, Text, Title } from "@mantine/core";
import { create } from "@bufbuild/protobuf";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { createContext, type JSX, type ReactNode, useContext, useCallback, useEffect, useState } from "react";

import {
  ResourceStatus,
  EnvironmentResourceWarning_Reason,
  type ResourceReading,
  type EnvironmentResourceWarning,
} from "../../../environments/v1/environment_service_pb";
import { EnvironmentTargetSchema, type EnvironmentTarget } from "../../../proto/identity_pb";
import { getEnvironmentResources, getResourceSummaries } from "./client";
import { IconAlertTriangle, IconHardDrive, IconMemory } from "../ui/icons";
import { TimeAgo } from "../ui/time_ago";

const REFRESH_MS = 30_000;

function useResourceRead<T>(key: string, read: (signal: AbortSignal) => Promise<T>): T | null | undefined {
  const [result, setResult] = useState<{ key: string; value: T | null }>();
  useEffect(() => {
    if (!key) return;
    const controller = new AbortController();
    let timeout: ReturnType<typeof setTimeout>;
    const tick = async (): Promise<void> => {
      const value = await read(controller.signal).catch(() => null);
      if (controller.signal.aborted) return;
      setResult({ key, value });
      timeout = setTimeout(() => void tick(), REFRESH_MS);
    };
    void tick();
    return () => {
      controller.abort();
      clearTimeout(timeout);
    };
  }, [key, read]);
  return key && result?.key === key ? result.value : undefined;
}

const ResourceWarningsContext = createContext<ReadonlyMap<string, EnvironmentResourceWarning[]>>(new Map());

export function useResourceWarnings(): ReadonlyMap<string, EnvironmentResourceWarning[]> {
  return useContext(ResourceWarningsContext);
}

export function ResourceWarningsProvider({
  targets,
  children,
}: {
  targets: EnvironmentTarget[];
  children: ReactNode;
}): JSX.Element {
  const key = JSON.stringify(targets.map(({ namespace, name, uid }) => [namespace, name, uid]));
  const read = useCallback(
    (signal: AbortSignal) => {
      const handles: [string, string, string][] = JSON.parse(key);
      return getResourceSummaries(
        handles.map(([namespace, name, uid]) => create(EnvironmentTargetSchema, { namespace, name, uid })),
        signal
      );
    },
    [key]
  );
  const items = useResourceRead(key === "[]" ? "" : key, read);
  const warnings = new Map(
    items?.flatMap(({ target, warnings }) => (target?.uid ? [[target.uid, warnings] as const] : []))
  );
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
}: {
  warning: EnvironmentResourceWarning;
  scoped?: boolean;
}): JSX.Element {
  const { text, Icon } = warningPresentation(warning.reason);
  return (
    <Badge
      color={warning.critical ? "red" : "orange"}
      title={`${text} · ${warning.label}`}
      leftSection={<Icon size={14} aria-hidden="true" />}
    >
      {text}
      {scoped ? ` · ${warning.label}` : ""}
    </Badge>
  );
}

function formatBytes(bytes: bigint): string {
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
          {Icon && <Icon size={16} aria-hidden="true" />}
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

function useSandboxResources(target: EnvironmentTarget, active: boolean) {
  const read = useCallback((signal: AbortSignal) => getEnvironmentResources(target, signal), [target]);
  return useResourceRead(active ? target.uid : "", read);
}

const percent = new Intl.NumberFormat(undefined, { style: "percent", maximumFractionDigits: 1 });

export function ResourcePreview({
  target,
  warnings,
}: {
  target: EnvironmentTarget;
  warnings: EnvironmentResourceWarning[];
}): JSX.Element | null {
  const resources = useSandboxResources(target, true);
  const readings = resources?.readings ?? [];
  const current =
    resources?.status === ResourceStatus.AVAILABLE
      ? readings.flatMap(({ warning }) => (warning ? [warning] : []))
      : warnings;
  const sorted = [...current].sort((a, b) => Number(b.critical) - Number(a.critical));
  const rows = sorted
    .slice(0, 2)
    .map<{ id: string; label: string; fraction: number | null; reason?: EnvironmentResourceWarning_Reason }>(
      (warning) => {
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
            warning.reason === EnvironmentResourceWarning_Reason.LOW_INODES
              ? `${warning.label} (inodes)`
              : warning.label,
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
    if (workspace && fraction !== null) rows.push({ id: workspace.id, label: workspace.label, fraction });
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
                        size={14}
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

export function SandboxResources({ target, active }: { target: EnvironmentTarget; active: boolean }): JSX.Element {
  const resources = useSandboxResources(target, active);
  return (
    <Paper withBorder p="md">
      <Stack gap="sm">
        <Title order={3} size="h5">
          Resources
        </Title>
        {resources?.status === ResourceStatus.NOT_CONFIGURED ? (
          <Text c="dimmed" size="sm">
            Resource monitoring is not configured.
          </Text>
        ) : resources?.readings.length ? (
          <>
            <Text c="dimmed" size="sm">
              Guest, Kubernetes container, and backing filesystem readings are measured separately.
            </Text>
            {resources.readings.map((reading) => (
              <Reading key={reading.id} reading={reading} />
            ))}
          </>
        ) : (
          <Text c="dimmed" size="sm">
            {resources === undefined ? "Loading resource readings…" : "No fresh resource readings."}
          </Text>
        )}
      </Stack>
    </Paper>
  );
}
