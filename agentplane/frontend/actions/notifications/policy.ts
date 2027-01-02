import { timestampDate } from "@bufbuild/protobuf/wkt";

import { PolicyService } from "../../../policy/api/policy_service_pb";
import {
  getEgressCredentialRead,
  getIdentityRead,
  getPolicyBindingRead,
  getPolicySetRead,
  listPolicyBindingsRead,
  listPolicySetNamesRead,
  resolvePolicySetReferencesRead,
} from "../reads/policy";
import { rpcEntry } from "../rpc";
import { formatPolicyExpiry } from "../schemas/policy_expiry";
import { readDecision, rpcNotification } from "./common";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

const { grantIdentityPolicyBinding: grant, revokeIdentityPolicyBinding: revoke } = PolicyService.method;
const methods = PolicyService.method;

export const policyEntry = <T>(handlers: T): [string, T] => rpcEntry(PolicyService, handlers);

export const policyNotificationEntry: [string, ReadonlyMap<string, ActionNotificationFormatter>] = rpcEntry(
  PolicyService,
  new Map([
    rpcNotification(methods.listPolicySetNames, () => "List PolicySets"),
    rpcNotification(methods.getPolicySet, ({ name }) => `Read PolicySet ${name}`),
    rpcNotification(methods.resolvePolicySetReferences, () => "Find PolicySet UIDs"),
    rpcNotification(methods.getPolicyBinding, ({ name }) => `Read PolicyBinding ${name}`),
    rpcNotification(methods.listPolicyBindings, () => "List PolicyBindings"),
    rpcNotification(methods.getEgressCredential, ({ name }) => `Read egress credential definition ${name}`),
    rpcNotification(methods.getIdentity, ({ name }) => (name ? `Read Identity ${name}` : "Read Identity")),
    rpcNotification(grant, ({ identityName, identityUid, policySets, expiresAt }) => {
      const expiry = expiresAt ? formatPolicyExpiry(timestampDate(expiresAt)) : "revoked";
      return `Grant ${policySets.join(", ")} to ${identityName || identityUid} until ${expiry}`;
    }),
    rpcNotification(
      revoke,
      ({ identityName, identityUid, bindingName, bindingUid }) =>
        `Remove binding ${bindingName || bindingUid} from ${identityName || identityUid}`
    ),
  ])
);

const reads = [
  listPolicySetNamesRead,
  getPolicySetRead,
  resolvePolicySetReferencesRead,
  getPolicyBindingRead,
  listPolicyBindingsRead,
  getEgressCredentialRead,
  getIdentityRead,
];

export function policyReadDecision(name: string, input: unknown): ActionReadDecision {
  return readDecision(reads, name, input, "not-read");
}
