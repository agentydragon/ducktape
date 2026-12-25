/**
 * Which changes in flight an element on screen shows, so that the topbar lists only the others.
 *
 * An element showing a change's progress registers through `useMutationProgress(...).shownBy`, and one
 * `IntersectionObserver` watches them all. Mounted is not enough: the closed sidebar keeps its rows mounted at width 0,
 * and the long lists are not virtualized.
 */
import { type Mutation, type MutationKey, useMutationState } from "@tanstack/react-query";
import { useEffect, useReducer, useSyncExternalStore } from "react";

import { Listeners } from "./listeners";
import { type ChangeInFlight, streamRegistry } from "./stream_status";

declare module "@tanstack/react-query" {
  interface Register {
    /** `label`: what the change is called where it is listed or marked, the operation and its item. */
    mutationMeta: { label: string };
  }
}

/** A change in flight as the topbar and `PendingMark` (`ui/pending_mark.tsx`) show it. */
export function changeOf(mutation: Mutation<unknown, Error, unknown, unknown>): ChangeInFlight & { key: MutationKey } {
  return {
    key: mutation.options.mutationKey ?? [],
    label: mutation.meta?.label ?? "Unnamed change",
    since: mutation.state.submittedAt,
  };
}

/** How long a change runs before the topbar lists it, while nothing on screen shows it. */
export const OFF_SCREEN_AFTER_MS = 1_000;

/** `key` is a prefix of `mutationKey`. */
function covers(key: MutationKey, mutationKey: MutationKey): boolean {
  return key.length <= mutationKey.length && key.every((part, index) => part === mutationKey[index]);
}

export class ChangeViews extends Listeners {
  readonly #keys = new Map<Element, MutationKey>();
  readonly #onScreen = new Set<Element>();
  #observer: IntersectionObserver | undefined;
  #version = 0;

  getVersion = (): number => this.#version;

  /** Counts `element` as showing the changes under `mutationKey` while it is on screen, until the returned call. */
  show(element: Element, mutationKey: MutationKey): () => void {
    this.#observer ??= new IntersectionObserver((entries) => this.#observed(entries));
    this.#keys.set(element, mutationKey);
    this.#observer.observe(element);
    return () => {
      this.#observer?.unobserve(element);
      this.#keys.delete(element);
      if (this.#onScreen.delete(element)) this.#changed();
    };
  }

  /** Whether an element on screen shows the change under `mutationKey`. */
  shows(mutationKey: MutationKey): boolean {
    return [...this.#onScreen].some((element) => covers(this.#keys.get(element) ?? [], mutationKey));
  }

  #observed(entries: readonly IntersectionObserverEntry[]): void {
    let changed = false;
    for (const { target, isIntersecting, intersectionRatio } of entries) {
      if (!this.#keys.has(target)) continue;
      // An element clipped away, such as a row of the closed sidebar, still intersects at its edge, with no area.
      const onScreen = isIntersecting && intersectionRatio > 0;
      if (onScreen === this.#onScreen.has(target)) continue;
      if (onScreen) this.#onScreen.add(target);
      else this.#onScreen.delete(target);
      changed = true;
    }
    if (changed) this.#changed();
  }

  #changed(): void {
    this.#version += 1;
    this.notify();
  }
}

export const changeViews: ChangeViews = new ChangeViews();

/** The changes in flight for `OFF_SCREEN_AFTER_MS` or longer that no element on screen shows, oldest first. */
export function useOffScreenChanges(): readonly ChangeInFlight[] {
  const pending = useMutationState({ filters: { status: "pending" }, select: changeOf });
  useSyncExternalStore(changeViews.subscribe, changeViews.getVersion);
  // A counter, not the time, so that a timer firing before the clock has moved still re-renders and sets the next.
  const [firings, fire] = useReducer((count: number) => count + 1, 0);
  useEffect(() => {
    if (pending.length === 0) return;
    // Wakes when the next change reaches the threshold, then each second for the ages the topbar shows.
    const now = streamRegistry.now();
    const waits = pending.map(({ since }) => {
      const waited = now - since;
      return since + (waited < OFF_SCREEN_AFTER_MS ? OFF_SCREEN_AFTER_MS : (Math.floor(waited / 1_000) + 1) * 1_000);
    });
    const timer = window.setTimeout(fire, Math.max(0, Math.min(...waits) - now));
    return () => window.clearTimeout(timer);
  }, [pending, firings]);
  const now = streamRegistry.now();
  return pending
    .filter(({ key, since }) => now - since >= OFF_SCREEN_AFTER_MS && !changeViews.shows(key))
    .map(({ label, since }) => ({ label, since }))
    .sort((a, b) => a.since - b.since);
}
