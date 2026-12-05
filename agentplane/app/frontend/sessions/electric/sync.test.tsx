// @vitest-environment happy-dom

/**
 * The store over Electric's real `ShapeStream`, against a fake of the sync routes behind `fetch`:
 * what these pin is which requests the store makes and what it keeps of the answers.
 */
import { act, type JSX, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { create, fromJson, toJson, type JsonValue, type MessageInitShape } from "@bufbuild/protobuf";

import { createThreadSync, threadSync } from "./sync";
import { Shape, type ShapeFactory } from "./shape";
import { EpochWindow } from "./window";
import { VIEW_STATE } from "./subsets";
import { ELECTRIC_SCHEMAS, electricEntityVariant } from "../testing/electric_entity";
import { Operation } from "../../../../proto/command_pb";
import { ItemKind } from "../../../../proto/event_pb";
import { type ThreadSync, type ThreadWindow } from "../thread_sync";
import {
  ReadThreadEntitiesRequestSchema,
  ReadThreadEntitiesResponseSchema,
  ThreadCommandOutcome,
  ThreadCommandSchema,
  ThreadEntitySchema,
  ThreadFeedStatus,
  ThreadItemSchema,
  ThreadPayloadField,
  ThreadPayloadReferenceSchema,
  ThreadViewStateSchema,
  type ReadThreadEntitiesRequest,
  type ThreadEntity,
  type ThreadPayloadReference,
} from "../../../../history_service/api/history/history_service_pb";

type Json = Record<string, unknown>;

function key(relation: string, row: Json): string {
  const identity = Object.entries(ELECTRIC_SCHEMAS[relation]!)
    .filter(([, column]) => column.pk_index !== undefined)
    .map(([name]) => JSON.stringify(String(row[name])));
  return `"public"."${relation}"/${identity.join("/")}`;
}

function change(relation: string, operation: "insert" | "update" | "delete", row: Json): Json {
  return { key: key(relation, row), value: row, headers: { relation: ["public", relation], operation } };
}

function headers(relation: string, handle: string, offset = "0_0"): HeadersInit {
  return {
    "content-type": "application/json",
    "electric-handle": handle,
    "electric-offset": offset,
    "electric-cursor": "1",
    "electric-schema": JSON.stringify(ELECTRIC_SCHEMAS[relation]),
  };
}

function relationOf(path: string): string {
  return path === "entities" ? "thread_entity" : "thread_payload_chunk";
}

// Encode generated fixture variants at the Electric SQL-row boundary.
function entityRow(
  entity: ThreadEntity["entity"],
  {
    cursor,
    epoch = "epoch-1",
    entityId,
    entityIndex = cursor,
    revisionCursor = cursor,
  }: {
    cursor: string;
    epoch?: string;
    entityId: string;
    entityIndex?: string;
    revisionCursor?: string;
  }
): Json {
  const { kind, pending, state } = electricEntityVariant(entity);
  return {
    thread_id: "thread",
    projection_epoch: epoch,
    entity_kind: kind,
    entity_id: entityId,
    entity_index: entityIndex,
    cursor,
    revision_cursor: revisionCursor,
    pending: String(pending),
    state: JSON.stringify(state),
  };
}

function item(
  index: number | string,
  epoch = "epoch-1",
  init: MessageInitShape<typeof ThreadItemSchema> = {},
  extra: { entityId?: string; entityIndex?: string; revisionCursor?: string } = {}
): Json {
  const cursor = String(index);
  return entityRow(
    { case: "item", value: create(ThreadItemSchema, { kind: ItemKind.ASSISTANT_TEXT, turnId: "turn", ...init }) },
    {
      cursor,
      epoch,
      entityId: extra.entityId ?? `item-${index}`,
      entityIndex: extra.entityIndex,
      revisionCursor: extra.revisionCursor,
    }
  );
}

function viewState(through: string, epoch = "epoch-1"): Json {
  return entityRow(
    {
      case: "viewState",
      value: create(ThreadViewStateSchema, {
        controls: {},
        operational: { status: ThreadFeedStatus.ACTIVE, lastVerifiedCursor: BigInt(through) },
      }),
    },
    { cursor: "0", epoch, entityId: "current", revisionCursor: through }
  );
}

function command(id: string, index: number, init: MessageInitShape<typeof ThreadCommandSchema> = {}): Json {
  const state = create(ThreadCommandSchema, {
    operation: Operation.SUBMIT_INPUT,
    outcome: ThreadCommandOutcome.FAILED,
    outcomeCursor: BigInt(index),
    ...init,
  });
  return entityRow(
    { case: "command", value: state },
    { cursor: String(index), entityId: id, revisionCursor: String(state.outcomeCursor || BigInt(index)) }
  );
}

function textRef(owner: string, chunks: number, cursor = 1n, generation = cursor): ThreadPayloadReference {
  return create(ThreadPayloadReferenceSchema, {
    projectionEpoch: "epoch-1",
    ownerCursor: cursor,
    ownerId: owner,
    field: ThreadPayloadField.TEXT,
    revisionCursor: cursor,
    generation,
    chunkCount: BigInt(chunks),
  });
}

function chunk(owner: string, index: number, text: string, cursor = "1", generation = cursor): Json {
  return {
    thread_id: "thread",
    projection_epoch: "epoch-1",
    owner_cursor: cursor,
    owner_id: owner,
    field: "text",
    generation,
    chunk_index: String(index),
    // Electric sends JSON columns as JSON-encoded scalars; its client decodes this to a string.
    text: JSON.stringify(text),
  };
}

interface Subset {
  where?: string;
  params?: Record<string, string>;
  order_by?: string;
  limit?: number;
}

/** A live read's SSE connection: what it asked for, and where its events go. */
interface Connection {
  query: URLSearchParams;
  events: ReadableStreamDefaultController<Uint8Array>;
}

/**
 * The proxy's routes over in-memory rows, one Electric shape per path. A live read is an SSE
 * connection, open until the reader leaves or a test ends it.
 */
class FakeSync {
  epoch = "epoch-1";
  through = "70";
  /** Whether the thread has a fold: a scope read before it has one is held, as the proxy holds it. */
  folded = true;
  entities: Json[] = [];
  chunks: Json[] = [];
  /** Settles before a page before the tail answers: with a response to answer instead, or with none. */
  olderPage: (() => Promise<Response | undefined>) | null = null;
  beforeTailPage: (() => Promise<void>) | null = null;
  /** Whether the shapes are out of reach, as over a dropped network: every read of one fails unanswered. */
  unreachable = false;
  /** Whether the reader's login has expired: every read of a shape is refused 401. */
  loggedOut = false;
  /** Whether a live read goes unanswered, as one does until its connection opens: only its reader's
   * abort ends it. */
  liveUnanswered = false;
  /** How many live reads are waiting for an answer. */
  waiting = 0;
  /** How many reads of bodies have reached the proxy, and what each waits for before it is answered. */
  bodyReads = 0;
  beforeBodyRead: ((read: number) => Promise<void>) | null = null;
  /** Whether every read of bodies is refused 400, as one the proxy rejects is. */
  refusingBodies = false;
  /** How many live reads of entities are still to be refused 400, which stops the client. */
  refusingLive = 0;
  /** Held generated scope reads let tests publish watch changes while one read is in flight. */
  beforeScopeRead: (() => Promise<void>) | null = null;
  readonly scopeBodies: ReadThreadEntitiesRequest[] = [];
  readonly requests: { thread: string; method: string; path: string; query: URLSearchParams; subset: Subset | null }[] =
    [];
  readonly #live = new Map<string, Connection>();
  readonly #scopeWatchers = new Set<ReadableStreamDefaultController<Uint8Array>>();
  // Handles Electric has rotated away from, each with the one its 409 names instead.
  readonly #rotated = new Map<string, string>();
  // Each subset answers from further along the log than any stream has read.
  #snapshots = 0;

  fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const url = new URL(input instanceof Request ? input.url : String(input), window.location.href);
    const method = init?.method ?? "GET";
    const pathname = url.pathname;
    if (pathname === "/upstream/history/v1/session-summaries:watch") {
      this.requests.push({ thread: "", method, path: "scope-watch", query: url.searchParams, subset: null });
      return this.#scopeWatch(init?.signal ?? undefined);
    }
    const scopeMatch = pathname.match(/^\/upstream\/history\/v1\/sessions\/([^/]+)\/entities$/);
    if (scopeMatch !== null) {
      const thread = decodeURIComponent(scopeMatch[1]!);
      this.requests.push({ thread, method, path: "scope", query: url.searchParams, subset: null });
      if (typeof init?.body !== "string") return Response.json({ message: "missing request body" }, { status: 400 });
      const request = fromJson(ReadThreadEntitiesRequestSchema, JSON.parse(init.body) as JsonValue);
      this.scopeBodies.push(request);
      if (
        method !== "POST" ||
        request.projectionEpoch !== "" ||
        request.window.case !== "range" ||
        request.window.value.startEntityIndex !== 0n ||
        request.window.value.limit !== 1
      ) {
        return Response.json({ message: "invalid generated scope request" }, { status: 400 });
      }
      if (this.loggedOut) return Response.json({ detail: "test session expired" }, { status: 401 });
      if (this.unreachable) throw new TypeError("Failed to fetch");
      await this.beforeScopeRead?.();
      return this.folded ? this.scope() : Response.json({ detail: "Session is not recorded" }, { status: 404 });
    }
    const subset = typeof init?.body === "string" ? (JSON.parse(init.body) as Subset) : null;
    const [thread, syncPath] = pathname.replace("/threads/", "").split("/sync/");
    this.requests.push({ thread: decodeURIComponent(thread), method, path: syncPath, query: url.searchParams, subset });
    if (this.loggedOut) return Response.json({ detail: "test session expired" }, { status: 401 });
    if (this.unreachable) throw new TypeError("Failed to fetch");
    if (url.searchParams.get("projection_epoch") !== this.epoch) return Response.json({}, { status: 410 });
    const relation = relationOf(syncPath);
    // Electric resolves a shape's handle from its definition.
    const handle = url.searchParams.get("handle") ?? `${syncPath}-1`;
    const successor = this.#rotated.get(handle);
    if (successor !== undefined) return Response.json([], { status: 409, headers: headers(relation, successor) });
    if (subset !== null && relation === "thread_entity" && subset.where === undefined) await this.beforeTailPage?.();
    const instead = subset?.where === "entity_index < $1" ? await this.olderPage?.() : undefined;
    if (instead !== undefined) return instead;
    if (subset !== null) {
      if (relation === "thread_payload_chunk") await this.beforeBodyRead?.(++this.bodyReads);
      if (relation === "thread_payload_chunk" && this.refusingBodies)
        return Response.json({ message: "test refusal" }, { status: 400 });
      const rows = relation === "thread_entity" ? this.#entitySubset(subset) : this.#bodySubset(subset);
      return new Response(
        JSON.stringify({
          data: rows.map((row) => change(relation, "insert", row)),
          metadata: { snapshot_mark: 1, database_lsn: "1", xip_list: [], xmin: "1", xmax: "1" },
        }),
        { headers: headers(relation, handle, `${++this.#snapshots}00_0`) }
      );
    }
    const offset = url.searchParams.get("offset") ?? "now";
    // Nothing has changed since any offset a reader names, so a catch-up read hands it back.
    const position = offset === "now" || offset === "-1" ? "0_0" : offset;
    if (url.searchParams.get("live") !== "true")
      return Response.json([{ headers: { control: "up-to-date" } }], {
        headers: { ...headers(relation, handle, position), "electric-up-to-date": "" },
      });
    if (url.searchParams.get("live_sse") !== "true")
      return Response.json({ message: "the store follows shapes over SSE" }, { status: 400 });
    if (syncPath === "entities" && this.refusingLive > 0) {
      this.refusingLive--;
      return Response.json({ message: "test refusal" }, { status: 400 });
    }
    if (this.liveUnanswered) {
      this.waiting++;
      return new Promise((_, reject) =>
        init?.signal?.addEventListener("abort", () => {
          this.waiting--;
          reject(new DOMException("aborted", "AbortError"));
        })
      );
    }
    const body = new ReadableStream<Uint8Array>({
      start: (events) => {
        this.#live.set(syncPath, { query: url.searchParams, events });
        init?.signal?.addEventListener("abort", () => {
          if (this.#live.get(syncPath)?.events === events) this.#live.delete(syncPath);
          events.error(new DOMException("aborted", "AbortError"));
        });
      },
    });
    return new Response(body, {
      headers: { ...headers(relation, handle, position), "content-type": "text/event-stream" },
    });
  };

  scope(): Response {
    return Response.json(
      toJson(
        ReadThreadEntitiesResponseSchema,
        create(ReadThreadEntitiesResponseSchema, {
          projectionEpoch: this.epoch,
          throughCursor: BigInt(this.through),
        })
      )
    );
  }

  publishScopeChange(): void {
    for (const controller of this.#scopeWatchers) controller.enqueue(this.#scopeFrame());
  }

  #scopeFrame(): Uint8Array {
    return new TextEncoder().encode('{"result":{"changed":{}}}\n');
  }

  #scopeWatch(signal?: AbortSignal): Response {
    const body = new ReadableStream<Uint8Array>({
      start: (controller) => {
        this.#scopeWatchers.add(controller);
        controller.enqueue(this.#scopeFrame());
        signal?.addEventListener(
          "abort",
          () => {
            this.#scopeWatchers.delete(controller);
            try {
              controller.close();
            } catch {
              // The stream reader may already have cancelled this response.
            }
          },
          { once: true }
        );
      },
      cancel: () => {
        // The abort callback also removes controllers; cancellation is idempotent.
      },
    });
    return new Response(body, { headers: { "content-type": "application/x-ndjson" } });
  }

  /** The offset the shape's open SSE connection reads from. */
  async liveOffset(path: string): Promise<string | null> {
    return (await this.#connection(path)).query.get("offset");
  }

  /** Deliver changes on the shape's SSE connection as Electric does: an event each, then up-to-date. */
  async send(path: string, messages: (relation: string) => Json[]): Promise<void> {
    const { events } = await this.#connection(path);
    const batch = [...messages(relationOf(path)), { headers: { control: "up-to-date" } }];
    const stream = batch.map((message) => `data: ${JSON.stringify(message)}\n\n`).join("");
    await act(async () => events.enqueue(new TextEncoder().encode(stream)));
  }

  /** End the shape's SSE connection, as Electric does once it has been open a minute. */
  async close(path: string): Promise<void> {
    const { events } = await this.#connection(path);
    this.#live.delete(path);
    await act(async () => events.close());
  }

  /** Rotate the shape to `successor`, as Electric does when it retires a log: the reconnect gets 409. */
  async rotate(path: string, successor: string): Promise<void> {
    this.#rotated.set((await this.#connection(path)).query.get("handle")!, successor);
    await this.close(path);
  }

  /** Make Electric answer a read of the shape at `handle` as it does one of a retired log: with a 409 naming `successor`. */
  retire(handle: string, successor: string): void {
    this.#rotated.set(handle, successor);
  }

  posted(path: string): Subset[] {
    return this.requests
      .filter((request) => request.method === "POST" && request.path === path)
      .map((request) => request.subset!);
  }

  async #connection(path: string): Promise<Connection> {
    await vi.waitFor(() => {
      if (!this.#live.has(path)) throw new Error(`No live connection at ${path}`);
    });
    return this.#live.get(path)!;
  }

  #entitySubset(subset: Subset): Json[] {
    const index = (row: Json) => BigInt(String(row.entity_index));
    const newestFirst = (rows: Json[]) =>
      [...rows].sort((left, right) => (index(right) > index(left) ? 1 : index(right) < index(left) ? -1 : 0));
    const bound = BigInt(subset.params?.["1"] ?? "0");
    const rows =
      subset.where === undefined
        ? newestFirst(this.entities)
        : subset.where === "entity_index < $1"
          ? newestFirst(this.entities.filter((row) => index(row) < bound))
          : subset.where === "entity_kind = 'view_state'"
            ? this.entities.filter((row) => row.entity_kind === "view_state")
            : subset.where === "entity_kind = 'command' AND pending = true"
              ? this.entities.filter((row) => row.entity_kind === "command" && row.pending === "true")
              : this.entities.filter(
                  (row) =>
                    row.entity_kind === "command" &&
                    (JSON.parse(`[${subset.params!["1"].slice(1, -1)}]`) as string[]).includes(String(row.entity_id))
                );
    return rows.slice(0, subset.limit);
  }

  #bodySubset(subset: Subset): Json[] {
    const params = subset.params ?? {};
    const bodies = Array.from({ length: Object.keys(params).length / 2 }, (_, index) => [
      params[String(2 * index + 1)],
      params[String(2 * index + 2)],
    ]);
    return this.chunks.filter((row) =>
      bodies.some(([owner, generation]) => row.owner_id === owner && row.generation === generation)
    );
  }
}

