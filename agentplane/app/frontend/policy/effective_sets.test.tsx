// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { MantineProvider } from "@mantine/core";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { MemoryRouter } from "react-router";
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
        <MantineProvider env="test">
          <MemoryRouter>
            <EffectivePolicySets
              identityName="tester"
              bindings={[binding("grant-one", first), binding("grant-two", second)]}
              sets={[policySet]}
            />
          </MemoryRouter>
        </MantineProvider>
      );
    });
  }
  try {
    await render(resolved, refused);
    const policySetButton = container.querySelector("li button");
    if (!(policySetButton instanceof HTMLButtonElement)) throw new Error("Missing PolicySet details button");
    await act(async () => policySetButton.click());
    const details = document.body.querySelector('[role="dialog"]');
    expect(details?.textContent).toContain("shared.example.org");
    expect(details?.textContent).toContain("resolution unavailable for this PolicySet version or binding");
    expect(details?.textContent).not.toContain("resolves for egress");

    const links = details?.querySelectorAll("a");
    expect([...(links ?? [])].map((link) => link.getAttribute("href"))).toEqual([
      "/identities/tester?tab=bindings&binding=grant-one",
      "/identities/tester?tab=bindings&binding=grant-two",
    ]);

    await render(resolved, resolved);
    expect(document.body.querySelector('[role="dialog"]')?.textContent).toContain("resolves for egress");
  } finally {
    await act(async () => root.unmount());
    container.remove();
  }
});
