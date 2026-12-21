// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { cleanupMounted, mountReact } from "../../../../util/frontend/testing/react";

import { latestOn, stubWatchFetch } from "../testing/watch";
import { useCredentialMetadata } from "./credential_watch";

function Host() {
  const credentials = useCredentialMetadata();
  return (
    <output>
      {credentials
        ? [...credentials.values()].map((item) => `${item.name}:${item.description}`).join(",")
        : "unavailable"}
    </output>
  );
}

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  return cleanupMounted();
});

it("applies credential snapshots and UID-fenced changes, then clears on disconnect", async () => {
  vi.useFakeTimers();
  const watches = stubWatchFetch().served;
  const { container, unmount } = await mountReact(<Host />);
  const watch = latestOn(watches, "/upstream/egress/agentplane.egress.EgressAdmin/WatchCredentials");
  await act(async () => {
    watch.send({ snapshot: { credentials: [{ name: "github", uid: "old", description: "first" }] } });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.textContent).toBe("unavailable");
  await act(async () => {
    watch.send({ snapshotComplete: {} });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.textContent).toBe("github:first");
  await act(async () => {
    watch.send({ upsert: { name: "github", uid: "new", description: "updated" } });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.textContent).toBe("github:updated");
  await act(async () => {
    watch.send({ removed: { name: "github", uid: "old" } });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.textContent).toBe("github:updated");
  await act(async () => {
    watch.send({ removed: { name: "github", uid: "new" } });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.textContent).toBe("");
  await act(async () => {
    watch.drop();
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.textContent).toBe("unavailable");
  await unmount();
  expect(watch.signal?.aborted).toBe(true);
});