let root: ReturnType<typeof createRoot> | undefined;

async function render(element: ReactNode): Promise<HTMLDivElement> {
  const container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  await act(async () => root?.render(element));
  return container;
}

function stubSync(): FakeSync {
  const sync = new FakeSync();
  vi.stubGlobal("fetch", sync.fetch);
  return sync;
}

afterEach(async () => {
  await act(async () => root?.unmount());
  root = undefined;
  document.body.replaceChildren();
  vi.unstubAllGlobals();
});

function renderThread(
  children: ReactNode,
  threads: ThreadSync = createThreadSync(),
  threadId = "thread"
): Promise<HTMLDivElement> {
  return render(
    <threads.Thread key={threadId} threadId={threadId}>
      {children}
    </threads.Thread>
  );
}

/** The reader moves to another thread in the same view, as the app's `key` on the thread makes it. */
async function switchThread(threads: ThreadSync, threadId: string, children: ReactNode): Promise<void> {
  await act(async () =>
    root?.render(
      <threads.Thread key={threadId} threadId={threadId}>
        {children}
      </threads.Thread>
    )
  );
}

/** What a view shows of the thread: nothing until its window opens, and no rows until that has caught up. */
function Shown({ children }: { children: (rows: ThreadEntity[], history: ThreadWindow) => JSX.Element }): JSX.Element {
  const { window: shown } = threadSync.useThread();
  return shown === null ? <></> : children(shown.rows, shown);
}

