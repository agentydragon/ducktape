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

import { changedSandbox, type SandboxChanges, testSandbox } from "../testing/environment";
import {
  hasVmConsole,
  podIp,
  podPhase,
  sandboxIdleSuspendAfterSeconds,
  sandboxOperatingMode,
  sandboxPhase,
  sandboxReady,
  sandboxPreviewDetail,
  sandboxSummary,
  sandboxSuspended,
} from "./environment_status";

const UID = "00000000-0000-4000-8000-000000000001";

function sandbox(conditions: { type: string; status: string }[]): EnvironmentDescriptor {
  const value = testSandbox("test-sandbox", UID);
  value.observedState!.operatingMode = OperatingMode.RUNNING;
  value.observedState!.phase = EnvironmentPhase.RUNNING;
  value.observedState!.conditions = conditions.map((condition) => create(EnvironmentConditionSchema, condition));
  value.kubernetesDiagnostics!.pod = create(EnvironmentPodSchema, {
    name: "test-sandbox-launcher",
    namespace: "agentplane-test",
    uid: `${UID}-pod`,
    nodeName: "test-node",
    status: { phase: "Running", podIP: "10.0.0.1", conditions: [{ type: "Ready", status: "True" }] },
  });
  return value;
}

function protoSandbox(overrides: SandboxChanges = {}): EnvironmentDescriptor {
  return changedSandbox(testSandbox("test-sandbox", UID), overrides);
}

describe("an Environment exposes the VM console only for a VMI-backed incarnation", () => {
  it("distinguishes its own Pod from a KubeVirt launcher Pod", () => {
    const podSandbox = sandbox([{ type: "Ready", status: "True" }]);
    const vmSandbox = changedSandbox(podSandbox, {
      kubernetesDiagnostics: {
        pod: create(EnvironmentPodSchema, {
          name: "test-sandbox-launcher",
          namespace: "agentplane-test",
          uid: "vmi-launcher-pod",
          nodeName: "test-node",
          ownerReferences: [
            {
              apiVersion: "kubevirt.io/v1",
              kind: "VirtualMachineInstance",
              name: "test-sandbox",
              uid: "vmi-uid",
              controller: true,
            },
          ],
          status: { phase: "Running" },
        }),
      },
    });
    expect(hasVmConsole(podSandbox)).toBe(false);
    expect(hasVmConsole(vmSandbox)).toBe(true);
    expect(hasVmConsole(changedSandbox(podSandbox, { kubernetesDiagnostics: { pod: undefined } }))).toBe(false);
  });
});

describe("environment readiness uses the service descriptor", () => {
  it("uses canonical readiness independently of controller conditions", () => {
    const ready = sandbox([{ type: "Ready", status: "False" }]);
    ready.observedState!.readiness = create(ReadinessSchema, { state: ReadinessState.READY });
    expect(sandboxReady(ready)).toBe(true);
    expect(sandboxSummary(ready).kind).toBe("ready");
  });

  it.each([ReadinessState.UNSPECIFIED, ReadinessState.NOT_READY])(
    "is not ready for state %s, even with a Ready Pod and condition",
    (state) => {
      const notReady = sandbox([{ type: "Ready", status: "True" }]);
      notReady.observedState!.readiness = create(ReadinessSchema, { state });
      expect(sandboxReady(notReady)).toBe(false);
    }
  );
});

