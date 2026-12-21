// @vitest-environment happy-dom
import { MantineProvider } from "@mantine/core";
import { act, type JSX } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";

import { stubWatchFetch, type ServedWatch } from "../testing/watch";
import { useIdentities, usePolicyResources, type BindingSelector } from "./watch";

let root: ReturnType<typeof createRoot> | undefined;
let container: HTMLDivElement;
let watches: ServedWatch[];
afterEach(async () => {
  if (root) await act(async () => root?.unmount());
  container?.remove();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});
function Host({ subject, fence }: { subject: string; fence: string }) {
  return <Selected selector={{ case: "identityUid", value: subject }} fence={fence} />;
}
function Selected({ selector, fence }: { selector: BindingSelector; fence: string }) {
  const result = usePolicyResources(selector, fence);
  return (
    <output>
      {result.error ??
        (result.resources
          ? `${result.resources.bindings.map((binding) => binding.identity?.uid).join(",")}/${result.resources.sets.length}`
          : "loading")}
    </output>
  );
}
function Identities() {
  const result = useIdentities();
  return (
    <output>
      {result.error ?? (result.identities ? result.identities.map((item) => item.identity?.uid).join(",") : "loading")}
    </output>
  );
}
async function mount(node: JSX.Element): Promise<void> {
  vi.useFakeTimers();
  watches = stubWatchFetch().served;
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  await act(async () => {
    root?.render(<MantineProvider>{node}</MantineProvider>);
    await vi.advanceTimersByTimeAsync(0);
  });
}
function stream(fragment: string): ServedWatch {
  const found = watches.find((candidate) => candidate.url.pathname.includes(fragment));
  if (!found) throw new Error(`missing watch ${fragment}`);
  return found;
}

it("waits for both snapshots, fences removals, and clears stale data on subject change", async () => {
  await mount(<Host subject="alice" fence="old" />);
  expect(watches.map(({ url }) => url.pathname).sort()).toEqual([
    "/upstream/policy/agentplane.policy.v1.PolicyService/WatchPolicyBindings",
    "/upstream/policy/agentplane.policy.v1.PolicyService/WatchPolicySets",
  ]);
  expect(stream("WatchPolicyBindings").request).toEqual({
    identityUid: "alice",
    includeEgressDiagnostics: true,
  });

  await act(async () => {
    stream("WatchPolicyBindings").send({
      snapshot: { bindings: [{ identity: { namespace: "policies", name: "grant", uid: "old" } }] },
    });
    stream("WatchPolicyBindings").send({ snapshotComplete: {} });
    stream("WatchPolicySets").send({ snapshotComplete: {} });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.querySelector("output")?.textContent).toBe("old/0");
  await act(async () => {
    stream("WatchPolicyBindings").send({ upsert: { identity: { namespace: "policies", name: "grant", uid: "new" } } });
    stream("WatchPolicyBindings").send({ removed: { namespace: "policies", name: "grant", uid: "old" } });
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

it.each<BindingSelector>([
  { case: "identityUid", value: "00000000-0000-4000-8000-000000000001" },
  { case: "everyIdentity", value: true },
  { case: "everyBinding", value: true },
])("sends the typed binding selector %s", async (selector) => {
  await mount(<Selected selector={selector} fence="" />);
  const request = stream("WatchPolicyBindings").request;
  expect(request.includeEgressDiagnostics).toBe(true);
  expect(request[selector.case]).toBe(selector.value);
});

it("follows identities from a completed snapshot and fences removals by UID", async () => {
  await mount(<Identities />);
  const identities = stream("WatchIdentities");
  await act(async () => {
    identities.send({ snapshot: { identities: [{ identity: { namespace: "policies", name: "agent", uid: "old" } }] } });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.querySelector("output")?.textContent).toBe("loading");
  await act(async () => {
    identities.send({ snapshotComplete: {} });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.querySelector("output")?.textContent).toBe("old");
  await act(async () => {
    identities.send({ removed: { namespace: "policies", name: "agent", uid: "other" } });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.querySelector("output")?.textContent).toBe("old");
  await act(async () => {
    identities.send({ removed: { namespace: "policies", name: "agent", uid: "old" } });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(container.querySelector("output")?.textContent).toBe("");
});
