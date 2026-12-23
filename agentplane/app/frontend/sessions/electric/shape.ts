/** One Electric shape of a thread: its rows or one payload field's body chunks, with its position in the log. */
import {
  FetchError,
  ShapeStream,
  isChangeMessage,
  type Message,
  type Offset,
  type Row,
  type SubsetParams,
} from "@electric-sql/client";
import * as z from "zod";
import { displayableError, fetchWithLogin } from "../../transport/client";
import type { ThreadCache } from "../thread_cache";
import { backoff } from "../../transport/stream_reader";
import { Listeners } from "../../transport/listeners";
import type { ThreadPayloadReference } from "../../../../history_service/api/history/history_service_pb";
import { decimal } from "./entity";
import { SUBSET_BODIES, AHEAD_BODIES, columns, batches, type BodyId, bodyKey, bodySubset } from "./subsets";

const chunkSchema = z.object({
  ownerId: z.string(),
  generation: decimal,
  chunkIndex: decimal,
  text: z.string(),
});

/**
 * Keeps a stream where it is in its log when a subset answers. Electric's client moves a stream to
 * a subset response's offset, which is right for a stream with no position yet (`now`) but, for one
 * behind the subset, skips every change in between to rows outside the subset. The stream's own
 * offset is on the request, so the response carries that back instead.
 */
// CLEANUP(added 2026-09-23): Drop, leaving `fetchWithLogin` as the shapes' fetch, once a released
//   @electric-sql/client moves only a stream at `now` to a subset's offset; 1.5.28's requestSnapshot
//   moves a live one too (LiveState.handleResponseMetadata).
async function keepingOffset(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const response = await fetchWithLogin(input, init);
  const offset = new URL(input instanceof Request ? input.url : String(input)).searchParams.get("offset");
  if (init?.method !== "POST" || !response.ok || offset === null || offset === "now") return response;
  const headers = new Headers(response.headers);
  headers.set("electric-offset", offset);
  return new Response(response.body, { status: response.status, statusText: response.statusText, headers });
}

/** How far into a shape's log a reader has applied it: a stream opened here reads on from there. */
export interface ShapePosition {
  handle: string;
  offset: Offset;
}

// A subset must not adopt a successor handle with the old log's offset. Let the stream observe
// the 409 itself, so it resets the offset and publishes must-refetch to its owner.
class RetiredSnapshot extends FetchError {
  constructor(
    readonly handle: string | null,
    url: string
  ) {
    super(412, undefined, undefined, {}, url, "Snapshot shape was retired");
  }
}

// Electric's snapshot retry wrapper does not receive the shape signal. A typed 4xx ends its retry
// loop when our fetch is aborted; the subset caller receives the original abort reason instead.
class ClosedSnapshot extends FetchError {
  constructor(url: string) {
    super(412, undefined, undefined, {}, url, "Snapshot was closed");
  }
}

/**
 * One Electric shape, from now or from a `ShapePosition`: its rows arrive as subsets of it, and as
 * its live changes, followed over SSE. Electric's client long-polls a shape instead once three SSE
 * responses in a row have ended within a second, as Electric's answers to a reader behind the log
 * do.
 */
