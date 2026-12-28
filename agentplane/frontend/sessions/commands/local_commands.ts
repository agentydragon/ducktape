import { create, equals, fromBinary, toBinary } from "@bufbuild/protobuf";

import { CommandSchema, Operation, type Command } from "../../../proto/command_pb";
import { EventEntrySchema, type EventEntry } from "../../../proto/event_log_pb";
import {
  DispatchSchema,
  type BatchGetDispatchesResponse_Result,
  type Dispatch,
} from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";

import { normalizeDeliveryState } from "../dispatcher_client";
import type { StreamConnection } from "../../transport/stream_reader";

/** A typed operation retained for lost-response recovery; Command protobuf belongs to the journal. */
type PlainOperation =
  | { case: "submitInput"; value: { text: string } }
  | { case: "changeModel"; value: { model: string } }
  | { case: "changeReasoningEffort"; value: { effort: string } }
  | { case: "interruptTurn"; value: { turnId: string } };

export type PendingCommand = {
  commandId: string;
  operation: PlainOperation | Command["operation"];
};

const storedOperation = {
  submitInput: Operation.SUBMIT_INPUT,
  changeModel: Operation.CHANGE_MODEL,
  changeReasoningEffort: Operation.CHANGE_REASONING_EFFORT,
  interruptTurn: Operation.INTERRUPT_TURN,
  compact: Operation.COMPACT,
};

export function sameCommand(left: PendingCommand, right: PendingCommand): boolean {
  return equals(CommandSchema, create(CommandSchema, left), create(CommandSchema, right));
}

export interface LocalCommand {
  command: PendingCommand;
  submittedAt: number;
  /** Persisted before an HTTP attempt. */
  attempted: boolean;
  /** HTTP admission evidence can be ahead of the consumed Event prefix. It never advances it. */
  admission: EventEntry | null;
  /** Dispatcher state is durable queue evidence, not proof of a harness effect. */
  dispatch: Dispatch | null;
}

export interface LocalCommandSnapshot {
  commands: LocalCommand[];
  /** Inputs whose admission is projected but whose referenced echo body has not arrived yet. */
  inputEchoes: Array<{ commandId: string; text: string }>;
  error: string | null;
  /** How the watch of commands still queued or delivering stands, null while none is watched. */
  dispatchWatch: DispatchWatchStanding | null;
  /** Sticky warning that an older Dispatcher cursor crossed the retained compatibility floor. */
  dispatchWatchCoverageLost: boolean;
}

/** Until a connection applies a checkpoint it stands as connecting, so the commands' states may be out of date. */
export interface DispatchWatchStanding {
  connection: StreamConnection;
  /** Whether the watch has applied a checkpoint: before that, the states shown are the ones stored earlier. */
  confirmed: boolean;
}

export const MAX_RETAINED_COMMANDS = 128;

export function canonicalDispatchCommandIds(commandIds: readonly string[]): string[] {
  return [...new Set(commandIds)].sort((left, right) => (left < right ? -1 : left > right ? 1 : 0));
}

interface CommandRow {
  sessionId: string;
  commandId: string;
  submittedAt: number;
  attempted: boolean;
  command: Uint8Array;
  admission: Uint8Array | null;
  dispatch: Uint8Array | null;
}
interface Echo {
  commandId: string;
  text: string;
}
interface WatchCursor {
  commandIds: string[];
  token: string | null;
}
interface WatchState extends WatchCursor {
  // Keep the latest cursor in the original fields for older tabs. Only retain siblings of the current partition.
  siblings?: WatchCursor[];
  coverageLost: boolean;
}
interface Outbox {
  pending: Map<string, LocalCommand>;
  echoes: Map<string, Echo>;
  watch: WatchState;
  copies: Map<string, LocalCommand | Echo>;
}

function decode(row: CommandRow): LocalCommand {
  const command = fromBinary(CommandSchema, row.command);
  if (
    !command.operation.case ||
    !command.commandId ||
    command.commandId !== row.commandId ||
    typeof row.attempted !== "boolean" ||
    !Number.isFinite(row.submittedAt)
  )
    throw new Error("Invalid locally retained command");
  const admission = row.admission === null ? null : fromBinary(EventEntrySchema, row.admission);
  const dispatch = row.dispatch === null ? null : fromBinary(DispatchSchema, row.dispatch);
  if (admission) checkAdmission(command, admission);
  if (dispatch) {
    dispatch.state = normalizeDeliveryState(dispatch.state);
    if (dispatch.commandId !== row.commandId || dispatch.sessionId !== row.sessionId)
      throw new Error("Invalid locally retained Dispatcher state");
    if (dispatch.admission) checkAdmission(command, dispatch.admission);
  }
  return { command, attempted: row.attempted, submittedAt: row.submittedAt, admission, dispatch };
}

