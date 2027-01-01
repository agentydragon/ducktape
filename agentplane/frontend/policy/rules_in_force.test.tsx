import { create } from "@bufbuild/protobuf";
import { expect, it } from "vitest";

import { PolicySetSchema } from "../../policy/api/policy_service_pb";
import type { BoundSet } from "./effective_sets";
import type { EgressRuleResolution } from "./metadata";
import { rulesInForce } from "./rules_in_force";

function bound(name: string, hosts: string[][], resolution: EgressRuleResolution): BoundSet {
  return {
    name,
    policySet: create(PolicySetSchema, {
      identity: { name, uid: `uid-${name}` },
      spec: { grants: hosts.map((host) => ({ permission: { case: "http" as const, value: { hosts: host } } })) },
    }),
    bindings: [],
    egressResolution: () => resolution,
    diagnostic: undefined,
    expiry: null,
  };
}

it("merges a rule two sets hold alike, resolving it when either source resolves it", () => {
  const rules = rulesInForce([
    bound("test-refused", [["shared.test.example"], ["only-refused.test.example"]], "refused"),
    bound("test-resolved", [["shared.test.example"]], "resolves"),
    bound("test-unavailable", [["only-refused.test.example"]], "unavailable"),
  ]);
  expect(
    rules.map(({ sources, resolution }) => ({
      sources: sources.map(({ set, index }) => `${set.name}#${index}`),
      resolution,
    }))
  ).toEqual([
    { sources: ["test-refused#0", "test-resolved#0"], resolution: "resolves" },
    { sources: ["test-refused#1", "test-unavailable#0"], resolution: "unavailable" },
  ]);
});
