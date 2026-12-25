// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { cleanupMounted, renderWithMantine } from "../../../util/frontend/testing/react";
import { useEventStream } from "../event_stream";
import type { AllQuotasView } from "./schema";
import { App } from "./app";

function SubscribedQuota() {
  const stream = useEventStream<AllQuotasView>("/api/quota/v1/events");
  return <App stream={stream} />;
}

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
  health(status: "healthy" | "degraded" | "unavailable"): void {
    this.dispatchEvent(
      new MessageEvent("health", {
        data: JSON.stringify({
          source: "quota",
          status,
          detail: status === "healthy" ? "" : "Synthetic source issue",
          observed_at: "2026-01-15T12:00:00Z",
          freshness: status === "healthy" ? "current" : "stale",
          waiting: false,
        }),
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
  container = await renderWithMantine(<SubscribedQuota />);
});

afterEach(async () => {
  await cleanupMounted();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("quota subscription", () => {
  it("subscribes to server views without fetching or polling", () => {
    const stream = Stream.instances[0]!;
    expect(stream.url).toBe("/api/quota/v1/events");
    expect(container.querySelector('[role="status"]')?.textContent).toBe("Connecting to quota updates");
    expect(container.querySelector("button")).toBeNull();

    act(() => stream.view("2026-01-15T12:00:00Z"));
    expect(container.querySelector('[role="status"]')?.textContent).toBe("Quota transport connected · health pending");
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
    act(() => stream.health("healthy"));
    const initialBoard = container.querySelector(".aiquota-board")?.textContent;

    act(() => stream.onerror?.());
    expect(container.querySelector('[role="status"]')?.textContent).toBe("Reconnecting to quota updates");
    expect(container.querySelector(".aiquota-notice")?.textContent).toContain("browser is retrying");
    expect(container.querySelector(".aiquota-connection-help")?.textContent).toContain(
      "last quota view remains visible"
    );
    expect(container.querySelector(".aiquota-board")?.textContent).toBe(initialBoard);
    act(() => stream.view("2026-01-15T12:01:00Z"));
    expect(container.querySelector('[role="status"]')?.textContent).toBe("Quota transport connected · health pending");
  });

  it("automatically replaces a closed stream", () => {
    const stream = Stream.instances[0]!;
    stream.readyState = Stream.CLOSED;
    act(() => stream.onerror?.());

    expect(container.querySelector('[role="status"]')?.textContent).toBe("Reconnecting to quota updates");
    expect(container.querySelector(".aiquota-notice")?.textContent).toContain("browser is retrying");
    expect(container.querySelector(".aiquota-connection-help")?.textContent).toContain("automatically");
    act(() => {
      vi.advanceTimersByTime(5_000);
    });
    expect(stream.close).toHaveBeenCalledOnce();
    expect(Stream.instances).toHaveLength(2);
    act(() => Stream.instances[1]!.view("2026-01-15T12:01:00Z"));
    expect(container.querySelector('[role="status"]')?.textContent).toBe("Quota transport connected · health pending");
  });

  it("keeps transport and unavailable source health distinct", () => {
    const stream = Stream.instances[0]!;
    act(() => {
      stream.view("2026-01-15T12:00:00Z");
      stream.health("unavailable");
    });
    expect(container.querySelector('[role="status"]')?.textContent).toBe("Quota source unavailable");
    expect(container.textContent).toContain("Synthetic source issue");
    expect(container.textContent).not.toContain("Quota source healthy");
    expect(container.textContent).toContain("No quota providers are available.");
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
