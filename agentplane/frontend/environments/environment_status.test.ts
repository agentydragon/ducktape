import { create } from "@bufbuild/protobuf";
import { DurationSchema } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import {
  EnvironmentConditionSchema,
  EnvironmentPhase,
  EnvironmentPodSchema,
  OperatingMode,
  ReadinessSchema,
  ReadinessState,
  type EnvironmentDescriptor,
} from "../../controlplane/environments/api/environment_service_pb";

import { changedEnvironment, type EnvironmentChanges, testEnvironment } from "./testing/environment";
import {
  hasVmConsole,
  podIp,
  podPhase,
  environmentIdleSuspendAfterSeconds,
  environmentOperatingMode,
  environmentPhase,
  environmentReady,
  environmentPreviewDetail,
  environmentSummary,
  environmentSuspended,
} from "./environment_status";

const UID = "00000000-0000-4000-8000-000000000001";

function environment(conditions: { type: string; status: string }[]): EnvironmentDescriptor {
  const value = testEnvironment("test-environment", UID);
  value.observedState!.operatingMode = OperatingMode.RUNNING;
  value.observedState!.phase = EnvironmentPhase.RUNNING;
  value.observedState!.conditions = conditions.map((condition) => create(EnvironmentConditionSchema, condition));
  value.kubernetesDiagnostics!.pod = create(EnvironmentPodSchema, {
    name: "test-environment-launcher",
    namespace: "agentplane-test",
    uid: `${UID}-pod`,
    nodeName: "test-node",
    status: { phase: "Running", podIP: "10.0.0.1", conditions: [{ type: "Ready", status: "True" }] },
  });
  return value;
}

function protoEnvironment(overrides: EnvironmentChanges = {}): EnvironmentDescriptor {
  return changedEnvironment(testEnvironment("test-environment", UID), overrides);
}

describe("an Environment exposes the VM console only for a VMI-backed incarnation", () => {
  it("distinguishes its own Pod from a KubeVirt launcher Pod", () => {
    const podEnvironment = environment([{ type: "Ready", status: "True" }]);
    const vmEnvironment = changedEnvironment(podEnvironment, {
      kubernetesDiagnostics: {
        pod: create(EnvironmentPodSchema, {
          name: "test-environment-launcher",
          namespace: "agentplane-test",
          uid: "vmi-launcher-pod",
          nodeName: "test-node",
          ownerReferences: [
            {
              apiVersion: "kubevirt.io/v1",
              kind: "VirtualMachineInstance",
              name: "test-environment",
              uid: "vmi-uid",
              controller: true,
            },
          ],
          status: { phase: "Running" },
        }),
      },
    });
    expect(hasVmConsole(podEnvironment)).toBe(false);
    expect(hasVmConsole(vmEnvironment)).toBe(true);
    expect(hasVmConsole(changedEnvironment(podEnvironment, { kubernetesDiagnostics: { pod: undefined } }))).toBe(false);
  });
});

describe("environment readiness uses the service descriptor", () => {
  it("uses canonical readiness independently of controller conditions", () => {
    const ready = environment([{ type: "Ready", status: "False" }]);
    ready.observedState!.readiness = create(ReadinessSchema, { state: ReadinessState.READY });
    expect(environmentReady(ready)).toBe(true);
    expect(environmentSummary(ready).kind).toBe("ready");
  });

  it.each([ReadinessState.UNSPECIFIED, ReadinessState.NOT_READY])(
    "is not ready for state %s, even with a Ready Pod and condition",
    (state) => {
      const notReady = environment([{ type: "Ready", status: "True" }]);
      notReady.observedState!.readiness = create(ReadinessSchema, { state });
      expect(environmentReady(notReady)).toBe(false);
    }
  );
});

