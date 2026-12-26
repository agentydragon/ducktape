/** A controllable watch body with shared abort, cancellation, and disconnect cleanup. */
export interface ControllableStream<T> {
  readonly stream: ReadableStream<T>;
  readonly dropped: boolean;
  send(frame: T): void;
  end(): void;
  fail(error: unknown): void;
  drop(error: unknown): void;
}

export function controllableStream<T>(
  signal: AbortSignal | undefined,
  onDispose: () => void = () => {}
): ControllableStream<T> {
  let controller: ReadableStreamDefaultController<T> | undefined;
  let active = true;
  let dropped = false;
  let dropError: unknown;
  let disconnectTimer: ReturnType<typeof setTimeout> | undefined;
  let abort: (() => void) | undefined;

  const dispose = (): void => {
    if (!active) return;
    active = false;
    if (disconnectTimer !== undefined) clearTimeout(disconnectTimer);
    disconnectTimer = undefined;
    if (abort !== undefined) signal?.removeEventListener("abort", abort);
    abort = undefined;
    onDispose();
  };
  const fail = (error: unknown): void => {
    const current = controller;
    controller = undefined;
    try {
      dispose();
    } finally {
      current?.error(error);
    }
  };
  const scheduleDrop = (): void => {
    if (!active || disconnectTimer !== undefined) return;
    disconnectTimer = setTimeout(() => {
      disconnectTimer = undefined;
      fail(dropError);
    }, 0);
  };

  const stream = new ReadableStream<T>({
    start(streamController) {
      controller = streamController;
      if (signal === undefined) return;
      abort = () => fail(signal.reason);
      if (signal.aborted) abort();
      else signal.addEventListener("abort", abort, { once: true });
    },
    // Forward queued frames through downstream readers before surfacing a simulated disconnect.
    pull() {
      if (dropped) scheduleDrop();
    },
    cancel() {
      controller = undefined;
      dispose();
    },
  });

  return {
    stream,
    get dropped() {
      return dropped;
    },
    send(frame) {
      if (active && !dropped) controller?.enqueue(frame);
    },
    end() {
      const current = controller;
      controller = undefined;
      try {
        dispose();
      } finally {
        current?.close();
      }
    },
    fail,
    drop(error) {
      if (dropped) return;
      dropped = true;
      dropError = error;
      // An idle watch has nothing to drain. Report the drop at the caller's current clock tick.
      if ((controller?.desiredSize ?? 0) > 0) fail(error);
    },
  };
}
