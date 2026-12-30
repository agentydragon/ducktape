/** An event stream that the test drives in place of the server. */
export class FakeEventSource extends EventTarget {
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSED = 2;

  readyState: number = FakeEventSource.CONNECTING;
  onopen: ((event: Event) => void) | null = null;
  onerror: ((event: Event) => void) | null = null;

  constructor(readonly url: string) {
    super();
  }

  close(): void {
    this.readyState = FakeEventSource.CLOSED;
  }

  open(): void {
    this.readyState = FakeEventSource.OPEN;
    this.onopen?.(new Event("open"));
  }

  /** Reports a connection error that the browser retries. */
  interrupt(): void {
    this.readyState = FakeEventSource.CONNECTING;
    this.onerror?.(new Event("error"));
  }

  send(type: "view" | "health", value: unknown): void {
    this.dispatchEvent(new MessageEvent(type, { data: JSON.stringify(value) }));
  }
}

/** A replacement for the global `EventSource` that passes each stream the page opens to `onConnect`. */
export function fakeEventSource(onConnect: (source: FakeEventSource) => void): typeof EventSource {
  class ConnectedEventSource extends FakeEventSource {
    constructor(url: string) {
      super(url);
      onConnect(this);
    }
  }
  return ConnectedEventSource as unknown as typeof EventSource;
}
