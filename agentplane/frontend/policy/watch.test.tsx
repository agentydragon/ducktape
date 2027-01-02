// @vitest-environment happy-dom
import { MantineProvider } from "@mantine/core";
import { act, type JSX } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";

import { PolicyService } from "../../policy/api/policy_service_pb";
import { rpcWatchRoute } from "../testing/rpc_watch";
import { rpcFetch } from "../testing/connect_fetch";
import { useIdentities, usePolicyResources, type BindingSelector } from "./watch";

let root: ReturnType<typeof createRoot> | undefined;
let container: HTMLDivElement;

afterEach(async () => {
  if (root) await act(async () => root?.unmount());
  container?.remove();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});
function Host({ subject, fence }: { subject: string; fence: string }) {
  return <Selected selector={{ case: "identityUid", value: subject }} fence={fence} />;
}
function Selected({ selector, fence }: { selector: BindingSelector | "setsOnly"; fence: string }) {
  const result = usePolicyResources(selector, fence);
  return (
    <output>
      {result.resources
        ? `${result.resources.bindings.map((binding) => binding.identity?.uid).join(",")}/${result.resources.sets.length}`
        : "loading"}
    </output>
  );
}
function Identities() {
  const result = useIdentities();
  return (
    <output>{result.identities ? result.identities.map((item) => item.identity?.uid).join(",") : "loading"}</output>
  );
}
async function mount(node: JSX.Element) {
  vi.useFakeTimers();
  const bindings = rpcWatchRoute(PolicyService.method.watchPolicyBindings);
  const sets = rpcWatchRoute(PolicyService.method.watchPolicySets);
  const identities = rpcWatchRoute(PolicyService.method.watchIdentities);
  vi.stubGlobal("fetch", rpcFetch([bindings.route, sets.route, identities.route]));
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  await act(async () => {
    root?.render(<MantineProvider>{node}</MantineProvider>);
    await vi.advanceTimersByTimeAsync(0);
  });
  return { bindings: bindings.served, sets: sets.served, identities: identities.served };
}

it("waits for both snapshots, fences removals, and clears stale data on subject change", async () => {
  const { bindings, sets, identities } = await mount(<Host subject="alice" fence="old" />);
  expect(bindings).toHaveLength(1);
  expect(sets).toHaveLength(1);
  expect(identities).toHaveLength(0);
  expect(bindings[0].request.selector).toEqual({ case: "identityUid", value: "alice" });
  expect(bindings[0].request.includeEgressDiagnostics).toBe(true);

  await act(async () => {
    bindings[0].send({
      frame: { case: "upsert", value: { identity: { namespace: "policies", name: "grant", uid: "old" } } },
    });
    bindings[0].send({ frame: { case: "caughtUp", value: {} } });
    sets[0].send({ frame: { case: "caughtUp", value: {} } });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.querySelector("output")?.textContent).toBe("old/0");
  await act(async () => {
    bindings[0].send({
      frame: { case: "upsert", value: { identity: { namespace: "policies", name: "grant", uid: "new" } } },
    });
    bindings[0].send({ frame: { case: "removed", value: { namespace: "policies", name: "grant", uid: "old" } } });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.querySelector("output")?.textContent).toBe("new/0");

  await act(async () => {
    root?.render(
      <MantineProvider>
        <Host subject="bob" fence="new" />
      </MantineProvider>
    );
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.querySelector("output")?.textContent).toBe("loading");
});

it("reads definitions without requiring a binding watch", async () => {
  const { bindings, sets } = await mount(<Selected selector="setsOnly" fence="test-set" />);
  expect(bindings).toHaveLength(0);
  expect(sets).toHaveLength(1);
  expect(container.querySelector("output")?.textContent).toBe("loading");
  await act(async () => {
    sets[0].send({ frame: { case: "upsert", value: { identity: { name: "test-review", uid: "test-set" } } } });
    sets[0].send({ frame: { case: "caughtUp", value: {} } });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.querySelector("output")?.textContent).toBe("/1");
});

it.each<BindingSelector>([
  { case: "identityUid", value: "00000000-0000-4000-8000-000000000001" },
  { case: "everyIdentity", value: true },
  { case: "everyBinding", value: true },
])("sends the typed binding selector %s", async (selector) => {
  const { bindings } = await mount(<Selected selector={selector} fence="" />);
  const request = bindings[0].request;
  expect(request.includeEgressDiagnostics).toBe(true);
  expect(request.selector).toEqual(selector);
});

it("follows identities from a caught-up opening and fences removals by UID", async () => {
  const {
    identities: [identities],
  } = await mount(<Identities />);
  await act(async () => {
    identities.send({
      frame: { case: "upsert", value: { identity: { namespace: "policies", name: "agent", uid: "old" } } },
    });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.querySelector("output")?.textContent).toBe("loading");
  await act(async () => {
    identities.send({ frame: { case: "caughtUp", value: {} } });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.querySelector("output")?.textContent).toBe("old");
  await act(async () => {
    identities.send({ frame: { case: "removed", value: { namespace: "policies", name: "agent", uid: "other" } } });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.querySelector("output")?.textContent).toBe("old");
  await act(async () => {
    identities.send({ frame: { case: "removed", value: { namespace: "policies", name: "agent", uid: "old" } } });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.querySelector("output")?.textContent).toBe("");
});
