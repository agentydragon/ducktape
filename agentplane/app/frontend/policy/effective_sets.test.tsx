// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { MantineProvider } from "@mantine/core";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";

import {
  EgressBindingDiagnosticsSchema,
  PolicyBindingSchema,
  PolicySetSchema,
  type EgressBindingDiagnostics,
} from "../../../policy/v1/policy_service_pb";
import { EffectivePolicySets } from "./effective_sets";

vi.mock("../egress/credential_watch", () => ({ useCredentialMetadata: () => null }));

const policySet = create(PolicySetSchema, {
  identity: { name: "shared-policy", uid: "shared-uid" },
  generation: 4n,
  spec: { rules: [{ type: "egress", hosts: ["shared.example.org"] }] },
});

function binding(name: string, egressDiagnostics: EgressBindingDiagnostics) {
  return create(PolicyBindingSchema, {
    identity: { name, uid: `uid-${name}` },
    spec: { policySets: ["shared-policy"] },
    egressDiagnostics,
  });
}

it("opens configured rules and withholds aggregate egress claims when active bindings disagree", async () => {
  const resolved = create(EgressBindingDiagnosticsSchema, {
    resolvedSets: [{ identity: policySet.identity, generation: 4n, ruleIndices: [0] }],
  });
  const refused = create(EgressBindingDiagnosticsSchema, {
    invalidSets: [{ identity: policySet.identity, generation: 4n, reason: "rules[0]: refused" }],
  });
  const container = document.createElement("div");
  document.body.append(container);
  const root = createRoot(container);
  async function render(first: EgressBindingDiagnostics, second: EgressBindingDiagnostics): Promise<void> {
    await act(async () => {
      root.render(
        <MantineProvider>
          <EffectivePolicySets
            bindings={[binding("grant-one", first), binding("grant-two", second)]}
            sets={[policySet]}
          />
        </MantineProvider>
      );
    });
  }
  try {
    await render(resolved, refused);
    const policySetButton = container.querySelector("tbody button");
    if (!(policySetButton instanceof HTMLButtonElement)) throw new Error("Missing PolicySet details button");
    await act(async () => policySetButton.click());
    const details = container.querySelector('[role="region"][aria-label="Rules for shared-policy"]');
    expect(details?.textContent).toContain("shared.example.org");
    expect(details?.textContent).toContain("resolution unavailable for this PolicySet version or binding");
    expect(details?.textContent).not.toContain("resolves for egress");

    const outside = document.createElement("button");
    container.append(outside);
    const outsideEscape = new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true });
    await act(async () => outside.dispatchEvent(outsideEscape));
    expect(outsideEscape.defaultPrevented).toBe(false);
    expect(container.querySelector('[aria-label="Rules for shared-policy"]')).not.toBeNull();
    outside.remove();

    await render(resolved, resolved);
    expect(container.querySelector('[role="region"]')?.textContent).toContain("resolves for egress");
  } finally {
    await act(async () => root.unmount());
    container.remove();
  }
});
