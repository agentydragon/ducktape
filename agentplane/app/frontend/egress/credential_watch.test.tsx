// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { cleanupMounted, mountReact } from "../../../../util/frontend/testing/react";

import { useCredentialMetadata } from "./credential_watch";
import type { WatchHandlers } from "../transport/watch_stream";

const watch = vi.hoisted(() => ({ handlers: null as WatchHandlers | null, stopped: false }));
vi.mock("../transport/watch_stream", () => ({
  followWatch: (_url: string, handlers: WatchHandlers) => {
    watch.handlers = handlers;
    return () => {
      watch.stopped = true;
    };
  },
}));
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

afterEach(cleanupMounted);

it("replaces snapshots and removes stale details on disconnect", async () => {
  const { container, unmount } = await mountReact(<Host />);
  const handlers = watch.handlers;
  if (!handlers) throw new Error("watch not started");
  await act(async () =>
    handlers.onFrame({ snapshot: { credentials: [{ name: "github", uid: "old", description: "first" }] } })
  );
  expect(container.textContent).toBe("unavailable");
  expect(() => handlers.onFrame({ snapshot: { credentials: [{ name: "github", uid: "duplicate" }] } })).toThrow(
    "Duplicate Credential snapshot key github"
  );
  await act(async () => handlers.onFrame({ snapshotComplete: {} }));
  expect(container.textContent).toBe("github:first");
  await act(async () => handlers.onFrame({ upsert: { name: "github", uid: "new", description: "updated" } }));
  expect(container.textContent).toBe("github:updated");
  expect(() => handlers.onFrame({ removed: { name: "github" } })).toThrow("Credential removal missing identity");
  await act(async () => handlers.onFrame({ removed: { name: "github", uid: "old" } }));
  expect(container.textContent).toBe("github:updated");
  await act(async () => handlers.onFrame({ removed: { name: "github", uid: "new" } }));
  expect(container.textContent).toBe("");
  await act(async () =>
    handlers.onConnection({ phase: "reconnecting", since: Date.now(), attempt: 1, lastError: "lost" })
  );
  expect(container.textContent).toBe("unavailable");
  await unmount();
  expect(watch.stopped).toBe(true);
});
