import { type Mock, vi } from "vitest";

/** The raw HTTP body under test, including SSE fragments split across arbitrary byte chunks. */
export class HttpStream {
  private readonly controller: ReadableStreamDefaultController<Uint8Array>;
  readonly response: Response;

  constructor(readonly signal: AbortSignal | undefined) {
    let controller!: ReadableStreamDefaultController<Uint8Array>;
    this.response = new Response(
      new ReadableStream<Uint8Array>({
        start(c) {
          controller = c;
          signal?.addEventListener("abort", () => c.error(signal.reason), { once: true });
        },
      })
    );
    this.controller = controller;
  }

  write(text: string): void {
    this.controller.enqueue(new TextEncoder().encode(text));
  }

  event(name: string, data: string): void {
    this.write(`event: ${name}\ndata: ${data}\n\n`);
  }

  end(): void {
    this.controller.close();
  }

  drop(): void {
    this.controller.error(new TypeError("test stream dropped"));
  }
}

export function stubHttpStreams(): {
  served: HttpStream[];
  fetch: Mock<(url: string, init: RequestInit) => Promise<Response>>;
} {
  const served: HttpStream[] = [];
  const fetch = vi.fn(async (_url: string, init: RequestInit) => {
    const stream = new HttpStream(init.signal ?? undefined);
    served.push(stream);
    return stream.response;
  });
  vi.stubGlobal("fetch", fetch);
  return { served, fetch };
}
