import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  EgressBindingDiagnosticsSchema,
  PolicyBindingSchema,
  PolicySetSchema,
} from "../../policy/api/policy_service_pb";
import { SetReferenceSchema } from "../../policy/api/policy_types_pb";
import { policySetsByUid } from "./metadata";
import { bindingState } from "./state";

const sets = policySetsByUid([
  create(PolicySetSchema, { identity: { namespace: "policy", name: "present", uid: "1" }, generation: 1n }),
]);
// PolicyService serves each reference as its UID alone.
const reference = (uid: string) => create(SetReferenceSchema, { uid });
function binding(status: string | null, generation = 2n) {
  return create(PolicyBindingSchema, {
    identity: { namespace: "policy", name: "binding", uid: "1" },
    generation: 2n,
    spec: {
      subject: { namespace: "agents", name: "alice" },
      policySetRefs: [{ uid: "1" }],
    },
    status: {
      conditions:
        status === null
          ? []
          : [
              {
                type: "KubernetesReady",
                status,
                reason: "Test",
                message: "reader verdict",
                observedGeneration: generation,
              },
            ],
    },
  });
}
describe("bindingState", () => {
  it("flags retired ownership even with a current positive verdict", () => {
    const current = binding("True");
    const legacy = create(PolicyBindingSchema, {
      generation: current.generation,
      spec: current.spec,
      status: current.status,
      ownerReferences: [{ kind: "Sandbox", uid: "environment-uid" }],
    });
    expect(bindingState(legacy, sets).kind).toBe("refused");
  });
  it("waits for a current reader verdict", () => {
    expect(bindingState(binding(null), sets).kind).toBe("pending");
    expect(bindingState(binding("Unknown"), sets).kind).toBe("pending");
    expect(bindingState(binding("True", 1n), sets).kind).toBe("pending");
    expect(bindingState(binding("True"), sets).kind).toBe("ready");
  });
  it.each([0n, 1n, 3n])("waits when a refusal judged a different generation (%s)", (generation) => {
    expect(bindingState(binding("False", generation), sets).kind).toBe("pending");
  });
  it("shows the rules that resolve even when other selected sets are missing or invalid", () => {
    const partial = binding(null);
    partial.spec!.policySetRefs = [reference("missing-uid"), reference("bad-uid"), reference("1")];
    const bad = create(PolicySetSchema, {
      identity: { namespace: "policy", name: "bad", uid: "bad-uid" },
      generation: 2n,
    });
    const currentSets = new Map(sets).set("bad-uid", bad);
    partial.egressDiagnostics = create(EgressBindingDiagnosticsSchema, {
      missingSets: ["missing-uid"],
      invalidSets: [{ identity: bad.identity, generation: 2n, reason: "rules[1]: hosts is invalid" }],
      resolvedSets: [{ identity: { name: "present", uid: "1" }, generation: 1n, ruleIndices: [2] }],
    });
    const state = bindingState(partial, currentSets);
    expect(state.title).toBe("Binding has issues");
    expect(state.reasons).toEqual([
      "No PolicySet has UID missing-uid",
      "PolicySet bad: rules[1]: hosts is invalid",
      "PolicySet present: 1 egress rules resolve",
    ]);
    partial.egressDiagnostics = create(EgressBindingDiagnosticsSchema, {
      resolvedSets: [
        { identity: bad.identity, generation: 2n, ruleIndices: [] },
        { identity: { name: "present", uid: "1" }, generation: 1n, ruleIndices: [2] },
      ],
    });
    partial.spec!.policySetRefs = [reference("bad-uid"), reference("1")];
    expect(bindingState(partial, currentSets).title).toBe("No binding issues reported");
  });
  it("waits for egress diagnostics that match the current PolicySet version", () => {
    const partial = binding(null);
    partial.spec!.policySetRefs = [reference("1")];
    partial.egressDiagnostics = create(EgressBindingDiagnosticsSchema, {
      invalidSets: [{ identity: { namespace: "policy", name: "present", uid: "1" }, generation: 1n, reason: "old" }],
    });
    const updated = create(PolicySetSchema, {
      identity: { namespace: "policy", name: "present", uid: "1" },
      generation: 2n,
    });
    const state = bindingState(partial, policySetsByUid([updated]));
    expect(state.kind).toBe("pending");
    expect(state.reasons).toContain("PolicySet present: egress resolution unavailable for this version");
    expect(state.reasons).not.toContain("PolicySet present: old");
  });
  it("reports refused and missing sets", () => {
    expect(bindingState(binding("False"), sets).kind).toBe("refused");
    expect(bindingState(binding("False", 1n), new Map()).kind).toBe("refused");
    expect(bindingState(binding("True"), new Map()).reasons).toContain("No PolicySet has UID 1");
  });

  it("refuses a binding with no references, or one pinning a set that was since recreated", () => {
    const absent = binding("True");
    absent.spec!.policySetRefs = [];
    expect(bindingState(absent, sets).kind).toBe("refused");
    expect(bindingState(absent, sets).reasons).toContain("PolicyBinding has no pinned PolicySet references");

    // The current "present" set has UID 1; the binding pinned the set it replaced.
    const replaced = binding("True");
    replaced.spec!.policySetRefs = [reference("old")];
    replaced.egressDiagnostics = create(EgressBindingDiagnosticsSchema, {
      missingSets: ["old"],
      resolvedSets: [{ identity: { name: "present", uid: "1" }, generation: 1n, ruleIndices: [0] }],
    });
    const state = bindingState(replaced, sets);
    expect(state.kind).toBe("refused");
    expect(state.reasons).toContain("No PolicySet has UID old");
    expect(state.reasons).not.toContain("PolicySet present: 1 egress rules resolve");
  });
});
