import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  EgressBindingDiagnosticsSchema,
  PolicyBindingSchema,
  PolicySetSchema,
} from "../../../policy/v1/policy_service_pb";
import { bindingState } from "./state";

const sets = new Map([
  ["present", create(PolicySetSchema, { identity: { namespace: "policy", name: "present", uid: "1" } })],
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
  it("ignores retired reader reports and shows the rules that resolve despite broken siblings", () => {
    const partial = binding("False");
    partial.status!.conditions[0].type = "EgressReady";
    partial.status!.conditions.push({
      ...partial.status!.conditions[0],
      type: "ActionsReady",
      status: "False",
      reason: "PolicySetUnavailable",
      message: "legacy persisted Action report",
      observedGeneration: 2n,
    });
    partial.egressDiagnostics = create(EgressBindingDiagnosticsSchema, {
      missingSets: ["missing"],
      invalidSets: [{ identity: { name: "bad" }, reason: "rules[1]: hosts is invalid" }],
      resolvedSets: [{ identity: { name: "present", uid: "1" }, generation: 1n, ruleIndices: [2] }],
    });
    const state = bindingState(partial, sets);
    expect(state.title).toBe("Binding has issues");
    expect(state.reasons).toEqual([
      "PolicySet missing is missing",
      "PolicySet bad: rules[1]: hosts is invalid",
      "PolicySet present: 1 egress rules resolve",
    ]);
    partial.egressDiagnostics.missingSets = [];
    partial.egressDiagnostics.invalidSets = [];
    expect(bindingState(partial, sets).title).toBe("No binding issues reported");
  });
  it("reports refused and missing sets", () => {
    expect(bindingState(binding("False"), sets).kind).toBe("refused");
    expect(bindingState(binding("False", 1n), new Map()).kind).toBe("refused");
    expect(bindingState(binding("True"), new Map()).reasons).toContain("PolicySet present is missing");
  });
});