function encode(sessionId: string, value: LocalCommand): CommandRow {
  return {
    sessionId,
    commandId: value.command.commandId,
    submittedAt: value.submittedAt,
    attempted: value.attempted,
    command: toBinary(CommandSchema, create(CommandSchema, value.command)),
    admission: value.admission ? toBinary(EventEntrySchema, value.admission) : null,
    dispatch: value.dispatch ? toBinary(DispatchSchema, value.dispatch) : null,
  };
}

function checkAdmission(command: PendingCommand, admission: EventEntry): void {
  const observation = admission.event?.observation;
  if (
    admission.cursor < 1n ||
    !admission.origin?.sourceId ||
    admission.origin.sequence !== admission.cursor ||
    observation?.case !== "commandAdmitted" ||
    !observation.value.command ||
    !equals(CommandSchema, create(CommandSchema, command), observation.value.command)
  ) {
    throw new Error(`Admission does not confirm command ${command.commandId}`);
  }
}

// This database owns unsent input. History cache eviction must never remove it.
const stores = ["pending_commands", "input_echoes", "dispatch_watch_cursors"];
const databases = new WeakMap<IDBFactory, Promise<IDBDatabase>>();
function openChannel(): BroadcastChannel | undefined {
  try {
    return typeof BroadcastChannel === "undefined" ? undefined : new BroadcastChannel("agentplane-command-recovery");
  } catch {
    // Tabs also refresh on focus when the browser blocks messaging.
    return undefined;
  }
}

function database(): Promise<IDBDatabase> {
  const factory = indexedDB;
  let opened = databases.get(factory);
  if (!opened) {
    opened = new Promise<IDBDatabase>((resolve, reject) => {
      const request = factory.open("agentplane-command-recovery", 1);
      request.onupgradeneeded = () => {
        const db = request.result;
        for (const name of ["pending_commands", "input_echoes"]) {
          const table = db.createObjectStore(name, { keyPath: ["sessionId", "commandId"] });
          table.createIndex("session", "sessionId");
        }
        db.createObjectStore("dispatch_watch_cursors", { keyPath: "sessionId" });
      };
      request.onerror = () => reject(request.error);
      request.onsuccess = () => {
        const db = request.result;
        db.onversionchange = () => {
          db.close();
          databases.delete(factory);
        };
        db.onclose = () => databases.delete(factory);
        resolve(db);
      };
    });
    databases.set(factory, opened);
    void opened.catch(() => databases.delete(factory));
  }
  return opened;
}

function request<T>(req: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });
}

function reconcile<T>(
  store: IDBObjectStore,
  sessionId: string,
  before: Map<string, T>,
  after: Map<string, T>,
  row: (v: T) => unknown
): boolean {
  let changed = false;
  for (const id of before.keys())
    if (!after.has(id)) {
      store.delete([sessionId, id]);
      changed = true;
    }
  for (const [id, value] of after)
    if (before.get(id) !== value) {
      store.put(row(value));
      changed = true;
    }
  return changed;
}

function savedCommand(data: Outbox, id: string) {
  const copy = data.copies.get(id);
  return data.pending.get(id) ?? (copy && "command" in copy ? copy : undefined);
}

function cacheCopy(data: Outbox, id: string, value: LocalCommand | Echo) {
  if (!data.copies.has(id) && data.copies.size >= MAX_RETAINED_COMMANDS) {
    const oldest = data.copies.keys().next();
    if (!oldest.done) data.copies.delete(oldest.value);
  }
  data.copies.set(id, value);
}

export class LocalCommands {
  private snapshot: LocalCommandSnapshot = {
    commands: [],
    inputEchoes: [],
    error: null,
    dispatchWatch: null,
    dispatchWatchCoverageLost: false,
  };
  private copies = new Map<string, LocalCommand | Echo>();
  private watch: WatchState = { commandIds: [], token: null, coverageLost: false };
  private readonly listeners = new Set<() => void>();
  private channel?: BroadcastChannel;
  readonly ready: Promise<void>;