function Rows({ rows, history }: { rows: ThreadEntity[]; history: ThreadWindow }): JSX.Element {
  const items = rows.filter((row) => row.entity.case === "item");
  return (
    <>
      <p data-testid="items">{items.map((row) => `${row.entityId}@${row.revisionCursor.toString()}`).join(" ")}</p>
      <button disabled={!history.olderAvailable} aria-busy={history.loadingOlder} onClick={history.loadOlder}>
        older
      </button>
      {history.error && <p role="alert">{history.error}</p>}
      {history.connection.phase === "reconnecting" && <p role="status">{history.connection.lastError}</p>}
    </>
  );
}

function Body({ id, reference }: { id: string; reference: ThreadPayloadReference }): JSX.Element {
  const { body, error, retry } = threadSync.usePayload(reference);
  return (
    <>
      <p data-body={id} data-stopped={error ?? undefined}>
        {body ?? "loading"}
      </p>
      {error && <button onClick={retry}>retry {id}</button>}
    </>
  );
}

function textReference(entity: ThreadEntity): ThreadPayloadReference | undefined {
  return entity.entity.case === "item" ? entity.entity.value.textRef : undefined;
}

function Commands({ ids }: { ids: readonly string[] }): JSX.Element {
  const rows = threadSync.useCommandRows(ids);
  return <p data-testid="commands">{rows.map((row) => row.entityId).join(",")}</p>;
}

function itemsShown(container: HTMLElement): string[] {
  return (container.querySelector('[data-testid="items"]')?.textContent ?? "").split(" ").filter(Boolean);
}

function reconnecting(container: HTMLElement): boolean {
  return container.querySelector('[role="status"]') !== null;
}

function thread(sync: FakeSync, count: number, epoch = "epoch-1"): void {
  sync.entities = [viewState(sync.through, epoch), ...Array.from({ length: count }, (_, n) => item(n + 1, epoch))];
}

it("keeps protobuf uint64 cursors exact above JavaScript's safe integer range", async () => {
  const sync = stubSync();
  const cursor = 9_007_199_254_740_993n;
  const cursorText = cursor.toString();
  sync.through = cursorText;
  sync.entities = [
    viewState(cursorText),
    item(
      cursorText,
      "epoch-1",
      { textRef: textRef("big-item", 1, cursor, cursor) },
      {
        entityId: "big-item",
        entityIndex: cursorText,
      }
    ),
  ];
  sync.chunks = [chunk("big-item", 0, "large cursor body", cursorText, cursorText)];

  const container = await renderThread(
    <Shown>
      {(rows) => (
        <>
          <p data-testid="items">
            {rows
              .filter((row) => row.entity.case === "item")
              .map((row) => row.entityId)
              .join(" ")}
          </p>
          {rows.map((row) => {
            const reference = textReference(row);
            return reference ? <Body key={row.entityId} id={row.entityId} reference={reference} /> : null;
          })}
        </>
      )}
    </Shown>
  );

  await vi.waitFor(() => expect(bodyText(container, "big-item")).toBe("large cursor body"));
  expect(container.querySelector('[data-testid="items"]')?.textContent).toBe("big-item");
  expect(sync.posted("chunks/text")[0]?.params).toEqual({ "1": "big-item", "2": cursorText });
});

it.each([
  ["negative entity index", "-1"],
  ["entity index above PostgreSQL BIGINT", "9223372036854775808"],
])("rejects a %s from Electric", async (_description, entityIndex) => {
  const sync = stubSync();
  sync.through = "1";
  sync.entities = [viewState("1"), item(1, "epoch-1", {}, { entityIndex })];

  const container = await renderThread(<Shown>{(rows, history) => <Rows rows={rows} history={history} />}</Shown>);

  await vi.waitFor(() => expect(container.querySelector('[role="alert"]')).not.toBeNull());
  expect(itemsShown(container)).toEqual([]);
});

it("rejects a payload reference beyond PostgreSQL BIGINT", async () => {
  const sync = stubSync();
  sync.through = "1";
  const outOfRange = 9_223_372_036_854_775_808n;
  sync.entities = [viewState("1"), item(1, "epoch-1", { textRef: textRef("item-1", 1, outOfRange) })];

  const container = await renderThread(<Shown>{(rows, history) => <Rows rows={rows} history={history} />}</Shown>);

  await vi.waitFor(() => expect(container.querySelector('[role="alert"]')).not.toBeNull());
  expect(itemsShown(container)).toEqual([]);
});

it("keeps a failed settings command in the shared window after a different browser sent it", async () => {
  const sync = stubSync();
  const failed = command("model-from-another-browser", 2, {
    operation: Operation.CHANGE_MODEL,
    outcome: ThreadCommandOutcome.FAILED,
    outcomeCursor: 3n,
    outcomeReason: "Model unavailable",
    requestedValue: "next-model",
  });
  sync.entities = [viewState(sync.through), failed];
  const container = await renderThread(
    <Shown>
      {(rows) => (
        <p data-testid="projected-commands">
          {rows
            .filter((row) => row.entity.case === "command")
            .map((row) => row.entityId)
            .join(",")}
        </p>
      )}
    </Shown>
  );
  await vi.waitFor(() =>
    expect(container.querySelector('[data-testid="projected-commands"]')?.textContent).toBe(
      "model-from-another-browser"
    )
  );
});

it("opens one shape on the tail and pages older rows into it", async () => {
  const sync = stubSync();
  thread(sync, 130);
  const container = await renderThread(<Shown>{(rows, history) => <Rows rows={rows} history={history} />}</Shown>);
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(90));
  expect(itemsShown(container)).toContain("item-41@41");

  const older = container.querySelector("button")!;
  await act(async () => older.click());
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(120));
  await act(async () => older.click());
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(130));
  expect(older.disabled).toBe(true);

  // The proxy admits these forms exactly.
  expect(sync.posted("entities")).toContainEqual({
    where: "entity_index < $1",
    params: { "1": "41" },
    order_by: "entity_index DESC",
    limit: 30,
  });
  // One shape: every request after the first names its handle.
  expect(new Set(sync.requests.map((request) => request.path))).toEqual(new Set(["scope", "scope-watch", "entities"]));
  expect(new Set(sync.requests.map((request) => request.query.get("handle")).filter(Boolean))).toEqual(
    new Set(["entities-1"])
  );
});

function olderPages(sync: FakeSync): Subset[] {
  return sync.posted("entities").filter((subset) => subset.where === "entity_index < $1");
}

it("shows a page before the tail as loading until it lands, and asks for it once however often asked", async () => {
  const sync = stubSync();
  thread(sync, 130);
  const container = await renderThread(<Shown>{(rows, history) => <Rows rows={rows} history={history} />}</Shown>);
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(90));
  // Reading the tail in is itself several of these same-shaped requests; only ones from here on
  // are the button's.
  const before = olderPages(sync).length;
  let land: () => void = () => undefined;
  sync.olderPage = () => new Promise((resolve) => (land = () => resolve(undefined)));
  const older = container.querySelector("button")!;

  await act(async () => older.click());
  await vi.waitFor(() => expect(olderPages(sync).length - before).toBe(1));
  expect(older.getAttribute("aria-busy")).toBe("true");
  await act(async () => older.click());

  await act(async () => land());
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(120));
  expect(older.getAttribute("aria-busy")).toBe("false");
  expect(olderPages(sync).length - before).toBe(1);
});

