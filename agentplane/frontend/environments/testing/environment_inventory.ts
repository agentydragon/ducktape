import {
  EnvironmentPhase,
  EnvironmentDescriptorSchema,
  OperatingMode,
  ReadinessSchema,
  ReadinessState,
  type EnvironmentDescriptor,
} from "../../../controlplane/environments/api/environment_service_pb";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Harness, SessionSpecSchema, type SessionSpec } from "../../../proto/session_pb";
import { HOUR, ago, timestampAgo } from "../../testing/clock";

function visualEnvironment(
  init: MessageInitShape<typeof EnvironmentDescriptorSchema>,
  ready = false
): EnvironmentDescriptor {
  const result = create(EnvironmentDescriptorSchema, init);
  if (!result.name || !result.uid) throw new Error("Visual Environment needs an exact target");
  result.observedState!.readiness ??= create(ReadinessSchema, {
    state: ready ? ReadinessState.READY : ReadinessState.NOT_READY,
    reason: ready ? "PodReady" : "NotReady",
  });
  return result;
}

// The standard Pod template runs two app containers and an egress sidecar with
// restartPolicy: Always in initContainers. Use the same names for diagnostics and metrics.
export const POD_RUNTIME = "environment-runtime";
export const POD_EXECUTOR = "codex-executor";
export const EGRESS_SIDECAR = "egress-sidecar";

export function runningContainerStatus(name: string): {
  name: string;
  state: { running: { startedAt: string } };
  ready: boolean;
  restartCount: number;
} {
  return { name, state: { running: { startedAt: ago(HOUR) } }, ready: true, restartCount: 0 };
}

export const ENVIRONMENTS: EnvironmentDescriptor[] = [
  visualEnvironment(
    {
      name: "ready-environment",
      uid: "0f9c1d2e-0000-4000-8000-00000000a1b2",
      observedState: {
        conditions: [{ type: "Ready", status: "True", reason: "PodReady", lastTransitionTime: timestampAgo(HOUR) }],
        createdAt: timestampAgo(3 * HOUR),
        operatingMode: OperatingMode.RUNNING,
        phase: EnvironmentPhase.RUNNING,
      },
      identityName: "environment-policy-identity",
      identityUid: "identity-environment-policy-identity",
      configuration: { wakeOnSend: true, idleSuspendAfter: { seconds: 3600n } },
      kubernetesDiagnostics: {
        pod: {
          name: "ready-environment",
          namespace: "agentplane-visual",
          uid: "visual-pod-a1b2",
          deleting: false,
          ownerReferences: [
            {
              apiVersion: "agentplane.allegedly.works/v1alpha1",
              kind: "Sandbox",
              name: "ready-environment",
              uid: "0f9c1d2e-0000-4000-8000-00000000a1b2",
              controller: true,
            },
          ],
          nodeName: "harness-node",
          status: {
            phase: "Running",
            podIP: "10.0.0.7",
            startTime: ago(2 * HOUR),
            qosClass: "Burstable",
            conditions: [
              { type: "PodScheduled", status: "True", lastTransitionTime: ago(2 * HOUR) },
              { type: "Ready", status: "True", lastTransitionTime: ago(HOUR) },
            ],
            containerStatuses: [runningContainerStatus(POD_RUNTIME), runningContainerStatus(POD_EXECUTOR)],
            initContainerStatuses: [runningContainerStatus(EGRESS_SIDECAR)],
          },
        },
      },
    },
    true
  ),
  visualEnvironment({
    name: "pending-environment",
    uid: "0f9c1d2e-0000-4000-8000-00000000c3d4",
    observedState: {
      conditions: [
        {
          type: "Ready",
          status: "False",
          reason: "PodPending",
          message: "Waiting for the Environment Pod to become ready",
          lastTransitionTime: timestampAgo(2 * 60_000),
        },
        {
          type: "EnvironmentRuntimeConnected",
          status: "False",
          reason: "WaitingForRuntime",
          lastTransitionTime: timestampAgo(2 * 60_000),
        },
      ],
      readiness: {
        state: ReadinessState.NOT_READY,
        reason: "PodPending",
        detail: "Waiting for the Environment Pod to become ready",
      },
      createdAt: timestampAgo(2 * 60_000),
      operatingMode: OperatingMode.RUNNING,
      phase: EnvironmentPhase.RUNNING,
    },
    configuration: { wakeOnSend: false },
    kubernetesDiagnostics: {
      pod: {
        name: "pending-environment",
        namespace: "agentplane-visual",
        uid: "visual-pod-c3d4",
        deleting: false,
        ownerReferences: [
          {
            apiVersion: "agentplane.allegedly.works/v1alpha1",
            kind: "Sandbox",
            name: "pending-environment",
            uid: "0f9c1d2e-0000-4000-8000-00000000c3d4",
            controller: true,
          },
        ],
        nodeName: "harness-node",
        status: {
          phase: "Pending",
          conditions: [
            { type: "PodScheduled", status: "True", lastTransitionTime: ago(2 * 60_000) },
            { type: "Initialized", status: "True", lastTransitionTime: ago(60_000) },
            {
              type: "Ready",
              status: "False",
              reason: "ContainersNotReady",
              message: "containers with unready status: [environment-runtime]",
              lastTransitionTime: ago(60_000),
            },
            {
              type: "ContainersReady",
              status: "False",
              reason: "ContainersNotReady",
              message: "containers with unready status: [environment-runtime]",
              lastTransitionTime: ago(60_000),
            },
          ],
          initContainerStatuses: [
            {
              ...runningContainerStatus(EGRESS_SIDECAR),
            },
          ],
          containerStatuses: [
            {
              name: POD_RUNTIME,
              state: {
                waiting: {
                  reason: "ImagePullBackOff",
                  message: 'Back-off pulling image "registry.test/environment-runtime:harness"',
                },
              },
              ready: false,
              restartCount: 0,
            },
          ],
        },
      },
    },
  }),
  visualEnvironment({
    name: "suspended-environment",
    uid: "0f9c1d2e-0000-4000-8000-00000000e5f6",
    observedState: {
      conditions: [{ type: "Ready", status: "False", reason: "Suspended" }],
      createdAt: timestampAgo(48 * HOUR),
      operatingMode: OperatingMode.SUSPENDED,
      phase: EnvironmentPhase.SUSPENDED,
      stopStage: "Stopped",
    },
    identityName: "referenced-identity",
    identityUid: "identity-referenced-identity",
    configuration: { wakeOnSend: false },
  }),
];

