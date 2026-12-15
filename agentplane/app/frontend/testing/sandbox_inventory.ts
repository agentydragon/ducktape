import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  EnvironmentPhase,
  EnvironmentDescriptorSchema,
  OperatingMode,
  ReadinessSchema,
  ReadinessState,
  type EnvironmentDescriptor,
} from "../../../environments/v1/environment_service_pb";
import { testSandbox } from "./sandbox";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Harness, SessionSpecSchema, type SessionSpec } from "../../../proto/session_pb";
import { HOUR, ago } from "./clock";

function visualSandbox(
  init: MessageInitShape<typeof EnvironmentDescriptorSchema>,
  ready = false
): EnvironmentDescriptor {
  const result = create(EnvironmentDescriptorSchema, init);
  const target = result.target;
  if (!target?.namespace || !target.name || !target.uid) throw new Error("Visual Environment needs an exact target");
  const base = testSandbox(target.name, target.uid, target.namespace);
  if (result.executionAccount && !result.executionAccount.uid) result.executionAccount.uid = base.executionAccount!.uid;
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

export const SANDBOXES: EnvironmentDescriptor[] = [
  visualSandbox(
    {
      target: { name: "ready-sandbox", uid: "0f9c1d2e-0000-4000-8000-00000000a1b2", namespace: "agentplane-visual" },
      observedState: {
        createdAt: timestampFromDate(new Date(ago(3 * HOUR))),
        operatingMode: OperatingMode.RUNNING,
        phase: EnvironmentPhase.RUNNING,
      },
      identityName: "sandbox-policy-identity",
      identityUid: "identity-sandbox-policy-identity",
      configuration: { wakeOnSend: true, idleSuspendAfter: { seconds: 3600n } },
      kubernetesDiagnostics: {
        recordStatus: {
          conditions: [{ type: "Ready", status: "True", reason: "PodReady", lastTransitionTime: ago(HOUR) }],
        },
        pod: {
          name: "ready-sandbox",
          namespace: "agentplane-visual",
          uid: "visual-pod-a1b2",
          deleting: false,
          ownerReferences: [
            {
              apiVersion: "agentplane.allegedly.works/v1alpha1",
              kind: "Sandbox",
              name: "ready-sandbox",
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
  visualSandbox({
    target: { name: "pending-sandbox", uid: "0f9c1d2e-0000-4000-8000-00000000c3d4", namespace: "agentplane-visual" },
    observedState: {
      readiness: {
        state: ReadinessState.NOT_READY,
        reason: "PodPending",
        detail: "Waiting for the sandbox Pod to become ready",
      },
      createdAt: timestampFromDate(new Date(ago(2 * 60_000))),
      operatingMode: OperatingMode.RUNNING,
      phase: EnvironmentPhase.RUNNING,
    },
    executionAccount: { account: { namespace: "agentplane-visual", name: "pending-sandbox" } },
    configuration: { wakeOnSend: false },
    kubernetesDiagnostics: {
      recordStatus: {
        conditions: [
          {
            type: "Ready",
            status: "False",
            reason: "PodPending",
            message: "Waiting for the sandbox Pod to become ready",
            lastTransitionTime: ago(2 * 60_000),
          },
          {
            type: "EnvironmentRuntimeConnected",
            status: "False",
            reason: "WaitingForRuntime",
            lastTransitionTime: ago(2 * 60_000),
          },
        ],
      },
      pod: {
        name: "pending-sandbox",
        namespace: "agentplane-visual",
        uid: "visual-pod-c3d4",
        deleting: false,
        ownerReferences: [
          {
            apiVersion: "agentplane.allegedly.works/v1alpha1",
            kind: "Sandbox",
            name: "pending-sandbox",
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
  visualSandbox({
    target: { name: "suspended-sandbox", uid: "0f9c1d2e-0000-4000-8000-00000000e5f6", namespace: "agentplane-visual" },
    observedState: {
      createdAt: timestampFromDate(new Date(ago(48 * HOUR))),
      operatingMode: OperatingMode.SUSPENDED,
      phase: EnvironmentPhase.SUSPENDED,
      stopStage: "Stopped",
    },
    identityName: "referenced-identity",
    identityUid: "identity-referenced-identity",
    executionAccount: { account: { namespace: "agentplane-visual", name: "suspended-sandbox" } },
    configuration: { wakeOnSend: false },
    kubernetesDiagnostics: {
      recordStatus: { conditions: [{ type: "Ready", status: "False", reason: "Suspended" }] },
    },
  }),
];

/** One Sandbox suspended because its runner was idle, and one because a requester suspended it. */
export function addSuspendedSandboxes(): void {
  SANDBOXES.push(
    visualSandbox({
      target: {
        name: "idle-suspended-sandbox",
        uid: "0f9c1d2e-0000-4000-8000-00000000b7c8",
        namespace: "agentplane-visual",
      },
      observedState: {
        createdAt: timestampFromDate(new Date(ago(30 * HOUR))),
        operatingMode: OperatingMode.SUSPENDED,
        suspendedBy: "Idle",
        phase: EnvironmentPhase.SUSPENDED,
      },
      executionAccount: { account: { namespace: "agentplane-visual", name: "idle-suspended-sandbox" } },
      configuration: { wakeOnSend: true, idleSuspendAfter: { seconds: 1800n } },
      kubernetesDiagnostics: { recordStatus: { conditions: [{ type: "Ready", status: "False", reason: "Stopped" }] } },
    }),
    visualSandbox({
      target: {
        name: "requested-suspended-sandbox",
        uid: "0f9c1d2e-0000-4000-8000-00000000d9e0",
        namespace: "agentplane-visual",
      },
      observedState: {
        createdAt: timestampFromDate(new Date(ago(26 * HOUR))),
        operatingMode: OperatingMode.SUSPENDED,
        suspendedBy: "Requested",
        phase: EnvironmentPhase.SUSPENDED,
      },
      executionAccount: { account: { namespace: "agentplane-visual", name: "requested-suspended-sandbox" } },
      configuration: { wakeOnSend: false, idleSuspendAfter: { seconds: 7200n } },
      kubernetesDiagnostics: { recordStatus: { conditions: [{ type: "Ready", status: "False", reason: "Stopped" }] } },
    })
  );
}

export function addProvisioningSandbox(): void {
  SANDBOXES.push(
    visualSandbox({
      target: {
        name: "test-provisioning",
        uid: "0f9c1d2e-0000-4000-8000-000000000007",
        namespace: "agentplane-visual",
      },
      observedState: {
        createdAt: timestampFromDate(new Date(ago(30_000))),
        operatingMode: OperatingMode.RUNNING,
        phase: EnvironmentPhase.CREATING,
      },
      executionAccount: { account: { namespace: "agentplane-visual", name: "test-provisioning" } },
      configuration: { wakeOnSend: false },
      kubernetesDiagnostics: { recordStatus: {} },
    })
  );
}
export function visualNativeSpec(harness: Harness, sandboxName: string): SessionSpec {
  const target = SANDBOXES.find((candidate) => candidate.target?.name === sandboxName)?.target;
  if (!target) throw new Error(`Missing Sandbox fixture ${sandboxName}`);
  return create(SessionSpecSchema, {
    placement: {
      kind: {
        case: "environmentHosted",
        value: { environment: { name: target.name, uid: target.uid }, harness },
      },
    },
    model: harness === Harness.CODEX ? "harness-codex-model" : "harness-claude-model",
    cwd: "/state/work",
  });
}
