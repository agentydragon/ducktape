import { Badge, Group, Paper, Progress, Stack, Text, Title } from "@mantine/core";
import { create } from "@bufbuild/protobuf";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { type JSX, useCallback, useEffect, useState } from "react";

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

export function useResourceWarnings(targets: EnvironmentTarget[]): Map<string, EnvironmentResourceWarning[]> {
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
  return new Map(items?.flatMap(({ target, warnings }) => (target?.uid ? [[target.uid, warnings] as const] : [])));
}

function warningPresentation(reason: EnvironmentResourceWarning_Reason) {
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

function Reading({ reading }: { reading: ResourceReading }): JSX.Element {
  const { resource, warning, sampledAt } = reading;
  const Icon =
    resource.case === "containerMemory" || resource.case === "guestMemory" || reading.id === "guest/memory"
      ? IconMemory
      : resource.case === "backingFilesystem" || resource.case === "guestFilesystem"
        ? IconHardDrive
        : null;
  let fraction: number | null = null;
  let value = "No fresh reading";
  if (resource.case === "containerMemory") {
    const { workingSetBytes, limitBytes } = resource.value;
    if (workingSetBytes !== undefined) {
      if (limitBytes !== undefined && limitBytes > 0n) fraction = Number(workingSetBytes) / Number(limitBytes);
      value = `${formatBytes(workingSetBytes)} working set · ${limitBytes ? `${formatBytes(limitBytes)} limit` : "No container limit"}`;
    }
  } else if (resource.case === "guestMemory") {
    const { availableBytes, totalBytes } = resource.value;
    if (totalBytes > 0n) fraction = 1 - Number(availableBytes) / Number(totalBytes);
    value = `${formatBytes(availableBytes)} available / ${formatBytes(totalBytes)}`;
  } else if (resource.case === "backingFilesystem" || resource.case === "guestFilesystem") {
    const { availableBytes, capacityBytes, inodesFree, inodesTotal } = resource.value;
    if (availableBytes !== undefined) {
      if (capacityBytes !== undefined && capacityBytes > 0n)
        fraction = 1 - Number(availableBytes) / Number(capacityBytes);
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

export function SandboxResources({ target, active }: { target: EnvironmentTarget; active: boolean }): JSX.Element {
  const read = useCallback((signal: AbortSignal) => getEnvironmentResources(target, signal), [target]);
  const resources = useResourceRead(active ? target.uid : "", read);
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
