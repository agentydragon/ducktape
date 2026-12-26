// @vitest-environment happy-dom
import { MantineProvider } from "@mantine/core";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";

import { usePolicyResources, type BindingSelector } from "./watch";
import { PolicyService } from "../../../policy/api/policy_service_pb";
import { rpcWatchRoute } from "../testing/rpc_watch";
import { rpcFetch } from "../testing/connect_fetch";

const selector: BindingSelector = {
  case: "identityUid",
  value: "00000000-0000-4000-8000-000000000001",
};

function Policy() {
  const { resources, current } = usePolicyResources(selector, "identity-uid");
  return (
    <output>
      {resources
        ? `${current ? "current" : "retained"}:${resources.bindings.map((binding) => binding.identity?.uid).join(",")}`
        : "loading"}
    </output>
  );
}

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("keeps the last policy through stream loss, current again once both replacement openings catch up", async () => {
  vi.useFakeTimers();
  const bindings = rpcWatchRoute(PolicyService.method.watchPolicyBindings);
  const sets = rpcWatchRoute(PolicyService.method.watchPolicySets);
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
        frame: { case: "upsert", value: { identity: { namespace: "policies", name: "grant", uid: "old" } } },
      });
      originalBindings.send({ frame: { case: "caughtUp", value: {} } });
      originalSets.send({ frame: { case: "caughtUp", value: {} } });
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(container.querySelector("output")?.textContent).toBe("current:old");

    await act(async () => {
      originalBindings.drop();
      originalSets.drop();
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(container.querySelector("output")?.textContent).toBe("retained:old");

    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_000);
    });
    const replacementBindings = bindings.served.at(-1)!;
    const replacementSets = sets.served.at(-1)!;
    expect(replacementBindings).not.toBe(originalBindings);
    expect(replacementSets).not.toBe(originalSets);
    await act(async () => {
      replacementBindings.send({
        frame: { case: "upsert", value: { identity: { namespace: "policies", name: "grant", uid: "new" } } },
      });
      replacementBindings.send({ frame: { case: "caughtUp", value: {} } });
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(container.querySelector("output")?.textContent).toBe("retained:new");
    await act(async () => {
      replacementSets.send({ frame: { case: "caughtUp", value: {} } });
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(container.querySelector("output")?.textContent).toBe("current:new");
  } finally {
    await act(async () => root.unmount());
    container.remove();
  }
});
