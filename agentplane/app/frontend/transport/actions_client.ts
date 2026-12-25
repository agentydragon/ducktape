import type { Client } from "@connectrpc/connect";
import { ActionService } from "../../../action_service/api/contracts/action_service_pb";
import { binaryClient } from "./connect";
import { OperatorActionService } from "../../../action_service/api/contracts/operator_action_service_pb";
import { fetchWithLogin, type Fetcher } from "./client";

const path = "/upstream/actions";
export const actions: Client<typeof ActionService> = binaryClient(ActionService, path);
const operator = binaryClient(OperatorActionService, path);
// Optional display metadata must not redirect the browser on a 401.
export const previews: Client<typeof OperatorActionService> = binaryClient(OperatorActionService, path, (input, init) =>
  fetch(input, init)
);

export function actionClient(fetcher: Fetcher): Client<typeof ActionService> {
  return fetcher === fetchWithLogin ? actions : binaryClient(ActionService, path, fetcher);
}
export function operatorActions(fetcher: Fetcher = fetchWithLogin): Client<typeof OperatorActionService> {
  return fetcher === fetchWithLogin ? operator : binaryClient(OperatorActionService, path, fetcher);
}
