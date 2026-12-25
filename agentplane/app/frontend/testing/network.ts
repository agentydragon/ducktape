/** Event stream and watch responses for the app harness. */

import type { DescMethodServerStreaming, MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { RpcStream } from "./connect_fetch";
import { controllableStream } from "./stream_lifecycle";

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
