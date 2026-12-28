import type { Credential } from "../../egress/api/egress_rules_pb";
import type { PolicyBinding, PolicySet } from "../../policy/api/policy_service_pb";
import { displayRules, unsupportedEnvironmentOwner } from "../policy/metadata";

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
  setsByUid: ReadonlyMap<string, PolicySet>,
  credentials: ReadonlyMap<string, Credential> | null
): KubernetesAccounts {
  const accounts = new Set<string>();
  let complete = true;
  for (const binding of bindings) {
    const references = binding.spec?.policySetRefs ?? [];
    if (references.length === 0 || unsupportedEnvironmentOwner(binding)) {
      complete = false;
      continue;
    }
    for (const uid of new Set(references.map((reference) => reference.uid))) {
      const set = setsByUid.get(uid);
      if (!set) {
        complete = false;
        continue;
      }
      for (const rule of displayRules(set)) {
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
