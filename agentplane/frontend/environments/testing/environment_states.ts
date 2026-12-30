/** Mutations that put a mock Environment in the state a scene names. */
import { create } from "@bufbuild/protobuf";
import { EnvironmentConditionSchema } from "../../../controlplane/environments/api/environment_service_pb";
import { OwnerReferenceSchema } from "../../../proto/kubernetes_pb";
import { identities } from "../../identities/testing/identities";
import { ago, timestampAgo } from "../../testing/clock";
import { EGRESS_SIDECAR, environmentNamed, requiredEnvironment, runningContainerStatus } from "./environment_inventory";
import { VM_SIDECARS } from "./environment_status_fixtures";

const VM_APP_CONTAINERS: string[] = ["compute", EGRESS_SIDECAR];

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
  environment.identityUid =
    identities.find((item) => item.identity?.name === identityName)?.identity?.uid ?? `identity-${identityName}`;
}
