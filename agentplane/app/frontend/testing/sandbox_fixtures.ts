import { clone, create } from "@bufbuild/protobuf";
import { DurationSchema } from "@bufbuild/protobuf/wkt";
import { ago, timestampAgo } from "./clock";
import {
  EGRESS_SIDECAR,
  POD_EXECUTOR,
  POD_RUNTIME,
  SANDBOXES,
  runningContainerStatus,
  visualNativeSpec,
} from "./sandbox_inventory";
import {
  CentralSamplerV1PlacementSchema,
  Harness,
  HarnessState,
  SessionPlacementSchema,
  SetupState,
} from "../../../proto/session_pb";
import {
  EnvironmentDescriptorSchema,
  EnvironmentPhase,
  EnvironmentResourceWarning_Reason,
  GetEnvironmentResourcesResponseSchema,
  ResourceStatus,
  type EnvironmentDescriptor,
  type GetEnvironmentResourcesResponse,
} from "../../../environments/v1/environment_service_pb";
import { AutosuspendBlockerSchema } from "../../../proto/environment_lifecycle_pb";
import { ServiceAccountIdentitySchema } from "../../../proto/identity_pb";
import { OwnerReferenceSchema } from "../../../proto/kubernetes_pb";
import {
  SessionActivitySchema,
  type SessionActivity,
} from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { FeedStatus } from "../../../history_service/api/history/history_service_pb";
import type { ThreadView } from "../sessions/client";
import { identities } from "./identities";
import { interleavedRows } from "./thread_rows";
import { IDLE_THREAD, RUNNING_THREAD, UNNAMED_STOPPED_THREAD } from "./thread_ids";
import { THREADS_WITH_SANDBOXES } from "./threads";

export const VM_APP_CONTAINERS: string[] = ["compute", EGRESS_SIDECAR];
export const VM_SIDECARS: string[] = [
  "virtiofs-state",
  "virtiofs-agentplane-environment-runtime-trust",
  "virtiofs-agentplane-environment-runtime-tls",
];

export const RETAINED_IDENTITY_RECORDS: Map<string, string> = new Map([["ready-sandbox", "sandbox-policy-identity"]]);

export type SandboxThreadFixtureState = {
  threadEntityRows: (threadId: string) => Record<string, unknown>[];
  mapThread: (thread: ThreadView) => ThreadView;
};

