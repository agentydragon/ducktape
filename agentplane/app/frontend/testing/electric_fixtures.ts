import type { Route } from "./fetch_mock";
import { electricLive, electricShape, electricSubset, publishShapeChanges } from "./network";
import { CONVERSATION_EPOCH } from "./thread_fixture";
import { payloadBodies, payloadKey } from "./thread_rows";

/** Encode the database-facing Electric row, including PostgreSQL bytea and bool columns. */
function electricEntity(row: Record<string, unknown>): Record<string, unknown> {
  const value = { ...row };
  const state = value.state as Uint8Array;
  value.state = "\\x" + Array.from(state, (b) => b.toString(16).padStart(2, "0")).join("");
  value.pending = String(value.pending);
  return value;
}

interface Subset {
  where?: string;
  params?: Record<string, string>;
  order_by?: string;
  limit?: number;
}

function subsetOf(query: URLSearchParams, body: string | undefined): Subset {
  if (query.get("projection_epoch") !== CONVERSATION_EPOCH) {
    throw new Error("thread shapes must name the resolved thread fold projection epoch");
  }
  if (body === undefined) throw new Error("a subset is POSTed with its parameters in the body");
  return JSON.parse(body) as Subset;
}

/** The proxy's entity subset forms, evaluated over the fixture rows. */
function entitySubset(rows: Record<string, unknown>[], subset: Subset): Record<string, unknown>[] {
  const index = (row: Record<string, unknown>) => BigInt(String(row.entity_index));
  const newestFirst = (selected: Record<string, unknown>[]) =>
    selected.sort((left, right) => (index(right) > index(left) ? 1 : index(right) < index(left) ? -1 : 0));
  const selected =
    subset.where === undefined && subset.order_by === "entity_index DESC"
      ? newestFirst(rows)
      : subset.where === "entity_index < $1" && subset.order_by === "entity_index DESC"
        ? newestFirst(rows.filter((row) => index(row) < BigInt(subset.params?.["1"] ?? "0")))
        : subset.where === "entity_kind = 'view_state'"
          ? rows.filter((row) => row.entity_kind === "view_state")
          : subset.where === "entity_kind = 'command' AND pending = true"
            ? rows.filter((row) => row.entity_kind === "command" && row.pending === "true")
            : subset.where === "entity_kind = 'command' AND entity_id = ANY($1)"
              ? rows.filter(
                  (row) =>
                    row.entity_kind === "command" &&
                    (JSON.parse(`[${(subset.params?.["1"] ?? "{}").slice(1, -1)}]`) as string[]).includes(
                      String(row.entity_id)
                    )
                )
              : undefined;
  if (selected === undefined) throw new Error(`the proxy admits no entity subset ${JSON.stringify(subset)}`);
  return selected.slice(0, subset.limit);
}

function shapeRow(
  relation: string,
  value: Record<string, unknown>,
  operation: "insert" | "update" | "delete" = "insert"
) {
  const identity =
    relation === "thread_entity"
      ? [value.thread_id, value.projection_epoch, value.entity_kind, value.entity_id]
      : [
          value.thread_id,
          value.projection_epoch,
          value.owner_cursor,
          value.owner_id,
          value.field,
          value.generation,
          value.chunk_index,
        ];
  return {
    headers: { relation: ["public", relation] as ["public", string], operation },
    key: `"public"."${relation}"/${identity.map((part) => JSON.stringify(String(part))).join("/")}`,
    // PostgreSQL JSON columns arrive as their JSON representation; ShapeStream parses this scalar.
    value: relation === "thread_payload_chunk" ? { ...value, text: JSON.stringify(value.text) } : value,
  };
}

function entitiesHandle(threadId: string): string {
  return `visual-entities-${threadId}`;
}

function chunksHandle(threadId: string, field: string): string {
  return `visual-chunks-${threadId}-${field}`;
}

/** A thread entity row History's fold wrote, at its position in the thread's write order. */
export interface EntityWrite {
  operation: "insert" | "update";
  row: Record<string, unknown>;
  index: number;
}

