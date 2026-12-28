import { clone, create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  EnvironmentConditionSchema,
  EnvironmentPhase,
  EnvironmentPodSchema,
  EnvironmentDescriptorSchema,
  OperatingMode,
  ReadinessSchema,
  ReadinessState,
  type EnvironmentActions,
  type EnvironmentConfiguration,
  type EnvironmentDescriptor,
  type EnvironmentObservedState,
  type KubernetesDiagnostics,
} from "../../../controlplane/environments/api/environment_service_pb";

/** A fresh Environment with a fixed creation time and identity. */
export function testEnvironment(name: string, uid: string): EnvironmentDescriptor {
  return create(EnvironmentDescriptorSchema, {
    uid,
    name,
    configuration: {},
    observedState: {
      createdAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
      readiness: { state: ReadinessState.NOT_READY, reason: "ReadyConditionUnavailable" },
    },
    kubernetesDiagnostics: {},
  });
}

/** A running Environment with a ready Pod; callers can change fields for their scenario. */
export function readyEnvironment(name: string, uid: string): EnvironmentDescriptor {
  const environment = testEnvironment(name, uid);
  environment.observedState!.operatingMode = OperatingMode.RUNNING;
  environment.observedState!.readiness = create(ReadinessSchema, { state: ReadinessState.READY });
  environment.observedState!.phase = EnvironmentPhase.RUNNING;
  environment.observedState!.conditions = [create(EnvironmentConditionSchema, { type: "Ready", status: "True" })];
  environment.kubernetesDiagnostics!.pod = create(EnvironmentPodSchema, {
    name,
    namespace: "agentplane-test",
    uid: `${uid}-pod`,
    nodeName: "test-node",
    ownerReferences: [
      { apiVersion: "agentplane.allegedly.works/v1alpha1", kind: "Sandbox", name, uid, controller: true },
    ],
    status: { phase: "Running", podIP: "10.0.0.1", conditions: [{ type: "Ready", status: "True" }] },
  });
  return environment;
}

/** A suspended Environment with no current Pod. */
export function suspendedEnvironment(name: string, uid: string): EnvironmentDescriptor {
  const environment = testEnvironment(name, uid);
  environment.observedState!.operatingMode = OperatingMode.SUSPENDED;
  environment.observedState!.readiness = create(ReadinessSchema, {
    state: ReadinessState.NOT_READY,
    reason: "Suspended",
  });
  environment.observedState!.phase = EnvironmentPhase.SUSPENDED;
  return environment;
}

/** Field changes for `changedEnvironment`; a nested message takes a partial that merges into the existing one. */
export type EnvironmentChanges = Omit<
  Partial<EnvironmentDescriptor>,
  "configuration" | "observedState" | "actions" | "kubernetesDiagnostics"
> & {
  configuration?: Partial<EnvironmentConfiguration>;
  observedState?: Partial<EnvironmentObservedState>;
  actions?: Partial<EnvironmentActions>;
  kubernetesDiagnostics?: Partial<KubernetesDiagnostics>;
};

/** A copy of `base` with `changes` merged over it, one nested message at a time. */
export function changedEnvironment(base: EnvironmentDescriptor, changes: EnvironmentChanges): EnvironmentDescriptor {
  const changed = clone(EnvironmentDescriptorSchema, base);
  const { configuration, observedState, actions, kubernetesDiagnostics, ...topLevel } = changes;
  Object.assign(changed, topLevel);
  if (configuration) Object.assign(changed.configuration!, configuration);
  if (observedState) Object.assign(changed.observedState!, observedState);
  if (actions) Object.assign(changed.actions!, actions);
  if (kubernetesDiagnostics) Object.assign(changed.kubernetesDiagnostics!, kubernetesDiagnostics);
  return changed;
}
