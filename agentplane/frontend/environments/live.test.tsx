// @vitest-environment happy-dom
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";

import { rpcFetch } from "../testing/connect_fetch";
import { rpcWatchRoute, stubRpcWatchFetch } from "../testing/rpc_watch";
import { testEnvironment } from "./testing/environment";
import { EnvironmentService } from "../../controlplane/environments/api/environment_service_pb";

import type { EnvironmentRef } from "./client";
import { EnvironmentsLiveProvider, useEnvironmentWatch, useRequiredEnvironmentsLive } from "./live";

const roots: Root[] = [];

afterEach(async () => {
  const mountedRoots = roots.splice(0);
  try {
    for (const root of mountedRoots) await act(async () => root.unmount());
  } finally {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  }
});

async function mount(element: ReactNode): Promise<{ container: HTMLDivElement; root: Root }> {
  const container = document.createElement("div");
  const root = createRoot(container);
  roots.push(root);
  await act(async () => root.render(element));
  return { container, root };
}

function Inventory() {
  const { snapshot } = useRequiredEnvironmentsLive();
  return (
    <span>
      {snapshot === null
        ? "waiting"
        : snapshot.map((environment) => `${environment.name}:${environment.uid}`).join(",")}
    </span>
  );
}

it("publishes a complete snapshot then applies upserts and removals by UID", async () => {
  const { route, served } = rpcWatchRoute(EnvironmentService.method.watchEnvironments);
  vi.stubGlobal("fetch", rpcFetch([route]));
  const { container } = await mount(
    <EnvironmentsLiveProvider>
      <Inventory />
    </EnvironmentsLiveProvider>
  );
  expect(container.textContent).toBe("waiting");
  await act(async () => {
    for (const value of [testEnvironment("box", "old")]) served[0]?.send({ frame: { case: "upsert", value } });
  });
  expect(container.textContent).toBe("waiting");
  await act(async () => {
    served[0]?.send({ frame: { case: "caughtUp", value: {} } });
  });
  expect(container.textContent).toBe("box:old");
  await act(async () => {
    served[0]?.send({ frame: { case: "removed", value: { uid: "old" } } });
  });
  expect(container.textContent).toBe("");
  await act(async () => {
    served[0]?.send({ frame: { case: "upsert", value: testEnvironment("box", "new") } });
  });
  expect(container.textContent).toBe("box:new");
  await act(async () => {
    served[0]?.send({ frame: { case: "upsert", value: testEnvironment("second", "u2") } });
  });
  expect(container.textContent).toBe("box:new,second:u2");
  await act(async () => {
    served[0]?.send({ frame: { case: "removed", value: { uid: "new" } } });
  });
  expect(container.textContent).toBe("second:u2");
});

it("retains the previous inventory until a reconnect snapshot is complete", async () => {
  vi.useFakeTimers();
  const { route, served: watches } = rpcWatchRoute(EnvironmentService.method.watchEnvironments);
  vi.stubGlobal("fetch", rpcFetch([route]));
  const { container } = await mount(
    <EnvironmentsLiveProvider>
      <Inventory />
    </EnvironmentsLiveProvider>
  );
  await act(async () => {
    for (const value of [testEnvironment("old", "u1")]) watches[0]?.send({ frame: { case: "upsert", value } });
    watches[0]?.send({ frame: { case: "caughtUp", value: {} } });
  });
  expect(container.textContent).toBe("old:u1");
  await act(async () => {
    watches[0]?.drop();
  });
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5000);
  });
  expect(watches).toHaveLength(2);
  await act(async () => {
    for (const value of [testEnvironment("partial", "u2")]) watches[1]?.send({ frame: { case: "upsert", value } });
    watches[1]?.send({ frame: { case: "upsert", value: testEnvironment("partial-upsert", "u3") } });
  });
  expect(container.textContent).toBe("old:u1");
  await act(async () => {
    watches[1]?.drop();
  });
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5000);
  });
  expect(watches).toHaveLength(3);
  await act(async () => {
    for (const value of [testEnvironment("new", "u4")]) watches[2]?.send({ frame: { case: "upsert", value } });
  });
  expect(container.textContent).toBe("old:u1");
  await act(async () => {
    watches[2]?.send({ frame: { case: "caughtUp", value: {} } });
  });
  expect(container.textContent).toBe("new:u4");
});

function Detail({ target }: { target: EnvironmentRef | undefined }) {
  const { environment } = useEnvironmentWatch(target);
  return <span>{environment?.uid ?? "waiting"}</span>;
}

it("does not connect or repeatedly report a disabled environment watch", async () => {
  const { served } = stubRpcWatchFetch(EnvironmentService.method.watchEnvironment);
  const { container } = await mount(<Detail target={undefined} />);
  expect(container.textContent).toBe("waiting");
  expect(served).toHaveLength(0);
});

it("watches exact target identity and clears the old descriptor before observing a replacement", async () => {
  const { served } = stubRpcWatchFetch(EnvironmentService.method.watchEnvironment);
  const target = { name: "test-box", uid: "old" };
  const { container, root } = await mount(<Detail target={target} />);
  expect(served[0]?.request.environmentUid).toBe("old");
  await act(async () => {
    served[0]?.send({ environment: testEnvironment("test-box", "old") });
  });
  expect(container.textContent).toBe("old");
  const replacement = { ...target, uid: "new" };
  await act(async () => root.render(<Detail target={replacement} />));
  expect(served[0]?.signal?.aborted).toBe(true);
  expect(container.textContent).toBe("waiting");
  expect(served[1]?.request.environmentUid).toBe("new");
  await act(async () => {
    served[1]?.send({ environment: testEnvironment("test-box", "new") });
  });
  expect(container.textContent).toBe("new");
});

it("rejects a generated detail frame for a different target", async () => {
  const { served } = stubRpcWatchFetch(EnvironmentService.method.watchEnvironment);
  const target = { name: "test-box", uid: "expected" };
  const { container } = await mount(<Detail target={target} />);
  await act(async () => {
    served[0]?.send({ environment: testEnvironment("test-box", "replacement") });
  });
  expect(container.textContent).toBe("waiting");
});
