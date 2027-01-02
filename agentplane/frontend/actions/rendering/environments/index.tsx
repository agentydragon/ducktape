import { Badge, Stack, Text } from "@mantine/core";
import type { ReactNode } from "react";

import {
  type CreateEnvironmentRequest,
  type CreateVolumeRequest,
  type EnvironmentDescriptor,
  EnvironmentService,
  type KubernetesResources,
  KubernetesVolumeState,
  ReadinessState,
  ResumeOutcome,
  type StoragePool,
  type Volume,
} from "../../../../controlplane/environments/api/environment_service_pb";
import { VolumeLayout, VolumePurpose } from "../../../../proto/volume_pb";
import { rpcCall, rpcPresentationGroup, rpcRead } from "../session_action_presentation";
import {
  getEnvironmentByNameRead,
  getEnvironmentIdentityRecordRead,
  getEnvironmentRead,
  getRuntimeDiagnosticsRead,
  getVolumeRead,
  listEnvironmentsRead,
  getStoragePoolRead,
  listStoragePoolsRead,
  listVolumesRead,
} from "../../reads/environments";
import { EnvironmentResultActions } from "../../../environments/environment_menu";
import {
  EnvironmentLink,
  IdentityLink,
  ReferenceSelector,
  SessionLink,
  StoragePoolLink,
  VolumeLabel,
  VolumeLink,
} from "../../../references/links";
import { environmentOperatingMode, environmentPhase } from "../../../environments/environment_status";
import { purposeName, volumeNoun } from "../../../environments/volume_purpose";
import { EnvironmentIcon, StoragePoolIcon } from "../../../ui/icons";
import { formatBytes } from "../../../ui/format_bytes";
import { durationLabel } from "../../../ui/format_time";

function Environment({ value }: { value: EnvironmentDescriptor }): ReactNode {
  const state = value.observedState;
  const readiness = state?.readiness;
  const mode = state && environmentOperatingMode(value);
  const backend = value.configuration?.spec?.backend.case;
  return (
    <EnvironmentResultActions<HTMLDivElement> environment={value}>
      {(trigger) => (
        <Stack {...trigger} gap={4}>
          <EnvironmentLink uid={value.uid} recordedName={value.name} size="sm" />
          {backend === "kubernetesPod" && <Text size="sm">Pod</Text>}
          {backend === "kubernetesVm" && <Text size="sm">VM</Text>}
          {mode && <Badge variant="light">{mode}</Badge>}
          {readiness && readiness.state !== ReadinessState.UNSPECIFIED ? (
            <Text size="sm">
              {ReadinessState[readiness.state]}
              {readiness.detail && `: ${readiness.detail}`}
            </Text>
          ) : (
            state && <Text size="sm">{environmentPhase(value)}</Text>
          )}
        </Stack>
      )}
    </EnvironmentResultActions>
  );
}

// A volume has no name: it reads as its purpose, size and Environment, with its UID beneath.
function VolumeEntry({ value }: { value: Volume }): ReactNode {
  // A bound claim is the normal state, so it goes unsaid.
  const claim =
    value.backing.case === "kubernetes" && value.backing.value.state !== KubernetesVolumeState.BOUND
      ? KubernetesVolumeState[value.backing.value.state]
      : undefined;
  return (
    <Stack gap={2}>
      <Text size="sm">
        {purposeName(value.purpose)}
        {value.capacityBytes > 0n && ` of ${formatBytes(value.capacityBytes)}`}
        {value.identityUid && (
          <>
            , belonging to <IdentityLink uid={value.identityUid} />
          </>
        )}
        {value.environmentUid ? (
          <>
            , attached to <EnvironmentLink uid={value.environmentUid} />.
          </>
        ) : (
          ", not attached."
        )}
        {claim && ` Claim ${claim}.`}
        {value.deleting && " Being deleted."}
      </Text>
      <Text size="xs" c="dimmed">
        <VolumeLink uid={value.uid} purpose={value.purpose} />
      </Text>
    </Stack>
  );
}

const conjunction = new Intl.ListFormat("en", { type: "conjunction" });

function resourceText({ cpu, memory, ephemeralStorage }: KubernetesResources): string {
  return conjunction.format(
    [`${cpu} CPU`, `${memory} memory`, ephemeralStorage && `${ephemeralStorage} ephemeral storage`].filter(
      (part) => part !== ""
    )
  );
}

function NewVolume({ args }: { args: CreateVolumeRequest }): ReactNode {
  return (
    <Text size="sm">
      A {formatBytes(args.capacityBytes)} {volumeNoun(args.purpose)}
      {args.identityUid && (
        <>
          {" "}
          for <IdentityLink uid={args.identityUid} />
        </>
      )}{" "}
      in storage pool {args.poolUid ? <StoragePoolLink uid={args.poolUid} /> : "unspecified"}.
      {args.layout !== VolumeLayout.UNSPECIFIED && ` Layout: ${VolumeLayout[args.layout]}.`}
    </Text>
  );
}