it("asks for no page before the tail after one stopped the window", async () => {
  const sync = stubSync();
  thread(sync, 130);
  const container = await renderThread(<Shown>{(rows, history) => <Rows rows={rows} history={history} />}</Shown>);
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(90));
  // Reading the tail in is itself several of these same-shaped requests; only ones from here on
  // are the button's.
  const before = olderPages(sync).length;
  sync.olderPage = async () => Response.json({ message: "test refusal" }, { status: 400 });
  const older = container.querySelector("button")!;

  await act(async () => older.click());
  await vi.waitFor(() => expect(container.querySelector('[role="alert"]')).not.toBeNull());
  await vi.waitFor(() => expect(older.getAttribute("aria-busy")).toBe("false"));
  await act(async () => older.click());
  expect(older.getAttribute("aria-busy")).toBe("false");
  expect(olderPages(sync).length - before).toBe(1);
});

it("asks for no page before the tail after one found the window's epoch gone", async () => {
  const sync = stubSync();
  thread(sync, 130);
  const container = await renderThread(<Shown>{(rows, history) => <Rows rows={rows} history={history} />}</Shown>);
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(90));
  const before = olderPages(sync).length;
  // The History read cannot open a new window because this session is not folded.
  sync.folded = false;
  sync.epoch = "epoch-2";
  const older = container.querySelector("button")!;

  await act(async () => older.click());
  await vi.waitFor(() => expect(sync.requests.filter((request) => request.path === "scope").length).toBeGreaterThan(1));
  await vi.waitFor(() => expect(older.getAttribute("aria-busy")).toBe("false"));
  await act(async () => older.click());
  expect(older.getAttribute("aria-busy")).toBe("false");
  expect(olderPages(sync).length - before).toBe(1);
});

it("waits for a summary change when History has not recorded the Session, then opens it", async () => {
  const sync = stubSync();
  thread(sync, 3);
  sync.folded = false;
  const container = await renderThread(<Shown>{(rows, history) => <Rows rows={rows} history={history} />}</Shown>);

  await vi.waitFor(() => expect(sync.requests.filter((request) => request.path === "scope")).toHaveLength(1));
  // No window has opened: the view has nothing to show yet.
  expect(container.textContent).toBe("");

  sync.folded = true;
  sync.publishScopeChange();
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(3));
  expect(sync.requests.filter((request) => request.path === "scope")).toHaveLength(2);
  expect(sync.scopeBodies[0]?.projectionEpoch).toBe("");
  const window = sync.scopeBodies[0]?.window;
  if (window?.case !== "range") throw new Error("expected a range window");
  expect(window.value.startEntityIndex).toBe(0n);
  expect(window.value.limit).toBe(1);
  expect(sync.requests.find((request) => request.path === "scope-watch")?.query.size).toBe(0);
});

it("uses a valid scope despite repeated unrelated summary changes during the read", async () => {
  const sync = stubSync();
  thread(sync, 3);
  let release: () => void = () => undefined;
  const held = new Promise<void>((resolve) => (release = resolve));
  sync.beforeScopeRead = () => held;
  const container = await renderThread(<Shown>{(rows, history) => <Rows rows={rows} history={history} />}</Shown>);
  await vi.waitFor(() => expect(sync.scopeBodies).toHaveLength(1));

  for (let index = 0; index < 20; index++) sync.publishScopeChange();
  await new Promise((resolve) => window.setTimeout(resolve, 0));
  release();

  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(3));
  expect(sync.scopeBodies).toHaveLength(1);
});

it("applies live changes to the rows it holds, and new rows, but not rows it has not loaded", async () => {
  const sync = stubSync();
  thread(sync, 130);
  const container = await renderThread(<Shown>{(rows, history) => <Rows rows={rows} history={history} />}</Shown>);
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(90));

  await sync.send("entities", (relation) => [
    change(relation, "update", item(130, "epoch-1", {}, { revisionCursor: "131" })),
    change(relation, "update", item(5, "epoch-1", {}, { revisionCursor: "72" })),
    change(relation, "insert", item(131)),
  ]);

  await vi.waitFor(() => expect(itemsShown(container)).toContain("item-131@131"));
  expect(itemsShown(container)).toContain("item-130@131");
  expect(itemsShown(container).some((shown) => shown.startsWith("item-5@"))).toBe(false);
});

it("keeps reading the live log from where it was when a subset answers from further along", async () => {
  const sync = stubSync();
  thread(sync, 130);
  const container = await renderThread(<Shown>{(rows, history) => <Rows rows={rows} history={history} />}</Shown>);
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(90));
  const reading = await sync.liveOffset("entities");

  await act(async () => container.querySelector("button")!.click());
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(120));

  // The stream reads on from where it was, so what the subset's position is past still reaches it.
  expect(await sync.liveOffset("entities")).toBe(reading);
  await sync.send("entities", (relation) => [
    change(relation, "update", item(130, "epoch-1", {}, { revisionCursor: "131" })),
  ]);
  await vi.waitFor(() => expect(itemsShown(container)).toContain("item-130@131"));
});

it("says it is reconnecting while Electric's client retries a failed read, until one succeeds", async () => {
  const sync = stubSync();
  thread(sync, 3);
  const container = await renderThread(<Shown>{(rows, history) => <Rows rows={rows} history={history} />}</Shown>);
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(3));
  expect(reconnecting(container)).toBe(false);

  sync.unreachable = true;
  // The live read ends, as a dropped connection ends it, and its reconnect finds no network.
  await sync.close("entities");
  await vi.waitFor(() => expect(reconnecting(container)).toBe(true));
  expect(container.querySelector('[role="status"]')?.textContent).toBe("Failed to fetch");
  expect(itemsShown(container)).toHaveLength(3);

  sync.unreachable = false;
  // The client's first retry follows the failure within a second.
  await vi.waitFor(() => expect(reconnecting(container)).toBe(false), { timeout: 2_000 });
  await sync.send("entities", (relation) => [change(relation, "insert", item(4))]);
  await vi.waitFor(() => expect(itemsShown(container)).toContain("item-4@4"));
});

it("follows a stopped window on from where its log was read, by itself, showing the error meanwhile", async () => {
  const sync = stubSync();
  thread(sync, 3);
  const container = await renderThread(<Shown>{(rows, history) => <Rows rows={rows} history={history} />}</Shown>);
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(3));
  const reading = await sync.liveOffset("entities");
  const scopes = sync.requests.filter((request) => request.path === "scope").length;

  sync.refusingLive = 1;
  await sync.close("entities");
  await vi.waitFor(() => expect(container.querySelector('[role="alert"]')).not.toBeNull());
  expect(itemsShown(container)).toHaveLength(3);

  // The first attempt follows the failure within a second.
  await vi.waitFor(() => expect(container.querySelector('[role="alert"]')).toBeNull(), { timeout: 2_000 });
  expect(await sync.liveOffset("entities")).toBe(reading);
  expect(sync.requests.filter((request) => request.path === "scope")).toHaveLength(scopes);
  await sync.send("entities", (relation) => [
    change(relation, "update", item(3, "epoch-1", {}, { revisionCursor: "71" })),
    change(relation, "insert", item(4)),
  ]);
  await vi.waitFor(() => expect(itemsShown(container)).toContain("item-4@4"));
  expect(itemsShown(container).filter((shown) => shown.startsWith("item-3@"))).toEqual(["item-3@71"]);
});

it("sends the browser to log in when a shape read finds the login expired, and shows the thread no error", async () => {
  const replace = vi.fn();
  vi.stubGlobal("location", { href: window.location.href, pathname: "/", hash: "#/threads/thread", replace });
  const sync = stubSync();
  thread(sync, 3);
  sync.loggedOut = true;
  const container = await renderThread(<Shown>{(rows, history) => <Rows rows={rows} history={history} />}</Shown>);

  await vi.waitFor(() => expect(replace.mock.calls).toEqual([["/auth/login"]]));
  // Refused reads never reach Electric's client, which would stop the window on them.
  expect(container.querySelector('[role="alert"]')).toBeNull();
  expect(reconnecting(container)).toBe(false);
});

it("does not take a live read it abandoned for a subset as a failed one", async () => {
  const sync = stubSync();
  thread(sync, 130);
  sync.liveUnanswered = true;
  const container = await renderThread(<Shown>{(rows, history) => <Rows rows={rows} history={history} />}</Shown>);
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(90));
  await vi.waitFor(() => expect(sync.waiting).toBe(1));
  // Reading the tail in is itself several of these same-shaped requests; only ones from here on
  // are the button's.
  const before = olderPages(sync).length;
  let land: () => void = () => undefined;
  sync.olderPage = () => new Promise((resolve) => (land = () => resolve(undefined)));

  // The page's subset aborts the live read still awaiting its answer, and holds the stream until it lands.
  await act(async () => container.querySelector("button")!.click());
  await vi.waitFor(() => expect(olderPages(sync).length - before).toBe(1));
  expect(sync.waiting).toBe(0);
  expect(reconnecting(container)).toBe(false);
  await act(async () => land());
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(120));
  expect(reconnecting(container)).toBe(false);
});

