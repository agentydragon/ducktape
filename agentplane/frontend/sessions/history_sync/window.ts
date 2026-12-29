/**
 * What a reader holds of one Session: History's Events from where its window starts through the
 * tail, with the context those need, folded into the rows the Session view renders.
 *
 * A window follows the Session's Events from its start and moves back a page at a time. Budgets
 * cut long bodies; a body a view shows is read whole when it is wanted: a completed one with
 * `ReadEventBodies`, a running item's by following the item whole.
 */
import type { ReadingPosition } from "../../../../util/frontend/transcript/history_viewport";
import { create, fromBinary, toBinary, type MessageInitShape } from "@bufbuild/protobuf";
import type { IBackoff } from "cockatiel";

import { displayableError } from "../../transport/client";
import { Listeners } from "../../transport/listeners";
import { RETRY_BACKOFF, type FrameHandlers, type StreamConnection } from "../../transport/stream_reader";
import {
  BodyCutSchema,
  EventKind,
  type BodyCut,
  type FollowSessionRequestSchema,
  type FollowSessionResponse,
  type ListSessionTurnsResponse,
  type ReadEventBodiesRequestSchema,
  type ReadEventBodiesResponse,
  type ReadSessionEventsRequestSchema,
  type ReadSessionEventsResponse,
  type SessionViewEntity,
  type SessionViewPayloadReference,
} from "../../../history_service/api/history_service_pb";
import { EventEntrySchema, type EventEntry } from "../../../proto/event_log_pb";
import { SessionFold } from "../fold/session_fold";
import type { SavedEvents, SavedRange, SessionCache } from "./cache";
import { bodyText, isDelta, itemOf, utf8Bytes, viewFilter, VIEW_KINDS, withBodyText } from "./view";

/** History's reads, as a window makes them. */
export interface HistoryReads {
  listSessionTurns(
    sessionId: string,
    signal: AbortSignal
  ): Promise<{ listing: ListSessionTurnsResponse; cacheAccount: string | null }>;
  readSessionEvents(
    request: MessageInitShape<typeof ReadSessionEventsRequestSchema>,
    signal: AbortSignal
  ): Promise<ReadSessionEventsResponse>;
  readEventBodies(
    request: MessageInitShape<typeof ReadEventBodiesRequestSchema>,
    signal: AbortSignal
  ): Promise<ReadEventBodiesResponse>;
  /** Follows until the returned function is called, asking `request` for each connection. */
  followSession(
    request: () => MessageInitShape<typeof FollowSessionRequestSchema>,
    handlers: FrameHandlers<FollowSessionResponse>
  ): () => void;
}

/** How many turns an opening lists: History's limit. */
export const LISTED_TURNS = 20;
// About a screen and a half of rows, counted as items and confirmed inputs.
const OPEN_ROWS = 90;
// A newest turn with more entries than this opens at its end.
const OPEN_ENTRIES = 1_000;
// Entries a page reads back, and an item or command read reads at once.
const PAGE = 300;
// History's limits on one item or command read and one body read.
const READ_IDS = 32;
const BODY_READS = 100;
const BODY_BYTES = 4 * 1024 * 1024;
const SAVE_DELAY_MS = 2_000;

const ROW_KINDS = new Set([EventKind.ITEM_STARTED, EventKind.HARNESS_USER_MESSAGE_CONFIRMED]);
const STREAMED_KINDS = new Set([EventKind.TEXT_DELTA, EventKind.TOOL_ARGUMENTS_DELTA, EventKind.TOOL_OUTPUT_DELTA]);

/** Where a window starts. */
export type Opening =
  /** Following from just after a cursor: zero for the whole Session. */
  | { case: "follow"; afterCursor: bigint }
  /** Reading a page back from the tail of a listing, then following on from it. */
  | { case: "tail"; through: bigint }
  /** Folding saved Events at once, then following on from where they end. */
  | { case: "resume"; saved: SavedEvents; tail?: bigint };

