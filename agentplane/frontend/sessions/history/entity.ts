import { create } from "@bufbuild/protobuf";
import {
  EntityKeySchema,
  type EntityKey,
  SessionViewEntityKind,
  type SessionViewEntity,
} from "../../../history_service/api/history_service_pb";

export function sessionViewEntityKind(entity: SessionViewEntity): SessionViewEntityKind {
  switch (entity.entity.case) {
    case "viewState":
      return SessionViewEntityKind.VIEW_STATE;
    case "item":
      return SessionViewEntityKind.ITEM;
    case "confirmedInput":
      return SessionViewEntityKind.CONFIRMED_INPUT;
    case "lifecycle":
      return SessionViewEntityKind.LIFECYCLE;
    case "command":
      return SessionViewEntityKind.COMMAND;
    case undefined:
      throw new Error("Session view entity has no oneof variant.");
  }
}

export function sessionViewEntityKey(entity: SessionViewEntity): EntityKey {
  return create(EntityKeySchema, { entityKind: sessionViewEntityKind(entity), entityId: entity.entityId });
}

export function sessionViewEntityTurnId(entity: SessionViewEntity): string | null {
  switch (entity.entity.case) {
    case "item":
      return entity.entity.value.turnId ?? null;
    case "confirmedInput":
      return entity.entity.value.turnId ?? null;
    default:
      return null;
  }
}