describe("the shared status helpers accept generated environment descriptors", () => {
  it("normalizes generated phases and keeps them separate from operating mode", () => {
    const unreconciled = protoSandbox({
      observedState: { phase: EnvironmentPhase.UNSPECIFIED, operatingMode: OperatingMode.RUNNING },
    });
    expect(sandboxPhase(unreconciled)).toBe("Unspecified");
    expect(sandboxOperatingMode(unreconciled)).toBe("Running");
    expect(sandboxSummary(unreconciled)).toEqual({ label: "Status unknown", kind: "pending" });

    const suspended = protoSandbox({
      observedState: { phase: EnvironmentPhase.SUSPENDED, operatingMode: OperatingMode.SUSPENDED },
    });
    expect(sandboxPhase(suspended)).toBe("Suspended");
    expect(sandboxSuspended(suspended)).toBe(true);
  });

  it("reads controller and Pod status, owner references, and common policy fields", () => {
    const running = protoSandbox({
      observedState: {
        phase: EnvironmentPhase.RUNNING,
        operatingMode: OperatingMode.RUNNING,
        readiness: create(ReadinessSchema, { state: ReadinessState.READY }),
        conditions: [create(EnvironmentConditionSchema, { type: "Ready", status: "True" })],
      },
      configuration: { wakeOnSend: true },
      kubernetesDiagnostics: {
        pod: create(EnvironmentPodSchema, {
          name: "test-sandbox-launcher",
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
    expect(sandboxReady(running)).toBe(true);
    expect(sandboxSummary(running)).toEqual({ label: "Ready", kind: "ready" });
    expect(hasVmConsole(running)).toBe(true);
    expect(podPhase(running)).toBe("Running");
    expect(podIp(running)).toBe("10.0.0.1");
  });

  it("preserves duration presence, zero, and fractional seconds", () => {
    expect(sandboxIdleSuspendAfterSeconds(protoSandbox())).toBeNull();
    expect(
      sandboxIdleSuspendAfterSeconds(
        protoSandbox({ configuration: { idleSuspendAfter: create(DurationSchema, { seconds: 0n }) } })
      )
    ).toBe(0);
    expect(
      sandboxIdleSuspendAfterSeconds(
        protoSandbox({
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
      sandboxSummary(changedSandbox(sandbox([{ type: "Ready", status: "False" }]), { observedState: { phase } }))
    ).toEqual(summary);
  });

  it("does not report an unreconciled Environment as suspended", () => {
    const unknown = changedSandbox(sandbox([{ type: "Ready", status: "True" }]), {
      observedState: { operatingMode: OperatingMode.UNSPECIFIED, phase: EnvironmentPhase.UNSPECIFIED },
      kubernetesDiagnostics: { pod: undefined },
    });
    expect(sandboxSummary(unknown)).toEqual({
      label: "Status unknown",
      kind: "pending",
    });
    expect(
      sandboxReady(
        changedSandbox(sandbox([{ type: "Ready", status: "True" }]), {
          observedState: { operatingMode: OperatingMode.UNSPECIFIED },
        })
      )
    ).toBe(false);
  });
});

describe("a suspended Environment says why it is suspended", () => {
  const suspended = changedSandbox(sandbox([]), {
    observedState: { operatingMode: OperatingMode.SUSPENDED, phase: EnvironmentPhase.SUSPENDED },
    kubernetesDiagnostics: { pod: undefined },
  });

  it("names an idle suspension and the time that triggered it", () => {
    const idle = changedSandbox(suspended, {
      observedState: { ...suspended.observedState, suspendedBy: "Idle" },
      configuration: { idleSuspendAfter: create(DurationSchema, { seconds: 5400n }) },
    });
    expect(sandboxSummary(idle)).toEqual({ label: "Suspended (idle)", kind: "suspended" });
    expect(sandboxPreviewDetail(idle)).toBe("Idle for 1 hour 30 minutes");
  });

  it("names a suspension a requester made", () => {
    const requested = changedSandbox(suspended, { observedState: { suspendedBy: "Requested" } });
    expect(sandboxSummary(requested)).toEqual({ label: "Suspended (on request)", kind: "suspended" });
    expect(sandboxPreviewDetail(requested)).toBeNull();
  });

  it("names it while the Environment is still suspending, and says nothing before the controller reports", () => {
    expect(
      sandboxSummary(
        changedSandbox(suspended, { observedState: { phase: EnvironmentPhase.SUSPENDING, suspendedBy: "Idle" } })
      ).label
    ).toBe("Suspending (idle)");
    expect(sandboxSummary(suspended).label).toBe("Suspended");
  });
});
