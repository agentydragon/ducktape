import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  EgressBindingDiagnosticsSchema,
  PolicyBindingSchema,
  PolicySetSchema,
} from "../../../policy/v1/policy_service_pb";
import { SetReferenceSchema } from "../../../policy/api/resourcev1/policy_types_pb";
import { bindingState } from "./state";

const sets = new Map([
  [
    "present",
    create(PolicySetSchema, { identity: { namespace: "policy", name: "present", uid: "1" }, generation: 1n }),
  ],
]);
const reference = (name: string, uid: string) => create(SetReferenceSchema, { name, uid });
function binding(status: string | null, generation = 2n) {
  return create(PolicyBindingSchema, {
    identity: { namespace: "policy", name: "binding", uid: "1" },
    generation: 2n,
    spec: {
      subject: { namespace: "agents", name: "alice" },
      policySetRefs: [{ name: "present", uid: "1" }],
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
    partial.spec!.policySetRefs = [
      reference("missing", "missing-uid"),
      reference("bad", "bad-uid"),
      reference("present", "1"),
    ];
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
    partial.spec!.policySetRefs = [reference("bad", "bad-uid"), reference("present", "1")];
    expect(bindingState(partial, currentSets).title).toBe("No binding issues reported");
  });
  it("waits for egress diagnostics that match the current PolicySet version", () => {
    const partial = binding(null);
    partial.spec!.policySetRefs = [reference("present", "1")];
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

  it("refuses missing, stale, or unpinned references without applying current set diagnostics", () => {
    const absent = binding("True");
    absent.spec!.policySetRefs = [];
    expect(bindingState(absent, sets).kind).toBe("refused");
    expect(bindingState(absent, sets).reasons).toContain("PolicyBinding has no pinned PolicySet references");

    const unpinned = binding("True");
    unpinned.spec!.policySetRefs = [reference("present", "")];
    expect(bindingState(unpinned, sets).reasons).toContain("PolicySet present reference has no UID");

    const stale = binding("True");
    stale.spec!.policySetRefs = [reference("present", "old")];
    stale.egressDiagnostics = create(EgressBindingDiagnosticsSchema, {
      resolvedSets: [{ identity: { name: "present", uid: "1" }, generation: 1n, ruleIndices: [0] }],
    });
    const state = bindingState(stale, sets);
    expect(state.kind).toBe("refused");
    expect(state.reasons).toContain("PolicySet present was recreated; explicitly rebind the current PolicySet UID");
    expect(state.reasons).not.toContain("PolicySet present: 1 egress rules resolve");
  });
});
