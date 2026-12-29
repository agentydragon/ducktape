/** Presentation of controller observations and raw Kubernetes Pod status. */
import { durationMs } from "@bufbuild/protobuf/wkt";
import type { OwnerReference } from "../../proto/kubernetes_pb";
import {
  EnvironmentPhase,
  OperatingMode,
  ReadinessState,
  type EnvironmentDescriptor,
} from "../../controlplane/environments/api/environment_service_pb";

import { durationLabel } from "../ui/format_time";
import type { EnvironmentStatusKind } from "../ui/status_mark";

type RawObject = Record<string, unknown>;

/** The controller's lifecycle phase, normalized without deriving it from the requested operating mode. */
export function environmentPhase(environment: EnvironmentDescriptor): string {
  switch (environment.observedState?.phase) {
    case EnvironmentPhase.UNSPECIFIED:
      return "Unspecified";
    case EnvironmentPhase.CREATING:
      return "Creating";
    case EnvironmentPhase.RUNNING:
      return "Running";
    case EnvironmentPhase.SUSPENDING:
      return "Suspending";
    case EnvironmentPhase.SUSPENDED:
      return "Suspended";
    case EnvironmentPhase.QUIESCING:
      return "Quiescing";
    case EnvironmentPhase.TEARING_DOWN:
      return "Tearing down";
    default:
      return "Unspecified";
  }
}

export function environmentOperatingMode(environment: EnvironmentDescriptor): string | null {
  switch (environment.observedState?.operatingMode) {
    case OperatingMode.RUNNING:
      return "Running";
    case OperatingMode.SUSPENDED:
      return "Suspended";
    default:
      return null;
  }
}

/** Converts a present protobuf Duration to seconds while keeping absent and zero durations distinct. */
export function environmentIdleSuspendAfterSeconds(environment: EnvironmentDescriptor): number | null {
  const duration = environment.configuration?.idleSuspendAfter;
  return duration === undefined ? null : durationMs(duration) / 1000;
}

export interface ConditionRow {
  type: string;
  status: string;
  reason: string | null;
  message: string | null;
  lastTransitionTime: string | null;
  lastProbeTime: string | null;
  observedGeneration: number | string | null;
}

export interface ContainerStatus {
  name: string;
  role: "init" | "container" | "ephemeral";
  state: string;
  reason: string | null;
  message: string | null;
  startedAt: string | null;
  finishedAt: string | null;
  exitCode: number | null;
  ready: boolean;
  restartCount: number;
}

export function rawObject(value: unknown): RawObject | null {
  return value !== null && typeof value === "object" && !Array.isArray(value) ? (value as RawObject) : null;
}

export function rawString(value: unknown): string | null {
  return typeof value === "string" && value.length > 0 ? value : null;
}

function rawNumber(value: unknown): number | null {
  return typeof value === "number" && Number.isFinite(value) ? value : null;
}

export function rawConditions(status: RawObject | null | undefined): ConditionRow[] {
  const values = status?.conditions;
  if (!Array.isArray(values)) return [];
  return values.flatMap((value) => {
    const row = rawObject(value);
    const type = rawString(row?.type);
    if (!row || !type) return [];
    return [
      {
        type,
        status: rawString(row.status) ?? "Unknown",
        reason: rawString(row.reason),
        message: rawString(row.message),
        lastTransitionTime: rawString(row.lastTransitionTime),
        lastProbeTime: rawString(row.lastProbeTime),
        observedGeneration: rawNumber(row.observedGeneration),
      },
    ];
  });
}

export function podPhase(environment: EnvironmentDescriptor): string | null {
  return rawString(rawObject(environment.kubernetesDiagnostics?.pod?.status)?.phase);
}

export function podIp(environment: EnvironmentDescriptor): string | null {
  return rawString(rawObject(environment.kubernetesDiagnostics?.pod?.status)?.podIP);
}

/** The KubeVirt VirtualMachineInstance that owns the current incarnation's launcher Pod, if it is VM-backed. */
export function launcherVmi(environment: EnvironmentDescriptor | null): OwnerReference | undefined {
  return environment?.kubernetesDiagnostics?.pod?.ownerReferences.find(
    (owner) =>
      owner.controller && owner.kind === "VirtualMachineInstance" && owner.apiVersion.startsWith("kubevirt.io/")
  );
}

/** Whether the current Environment incarnation is the VMI-backed Pod whose serial console is available. */
export function hasVmConsole(environment: EnvironmentDescriptor | null): boolean {
  return launcherVmi(environment) !== undefined;
}

export function environmentReady(environment: EnvironmentDescriptor | null | undefined): boolean {
  return (
    environment?.observedState?.operatingMode === OperatingMode.RUNNING &&
    environment.observedState?.readiness?.state === ReadinessState.READY
  );
}

