import type { Credential } from "../../../egress/api/rules/egress_rules_pb";
import type { PolicyBinding, PolicySet } from "../../../policy/v1/policy_service_pb";
import { groupPolicySetReferences, matchesPolicySetReference } from "../policy/metadata";

/**
 * The Kubernetes ServiceAccounts a set of bindings lets its subject act as: each egress rule's
 * credential that impersonates one. `complete` is false while a pinned set or credential is missing,
 * has been replaced, or is not in view, since what it would reach is then unknown.
 */
export interface KubernetesAccounts {
  accounts: string[];
  complete: boolean;
}

export function kubernetesAccounts(
  bindings: readonly PolicyBinding[],
  sets: ReadonlyMap<string, PolicySet>,
  credentials: ReadonlyMap<string, Credential> | null
): KubernetesAccounts {
  const accounts = new Set<string>();
  let complete = true;
  for (const binding of bindings) {
    const references = binding.spec?.policySetRefs ?? [];
    if (references.length === 0) {
      complete = false;
      continue;
    }
    for (const reference of references) {
      if (!reference.name || !reference.uid) {
        complete = false;
      }
    }
    for (const [name, reference] of groupPolicySetReferences(references)) {
      if (reference.conflicted || !reference.uid) {
        complete = false;
        continue;
      }
      const set = sets.get(name);
      if (!set || !matchesPolicySetReference(reference, set)) {
        complete = false;
        continue;
      }
      for (const rule of set.spec?.rules ?? []) {
        if (rule.type !== "egress" || !rule.credentialRef) continue;
        const reference = rule.credentialRef;
        if (!reference.uid) {
          complete = false;
          continue;
        }
        const credential = credentials?.get(reference.name);
        if (!credential?.uid || credential.uid !== reference.uid) {
          complete = false;
          continue;
        }
        const account = credential.kubernetesServiceAccount;
        if (account) accounts.add(`${account.namespace}/${account.name}`);
      }
    }
  }
  return { accounts: [...accounts].sort(), complete };
}
