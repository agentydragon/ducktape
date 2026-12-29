import { clone, create } from "@bufbuild/protobuf";
import type { ItemKind } from "../../proto/event_pb";
import {
  SessionViewItemSchema,
  SessionViewItemTextCompletionSchema,
  SessionViewItemToolCompletionSchema,
  SessionViewPayloadField,
  SessionViewPayloadReferenceSchema,
  type SessionViewEntity,
  type SessionViewItem,
} from "../../history_service/api/history_service_pb";
import { CONVERSATION_EPOCH } from "../sessions/testing/session_fixture";
import { entity, inSession, payloadKey, payloadBodies, viewState } from "../sessions/testing/session_rows";

interface LiveItem {
  cursor: number;
  index: number;
  item: SessionViewItem;
}

/**
 * A running session a test extends one protocol event at a time. Each event is one fold commit: the
 * rows it changes, then `changed`, which tells the session's readers. Every method returns the
 * event's cursor, which the history's projection cursor reaches once the app has applied it.
 */
export class LiveSession {
  readonly #rows: SessionViewEntity[] = [];
  readonly #items = new Map<string, LiveItem>();
  #through = 0;

  constructor(
    readonly sessionId: string,
    readonly turnId: string,
    private readonly changed: () => void
  ) {
    this.#rows.push(this.#viewState());
  }

  /** The session's entity rows in the order they were first written. */
  rows(): SessionViewEntity[] {
    return this.#rows;
  }

  itemStarted(itemId: string, kind: ItemKind, toolName = ""): number {
    if (this.#items.has(itemId)) throw new Error(`item ${itemId} already started`);
    const cursor = ++this.#through;
    const live = {
      cursor,
      index: this.#rows.length,
      item: create(SessionViewItemSchema, { kind, toolName, turnId: this.turnId }),
    };
    this.#items.set(itemId, live);
    return this.#commit(itemId, live);
  }

  textDelta(itemId: string, text: string): number {
    return this.#payload(itemId, SessionViewPayloadField.TEXT, text, "append");
  }

  toolArguments(itemId: string, argumentsJson: string): number {
    return this.#payload(itemId, SessionViewPayloadField.ARGUMENTS, argumentsJson, "replace");
  }

  toolOutputDelta(itemId: string, text: string): number {
    return this.#payload(itemId, SessionViewPayloadField.OUTPUT, text, "append");
  }

  /** A text item's final text: History keeps the streamed body when it is the same, else replaces it. */
  textCompleted(itemId: string, text: string): number {
    return this.#payload(itemId, SessionViewPayloadField.TEXT, text, "complete", (item) => {
      item.completion = { case: "text", value: create(SessionViewItemTextCompletionSchema, {}) };
    });
  }

  toolCompleted(itemId: string, output: string, succeeded: boolean): number {
    return this.#payload(itemId, SessionViewPayloadField.OUTPUT, output, "complete", (item) => {
      item.completion = { case: "tool", value: create(SessionViewItemToolCompletionSchema, { succeeded }) };
    });
  }

  #payload(
    itemId: string,
    field: SessionViewPayloadField,
    text: string,
    write: "append" | "replace" | "complete",
    finish: (item: SessionViewItem) => void = () => {}
  ): number {
    const live = this.#items.get(itemId);
    if (live === undefined) throw new Error(`item ${itemId} has not started`);
    const cursor = ++this.#through;
    const name = SessionViewPayloadField[field].toLowerCase();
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
      create(SessionViewPayloadReferenceSchema, {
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

  #reference(item: SessionViewItem, field: SessionViewPayloadField) {
    switch (field) {
      case SessionViewPayloadField.TEXT:
        return item.textRef;
      case SessionViewPayloadField.ARGUMENTS:
        return item.argumentsRef;
      case SessionViewPayloadField.OUTPUT:
        return item.outputRef;
      default:
        throw new Error(`items hold no ${SessionViewPayloadField[field]} payload`);
    }
  }

  #setReference(item: SessionViewItem, field: SessionViewPayloadField, reference: SessionViewItem["textRef"]): void {
    switch (field) {
      case SessionViewPayloadField.TEXT:
        item.textRef = reference;
        return;
      case SessionViewPayloadField.ARGUMENTS:
        item.argumentsRef = reference;
        return;
      case SessionViewPayloadField.OUTPUT:
        item.outputRef = reference;
        return;
      default:
        throw new Error(`items hold no ${SessionViewPayloadField[field]} payload`);
    }
  }

  /** Write the item's row at the commit's cursor and the view state through it, then tell readers. */
  #commit(itemId: string, live: LiveItem): number {
    this.#rows[live.index] = {
      ...entity(
        itemId,
        live.cursor,
        { case: "item", value: clone(SessionViewItemSchema, live.item) },
        { sessionId: this.sessionId }
      ),
      revisionCursor: BigInt(this.#through),
    };
    this.#rows[0] = this.#viewState();
    this.changed();
    return this.#through;
  }

  #viewState(): SessionViewEntity {
    return inSession(this.sessionId, viewState(this.#through, this.turnId));
  }
}