it("re-reads a retired epoch's scope and swaps windows under the same children", async () => {
  const sync = stubSync();
  thread(sync, 3);
  const container = await renderThread(
    <Shown>
      {(rows, history) => (
        <>
          <input aria-label="draft" />
          <Rows rows={rows} history={history} />
        </>
      )}
    </Shown>
  );
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(3));
  const draft = container.querySelector("input")!;

  sync.epoch = "epoch-2";
  thread(sync, 4, "epoch-2");
  // The proxy refuses the reconnect for the old epoch.
  await sync.close("entities");

  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(4));
  expect(container.querySelector("input")).toBe(draft);
  expect(sync.requests.filter((request) => request.path === "scope")).toHaveLength(2);
});

it("re-reads the scope as soon as the live log retires its epoch", async () => {
  const sync = stubSync();
  thread(sync, 3);
  const container = await renderThread(<Shown>{(rows, history) => <Rows rows={rows} history={history} />}</Shown>);
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(3));
  const retired = sync.entities;
  const asked = sync.requests.length;

  sync.epoch = "epoch-2";
  thread(sync, 4, "epoch-2");
  // A rebuild moves every row out of the old epoch's shape, whose SSE connection stays open.
  await sync.send("entities", (relation) => retired.map((row) => change(relation, "delete", row)));

  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(4));
  expect(sync.requests.slice(asked).filter((request) => request.query.get("projection_epoch") === "epoch-1")).toEqual(
    []
  );
});

it("reloads as many rows as it held when Electric retires the shape's log, dropping deleted ones", async () => {
  const sync = stubSync();
  thread(sync, 130);
  const container = await renderThread(<Shown>{(rows, history) => <Rows rows={rows} history={history} />}</Shown>);
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(90));
  await act(async () => container.querySelector("button")!.click());
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(120));

  sync.entities = sync.entities.filter((row) => row.entity_id !== "item-50");
  await sync.rotate("entities", "entities-2");

  await vi.waitFor(() => expect(itemsShown(container)).not.toContain("item-50@50"));
  expect(itemsShown(container)).toHaveLength(120);
  expect(itemsShown(container)).toContain("item-10@10");
});

it("accepts a saved page with a separate command beyond its upper boundary", () => {
  const sync = stubSync();
  const scope = create(ReadThreadEntitiesResponseSchema, { projectionEpoch: sync.epoch, throughCursor: 0n });
  const row = (index: number, command = false): [string, JsonValue] => [
    `row-${index}`,
    toJson(
      ThreadEntitySchema,
      create(ThreadEntitySchema, {
        entityIndex: BigInt(index),
        entity: command ? { case: "command", value: create(ThreadCommandSchema) } : undefined,
      })
    ),
  ];
  const saved = {
    rows: [row(10), row(11), row(12), row(50, true)],
    lowest: "10",
    highest: "12",
    exhausted: false,
    position: { handle: "entities-1", offset: "100_0" as const },
  };
  const epoch = new EpochWindow("thread", scope, vi.fn(), null, null, saved);
  expect(epoch.getState().rows).toHaveLength(4);
  epoch.close();
  expect(
    () => new EpochWindow("thread", scope, vi.fn(), null, null, { ...saved, rows: [row(10), row(12), row(50, true)] })
  ).toThrow("incomplete page");
  expect(() => new EpochWindow("thread", scope, vi.fn(), null, null, { ...saved, rows: [row(10), row(11)] })).toThrow(
    "incomplete page"
  );
  const oldSaved = { ...saved, highest: undefined, rows: [row(10), row(11), row(12)] };
  const oldEpoch = new EpochWindow("thread", scope, vi.fn(), null, null, oldSaved);
  expect(oldEpoch.getState().rows).toHaveLength(3);
  oldEpoch.close();
  expect(() => new EpochWindow("thread", scope, vi.fn(), null, null, { ...saved, highest: undefined })).toThrow(
    "incomplete page"
  );
});

it("keeps held rows when a second must-refetch arrives before the first reload finishes", async () => {
  const sync = stubSync();
  thread(sync, 130);
  const messages: Array<Parameters<ShapeFactory>[1]> = [];
  const makeShape: ShapeFactory = (url, onMessages, onError, onAttempt, from) => {
    messages.push(onMessages);
    return new Shape(url, onMessages, onError, onAttempt, from);
  };
  const scope = create(ReadThreadEntitiesResponseSchema, {
    projectionEpoch: sync.epoch,
    throughCursor: BigInt(sync.through),
  });
  const epoch = new EpochWindow("thread", scope, vi.fn(), null, null, null, makeShape);
  try {
    const items = () => epoch.getState().rows.filter((row) => row.entity.case === "item");
    await vi.waitFor(() => expect(items()).toHaveLength(90));
    epoch.loadOlder();
    await vi.waitFor(() => expect(items()).toHaveLength(120));

    const tails = () => sync.requests.filter((r) => r.path === "entities" && r.subset && r.subset.where === undefined);
    const before = tails().length;
    let release: () => void = () => undefined;
    sync.beforeTailPage = () => {
      sync.beforeTailPage = null;
      return new Promise((resolve) => (release = resolve));
    };
    const retired = { headers: { control: "must-refetch" } } as Parameters<Parameters<ShapeFactory>[1]>[0][number];
    await act(async () => messages[0]!([retired]));
    await vi.waitFor(() => expect(tails()).toHaveLength(before + 1));
    await act(async () => messages[0]!([retired]));
    await act(async () => release());
    await vi.waitFor(() => expect(tails()).toHaveLength(before + 2));
    await vi.waitFor(() => expect(items()).toHaveLength(120));
    expect(items().map((row) => row.entityId)).toContain("item-11");
  } finally {
    epoch.close();
  }
});

it("invalidates a restored position when its first subset encounters a retired handle", async () => {
  const sync = stubSync();
  thread(sync, 1);
  sync.retire("entities-1", "entities-2");
  const controls: string[] = [];
  const shape = new Shape(
    `${window.location.origin}/threads/thread/sync/entities?projection_epoch=epoch-1`,
    (messages) => {
      for (const message of messages) if (message.headers.control === "must-refetch") controls.push("must-refetch");
    },
    () => {},
    () => {},
    { handle: "entities-1", offset: "100_0" }
  );
  try {
    await Promise.all([shape.subset(VIEW_STATE), shape.subset(VIEW_STATE), shape.subset(VIEW_STATE)]);
    await vi.waitFor(() => expect(controls).toContain("must-refetch"));
    expect(
      sync.requests.some((request) => request.method === "POST" && request.query.get("handle") === "entities-1")
    ).toBe(true);
    expect(
      sync.requests.some((request) => request.method === "GET" && request.query.get("handle") === "entities-1")
    ).toBe(true);
    expect(
      sync.requests.some((request) => request.method === "POST" && request.query.get("handle") === "entities-2")
    ).toBe(true);
  } finally {
    shape.close();
  }
});

it("cancels a subset waiting for its retired stream when the shape closes", async () => {
  const sync = stubSync();
  sync.retire("entities-1", "entities-2");
  let reconnecting = false;
  vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit) => {
    if ((init?.method ?? "GET") === "GET") {
      if (sync.posted("entities").length > 0) reconnecting = true;
      return new Promise<Response>((_, reject) => {
        if (init?.signal?.aborted) reject(new DOMException("aborted", "AbortError"));
        else init?.signal?.addEventListener("abort", () => reject(new DOMException("aborted", "AbortError")));
      });
    }
    return sync.fetch(input, init);
  });
  const shape = new Shape(
    `${window.location.origin}/threads/thread/sync/entities?projection_epoch=epoch-1`,
    () => {},
    () => {},
    () => {},
    { handle: "entities-1", offset: "100_0" }
  );
  const pending = shape.subset(VIEW_STATE);
  await vi.waitFor(() => expect(reconnecting).toBe(true));
  shape.close();
  await expect(pending).rejects.toMatchObject({ name: "AbortError" });
});

