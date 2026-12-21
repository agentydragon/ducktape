// @vitest-environment happy-dom
import { toJson } from "@bufbuild/protobuf";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";

import { EnvironmentDescriptorSchema } from "../../../environments/v1/environment_service_pb";
import { testSandbox } from "../testing/sandbox";

import { serveEventStreams, stubWatchFetch, type ServedWatch } from "../testing/watch";
import type { EnvironmentRef } from "./client";
import { SandboxesLiveProvider, useEnvironmentWatch, useRequiredSandboxesLive } from "./live";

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
  const { snapshot } = useRequiredSandboxesLive();
  return (
    <span>{snapshot === null ? "waiting" : snapshot.map((sandbox) => `${sandbox.name}:${sandbox.uid}`).join(",")}</span>
  );
}

it("publishes a complete snapshot then applies upserts and removals by UID", async () => {
  let watch: ServedWatch | undefined;
  serveEventStreams(
    (stream) => {
      watch = stream;
    },
    undefined,
    new Set(["/upstream/environments/agentplane.environments.v1.EnvironmentService/WatchEnvironments"])
  );
  const { container } = await mount(
    <SandboxesLiveProvider>
      <Inventory />
    </SandboxesLiveProvider>
  );
  expect(container.textContent).toBe("waiting");
  await act(async () => {
    watch?.send({ snapshot: { environments: [toJson(EnvironmentDescriptorSchema, testSandbox("box", "old"))] } });
  });
  expect(container.textContent).toBe("waiting");
  await act(async () => {
    watch?.send({ snapshotComplete: {} });
  });
  expect(container.textContent).toBe("box:old");
  await act(async () => {
    watch?.send({ removed: { uid: "old" } });
  });
  expect(container.textContent).toBe("");
  await act(async () => {
    watch?.send({ upsert: toJson(EnvironmentDescriptorSchema, testSandbox("box", "new")) });
  });
  expect(container.textContent).toBe("box:new");
  await act(async () => {
    watch?.send({ upsert: toJson(EnvironmentDescriptorSchema, testSandbox("second", "u2")) });
  });
  expect(container.textContent).toBe("box:new,second:u2");
  await act(async () => {
    watch?.send({ removed: { uid: "new" } });
  });
  expect(container.textContent).toBe("second:u2");
});

it("retains the previous inventory until a reconnect snapshot is complete", async () => {
  vi.useFakeTimers();
  const watches: ServedWatch[] = [];
  serveEventStreams(
    (stream) => {
      watches.push(stream);
    },
    undefined,
    new Set(["/upstream/environments/agentplane.environments.v1.EnvironmentService/WatchEnvironments"])
  );
  const { container } = await mount(
    <SandboxesLiveProvider>
      <Inventory />
    </SandboxesLiveProvider>
  );
  await act(async () => {
    watches[0]?.send({ snapshot: { environments: [toJson(EnvironmentDescriptorSchema, testSandbox("old", "u1"))] } });
    watches[0]?.send({ snapshotComplete: {} });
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
    watches[1]?.send({
      snapshot: { environments: [toJson(EnvironmentDescriptorSchema, testSandbox("partial", "u2"))] },
    });
    watches[1]?.send({ upsert: toJson(EnvironmentDescriptorSchema, testSandbox("too-early", "u3")) });
  });
  expect(container.textContent).toBe("old:u1");
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5000);
  });
  expect(watches).toHaveLength(3);
  await act(async () => {
    watches[2]?.send({ snapshot: { environments: [toJson(EnvironmentDescriptorSchema, testSandbox("new", "u4"))] } });
  });
  expect(container.textContent).toBe("old:u1");
  await act(async () => {
    watches[2]?.send({ snapshotComplete: {} });
  });
  expect(container.textContent).toBe("new:u4");
});

function Detail({ target }: { target: EnvironmentRef | undefined }) {
  const { environment } = useEnvironmentWatch(target);
  return <span>{environment?.uid ?? "waiting"}</span>;
}

it("does not connect or repeatedly report a disabled environment watch", async () => {
  const { served } = stubWatchFetch();
  const { container } = await mount(<Detail target={undefined} />);
  expect(container.textContent).toBe("waiting");
  expect(served).toHaveLength(0);
});

it("watches exact target identity and clears the old descriptor before observing a replacement", async () => {
  const { served } = stubWatchFetch();
  const target = { name: "test-box", uid: "old" };
  const { container, root } = await mount(<Detail target={target} />);
  expect(served[0]?.request.environmentUid).toBe("old");
  expect(served[0]?.url.pathname).toBe(
    "/upstream/environments/agentplane.environments.v1.EnvironmentService/WatchEnvironment"
  );
  await act(async () => {
    served[0]?.send({
      environment: toJson(EnvironmentDescriptorSchema, testSandbox("test-box", "old")),
    });
  });
  expect(container.textContent).toBe("old");
  const replacement = { ...target, uid: "new" };
  await act(async () => root.render(<Detail target={replacement} />));
  expect(served[0]?.signal?.aborted).toBe(true);
  expect(container.textContent).toBe("waiting");
  expect(served[1]?.request.environmentUid).toBe("new");
  expect(served[1]?.url.pathname).toBe(
    "/upstream/environments/agentplane.environments.v1.EnvironmentService/WatchEnvironment"
  );
  await act(async () => {
    served[1]?.send({
      environment: toJson(EnvironmentDescriptorSchema, testSandbox("test-box", "new")),
    });
  });
  expect(container.textContent).toBe("new");
});

it("rejects a generated detail frame for a different target", async () => {
  const { served } = stubWatchFetch();
  const target = { name: "test-box", uid: "expected" };
  const { container } = await mount(<Detail target={target} />);
  await act(async () => {
    served[0]?.send({
      environment: toJson(EnvironmentDescriptorSchema, testSandbox("test-box", "replacement")),
    });
  });
  expect(container.textContent).toBe("waiting");
});
