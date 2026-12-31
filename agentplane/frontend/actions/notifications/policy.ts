import { timestampDate } from "@bufbuild/protobuf/wkt";

import { PolicyService } from "../../../policy/api/policy_service_pb";
import { rpcEntry } from "../rpc";
import { formatPolicyExpiry } from "../schemas/policy_expiry";
import { rpcNotification } from "./common";
import type { ActionNotificationFormatter } from "./types";

const { grantIdentityPolicyBinding: grant, revokeIdentityPolicyBinding: revoke } = PolicyService.method;

export const policyNotificationEntry: [string, ReadonlyMap<string, ActionNotificationFormatter>] = rpcEntry(
  PolicyService,
  new Map([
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