it("cancels an in-flight snapshot when the shape closes", async () => {
  stubSync();
  let started = false;
  vi.stubGlobal("fetch", (_input: RequestInfo | URL, init?: RequestInit) => {
    if (init?.method === "POST") started = true;
    return new Promise<Response>((_, reject) => {
      if (init?.signal?.aborted) reject(new DOMException("aborted", "AbortError"));
      else init?.signal?.addEventListener("abort", () => reject(new DOMException("aborted", "AbortError")));
    });
  });
  const shape = new Shape(
    `${window.location.origin}/threads/thread/sync/entities?projection_epoch=epoch-1`,
    () => {},
    () => {},
    () => {},
    { handle: "entities-1", offset: "100_0" }
  );
  const pending = shape.subset(VIEW_STATE);
  await vi.waitFor(() => expect(started).toBe(true));
  shape.close();
  await expect(pending).rejects.toMatchObject({ name: "AbortError" });
});

it("does not start retirement recovery after a shape closes during a 409", async () => {
  const sync = stubSync();
  sync.retire("entities-1", "entities-2");
  vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
    const response = await sync.fetch(input, init);
    if (init?.method === "POST" && response.status === 409) shape.close();
    return response;
  });
  const shape = new Shape(
    `${window.location.origin}/threads/thread/sync/entities?projection_epoch=epoch-1`,
    () => {},
    () => {},
    () => {},
    { handle: "entities-1", offset: "100_0" }
  );
  await expect(shape.subset(VIEW_STATE)).rejects.toMatchObject({ name: "AbortError" });
});

it("waits for an in-flight subset before recovering a retired shape", async () => {
  const sync = stubSync();
  thread(sync, 1);
  sync.retire("entities-1", "entities-2");
  let releaseSecond!: () => void;
  const secondHeld = new Promise<void>((resolve) => {
    releaseSecond = resolve;
  });
  let started = 0;
  let firstAnswered = false;
  vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(input instanceof Request ? input.url : String(input));
    if (init?.method === "POST" && url.searchParams.get("handle") === "entities-1") {
      const number = ++started;
      if (number === 2) await secondHeld;
      const response = await sync.fetch(input, init);
      if (number === 1) firstAnswered = true;
      return response;
    }
    return sync.fetch(input, init);
  });
  const shape = new Shape(
    `${window.location.origin}/threads/thread/sync/entities?projection_epoch=epoch-1`,
    () => {},
    () => {},
    () => {},
    { handle: "entities-1", offset: "100_0" }
  );
  let failure: unknown = null;
  const first = shape.subset(VIEW_STATE).catch((error: unknown) => {
    failure = error;
    throw error;
  });
  const second = shape.subset(VIEW_STATE);
  // Attach a handler immediately so a failure while the second snapshot is held is observed.
  void first.catch(() => {});
  try {
    await vi.waitFor(() => expect(started).toBe(2));
    await vi.waitFor(() => expect(firstAnswered).toBe(true));
    await new Promise((resolve) => setTimeout(resolve, 10));
    expect(failure).toBeNull();
    releaseSecond();
    await Promise.all([first, second]);
  } finally {
    releaseSecond();
    shape.close();
  }
});

it("waits for a hidden tab to resume before recovering a retired shape", async () => {
  const sync = stubSync();
  thread(sync, 1);
  sync.retire("entities-1", "entities-2");
  let hidden = true;
  const visibility = vi.spyOn(document, "hidden", "get").mockImplementation(() => hidden);
  const shape = new Shape(
    `${window.location.origin}/threads/thread/sync/entities?projection_epoch=epoch-1`,
    () => {},
    () => {},
    () => {},
    { handle: "entities-1", offset: "100_0" }
  );
  const read = shape.subset(VIEW_STATE);
  try {
    await vi.waitFor(() => expect(sync.posted("entities")).toHaveLength(1));
    hidden = false;
    document.dispatchEvent(new Event("visibilitychange"));
    await read;
    expect(
      sync.requests.some((request) => request.method === "GET" && request.query.get("handle") === "entities-1")
    ).toBe(true);
  } finally {
    shape.close();
    visibility.mockRestore();
  }
});

it("resumes retirement recovery when a tab is hidden during the refresh", async () => {
  const sync = stubSync();
  thread(sync, 1);
  sync.retire("entities-1", "entities-2");
  let hidden = false;
  let held = false;
  const visibility = vi.spyOn(document, "hidden", "get").mockImplementation(() => hidden);
  vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(input instanceof Request ? input.url : String(input));
    if ((init?.method ?? "GET") === "GET" && sync.posted("entities").length > 0 && !held) {
      held = true;
      return new Promise<Response>((_, reject) => {
        if (init?.signal?.aborted) reject(new DOMException("aborted", "AbortError"));
        else init?.signal?.addEventListener("abort", () => reject(new DOMException("aborted", "AbortError")));
      });
    }
    if (url.searchParams.get("handle") === "entities-1" && init?.method !== "POST" && !held)
      return new Promise<Response>((_, reject) =>
        init?.signal?.addEventListener("abort", () => reject(new DOMException("aborted", "AbortError")))
      );
    return sync.fetch(input, init);
  });
  const shape = new Shape(
    `${window.location.origin}/threads/thread/sync/entities?projection_epoch=epoch-1`,
    () => {},
    () => {},
    () => {},
    { handle: "entities-1", offset: "100_0" }
  );
  const read = shape.subset(VIEW_STATE);
  try {
    await vi.waitFor(() => expect(held).toBe(true));
    hidden = true;
    document.dispatchEvent(new Event("visibilitychange"));
    hidden = false;
    document.dispatchEvent(new Event("visibilitychange"));
    await read;
  } finally {
    shape.close();
    visibility.mockRestore();
  }
});

it("keeps recovering if an old aborted read tears down the refresh waiter", async () => {
  const sync = stubSync();
  thread(sync, 1);
  sync.retire("entities-1", "entities-2");
  let reads = 0;
  let releaseOld!: () => void;
  let releaseNew!: () => void;
  const oldHeld = new Promise<void>((resolve) => {
    releaseOld = resolve;
  });
  const newHeld = new Promise<void>((resolve) => {
    releaseNew = resolve;
  });
  vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
    if ((init?.method ?? "GET") === "GET" && ++reads === 1) {
      await oldHeld;
      throw new DOMException("aborted", "AbortError");
    }
    if ((init?.method ?? "GET") === "GET" && reads === 2) await newHeld;
    return sync.fetch(input, init);
  });
  const shape = new Shape(
    `${window.location.origin}/threads/thread/sync/entities?projection_epoch=epoch-1`,
    () => {},
    () => {},
    () => {},
    { handle: "entities-1", offset: "100_0" }
  );
  try {
    await vi.waitFor(() => expect(reads).toBe(1));
    const pending = shape.subset(VIEW_STATE);
    let failure: unknown = null;
    void pending.catch((error: unknown) => {
      failure = error;
    });
    await vi.waitFor(() => expect(reads).toBeGreaterThanOrEqual(2));
    releaseOld();
    await new Promise((resolve) => setTimeout(resolve, 10));
    expect(failure).toBeNull();
    releaseNew();
    await pending;
  } finally {
    releaseOld();
    releaseNew();
    shape.close();
  }
});

it("loads the bodies in view in one read, as far as each reference spans, and follows appends", async () => {
  const sync = stubSync();
  sync.through = "2";
  sync.entities = [
    viewState("2"),
    item(1, "epoch-1", { textRef: textRef("item-1", 2) }),
    item(2, "epoch-1", { textRef: textRef("item-2", 1, 2n) }),
  ];
  sync.chunks = [
    chunk("item-1", 0, "Hel"),
    chunk("item-1", 1, "lo"),
    chunk("item-1", 2, " there"),
    chunk("item-2", 0, "Bye", "2"),
  ];
  const container = await renderThread(
    <Shown>
      {(rows) => (
        <>
          {rows.map((row) => {
            const reference = textReference(row);
            return reference ? <Body key={row.entityId} id={row.entityId} reference={reference} /> : null;
          })}
        </>
      )}
    </Shown>
  );
  const body = (id: string) => container.querySelector(`[data-body="${id}"]`)?.textContent;
  await vi.waitFor(() => expect([body("item-1"), body("item-2")]).toEqual(["Hello", "Bye"]));
  const [read, ...others] = sync.posted("chunks/text");
  expect(others).toEqual([]);
  expect(read.where).toBe("(owner_id = $1 AND generation = $2) OR (owner_id = $3 AND generation = $4)");
  const params = read.params!;
  expect(new Set([`${params["1"]}@${params["2"]}`, `${params["3"]}@${params["4"]}`])).toEqual(
    new Set(["item-1@1", "item-2@2"])
  );

  await sync.send("chunks/text", (relation) => [change(relation, "insert", chunk("item-1", 3, "!"))]);
  await sync.send("entities", (relation) => [
    change(relation, "update", item(1, "epoch-1", { textRef: textRef("item-1", 4) })),
  ]);
  await vi.waitFor(() => expect(body("item-1")).toBe("Hello there!"));
});

