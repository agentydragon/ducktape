// @vitest-environment happy-dom
import { MantineProvider } from "@mantine/core";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";

import { usePolicyResources, type BindingSelector } from "./watch";
import { PolicyService } from "../../../policy/v1/policy_service_pb";
import { rpcWatchRoute } from "../testing/rpc_watch";
import { rpcFetch } from "../testing/connect_fetch";

const selector: BindingSelector = {
  case: "identityUid",
  value: "00000000-0000-4000-8000-000000000001",
};

function Policy() {
  const { resources, error } = usePolicyResources(selector, "identity-uid");
  return (
    <output>
      {error ?? (resources ? resources.bindings.map((binding) => binding.identity?.uid).join(",") : "loading")}
    </output>
  );
}

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("drops stale policy on stream loss and publishes only a completed replacement snapshot", async () => {
  vi.useFakeTimers();
  const bindings = rpcWatchRoute("policy", PolicyService.method.watchPolicyBindings);
  const sets = rpcWatchRoute("policy", PolicyService.method.watchPolicySets);
  vi.stubGlobal("fetch", rpcFetch([bindings.route, sets.route]));
  const container = document.createElement("div");
  document.body.append(container);
  const root = createRoot(container);
  try {
    await act(async () => {
      root.render(
        <MantineProvider>
          <Policy />
        </MantineProvider>
      );
      await vi.advanceTimersByTimeAsync(0);
    });
    const originalBindings = bindings.served.at(-1)!;
    const originalSets = sets.served.at(-1)!;
    await act(async () => {
      originalBindings.send({
        frame: {
          case: "snapshot",
          value: { bindings: [{ identity: { namespace: "policies", name: "grant", uid: "old" } }] },
        },
      });
      originalBindings.send({ frame: { case: "snapshotComplete", value: {} } });
      originalSets.send({ frame: { case: "snapshotComplete", value: {} } });
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(container.querySelector("output")?.textContent).toBe("old");

    await act(async () => {
      originalBindings.drop();
      originalSets.drop();
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(container.querySelector("output")?.textContent).not.toBe("old");

    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_000);
    });
    const replacementBindings = bindings.served.at(-1)!;
    const replacementSets = sets.served.at(-1)!;
    expect(replacementBindings).not.toBe(originalBindings);
    expect(replacementSets).not.toBe(originalSets);
    await act(async () => {
      replacementBindings.send({
        frame: {
          case: "snapshot",
          value: { bindings: [{ identity: { namespace: "policies", name: "grant", uid: "new" } }] },
        },
      });
      replacementBindings.send({ frame: { case: "snapshotComplete", value: {} } });
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(container.querySelector("output")?.textContent).toBe("loading");
    await act(async () => {
      replacementSets.send({ frame: { case: "snapshotComplete", value: {} } });
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(container.querySelector("output")?.textContent).toBe("new");
  } finally {
    await act(async () => root.unmount());
    container.remove();
  }
});
