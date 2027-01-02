import { ActionService } from "../../../action_service/api/action_service_pb";
import { rpcEntry } from "../rpc";
import { rpcNotification } from "./common";
import type { ActionNotificationFormatter } from "./types";

export const auditReadsNotification: [string, ReadonlyMap<string, ActionNotificationFormatter>] = rpcEntry(
  ActionService,
  new Map([
    rpcNotification(ActionService.method.getActionPolicy, ({ identityUid }) =>
      identityUid ? `Read Action policy of Identity ${identityUid}` : "Read the acting Identity’s Action policy"
    ),
    rpcNotification(
      ActionService.method.listActionRequestEvents,
      ({ requestId }) => `Read events of Action request ${requestId}`
    ),
    rpcNotification(ActionService.method.queryActionRequests, ({ group, name }) =>
      group ? `Find requests for ${name ? `${group}/${name}` : `the ${group} group`}` : "Find Action requests"
    ),
  ])
);
