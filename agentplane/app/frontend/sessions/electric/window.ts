/** The rows and bodies a reader holds of one thread epoch, and how it moves through them. */
import { FetchError, isChangeMessage, type Message, type Row } from "@electric-sql/client";
import { fromJson, toJson } from "@bufbuild/protobuf";
import { displayableError } from "../../transport/client";
import type { ThreadCache, SavedWindow } from "../thread_cache";
import { backoff, type StreamConnection } from "../../transport/stream_reader";
import { Listeners } from "../../transport/listeners";
import {
  ThreadEntitySchema,
  type ReadThreadEntitiesResponse,
  type ThreadEntity,
} from "../../../../history_service/api/history/history_service_pb";
import { threadEntityPayloadReferences } from "../thread_entity";
import {
  decimalBigInt,
  type PayloadField,
  payloadFieldPaths,
  InvalidThreadEntityError,
  parseThreadEntity,
} from "./entity";
import {
  PAGE,
  INITIAL_ROWS,
  SUBSET_ROWS,
  NEWEST_FIRST,
  VIEW_STATE,
  PENDING_COMMANDS,
  batches,
  commandsById,
} from "./subsets";
import { type ShapeFactory, type ShapePosition, Shape, PayloadShape } from "./shape";

interface WindowState {
  /** Every row the reader holds. */
  rows: readonly ThreadEntity[];
  /** The tail, view state and pending commands have loaded, and reach the scope's cursor. */
  caughtUp: boolean;
  hasCaughtUp: boolean;
  olderAvailable: boolean;
  loadingOlder: boolean;
  connection: StreamConnection;
  error: string | null;
}

export const NO_WINDOW: WindowState = {
  rows: [],
  caughtUp: false,
  hasCaughtUp: false,
  olderAvailable: false,
  loadingOlder: false,
  connection: { phase: "live", since: 0 },
  error: null,
};

/** A thread's rows at one projection epoch: the pages a reader has loaded, and what it waits on. */
export class EpochWindow extends Listeners {
  readonly epoch: string;
  readonly #restored: boolean;
  readonly #threadId: string;
  #shape: Shape;
  readonly #makeShape: ShapeFactory;
  readonly #onGone: () => void;
  // Keyed by Electric's row key, which a delete carries without the row.
  readonly #rows = new Map<string, ThreadEntity>();
  readonly #commands = new Set<string>();
  readonly #bodies = new Map<PayloadField, PayloadShape>();
  // Pages load one at a time, each before the oldest row the last one held.
  #pages: Promise<void> = Promise.resolve();
  #lowest: bigint | null = null;
  #highest: bigint | null = null;
  #exhausted = false;
  #loadingOlder = false;
  // The epoch is gone: the window that replaces this one loads what it would have.
  #gone = false;
  #ready = false;
  // Rows seen since a refetch began; what it did not see was deleted while the log was rebuilt.
  #refreshed: Set<string> | null = null;
  #refetchAgain = false;
  // The shapes, by path, whose client is retrying a failed request.
  readonly #retrying = new Set<string>();
  #connection: StreamConnection = { phase: "live", since: Date.now() };
  #closed = false;
  #suspended = false;
  // A stopped window follows the thread again by itself after a pause, which doubles with each
  // failure in a row.
  #recovery: number | undefined;
  #failures = 0;
  // The last event the fold had applied when the scope was read; null while suspended, until it is
  // read again, as the rows held reach no scope then.
  #through: bigint | null;
  // Where the entities' log was read through when the window was suspended.
  #position: ShapePosition | null = null;
  #state: WindowState = NO_WINDOW;