  constructor(readonly sessionId: string) {
    this.ready = this.refresh();
  }
  getSnapshot = (): LocalCommandSnapshot => this.snapshot;
  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    if (this.listeners.size === 1) {
      this.channel = openChannel();
      if (this.channel) {
        this.channel.onmessage = ({ data }) => {
          if (data === this.sessionId) void this.refresh();
        };
      }
      window.addEventListener("focus", this.onFocus);
      void this.refresh();
    }
    return () => {
      this.listeners.delete(listener);
      if (!this.listeners.size) {
        this.channel?.close();
        this.channel = undefined;
        window.removeEventListener("focus", this.onFocus);
      }
    };
  };
  private publish(patch: Partial<LocalCommandSnapshot>) {
    this.snapshot = { ...this.snapshot, ...patch };
    for (const listener of this.listeners) listener();
  }
  private onFocus = () => void this.refresh();
  private refresh = async () => {
    try {
      await this.transaction(() => undefined, true);
    } catch (error) {
      this.reportStorageFailure(error);
    }
  };
  private reportStorageFailure(error: unknown) {
    this.publish({ error: String(error) });
  }

  // Read the bounded Session outbox and apply the change in the same transaction.
  // Only changed records are written. Never await network or timers while it is active.
  private async transaction<T>(apply: (data: Outbox) => T, reading = false): Promise<T> {
    const db = await database();
    const tx = db.transaction(stores, reading ? "readonly" : "readwrite");
    const done = new Promise<void>((resolve, reject) => {
      tx.oncomplete = () => resolve();
      tx.onabort = () => reject(tx.error ?? new Error("Command storage transaction aborted"));
    });
    const pending = tx.objectStore("pending_commands");
    const echoes = tx.objectStore("input_echoes");
    const cursors = tx.objectStore("dispatch_watch_cursors");
    const sessionId = this.sessionId;
    try {
      const [rows, inputs, saved] = await Promise.all([
        request<CommandRow[]>(pending.index("session").getAll(sessionId)),
        request<Echo[]>(echoes.index("session").getAll(sessionId)),
        request<WatchState | undefined>(cursors.get(sessionId)),
      ]);
      const known = new Map(this.snapshot.commands.map((v) => [v.command.commandId, v.admission]));
      const commands = new Map<string, LocalCommand>();
      for (const row of rows) {
        const value = decode(row);
        const admission = known.get(row.commandId);
        if (admission) {
          checkAdmission(value.command, admission);
          if (value.admission && !equals(EventEntrySchema, admission, value.admission))
            throw new Error("Conflicting command admission evidence");
          value.admission = admission;
        }
        commands.set(row.commandId, value);
      }
      const texts = new Map(inputs.map(({ commandId, text }) => [commandId, { commandId, text }]));
      const watch = saved ?? { commandIds: [], token: null, coverageLost: false };
      const data: Outbox = { pending: new Map(commands), echoes: new Map(texts), watch, copies: new Map(this.copies) };
      for (const id of [...commands.keys(), ...texts.keys()]) data.copies.delete(id);
      const result = apply(data);
      const wroteCommands = reconcile(pending, sessionId, commands, data.pending, (v) => encode(sessionId, v));
      const wroteEchoes = reconcile(echoes, sessionId, texts, data.echoes, (v) => ({ ...v, sessionId }));
      if (data.watch !== watch) cursors.put({ ...data.watch, sessionId });
      await done;
      this.watch = data.watch;
      const changed = wroteCommands || wroteEchoes || watch !== data.watch;
      if (
        reading ||
        changed ||
        this.copies.size !== data.copies.size ||
        [...data.copies].some(([k, v]) => this.copies.get(k) !== v)
      ) {
        this.copies = data.copies;
        const next = [...data.pending.values()];
        const inputEchoes = [...data.echoes.values()];
        for (const value of data.copies.values()) {
          if ("command" in value) next.push(value);
          else inputEchoes.push(value);
        }
        next.sort((a, b) => a.submittedAt - b.submittedAt || a.command.commandId.localeCompare(b.command.commandId));
        inputEchoes.sort((a, b) => a.commandId.localeCompare(b.commandId));
        this.publish({
          commands: next,
          inputEchoes,
          error: null,
          dispatchWatchCoverageLost: this.snapshot.dispatchWatchCoverageLost || data.watch.coverageLost,
        });
      }
      if (changed) {
        const sender = this.channel ?? openChannel();
        try {
          sender?.postMessage(sessionId);
        } catch {
          // A failed notification cannot undo the completed transaction.
        } finally {
          if (!this.channel) sender?.close();
        }
      }
      return result;
    } catch (error) {
      try {
        tx.abort();
      } catch {
        /* Already aborted by IndexedDB. */
      }
      await done.catch(() => undefined);
      throw error;
    }
  }

  remember(command: PendingCommand): Promise<LocalCommand> {
    return this.transaction((data) => {
      const id = command.commandId;
      const existing = savedCommand(data, id);
      if (existing) {
        if (!sameCommand(existing.command, command))
          throw new Error("A local command id cannot be reused with a different payload");
        return existing;
      }
      if (data.echoes.has(id) || data.copies.has(id)) throw new Error("Command already admitted");
      if (data.pending.size + data.echoes.size >= MAX_RETAINED_COMMANDS)
        throw new Error(
          "Wait for retained commands to finish before submitting another (maximum " + MAX_RETAINED_COMMANDS + ")"
        );
      const value: LocalCommand = {
        command,
        attempted: false,
        submittedAt: Date.now(),
        admission: null,
        dispatch: null,
      };
      data.pending.set(id, value);
      return value;
    });
  }

  markAttempted(id: string, retryCommand?: PendingCommand): Promise<boolean> {
    return this.transaction((data) => {
      const value = data.pending.get(id);
      if (!value || value.admission || value.dispatch) return false;
      if (value.attempted) return retryCommand !== undefined && sameCommand(value.command, retryCommand);
      data.pending.set(id, { ...value, attempted: true });
      return true;
    });
  }
  async cancelUnsent(id: string): Promise<boolean> {
    try {
      return await this.transaction((data) => {
        const value = data.pending.get(id);
        return value && !value.attempted ? data.pending.delete(id) : false;
      });
    } catch (error) {
      this.reportStorageFailure(error);
      return false;
    }
  }
  ownershipCandidates(): Map<string, boolean> {
    const result = new Map<string, boolean>();
    if (this.snapshot.error) return result;
    for (const value of this.snapshot.commands)
      if (value.attempted && !this.copies.has(value.command.commandId))
        result.set(value.command.commandId, Boolean(value.dispatch || value.admission));
    for (const echo of this.snapshot.inputEchoes)
      if (!this.copies.has(echo.commandId)) result.set(echo.commandId, true);
    return result;
  }

  // Verify the original again inside the transaction that releases the browser's copy.
  async transferToDispatcher({ commandId: id, result }: BatchGetDispatchesResponse_Result): Promise<boolean> {
    if (result.case !== "dispatch") return false;
    const receipt = result.value;
    const original = receipt.command;
    if (
      receipt.commandId !== id ||
      !receipt.environmentUid ||
      receipt.sessionId !== this.sessionId ||
      !original ||
      original.commandId !== id ||
      !original.operation.case ||
      storedOperation[original.operation.case] !== receipt.operation ||
      (receipt.receiptVersion ?? 0n) <= 0n
    )
      return false;
    return this.transaction((data) => {
      const value = data.pending.get(id);
      if (!value) {
        const echo = data.echoes.get(id);
        if (!echo || original.operation.case !== "submitInput" || echo.text !== original.operation.value.text)
          return false;
        data.echoes.delete(id);
        cacheCopy(data, id, echo);
      } else {
        if (
          !value.attempted ||
          !sameCommand(value.command, original) ||
          (value.dispatch?.environmentUid && value.dispatch.environmentUid !== receipt.environmentUid)
        )
          return false;
        cacheCopy(data, id, this.withReceipt(value, receipt));
        data.pending.delete(id);
      }
      return true;
    });
  }

  private withReceipt(existing: LocalCommand, dispatch: Dispatch): LocalCommand {
    const { command } = existing;
    if (dispatch.commandId !== command.commandId) throw new Error("Dispatcher receipt has a different command id");
    if (dispatch.sessionId !== this.sessionId) throw new Error("Dispatcher receipt has a different Session");
    if (dispatch.command && !sameCommand(command, dispatch.command))
      throw new Error("Dispatcher stored a different command payload");
    if (dispatch.admission) {
      checkAdmission(command, dispatch.admission);
      if (existing.admission && !equals(EventEntrySchema, existing.admission, dispatch.admission))
        throw new Error("Conflicting command admission evidence");
    }
    const previous = existing.dispatch?.updatedAt,
      next = dispatch.updatedAt;
    if (
      previous &&
      next &&
      (next.seconds < previous.seconds || (next.seconds === previous.seconds && next.nanos < previous.nanos))
    )
      return existing;
    return {
      ...existing,
      admission: dispatch.admission ?? existing.admission,
      dispatch: {
        ...dispatch,
        command: undefined,
        receiptVersion: undefined,
        state: normalizeDeliveryState(dispatch.state),
      },
    };
  }

  acknowledgeDispatch(command: PendingCommand, dispatch: Dispatch): Promise<boolean> {
    return this.updateDispatch(command.commandId, dispatch, command);
  }

  async updateDispatch(id: string, dispatch: Dispatch, command?: PendingCommand): Promise<boolean> {
    let observed: LocalCommand | undefined;
    try {
      await this.transaction((data) => {
        const value = savedCommand(data, id);
        if (!value) return;
        if (command && !sameCommand(command, value.command)) throw new Error("Local command payload changed");
        observed = this.withReceipt(value, dispatch);
        if (data.pending.has(id)) data.pending.set(id, observed);
        else cacheCopy(data, id, observed);
      });
      return true;
    } catch (error) {
      if (!observed) throw error;
      this.publish({
        commands: this.snapshot.commands.map((v) => (v.command.commandId === id ? observed! : v)),
        error: String(error),
      });
      return false;
    }
  }

  dispatchWatchResumeToken(sessionId: string, ids: readonly string[]): string | null {
    if (sessionId !== this.sessionId) throw new Error("Dispatcher watch belongs to a different Session");
    return [this.watch, ...(this.watch.siblings ?? [])].find((cursor) => sameFilter(cursor, ids))?.token ?? null;
  }
  async saveDispatchWatchResumeToken(
    sessionId: string,
    ids: readonly string[],
    token: string,
    filters?: ReadonlySet<string>
  ): Promise<boolean> {
    if (sessionId !== this.sessionId || !token) throw new Error("Invalid Dispatcher watch cursor");
    try {
      await this.transaction((data) => {
        const { siblings = [], ...latest } = data.watch;
        data.watch = {
          commandIds: canonicalDispatchCommandIds(ids),
          token,
          coverageLost: latest.coverageLost,
          siblings: [latest, ...siblings].filter(
            (cursor) => cursor.token && filters?.has(JSON.stringify(cursor.commandIds)) && !sameFilter(cursor, ids)
          ),
        };
      });
      return true;
    } catch (error) {
      this.reportStorageFailure(error);
      return false;
    }
  }
  setDispatchWatch(standing: DispatchWatchStanding | null): void {
    if (this.snapshot.dispatchWatch !== standing) this.publish({ dispatchWatch: standing });
  }
  async recordDispatchWatchCoverageLoss(ids: readonly string[] = []): Promise<void> {
    this.publish({ dispatchWatchCoverageLost: true });
    try {
      await this.transaction((data) => {
        data.watch = {
          ...data.watch,
          coverageLost: true,
          token: sameFilter(data.watch, ids) ? null : data.watch.token,
          siblings: data.watch.siblings?.filter((cursor) => !sameFilter(cursor, ids)),
        };
      });
    } catch (error) {
      this.reportStorageFailure(error);
    }
  }

  async observeCommandIds(ids: ReadonlySet<string>): Promise<void> {
    if (!ids.size) return;
    try {
      await this.transaction((data) => {
        for (const id of ids) {
          const value = savedCommand(data, id);
          if (!value) continue;
          const persisted = data.pending.delete(id);
          data.copies.delete(id);
          const op = value.command.operation;
          if (op.case === "submitInput") {
            const echo = { commandId: id, text: op.value.text };
            if (persisted) data.echoes.set(id, echo);
            else cacheCopy(data, id, echo);
          }
        }
      });
    } catch (error) {
      this.reportStorageFailure(error);
    }
  }

  async acknowledgeEcho(id: string): Promise<void> {
    try {
      await this.transaction((data) => {
        data.echoes.delete(id);
        data.pending.delete(id);
        data.copies.delete(id);
      });
    } catch (error) {
      this.reportStorageFailure(error);
    }
  }
}

function sameFilter(watch: WatchCursor, ids: readonly string[]) {
  const canonical = canonicalDispatchCommandIds(ids);
  return canonical.length === watch.commandIds.length && canonical.every((id, i) => id === watch.commandIds[i]);
}
