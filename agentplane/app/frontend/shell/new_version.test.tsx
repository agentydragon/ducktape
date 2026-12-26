// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { CHUNK_LOAD_FAILED } from "../../../../util/frontend/chunk_load";
import { cleanupMounted, renderWithMantine } from "../../../../util/frontend/testing/react";
import { STREAM_FRAME_REJECTED } from "../transport/stream_reader";
import { NewVersionNotice, newerBuildServed } from "./new_version";

function page(build: string | null): string {
  const stamp = build === null ? "" : `<meta name="agentplane-build" content="${build}" />`;
  return `<!doctype html><html><head><title>test page</title>${stamp}</head><body></body></html>`;
}

function serve(...responses: Response[]): ReturnType<typeof vi.fn> {
  const fetchMock = vi.fn();
  for (const response of responses) fetchMock.mockResolvedValueOnce(response);
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

function runBuild(build: string | null): void {
  document.head.querySelector('meta[name="agentplane-build"]')?.remove();
  if (build === null) return;
  const meta = document.createElement("meta");
  meta.name = "agentplane-build";
  meta.content = build;
  document.head.append(meta);
}

beforeEach(() => runBuild("running-build"));

afterEach(async () => {
  await cleanupMounted();
  runBuild(null);
  vi.unstubAllGlobals();
});

it.each([
  { served: page("served-build"), newer: true },
  { served: page("running-build"), newer: false },
  // A sign-in page in place of the app names no build.
  { served: page(null), newer: false },
])("compares the served page's build: newer=$newer", async ({ served, newer }) => {
  const fetchMock = serve(new Response(served));
  await expect(newerBuildServed("running-build")).resolves.toBe(newer);
  expect(fetchMock).toHaveBeenCalledWith("/", { cache: "no-cache" });
});

it("reports a failed check instead of answering no", async () => {
  serve(new Response("unavailable", { status: 503 }));
  await expect(newerBuildServed("running-build")).rejects.toThrow("503");
});

it.each([
  { trigger: "returning to the foreground", fire: () => document.dispatchEvent(new Event("visibilitychange")) },
  { trigger: "a chunk failing to load", fire: () => window.dispatchEvent(new Event(CHUNK_LOAD_FAILED)) },
  { trigger: "a stream frame it cannot handle", fire: () => window.dispatchEvent(new Event(STREAM_FRAME_REJECTED)) },
])("offers a reload after $trigger once a newer build is served", async ({ fire }) => {
  serve(new Response(page("served-build")));
  const container = await renderWithMantine(<NewVersionNotice />);
  const notice = (): Element | null => container.querySelector('section[aria-label="New version"]');
  expect(notice()).toBeNull();

  await act(async () => fire());

  await vi.waitFor(() => expect(notice()?.textContent).toContain("A new version of Agentplane is available."));
  expect(notice()?.querySelector("button")?.textContent).toBe("Reload");
});

it("does not check from a page without a build stamp", async () => {
  runBuild(null);
  const fetchMock = serve();
  await renderWithMantine(<NewVersionNotice />);

  await act(async () => document.dispatchEvent(new Event("visibilitychange")));

  // The check would call fetch before its first await, so no call now means none was started.
  expect(fetchMock).not.toHaveBeenCalled();
});
