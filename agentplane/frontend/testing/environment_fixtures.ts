import { VM_SIDECARS } from "../environments/testing/environment_status_fixtures";
import { clone, create } from "@bufbuild/protobuf";
import { DurationSchema } from "@bufbuild/protobuf/wkt";
import { ago, timestampAgo } from "./clock";
import {
  EGRESS_SIDECAR,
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
} from "../../controlplane/environments/api/environment_service_pb";
import { AutosuspendBlockerSchema } from "../../proto/environment_lifecycle_pb";
import { OwnerReferenceSchema } from "../../proto/kubernetes_pb";
import {
  SessionActivitySchema,
  type SessionActivity,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { FeedStatus, type SessionViewEntity } from "../../history_service/api/history_service_pb";
import { type SessionListItem } from "../sessions/inventory";
import { identities } from "../identities/testing/identities";
import { interleavedRows } from "../sessions/testing/session_rows";
import { IDLE_SESSION, RUNNING_SESSION, UNNAMED_STOPPED_SESSION } from "../sessions/testing/session_ids";
import { requiredSession } from "../sessions/testing/session_fixtures";

const VM_APP_CONTAINERS: string[] = ["compute", EGRESS_SIDECAR];

export const RETAINED_IDENTITY_RECORDS: Map<string, string> = new Map([
  ["ready-environment", "environment-policy-identity"],
]);

export type EnvironmentSessionFixtureState = {
  sessionViewRows: (sessionId: string) => SessionViewEntity[];
  mapSession: (session: SessionListItem) => SessionListItem;
};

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
