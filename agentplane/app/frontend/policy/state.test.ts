import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  EgressBindingDiagnosticsSchema,
  PolicyBindingSchema,
  PolicySetSchema,
} from "../../../policy/v1/policy_service_pb";
import { bindingState } from "./state";

const sets = new Map([
  [
    "present",
    create(PolicySetSchema, { identity: { namespace: "policy", name: "present", uid: "1" }, generation: 1n }),
  ],
]);
function binding(status: string | null, generation = 2n) {
  return create(PolicyBindingSchema, {
    identity: { namespace: "policy", name: "binding", uid: "1" },
    generation: 2n,
    spec: { subject: { namespace: "agents", name: "alice" }, policySets: ["present"] },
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
    partial.spec!.policySets = ["missing", "bad", "present"];
    const bad = create(PolicySetSchema, {
      identity: { namespace: "policy", name: "bad", uid: "bad-uid" },
      generation: 2n,
    });
    const currentSets = new Map(sets).set("bad", bad);
    partial.egressDiagnostics = create(EgressBindingDiagnosticsSchema, {
      missingSets: ["missing"],
      invalidSets: [{ identity: bad.identity, generation: 2n, reason: "rules[1]: hosts is invalid" }],
      resolvedSets: [{ identity: { name: "present", uid: "1" }, generation: 1n, ruleIndices: [2] }],
    });
    const state = bindingState(partial, currentSets);
    expect(state.title).toBe("Binding has issues");
    expect(state.reasons).toEqual([
      "PolicySet missing is missing",
      "PolicySet bad: rules[1]: hosts is invalid",
      "PolicySet present: 1 egress rules resolve",
    ]);
    partial.egressDiagnostics = create(EgressBindingDiagnosticsSchema, {
      resolvedSets: [
        { identity: bad.identity, generation: 2n, ruleIndices: [] },
        { identity: { name: "present", uid: "1" }, generation: 1n, ruleIndices: [2] },
      ],
    });
    partial.spec!.policySets = ["bad", "present"];
    expect(bindingState(partial, currentSets).title).toBe("No binding issues reported");
  });
  it("waits for egress diagnostics that match the current PolicySet version", () => {
    const partial = binding(null);
    partial.spec!.policySets = ["present"];
    partial.egressDiagnostics = create(EgressBindingDiagnosticsSchema, {
      invalidSets: [{ identity: { namespace: "policy", name: "present", uid: "1" }, generation: 1n, reason: "old" }],
    });
    const updated = create(PolicySetSchema, {
      identity: { namespace: "policy", name: "present", uid: "1" },
      generation: 2n,
    });
    const state = bindingState(partial, new Map([["present", updated]]));
    expect(state.kind).toBe("pending");
    expect(state.reasons).toContain("PolicySet present: egress resolution unavailable for this version");
    expect(state.reasons).not.toContain("PolicySet present: old");
  });
  it("reports refused and missing sets", () => {
    expect(bindingState(binding("False"), sets).kind).toBe("refused");
    expect(bindingState(binding("False", 1n), new Map()).kind).toBe("refused");
    expect(bindingState(binding("True"), new Map()).reasons).toContain("PolicySet present is missing");
  });
});
