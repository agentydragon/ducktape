import { create } from "@bufbuild/protobuf";
import type { ItemKind } from "../../../proto/event_pb";
import {
  ThreadItemSchema,
  ThreadItemTextCompletionSchema,
  ThreadItemToolCompletionSchema,
  ThreadPayloadField,
  ThreadPayloadReferenceSchema,
  type ThreadItem,
} from "../../../history_service/api/history/history_service_pb";
import { publishChunk, publishEntityWrites, type EntityWrite } from "./electric_fixtures";
import { CONVERSATION_EPOCH } from "./thread_fixture";
import { entity, payloadKey, payloadBodies, viewState } from "./thread_rows";

interface LiveItem {
  cursor: number;
  index: number;
  item: ThreadItem;
}

/**
 * A running thread a test extends one protocol event at a time. Each event is one fold commit, as
 * History writes it: the rows it changes reach later subset reads and the thread's open shapes.
 * Every method returns the event's cursor, which the history's projection cursor reaches once the
 * app has applied it.
 */
export class LiveThread {
  readonly #rows: Record<string, unknown>[] = [];
  readonly #items = new Map<string, LiveItem>();
  #through = 0;

  constructor(
    readonly threadId: string,
    readonly turnId: string
  ) {
    this.#rows.push(this.#viewState());
  }

  /** The thread's entity rows in the order History first wrote them. */
  rows(): Record<string, unknown>[] {
    return this.#rows;
  }

  itemStarted(itemId: string, kind: ItemKind, toolName = ""): number {
    if (this.#items.has(itemId)) throw new Error(`item ${itemId} already started`);
    const cursor = ++this.#through;
    const live = {
      cursor,
      index: this.#rows.length,
      item: create(ThreadItemSchema, { kind, toolName, turnId: this.turnId }),
    };
    this.#items.set(itemId, live);
    this.#rows.push({});
    return this.#commit(itemId, live, "insert");
  }

  textDelta(itemId: string, text: string): number {
    return this.#payload(itemId, ThreadPayloadField.TEXT, text, "append");
  }

  toolArguments(itemId: string, argumentsJson: string): number {
    return this.#payload(itemId, ThreadPayloadField.ARGUMENTS, argumentsJson, "replace");
  }

  toolOutputDelta(itemId: string, text: string): number {
    return this.#payload(itemId, ThreadPayloadField.OUTPUT, text, "append");
  }

  /** A text item's final text: History keeps the streamed body when it is the same, else replaces it. */
  textCompleted(itemId: string, text: string): number {
    return this.#payload(itemId, ThreadPayloadField.TEXT, text, "complete", (item) => {
      item.completion = { case: "text", value: create(ThreadItemTextCompletionSchema, {}) };
    });
  }

  toolCompleted(itemId: string, output: string, succeeded: boolean): number {
    return this.#payload(itemId, ThreadPayloadField.OUTPUT, output, "complete", (item) => {
      item.completion = { case: "tool", value: create(ThreadItemToolCompletionSchema, { succeeded }) };
    });
  }

  #payload(
    itemId: string,
    field: ThreadPayloadField,
    text: string,
    write: "append" | "replace" | "complete",
    finish: (item: ThreadItem) => void = () => {}
  ): number {
    const live = this.#items.get(itemId);
    if (live === undefined) throw new Error(`item ${itemId} has not started`);
    const cursor = ++this.#through;
    const name = ThreadPayloadField[field].toLowerCase();
    const reference = this.#reference(live.item, field);
    const held =
      reference === undefined
        ? null
        : payloadBodies.get(payloadKey(itemId, name, String(reference.generation)))!.chunks.join("");
    // A completion repeating the streamed body is an empty append: a new revision, no new chunk.
    const kept = write === "complete" && held === text;
    const base = write === "append" || kept ? reference : undefined;
    const generation = base === undefined ? cursor : Number(base.generation);
    if (!kept) publishChunk(this.threadId, { cursor: live.cursor, id: itemId }, name, generation, text);
    const chunks = payloadBodies.get(payloadKey(itemId, name, String(generation)))?.chunks.length ?? 0;
    this.#setReference(
      live.item,
      field,
      create(ThreadPayloadReferenceSchema, {
        projectionEpoch: CONVERSATION_EPOCH,
        ownerCursor: BigInt(live.cursor),
        ownerId: itemId,
        field,
        generation: BigInt(generation),
        revisionCursor: BigInt(cursor),
        chunkCount: BigInt(chunks),
      })
    );
    finish(live.item);
    return this.#commit(itemId, live, "update");
  }

  #reference(item: ThreadItem, field: ThreadPayloadField) {
    switch (field) {
      case ThreadPayloadField.TEXT:
        return item.textRef;
      case ThreadPayloadField.ARGUMENTS:
        return item.argumentsRef;
      case ThreadPayloadField.OUTPUT:
        return item.outputRef;
      default:
        throw new Error(`items hold no ${ThreadPayloadField[field]} payload`);
    }
  }

  #setReference(item: ThreadItem, field: ThreadPayloadField, reference: ThreadItem["textRef"]): void {
    switch (field) {
      case ThreadPayloadField.TEXT:
        item.textRef = reference;
        return;
      case ThreadPayloadField.ARGUMENTS:
        item.argumentsRef = reference;
        return;
      case ThreadPayloadField.OUTPUT:
        item.outputRef = reference;
        return;
      default:
        throw new Error(`items hold no ${ThreadPayloadField[field]} payload`);
    }
  }

  /** Write the item's row at the commit's cursor and the view state through it, then publish both. */
  #commit(itemId: string, live: LiveItem, operation: "insert" | "update"): number {
    const row = {
      ...entity(itemId, live.cursor, { case: "item", value: live.item }, { threadId: this.threadId }),
      revision_cursor: String(this.#through),
    };
    this.#rows[live.index] = row;
    this.#rows[0] = this.#viewState();
    const writes: EntityWrite[] = [
      { operation, row, index: live.index },
      { operation: "update", row: this.#rows[0], index: 0 },
    ];
    publishEntityWrites(this.threadId, writes);
    return this.#through;
  }

  #viewState(): Record<string, unknown> {
    return { ...viewState(this.#through, this.turnId), thread_id: this.threadId };
  }
}