/** Where a window opens, given the Session's newest turns and what this reader saved of it. */
export function opening(listing: ListSessionTurnsResponse, saved: SavedEvents | null): Opening {
  const entries = (turn: ListSessionTurnsResponse["turns"][number]) =>
    turn.counts.reduce((total, count) => (STREAMED_KINDS.has(count.kind) ? total : total + count.count), 0n);
  if (saved !== null && BigInt(saved.through) <= listing.throughCursor) {
    return { case: "resume", saved, tail: listing.throughCursor };
  }
  const { turns } = listing;
  if (turns.length === 0) return { case: "follow", afterCursor: 0n };
  if (entries(turns[0]) > OPEN_ENTRIES) return { case: "tail", through: listing.throughCursor };
  let rows = 0n;
  let oldest = 0;
  for (; oldest < turns.length - 1; oldest++) {
    rows += turns[oldest].counts.reduce(
      (total, count) => (ROW_KINDS.has(count.kind) ? total + count.count : total),
      0n
    );
    if (rows >= OPEN_ROWS) break;
  }
  const older = turns.at(oldest + 1);
  // A listing shorter than its limit holds the Session's first turn: what precedes it is the Session's start.
  if (older === undefined && turns.length < LISTED_TURNS) return { case: "follow", afterCursor: 0n };
  // The window opens with the earlier turn's completion, so the row grouping it with the later
  // turn's start is whole from the first screen and keeps its key as older pages arrive. What comes
  // between the two turns, such as the input starting the later one, opens with the later.
  return {
    case: "follow",
    afterCursor: older?.completedCursor !== undefined ? older.completedCursor - 1n : turns[oldest].firstCursor - 1n,
  };
}

export interface WindowState {
  /** The rows the window's entries made or changed, and every command row held. */
  rows: readonly SessionViewEntity[];
  /** Every row held, the context's included. */
  held: readonly SessionViewEntity[];
  /** Whether `rows` are ready to show: the window has caught up once, or folded saved Events. */
  shown: boolean;
  /** Whether the window has reached the tail since it opened or last resumed. */
  caughtUp: boolean;
  olderAvailable: boolean;
  /** When the page of older rows now loading was asked for (epoch milliseconds); `null` while none loads. */
  loadingOlderSince: number | null;
  /** Live only once caught up: before that the window stands as connecting, from when it opened or resumed. */
  connection: StreamConnection;
  error: string | null;
}

export const NO_WINDOW: WindowState = {
  rows: [],
  held: [],
  shown: false,
  caughtUp: false,
  olderAvailable: false,
  loadingOlderSince: null,
  connection: { phase: "connecting", since: 0 },
  error: null,
};

export class HistoryWindow extends Listeners {
  readonly #sessionId: string;
  readonly #reads: HistoryReads;
  readonly #cache: SessionCache | null;
  #fold: SessionFold;
  readonly position: ReadingPosition = {};
  #earlier: SavedRange[] = [];
  #checking = false;
  #preview: SessionFold | null = null;
  #previewThrough = 0n;
  #newerSince: number | null = null;
  #newerError: string | null = null;
  // The visit boundary stays fixed even after the preview joins live history.
  #leftAt: bigint | undefined;

  get leftAt(): bigint | undefined {
    return this.#leftAt;
  }
  get newerSince(): number | null {
    return this.#newerSince;
  }