/** Publish one fold commit's entity rows, as Electric delivers them on the thread's open entity shape. */
export function publishEntityWrites(threadId: string, writes: readonly EntityWrite[]): void {
  publishShapeChanges(
    entitiesHandle(threadId),
    writes.map(({ operation, row, index }) =>
      shapeRow("thread_entity", electricEntity({ ...row, entity_index: String(index) }), operation)
    )
  );
}

/**
 * Append a chunk to a payload generation, for later subsets and on the thread's open chunk shape.
 * `field` is the payload table's name for it.
 */
export function publishChunk(
  threadId: string,
  owner: { cursor: number; id: string },
  field: string,
  generation: number,
  text: string
): void {
  const key = payloadKey(owner.id, field, String(generation));
  const body = payloadBodies.get(key) ?? { ownerCursor: owner.cursor, chunks: [] };
  payloadBodies.set(key, body);
  body.chunks.push(text);
  publishShapeChanges(chunksHandle(threadId, field), [
    shapeRow(
      "thread_payload_chunk",
      chunkRow(threadId, owner.id, field, String(generation), body, body.chunks.length - 1)
    ),
  ]);
}

function chunkRow(
  threadId: string,
  ownerId: string,
  field: string,
  generation: string,
  body: { ownerCursor: number; chunks: string[] },
  index: number
): Record<string, unknown> {
  return {
    thread_id: threadId,
    projection_epoch: CONVERSATION_EPOCH,
    owner_cursor: String(body.ownerCursor),
    owner_id: ownerId,
    field,
    generation,
    chunk_index: String(index),
    text: body.chunks[index],
  };
}

/** Read the current scene's rows and flags on each Shape request. */
export function electricRoutes(
  threadState: { threadEntityRows(threadId: string): Record<string, unknown>[] },
  flags: ReadonlySet<string>
): Route[] {
  return [
    [
      "GET",
      /^\/threads\/([0-9a-f-]+)\/sync\/entities$/,
      (match, query, signal) =>
        query.get("live") !== "true"
          ? electricShape([], entitiesHandle(match[1]))
          : flags.has("entityStreamDisconnected")
            ? Response.json({ detail: "thread shape is temporarily unavailable" }, { status: 503 })
            : electricLive(entitiesHandle(match[1]), query.get("offset"), undefined, signal),
    ],
    [
      "POST",
      /^\/threads\/([0-9a-f-]+)\/sync\/entities$/,
      (match, query, _signal, body) => {
        // Electric indexes entities in the order they were first written.
        const rows = threadState
          .threadEntityRows(match[1])
          .map((row, index) => electricEntity({ ...row, entity_index: String(index) }))
          .map((row) =>
            flags.has("entitySegmentsWithheld") && row.entity_kind === "view_state"
              ? { ...row, cursor: "8", revision_cursor: "8" }
              : row
          );
        return electricSubset(
          entitySubset(rows, subsetOf(query, body)).map((row) => shapeRow("thread_entity", row)),
          entitiesHandle(match[1]),
          "thread_entity"
        );
      },
    ],
    [
      "GET",
      /^\/threads\/([0-9a-f-]+)\/sync\/chunks\/([a-z_]+)$/,
      (match, query, signal) =>
        query.get("live") === "true"
          ? electricLive(chunksHandle(match[1], match[2]), query.get("offset"), "thread_payload_chunk", signal)
          : electricShape([], chunksHandle(match[1], match[2]), "thread_payload_chunk"),
    ],
    [
      "POST",
      /^\/threads\/([0-9a-f-]+)\/sync\/chunks\/([a-z_]+)$/,
      (match, query, _signal, body) => {
        const params = subsetOf(query, body).params ?? {};
        const rows = Array.from({ length: Object.keys(params).length / 2 }, (_, index) => ({
          ownerId: params[String(2 * index + 1)],
          generation: params[String(2 * index + 2)],
        })).flatMap(({ ownerId, generation }) => {
          const body = payloadBodies.get(payloadKey(ownerId, match[2], generation));
          return (body?.chunks ?? []).map((_, index) =>
            shapeRow("thread_payload_chunk", chunkRow(match[1], ownerId, match[2], generation, body!, index))
          );
        });
        return electricSubset(rows, chunksHandle(match[1], match[2]), "thread_payload_chunk");
      },
    ],
  ];
}
