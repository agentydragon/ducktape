import { ActionService } from "../../../action_service/api/action_service_pb";
import { referenceText } from "../../references/names";
import { rpcEntry } from "../rpc";
import { identityReference, rpcNotification } from "./common";
import type { ActionNotificationFormatter } from "./types";

export const auditReadsNotification: [string, ReadonlyMap<string, ActionNotificationFormatter>] = rpcEntry(
  ActionService,
  new Map([
    rpcNotification(ActionService.method.getActionPolicy, async ({ identityUid }, records) =>
      identityUid
        ? `Read Action policy of ${await identityReference(identityUid, records)}`
        : "Read the acting Identity’s Action policy"
    ),
    rpcNotification(
      ActionService.method.listActionRequestEvents,
      ({ requestId }) => `Read events of ${referenceText("Action request", requestId)}`
    ),
    rpcNotification(ActionService.method.queryActionRequests, ({ group, name }) =>
      group ? `Find requests for ${name ? `${group}/${name}` : `the ${group} group`}` : "Find Action requests"
    ),
  ])
);
