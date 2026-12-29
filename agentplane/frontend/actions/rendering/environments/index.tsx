import { Badge, Stack, Text } from "@mantine/core";
import type { ReactNode } from "react";

import {
  type EnvironmentDescriptor,
  EnvironmentPhaseSchema,
  EnvironmentService,
  KubernetesVolumeStateSchema,
  OperatingModeSchema,
  ReadinessStateSchema,
  ResumeOutcome,
  type Volume,
} from "../../../../controlplane/environments/api/environment_service_pb";
import { VolumePurposeSchema } from "../../../../proto/volume_pb";
import { rpcCall, rpcPresentationGroup, rpcRead } from "../session_action_presentation";
import { getEnvironmentRead, listEnvironmentsRead, listVolumesRead } from "../../schemas/environment_reads";
import { enumLabel } from "../session_widgets";
import { EnvironmentLink } from "../../../references/links";
import { formatBytes } from "../../../ui/format_bytes";
import type { ActionPresentation } from "../presentation";

function Environment({ value }: { value: EnvironmentDescriptor }): ReactNode {
  const state = value.observedState;
  const readiness = state && enumLabel(ReadinessStateSchema, state.readiness?.state ?? 0);
  const phase = state && enumLabel(EnvironmentPhaseSchema, state.phase);
  const mode = state && enumLabel(OperatingModeSchema, state.operatingMode);
  const backend = value.configuration?.spec?.backend.case;
  return (
    <Stack gap={4}>
      <EnvironmentLink uid={value.uid} recordedName={value.name} size="sm" />
      {backend === "kubernetesPod" && <Text size="sm">Pod</Text>}
      {backend === "kubernetesVm" && <Text size="sm">VM</Text>}
      {mode && <Badge variant="light">{mode}</Badge>}
      {readiness ? (
        <Text size="sm">
          {readiness}
          {state.readiness?.detail && ` · ${state.readiness.detail}`}
        </Text>
      ) : (
        phase && <Text size="sm">{phase}</Text>
      )}
    </Stack>
  );
}

function VolumeEntry({ value }: { value: Volume }): ReactNode {
  const backing = value.backing;
  const facts = [
    enumLabel(VolumePurposeSchema, value.purpose),
    value.capacityBytes > 0n && formatBytes(value.capacityBytes),
    backing.case === "kubernetes" && enumLabel(KubernetesVolumeStateSchema, backing.value.state),
    value.deleting && "Deleting",
  ].filter(Boolean);
  return (
    <Stack gap={4}>
      <Text size="sm" fw={600}>
        Volume {value.uid}
      </Text>
      {facts.length > 0 && <Text size="sm">{facts.join(" · ")}</Text>}
      <Text size="sm">
        {value.environmentUid ? `Attached to environment UID ${value.environmentUid}` : "Unattached"}
      </Text>
    </Stack>
  );
}

const resumeLabels: ReadonlyMap<ResumeOutcome, string> = new Map([
  [ResumeOutcome.REQUESTED, "Resume requested"],
  [ResumeOutcome.ALREADY_RUNNING, "Already running"],
  [ResumeOutcome.STATE_CHANGED, "Environment state changed"],
]);

export const environmentsPresentationGroup: readonly [string, ReadonlyMap<string, ActionPresentation>] =
  rpcPresentationGroup(EnvironmentService, [
    rpcRead(listEnvironmentsRead, {
      label: "List environments",
      args: ({ args }) => (
        <Text size="sm">
          Up to {args.limit} environments{args.pageToken ? " · next page" : ""}
        </Text>
      ),
      result: ({ result }) => (
        <Stack gap="sm">
          {result.items.length ? (
            result.items.map((item) => <Environment key={item.uid} value={item} />)
          ) : (
            <Text size="sm">No eligible environments.</Text>
          )}
          {result.nextPageToken && (
            <Text size="sm" c="dimmed">
              More environments available.
            </Text>
          )}
        </Stack>
      ),
    }),
    rpcRead(getEnvironmentRead, {
      label: "Inspect environment",
      args: ({ args }) => <EnvironmentLink uid={args.environmentUid} size="sm" />,
      result: ({ result }) =>
        result.environment ? (
          <Environment value={result.environment} />
        ) : (
          <Text size="sm">No environment returned.</Text>
        ),
    }),
    rpcRead(listVolumesRead, {
      label: "List volumes",
      args: ({ args }) => <Text size="sm">Retained volumes{args.afterUid ? ` · after UID ${args.afterUid}` : ""}</Text>,
      result: ({ result }) => (
        <Stack gap="sm">
          {result.volumes.length ? (
            result.volumes.map((item) => <VolumeEntry key={item.uid} value={item} />)
          ) : (
            <Text size="sm">No retained volumes.</Text>
          )}
          {result.nextAfterUid && (
            <Text size="sm" c="dimmed">
              More volumes available.
            </Text>
          )}
        </Stack>
      ),
    }),
    rpcCall(EnvironmentService.method.resumeEnvironment, {
      label: "Resume environment",
      args: ({ args }) => <EnvironmentLink uid={args.environmentUid} size="sm" />,
      result: ({ result }) => (
        <Stack gap={4}>
          <EnvironmentLink uid={result.environmentUid} size="sm" />
          <Text size="sm">{resumeLabels.get(result.outcome) ?? "Resume outcome unavailable"}</Text>
        </Stack>
      ),
    }),
  ]);
