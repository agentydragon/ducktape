// @vitest-environment happy-dom
import { act, type ReactNode, Suspense } from "react";
import { afterEach, expect, it, vi } from "vitest";

import { CHUNK_LOAD_FAILED } from "../../../../util/frontend/chunk_load";
import { cleanupMounted, mountWithMantine } from "../../../../util/frontend/testing/react";
import { lazyScreen, ScreenBoundary } from "./lazy_screen";

afterEach(async () => {
  await cleanupMounted();
  vi.restoreAllMocks();
});

function routed(path: string, screen: ReactNode): ReactNode {
  return (
    <ScreenBoundary path={path}>
      <Suspense fallback={null}>{screen}</Suspense>
    </ScreenBoundary>
  );
}

it("offers a reload in place of a screen whose chunk did not load, until the route changes", async () => {
  vi.spyOn(console, "error").mockImplementation(() => {}); // React reports the caught error.
  const failures = vi.fn();
  window.addEventListener(CHUNK_LOAD_FAILED, failures);
  const Removed = lazyScreen(() => Promise.reject(new Error("chunk removed by a rollout")));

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

it("renders a screen once its chunk arrives", async () => {
  const Loaded = lazyScreen(async () => Screen);

  const view = await mountWithMantine(routed("/loaded", <Loaded label="Loaded screen" />));

  await vi.waitFor(() => expect(view.container.querySelector("p")?.textContent).toBe("Loaded screen"));
});
