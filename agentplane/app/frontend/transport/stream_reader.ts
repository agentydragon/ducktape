/**
 * Event streams and Connect streams share one retry loop. Each transport
 * delivers decoded frames and receives a fresh abort signal for each attempt.
 *
 * The request goes through `fetchWithLogin`, so a 401 sends the browser to log in and nothing is
 * retried. A connection that ends for any other reason -- a refusal, a dropped network, a malformed
 * frame, the server closing the body -- is replaced by a new one after a backoff, sooner once the
 * browser is back online or the page is back in view. Callers with resumable protocols can provide
 * a request factory to choose a position for each connection.
 */
import { displayableError, fetchWithLogin, HttpError } from "./client";

/** `since` is when the stream entered the phase; `reconnecting` covers every failure since it was
 * last live, a failed first connection included, and `attempt` counts them. `lastError` is why the
 * last one failed, or null when the server ended the response. */
export type StreamConnection =
  | { phase: "connecting"; since: number }
  | { phase: "live"; since: number }
  | { phase: "reconnecting"; since: number; attempt: number; lastError: string | null };

const FIRST_RETRY_MS = 1_000;
const LAST_RETRY_MS = 30_000;

/** Between half and all of a delay that doubles with each retry, so the pages that lost one server
 * do not all come back to it at once. */
export function backoff(retries: number): number {
  const ceiling = Math.min(LAST_RETRY_MS, FIRST_RETRY_MS * 2 ** retries);
  return ceiling / 2 + (Math.random() * ceiling) / 2;
}

export interface ReaderHandlers<F> extends FrameHandlers<F> {
  /** The `Accept` header of each request. */
  accept: string;
  /** Splits the decoded body into frames; erroring it ends the connection. */
  frames: (body: ReadableStream<string>) => ReadableStream<F>;
  /** A response was accepted and frame delivery is starting. */
  onOpen?: () => void;
}

export interface FrameHandlers<F> {
  /** Abort and retry if the initial frame does not arrive within this many milliseconds. */
  initialFrameTimeoutMs?: number;
  /** Which applied frame ends the initial timeout. By default, the first frame ends it. */
  initialFrameReady?: (frame: F) => boolean;
  /** Abort and retry if an established stream stops delivering frames. */
  idleTimeoutMs?: number;
  /** Await each handler before reading another frame. Throwing or rejecting ends the connection. */
  onFrame: (frame: F) => unknown;
  /** Called with the opening `connecting` at once, then on every change. */
  onConnection: (connection: StreamConnection) => void;
  /** Called for a failed connection before it is retried. */
  onError?: (reason: unknown) => void;
}

/** Follows `url` until the returned function is called. */
export function followResponse<F>(
  url: string | (() => string),
  { accept, frames, onOpen, ...handlers }: ReaderHandlers<F>
): () => void {
  return followFrames<F>(async (signal, deliver) => {
    const response = await fetchWithLogin(typeof url === "string" ? url : url(), {
      signal,
      headers: { Accept: accept },
    });
    if (!response.ok) throw await HttpError.fromResponse(response);
    if (response.body === null) throw new Error("the response has no body");
    onOpen?.();
    const reader = frames(response.body.pipeThrough(new TextDecoderStream())).getReader();
    for (;;) {
      const { done, value } = await reader.read();
      if (done) return;
      await deliver(value);
    }
  }, handlers);
}

/** Share cancellation, connection state and retry policy across HTTP and Connect streams. */
export function followFrames<F>(
  readFrames: (signal: AbortSignal, deliver: (frame: F) => Promise<void>) => Promise<void>,
  { initialFrameTimeoutMs, initialFrameReady, idleTimeoutMs, onFrame, onConnection, onError }: FrameHandlers<F>
): () => void {
  const initialTimeoutMessage = initialFrameReady
    ? "stream did not reach its initial checkpoint"
    : "stream did not send an initial frame";
  let connection: StreamConnection = { phase: "connecting", since: Date.now() };
  let retries = 0;
  let retry: number | undefined;
  let closed = false;
  // The request in flight, null while a backoff runs.
  let current: AbortController | null = null;

  function report(next: StreamConnection): void {
    connection = next;
    onConnection(next);
  }

  async function read(attempt: AbortController): Promise<void> {
    let initialTimeout =
      initialFrameTimeoutMs === undefined
        ? undefined
        : window.setTimeout(() => attempt.abort(new Error(initialTimeoutMessage)), initialFrameTimeoutMs);
    let idleTimeout: number | undefined;
    try {
      await readFrames(attempt.signal, async (value) => {
        if (connection.phase !== "live") {
          retries = 0;
          report({ phase: "live", since: Date.now() });
        }
        await onFrame(value);
        if (initialTimeout !== undefined && (initialFrameReady?.(value) ?? true)) {
          window.clearTimeout(initialTimeout);
          initialTimeout = undefined;
        }
        window.clearTimeout(idleTimeout);
        if (idleTimeoutMs !== undefined)
          idleTimeout = window.setTimeout(
            () => attempt.abort(new Error("stream stopped sending frames")),
            idleTimeoutMs
          );
      });
    } finally {
      window.clearTimeout(initialTimeout);
      window.clearTimeout(idleTimeout);
    }
  }

  async function connect(): Promise<void> {
    window.clearTimeout(retry);
    const attempt = (current = new AbortController());
    let lastError: string | null = null;
    try {
      await read(attempt);
    } catch (reason) {
      // A browser may report a generic AbortError when aborting an open response body.
      const failure = attempt.signal.aborted ? attempt.signal.reason : reason;
      lastError = displayableError(failure);
      if (!closed) onError?.(failure);
    } finally {
      // A malformed frame or a consumer error must close the old body before reconnecting.
      attempt.abort();
    }
    if (closed) return;
    current = null;
    report({
      phase: "reconnecting",
      since: connection.phase === "live" ? Date.now() : connection.since,
      attempt: connection.phase === "reconnecting" ? connection.attempt + 1 : 1,
      lastError,
    });
    retry = window.setTimeout(() => void connect(), backoff(retries++));
  }

  function resume(): void {
    if (current === null && !closed) void connect();
  }

  function resumeInView(): void {
    if (document.visibilityState === "visible") resume();
  }

  report(connection);
  window.addEventListener("online", resume);
  document.addEventListener("visibilitychange", resumeInView);
  void connect();
  return () => {
    closed = true;
    window.clearTimeout(retry);
    window.removeEventListener("online", resume);
    document.removeEventListener("visibilitychange", resumeInView);
    current?.abort();
  };
}