it("decodes a NUL-containing JSON payload chunk from Electric as the original string", async () => {
  const sync = stubSync();
  sync.through = "1";
  sync.entities = [viewState("1"), item(1, "epoch-1", { textRef: textRef("item-1", 1) })];
  sync.chunks = [chunk("item-1", 0, "before\u0000after")];
  const container = await renderThread(
    <Shown>
      {(rows) => (
        <>
          {rows.map((row) => {
            const reference = textReference(row);
            return reference ? <Body key={row.entityId} id={row.entityId} reference={reference} /> : null;
          })}
        </>
      )}
    </Shown>
  );

  await vi.waitFor(() =>
    expect(container.querySelector('[data-body="item-1"]')?.textContent).toBe("before\u0000after")
  );
});

it("loads commands by id as a quoted array", async () => {
  const sync = stubSync();
  // Older than the tail: only a read by id loads them.
  thread(sync, 40);
  sync.entities.push(command('say "hi"', 41), command("other", 42));
  for (const row of sync.entities)
    if (row.entity_kind === "item") row.entity_index = String(Number(row.entity_index) + 2);
  sync.entities.find((row) => row.entity_id === 'say "hi"')!.entity_index = "1";
  sync.entities.find((row) => row.entity_id === "other")!.entity_index = "2";
  const container = await renderThread(<Shown>{() => <Commands ids={['say "hi"', "missing"]} />}</Shown>);
  await vi.waitFor(() => expect(container.querySelector('[data-testid="commands"]')?.textContent).toBe('say "hi"'));
  expect(sync.posted("entities")).toContainEqual({
    where: "entity_kind = 'command' AND entity_id = ANY($1)",
    params: { "1": '{"missing","say \\"hi\\""}' },
    order_by: "entity_index DESC",
    limit: 2,
  });
});

it("aborts an in-flight command subset when its thread is left", async () => {
  const sync = stubSync();
  thread(sync, 40);
  let pending: AbortSignal | undefined;
  let aborted = false;
  vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    if (typeof init?.body === "string" && (JSON.parse(init.body) as Subset).where?.includes("entity_id = ANY")) {
      return new Promise((_, reject) => {
        pending = init.signal ?? undefined;
        pending?.addEventListener("abort", () => {
          aborted = true;
          reject(pending?.reason);
        });
      });
    }
    return sync.fetch(input, init);
  });
  await renderThread(<Shown>{() => <Commands ids={["test-pending-command"]} />}</Shown>);
  await vi.waitFor(() => expect(pending).toBeDefined());

  await act(async () => root?.unmount());
  root = undefined;
  expect(aborted).toBe(true);
});

const itemsView = <Shown>{(rows, history) => <Rows rows={rows} history={history} />}</Shown>;
const bodiesView = (
  <Shown>
    {(rows) => (
      <>
        {rows.map((row) => {
          const reference = textReference(row);
          return reference ? <Body key={row.entityId} id={row.entityId} reference={reference} /> : null;
        })}
      </>
    )}
  </Shown>
);

/** What the thread asked of the proxy since `mark` requests had been made. */
function since(sync: FakeSync, mark: number, threadId: string): FakeSync["requests"] {
  return sync.requests.slice(mark).filter((request) => request.thread === threadId);
}

/** A thread of 130 rows, opened on its tail and paged back once, with its live log followed. */
async function pagedThread(
  sync: FakeSync,
  threads: ThreadSync
): Promise<{ container: HTMLDivElement; reading: string | null }> {
  thread(sync, 130);
  const container = await renderThread(itemsView, threads);
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(90));
  await act(async () => container.querySelector("button")!.click());
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(120));
  return { container, reading: await sync.liveOffset("entities") };
}

it("reads only what changed when the reader comes back to a thread, keeping the pages it had loaded", async () => {
  const sync = stubSync();
  const threads = createThreadSync();
  const { container, reading } = await pagedThread(sync, threads);
  const retainedItems = itemsShown(container);
  await switchThread(threads, "other", itemsView);
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(90));
  const left = sync.requests.length;

  // The thread moved on while the reader was away.
  sync.through = "71";
  await switchThread(threads, "thread", itemsView);
  await vi.waitFor(() => expect(since(sync, left, "thread").some((request) => request.path === "entities")).toBe(true));
  // The saved pages stay visible until the live log delivers the new item.
  expect(itemsShown(container)).toEqual(retainedItems);

  await sync.send("entities", (relation) => [
    change(relation, "update", viewState("71")),
    change(relation, "insert", item(131)),
  ]);
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(121));
  expect(itemsShown(container)).toContain("item-11@11");

  const asked = since(sync, left, "thread");
  expect(asked.filter((request) => request.method === "POST" && request.path !== "scope")).toEqual([]);
  // The log is read on from where the reader left it.
  const [read] = asked.filter((request) => request.path === "entities");
  expect([read.query.get("handle"), read.query.get("offset")]).toEqual(["entities-1", reading]);
});

it("shows the rows it held at once on coming back to a thread that has not moved", async () => {
  const sync = stubSync();
  const threads = createThreadSync();
  const { container } = await pagedThread(sync, threads);
  await switchThread(threads, "other", itemsView);
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(90));
  const left = sync.requests.length;

  await switchThread(threads, "thread", itemsView);

  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(120));
  expect(
    since(sync, left, "thread").filter((request) => request.method === "POST" && request.path !== "scope")
  ).toEqual([]);
});

it("opens a new window on coming back to a thread whose epoch changed while the reader was away", async () => {
  const sync = stubSync();
  const threads = createThreadSync();
  const { container } = await pagedThread(sync, threads);
  await switchThread(threads, "other", itemsView);
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(90));
  const left = sync.requests.length;

  sync.epoch = "epoch-2";
  thread(sync, 4, "epoch-2");
  await switchThread(threads, "thread", itemsView);

  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(4));
  expect(since(sync, left, "thread").filter((request) => request.query.get("projection_epoch") === "epoch-1")).toEqual(
    []
  );
});

it("reads as many rows as it held when the log it was to follow on from has been retired meanwhile", async () => {
  const sync = stubSync();
  const threads = createThreadSync();
  const { container } = await pagedThread(sync, threads);
  await switchThread(threads, "other", itemsView);
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(90));

  sync.retire("entities-1", "entities-2");
  sync.entities = sync.entities.filter((row) => row.entity_id !== "item-50");
  await switchThread(threads, "thread", itemsView);

  await vi.waitFor(() => expect(itemsShown(container)).not.toContain("item-50@50"));
  expect(itemsShown(container)).toHaveLength(120);
  expect(itemsShown(container)).toContain("item-10@10");
});

function bodyText(container: HTMLElement, id = "item-1"): string | null | undefined {
  return container.querySelector(`[data-body="${id}"]`)?.textContent;
}

/** Why the body shown for `id` stopped loading: null while it has not, undefined where none is shown. */
function bodyStopped(container: HTMLElement, id: string): string | null | undefined {
  return container.querySelector(`[data-body="${id}"]`)?.getAttribute("data-stopped");
}

function threadWithBody(sync: FakeSync): void {
  sync.through = "2";
  sync.entities = [viewState("2"), item(1, "epoch-1", { textRef: textRef("item-1", 2) })];
  sync.chunks = [chunk("item-1", 0, "Hel"), chunk("item-1", 1, "lo")];
}

it("keeps the bodies it held when the reader leaves a thread, and follows their appends on coming back", async () => {
  const sync = stubSync();
  threadWithBody(sync);
  const threads = createThreadSync();
  const container = await renderThread(bodiesView, threads);
  await vi.waitFor(() => expect(bodyText(container)).toBe("Hello"));
  await sync.liveOffset("chunks/text");
  await switchThread(threads, "other", <></>);
  const left = sync.requests.length;

  await switchThread(threads, "thread", bodiesView);

  await vi.waitFor(() => expect(bodyText(container)).toBe("Hello"));
  await sync.send("chunks/text", (relation) => [change(relation, "insert", chunk("item-1", 2, " there"))]);
  await sync.send("entities", (relation) => [
    change(relation, "update", item(1, "epoch-1", { textRef: textRef("item-1", 3) })),
  ]);
  await vi.waitFor(() => expect(bodyText(container)).toBe("Hello there"));
  expect(
    since(sync, left, "thread").filter((request) => request.method === "POST" && request.path !== "scope")
  ).toEqual([]);
});

