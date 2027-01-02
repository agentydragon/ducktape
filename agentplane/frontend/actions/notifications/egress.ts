import { EgressAdminService } from "../../../egress/api/egress_admin_pb";
import { EgressRulesService } from "../../../egress/api/egress_rules_pb";
import { rpcEntry } from "../rpc";
import { identityReference, rpcNotification } from "./common";
import type { ActionNotificationFormatter } from "./types";

export const egressAdminReadsNotification: [string, ReadonlyMap<string, ActionNotificationFormatter>] = rpcEntry(
  EgressAdminService,
  new Map([
    rpcNotification(EgressAdminService.method.getHealth, () => "Read egress health"),
    rpcNotification(EgressAdminService.method.listDecisions, async ({ filter }, records) => {
      const scope = filter?.scope;
      switch (scope?.case) {
        case "identityUid":
          return `List egress decisions for ${await identityReference(scope.value, records)}`;
        case "subject":
          return `List egress decisions for ServiceAccount ${scope.value.namespace}/${scope.value.name}`;
        case "unauthenticated":
          return "List unauthenticated egress refusals";
        default:
          return "List egress decisions";
      }
    }),
  ])
);

export const egressRulesReadsNotification: [string, ReadonlyMap<string, ActionNotificationFormatter>] = rpcEntry(
  EgressRulesService,
  new Map([
    rpcNotification(EgressRulesService.method.getRules, () => "Read effective egress rules for the acting Identity"),
  ])
);