describe("the shared status helpers accept generated environment descriptors", () => {
  it("normalizes generated phases and keeps them separate from operating mode", () => {
    const unreconciled = protoEnvironment({
      observedState: { phase: EnvironmentPhase.UNSPECIFIED, operatingMode: OperatingMode.RUNNING },
    });
    expect(environmentPhase(unreconciled)).toBe("Unspecified");
    expect(environmentOperatingMode(unreconciled)).toBe("Running");
    expect(environmentSummary(unreconciled)).toEqual({ label: "Status unknown", kind: "pending" });

    const suspended = protoEnvironment({
      observedState: { phase: EnvironmentPhase.SUSPENDED, operatingMode: OperatingMode.SUSPENDED },
    });
    expect(environmentPhase(suspended)).toBe("Suspended");
    expect(environmentSuspended(suspended)).toBe(true);
  });

  it("reads controller and Pod status, owner references, and common policy fields", () => {
    const running = protoEnvironment({
      observedState: {
        phase: EnvironmentPhase.RUNNING,
        operatingMode: OperatingMode.RUNNING,
        readiness: create(ReadinessSchema, { state: ReadinessState.READY }),
        conditions: [create(EnvironmentConditionSchema, { type: "Ready", status: "True" })],
      },
      configuration: { wakeOnSend: true },
      kubernetesDiagnostics: {
        pod: create(EnvironmentPodSchema, {
          name: "test-environment-launcher",
          namespace: "agentplane-test",
          uid: `${UID}-pod`,
          ownerReferences: [
            {
              apiVersion: "kubevirt.io/v1",
              kind: "VirtualMachineInstance",
              uid: "vmi-uid",
              controller: true,
            },
          ],
          status: { phase: "Running", podIP: "10.0.0.1" },
        }),
      },
    });
    expect(environmentReady(running)).toBe(true);
    expect(environmentSummary(running)).toEqual({ label: "Ready", kind: "ready" });
    expect(hasVmConsole(running)).toBe(true);
    expect(podPhase(running)).toBe("Running");
    expect(podIp(running)).toBe("10.0.0.1");
  });

  it("preserves duration presence, zero, and fractional seconds", () => {
    expect(environmentIdleSuspendAfterSeconds(protoEnvironment())).toBeNull();
    expect(
      environmentIdleSuspendAfterSeconds(
        protoEnvironment({ configuration: { idleSuspendAfter: create(DurationSchema, { seconds: 0n }) } })
      )
    ).toBe(0);
    expect(
      environmentIdleSuspendAfterSeconds(
        protoEnvironment({
          configuration: { idleSuspendAfter: create(DurationSchema, { seconds: 90n, nanos: 500_000_000 }) },
        })
      )
    ).toBe(90.5);
  });
});

describe("an Environment's summary follows its phase over its Pod", () => {
  it.each([
    [EnvironmentPhase.QUIESCING, { label: "Quiescing", kind: "pending" }],
    [EnvironmentPhase.TEARING_DOWN, { label: "Deleting", kind: "gone" }],
    [EnvironmentPhase.SUSPENDING, { label: "Suspending", kind: "pending" }],
    [EnvironmentPhase.SUSPENDED, { label: "Suspended", kind: "suspended" }],
  ] as const)("%s", (phase, summary) => {
    expect(
      environmentSummary(
        changedEnvironment(environment([{ type: "Ready", status: "False" }]), { observedState: { phase } })
      )
    ).toEqual(summary);
  });

  it("does not report an unreconciled Environment as suspended", () => {
    const unknown = changedEnvironment(environment([{ type: "Ready", status: "True" }]), {
      observedState: { operatingMode: OperatingMode.UNSPECIFIED, phase: EnvironmentPhase.UNSPECIFIED },
      kubernetesDiagnostics: { pod: undefined },
    });
    expect(environmentSummary(unknown)).toEqual({
      label: "Status unknown",
      kind: "pending",
    });
    expect(
      environmentReady(
        changedEnvironment(environment([{ type: "Ready", status: "True" }]), {
          observedState: { operatingMode: OperatingMode.UNSPECIFIED },
        })
      )
    ).toBe(false);
  });
});

describe("a suspended Environment says why it is suspended", () => {
  const suspended = changedEnvironment(environment([]), {
    observedState: { operatingMode: OperatingMode.SUSPENDED, phase: EnvironmentPhase.SUSPENDED },
    kubernetesDiagnostics: { pod: undefined },
  });

  it("names an idle suspension and the time that triggered it", () => {
    const idle = changedEnvironment(suspended, {
      observedState: { ...suspended.observedState, suspendedBy: "Idle" },
      configuration: { idleSuspendAfter: create(DurationSchema, { seconds: 5400n }) },
    });
    expect(environmentSummary(idle)).toEqual({ label: "Suspended (idle)", kind: "suspended" });
    expect(environmentPreviewDetail(idle)).toBe("Idle for 1 hour 30 minutes");
  });

  it("names a suspension a requester made", () => {
    const requested = changedEnvironment(suspended, { observedState: { suspendedBy: "Requested" } });
    expect(environmentSummary(requested)).toEqual({ label: "Suspended (on request)", kind: "suspended" });
    expect(environmentPreviewDetail(requested)).toBeNull();
  });

  it("names it while the Environment is still suspending, and says nothing before the controller reports", () => {
    expect(
      environmentSummary(
        changedEnvironment(suspended, { observedState: { phase: EnvironmentPhase.SUSPENDING, suspendedBy: "Idle" } })
      ).label
    ).toBe("Suspending (idle)");
    expect(environmentSummary(suspended).label).toBe("Suspended");
  });
});
