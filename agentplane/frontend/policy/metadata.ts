import { create } from "@bufbuild/protobuf";

import {
  EnvironmentAccess_Operation,
  SessionAccess_Operation,
  RuleSchema,
  ActionPolicySchema,
  type ActionPolicy,
  type Rule,
} from "../../policy/api/policy_types_pb";
import type { PolicyBinding, PolicySet } from "../../policy/api/policy_service_pb";

/** PolicyBinding label that pins ownership to one Identity incarnation. */
export const IDENTITY_UID_LABEL = "agentplane.allegedly.works/identity-uid";

/** Retired or mixed Environment ownership must never fall back to the Identity label. */
export function unsupportedEnvironmentOwner(binding: PolicyBinding): boolean {
  if (binding.environmentOwner) return !binding.environmentOwner.uid || binding.ownerReferences.length !== 0;
  return binding.ownerReferences.some((owner) => owner.kind === "Sandbox");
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
export function hasVisibleEgressResolution(ruleType: string): boolean {
  return ruleType === "egress" || ruleType === "postgres";
}

// Keep the display vocabulary stable across mixed PolicyService versions.
function displayPolicy(policy: ActionPolicy): ActionPolicy {
  const evaluator = policy.evaluator;
  const shared = { actions: policy.actions, executionProfileId: policy.executionProfileId };
  switch (evaluator.case) {
    case "callerIdentity":
      return create(ActionPolicySchema, { type: "caller_identity" });
    case "exactActions":
      return create(ActionPolicySchema, { ...shared, type: "exact_actions" });
    case "argumentSchema":
      return create(ActionPolicySchema, { ...shared, type: "argument_schema", schema: evaluator.value });
    case "githubRepository":
      return create(ActionPolicySchema, {
        ...shared,
        type: "github_repository",
        owner: evaluator.value.owner,
        repository: evaluator.value.repository,
      });
    case "githubPublicRepository":
      return create(ActionPolicySchema, { ...shared, type: "github_public_repository" });
    case "homeAssistantEntityControl":
      return create(ActionPolicySchema, {
        ...shared,
        type: "home_assistant_entity_control",
        entities: evaluator.value.entities,
      });
    case undefined:
      return policy;
  }
}

/** Preserve catalog positions when displaying egress diagnostics. */
export function displayRules(set: PolicySet): Rule[] {
  if (!set.spec) return [];
  return set.spec.grants.map(({ permission: p }) => {
    switch (p.case) {
      case "http":
        return create(RuleSchema, {
          type: "egress",
          hosts: p.value.hosts,
          paths: p.value.paths,
          methods: p.value.methods,
          clusterInternal: p.value.clusterInternal,
          credentialRef: p.value.credentialRef,
        });
      case "autoApprove":
        return create(RuleSchema, { type: "action_auto_approve", policy: displayPolicy(p.value) });
      case "sendMessage":
        return create(RuleSchema, { type: "session_inbox_access", operations: ["send_message"], targets: p.value });
      case "readStoragePoolInventory":
        return create(RuleSchema, { type: "storage_pool", operations: ["read"] });
      case "session":
        return create(RuleSchema, {
          type: "session_access",
          targetIdentity: p.value.targetIdentity,
          operations: p.value.operations.map(
            (op) => SessionAccess_Operation[op]?.replace(/^OPERATION_/, "").toLowerCase() ?? String(op)
          ),
        });
      case "environment":
        return create(RuleSchema, {
          type: "environment",
          environments: p.value.environments,
          operations: p.value.operations.map(
            (op) => EnvironmentAccess_Operation[op]?.replace(/^OPERATION_/, "").toLowerCase() ?? String(op)
          ),
        });
      case "postgres":
        return create(RuleSchema, {
          type: "postgres",
          credentialRef: p.value.credentialRef,
          postgres: p.value.endpoint,
        });
      case "git":
        return create(RuleSchema, {
          type: "gitSmartHttp",
          credentialRef: p.value.credentialRef,
          gitSmartHttp: p.value.repository,
        });
      case "github":
        return create(RuleSchema, {
          type: "githubApi",
          credentialRef: p.value.credentialRef,
          githubApi: p.value.repository,
        });
      default:
        return create(RuleSchema, { type: "unknown" });
    }
  });
}