  loadNewer = (): void => {
    const preview = this.#preview;
    if (!preview || this.#newerSince !== null || this.#closed || this.#suspended || this.#error || this.#newerError)
      return;
    this.#newerSince = Date.now();
    this.#publish();
    void this.#readNewer(preview, this.#aborts.signal);
  };

  async #readNewer(preview: SessionFold, signal: AbortSignal): Promise<void> {
    try {
      const after = this.#previewThrough;
      const limit = Math.min(PAGE, Number(this.#start - after - 1n));
      const page = await this.#reads.readSessionEvents(
        {
          sessionId: this.#sessionId,
          select: { case: "afterCursor", value: after },
          limit,
          kinds: [...VIEW_KINDS],
          view: viewFilter(),
        },
        signal
      );
      signal.throwIfAborted();
      if (preview !== this.#preview) return;
      this.#forgetRemoved(page.removed);
      if (preview !== this.#preview) return;
      // A filtered read can cross into the live range. Count only entries
      // in the hole and never advance coverage from context.
      const entries = page.entries.filter((e) => e.cursor < this.#start);
      preview.drop([...page.removed, ...page.settlements.flatMap((s) => s.ranges)]);
      preview.add([...(page.context?.entries ?? []), ...entries], [...(page.context?.cuts ?? []), ...page.cuts]);
      this.#previewThrough = entries.at(-1)?.cursor ?? after;
      if (entries.length < limit || this.#previewThrough >= this.#start - 1n) {
        const saved = this.#earlier.shift()!;
        this.#fold.add(preview.entries, preview.cuts);
        this.#start = BigInt(saved.start);
        this.#olderAvailable = saved.olderAvailable;
        this.#preview = null;
      }
      this.#changed();
    } catch (error) {
      if (!signal.aborted && preview === this.#preview) this.#newerError = displayableError(error);
    } finally {
      this.#newerSince = null;
      this.#publish();
    }
  }

  get previousRows(): readonly SessionViewEntity[] | null {
    const saved = this.#earlier[0];
    if (!saved || !this.#preview) return null;
    return this.#preview.rows.filter((row) => row.revisionCursor >= BigInt(saved.start));
  }

  get hasPrevious(): boolean {
    return this.#earlier.length > 0;
  }

  togglePrevious = (): void => {
    const saved = this.#earlier[0];
    if (!saved) return;
    delete this.position.anchor;
    this.#newerError = null;
    if (this.#preview) {
      this.#leftAt = undefined;
      this.#preview = null;
    } else {
      this.#leftAt = this.#previewThrough = BigInt(saved.through);
      this.#preview = new SessionFold(this.#sessionId);
      this.#restore(this.#preview, saved);
    }
    this.#publish();
  };

  #restore(fold: SessionFold, saved: SavedRange): void {
    fold.add(
      saved.entries.map((b) => fromBinary(EventEntrySchema, b)),
      saved.cuts.map((b) => fromBinary(BodyCutSchema, b))
    );
  }
  // Every entry the view selects from #start through #through is held. Held entries below
  // #start are context for the ones above it.
  #start: bigint;
  #through: bigint;
  #olderAvailable: boolean;
  // The initial page must be complete before following from the listing's cursor.
  #openingTail = false;
  #shown = false;
  #caughtUp = false;
  // Whether a stream of this window has caught up. From then on the window holds what History's
  // window context would send at its watermark, so later streams ask History to leave it out.
  #holdsWindow = false;
  #loadingOlderSince: number | null = null;
  // A failed read, and what tries it again.
  #error: string | null = null;
  readonly #failedReads: (() => Promise<void>)[] = [];
  #connection: StreamConnection = { phase: "connecting", since: Date.now() };
  // What a live stream stands as until it catches up: rows read before then (saved, or held while the window was
  // suspended) are not current.
  #catchingUp: StreamConnection = this.#connection;
  // A stream replaced on purpose keeps the old one's connection until the new one has its own.
  #replacing = false;
  #stopStream: (() => void) | null = null;
  // Items followed whole, whatever their budgets: running items whose cut bodies a view wants.
  readonly #followed = new Set<string>();
  readonly #commands = new Set<string>();
  readonly #interruptedCommands: string[][] = [];
  // Body reads by cut key: queued, reading, and failed with how many failures in a row.
  readonly #bodyQueue = new Map<string, BodyCut>();
  readonly #bodyReading = new Set<string>();
  readonly #bodyFailures = new Map<string, { error: string; delay: IBackoff<unknown>; retry: number }>();
  #aborts: AbortController = new AbortController();
  #suspended = false;
  #closed = false;
  #save: number | undefined;
  #state: WindowState = NO_WINDOW;

  constructor(sessionId: string, reads: HistoryReads, cache: SessionCache | null, start: Opening) {
    super();
    this.#sessionId = sessionId;
    this.#reads = reads;
    this.#cache = cache;
    this.#fold = new SessionFold(sessionId);
    switch (start.case) {
      case "follow":
        this.#start = start.afterCursor + 1n;
        this.#through = start.afterCursor;
        this.#olderAvailable = start.afterCursor > 0n;
        this.#follow();
        break;
      case "tail":
        this.#start = start.through + 1n;
        this.#through = start.through;
        this.#olderAvailable = false;
        this.#openingTail = true;
        void this.#attempt(this.#openTail);
        break;
      case "resume": {
        const { saved } = start;
        this.#earlier = saved.earlier?.slice() ?? [];
        this.#restore(this.#fold, saved);
        this.#start = BigInt(saved.start);
        this.#through = BigInt(saved.through);
        this.#olderAvailable = saved.olderAvailable;
        this.#shown = true;
        if (start.tail !== undefined && start.tail - this.#through > BigInt(PAGE)) void this.#checkTail(start.tail);
        else this.#follow();
        break;
      }
    }
    this.#publish();
  }

  getState = (): WindowState => this.#state;

  readonly #openTail = async (): Promise<void> => {
    const { signal } = this.#aborts;
    await this.#page(this.#through + 1n);
    if (signal.aborted) return;
    this.#openingTail = false;
    this.#follow();
  };

  loadOlder = (): void => {
    // A stopped window loads nothing more, or a view asking whenever the reader is at the top
    // would repeat a failed page for as long as they stay there.
    if (
      this.#loadingOlderSince !== null ||
      !this.#olderAvailable ||
      !this.#shown ||
      this.#error !== null ||
      this.#closed
    )
      return;
    this.#loadingOlderSince = Date.now();
    this.#publish();
    void this.#attempt(() => this.#page(this.#start)).finally(() => {
      this.#loadingOlderSince = null;
      this.#publish();
    });
  };

  /** Retry all failed reads. Any that fail again belong to the next retry. */
  retry = (): void => {
    if (this.#closed) return;
    const newer = this.#newerError !== null;
    if (!this.#failedReads.length && !newer) return;
    this.#newerError = null;
    const failed = this.#failedReads.splice(0);
    this.#error = null;
    this.#publish();
    for (const read of failed) void this.#attempt(read);
    if (newer) this.loadNewer();
  };

  /** Reads the commands among `ids` the window does not hold, however old. */
  selectCommands(ids: readonly string[]): void {
    const held = new Set(this.#fold.rows.flatMap((row) => (row.entity.case === "command" ? [row.entityId] : [])));
    const unseen = [...new Set(ids)].filter((id) => !this.#commands.has(id) && !held.has(id));
    for (const id of unseen) this.#commands.add(id);
    for (let i = 0; i < unseen.length; i += READ_IDS) {
      this.#readCommands(unseen.slice(i, i + READ_IDS));
    }
  }

  // Selected IDs stay reserved across suspension. Restart an interrupted batch once
  // the window is live, even if the cancellation reaches us after resume.
  #readCommands(commandIds: string[]): void {
    void this.#attempt(async () => {
      const { signal } = this.#aborts;
      try {
        await this.#readPages((afterCursor) => ({ case: "commands", value: { commandIds, afterCursor } }));
      } catch (error) {
        if (!signal.aborted) throw error;
        if (this.#closed) return;
        if (this.#suspended) this.#interruptedCommands.push(commandIds);
        else this.#readCommands(commandIds);
      }
    });
  }

  #bodyRange(cursor: bigint): SessionFold {
    return this.#preview && cursor < this.#start ? this.#preview : this.#fold;
  }

  /** The referenced body as far as it has come, and why reading the rest failed. */
  payload(reference: SessionViewPayloadReference): { body: string | null; error: string | null } {
    const text = this.#preview?.body(reference) ?? this.#fold.body(reference);
    const cut = this.#preview?.cut(reference) ?? this.#fold.cut(reference);
    return {
      // A body cut to nothing has not come at all.
      body: text === null || (cut !== null && text === "") ? null : text,
      error: cut === null ? null : (this.#bodyFailures.get(cutKey(cut))?.error ?? null),
    };
  }

  /** Reads the rest of the referenced body, if a budget cut it. */
  want(reference: SessionViewPayloadReference): void {
    const cut = this.#preview?.cut(reference) ?? this.#fold.cut(reference);
    if (cut === null || this.#closed) return;
    const entry = this.#entry(cut.cursor);
    if (entry === undefined) return;
    if (isDelta(entry)) {
      const item = itemOf(entry);
      if (item !== null && !this.#followed.has(item)) {
        this.#followed.add(item);
        if (!this.#suspended) this.#follow();
      }
      return;
    }
    this.#queueBody(cut);
  }

  /** Reads the referenced body again at once after a failure. */
  retryBody(reference: SessionViewPayloadReference): void {
    const cut = this.#preview?.cut(reference) ?? this.#fold.cut(reference);
    if (cut === null) return;
    const failure = this.#bodyFailures.get(cutKey(cut));
    if (failure === undefined) return;
    window.clearTimeout(failure.retry);
    this.#bodyFailures.delete(cutKey(cut));
    this.#queueBody(cut);
  }

  /** Stops following the Session; what it holds stays, until `resume` or `close`. */
  suspend(): void {
    if (this.#suspended || this.#closed) return;
    this.#checking = false;
    this.#suspended = true;
    if (!this.#preview) this.#leftAt = undefined;
    this.#stop();
    this.#saveNow();
  }

  /** Follows on from where the window stopped; its rows are behind until it catches up again. */
  resume(checkTail = false): void {
    if (!this.#suspended || this.#closed) return;
    this.#suspended = false;
    this.#caughtUp = false;
    this.#catchingUp = { phase: "connecting", since: Date.now() };
    if (checkTail && !this.#preview && this.#shown && !this.position.anchor && !this.#error) void this.#checkTail();
    else if (!this.#openingTail) this.#follow();
    else if (!this.#failedReads.includes(this.#openTail)) void this.#attempt(this.#openTail);
    void this.#readBodies();
    for (const ids of this.#interruptedCommands.splice(0)) this.#readCommands(ids);
    this.#publish();
  }

  close(): void {
    if (this.#closed) return;
    if (!this.#suspended) this.#saveNow();
    this.#closed = true;
    this.#stop();
    for (const failure of this.#bodyFailures.values()) window.clearTimeout(failure.retry);
  }

  #stop(): void {
    this.#stopStream?.();
    this.#stopStream = null;
    this.#aborts.abort();
    this.#aborts = new AbortController();
  }

  // Keep the old rows readable until the bounded replacement is in hand. A reader
  // who scrolls up while either request is in flight keeps the original window.
  async #checkTail(tail?: bigint): Promise<void> {
    const { signal } = this.#aborts;
    this.#checking = true;
    try {
      const through = tail ?? (await this.#reads.listSessionTurns(this.#sessionId, signal)).listing.throughCursor;
      if (signal.aborted || this.position.anchor || through - this.#through <= BigInt(PAGE)) return;
      const page = await this.#readBefore(through + 1n, signal);
      if (signal.aborted || this.position.anchor || this.#loadingOlderSince !== null) return;
      const first = page.entries[0];
      // The filtered tail may already overlap the held range. Following then
      // preserves whole bodies and applies any settlements to the held data.
      if (!first || first.cursor <= this.#through + 1n || page.entries.length < PAGE) return;
      this.#preview = null;
      this.#earlier = [this.#range(), ...this.#earlier].slice(0, 7);
      this.#fold = new SessionFold(this.#sessionId);
      this.#holdsWindow = false;
      this.#start = first.cursor;
      this.#through = through;
      this.#olderAvailable = true;
      this.#hold(page);
      const selected = [...this.#commands];
      this.#commands.clear();
      this.selectCommands(selected);
      this.#followed.clear();
      this.#changed();
      await this.#attempt(() => this.#completeItems(page));
    } catch (error) {
      if (!signal.aborted) console.warn("Could not check the latest Session page; resuming from cache", error);
    } finally {
      if (!signal.aborted) {
        this.#checking = false;
        this.#follow();
      }
    }
  }

  #follow(): void {
    if (this.#checking) return;
    this.#replacing = this.#stopStream !== null;
    this.#stopStream?.();
    this.#stopStream = this.#reads.followSession(() => this.#followRequest(), {
      onFrame: (frame) => this.#onFrame(frame),
      onConnection: (connection) => {
        if (this.#replacing && connection.phase === "connecting") return;
        this.#replacing = false;
        this.#connection = connection;
        this.#publish();
      },
    });
  }

  #followRequest(): MessageInitShape<typeof FollowSessionRequestSchema> {
    // A completed item's bodies come with its completion.
    for (const row of this.#fold.rows)
      if (row.entity.case === "item" && row.entity.value.completion.case !== undefined)
        this.#followed.delete(row.entityId);
    const cut = new Set(this.#fold.cuts.map((value) => value.cursor));
    const heldThrough = new Map<string, bigint>();
    for (const entry of this.#fold.entries) {
      const item = itemOf(entry);
      if (item !== null && this.#followed.has(item) && !cut.has(entry.cursor)) heldThrough.set(item, entry.cursor);
    }
    return {
      sessionId: this.#sessionId,
      start: { case: "afterCursor", value: this.#through },
      kinds: [...VIEW_KINDS],
      follow: true,
      view: viewFilter(
        [...this.#followed].map((itemId) => ({ itemId, heldThroughCursor: heldThrough.get(itemId) ?? 0n }))
      ),
      windowHeld: this.#holdsWindow,
    };
  }

  #onFrame(response: FollowSessionResponse): void {
    const { frame } = response;
    switch (frame.case) {
      case "entries":
        this.#fold.add(frame.value.entries, frame.value.cuts);
        break;
      case "context":
        this.#fold.add(frame.value.entries, frame.value.cuts);
        break;
      case "caughtUp":
        this.#caughtUp = this.#shown = this.#holdsWindow = true;
        break;
      case "settled":
        this.#preview?.drop(frame.value.ranges);
        this.#fold.drop(frame.value.ranges);
        break;
      case "removed":
        this.#forgetRemoved([frame.value]);
        this.#fold.drop([frame.value]);
        break;
      case "reconnectRequired":
        // The stream ends next; open the next one at once rather than after a retry's pause.
        queueMicrotask(() => {
          if (!this.#suspended && !this.#closed) this.#follow();
        });
        break;
      case undefined:
        throw new Error("History sent an empty FollowSession frame");
    }
    if (response.throughCursor > this.#through) this.#through = response.throughCursor;
    this.#changed();
  }

  // Reads the page of entries before `before`, and the earlier entries of items it continues.
  #readBefore(before: bigint, signal: AbortSignal): Promise<ReadSessionEventsResponse> {
    return this.#reads.readSessionEvents(
      {
        sessionId: this.#sessionId,
        select: { case: "beforeCursor", value: before },
        limit: PAGE,
        kinds: [...VIEW_KINDS],
        view: viewFilter(),
      },
      signal
    );
  }

  async #page(before: bigint): Promise<void> {
    const { signal } = this.#aborts;
    const page = await this.#readBefore(before, signal);
    signal.throwIfAborted();
    this.#hold(page);
    const [first] = page.entries;
    if (first !== undefined) this.#start = first.cursor;
    this.#olderAvailable = page.entries.length >= PAGE && this.#start > 1n;
    // Only join when page coverage reaches a saved range, never on the
    // strength of a context entry or an item lookup inside a hole.
    while (this.#earlier.length && BigInt(this.#earlier[0].through) >= this.#start - 1n) {
      const saved = this.#earlier.shift()!;
      this.#preview = null;
      this.#restore(this.#fold, saved);
      this.#fold.drop(page.settlements.flatMap((s) => s.ranges));
      if (BigInt(saved.start) <= this.#start) {
        this.#start = BigInt(saved.start);
        this.#olderAvailable = saved.olderAvailable;
      }
    }
    await this.#completeItems(page);
  }

  async #completeItems(page: ReadSessionEventsResponse): Promise<void> {
    const { signal } = this.#aborts;
    // An item continued into the page comes as its ItemStarted: read its earlier entries.
    const started = new Map(
      (page.context?.entries ?? []).flatMap((entry) =>
        entry.event?.observation.case === "itemStarted" ? [[entry.event.observation.value.itemId, entry.cursor]] : []
      )
    );
    const continued = new Set(
      page.entries.flatMap((entry) => {
        const item = itemOf(entry);
        const startedAt = item === null ? undefined : started.get(item);
        return item !== null && startedAt !== undefined && startedAt < this.#start ? [item] : [];
      })
    );
    const items = [...continued];
    for (let i = 0; i < items.length; i += READ_IDS) {
      signal.throwIfAborted();
      const itemIds = items.slice(i, i + READ_IDS);
      await this.#readPages((afterCursor) => ({ case: "items", value: { itemIds, afterCursor } }));
    }
    this.#changed();
  }

  // Reads every page of an item or command read.
  async #readPages(
    select: (afterCursor: bigint) => MessageInitShape<typeof ReadSessionEventsRequestSchema>["select"]
  ): Promise<void> {
    const { signal } = this.#aborts;
    let afterCursor = 0n;
    for (;;) {
      const page = await this.#reads.readSessionEvents(
        {
          sessionId: this.#sessionId,
          select: select(afterCursor),
          limit: PAGE,
          kinds: [...VIEW_KINDS],
          view: viewFilter(),
        },
        signal
      );
      signal.throwIfAborted();
      this.#hold(page);
      this.#changed();
      const last = page.entries.at(-1);
      if (page.entries.length < PAGE || last === undefined) return;
      afterCursor = last.cursor;
    }
  }

  // An archived range can also hold context below its start. Invalidate the
  // entire snapshot on cleanup so a later merge cannot restore removed data.
  #forgetRemoved(removed: ReadSessionEventsResponse["removed"]): void {
    if (!removed.length || !this.#earlier.length) return;
    const previous = this.#earlier[0];
    this.#earlier = this.#earlier.filter((range) => !removed.some((r) => r.first <= BigInt(range.through)));
    if (this.#earlier[0] !== previous) {
      this.#preview = null;
      this.#leftAt = undefined;
    }
  }

  #hold(page: ReadSessionEventsResponse): void {
    this.#forgetRemoved(page.removed);
    this.#fold.drop([...page.removed, ...page.settlements.flatMap((settled) => settled.ranges)]);
    this.#fold.add([...(page.context?.entries ?? []), ...page.entries], [...(page.context?.cuts ?? []), ...page.cuts]);
  }

  #queueBody(cut: BodyCut): void {
    const key = cutKey(cut);
    if (this.#bodyQueue.has(key) || this.#bodyReading.has(key) || this.#bodyFailures.has(key)) return;
    this.#bodyQueue.set(key, cut);
    if (this.#bodyQueue.size === 1 && this.#bodyReading.size === 0) queueMicrotask(() => void this.#readBodies());
  }

  async #readBodies(): Promise<void> {
    if (this.#closed || this.#suspended || this.#bodyReading.size > 0) return;
    const cuts = [...this.#bodyQueue.values()].slice(0, BODY_READS);
    if (cuts.length === 0) return;
    for (const cut of cuts) {
      this.#bodyQueue.delete(cutKey(cut));
      this.#bodyReading.add(cutKey(cut));
    }
    const { signal } = this.#aborts;
    try {
      const response = await this.#reads.readEventBodies(
        {
          sessionId: this.#sessionId,
          reads: cuts.map((cut) => ({
            cursor: cut.cursor,
            field: cut.field,
            from: { case: "offset", value: cut.keptBytes },
          })),
          maxBytes: BODY_BYTES,
        },
        signal
      );
      signal.throwIfAborted();
      const whole: EventEntry[] = [];
      const short: BodyCut[] = [];
      for (const body of response.bodies) {
        const entry = this.#entry(body.cursor);
        const kept = entry === undefined ? null : bodyText(entry, body.field);
        if (entry === undefined || kept === null || BigInt(utf8Bytes(kept)) !== body.offset) continue;
        whole.push(withBodyText(entry, body.field, kept + body.text));
        const keptBytes = body.offset + BigInt(utf8Bytes(body.text));
        if (keptBytes < body.fullBytes)
          short.push(
            create(BodyCutSchema, { cursor: body.cursor, field: body.field, fullBytes: body.fullBytes, keptBytes })
          );
      }
      for (const cut of cuts) {
        this.#bodyReading.delete(cutKey(cut));
        this.#bodyFailures.delete(cutKey(cut));
      }
      if (this.#preview)
        this.#preview.add(
          whole.filter((entry) => entry.cursor < this.#start),
          short
        );
      this.#fold.add(
        whole.filter((entry) => this.#bodyRange(entry.cursor) === this.#fold),
        short
      );
      // What the response's byte limit left out, or cut again, reads on.
      for (const cut of [...short, ...cuts.filter((cut) => !response.bodies.some((body) => sameBody(body, cut)))])
        this.#queueBody(cut);
      this.#changed();
    } catch (error) {
      for (const cut of cuts) this.#bodyReading.delete(cutKey(cut));
      if (this.#closed) return;
      if (signal.aborted) {
        for (const cut of cuts) this.#queueBody(cut);
        void this.#readBodies();
        return;
      }
      for (const cut of cuts) {
        const key = cutKey(cut);
        const delay = this.#bodyFailures.get(key)?.delay.next(undefined) ?? RETRY_BACKOFF.next();
        const retry = window.setTimeout(() => {
          this.#bodyFailures.delete(key);
          this.#queueBody(cut);
        }, delay.duration);
        this.#bodyFailures.set(key, { error: displayableError(error), delay, retry });
      }
      this.#publish();
    }
    void this.#readBodies();
  }

  // Command batches and older pages can fail independently before the user retries.
  async #attempt(read: () => Promise<void>): Promise<void> {
    const { signal } = this.#aborts;
    try {
      await read();
    } catch (error) {
      if (signal.aborted || this.#closed || this.#suspended) return;
      this.#error = displayableError(error);
      this.#failedReads.push(read);
      this.#publish();
    }
  }

  #entry(cursor: bigint): EventEntry | undefined {
    const entries = this.#bodyRange(cursor).entries;
    let low = 0;
    let high = entries.length;
    while (low < high) {
      const middle = (low + high) >> 1;
      if (entries[middle].cursor < cursor) low = middle + 1;
      else high = middle;
    }
    return entries[low]?.cursor === cursor ? entries[low] : undefined;
  }

  #changed(): void {
    this.#publish();
    if (this.#cache === null || !this.#shown || this.#closed) return;
    window.clearTimeout(this.#save);
    this.#save = window.setTimeout(() => this.#saveNow(), SAVE_DELAY_MS);
  }

  #saveNow(): void {
    window.clearTimeout(this.#save);
    this.#save = undefined;
    if (this.#cache === null || !this.#shown || this.#closed) return;
    void this.#cache.save({ ...this.#range(), earlier: this.#earlier });
  }

  #range(): SavedRange {
    return {
      entries: this.#fold.entries.map((entry) => toBinary(EventEntrySchema, entry)),
      cuts: this.#fold.cuts.map((cut) => toBinary(BodyCutSchema, cut)),
      start: String(this.#start),
      through: String(this.#through),
      olderAvailable: this.#olderAvailable,
    };
  }

  #publish(): void {
    const held = this.#fold.rows;
    const start = this.#start;
    this.#state = {
      // A row the window's entries changed, such as an item continued into it, shows; one only the
      // context made stays out.
      rows: this.#shown ? held.filter((row) => row.entity.case === "command" || row.revisionCursor >= start) : [],
      held,
      shown: this.#shown,
      caughtUp: this.#caughtUp,
      olderAvailable: this.#olderAvailable,
      loadingOlderSince: this.#loadingOlderSince,
      connection: this.#connection.phase === "live" && !this.#caughtUp ? this.#catchingUp : this.#connection,
      error: this.#error ?? (this.#preview && this.#newerError),
    };
    this.notify();
  }
}

function cutKey(cut: { cursor: bigint; field: number }): string {
  return `${cut.cursor}/${cut.field}`;
}

function sameBody(body: { cursor: bigint; field: number }, cut: BodyCut): boolean {
  return body.cursor === cut.cursor && body.field === cut.field;
}