export class Shape {
  readonly #abort = new AbortController();
  readonly #stream: ShapeStream<Row>;
  readonly #onAttempt: (failure: string | null) => void;
  // Settles with the shape's first subset. Electric answers that one from the shape's definition
  // with the handle and offset the stream then follows; later subsets name that handle. A shape
  // opened at a position already has its handle.
  #opened: Promise<unknown> | null;
  #retrying = false;
  #position: ShapePosition | null;
  #retirement: {
    promise: Promise<void>;
    resolve: () => void;
    reject: (error: unknown) => void;
    refreshing: boolean;
    visibilityInterrupted: boolean;
    interruptions: number;
  } | null = null;
  #snapshots = 0;

  constructor(
    url: string,
    onMessages: (messages: Message<Row>[]) => void,
    onError: (error: unknown) => void,
    onAttempt: (failure: string | null) => void,
    from: ShapePosition | null
  ) {
    this.#onAttempt = onAttempt;
    this.#opened = from === null ? null : Promise.resolve();
    this.#position = from;
    this.#stream = new ShapeStream({
      url,
      offset: from?.offset ?? "now",
      handle: from?.handle,
      log: "changes_only",
      liveSse: true,
      subsetMethod: "POST",
      columnMapper: columns,
      fetchClient: (input, init) => this.#attempt(input, init),
      signal: this.#abort.signal,
      onError: (error) => {
        this.#retirement?.reject(error);
        this.#retirement = null;
        if (!this.#abort.signal.aborted) onError(error);
      },
    });
    this.#stream.subscribe((messages) => {
      try {
        onMessages(messages);
        const retired = messages.some(
          (message) => !isChangeMessage(message) && message.headers.control === "must-refetch"
        );
        this.#position = retired ? null : this.#reached();
        if (retired) {
          this.#retirement?.resolve();
          this.#retirement = null;
        }
      } catch (error) {
        // A malformed row must not escape the subscriber or advance its caught-up offset.
        this.#position = null;
        if (!this.closed) {
          onError(error);
          this.close();
        }
      }
    });
    document.addEventListener("visibilitychange", this.#resumeRetirement);
  }

  /**
   * Where the shape's log has been applied through, or null where nothing yet says so. The client
   * moves its offset ahead of the messages it ends up delivering (a long poll's offset is in its
   * headers, read before its body), so the offset is read as each batch is delivered or a subset
   * answers (the stream is held for it, with nothing half-read), not when asked; and a log that was
   * just retired has no position until a batch is delivered on its successor.
   */
  get position(): ShapePosition | null {
    return this.#position;
  }

  #reached(): ShapePosition | null {
    const { shapeHandle: handle, lastOffset: offset } = this.#stream;
    // A stream at `now` or `-1` follows on from the log's end when opened, not from its own.
    return handle === undefined || offset === "now" || offset === "-1" ? null : { handle, offset };
  }

  /**
   * One attempt at one of the stream's requests. Electric's client retries a request that failed on
   * the network or with a 5xx or 429 after a backoff, forever, and calls no `onError` meanwhile
   * (`createFetchWithBackoff`), so the stream is retrying from such a failure until an attempt gets
   * any other answer. Its `onFailedAttempt` hook cannot say so: it takes no argument, and fires as
   * well for a 4xx the client hands back and for a request it aborted itself, as a subset aborts the
   * live read.
   */
  async #attempt(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
    // Electric's subset requests omit the shape signal, including retries after close.
    const url = input instanceof Request ? input.url : String(input);
    if (this.closed && init?.method === "POST") throw new ClosedSnapshot(url);
    const signal = init?.signal ? AbortSignal.any([this.#abort.signal, init.signal]) : this.#abort.signal;
    signal.throwIfAborted();
    let response: Response;
    try {
      response = await keepingOffset(input, { ...init, signal });
    } catch (error) {
      if (this.closed && init?.method === "POST") throw new ClosedSnapshot(url);
      if (!signal.aborted) this.#attempted(displayableError(error));
      throw error;
    }
    if (init?.method === "POST" && response.status === 409) {
      throw new RetiredSnapshot(new URL(url).searchParams.get("handle"), url);
    }
    this.#attempted(response.status >= 500 || response.status === 429 ? `HTTP ${response.status}` : null);
    return response;
  }

  /** Every failed attempt, and the first success after them. */
  #attempted(failure: string | null): void {
    if (this.closed || (failure === null && !this.#retrying)) return;
    this.#retrying = failure !== null;
    this.#onAttempt(failure);
  }

  /** Rows of the shape, delivered to its subscriber like any change and returned. */
  async subset(params: SubsetParams): Promise<Row[]> {
    return this.#subset(params, 0);
  }

  async #subset(params: SubsetParams, attempts: number): Promise<Row[]> {
    // TRACKED in #8544: Electric 1.5.28 can count a same-offset fetch before requestSnapshot's
    // pause aborts it, so valid subset reads may trip the fast-loop guard. Recheck after an
    // upstream client fix is released.
    if (this.#retirement) await this.#retirement.promise;
    this.#abort.signal.throwIfAborted();
    const opened = this.#opened;
    this.#snapshots++;
    const request =
      opened === null ? this.#stream.requestSnapshot(params) : opened.then(() => this.#stream.requestSnapshot(params));
    // A failed first subset reaches its own caller; the ones after it still go.
    this.#opened ??= request.catch(() => undefined);
    let data: Awaited<typeof request>["data"] = [];
    let retirement: Promise<void> | null = null;
    let retry = false;
    try {
      ({ data } = await request);
    } catch (error) {
      if (error instanceof ClosedSnapshot) throw this.#abort.signal.reason;
      if (!(error instanceof RetiredSnapshot)) throw error;
      this.#abort.signal.throwIfAborted();
      if (error.handle === null || attempts >= 5) {
        throw new FetchError(409, undefined, undefined, {}, error.url, "Snapshot shape could not be resumed");
      }
      retry = true;
      if (error.handle === this.#stream.shapeHandle) {
        if (!this.#retirement) {
          let resolve!: () => void;
          let reject!: (error: unknown) => void;
          const promise = new Promise<void>((yes, no) => {
            resolve = yes;
            reject = no;
          });
          this.#retirement = {
            promise,
            resolve,
            reject,
            refreshing: false,
            visibilityInterrupted: false,
            interruptions: 0,
          };
        }
        retirement = this.#retirement.promise;
      }
    } finally {
      this.#snapshots--;
      this.#resumeRetirement();
    }
    if (retry) {
      if (retirement) await retirement;
      return this.#subset(params, attempts + 1);
    }
    this.#position = this.#reached() ?? this.#position;
    return data.map((message) => message.value);
  }

  // A snapshot or a hidden tab may still hold Electric's pause lock. Let all in-flight subsets
  // finish before refreshing, and wait until a hidden tab becomes visible again.
  #resumeRetirement = (): void => {
    const retirement = this.#retirement;
    if (retirement?.refreshing && this.#stream.isPaused()) retirement.visibilityInterrupted = true;
    if (!retirement || retirement.refreshing || this.#snapshots !== 0 || this.#stream.isPaused() || this.closed) return;
    retirement.refreshing = true;
    void this.#stream.forceDisconnectAndRefresh().then(
      () => {
        // The stream may have accepted this handle, for example if a 409 was transient.
        if (this.#retirement === retirement) {
          this.#retirement = null;
          retirement.resolve();
        }
      },
      (error: unknown) => {
        if (this.#retirement === retirement) {
          if (retirement.visibilityInterrupted || (error === undefined && retirement.interruptions++ < 5)) {
            retirement.visibilityInterrupted = false;
            retirement.refreshing = false;
            this.#resumeRetirement();
            return;
          }
          this.#retirement = null;
          retirement.reject(error ?? new Error("Electric stream repeatedly interrupted recovery"));
        }
      }
    );
  };

  get closed(): boolean {
    return this.#abort.signal.aborted;
  }

  close(): void {
    this.#attempted(null);
    document.removeEventListener("visibilitychange", this.#resumeRetirement);
    this.#retirement?.reject(new DOMException("Shape closed", "AbortError"));
    this.#retirement = null;
    this.#abort.abort();
  }
}

/** Opens one shape, injectable at the window boundary for deterministic stream-message tests. */
export type ShapeFactory = (
  url: string,
  onMessages: (messages: Message<Row>[]) => void,
  onError: (error: unknown) => void,
  onAttempt: (failure: string | null) => void,
  from: ShapePosition | null
) => Shape;

/** The bodies of one payload field that a reader shows, from the field's shape. */
export class PayloadShape extends Listeners {
  readonly #url: string;
  readonly #onGone: () => void;
  readonly #onAttempt: (failure: string | null) => void;
  #shape: Shape | null = null;
  // Chunk text by index, per body: an owner at one generation.
  readonly #chunks = new Map<string, Map<bigint, string>>();
  readonly #requested = new Map<string, BodyId>();
  #queued: BodyId[] = [];
  #version = 0;
  // Why a read of a body failed, until a chunk of the body arrives or the bodies are read again.
  readonly #failures = new Map<string, string>();
  // The bodies are read again by themselves after a pause, which doubles with each failure in a row.
  #retry: number | undefined;
  #retries = 0;
  #closed = false;
  #suspended = false;
  // Where the shape was read through when it was suspended, until it is opened there.
  #position: ShapePosition | null = null;
  // Bodies no reader has asked for, to read while no read a reader waits on is under way.
  readonly #ahead = new Map<string, BodyId>();
  #reading = 0;
  #draining = false;

  readonly #extents = new Map<string, ThreadPayloadReference>();
  readonly #lookups = new Set<string>();
  readonly #checked = new Set<string>();

  constructor(
    url: string,
    onGone: () => void,
    onAttempt: (failure: string | null) => void,
    private cache: ThreadCache | null,
    private restored: boolean
  ) {
    super();
    this.#url = url;
    this.#onGone = onGone;
    this.#onAttempt = onAttempt;
  }

  getVersion = (): number => this.#version;

  #recordId(ref: ThreadPayloadReference): string {
    return JSON.stringify([ref.field, ref.ownerId, String(ref.generation), String(ref.chunkCount)]);
  }

  // A complete cached revision needs no payload stream. An entity announcing more chunks has
  // a different record ID, so it can trigger its own lookup and (on a miss) a normal subset read.
  #fromDisk(reference: ThreadPayloadReference, miss: () => void): boolean {
    if (!this.cache || !reference.chunkCount) return false;
    const key = bodyKey(reference.ownerId, String(reference.generation));
    this.#extents.set(key, reference);
    if (this.#requested.has(key)) {
      this.#saveComplete(reference);
      return false;
    }
    if (!this.restored) return false;
    const id = this.#recordId(reference);
    if (this.#checked.has(id)) return this.#chunks.get(key)?.has(reference.chunkCount - 1n) ?? false;
    if (!this.#lookups.has(id)) {
      this.#lookups.add(id);
      void this.cache.readBody(id).then((parts) => {
        this.#lookups.delete(id);
        this.#checked.add(id);
        if (this.#closed) return;
        if (!parts || BigInt(parts.length) !== reference.chunkCount) {
          if (!this.#suspended) miss();
          return;
        }
        let chunks = this.#chunks.get(key);
        if (!chunks) this.#chunks.set(key, (chunks = new Map()));
        parts.forEach((text, i) => chunks.set(BigInt(i), text));
        this.#changed();
      });
    }
    return true;
  }

  want(reference: ThreadPayloadReference): void {
    if (this.#fromDisk(reference, () => this.want(reference))) return;
    const key = bodyKey(reference.ownerId, reference.generation.toString());
    if (this.#requested.has(key)) return;
    this.#ahead.delete(key);
    const body = { ownerId: reference.ownerId, generation: reference.generation.toString() };
    this.#requested.set(key, body);
    this.#queue([body]);
  }

  /** Reads the body once nothing a reader waits on is being read, unless a reader asks for it first. */
  readAhead(reference: ThreadPayloadReference): void {
    // A restored window can be much larger than the viewport. Only its mounted readers should
    // read bodies or fetch evicted ones.
    if (this.restored) {
      if (this.#requested.has(bodyKey(reference.ownerId, String(reference.generation)))) this.#saveComplete(reference);
      return;
    }
    if (this.#fromDisk(reference, () => this.readAhead(reference))) return;
    const key = bodyKey(reference.ownerId, reference.generation.toString());
    if (reference.chunkCount === 0n || this.#requested.has(key) || this.#ahead.has(key)) return;
    this.#ahead.set(key, { ownerId: reference.ownerId, generation: reference.generation.toString() });
    // Bodies of rows that arrive together share a read.
    if (!this.#draining) {
      this.#draining = true;
      queueMicrotask(() => {
        this.#draining = false;
        this.#drain();
      });
    }
  }

  /** The body as far as the reference spans it. Every prefix of a body's chunks is one of its
   * revisions, so until a chunk the reference names arrives, the body shows the one before. */
  body(reference: ThreadPayloadReference): string | null {
    const parts = this.#arrived(reference);
    return parts.length === 0 && reference.chunkCount > 0n ? null : parts.join("");
  }

  /** Why a read stopped the body from loading to the extent the reference spans it, or null where
   * the body is whole or no read of it has failed. */
  failure(reference: ThreadPayloadReference): string | null {
    const failure = this.#failures.get(bodyKey(reference.ownerId, reference.generation.toString()));
    return failure !== undefined && BigInt(this.#arrived(reference).length) < reference.chunkCount ? failure : null;
  }

  #arrived(reference: ThreadPayloadReference): string[] {
    const chunks = this.#chunks.get(bodyKey(reference.ownerId, reference.generation.toString()));
    const parts: string[] = [];
    for (let index = 0n; index < reference.chunkCount; index++) {
      const text = chunks?.get(index);
      if (text === undefined) break;
      parts.push(text);
    }
    return parts;
  }

  retry = (): void => {
    window.clearTimeout(this.#retry);
    this.#retry = undefined;
    this.#shape?.close();
    this.#shape = null;
    this.#failures.clear();
    this.#changed();
    this.#queue([...this.#requested.values()]);
  };

  /** Stops following the log, keeping the chunks held and where in the log they are read through. */
  suspend(): void {
    this.#suspended = true;
    window.clearTimeout(this.#retry);
    this.#retry = undefined;
    this.#position = this.#shape?.position ?? null;
    this.#shape?.close();
    this.#shape = null;
  }

  /** Follows the log on from where it was suspended. Where nothing says how far that was, the bodies
   * held are read again. */
  resume(): void {
    this.#suspended = false;
    if (this.#failures.size > 0) return this.retry();
    if (this.#position === null) this.#queued = [...this.#requested.values()];
    else {
      this.#shape = this.#open(this.#position);
      this.#position = null;
    }
    if (this.#queued.length > 0) this.#flush();
    this.#drain();
  }

  close(): void {
    this.#closed = true;
    window.clearTimeout(this.#retry);
    this.#shape?.close();
  }

  #open(from: ShapePosition | null): Shape {
    return new Shape(
      this.#url,
      (messages) => this.#apply(messages),
      (error) => this.#fail(error, [...this.#requested.values()]),
      this.#onAttempt,
      from
    );
  }

  #queue(references: BodyId[]): void {
    // Bodies mounted in one render share a read.
    if (this.#queued.length === 0) queueMicrotask(() => this.#flush());
    this.#queued.push(...references);
  }

  #flush(): void {
    if (this.#closed || this.#suspended) return;
    for (const batch of batches(this.#queued.splice(0), SUBSET_BODIES)) this.#read(batch);
  }

  #read(bodies: BodyId[]): void {
    const shape = (this.#shape ??= this.#open(null));
    this.#reading++;
    shape
      .subset(bodySubset(bodies))
      .catch((error: unknown) => {
        if (!shape.closed) this.#fail(error, bodies);
      })
      .finally(() => {
        this.#reading--;
        this.#drain();
      });
  }

  /** The next batch of bodies read ahead, once no other read is queued or under way. */
  #drain(): void {
    if (this.#closed || this.#suspended || this.#reading > 0 || this.#queued.length > 0) return;
    const batch = [...this.#ahead].slice(0, AHEAD_BODIES);
    for (const [key, body] of batch) {
      this.#ahead.delete(key);
      this.#requested.set(key, body);
    }
    if (batch.length > 0) this.#read(batch.map(([, body]) => body));
  }

  #apply(messages: Message<Row>[]): void {
    const touched = new Set<string>();
    let changed = false;
    let retired = false;
    for (const message of messages) {
      if (!isChangeMessage(message)) {
        retired ||= message.headers.control === "must-refetch";
        continue;
      }
      // Chunks are insert-only. The field's log carries every body of the thread, and a reader
      // keeps the ones it shows.
      if (message.headers.operation !== "insert") continue;
      const chunk = chunkSchema.parse(message.value);
      const key = bodyKey(chunk.ownerId, chunk.generation.toString());
      if (!this.#requested.has(key)) continue;
      let chunks = this.#chunks.get(key);
      if (chunks === undefined) this.#chunks.set(key, (chunks = new Map()));
      chunks.set(BigInt(chunk.chunkIndex), chunk.text);
      touched.add(key);
      this.#failures.delete(key);
      changed = true;
    }
    for (const key of touched) {
      const ref = this.#extents.get(key);
      if (ref) this.#saveComplete(ref);
    }
    if (changed && this.#failures.size === 0) this.#retries = 0;
    if (changed) this.#changed();
    // The chunks written while the log was being rebuilt are not on it: read the bodies shown again.
    if (retired) this.#queue([...this.#requested.values()]);
  }

  readonly #saved = new Map<string, bigint>();
  #saveComplete(reference: ThreadPayloadReference): void {
    if (!this.cache) return;
    const key = bodyKey(reference.ownerId, String(reference.generation));
    if ((this.#saved.get(key) ?? 0n) >= reference.chunkCount || !this.#chunks.get(key)?.has(reference.chunkCount - 1n))
      return;
    const parts = this.#arrived(reference);
    if (BigInt(parts.length) !== reference.chunkCount) return;
    this.#saved.set(key, reference.chunkCount);
    void this.cache.saveBody(this.#recordId(reference), parts);
  }

  /** `error` stopped the read of `bodies`, or of every body requested where it ended the shape. */
  #fail(error: unknown, bodies: readonly BodyId[]): void {
    if (error instanceof FetchError && error.status === 410) this.#onGone();
    else {
      const failure = displayableError(error);
      for (const { ownerId, generation } of bodies) this.#failures.set(bodyKey(ownerId, generation), failure);
      this.#changed();
      if (this.#retry === undefined && !this.#suspended && !this.#closed)
        this.#retry = window.setTimeout(this.retry, backoff(this.#retries++));
    }
  }

  #changed(): void {
    this.#version++;
    this.notify();
  }
}