export function visualResources(sandbox: EnvironmentDescriptor): GetEnvironmentResourcesResponse {
  const pod = sandbox.kubernetesDiagnostics?.pod;
  const environmentUid = sandbox.uid;
  if (pod?.status?.phase !== "Running") {
    return create(GetEnvironmentResourcesResponseSchema, { environmentUid, status: ResourceStatus.UNAVAILABLE });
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
  return create(GetEnvironmentResourcesResponseSchema, {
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

export function autosuspendCountdown(state: SandboxThreadFixtureState): void {
  const sandbox = SANDBOXES.find((candidate) => candidate.name === "ready-sandbox");
  if (!sandbox) throw new Error("Missing ready Sandbox fixture");
  sandbox.configuration!.idleSuspendAfter = create(DurationSchema, { seconds: 900n });
  sandbox.observedState!.idleSuspendAt = timestampAgo(-12 * 60_000);
  state.threadEntityRows = interleavedRows;
  state.mapThread = (thread) =>
    thread.metadata.threadId === IDLE_THREAD
      ? {
          ...thread,
          metadata: { ...thread.metadata, name: "Idle thread awaiting autosuspend" },
          summary: {
            ...thread.summary,
            lastModelActivityAt: timestampAgo(13 * 60_000 + 25_000),
            idleSince: timestampAgo(13 * 60_000 + 5_000),
            attached: { ...thread.summary.attached!, activeTurnId: "" },
          },
        }
      : thread;
}

export function autosuspendBusy(state: SandboxThreadFixtureState): void {
  autosuspendCountdown(state);
  const sandbox = SANDBOXES.find((candidate) => candidate.name === "ready-sandbox");
  if (!sandbox) throw new Error("Missing ready Sandbox fixture");
  // Exercise busy facts taking precedence over a retained idle deadline.
  sandbox.observedState!.autosuspendBlockers = [
    create(AutosuspendBlockerSchema, { reason: "ActiveTurn", sessionId: RUNNING_THREAD }),
    create(AutosuspendBlockerSchema, { reason: "Setup", sessionId: UNNAMED_STOPPED_THREAD }),
    create(AutosuspendBlockerSchema, { reason: "Bootstrap" }),
  ];
  const countdownThread = state.mapThread;
  state.mapThread = (thread) => {
    const mapped = countdownThread(thread);
    if (thread.metadata.threadId === IDLE_THREAD)
      return { ...mapped, metadata: { ...mapped.metadata, name: "Idle thread sharing a busy Sandbox" } };
    if (thread.metadata.threadId === RUNNING_THREAD)
      return { ...mapped, metadata: { ...mapped.metadata, name: "Session running a turn" } };
    if (thread.metadata.threadId === UNNAMED_STOPPED_THREAD) {
      return {
        ...mapped,
        metadata: { ...mapped.metadata, name: "Session running setup" },
        summary: { ...mapped.summary, attached: { ...mapped.summary.attached!, setupState: SetupState.RUNNING } },
      };
    }
    return mapped;
  };
}

export function autosuspendStarting(
  state: SandboxThreadFixtureState,
  rememberDispatch: (threadId?: string) => void
): void {
  autosuspendCountdown(state);
  const ready = SANDBOXES.find((candidate) => candidate.name === "ready-sandbox");
  if (!ready) throw new Error("Missing ready Sandbox fixture");
  SANDBOXES.push(
    Object.assign(clone(EnvironmentDescriptorSchema, ready), {
      name: "starting-sandbox",
      uid: "0f9c1d2e-0000-4000-8000-000000000077",
      executionAccount: create(ServiceAccountIdentitySchema, {
        account: { namespace: "agentplane-visual", name: "starting-sandbox" },
        uid: "starting-account",
      }),
      observedState: {
        ...ready.observedState,
        phase: EnvironmentPhase.CREATING,
        idleSuspendAt: undefined,
        autosuspendBlockers: [],
      },
      kubernetesDiagnostics: { ...ready.kubernetesDiagnostics, pod: undefined, recordStatus: {} },
    })
  );
  const countdownThread = state.mapThread;
  state.mapThread = (thread) => {
    const mapped = countdownThread(thread);
    return thread.metadata.threadId === IDLE_THREAD
      ? {
          ...mapped,
          metadata: { ...mapped.metadata, name: "Thread waiting for Sandbox startup" },
          summary: {
            ...mapped.summary,
            environmentName: "starting-sandbox",
            environmentUid: "0f9c1d2e-0000-4000-8000-000000000077",
            feedStatus: FeedStatus.ENDED,
            attached: {
              ...mapped.summary.attached!,
              spec: visualNativeSpec(Harness.CLAUDE, "starting-sandbox"),
              harnessState: HarnessState.STOPPED,
            },
          },
        }
      : mapped;
  };
  rememberDispatch(IDLE_THREAD);
}

export function enableSuspendedSandboxWakeOnMessage(): void {
  const sandbox = SANDBOXES.find((candidate) => candidate.name === "suspended-sandbox");
  if (!sandbox) throw new Error("Missing suspended Sandbox fixture");
  sandbox.configuration!.wakeOnSend = true;
  sandbox.observedState!.suspendedBy = "Requested";
}

export function asVmSandbox(name: string): void {
  const sandbox = SANDBOXES.find((candidate) => candidate.name === name);
  if (!sandbox?.kubernetesDiagnostics?.pod) throw new Error(`Sandbox ${name} has no running Pod fixture`);
  const pod = sandbox.kubernetesDiagnostics.pod;
  if (pod.status) {
    pod.status.containerStatuses = VM_APP_CONTAINERS.map(runningContainerStatus);
    pod.status.initContainerStatuses = VM_SIDECARS.map(runningContainerStatus);
  }
  sandbox.kubernetesDiagnostics.pod.ownerReferences = [
    create(OwnerReferenceSchema, {
      apiVersion: "kubevirt.io/v1",
      kind: "VirtualMachineInstance",
      name,
      uid: `${sandbox.uid}-vmi`,
      controller: true,
    }),
  ];
}

export function setRunningSandboxConditions(name: string): void {
  const diagnostics = SANDBOXES.find((sandbox) => sandbox.name === name)?.kubernetesDiagnostics;
  if (!diagnostics?.pod?.status) throw new Error("Expected running Pod");
  const conditions = [
    ["Running", "PodRunning", `Pod ${name} is running`, 240],
    ["WorkloadReady", "PodReady", `Pod ${name} is Ready`, 45],
    ["EnvironmentRuntimeConnected", "Connected", "The controller recently observed this incarnation", 45],
    ["Bootstrapped", "BootstrapSucceeded", "The bootstrap ran to success", 242],
    ["Ready", "Connected", "The controller recently observed this incarnation", 45],
  ] as const;
  diagnostics.recordStatus = {
    conditions: conditions.map(([type, reason, message, seconds]) => ({
      type,
      reason,
      message,
      status: "True",
      lastTransitionTime: ago(seconds * 1000),
    })),
  };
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

export function setSandboxPreset(sandboxName: string, preset: string): void {
  const sandbox = SANDBOXES.find((candidate) => candidate.name === sandboxName);
  if (!sandbox?.configuration) throw new Error(`Sandbox ${sandboxName} has no configuration fixture`);
  sandbox.configuration.preset = preset;
}

export function bindSandboxIdentity(sandboxName: string, identityName: string): void {
  const sandbox = SANDBOXES.find((candidate) => candidate.name === sandboxName);
  if (!sandbox) throw new Error(`Missing Sandbox fixture ${sandboxName}`);
  sandbox.identityName = identityName;
  sandbox.identityUid =
    identities.find((item) => item.identity?.name === identityName)?.identity?.uid ?? `identity-${identityName}`;
}

export function centralSamplerOnSandbox(
  threadId: string,
  sandboxName: string,
  setSessionActivityOverride: (threadId: string, activity: SessionActivity) => void
): void {
  const thread = THREADS_WITH_SANDBOXES.find((candidate) => candidate.metadata.threadId === threadId);
  if (!thread) throw new Error(`Missing thread fixture ${threadId}`);
  const target = SANDBOXES.find((candidate) => candidate.name === sandboxName);
  if (!target) throw new Error(`Missing Sandbox fixture ${sandboxName}`);
  const spec = thread.summary.attached?.spec;
  if (!spec) throw new Error(`Thread fixture ${threadId} has no attached Session spec`);
  thread.summary.environmentName = target.name;
  thread.summary.environmentUid = target.uid;
  spec.placement = create(SessionPlacementSchema, {
    kind: {
      case: "centralSamplerV1",
      value: create(CentralSamplerV1PlacementSchema, {
        executorEnvironment: { name: target.name, uid: target.uid },
      }),
    },
  });
  spec.model = "harness-codex-model";
  setSessionActivityOverride(
    threadId,
    create(SessionActivitySchema, {
      recordedAt: timestampAgo(1_000),
      kind: {
        case: "observed",
        value: {
          sessionId: threadId,
          activeTurnId: "turn-visual",
          pendingCommands: 0,
          host: { case: "centralSamplerV1", value: { setup: SetupState.NOT_REQUIRED } },
        },
      },
    })
  );
}
