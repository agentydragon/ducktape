import type { PolicySet } from "../../../policy/api/policy_service_pb";

/** PolicyBinding label that pins ownership to one Identity incarnation. */
export const IDENTITY_UID_LABEL = "agentplane.allegedly.works/identity-uid";

/** A PolicySet reference pins both its authored name and the referenced incarnation. */
export interface PolicySetReference {
  name: string;
  uid: string;
}

export function groupPolicySetReferences(
  references: readonly PolicySetReference[]
): Map<string, PolicySetReference & { conflicted: boolean }> {
  const byName = new Map<string, PolicySetReference & { conflicted: boolean }>();
  for (const reference of references) {
    const existing = byName.get(reference.name);
    if (existing) {
      if (existing.uid !== reference.uid) existing.conflicted = true;
    } else {
      byName.set(reference.name, { ...reference, conflicted: false });
    }
  }
  return byName;
}

export function matchesPolicySetReference(reference: PolicySetReference, policySet: PolicySet | undefined): boolean {
  const identity = policySet?.identity;
  return (
    reference.name !== "" && reference.uid !== "" && identity?.name === reference.name && identity.uid === reference.uid
  );
}

/** Rule types whose per-rule egress resolution is shown in PolicySet details. */
export function hasVisibleEgressResolution(ruleType: string): boolean {
  return ruleType === "egress" || ruleType === "postgres";
}
