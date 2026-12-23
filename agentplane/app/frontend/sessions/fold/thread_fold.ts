/**
 * Folds a Session's Events into the rows the thread view renders: items, confirmed inputs,
 * lifecycle segments, command summaries and the view state, with the bodies their payload
 * references name. It ports History's Go fold (`history_service/internal/threadfold`) and gives
 * the same rows for the same entries, which that fold's golden scenarios check. The rows lack what
 * History's storage assigns: a projection epoch, entity indices and chunk counts.
 *
 * The fold holds whatever entries the reader has read: a window of turns, the context before it,
 * items read by ID. They fold in cursor order. An entry that arrives below one already held, or a
 * dropped range, folds the held entries again from the first.
 */
import { clone, create, type MessageInitShape } from "@bufbuild/protobuf";

import {
  ThreadCommandOutcome,
  ThreadCommandSchema,
  ThreadEntitySchema,
  ThreadFeedStatus,
  ThreadItemSchema,
  ThreadItemTextCompletionSchema,
  ThreadItemToolCompletionSchema,
  ThreadPayloadField,
  ThreadPayloadReferenceSchema,
  type CursorRange,
  type ThreadCommand,
  type ThreadControlsSchema,
  type ThreadEntity,
  type ThreadItem,
  type ThreadPayloadReference,
} from "../../../../history_service/api/history/history_service_pb";
import { Operation, type Command } from "../../../../proto/command_pb";
import { ItemKind, RecoveryDisposition, type ConversationReconciled } from "../../../../proto/event_pb";
import type { EventEntry } from "../../../../proto/event_log_pb";

const BLOCKED_INPUT_FAILURE_REASON = "session blocked by unresolved effects";

/** An Event the fold does not model, such as a newer journal writer's. */
export class ObservationNotUnderstoodError extends Error {
  constructor(
    readonly cursor: bigint,
    observation: string
  ) {
    super(`uninterpreted semantic observation "${observation}"`);
  }
}

/** Entries that break the fold's contract, such as a command settled that was never admitted. */
export class FoldContractError extends Error {
  constructor(
    readonly cursor: bigint,
    message: string
  ) {
    super(message);
  }
}

export type FoldFailure = ObservationNotUnderstoodError | FoldContractError;

/** The error for an observation, item outcome or command operation the fold has no case for. A
 * newer writer's decodes as no case; a case this repository's proto gains fails to compile here. */
function notUnderstood(cursor: bigint, name: string, _oneof: { case: undefined }): ObservationNotUnderstoodError {
  return new ObservationNotUnderstoodError(cursor, name);
}

/** The held entries of one Session, folded. */
export class ThreadFold {
  readonly #sessionId: string;
  // Held entries in cursor order.
  #entries: EventEntry[] = [];
  readonly #held = new Set<bigint>();
  // How many of #entries are folded: all of them, unless the fold failed at the next one.
  #folded = 0;
  #state: FoldState;
  #rows: readonly ThreadEntity[] = [];

  constructor(sessionId: string) {
    this.#sessionId = sessionId;
    this.#state = new FoldState(sessionId);
  }

  /** The folded rows, in no particular order. The array changes only when an `add` or `drop`
   * changes the entries held. Once the fold has failed, the rows stay as the entries before the
   * failing one left them, and the view state reports the failure as a failed feed. */
  get rows(): readonly ThreadEntity[] {
    return this.#rows;
  }

  /** Why folding stopped at an entry; entries after it are held, not folded. */
  get failure(): FoldFailure | null {
    return this.#state.failure;
  }

