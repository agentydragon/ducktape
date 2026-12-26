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
import { ExponentialBackoff, halfJitterGenerator, type IBackoff } from "cockatiel";

import { displayableError, fetchWithLogin, HttpError } from "./client";

/** `since` is when the stream entered the phase; `reconnecting` covers every failure since it was
 * last live, a failed first connection included, and `attempt` counts them. `lastError` is why the
 * last one failed, or null when the server ended the response. */
export type StreamConnection =
  | { phase: "connecting"; since: number }
  | { phase: "live"; since: number }
  | { phase: "reconnecting"; since: number; attempt: number; lastError: string | null };

/** Retry delays: each between half and all of a ceiling that doubles from 1 s to 30 s, so the pages
 * that lost one server do not all come back to it at once. `next()` gives the first delay, and each
 * delay's `next()` the one after it. */
export const RETRY_BACKOFF: ExponentialBackoff<number> = new ExponentialBackoff({
  initialDelay: 1_000,
  maxDelay: 30_000,
  generator: halfJitterGenerator,
});

/** Window event fired when a frame handler throws. A newer server may send frames this build cannot
 * read, so an app may take the event as a cue to check for a newer build. */
export const STREAM_FRAME_REJECTED = "stream-frame-rejected";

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
  /** Await each handler before reading another frame. Throwing or rejecting ends the connection, and
   * the next one waits longer than the last, however many frames arrived before. */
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
  // The delay before the last reconnect, null before the first.
  let delay: IBackoff<unknown> | null = null;
  // A frame handler threw in the current connection.
  let rejected = false;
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
        if (connection.phase !== "live") report({ phase: "live", since: Date.now() });
        try {
          await onFrame(value);
        } catch (reason) {
          rejected = true;
          window.dispatchEvent(new Event(STREAM_FRAME_REJECTED));
          throw reason;
        }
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
    rejected = false;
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
    // A connection that went live starts the backoff over, unless its frames could not be handled:
    // retrying those every second would not help.
    delay = delay === null || (connection.phase === "live" && !rejected) ? RETRY_BACKOFF.next() : delay.next(undefined);
    report({
      phase: "reconnecting",
      since: connection.phase === "live" ? Date.now() : connection.since,
      attempt: connection.phase === "reconnecting" ? connection.attempt + 1 : 1,
      lastError,
    });
    retry = window.setTimeout(() => void connect(), delay.duration);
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
