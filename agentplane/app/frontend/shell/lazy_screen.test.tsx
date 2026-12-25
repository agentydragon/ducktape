// @vitest-environment happy-dom
import { act, type ReactNode } from "react";
import { afterEach, expect, it, vi } from "vitest";

import { CHUNK_LOAD_FAILED } from "../../../../util/frontend/chunk_load";
import { cleanupMounted, mountWithMantine } from "../../../../util/frontend/testing/react";
import { lazyScreen, ScreenBoundary } from "./lazy_screen";

afterEach(async () => {
  await cleanupMounted();
  vi.restoreAllMocks();
});

function routed(path: string, screen: ReactNode): ReactNode {
  return <ScreenBoundary path={path}>{screen}</ScreenBoundary>;
}

it("offers a reload in place of a screen whose chunk did not load, until the route changes", async () => {
  vi.spyOn(console, "error").mockImplementation(() => {}); // React reports the caught error.
  const failures = vi.fn();
  window.addEventListener(CHUNK_LOAD_FAILED, failures);
  const Removed = lazyScreen("removed screen", () => Promise.reject(new Error("chunk removed by a rollout")));

  const view = await mountWithMantine(routed("/removed", <Removed />));

  await vi.waitFor(() => expect(view.container.querySelector("button")?.textContent).toBe("Reload"));
  expect(view.container.textContent).toContain("chunk removed by a rollout");
  expect(failures).toHaveBeenCalledOnce();
  window.removeEventListener(CHUNK_LOAD_FAILED, failures);

  await act(async () => view.rerender(routed("/other", <p>Other screen</p>)));
  expect(view.container.querySelector("p")?.textContent).toBe("Other screen");
  expect(view.container.querySelector("button")).toBeNull();
});

function Screen({ label }: { label: string }): ReactNode {
  return <p>{label}</p>;
}

it("waits under a placeholder named for the screen, then renders it once its chunk arrives", async () => {
  let arrive!: (screen: typeof Screen) => void;
  const Slow = lazyScreen("slow screen", () => new Promise<typeof Screen>((resolve) => (arrive = resolve)));

  const view = await mountWithMantine(routed("/slow", <Slow label="Loaded screen" />));

  const waiting = () => view.container.querySelector('[role="status"]');
  expect(waiting()?.getAttribute("aria-label")).toBe("Waiting for slow screen");
  await act(async () => arrive(Screen));
  await vi.waitFor(() => expect(view.container.querySelector("p")?.textContent).toBe("Loaded screen"));
  expect(waiting()).toBeNull();
});
