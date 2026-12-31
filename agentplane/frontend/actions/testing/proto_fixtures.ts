import { create, fromJson, type JsonObject } from "@bufbuild/protobuf";
import { TimestampSchema } from "@bufbuild/protobuf/wkt";

import {
  ActionIdentitySchema,
  ActionRequestSchema,
  ActionState,
  type ActionRequest,
} from "../../../action_service/api/action_service_pb";

/** A typed request fixture for the Action Service tests. */
export function actionRequest(fields: {
  action: { group: string; name: string };
  arguments: JsonObject;
  title: string;
  description?: string | null;
  presentationContract?: string;
  /** The full method a reflected RPC's request records. */
  rpcMethod?: string;
}): ActionRequest {
  return create(ActionRequestSchema, {
    id: "00000000-0000-4000-8000-000000000001",
    action: create(ActionIdentitySchema, fields.action),
    arguments: fields.arguments,
    presentationContract: fields.presentationContract ?? "",
    rpcMethod: fields.rpcMethod ?? "",
    title: fields.title,
    description: fields.description ?? undefined,
    caller: { namespace: "test-namespace", name: "test-account" },
    state: ActionState.DECISION_PENDING,
    version: 1n,
    createdAt: fromJson(TimestampSchema, "2026-10-09T12:00:00Z"),
    updatedAt: fromJson(TimestampSchema, "2026-10-09T12:00:00Z"),
  });
}
