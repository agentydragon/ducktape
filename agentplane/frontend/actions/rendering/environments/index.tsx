import { Badge, Stack, Text } from "@mantine/core";
import type { ReactNode } from "react";

import {
  type CreateEnvironmentRequest,
  type EnvironmentDescriptor,
  EnvironmentService,
  type KubernetesResources,
  KubernetesVolumeState,
  ReadinessState,
  ResumeOutcome,
  type Volume,
} from "../../../../controlplane/environments/api/environment_service_pb";
import { VolumeLayout } from "../../../../proto/volume_pb";
import { rpcCall, rpcPresentationGroup, rpcRead } from "../session_action_presentation";
import { getEnvironmentRead, getVolumeRead, listEnvironmentsRead, listVolumesRead } from "../../reads/environments";
import { EnvironmentLink, IdentityLink, VolumeLabel } from "../../../references/links";
import { environmentOperatingMode, environmentPhase } from "../../../environments/environment_status";
import { purposeName, volumeNoun } from "../../../environments/volume_purpose";
import { formatBytes } from "../../../ui/format_bytes";
import { durationLabel } from "../../../ui/format_time";
import type { ActionPresentation } from "../presentation";

const readinessLabels: Record<ReadinessState, string | undefined> = {
  [ReadinessState.UNSPECIFIED]: undefined,
  [ReadinessState.READY]: "Ready",
  [ReadinessState.NOT_READY]: "Not ready",
};

function Environment({ value }: { value: EnvironmentDescriptor }): ReactNode {
  const state = value.observedState;
  const readiness = state?.readiness;
  const ready = readiness && readinessLabels[readiness.state];
  const mode = state && environmentOperatingMode(value);
  const backend = value.configuration?.spec?.backend.case;
  return (
    <Stack gap={4}>
      <EnvironmentLink uid={value.uid} recordedName={value.name} size="sm" />
      {backend === "kubernetesPod" && <Text size="sm">Pod</Text>}
      {backend === "kubernetesVm" && <Text size="sm">VM</Text>}
      {mode && <Badge variant="light">{mode}</Badge>}
      {ready ? (
        <Text size="sm">
          {ready}
          {readiness?.detail && `: ${readiness.detail}`}
        </Text>
      ) : (
        state && <Text size="sm">{environmentPhase(value)}</Text>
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

const conjunction = new Intl.ListFormat("en", { type: "conjunction" });
const disjunction = new Intl.ListFormat("en", { type: "disjunction" });

function resourceText({ cpu, memory, ephemeralStorage }: KubernetesResources): string {
  return conjunction.format(
    [`${cpu} CPU`, `${memory} memory`, ephemeralStorage && `${ephemeralStorage} ephemeral storage`].filter(
      (part) => part !== ""
    )
  );
}

const layouts: Record<VolumeLayout, string | undefined> = {
  [VolumeLayout.UNSPECIFIED]: undefined,
  [VolumeLayout.DIRECTORY_TREE]: "a directory tree",
  [VolumeLayout.RAW_DISK_IMAGE]: "a raw disk image",
  [VolumeLayout.BLOCK_FILESYSTEM]: "a filesystem on a block device",
};

function NewEnvironment({ args }: { args: CreateEnvironmentRequest }): ReactNode {
  const backend = args.spec?.backend;
  const workspace = args.spec?.workspace?.source;
  const harnessStore = args.spec?.harnessStoreUid;
  const idle = args.idleSuspendAfter && durationLabel(Number(args.idleSuspendAfter.seconds));
  return (
    <Stack gap={4}>
      <Text size="sm" fw={600}>
        {args.name}
      </Text>
      <Text size="sm">
        {backend?.case === "kubernetesVm" ? "A VM" : "A Pod"} acting as <IdentityLink uid={args.actingIdentityUid} />
        {backend?.case === "kubernetesPod" && backend.value.resources?.requests && (
          <>, requesting {resourceText(backend.value.resources.requests)}</>
        )}
        {backend?.case === "kubernetesPod" && backend.value.resources?.limits && (
          <>, limited to {resourceText(backend.value.resources.limits)}</>
        )}
        .
      </Text>
      {workspace?.case === "volumeUid" && (
        <Text size="sm">
          Its workspace is <VolumeLabel uid={workspace.value} />.
        </Text>
      )}
      {harnessStore && (
        <Text size="sm">
          Its harness store is <VolumeLabel uid={harnessStore} />.
        </Text>
      )}
      <Text size="sm">
        {idle && args.wakeOnSend && `It suspends after ${idle} idle, and a new message resumes it.`}
        {idle && !args.wakeOnSend && `It suspends after ${idle} idle and stays suspended until resumed.`}
        {!idle && args.wakeOnSend && "It never suspends when idle. A new message resumes it after a suspension."}
        {!idle && !args.wakeOnSend && "It never suspends when idle."}
      </Text>
      {args.inboxTags.length > 0 && (
        <Text size="sm">Its Sessions take messages sent to inbox tag {disjunction.format(args.inboxTags)}.</Text>
      )}
    </Stack>
  );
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
      args: ({ args }) => (
        <Text size="sm">
          Details of <VolumeLabel uid={args.uid} />.
        </Text>
      ),
      result: ({ result }) => <VolumeResult volume={result.volume} />,
    }),
    rpcCall(methods.createVolume, {
      label: "Create volume",
      args: ({ args }) => {
        const layout = layouts[args.layout];
        return (
          <Text size="sm">
            Creates a {formatBytes(args.capacityBytes)} {volumeNoun(args.purpose)}
            {layout && `, stored as ${layout},`} in storage pool {args.poolUid}.
          </Text>
        );
      },
      result: ({ result }) => <VolumeResult volume={result.volume} />,
    }),
    rpcCall(methods.deleteVolume, {
      label: "Delete volume",
      args: ({ args }) => (
        <Text size="sm">
          Permanently deletes <VolumeLabel uid={args.uid} /> and its data.
        </Text>
      ),
      result: () => <Text size="sm">Volume deleted.</Text>,
    }),
    rpcCall(methods.createEnvironment, {
      label: "Create environment",
      args: ({ args }) => <NewEnvironment args={args} />,
      result: ({ result }) => (
        <Text size="sm">
          Created <EnvironmentLink uid={result.uid} recordedName={result.name} />.
        </Text>
      ),
    }),
    rpcCall(methods.deleteEnvironment, {
      label: "Delete environment",
      args: ({ args }) => (
        <Text size="sm">
          Begins tearing down <EnvironmentLink uid={args.environmentUid} />. Its retained volumes become available
          afterwards.
        </Text>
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
