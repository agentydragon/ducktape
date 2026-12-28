import { clone, create } from "@bufbuild/protobuf";
import { DurationSchema } from "@bufbuild/protobuf/wkt";
import { ago, timestampAgo } from "./clock";
import {
  EGRESS_SIDECAR,
  POD_EXECUTOR,
  POD_RUNTIME,
  ENVIRONMENTS,
  requiredEnvironment,
  environmentNamed,
  runningContainerStatus,
  visualNativeSpec,
} from "../environments/testing/environment_inventory";
import {
  CentralSamplerV1PlacementSchema,
  Harness,
  HarnessState,
  SessionPlacementSchema,
  SetupState,
} from "../../proto/session_pb";
import {
  EnvironmentDescriptorSchema,
  EnvironmentConditionSchema,
  EnvironmentPhase,
  EnvironmentResourceWarning_Reason,
  WatchEnvironmentResourcesResponseSchema,
  ResourceStatus,
  type EnvironmentDescriptor,
  type WatchEnvironmentResourcesResponse,
} from "../../controlplane/environments/api/environment_service_pb";
import { AutosuspendBlockerSchema } from "../../proto/environment_lifecycle_pb";
import { OwnerReferenceSchema } from "../../proto/kubernetes_pb";
import {
  SessionActivitySchema,
  type SessionActivity,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { FeedStatus, type SessionViewEntity } from "../../history_service/api/history_service_pb";
import { type SessionListItem } from "../sessions/inventory";
import { identities } from "./identities";
import { interleavedRows } from "./session_rows";
import { IDLE_SESSION, RUNNING_SESSION, UNNAMED_STOPPED_SESSION } from "./session_ids";
import { requiredSession } from "./session_fixtures";

const VM_APP_CONTAINERS: string[] = ["compute", EGRESS_SIDECAR];
const VM_SIDECARS: string[] = [
  "virtiofs-state",
  "virtiofs-agentplane-environment-runtime-trust",
  "virtiofs-agentplane-environment-runtime-tls",
];

export const RETAINED_IDENTITY_RECORDS: Map<string, string> = new Map([
  ["ready-environment", "environment-policy-identity"],
]);

export type EnvironmentSessionFixtureState = {
  sessionViewRows: (sessionId: string) => SessionViewEntity[];
  mapSession: (session: SessionListItem) => SessionListItem;
};

export function visualResources(environment: EnvironmentDescriptor): WatchEnvironmentResourcesResponse {
  const pod = environment.kubernetesDiagnostics?.pod;
  const environmentUid = environment.uid;
  if (pod?.status?.phase !== "Running") {
    return create(WatchEnvironmentResourcesResponseSchema, { environmentUid, status: ResourceStatus.UNAVAILABLE });
  }
  const sampledAt = timestampAgo(21_000);
  const mib = 1024n * 1024n;
  const gib = 1024n * mib;
  const vm = pod.ownerReferences.some(({ kind }) => kind === "VirtualMachineInstance");
  const container = (label: string, used: bigint, limit?: bigint, low = false) => {
    const id = `container/${label}`;
    return {
      id,
      label,
      sampledAt,
      resource: {
        case: "containerMemory" as const,
        value: { container: label, incarnationUid: pod.uid, workingSetBytes: used, limitBytes: limit },
      },
      warning: low ? { resourceId: id, label, reason: EnvironmentResourceWarning_Reason.LOW_MEMORY } : undefined,
    };
  };
  const backing = (role: "state" | "workspace", availableBytes: bigint, low = false) => {
    const id = `volume/${role}`;
    const label = `${role === "workspace" ? "Workspace" : "State"} backing filesystem`;
    return {
      id,
      label,
      sampledAt,
      resource: {
        case: "backingFilesystem" as const,
        value: {
          pvcUid: `${environmentUid}-${role}-pvc`,
          capacityBytes: 10n * gib,
          availableBytes,
          inodesTotal: 655360n,
          inodesFree: low ? 36840n : 592610n,
        },
      },
      warning: low ? { resourceId: id, label, reason: EnvironmentResourceWarning_Reason.LOW_DISK_SPACE } : undefined,
    };
  };
  return create(WatchEnvironmentResourcesResponseSchema, {
    environmentUid,
    status: ResourceStatus.AVAILABLE,
    readings: vm
      ? [
          container("compute", 6n * gib),
          container(EGRESS_SIDECAR, 36n * mib, 128n * mib),
          ...VM_SIDECARS.map((name) => container(name, 24n * mib)),
          {
            id: "guest/memory",
            label: "Guest RAM",
            sampledAt,
            resource: {
              case: "guestMemory",
              value: {
                runtimeBootId: "visual-guest-boot",
                totalBytes: 8n * gib,
                availableBytes: gib,
              },
            },
            warning: {
              resourceId: "guest/memory",
              label: "Guest RAM",
              reason: EnvironmentResourceWarning_Reason.LOW_MEMORY,
            },
          },
          {
            id: "guest/fs/state/workspaces",
            label: "Guest workspace",
            sampledAt,
            resource: {
              case: "guestFilesystem",
              value: {
                runtimeBootId: "visual-guest-boot",
                mount: "/state/workspaces",
                capacityBytes: 10n * gib,
                availableBytes: 6n * gib,
              },
            },
          },
          backing("state", 7n * gib),
        ]
      : [
          container(POD_RUNTIME, 794n * mib, 4n * gib),
          container(POD_EXECUTOR, 3700n * mib, 4n * gib, true),
          container(EGRESS_SIDECAR, 36n * mib, 128n * mib),
          backing("state", 7n * gib),
          backing("workspace", 700n * mib, true),
        ],
  });
}

export function autosuspendCountdown(state: EnvironmentSessionFixtureState): void {
  const environment = requiredEnvironment("ready-environment");
  environment.configuration!.idleSuspendAfter = create(DurationSchema, { seconds: 900n });
  environment.observedState!.idleSuspendAt = timestampAgo(-12 * 60_000);
  state.sessionViewRows = interleavedRows;
  state.mapSession = (session) =>
    session.metadata.sessionId === IDLE_SESSION
      ? {
          ...session,
          metadata: { ...session.metadata, name: "Idle session awaiting autosuspend" },
          summary: {
            ...session.summary,
            lastModelActivityAt: timestampAgo(13 * 60_000 + 25_000),
            idleSince: timestampAgo(13 * 60_000 + 5_000),
            attached: { ...session.summary.attached!, activeTurnId: "" },
          },
        }
      : session;
}

export function autosuspendBusy(state: EnvironmentSessionFixtureState): void {
  autosuspendCountdown(state);
  const environment = requiredEnvironment("ready-environment");
  // Exercise busy facts taking precedence over a retained idle deadline.
  environment.observedState!.autosuspendBlockers = [
    create(AutosuspendBlockerSchema, { reason: "ActiveTurn", sessionId: RUNNING_SESSION }),
    create(AutosuspendBlockerSchema, { reason: "Setup", sessionId: UNNAMED_STOPPED_SESSION }),
    create(AutosuspendBlockerSchema, { reason: "Admission" }),
  ];
  const countdownSession = state.mapSession;
  state.mapSession = (session) => {
    const mapped = countdownSession(session);
    if (session.metadata.sessionId === IDLE_SESSION)
      return { ...mapped, metadata: { ...mapped.metadata, name: "Idle session sharing a busy Environment" } };
    if (session.metadata.sessionId === RUNNING_SESSION)
      return { ...mapped, metadata: { ...mapped.metadata, name: "Session running a turn" } };
    if (session.metadata.sessionId === UNNAMED_STOPPED_SESSION) {
      return {
        ...mapped,
        metadata: { ...mapped.metadata, name: "Session running setup" },
        summary: { ...mapped.summary, attached: { ...mapped.summary.attached!, setupState: SetupState.RUNNING } },
      };
    }
    return mapped;
  };
}

export async function autosuspendStarting(
  state: EnvironmentSessionFixtureState,
  rememberDispatch: (sessionId?: string) => Promise<void>
): Promise<void> {
  autosuspendCountdown(state);
  const ready = requiredEnvironment("ready-environment");
  ENVIRONMENTS.push(
    Object.assign(clone(EnvironmentDescriptorSchema, ready), {
      name: "starting-environment",
      uid: "0f9c1d2e-0000-4000-8000-000000000077",
      observedState: {
        ...ready.observedState,
        phase: EnvironmentPhase.CREATING,
        idleSuspendAt: undefined,
        autosuspendBlockers: [],
        conditions: [],
      },
      kubernetesDiagnostics: { ...ready.kubernetesDiagnostics, pod: undefined },
    })
  );
  const countdownSession = state.mapSession;
  state.mapSession = (session) => {
    const mapped = countdownSession(session);
    return session.metadata.sessionId === IDLE_SESSION
      ? {
          ...mapped,
          metadata: { ...mapped.metadata, name: "Session waiting for Environment startup" },
          summary: {
            ...mapped.summary,
            environmentName: "starting-environment",
            environmentUid: "0f9c1d2e-0000-4000-8000-000000000077",
            feedStatus: FeedStatus.ENDED,
            attached: {
              ...mapped.summary.attached!,
              spec: visualNativeSpec(Harness.CLAUDE, "starting-environment"),
              harnessState: HarnessState.STOPPED,
            },
          },
        }
      : mapped;
  };
  await rememberDispatch(IDLE_SESSION);
}

export function enableSuspendedEnvironmentWakeOnMessage(): void {
  const environment = requiredEnvironment("suspended-environment");
  environment.configuration!.wakeOnSend = true;
  environment.observedState!.suspendedBy = "Requested";
}

export function asVmEnvironment(name: string): void {
  const environment = environmentNamed(name);
  if (!environment?.kubernetesDiagnostics?.pod) throw new Error(`Environment ${name} has no running Pod fixture`);
  const pod = environment.kubernetesDiagnostics.pod;
  if (pod.status) {
    pod.status.containerStatuses = VM_APP_CONTAINERS.map(runningContainerStatus);
    pod.status.initContainerStatuses = VM_SIDECARS.map(runningContainerStatus);
  }
  environment.kubernetesDiagnostics.pod.ownerReferences = [
    create(OwnerReferenceSchema, {
      apiVersion: "kubevirt.io/v1",
      kind: "VirtualMachineInstance",
      name,
      uid: `${environment.uid}-vmi`,
      controller: true,
    }),
  ];
}

export function setRunningEnvironmentConditions(name: string): void {
  const environment = requiredEnvironment(name);
  const diagnostics = environment.kubernetesDiagnostics;
  if (!diagnostics?.pod?.status) throw new Error("Expected running Pod");
  const conditions = [
    ["Running", "PodRunning", `Pod ${name} is running`, 240],
    ["WorkloadReady", "PodReady", `Pod ${name} is Ready`, 45],
    ["EnvironmentRuntimeConnected", "Connected", "The controller recently observed this incarnation", 45],
    ["Ready", "Connected", "The controller recently observed this incarnation", 45],
  ] as const;
  environment.observedState!.conditions = conditions.map(([type, reason, message, seconds]) =>
    create(EnvironmentConditionSchema, {
      type,
      reason,
      message,
      status: "True",
      lastTransitionTime: timestampAgo(seconds * 1000),
    })
  );
  diagnostics.pod.status.conditions = [
    "PodReadyToStartContainers",
    "Initialized",
    "Ready",
    "ContainersReady",
    "PodScheduled",
  ].map((type, index) => ({
    type,
    status: "True",
    lastTransitionTime: ago([245, 245, 46, 46, 255][index]! * 1000),
  }));
}

export function setEnvironmentPreset(environmentName: string, preset: string): void {
  const environment = environmentNamed(environmentName);
  if (!environment?.configuration) throw new Error(`Environment ${environmentName} has no configuration fixture`);
  environment.configuration.preset = preset;
}

export function bindEnvironmentIdentity(environmentName: string, identityName: string): void {
  const environment = requiredEnvironment(environmentName);
  environment.identityName = identityName;
  environment.identityUid =
    identities.find((item) => item.identity?.name === identityName)?.identity?.uid ?? `identity-${identityName}`;
}

export function centralSamplerOnEnvironment(
  sessionId: string,
  environmentName: string,
  setSessionActivityOverride: (sessionId: string, activity: SessionActivity) => void
): void {
  const session = requiredSession(sessionId);
  const target = requiredEnvironment(environmentName);
  const spec = session.summary.attached?.spec;
  if (!spec) throw new Error(`Session fixture ${sessionId} has no attached Session spec`);
  // New central admissions retain the executor UID without a routing name.
  session.summary.environmentName = undefined;
  session.summary.environmentUid = target.uid;
  spec.placement = create(SessionPlacementSchema, {
    kind: {
      case: "centralSamplerV1",
      value: create(CentralSamplerV1PlacementSchema, {
        executorEnvironmentUid: target.uid,
      }),
    },
  });
  spec.model = "harness-codex-model";
  setSessionActivityOverride(
    sessionId,
    create(SessionActivitySchema, {
      recordedAt: timestampAgo(1_000),
      kind: {
        case: "observed",
        value: {
          sessionId,
          activeTurnId: "turn-visual",
          pendingCommands: 0,
          host: { case: "centralSamplerV1", value: { setup: SetupState.NOT_REQUIRED } },
        },
      },
    })
  );
}
