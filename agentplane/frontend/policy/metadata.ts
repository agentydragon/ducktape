import type { Grant } from "../../policy/api/policy_types_pb";
import type { PolicyBinding, PolicySet } from "../../policy/api/policy_service_pb";

/** PolicyBinding label that pins ownership to one Identity incarnation. */
export const IDENTITY_UID_LABEL = "agentplane.allegedly.works/identity-uid";

/** The Identity UID named by the writable PolicyBinding spec, if this is an Identity subject. */
export function bindingSubjectIdentityUid(binding: PolicyBinding): string | undefined {
  const selector = binding.spec?.subject?.selector;
  return selector?.case === "identity" ? selector.value.uid : undefined;
}

/**
 * PolicySets by UID. PolicyService pins each PolicyBinding reference by UID alone and serves it with an empty name,
 * so a reference finds its set, and the set's name, only here. A set recreated under the same name has a new UID and
 * does not inherit the binding.
 */
export function policySetsByUid(sets: Iterable<PolicySet>): Map<string, PolicySet> {
  const byUid = new Map<string, PolicySet>();
  for (const set of sets) if (set.identity?.uid) byUid.set(set.identity.uid, set);
  return byUid;
}

/** Rule types whose per-rule egress resolution is shown in PolicySet details. */
export function hasVisibleEgressResolution(rule: Grant): boolean {
  return rule.permission.case === "http" || rule.permission.case === "postgres";
}

/** How the egress catalog treats one http or postgres rule for the bindings a view shows. */
export type EgressRuleResolution = "resolves" | "refused" | "unavailable";

export function egressResolutionText(resolution: EgressRuleResolution): string {
  switch (resolution) {
    case "resolves":
      return "Resolves for egress";
    case "refused":
      return "Does not grant egress";
    case "unavailable":
      return "Egress resolution unavailable for this PolicySet version or binding";
  }
}
