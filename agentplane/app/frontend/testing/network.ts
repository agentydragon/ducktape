/** Electric Shape, event stream and watch responses for the app harness. */

import type { DescMethodServerStreaming, MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { ELECTRIC_SCHEMAS } from "../sessions/testing/electric_entity";
import { RpcStream } from "./connect_fetch";
import { controllableStream } from "./stream_lifecycle";

/** A real Electric HTTP shape batch: row operations followed by a completed-snapshot control. */
export interface ElectricShapeMessage {
  headers:
    | { relation: ["public", string]; operation: "insert" | "update" | "delete"; snapshot_mark?: number }
    | { control: "snapshot-end" | "up-to-date" | "must-refetch" };
  key?: string;
  value?: Record<string, unknown>;
}

/**
 * Build the same JSON and protocol headers Electric's `ShapeStream` consumes in production, so the
 * thread store's column mapping, typed rows, and catch-up boundary are exercised by the browser
 * bundle.
 */
function relationSchema(rows: readonly ElectricShapeMessage[], fallback = "thread_entity") {
  const relation = rows[0]?.headers && "relation" in rows[0].headers ? rows[0].headers.relation[1] : fallback;
  const schema = ELECTRIC_SCHEMAS[relation];
  if (schema === undefined) throw new Error(`no Electric schema for ${relation}`);
  return schema;
}

function shapeHeaders(handle: string, schema: (typeof ELECTRIC_SCHEMAS)[string]): HeadersInit {
  return {
    "content-type": "application/json",
    "electric-cursor": "1674440",
    "electric-handle": handle,
    "electric-offset": "0_0",
    "electric-schema": JSON.stringify(schema),
    "electric-has-data": "true",
  };
}

/** Full-log response for immutable chunk shapes and changes-only stream continuations. */
export function electricShape(rows: readonly ElectricShapeMessage[], handle: string, relation?: string): Response {
  const schema = relationSchema(rows, relation);
  return new Response(
    JSON.stringify([...rows, { headers: { control: "snapshot-end" } }, { headers: { control: "up-to-date" } }]),
    {
      headers: {
        ...shapeHeaders(handle, schema),
        "electric-up-to-date": "",
      },
    }
  );
}

/**
 * A live SSE response that has not carried a change yet. Fetch itself settles, while Electric's
 * event reader waits until the store closes the shape.
 */
export function electricLive(handle: string, relation?: string, signal?: AbortSignal): Response {
  const schema = ELECTRIC_SCHEMAS[relation ?? "thread_entity"];
  if (schema === undefined) throw new Error(`no Electric schema for ${relation}`);
  const body = controllableStream<Uint8Array>(signal);
  return new Response(body.stream, {
    headers: { ...shapeHeaders(handle, schema), "content-type": "text/event-stream" },
  });
}

interface StreamKey {
  method: DescMethodServerStreaming;
  resource?: string;
}

const publishedStreams = new Set<StreamKey & { publish: () => void }>();

/** Publish to the selected RPC and, for per-resource watches, just that resource. */
export function publishStreams(method: DescMethodServerStreaming, resource?: string): void {
  for (const stream of publishedStreams) {
    if (stream.method === method && stream.resource === resource) stream.publish();
  }
}

type WatchFrame<M extends DescMethodServerStreaming> = MessageInitShape<M["output"]>;

/** A live Connect watch: snapshot frames first, then delta frames when a fixture publishes. */
export function liveRpcWatch<M extends DescMethodServerStreaming>(
  method: M,
  initial: readonly WatchFrame<M>[],
  updates: () => readonly WatchFrame<M>[],
  signal: AbortSignal | undefined,
  drop = false,
  resource?: string
): RpcStream<WatchFrame<M>> {
  let published: (StreamKey & { publish: () => void }) | null = null;
  const stream = controllableStream<WatchFrame<M>>(signal, () => {
    if (published !== null) publishedStreams.delete(published);
  });
  if (!drop) {
    published = {
      method,
      resource,
      publish: () => {
        for (const frame of updates()) stream.send(frame);
      },
    };
    if (!signal?.aborted) publishedStreams.add(published);
  }
  for (const frame of initial) stream.send(frame);
  if (drop) stream.drop(new ConnectError("the harness dropped this stream", Code.Unavailable));
  return new RpcStream(stream.stream);
}

export function rpcWatch<T>(results: readonly T[], signal: AbortSignal | undefined): RpcStream<T> {
  return new RpcStream(watchStream(results, signal));
}

/** Emit one server-sent event and hold the connection open until the reader leaves. */
export function eventStream(event: string, data: unknown, signal: AbortSignal | undefined): Response {
  const text = `event: ${event}\ndata: ${JSON.stringify(data)}\n\n`;
  return new Response(watchStream([new TextEncoder().encode(text)], signal), {
    headers: { "content-type": "text/event-stream" },
  });
}

function watchStream<T>(initial: readonly T[], signal: AbortSignal | undefined): ReadableStream<T> {
  const stream = controllableStream<T>(signal);
  for (const frame of initial) stream.send(frame);
  return stream.stream;
}

/**
 * A subset snapshot: Electric returns operations in a subset envelope rather than the append-only
 * shape log. The snapshot mark links each row to the PostgreSQL visibility metadata and lets the
 * client discard overlapping streamed changes.
 */
export function electricSubset(rows: readonly ElectricShapeMessage[], handle: string, relation: string): Response {
  const schema = relationSchema(rows, relation);
  const snapshotMark = 974_778_392;
  const data = rows.map((row) =>
    "relation" in row.headers ? { ...row, headers: { ...row.headers, snapshot_mark: snapshotMark } } : row
  );
  return new Response(
    JSON.stringify({
      data,
      metadata: {
        snapshot_mark: snapshotMark,
        database_lsn: "25413256",
        xip_list: [],
        xmax: "761",
        xmin: "761",
      },
    }),
    {
      headers: {
        ...shapeHeaders(handle, schema),
        "electric-offset": "0_inf",
        "electric-snapshot": "true",
      },
    }
  );
}