  constructor(
    threadId: string,
    scope: ReadThreadEntitiesResponse,
    onGone: () => void,
    private cache: ThreadCache | null,
    readonly cacheAccount: string | null,
    saved: SavedWindow | null,
    makeShape: ShapeFactory = (url, onMessages, onError, onAttempt, from) =>
      new Shape(url, onMessages, onError, onAttempt, from)
  ) {
    super();
    this.#makeShape = makeShape;
    this.#threadId = threadId;
    this.epoch = scope.projectionEpoch;
    this.#restored = saved !== null;
    this.#through = scope.throughCursor;
    this.#onGone = onGone;
    if (saved) {
      for (const [key, json] of saved.rows) this.#rows.set(key, fromJson(ThreadEntitySchema, json));
      this.#lowest = saved.lowest === null ? null : BigInt(saved.lowest);
      const indices = [...this.#rows.values()].map((row) => row.entityIndex);
      // Older checkpoints predate the page boundary. Infer one from their rows; an independent
      // command snapshot beyond the page can cause a one-time tail reload of such a cache.
      this.#highest =
        saved.highest === undefined
          ? indices.reduce<bigint | null>(
              (highest, index) => (highest === null || index > highest ? index : highest),
              null
            )
          : saved.highest === null
            ? null
            : BigInt(saved.highest);
      if (this.#lowest !== null) {
        const lowest = this.#lowest;
        const highest = this.#highest;
        // Rows within the paged range are dense and never deleted in an epoch. Rows outside it
        // can come from independent snapshots ahead of the stream and need not be contiguous.
        const held = new Set(indices.filter((index) => highest !== null && index >= lowest && index <= highest));
        if (highest === null || highest < lowest || BigInt(held.size) !== highest - lowest + 1n)
          throw new Error("Saved thread window has an incomplete page");
      }
      this.#exhausted = saved.exhausted;
      this.#ready = true;
      this.#state = { ...NO_WINDOW, hasCaughtUp: true };
      this.#shape = this.#open(saved.position);
      this.#publish();
      return;
    }
    this.#shape = this.#open(null);
    void this.#guard(async () => {
      await Promise.all([
        this.#serial(() => this.#catchUp(INITIAL_ROWS)),
        this.#shape.subset(VIEW_STATE),
        this.#shape.subset(PENDING_COMMANDS),
      ]);
      this.#ready = true;
      this.#publish();
    });
  }

  getState = (): WindowState => this.#state;

  loadOlder = (): void => {
    // A stopped or retired window loads nothing more, or a view asking whenever the reader is at the
    // top would repeat a failed page for as long as they stay there.
    if (this.#loadingOlder || this.#exhausted || this.#lowest === null || this.#gone || this.#state.error !== null)
      return;
    this.#loadingOlder = true;
    this.#publish();
    void this.#guard(() => this.#serial(() => this.#page(PAGE))).finally(() => {
      this.#loadingOlder = false;
      this.#publish();
    });
  };

  selectCommands(ids: readonly string[]): void {
    const unseen = [...new Set(ids)].filter((id) => !this.#commands.has(id));
    for (const id of unseen) this.#commands.add(id);
    for (const batch of batches(unseen, SUBSET_ROWS)) void this.#guard(() => this.#shape.subset(commandsById(batch)));
  }

  bodies(field: PayloadField): PayloadShape {
    let shape = this.#bodies.get(field);
    if (shape === undefined) {
      const path = payloadFieldPaths[field];
      if (path === undefined) throw new Error(`Unknown Thread payload field: ${field}`);
      this.#bodies.set(
        field,
        (shape = new PayloadShape(
          this.#url(`chunks/${path}`),
          this.#onGone,
          (failure) => this.#attempted(path, failure),
          this.cache,
          this.#restored
        ))
      );
    }
    return shape;
  }

  get suspended(): boolean {
    return this.#suspended;
  }

  /** Whether a suspended window can follow its thread on: it had loaded what it was asked to, and
   * nothing has stopped it or retired its epoch since. */
  get resumable(): boolean {
    return this.#ready && this.#refreshed === null && !this.#gone && this.#state.error === null;
  }

  /** Follows a stopped window on from where its log was read through, at once. */
  retry = (): void => {
    if (this.#state.error === null || this.#gone || this.#suspended || this.#closed) return;
    window.clearTimeout(this.#recovery);
    void this.#recover();
  };

  /** Stops following the thread, keeping the rows and bodies held and where in each log they are read through. */
  suspend(): void {
    this.#suspended = true;
    window.clearTimeout(this.#recovery);
    this.#recovery = undefined;
    this.#through = null;
    this.#position = this.#shape.position;
    this.#shape.close();
    for (const shape of this.#bodies.values()) shape.suspend();
    this.#publish();
  }

  /** Follows the thread on from where it was suspended, to `through` and beyond. Where nothing says
   * how far its log was read, the rows held are read again. */
  resume(through: bigint): void {
    this.#suspended = false;
    this.#through = through;
    this.#connection = { phase: "live", since: Date.now() };
    this.#retrying.clear();
    this.#shape = this.#open(this.#position);
    for (const shape of this.#bodies.values()) shape.resume();
    if (this.#position === null) void this.#refetch();
    this.#position = null;
    this.#publish();
  }

  close(): void {
    this.#closed = true;
    window.clearTimeout(this.#recovery);
    this.#shape.close();
    for (const shape of this.#bodies.values()) shape.close();
  }

  #open(from: ShapePosition | null): Shape {
    return this.#makeShape(
      this.#url("entities"),
      (messages) => this.#apply(messages),
      (error) => this.#fail(error),
      (failure) => this.#attempted("entities", failure),
      from
    );
  }

  #url(path: string): string {
    const url = new URL(`/threads/${encodeURIComponent(this.#threadId)}/sync/${path}`, window.location.href);
    url.searchParams.set("projection_epoch", this.epoch);
    return url.toString();
  }

  #serial<T>(load: () => Promise<T>): Promise<T> {
    const next = this.#pages.then(load);
    // A failed page reaches its caller; the next one still loads after it.
    this.#pages = next.then(
      () => undefined,
      () => undefined
    );
    return next;
  }

  /** The page before the oldest row held, or the tail; how many rows it read. */
  async #page(limit: number): Promise<number> {
    const tail = this.#lowest === null;
    const rows = await this.#shape.subset(
      this.#lowest === null
        ? { orderBy: NEWEST_FIRST, limit }
        : { where: "entity_index < $1", params: { "1": this.#lowest.toString() }, orderBy: NEWEST_FIRST, limit }
    );
    let highest: bigint | null = null;
    for (const row of rows) {
      const index = parseThreadEntity(row).entityIndex;
      if (highest === null || index > highest) highest = index;
      if (this.#lowest === null || index < this.#lowest) this.#lowest = index;
    }
    if (tail) this.#highest = highest;
    this.#exhausted = rows.length < limit || this.#lowest === 0n;
    return rows.length;
  }

  /** Enough PAGE-sized reads, oldest-ward from wherever #lowest already is, to hold at least
   * `rows` -- or the whole thread, if it is shorter than that. */
  async #catchUp(rows: number): Promise<void> {
    let loaded = 0;
    while (loaded < rows && !this.#exhausted) loaded += await this.#page(PAGE);
  }

  /** After Electric retires the shape's log, as many rows again, kept on screen meanwhile. */
  async #refetch(): Promise<void> {
    if (this.#refreshed !== null) {
      this.#refetchAgain = true;
      return;
    }
    do {
      this.#refetchAgain = false;
      const held = this.#lowest;
      let remaining =
        held === null
          ? INITIAL_ROWS
          : [...this.#rows.values()].filter((row) => decimalBigInt(row.entityIndex) >= held).length;
      this.#refreshed = new Set();
      await this.#guard(async () => {
        await Promise.all([
          this.#serial(async () => {
            this.#lowest = null;
            this.#exhausted = false;
            while (remaining > 0 && !this.#exhausted) remaining -= await this.#page(Math.min(SUBSET_ROWS, remaining));
          }),
          this.#shape.subset(VIEW_STATE),
          this.#shape.subset(PENDING_COMMANDS),
          ...batches([...this.#commands], SUBSET_ROWS).map((batch) => this.#shape.subset(commandsById(batch))),
        ]);
        if (!this.#refetchAgain) {
          const refreshed = this.#refreshed ?? new Set<string>();
          for (const key of this.#rows.keys()) if (!refreshed.has(key)) this.#rows.delete(key);
        }
      });
    } while (this.#refetchAgain && !this.#closed && !this.#suspended && !this.#gone);
    this.#refreshed = null;
    this.#publish();
  }

  #apply(messages: Message<Row>[]): void {
    let changed = false;
    let retired = false;
    for (const message of messages) {
      if (isChangeMessage(message)) {
        this.#refreshed?.add(message.key);
        if (message.headers.operation === "delete") {
          // The fold never deletes a row: its view state leaves the shape when the epoch is retired.
          // An SSE connection stays open, so this is sooner than the 410 its reconnect would get.
          retired ||= this.#rows.get(message.key)?.entity.case === "viewState";
          changed = this.#rows.delete(message.key) || changed;
        }
        // Every row is new at the tail. A change to one older than the reader has loaded is not
        // its concern: loading that page reads the row as it is by then.
        else if (message.headers.operation === "insert" || this.#rows.has(message.key)) {
          this.#rows.set(message.key, parseThreadEntity(message.value));
          changed = true;
        }
      } else if (message.headers.control === "must-refetch") void this.#refetch();
    }
    if (changed) this.#publish();
    if (retired && !this.#closed) this.#retire();
  }

  async #guard(load: () => Promise<unknown>): Promise<void> {
    try {
      await load();
    } catch (error) {
      this.#fail(error);
    }
  }

  #fail(error: unknown): void {
    if (this.#closed) return;
    // The fold was rebuilt under a new epoch: the reader resolves the thread's scope again.
    if (error instanceof FetchError && error.status === 410) return this.#retire();
    if (error instanceof InvalidThreadEntityError) this.#ready = false;
    this.#publish(displayableError(error));
    if (this.#recovery === undefined && !this.#suspended)
      this.#recovery = window.setTimeout(() => void this.#recover(), backoff(this.#failures++));
  }

  /**
   * Follows the thread again from where its log was read through, so the rows held stay and only
   * what changed since arrives; rows are keyed, so nothing read twice shows twice. A log with no
   * position, or one Electric has since retired (a 409), reads the rows held again instead. The
   * window shows its error until the reads that make it current have answered.
   */
  async #recover(): Promise<void> {
    this.#recovery = undefined;
    if (this.#closed || this.#suspended || this.#gone) return;
    const from = this.#shape.position;
    this.#shape.close();
    this.#shape = this.#open(from);
    this.#connection = { phase: "live", since: Date.now() };
    this.#retrying.clear();
    if (from === null && this.#ready) await this.#refetch();
    else
      await this.#guard(() =>
        Promise.all([
          this.#serial(() => (this.#ready ? Promise.resolve() : this.#catchUp(INITIAL_ROWS))),
          this.#shape.subset(VIEW_STATE),
          this.#shape.subset(PENDING_COMMANDS),
        ])
      );
    // A read that failed meanwhile has stopped the window again, and set its next attempt.
    if (this.#recovery !== undefined || this.#closed || this.#suspended || this.#gone) return;
    this.#failures = 0;
    this.#ready = true;
    this.#publish(null);
  }

  #retire(): void {
    this.#gone = true;
    this.#onGone();
  }

  /** One shape's attempt: a failure counts against the window until every shape it has has recovered. */
  #attempted(shape: string, failure: string | null): void {
    const was = this.#connection;
    if (failure !== null) {
      this.#retrying.add(shape);
      this.#connection =
        was.phase === "reconnecting"
          ? { ...was, attempt: was.attempt + 1, lastError: failure }
          : { phase: "reconnecting", since: Date.now(), attempt: 1, lastError: failure };
    } else if (this.#retrying.delete(shape) && this.#retrying.size === 0) {
      this.#connection = { phase: "live", since: Date.now() };
    }
    this.#publish();
  }

  #saving = false;
  #dirty = false;
  #checkpoint(): void {
    if (!this.cache || this.#closed || this.#suspended) return;
    this.#dirty = true;
    if (this.#saving) return;
    this.#saving = true;
    // Coalesce streaming changes and snapshot synchronously after Shape has applied its batch
    // and recorded its offset. Never persist a partial initial window or a refetch in progress.
    window.setTimeout(() => void this.#saveCheckpoint(), 150);
  }

  async #saveCheckpoint(): Promise<void> {
    this.#dirty = false;
    try {
      const position = this.#suspended ? this.#position : this.#shape.position;
      if (!position || !this.resumable || !this.#state.hasCaughtUp || this.#loadingOlder) return;
      await this.cache?.saveWindow({
        position,
        lowest: this.#lowest?.toString() ?? null,
        highest: this.#highest?.toString() ?? null,
        exhausted: this.#exhausted,
        rows: [...this.#rows].map(([key, row]) => [key, toJson(ThreadEntitySchema, row)]),
      });
    } finally {
      this.#saving = false;
      if (this.#dirty) this.#checkpoint();
    }
  }

  #publish(error: string | null = this.#state.error): void {
    const rows = [...this.#rows.values()];
    if (!this.#suspended)
      for (const row of rows)
        for (const reference of threadEntityPayloadReferences(row)) this.bodies(reference.field).readAhead(reference);
    const view = rows.find((row) => row.entity.case === "viewState");
    const caughtUp =
      this.#ready && this.#through !== null && view !== undefined && view.revisionCursor >= this.#through;
    this.#state = {
      rows,
      caughtUp,
      hasCaughtUp: this.#state.hasCaughtUp || caughtUp,
      olderAvailable: this.#lowest !== null && !this.#exhausted,
      loadingOlder: this.#loadingOlder,
      connection: this.#connection,
      error,
    };
    this.#checkpoint();
    this.notify();
  }
}
