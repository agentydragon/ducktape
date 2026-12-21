import { Code, ConnectError } from "@connectrpc/connect";
import { connectFetch, RpcStream } from "./connect_fetch";
import { type Mock, vi } from "vitest";

interface ServedWatchOptions {
  request?: Record<string, unknown>;
  decodeMessage?: (message: unknown) => unknown;
}

/** One streamed response, which a test writes into and ends. */
export class ServedWatch {
  signal: AbortSignal | undefined;
  readonly url: URL;
  readonly request: Record<string, unknown>;
  private readonly decodeMessage: ((message: unknown) => unknown) | undefined;
  /** Whether the test dropped it. */
  dropped = false;
  private controller: ReadableStreamDefaultController<unknown> | undefined;
  readonly response: Response;

  constructor(url: string, signal: AbortSignal | undefined, options: ServedWatchOptions = {}) {
    this.url = new URL(url, "http://test");
    this.signal = signal;
    this.decodeMessage = options.decodeMessage;
    this.request = options.request ?? {};
    const frames = new ReadableStream<unknown>({
      start: (controller) => {
        this.controller = controller;
      },
      // The reader has taken everything written so far.
      pull: () => {
        if (this.dropped) this.fail();
      },
      cancel: () => {
        this.controller = undefined;
      },
    });
    this.response = options.request ? new RpcStream(frames) : new Response(frames as ReadableStream<Uint8Array>);
    // As the browser's: an aborted request fails its body.
    signal?.addEventListener(
      "abort",
      () => {
        this.controller?.error(signal.reason);
        this.controller = undefined;
      },
      { once: true }
    );
  }

  write(text: string): void {
    this.controller?.enqueue(new TextEncoder().encode(text));
  }

  /** Push the next watch frame. */
  send(result: unknown): void {
    this.controller?.enqueue(this.decodeMessage ? this.decodeMessage(result) : result);
  }

  refuse(code: number, message: string): void {
    this.controller?.error(new ConnectError(message, code));
    this.controller = undefined;
  }

  /** One server-sent event, its `data` as given. */
  event(name: string, data: string): void {
    this.write(`event: ${name}\ndata: ${data}\n\n`);
  }

  end(): void {
    this.controller?.close();
    this.controller = undefined;
  }

  /** Fails the body as a dropped network does, once the reader has taken what was written before. */
  drop(): void {
    this.dropped = true;
    // Erroring a stream discards what it still holds.
    if ((this.controller?.desiredSize ?? 0) > 0) this.fail();
  }

  private fail(): void {
    this.controller?.error(
      this.response instanceof RpcStream
        ? new ConnectError("test stream dropped", Code.Unavailable)
        : new TypeError("test stream dropped")
    );
    this.controller = undefined;
  }
}

/** Stubs `fetch` so that each request is answered with an open watch, collected in `served` in the
 * order of the requests. */
export function stubWatchFetch(): {
  served: ServedWatch[];
  fetch: Mock<(url: string, init: RequestInit) => Promise<Response>>;
} {
  const served: ServedWatch[] = [];
  const fetch = vi.fn((url: string, init: RequestInit) => {
    const watch = new ServedWatch(url, init.signal ?? undefined, {
      request: typeof init.body === "string" ? JSON.parse(init.body) : undefined,
    });
    served.push(watch);
    return Promise.resolve(watch.response);
  });
  vi.stubGlobal(
    "fetch",
    connectFetch((input, init) => fetch(String(input), init ?? {}))
  );
  return { served, fetch };
}

function accepts(init: RequestInit | undefined, type: string): boolean {
  return new Headers(init?.headers).get("Accept") === type;
}

/**
 * Stubs `fetch` so that each SSE or Connect watch request opens a stream, handed to `open` and
 * collected in the returned list in the order of the requests; any other request goes to `other`.
 */
export function serveEventStreams(
  open: (stream: ServedWatch) => void,
  other: typeof fetch = globalThis.fetch,
  rpcPaths: ReadonlySet<string> | ((pathname: string) => boolean) = new Set()
): ServedWatch[] {
  const served: ServedWatch[] = [];
  vi.stubGlobal(
    "fetch",
    connectFetch((input: RequestInfo | URL, init?: RequestInit) => {
      if (
        typeof input !== "string" ||
        (!accepts(init, "text/event-stream") &&
          !(
            accepts(init, "application/connect+json") &&
            (typeof rpcPaths === "function"
              ? rpcPaths(new URL(input, "http://test").pathname)
              : rpcPaths.has(new URL(input, "http://test").pathname))
          ))
      )
        return other(input, init);
      const stream = new ServedWatch(input, init?.signal ?? undefined, {
        request: typeof init?.body === "string" ? JSON.parse(init.body) : undefined,
      });
      served.push(stream);
      open(stream);
      return Promise.resolve(stream.response);
    })
  );
  return served;
}

/** Whether an earlier stream on the same URL as `stream` was dropped: the server a test models
 * answers such a reconnection, but says nothing until the test does. */
export function reconnected(served: readonly ServedWatch[], stream: ServedWatch): boolean {
  return served.some(
    (earlier) =>
      earlier !== stream &&
      earlier.url.href === stream.url.href &&
      JSON.stringify(earlier.request) === JSON.stringify(stream.request) &&
      earlier.dropped
  );
}

/** The latest stream opened on `pathname`. */
export function latestOn(served: readonly ServedWatch[], pathname: string): ServedWatch {
  const stream = served.filter((candidate) => candidate.url.pathname === pathname).at(-1);
  if (stream === undefined) throw new Error(`no stream opened on ${pathname}`);
  return stream;
}
