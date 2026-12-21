// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { cleanupMounted, mountReact } from "../../../../util/frontend/testing/react";

import { stubRpcWatchFetch } from "../testing/rpc_watch";
import { EgressAdmin } from "../../../egress/api/admin/egress_admin_pb";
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
  const watches = stubRpcWatchFetch("egress", EgressAdmin.method.watchCredentials).served;
  const { container, unmount } = await mountReact(<Host />);
  const watch = watches[0];
  await act(async () => {
    watch.send({
      frame: { case: "snapshot", value: { credentials: [{ name: "github", uid: "old", description: "first" }] } },
    });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.textContent).toBe("unavailable");
  await act(async () => {
    watch.send({ frame: { case: "snapshotComplete", value: {} } });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.textContent).toBe("github:first");
  await act(async () => {
    watch.send({ frame: { case: "upsert", value: { name: "github", uid: "new", description: "updated" } } });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.textContent).toBe("github:updated");
  await act(async () => {
    watch.send({ frame: { case: "removed", value: { name: "github", uid: "old" } } });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.textContent).toBe("github:updated");
  await act(async () => {
    watch.send({ frame: { case: "removed", value: { name: "github", uid: "new" } } });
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
