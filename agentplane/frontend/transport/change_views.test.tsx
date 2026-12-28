// @vitest-environment happy-dom
import { QueryClientProvider, useMutation } from "@tanstack/react-query";
import { act, type JSX } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { cleanupMounted, renderWithMantine } from "../../../util/frontend/testing/react";
import { OFF_SCREEN_AFTER_MS, useOffScreenChanges } from "./change_views";
import { createAppQueryClient, itemMutation, useMutationProgress } from "./query";
import { ConnectionIndicator } from "../shell/connection_indicator";

/** happy-dom lays nothing out, so the test says what intersects the viewport. */
class TestIntersectionObserver {
  static latest: TestIntersectionObserver | undefined;
  readonly observed = new Set<Element>();

  constructor(private readonly callback: IntersectionObserverCallback) {
    TestIntersectionObserver.latest = this;
  }

  observe(element: Element): void {
    this.observed.add(element);
  }

  unobserve(element: Element): void {
    this.observed.delete(element);
  }

  /** Reports `element` intersecting the viewport over `ratio` of its area: 0 is an element clipped to its edge. */
  intersect(element: Element, ratio: number | null): void {
    const entry = { target: element, isIntersecting: ratio !== null, intersectionRatio: ratio ?? 0 };
    this.callback([entry as IntersectionObserverEntry], this as unknown as IntersectionObserver);
  }
}

let answer: (() => void) | undefined;

/** Lets TanStack Query's notifications, scheduled on the (fake) timers, land. */
async function settle(): Promise<void> {
  await act(async () => vi.advanceTimersByTime(0));
}

beforeEach(() => {
  vi.useFakeTimers({ now: new Date(2026, 0, 1, 17, 21, 4) });
  vi.stubGlobal("IntersectionObserver", TestIntersectionObserver);
});

afterEach(async () => {
  answer?.();
  await cleanupMounted();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

function Suspend({ shown }: { shown: boolean }): JSX.Element {
  const change = itemMutation("environment", "test-uid", "lifecycle", "Suspend test-environment");
  const { mutate } = useMutation({
    ...change,
    mutationFn: () => new Promise<void>((resolve) => (answer = resolve)),
  });
  const { shownBy } = useMutationProgress(change.mutationKey);
  return (
    <button type="button" ref={shown ? shownBy : undefined} onClick={() => mutate()}>
      Suspend
    </button>
  );
}

function Topbar(): JSX.Element | null {
  return <ConnectionIndicator changes={useOffScreenChanges()} />;
}

async function render(shown: boolean): Promise<{ button: HTMLButtonElement; spinner: () => Element | null }> {
  const client = createAppQueryClient();
  const container = await renderWithMantine(
    <QueryClientProvider client={client}>
      <Topbar />
      <Suspend shown={shown} />
    </QueryClientProvider>
  );
  return { button: container.querySelector("button")!, spinner: () => container.querySelector("[data-connection]") };
}

it("lists a change in flight once it has run past the threshold, until it is answered", async () => {
  const { button, spinner } = await render(false);
  await act(async () => button.click());
  await settle();

  await act(async () => vi.advanceTimersByTime(OFF_SCREEN_AFTER_MS - 10));
  expect(spinner()).toBeNull();
  await act(async () => vi.advanceTimersByTime(10));
  expect(spinner()?.getAttribute("data-connection")).toBe("changing");
  expect(spinner()?.getAttribute("aria-label")).toBe("Suspend test-environment · 1 s");

  await act(async () => answer?.());
  await settle();
  expect(spinner()).toBeNull();
});

it("leaves out a change while an element on screen shows it, and lists it once that element is clipped away", async () => {
  const { button, spinner } = await render(true);
  const observer = TestIntersectionObserver.latest!;
  expect(observer.observed.has(button)).toBe(true);
  await act(async () => observer.intersect(button, 1));
  await act(async () => button.click());
  await settle();

  await act(async () => vi.advanceTimersByTime(OFF_SCREEN_AFTER_MS));
  expect(spinner()).toBeNull();

  // The closed sidebar's rows still meet the viewport, at its edge.
  await act(async () => observer.intersect(button, 0));
  expect(spinner()?.getAttribute("aria-label")).toBe("Suspend test-environment · 1 s");
});