export const environmentNamed = (name: string): EnvironmentDescriptor | undefined =>
  ENVIRONMENTS.find((environment) => environment.name === name);

export const environmentByUid = (uid: string): EnvironmentDescriptor | undefined =>
  ENVIRONMENTS.find((environment) => environment.uid === uid);

export function requiredEnvironment(name: string): EnvironmentDescriptor {
  const environment = environmentNamed(name);
  if (!environment) throw new Error(`Missing Environment fixture ${name}`);
  return environment;
}

/** One Environment suspended because its runner was idle, and one because a requester suspended it. */
export function addSuspendedEnvironments(): void {
  ENVIRONMENTS.push(
    visualEnvironment({
      name: "idle-suspended-environment",
      uid: "0f9c1d2e-0000-4000-8000-00000000b7c8",
      observedState: {
        conditions: [{ type: "Ready", status: "False", reason: "Stopped" }],
        createdAt: timestampAgo(30 * HOUR),
        operatingMode: OperatingMode.SUSPENDED,
        suspendedBy: "Idle",
        phase: EnvironmentPhase.SUSPENDED,
      },
      configuration: { wakeOnSend: true, idleSuspendAfter: { seconds: 1800n } },
    }),
    visualEnvironment({
      name: "requested-suspended-environment",
      uid: "0f9c1d2e-0000-4000-8000-00000000d9e0",
      observedState: {
        conditions: [{ type: "Ready", status: "False", reason: "Stopped" }],
        createdAt: timestampAgo(26 * HOUR),
        operatingMode: OperatingMode.SUSPENDED,
        suspendedBy: "Requested",
        phase: EnvironmentPhase.SUSPENDED,
      },
      configuration: { wakeOnSend: false, idleSuspendAfter: { seconds: 7200n } },
    })
  );
}

export function addProvisioningEnvironment(): void {
  ENVIRONMENTS.push(
    visualEnvironment({
      name: "test-provisioning",
      uid: "0f9c1d2e-0000-4000-8000-000000000007",
      observedState: {
        createdAt: timestampAgo(30_000),
        operatingMode: OperatingMode.RUNNING,
        phase: EnvironmentPhase.CREATING,
      },
      configuration: { wakeOnSend: false },
    })
  );
}
export function visualNativeSpec(harness: Harness, environmentName: string): SessionSpec {
  const target = requiredEnvironment(environmentName);
  return create(SessionSpecSchema, {
    placement: {
      kind: {
        case: "environmentHosted",
        value: { environmentUid: target.uid, harness },
      },
    },
    model: harness === Harness.CODEX ? "harness-codex-model" : "harness-claude-model",
    cwd: "/state/work",
  });
}
