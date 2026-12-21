import { type MessageInitShape, type MessageShape, type DescMethodServerStreaming } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { vi } from "vitest";

import { rpcFetch, rpcRoute, RpcStream, type RpcRoute } from "./connect_fetch";
import { controllableStream } from "./stream_lifecycle";

/** A typed watch opened by one generated server-streaming RPC fixture. */
export interface ServedRpcWatch<M extends DescMethodServerStreaming> {
  readonly request: MessageShape<M["input"]>;
  readonly signal: AbortSignal;
  readonly dropped: boolean;
  send(frame: MessageInitShape<M["output"]>): void;
  end(): void;
  refuse(code: Code, message: string): void;
  drop(): void;
}

/** Build one typed Connect watch route and expose the requests and frames it serves. */
export function rpcWatchRoute<M extends DescMethodServerStreaming>(
  backend: string,
  method: M,
  open?: (watch: ServedRpcWatch<M>) => void
): { route: RpcRoute; served: ServedRpcWatch<M>[] } {
  const served: ServedRpcWatch<M>[] = [];
  const route = rpcRoute<DescMethodServerStreaming & { input: M["input"]; output: M["output"] }>(
    backend,
    method,
    (request, signal) => {
      const stream = controllableStream<MessageInitShape<M["output"]>>(signal);
      const watch: ServedRpcWatch<M> = {
        request,
        signal,
        get dropped() {
          return stream.dropped;
        },
        send: (frame) => stream.send(frame),
        end: () => stream.end(),
        refuse(code, message) {
          stream.fail(new ConnectError(message, code));
        },
        drop: () => stream.drop(new ConnectError("test stream dropped", Code.Unavailable)),
      };
      served.push(watch);
      open?.(watch);
      return new RpcStream(stream.stream);
    }
  );
  return { route, served };
}

/** Stub `fetch` with a single generated Connect watch route. */
export function stubRpcWatchFetch<M extends DescMethodServerStreaming>(
  backend: string,
  method: M,
  open?: (watch: ServedRpcWatch<M>) => void
): { fetch: typeof fetch; served: ServedRpcWatch<M>[] } {
  const { route, served } = rpcWatchRoute(backend, method, open);
  const handler = rpcFetch([route]);
  vi.stubGlobal("fetch", handler);
  return { fetch: handler, served };
}
