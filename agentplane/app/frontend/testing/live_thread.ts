import { clone, create } from "@bufbuild/protobuf";
import type { ItemKind } from "../../../proto/event_pb";
import {
  ThreadItemSchema,
  ThreadItemTextCompletionSchema,
  ThreadItemToolCompletionSchema,
  ThreadPayloadField,
  ThreadPayloadReferenceSchema,
  type ThreadEntity,
  type ThreadItem,
} from "../../../history_service/api/history/history_service_pb";
import { CONVERSATION_EPOCH } from "./thread_fixture";
import { entity, inThread, payloadKey, payloadBodies, viewState } from "./thread_rows";

interface LiveItem {
  cursor: number;
  index: number;
  item: ThreadItem;
}

/**
 * A running thread a test extends one protocol event at a time. Each event is one fold commit: the
 * rows it changes, then `changed`, which tells the thread's readers. Every method returns the
 * event's cursor, which the history's projection cursor reaches once the app has applied it.
 */
export class LiveThread {
  readonly #rows: ThreadEntity[] = [];
  readonly #items = new Map<string, LiveItem>();
  #through = 0;

  constructor(
    readonly threadId: string,
    readonly turnId: string,
    private readonly changed: () => void
  ) {
    this.#rows.push(this.#viewState());
  }

  /** The thread's entity rows in the order they were first written. */
  rows(): ThreadEntity[] {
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
    return this.#commit(itemId, live);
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
    if (!kept) {
      const key = payloadKey(itemId, name, String(generation));
      const body = payloadBodies.get(key) ?? { ownerCursor: live.cursor, chunks: [] };
      payloadBodies.set(key, body);
      body.chunks.push(text);
    }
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
    return this.#commit(itemId, live);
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

  /** Write the item's row at the commit's cursor and the view state through it, then tell readers. */
  #commit(itemId: string, live: LiveItem): number {
    this.#rows[live.index] = {
      ...entity(
        itemId,
        live.cursor,
        { case: "item", value: clone(ThreadItemSchema, live.item) },
        { threadId: this.threadId }
      ),
      revisionCursor: BigInt(this.#through),
    };
    this.#rows[0] = this.#viewState();
    this.changed();
    return this.#through;
  }

  #viewState(): ThreadEntity {
    return inThread(this.threadId, viewState(this.#through, this.turnId));
  }
}
