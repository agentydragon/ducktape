import { Badge, Stack, Text } from "@mantine/core";
import type { ReactNode } from "react";

import {
  type EnvironmentDescriptor,
  EnvironmentPhaseSchema,
  EnvironmentService,
  type KubernetesResources,
  KubernetesVolumeState,
  OperatingModeSchema,
  ReadinessStateSchema,
  ResumeOutcome,
  type Volume,
} from "../../../../controlplane/environments/api/environment_service_pb";
import { VolumeLayoutSchema, VolumePurposeSchema } from "../../../../proto/volume_pb";
import { rpcCall, rpcPresentationGroup, rpcRead } from "../session_action_presentation";
import {
  getEnvironmentRead,
  getVolumeRead,
  listEnvironmentsRead,
  listVolumesRead,
} from "../../schemas/environment_reads";
import { enumLabel } from "../session_widgets";
import { EnvironmentLink } from "../../../references/links";
import { purposeName } from "../../../environments/volume_purpose";
import { formatBytes } from "../../../ui/format_bytes";
import { durationLabel } from "../../../ui/format_time";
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

// A bound claim is the normal state, so it goes unsaid.
const claimStates: Record<KubernetesVolumeState, string | undefined> = {
  [KubernetesVolumeState.UNSPECIFIED]: "Its claim state is unknown.",
  [KubernetesVolumeState.UNKNOWN]: "Its claim state is unknown.",
  [KubernetesVolumeState.PROVISIONING]: "Its claim is being provisioned.",
  [KubernetesVolumeState.MISSING]: "Its claim is missing.",
  [KubernetesVolumeState.REPLACED]: "Its claim was replaced.",
  [KubernetesVolumeState.TERMINATING]: "Its claim is terminating.",
  [KubernetesVolumeState.PENDING]: "Its claim is pending.",
  [KubernetesVolumeState.BOUND]: undefined,
  [KubernetesVolumeState.LOST]: "Its claim lost its volume.",
};

// A volume has no name: it reads as its purpose, size and Environment, with its UID beneath.
function VolumeEntry({ value }: { value: Volume }): ReactNode {
  const claim = value.backing.case === "kubernetes" ? claimStates[value.backing.value.state] : undefined;
  return (
    <Stack gap={2}>
      <Text size="sm">
        {purposeName(value.purpose)}
        {value.capacityBytes > 0n && ` of ${formatBytes(value.capacityBytes)}`}
        {value.environmentUid ? (
          <>
            , attached to <EnvironmentLink uid={value.environmentUid} />.
          </>
        ) : (
          ", not attached."
        )}
        {claim && ` ${claim}`}
        {value.deleting && " Being deleted."}
      </Text>
      <Text size="xs" c="dimmed">
        {value.uid}
      </Text>
    </Stack>
  );
}

function resourceText({ cpu, memory, ephemeralStorage }: KubernetesResources): string {
  return `${cpu} CPU, ${memory} memory${ephemeralStorage ? `, ${ephemeralStorage} ephemeral storage` : ""}`;
}

function VolumeResult({ volume }: { volume: Volume | undefined }): ReactNode {
  return volume ? <VolumeEntry value={volume} /> : <Text size="sm">No volume returned.</Text>;
}

const methods = EnvironmentService.method;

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
      args: () => <Text size="sm">All retained volumes</Text>,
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
    rpcRead(getVolumeRead, {
      label: "Inspect volume",
      args: ({ args }) => <Text size="sm">Volume {args.uid}</Text>,
      result: ({ result }) => <VolumeResult volume={result.volume} />,
    }),
    rpcCall(methods.createVolume, {
      label: "Create volume",
      args: ({ args }) => (
        <Stack gap={4}>
          <Text size="sm" fw={600}>
            {[
              formatBytes(args.capacityBytes),
              enumLabel(VolumePurposeSchema, args.purpose),
              enumLabel(VolumeLayoutSchema, args.layout),
            ]
              .filter(Boolean)
              .join(" · ")}
          </Text>
          <Text size="sm">Volume UID {args.uid}</Text>
          <Text size="sm">Storage pool UID {args.poolUid}</Text>
        </Stack>
      ),
      result: ({ result }) => <VolumeResult volume={result.volume} />,
    }),
    rpcCall(methods.deleteVolume, {
      label: "Delete volume",
      args: ({ args }) => (
        <Stack gap={4}>
          <Text size="sm" fw={600}>
            Volume {args.uid}
          </Text>
          <Text size="sm">Permanently deletes the volume and its data.</Text>
        </Stack>
      ),
      result: () => <Text size="sm">Volume deleted.</Text>,
    }),
    rpcCall(methods.createEnvironment, {
      label: "Create environment",
      args: ({ args }) => {
        const backend = args.spec?.backend;
        const resources = backend?.case === "kubernetesPod" ? backend.value.resources : undefined;
        const workspace = args.spec?.workspace?.source;
        return (
          <Stack gap={4}>
            <Text size="sm" fw={600}>
              {args.name}
            </Text>
            {backend?.case === "kubernetesVm" && <Text size="sm">VM</Text>}
            {backend?.case === "kubernetesPod" && (
              <Text size="sm">
                Pod
                {resources?.requests && ` · requests ${resourceText(resources.requests)}`}
                {resources?.limits && ` · limits ${resourceText(resources.limits)}`}
              </Text>
            )}
            <Text size="sm">Acting Identity UID {args.actingIdentityUid}</Text>
            {workspace?.case === "volumeUid" && <Text size="sm">Workspace volume {workspace.value}</Text>}
            {args.spec?.harnessStoreUid && <Text size="sm">Harness store volume {args.spec.harnessStoreUid}</Text>}
            <Text size="sm">
              {args.idleSuspendAfter
                ? `Suspends after ${durationLabel(Number(args.idleSuspendAfter.seconds))} idle`
                : "Never suspends when idle"}
              {args.wakeOnSend && " · wakes on new messages"}
            </Text>
            {args.inboxTags.length > 0 && <Text size="sm">Inbox tags {args.inboxTags.join(", ")}</Text>}
          </Stack>
        );
      },
      result: ({ result }) => <EnvironmentLink uid={result.uid} recordedName={result.name} size="sm" />,
    }),
    rpcCall(methods.deleteEnvironment, {
      label: "Delete environment",
      args: ({ args }) => (
        <Stack gap={4}>
          <EnvironmentLink uid={args.environmentUid} size="sm" />
          <Text size="sm">Begins teardown. Its retained volumes become available afterwards.</Text>
        </Stack>
      ),
      result: () => <Text size="sm">Teardown started.</Text>,
    }),
    rpcCall(methods.resumeEnvironment, {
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
