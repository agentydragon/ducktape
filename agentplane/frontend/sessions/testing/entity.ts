import { create, type MessageInitShape } from "@bufbuild/protobuf";

import {
  SessionViewEntitySchema,
  SessionViewItemSchema,
  SessionViewItemTextCompletionSchema,
  type SessionViewItem,
  type SessionViewEntity,
} from "../../../history_service/api/history_service_pb";
import type { ItemKind } from "../../../proto/event_pb";

export function testEntity(
  cursor: number,
  entity: MessageInitShape<typeof SessionViewEntitySchema>["entity"],
  overrides: MessageInitShape<typeof SessionViewEntitySchema> = {}
): SessionViewEntity {
  return create(SessionViewEntitySchema, {
    sessionId: "test-session",
    projectionEpoch: "test-epoch",
    entityId: `test-entity-${cursor}`,
    entityIndex: BigInt(cursor),
    cursor: BigInt(cursor),
    revisionCursor: BigInt(cursor),
    entity,
    ...overrides,
  });
}

/** A completed item unless `item` says otherwise. */
export function testItem(
  cursor: number,
  kind: ItemKind,
  item: MessageInitShape<typeof SessionViewItemSchema> = {},
  references: Pick<Partial<SessionViewItem>, "textRef" | "argumentsRef" | "outputRef"> = {}
): SessionViewEntity {
  const value = create(SessionViewItemSchema, item);
  value.kind = kind;
  value.turnId ??= "test-turn";
  if (item.completion === undefined) {
    value.completion = { case: "text", value: create(SessionViewItemTextCompletionSchema) };
  }
  Object.assign(value, references);
  return testEntity(cursor, { case: "item", value });
}
