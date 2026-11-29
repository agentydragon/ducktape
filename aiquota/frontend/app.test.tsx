// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { cleanupMounted, renderWithMantine } from "../../util/frontend/testing/react";
import { App } from "./app";

class Stream extends EventTarget {
  static OPEN = 1;
  static CLOSED = 2;
  static instances: Stream[] = [];
  readyState = 1;
  onerror: (() => void) | null = null;
  close = vi.fn();
  constructor(readonly url: string) {
    super();
    Stream.instances.push(this);
  }
  view(fetchedAt: string): void {
    this.dispatchEvent(
      new MessageEvent("view", {
        data: JSON.stringify({ fetched_at: fetchedAt, providers: [] }),
      })
    );
  }
}

let container: HTMLDivElement;

beforeEach(async () => {
  vi.useFakeTimers();
  vi.stubGlobal("EventSource", Stream);
  vi.stubGlobal("fetch", vi.fn());
  Stream.instances = [];
  container = await renderWithMantine(<App />);
});

afterEach(async () => {
  await cleanupMounted();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("quota subscription", () => {
  it("subscribes to server views without fetching or polling", () => {
    const stream = Stream.instances[0]!;
    expect(stream.url).toBe("/v1/events");
    expect(container.querySelector('[role="status"]')?.textContent).toBe("Connecting to live updates…");
    expect(container.querySelector<HTMLButtonElement>("button")?.textContent).toContain("Reconnect");
    expect(container.querySelector<HTMLButtonElement>("button")?.disabled).toBe(true);

    act(() => stream.view("2026-01-15T12:00:00Z"));
    expect(container.querySelector('[role="status"]')?.textContent).toBe("Live updates connected");
    expect(container.textContent).toContain("No quota providers are available.");
    expect(container.querySelector(".aiquota-connection-help")).toBeNull();
    act(() => {
      vi.advanceTimersByTime(600_000);
    });
    expect(fetch).not.toHaveBeenCalled();
    expect(Stream.instances).toHaveLength(1);
  });

  it("retains the snapshot and explains the automatic retry after an interrupted stream", () => {
    const stream = Stream.instances[0]!;
    act(() => stream.view("2026-01-15T12:00:00Z"));
    const initialBoard = container.querySelector(".aiquota-board")?.textContent;

    act(() => stream.onerror?.());
    expect(container.querySelector('[role="status"]')?.textContent).toBe("Live updates unavailable");
    expect(container.querySelector(".aiquota-notice")?.textContent).toContain("browser is retrying");
    expect(container.querySelector(".aiquota-connection-help")?.textContent).toContain("use Reconnect");
    expect(container.querySelector(".aiquota-board")?.textContent).toBe(initialBoard);
    expect(container.querySelector<HTMLButtonElement>("button")?.disabled).toBe(false);

    act(() => container.querySelector<HTMLButtonElement>("button")?.click());
    expect(stream.close).toHaveBeenCalledOnce();
    expect(Stream.instances).toHaveLength(2);
  });

  it("automatically replaces a closed stream", () => {
    const stream = Stream.instances[0]!;
    stream.readyState = Stream.CLOSED;
    act(() => stream.onerror?.());

    expect(container.querySelector('[role="status"]')?.textContent).toBe("Live updates unavailable");
    expect(container.querySelector(".aiquota-notice")?.textContent).toContain("retrying the live stream");
    expect(container.querySelector(".aiquota-connection-help")?.textContent).toContain("automatically");
    expect(container.querySelector<HTMLButtonElement>("button")?.disabled).toBe(false);
    act(() => {
      vi.advanceTimersByTime(5_000);
    });
    expect(stream.close).toHaveBeenCalledOnce();
    expect(Stream.instances).toHaveLength(2);
    act(() => Stream.instances[1]!.view("2026-01-15T12:01:00Z"));
    expect(container.querySelector('[role="status"]')?.textContent).toBe("Live updates connected");
  });

  it("reconnects immediately when connectivity returns", () => {
    const stream = Stream.instances[0]!;
    stream.readyState = Stream.CLOSED;
    act(() => stream.onerror?.());
    act(() => {
      globalThis.dispatchEvent(new Event("online"));
    });
    expect(Stream.instances).toHaveLength(2);
    act(() => {
      vi.advanceTimersByTime(5_000);
    });
    expect(Stream.instances).toHaveLength(2);
  });
});