export function environmentSuspended(environment: EnvironmentDescriptor | null | undefined): boolean {
  return (
    environment !== null &&
    environment !== undefined &&
    environmentPhase(environment) === "Suspended" &&
    environmentOperatingMode(environment) === "Suspended"
  );
}

export function environmentStarting(environment: EnvironmentDescriptor): boolean {
  return (
    environmentOperatingMode(environment) === "Running" &&
    ["Creating", "Running"].includes(environmentPhase(environment)) &&
    environmentSummary(environment).kind === "pending"
  );
}

/** Why an Environment is suspended, as the views word it; null while it runs and until the controller reports. */
export function suspensionReason(environment: EnvironmentDescriptor): "idle" | "on request" | null {
  const suspendedBy = environment.observedState?.suspendedBy;
  switch (suspendedBy) {
    case "Idle":
      return "idle";
    case "Requested":
      return "on request";
    default:
      return null;
  }
}

export function environmentSummary(environment: EnvironmentDescriptor): { label: string; kind: EnvironmentStatusKind } {
  const phase = environmentPhase(environment);
  const pod = environment.kubernetesDiagnostics?.pod;
  const reason = suspensionReason(environment);
  const withReason = (label: string): string => (reason === null ? label : `${label} (${reason})`);
  if (phase === "Unspecified") return { label: "Status unknown", kind: "pending" };
  if (phase === "Tearing down") return { label: "Deleting", kind: "gone" };
  if (phase === "Quiescing") return { label: "Quiescing", kind: "pending" };
  if (phase === "Suspending") return { label: withReason("Suspending"), kind: "pending" };
  if (phase === "Suspended") return { label: withReason("Suspended"), kind: "suspended" };
  if (!pod) return { label: "Not started", kind: "pending" };
  if (pod.deleting) return { label: "Shutting down", kind: "gone" };
  if (environmentReady(environment)) return { label: "Ready", kind: "ready" };
  const currentPodPhase = podPhase(environment);
  if (currentPodPhase === "Failed") return { label: "Failed", kind: "failed" };
  if (currentPodPhase === "Succeeded") return { label: "Exited", kind: "gone" };
  return {
    label: currentPodPhase === "Running" ? "Not ready" : currentPodPhase ? "Starting" : "Status unknown",
    kind: "pending",
  };
}

function containerState(
  value: RawObject
): Pick<ContainerStatus, "state" | "reason" | "message" | "startedAt" | "finishedAt" | "exitCode"> {
  const state = rawObject(value.state);
  for (const kind of ["running", "waiting", "terminated"] as const) {
    const details = rawObject(state?.[kind]);
    if (details)
      return {
        state: kind,
        reason: rawString(details.reason),
        message: rawString(details.message),
        startedAt: rawString(details.startedAt),
        finishedAt: rawString(details.finishedAt),
        exitCode: rawNumber(details.exitCode),
      };
  }
  return { state: "unknown", reason: null, message: null, startedAt: null, finishedAt: null, exitCode: null };
}

export function containerStatuses(status: RawObject | null | undefined): ContainerStatus[] {
  return (
    [
      ["initContainerStatuses", "init"],
      ["containerStatuses", "container"],
      ["ephemeralContainerStatuses", "ephemeral"],
    ] as const
  ).flatMap(([key, role]) => {
    const values = status?.[key];
    if (!Array.isArray(values)) return [];
    return values.flatMap((value) => {
      const row = rawObject(value);
      const name = rawString(row?.name);
      if (!row || !name) return [];
      return [
        {
          name,
          role,
          ...containerState(row),
          ready: row.ready === true,
          restartCount: rawNumber(row.restartCount) ?? 0,
        },
      ];
    });
  });
}

/** One supporting line for the lifecycle headline. Raw condition tables belong in Status. */
export function environmentPreviewDetail(environment: EnvironmentDescriptor): string | null {
  if (environmentSuspended(environment) || environmentPhase(environment) === "Suspending") {
    const seconds = environmentIdleSuspendAfterSeconds(environment);
    return suspensionReason(environment) === "idle" && seconds ? `Idle for ${durationLabel(seconds)}` : null;
  }
  if (environmentPhase(environment) !== "Running" && environmentPhase(environment) !== "Creating") return null;
  if (!environmentReady(environment)) {
    const readiness = environment.observedState?.readiness;
    return readiness?.detail || readiness?.reason || null;
  }
  const containers = containerStatuses(environment.kubernetesDiagnostics?.pod?.status);
  if (!containers.length) return null;
  const running = containers.filter(({ state }) => state === "running").length;
  const restarts = containers.reduce((sum, container) => sum + container.restartCount, 0);
  return `${running} of ${containers.length} containers running · ${restarts || "no"} restart${restarts === 1 ? "" : "s"}`;
}