  /** Holds `entries`. Entries never change, so one already held is ignored. */
  add(entries: readonly EventEntry[]): void {
    const fresh: EventEntry[] = [];
    for (const entry of entries) {
      if (this.#held.has(entry.cursor)) continue;
      this.#held.add(entry.cursor);
      fresh.push(entry);
    }
    if (fresh.length === 0) return;
    fresh.sort(byCursor);
    const last = this.#entries.at(-1);
    if (last === undefined || fresh[0].cursor > last.cursor) {
      this.#entries.push(...fresh);
    } else {
      this.#entries = [...this.#entries, ...fresh].sort(byCursor);
      this.#restart();
    }
    this.#fold();
  }

  /** Drops held entries in `ranges`, which History has settled or removed. */
  drop(ranges: readonly CursorRange[]): void {
    const dropped = (entry: EventEntry) =>
      ranges.some((range) => range.first <= entry.cursor && entry.cursor <= range.last);
    if (!this.#entries.some(dropped)) return;
    for (const entry of this.#entries.filter(dropped)) this.#held.delete(entry.cursor);
    this.#entries = this.#entries.filter((entry) => !dropped(entry));
    this.#restart();
    this.#fold();
  }

  /** The text of the referenced body revision; null unless the fold holds that revision. */
  body(reference: ThreadPayloadReference): string | null {
    const held = this.#state.bodies.get(bodyKey(reference.field, reference.ownerCursor, reference.ownerId));
    return held?.reference.revisionCursor === reference.revisionCursor &&
      held.reference.generation === reference.generation
      ? held.text
      : null;
  }

  /** The cursors of the entries that made or changed a row, ascending. */
  evidence(entity: ThreadEntity): readonly bigint[] {
    return this.#state.evidence.get(entityKey(entity.entity.case, entity.entityId))?.slice() ?? [];
  }

  #restart(): void {
    this.#state = new FoldState(this.#sessionId);
    this.#folded = 0;
  }

  #fold(): void {
    while (this.#state.failure === null && this.#folded < this.#entries.length) {
      try {
        this.#state.apply(this.#entries[this.#folded]);
        this.#folded++;
      } catch (error) {
        if (!(error instanceof ObservationNotUnderstoodError || error instanceof FoldContractError)) throw error;
        // The failing entry may have changed rows before it failed: fold the ones before it again.
        this.#state = new FoldState(this.#sessionId);
        for (const entry of this.#entries.slice(0, this.#folded)) this.#state.apply(entry);
        this.#state.failure = error;
      }
    }
    this.#rows = this.#state.rows();
  }
}

function byCursor(a: EventEntry, b: EventEntry): number {
  return a.cursor < b.cursor ? -1 : a.cursor > b.cursor ? 1 : 0;
}

function entityKey(kind: ThreadEntity["entity"]["case"], entityId: string): string {
  return `${kind}/${entityId}`;
}

// The owner's cursor and identity name a body, with the field; its revisions differ in their cursor
// and generation.
function bodyKey(field: ThreadPayloadField, ownerCursor: bigint, ownerId: string): string {
  return `${field}/${ownerCursor}/${ownerId}`;
}

interface Body {
  reference: ThreadPayloadReference;
  text: string;
}

interface ItemState {
  readonly id: string;
  readonly cursor: bigint;
  revisionCursor: bigint;
  readonly value: ThreadItem;
}

interface CommandState {
  readonly id: string;
  readonly admissionCursor: bigint;
  readonly value: ThreadCommand;
}

type ItemField = ThreadPayloadField.TEXT | ThreadPayloadField.ARGUMENTS | ThreadPayloadField.OUTPUT;

const ITEM_REFERENCE = {
  [ThreadPayloadField.TEXT]: "textRef",
  [ThreadPayloadField.ARGUMENTS]: "argumentsRef",
  [ThreadPayloadField.OUTPUT]: "outputRef",
} as const;

/** One pass of the fold over entries in cursor order: History's `threadfold.folder`, kept in memory. */
class FoldState {
  readonly bodies = new Map<string, Body>();
  readonly evidence = new Map<string, bigint[]>();
  failure: FoldFailure | null = null;
  readonly #sessionId: string;
  readonly #items = new Map<string, ItemState>();
  readonly #commands = new Map<string, CommandState>();
  // Rows by entity key. Items and commands change after they are made; the keys in #changed
  // name the rows to make again.
  readonly #rows = new Map<string, ThreadEntity>();
  readonly #changed = new Set<string>();
  readonly #controls: MessageInitShape<typeof ThreadControlsSchema> = {};
  // The last entry folded; entries start at cursor 1.
  #through = 0n;
  // The entry being folded.
  #cursor = 0n;

  constructor(sessionId: string) {
    this.#sessionId = sessionId;
  }

  apply(entry: EventEntry): void {
    this.#cursor = entry.cursor;
    const observation = entry.event?.observation ?? { case: undefined };
    switch (observation.case) {
      case "itemStarted": {
        const started = observation.value;
        if (![ItemKind.ASSISTANT_TEXT, ItemKind.REASONING, ItemKind.TOOL_CALL].includes(started.kind)) {
          throw new ObservationNotUnderstoodError(entry.cursor, "item_started.kind");
        }
        const item = this.#item(started.itemId);
        item.value.kind = started.kind;
        item.value.toolName = started.toolName;
        this.#saveItem(item);
        break;
      }
      case "textDelta":
        this.#append(observation.value.itemId, ThreadPayloadField.TEXT, observation.value.text);
        break;
      case "toolArgumentsDelta":
        this.#append(observation.value.itemId, ThreadPayloadField.ARGUMENTS, observation.value.partialJson);
        break;
      case "toolArguments":
        this.#saveItem(
          this.#complete(observation.value.itemId, ThreadPayloadField.ARGUMENTS, observation.value.argumentsJson)
        );
        break;
      case "toolOutputDelta":
        this.#append(observation.value.itemId, ThreadPayloadField.OUTPUT, observation.value.text);
        break;
      case "itemCompleted": {
        const { itemId, outcome } = observation.value;
        switch (outcome.case) {
          case "text": {
            const item = this.#complete(itemId, ThreadPayloadField.TEXT, outcome.value);
            item.value.completion = { case: "text", value: create(ThreadItemTextCompletionSchema) };
            this.#saveItem(item);
            break;
          }
          case "tool": {
            const item = this.#complete(itemId, ThreadPayloadField.OUTPUT, outcome.value.output);
            item.value.completion = {
              case: "tool",
              value: create(ThreadItemToolCompletionSchema, { succeeded: outcome.value.succeeded }),
            };
            this.#saveItem(item);
            break;
          }
          default:
            throw notUnderstood(entry.cursor, "item_completed.outcome", outcome);
        }
        break;
      }
      case "conversationReconciled":
        this.#reconcile(observation.value);
        break;
      case "harnessUserMessageConfirmed": {
        const confirmed = observation.value;
        const id = String(entry.cursor);
        this.#rows.set(
          entityKey("confirmedInput", id),
          this.#entity(id, entry.cursor, entry.cursor, {
            case: "confirmedInput",
            value: {
              harnessMessageId: confirmed.harnessMessageId,
              originCommandIds: [...confirmed.originCommandIds],
              turnId: confirmed.turnId === "" ? undefined : confirmed.turnId,
              inputRef: this.#write(
                entry.cursor,
                confirmed.harnessMessageId || `confirmed:${entry.cursor}`,
                ThreadPayloadField.CONFIRMED_INPUT,
                confirmed.text,
                false
              ),
            },
          })
        );
        for (const commandId of confirmed.originCommandIds) {
          this.#settle(commandId, ThreadCommandOutcome.EFFECTED, undefined);
        }
        this.#recordEvidence(entityKey("confirmedInput", id));
        break;
      }
      case "commandAdmitted":
        this.#admit(observation.value.command);
        break;
      case "commandFailed": {
        const failed = observation.value;
        const command = this.#command(failed.commandId).value;
        if (
          command.operation === Operation.SUBMIT_INPUT &&
          command.inputRef !== undefined &&
          command.outcome === ThreadCommandOutcome.EFFECTED &&
          command.outcomeCursor !== undefined &&
          command.outcomeCursor < entry.cursor &&
          failed.reason === BLOCKED_INPUT_FAILURE_REASON
        ) {
          // A later blocked-queue failure does not undo an input already confirmed by the harness.
          this.#recordEvidence(entityKey("command", failed.commandId));
          break;
        }
        this.#settle(failed.commandId, ThreadCommandOutcome.FAILED, failed.reason);
        break;
      }
      case "commandNoop":
        this.#settle(observation.value.commandId, ThreadCommandOutcome.NOOP, observation.value.reason);
        break;
      case "turnStarted":
        this.#lifecycle(entry);
        this.#controls.activeTurnId = observation.value.turnId;
        if (observation.value.model !== "") this.#controls.appliedModel = observation.value.model;
        break;
      case "turnCompleted": {
        const completed = observation.value;
        this.#lifecycle(entry);
        if (completed.interruptedByCommandId !== "") {
          this.#settle(completed.interruptedByCommandId, ThreadCommandOutcome.EFFECTED, undefined);
        }
        if (this.#controls.activeTurnId === completed.turnId) this.#controls.activeTurnId = undefined;
        break;
      }
      case "modelChanged":
        this.#lifecycle(entry);
        if (observation.value.commandId !== "") {
          this.#settle(observation.value.commandId, ThreadCommandOutcome.EFFECTED, undefined);
        }
        this.#controls.appliedModel = observation.value.model;
        break;
      case "reasoningEffortChanged":
        this.#lifecycle(entry);
        if (observation.value.commandId !== "") {
          this.#settle(observation.value.commandId, ThreadCommandOutcome.EFFECTED, undefined);
        }
        this.#controls.appliedReasoningEffort = observation.value.effort;
        break;
      case "harnessStarted":
        this.#lifecycle(entry);
        this.#controls.harnessState = "running";
        break;
      case "harnessExited":
        this.#lifecycle(entry);
        this.#controls.harnessState = "stopped";
        this.#controls.activeTurnId = undefined;
        break;
      case "harnessLost":
        this.#lifecycle(entry);
        this.#controls.harnessState = "lost";
        this.#controls.activeTurnId = undefined;
        break;
      case "harnessLaunchFailed":
      case "setupStarted":
      case "setupOutput":
      case "setupFinished":
      case "setupInterrupted":
        this.#lifecycle(entry);
        break;
      // These advance the view without a row.
      case "native":
      case "harnessStderr":
      case "debugCheckpoint":
      case "journalReopened":
      case "boundaryRecord":
      case "executionProgress":
        break;
      default:
        throw notUnderstood(entry.cursor, "", observation);
    }
    this.#through = entry.cursor;
  }

  rows(): ThreadEntity[] {
    for (const key of this.#changed) {
      const item = this.#items.get(key);
      if (item !== undefined) {
        this.#rows.set(
          entityKey("item", key),
          this.#entity(key, item.cursor, item.revisionCursor, {
            case: "item",
            value: clone(ThreadItemSchema, item.value),
          })
        );
        continue;
      }
      const command = this.#commands.get(key);
      if (command === undefined) throw new Error(`no item or command ${key}`);
      this.#rows.set(
        entityKey("command", key),
        this.#entity(key, command.admissionCursor, command.value.outcomeCursor || command.admissionCursor, {
          case: "command",
          value: clone(ThreadCommandSchema, command.value),
        })
      );
    }
    this.#changed.clear();
    const rows = [...this.#rows.values()];
    if (this.#through === 0n && this.failure === null) return rows;
    const through = this.#through;
    rows.push(
      this.#entity("current", through, through, {
        case: "viewState",
        value: {
          controls: { ...this.#controls },
          operational:
            this.failure === null
              ? { status: ThreadFeedStatus.ACTIVE, lastVerifiedCursor: through }
              : {
                  status: ThreadFeedStatus.FAILED,
                  lastVerifiedCursor: through,
                  feedError: { cursor: this.failure.cursor, message: this.failure.message },
                },
        },
      })
    );
    return rows;
  }

  #entity(
    entityId: string,
    cursor: bigint,
    revisionCursor: bigint,
    entity: MessageInitShape<typeof ThreadEntitySchema>["entity"]
  ): ThreadEntity {
    return create(ThreadEntitySchema, { sessionId: this.#sessionId, entityId, cursor, revisionCursor, entity });
  }

  #contract(message: string): FoldContractError {
    return new FoldContractError(this.#cursor, message);
  }

  #recordEvidence(key: string): void {
    const cursors = this.evidence.get(key);
    if (cursors === undefined) this.evidence.set(key, [this.#cursor]);
    else if (cursors.at(-1) !== this.#cursor) cursors.push(this.#cursor);
  }

  #lifecycle(entry: EventEntry): void {
    const id = String(entry.cursor);
    this.#rows.set(
      entityKey("lifecycle", id),
      this.#entity(id, entry.cursor, entry.cursor, { case: "lifecycle", value: { event: entry.event } })
    );
    this.#recordEvidence(entityKey("lifecycle", id));
  }

  #item(itemId: string): ItemState {
    if (itemId === "") throw this.#contract("empty item identity");
    let item = this.#items.get(itemId);
    if (item === undefined) {
      item = {
        id: itemId,
        cursor: this.#cursor,
        revisionCursor: this.#cursor,
        value: create(ThreadItemSchema, { turnId: this.#controls.activeTurnId }),
      };
      this.#items.set(itemId, item);
    }
    return item;
  }

  #saveItem(item: ItemState): void {
    item.revisionCursor = this.#cursor;
    this.#changed.add(item.id);
    this.#recordEvidence(entityKey("item", item.id));
  }

  #itemWrite(itemId: string, field: ItemField, text: string, appending: boolean): ItemState {
    const item = this.#item(itemId);
    item.value[ITEM_REFERENCE[field]] = this.#write(item.cursor, item.id, field, text, appending);
    return item;
  }

  #append(itemId: string, field: ItemField, text: string): void {
    this.#saveItem(this.#itemWrite(itemId, field, text, true));
  }

  // Makes an authoritative value the field's body, unless the body already holds exactly that
  // text: then only the revision moves, so a reader holding the body has nothing to fetch.
  #complete(itemId: string, field: ItemField, text: string): ItemState {
    const item = this.#item(itemId);
    const held = this.bodies.get(bodyKey(field, item.cursor, item.id));
    return held?.text === text ? this.#itemWrite(itemId, field, "", true) : this.#itemWrite(itemId, field, text, false);
  }

  // Appends to the owner's body within its generation, or replaces it with a new generation. An
  // append to no body starts one.
  #write(
    ownerCursor: bigint,
    ownerId: string,
    field: ThreadPayloadField,
    text: string,
    appending: boolean
  ): ThreadPayloadReference {
    const key = bodyKey(field, ownerCursor, ownerId);
    const held = this.bodies.get(key);
    const cursor = this.#cursor;
    if (appending && held !== undefined) {
      if (held.reference.revisionCursor === cursor) {
        // The body's revision is this entry's own write, so only an empty append leaves it as it is.
        if (text !== "") {
          throw this.#contract(
            `payload ${ThreadPayloadField[field]} of ${ownerId} already written at revision ${cursor}`
          );
        }
        return held.reference;
      }
      const reference = create(ThreadPayloadReferenceSchema, {
        ownerCursor,
        ownerId,
        field,
        revisionCursor: cursor,
        generation: held.reference.generation,
      });
      this.bodies.set(key, { reference, text: held.text + text });
      return reference;
    }
    const reference = create(ThreadPayloadReferenceSchema, {
      ownerCursor,
      ownerId,
      field,
      revisionCursor: cursor,
      generation: cursor,
    });
    this.bodies.set(key, { reference, text });
    return reference;
  }

  #command(commandId: string): CommandState {
    const command = this.#commands.get(commandId);
    if (command === undefined) throw this.#contract(`missing admitted command: ${commandId}`);
    return command;
  }

  #admit(command: Command | undefined): void {
    const commandId = command?.commandId ?? "";
    if (commandId === "") throw this.#contract("command admitted without an identity");
    if (this.#commands.has(commandId)) throw this.#contract(`duplicate command admission: ${commandId}`);
    const value = create(ThreadCommandSchema, { outcome: ThreadCommandOutcome.PENDING });
    const operation = command?.operation ?? { case: undefined };
    switch (operation.case) {
      case "submitInput":
        value.operation = Operation.SUBMIT_INPUT;
        value.inputRef = this.#write(
          this.#cursor,
          commandId,
          ThreadPayloadField.COMMAND_INPUT,
          operation.value.text,
          false
        );
        break;
      case "changeModel":
        value.operation = Operation.CHANGE_MODEL;
        value.requestedValue = operation.value.model;
        break;
      case "changeReasoningEffort":
        value.operation = Operation.CHANGE_REASONING_EFFORT;
        value.requestedValue = operation.value.effort;
        break;
      case "interruptTurn":
        value.operation = Operation.INTERRUPT_TURN;
        break;
      case "compact":
        value.operation = Operation.COMPACT;
        break;
      default:
        throw notUnderstood(this.#cursor, "command_admitted.operation", operation);
    }
    this.#commands.set(commandId, { id: commandId, admissionCursor: this.#cursor, value });
    this.#changed.add(commandId);
    this.#recordEvidence(entityKey("command", commandId));
  }

  #settle(commandId: string, outcome: ThreadCommandOutcome, reason: string | undefined): void {
    const command = this.#command(commandId);
    if (command.value.outcome !== ThreadCommandOutcome.PENDING) {
      throw this.#contract(`command already settled: ${commandId}`);
    }
    command.value.outcome = outcome;
    command.value.outcomeCursor = this.#cursor;
    command.value.outcomeReason = reason;
    this.#changed.add(commandId);
    this.#recordEvidence(entityKey("command", commandId));
  }

  #reconcile(reconciled: ConversationReconciled): void {
    for (const recovered of reconciled.items) {
      const disposition = recovered.disposition;
      switch (disposition) {
        case RecoveryDisposition.RETAINED:
        case RecoveryDisposition.ABSENT:
        case RecoveryDisposition.UNKNOWN:
        case RecoveryDisposition.REVISED:
          break;
        default:
          throw new ObservationNotUnderstoodError(this.#cursor, "conversation_reconciled.disposition");
      }
      let item = this.#item(recovered.itemId);
      // A reconciliation that could not tell never overrides an earlier one that could; any other
      // disposition replaces it.
      if (
        disposition === RecoveryDisposition.UNKNOWN &&
        item.value.recovery !== undefined &&
        item.value.recovery !== RecoveryDisposition.UNKNOWN
      ) {
        continue;
      }
      const content = recovered.replacement;
      if ((disposition === RecoveryDisposition.REVISED) !== (content !== undefined)) {
        throw this.#contract("revised recovery requires replacement content");
      }
      if (content !== undefined) {
        if (item.value.kind === ItemKind.TOOL_CALL) {
          this.#complete(item.id, ThreadPayloadField.ARGUMENTS, content.argumentsJson);
          item = this.#complete(item.id, ThreadPayloadField.OUTPUT, content.output);
        } else {
          item = this.#complete(item.id, ThreadPayloadField.TEXT, content.text);
        }
      }
      item.value.recovery = disposition;
      item.value.recoveryReason = recovered.reason === "" ? undefined : recovered.reason;
      this.#saveItem(item);
    }
  }
}