function NewEnvironment({ args }: { args: CreateEnvironmentRequest }): ReactNode {
  const backend = args.spec?.backend;
  const nodeSelector = Object.entries(backend?.case === "kubernetesPod" ? backend.value.nodeSelector : {}).sort(
    ([a], [b]) => a.localeCompare(b)
  );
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
      {nodeSelector.length > 0 && (
        <Text size="sm">
          It runs on a node matching {conjunction.format(nodeSelector.map(([key, value]) => `${key}=${value}`))}.
        </Text>
      )}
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
    </Stack>
  );
}

function VolumeResult({ volume }: { volume: Volume | undefined }): ReactNode {
  return volume ? <VolumeEntry value={volume} /> : <Text size="sm">No volume returned.</Text>;
}

function StoragePoolEntry({ pool }: { pool: StoragePool }): ReactNode {
  const ceiling = pool.spec?.ceilingBytes;
  const backend = pool.spec?.backend;
  return (
    <Stack gap={2}>
      <Text size="sm" fw={600}>
        <StoragePoolLink uid={pool.uid} recordedName={pool.name} />
      </Text>
      {backend?.case === "kubernetes" && <Text size="sm">Storage class {backend.value.storageClass}</Text>}
      <Text size="sm">
        Requested {formatBytes(pool.requestedBytes)}.{" "}
        {ceiling === undefined ? "No ceiling." : `Ceiling ${formatBytes(ceiling)}.`}
      </Text>
    </Stack>
  );
}

const methods = EnvironmentService.method;

export const environmentsPresentationGroup: ReturnType<typeof rpcPresentationGroup> = rpcPresentationGroup(
  EnvironmentService,
  [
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
    rpcRead(getEnvironmentByNameRead, {
      label: "Find Environment by name",
      args: ({ args }) => <ReferenceSelector icon={EnvironmentIcon} name={args.name} size="sm" />,
      result: ({ result }) =>
        result.environment ? (
          <Environment value={result.environment} />
        ) : (
          <Text size="sm">No Environment returned.</Text>
        ),
    }),
    rpcRead(getEnvironmentIdentityRecordRead, {
      label: "Read workload Identity",
      args: ({ args }) => <EnvironmentLink uid={args.environmentUid} size="sm" />,
      result: ({ result }) =>
        result.identity ? (
          <IdentityLink uid={result.identity.uid} recordedName={result.identity.name} size="sm" />
        ) : (
          <Text size="sm">No current workload Identity.</Text>
        ),
    }),
    rpcRead(getRuntimeDiagnosticsRead, {
      label: "Read live Runtime diagnostics",
      args: ({ args }) => <EnvironmentLink uid={args.environmentUid} size="sm" />,
      result: ({ result }) => {
        const status = result.diagnostics?.status;
        if (!status) return <Text size="sm">No Runtime diagnostics returned.</Text>;
        const processes = status.processes;
        return (
          <Stack gap={4}>
            <Text size="sm">Runtime boot ID · {status.environmentRuntimeBootId}</Text>
            <Text size="sm">
              {processes.length === 1 ? "1 harness process" : `${processes.length} harness processes`}
            </Text>
            {[...new Set(processes.flatMap((process) => process.assignedSessionIds))].map((uid) => (
              <SessionLink key={uid} id={uid} size="sm" />
            ))}
          </Stack>
        );
      },
    }),
    rpcRead(getStoragePoolRead, {
      label: "Inspect storage pool",
      args: ({ args }) => <ReferenceSelector icon={StoragePoolIcon} name={args.name} size="sm" />,
      result: ({ result }) =>
        result.pool ? <StoragePoolEntry pool={result.pool} /> : <Text size="sm">No storage pool returned.</Text>,
    }),
    rpcRead(listStoragePoolsRead, {
      label: "List storage pools",
      result: ({ result }) => (
        <Stack gap="sm">
          {result.pools.length ? (
            result.pools.map((pool) => <StoragePoolEntry key={pool.uid} pool={pool} />)
          ) : (
            <Text size="sm">No storage pools.</Text>
          )}
          {result.nextAfterUid && (
            <Text size="sm" c="dimmed">
              More storage pools available.
            </Text>
          )}
        </Stack>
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
      compactDecision: ({ uid, identityUid, poolUid, capacityBytes, purpose, layout }) =>
        !!uid &&
        !!identityUid &&
        !!poolUid &&
        capacityBytes > 0n &&
        (purpose === VolumePurpose.WORKSPACE || purpose === VolumePurpose.HARNESS_STORE) &&
        layout !== VolumeLayout.UNSPECIFIED &&
        VolumeLayout[layout] !== undefined,
      args: ({ args }) => <NewVolume args={args} />,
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
          <Text size="sm">{ResumeOutcome[result.outcome]}</Text>
        </Stack>
      ),
    }),
  ]
);