it("reads the bodies it held again on coming back when their log was retired meanwhile", async () => {
  const sync = stubSync();
  threadWithBody(sync);
  const threads = createThreadSync();
  const container = await renderThread(bodiesView, threads);
  await vi.waitFor(() => expect(bodyText(container)).toBe("Hello"));
  await sync.liveOffset("chunks/text");
  await switchThread(threads, "other", <></>);
  const left = sync.requests.length;

  sync.retire("chunks/text-1", "chunks/text-2");
  sync.chunks.push(chunk("item-1", 2, " there"));
  await switchThread(threads, "thread", bodiesView);
  await sync.send("entities", (relation) => [
    change(relation, "update", item(1, "epoch-1", { textRef: textRef("item-1", 3) })),
  ]);

  await vi.waitFor(() => expect(bodyText(container)).toBe("Hello there"));
  expect(
    since(sync, left, "thread").filter((request) => request.path === "chunks/text" && request.method === "POST")
  ).toHaveLength(1);
});

it("reads the bodies in view again when Electric retires their log, for the chunks written meanwhile", async () => {
  const sync = stubSync();
  threadWithBody(sync);
  const container = await renderThread(bodiesView);
  await vi.waitFor(() => expect(bodyText(container)).toBe("Hello"));
  const before = sync.posted("chunks/text").length;

  // Written while the log was rebuilt, so on neither its old nor its new life.
  sync.chunks.push(chunk("item-1", 2, " there"));
  await sync.rotate("chunks/text", "chunks/text-2");
  await sync.send("entities", (relation) => [
    change(relation, "update", item(1, "epoch-1", { textRef: textRef("item-1", 3) })),
  ]);

  await vi.waitFor(() => expect(bodyText(container)).toBe("Hello there"));
  expect(sync.posted("chunks/text").length - before).toBe(1);
});

/** A thread whose first body has loaded, and whose second row arrives with a body the proxy refuses to read. */
async function threadWithRefusedBody(sync: FakeSync): Promise<HTMLDivElement> {
  threadWithBody(sync);
  const container = await renderThread(bodiesView);
  await vi.waitFor(() => expect(bodyText(container)).toBe("Hello"));
  sync.refusingBodies = true;
  await sync.send("entities", (relation) => [
    change(relation, "insert", item(2, "epoch-1", { textRef: textRef("item-2", 1, 2n) })),
  ]);
  await vi.waitFor(() => expect(bodyStopped(container, "item-2")).not.toBeNull());
  return container;
}

it("stops only the bodies a refused read left unloaded, whatever arrives for the others", async () => {
  const sync = stubSync();
  const container = await threadWithRefusedBody(sync);

  expect(bodyStopped(container, "item-1")).toBeNull();
  await sync.send("chunks/text", (relation) => [change(relation, "insert", chunk("item-1", 2, " there"))]);
  await sync.send("entities", (relation) => [
    change(relation, "update", item(1, "epoch-1", { textRef: textRef("item-1", 3) })),
  ]);
  await vi.waitFor(() => expect(bodyText(container)).toBe("Hello there"));
  expect(bodyStopped(container, "item-1")).toBeNull();
  expect(bodyStopped(container, "item-2")).not.toBeNull();
});

it("takes a body as no longer stopped once its chunks arrive", async () => {
  const sync = stubSync();
  const container = await threadWithRefusedBody(sync);

  sync.refusingBodies = false;
  await sync.send("chunks/text", (relation) => [change(relation, "insert", chunk("item-2", 0, "Bye", "2"))]);

  await vi.waitFor(() => expect(bodyText(container, "item-2")).toBe("Bye"));
  expect(bodyStopped(container, "item-2")).toBeNull();
});

it("reads a stopped body again on retry", async () => {
  const sync = stubSync();
  const container = await threadWithRefusedBody(sync);

  sync.refusingBodies = false;
  sync.chunks.push(chunk("item-2", 0, "Bye", "2"));
  await act(async () =>
    [...container.querySelectorAll("button")].find((button) => button.textContent === "retry item-2")!.click()
  );

  await vi.waitFor(() => expect(bodyText(container, "item-2")).toBe("Bye"));
  expect(bodyStopped(container, "item-2")).toBeNull();
});

it("reads a stopped body again by itself", async () => {
  const sync = stubSync();
  const container = await threadWithRefusedBody(sync);

  sync.refusingBodies = false;
  sync.chunks.push(chunk("item-2", 0, "Bye", "2"));

  // The first attempt follows the failure within a second.
  await vi.waitFor(() => expect(bodyText(container, "item-2")).toBe("Bye"), { timeout: 2_000 });
  expect(bodyStopped(container, "item-2")).toBeNull();
});

it("retains the windows of the last few threads the reader left, not every one", async () => {
  const sync = stubSync();
  thread(sync, 3);
  const threads = createThreadSync();
  const container = await renderThread(itemsView, threads);
  await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(3));
  const visit = async (threadId: string) => {
    await switchThread(threads, threadId, itemsView);
    await vi.waitFor(() => expect(itemsShown(container)).toHaveLength(3));
  };
  for (let n = 1; n <= 9; n++) await visit(`other-${n}`);

  // The first thread left is the one forgotten; the latest is not.
  let mark = sync.requests.length;
  await visit("thread");
  expect(since(sync, mark, "thread").some((request) => request.method === "POST" && request.path === "entities")).toBe(
    true
  );
  mark = sync.requests.length;
  await visit("other-9");
  expect(
    since(sync, mark, "other-9").filter((request) => request.method === "POST" && request.path === "entities")
  ).toEqual([]);
});

/** The owners of the bodies the thread's reads named, in the order they were read. */
function ownersRead(sync: FakeSync): string[] {
  return sync
    .posted("chunks/text")
    .flatMap((read) => Object.entries(read.params ?? {}).filter(([index]) => Number(index) % 2 === 1))
    .map(([, owner]) => owner);
}

function threadWithBodies(sync: FakeSync, owners: readonly string[]): void {
  sync.through = String(owners.length);
  sync.entities = [
    viewState(sync.through),
    ...owners.map((owner, index) => {
      const cursor = BigInt(index + 1);
      const entityId = `item-${index + 1}`;
      return item(index + 1, "epoch-1", { textRef: textRef(entityId, 1, cursor) });
    }),
  ];
  sync.chunks = owners.map((owner, index) => chunk(`item-${index + 1}`, 0, `text of ${owner}`, String(index + 1)));
}

it("reads the bodies of every row it holds, not only the ones in view, and has them when a reader shows one", async () => {
  const sync = stubSync();
  threadWithBodies(sync, ["a", "b", "c"]);
  const threads = createThreadSync();
  // Nothing in this view shows a body.
  await renderThread(itemsView, threads);
  await vi.waitFor(() => expect([...ownersRead(sync)].sort()).toEqual(["item-1", "item-2", "item-3"]));

  await switchThread(threads, "thread", bodiesView);
  await vi.waitFor(() => expect(bodyText(document.body)).toBe("text of a"));
  expect(sync.posted("chunks/text")).toHaveLength(1);
});

it("reads the bodies of the rows a page adds, as it reads those of the tail", async () => {
  const sync = stubSync();
  threadWithBodies(
    sync,
    Array.from({ length: 130 }, (_, index) => `body-${index}`)
  );
  const container = await renderThread(itemsView);
  await vi.waitFor(() => expect(ownersRead(sync)).toHaveLength(90));

  await act(async () => container.querySelector("button")!.click());

  await vi.waitFor(() => expect(ownersRead(sync)).toHaveLength(120));
  expect(new Set(ownersRead(sync)).size).toBe(120);
});

it("reads a body a reader shows ahead of the ones waiting to be read ahead, which go one batch at a time", async () => {
  const sync = stubSync();
  const owners = Array.from({ length: 45 }, (_, index) => `body-${index}`);
  threadWithBodies(sync, owners);
  let release: () => void = () => undefined;
  const held = new Promise<void>((resolve) => (release = resolve));
  // The second read ahead is under way for as long as the test holds it.
  sync.beforeBodyRead = async (read) => {
    if (read === 2) await held;
  };
  const threads = createThreadSync();
  await renderThread(itemsView, threads);
  await vi.waitFor(() => expect(sync.posted("chunks/text")).toHaveLength(2));

  // The oldest row is among the last the reads ahead would reach.
  await switchThread(
    threads,
    "thread",
    <Shown>
      {(rows) => {
        const oldest = rows.find((row) => row.entityId === "item-1")!;
        return <Body id={oldest.entityId} reference={textReference(oldest)!} />;
      }}
    </Shown>
  );

  await vi.waitFor(() => expect(bodyText(document.body)).toBe("text of body-0"));
  // Its own read, and no further one ahead while the second is held.
  expect(sync.posted("chunks/text")).toHaveLength(3);
  release();
  await vi.waitFor(() => expect(ownersRead(sync)).toHaveLength(45));
  expect(new Set(ownersRead(sync))).toEqual(new Set(owners.map((_, index) => `item-${index + 1}`)));
});
