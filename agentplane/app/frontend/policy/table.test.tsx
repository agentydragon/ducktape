// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { MantineProvider } from "@mantine/core";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { MemoryRouter } from "react-router";
import { expect, it, vi } from "vitest";

import { PolicyBindingSchema, PolicySetSchema } from "../../../policy/v1/policy_service_pb";
import { IDENTITY_UID_LABEL } from "./metadata";
import { BindingsTable } from "./table";

vi.mock("../egress/credential_watch", () => ({ useCredentialMetadata: () => null }));

it("shows the missing and invalid references alongside the exact surviving egress rule", async () => {
  const good = create(PolicySetSchema, {
    identity: { name: "valid", uid: "good-uid" },
    generation: 3n,
    spec: { rules: [{ type: "egress", hosts: ["allowed.example.org"] }] },
  });
  const bad = create(PolicySetSchema, {
    identity: { name: "invalid", uid: "bad-uid" },
    generation: 2n,
    spec: { rules: [{ type: "egress", hosts: ["refused.example.org"] }] },
  });
  const binding = create(PolicyBindingSchema, {
    identity: { name: "mixed", uid: "binding-uid" },
    labels: { [IDENTITY_UID_LABEL]: "identity-uid" },
    spec: { policySets: ["missing", "invalid", "valid"] },
    egressDiagnostics: {
      missingSets: ["missing"],
      invalidSets: [{ identity: bad.identity, generation: 2n, reason: "rules[0]: invalid host" }],
      resolvedSets: [{ identity: good.identity, generation: 3n, ruleIndices: [0] }],
    },
  });
  const container = document.createElement("div");
  document.body.append(container);
  const root = createRoot(container);
  async function render(validSet = good): Promise<void> {
    await act(async () => {
      root.render(
        <MantineProvider>
          <MemoryRouter initialEntries={["/?rules=mixed"]}>
            <BindingsTable bindings={[binding]} policySets={[validSet, bad]} onRevoke={null} subjectKind="identity" />
          </MemoryRouter>
        </MantineProvider>
      );
    });
  }
  try {
    await render();
    const rules = container.querySelector("tbody tr:nth-child(2)")?.textContent;
    expect(container.querySelector('[aria-label="Binding has issues"]')).not.toBeNull();
    expect(container.textContent).toContain("identity's own");
    expect(rules).toContain("missing: missing PolicySet");
    expect(rules).toContain("invalid: no egress rules resolve. rules[0]: invalid host");
    expect(rules).toContain("rules[0] · egress · resolves for egress");
    expect(rules).toContain("allowed.example.org");
    expect(rules).toContain("does not verify credentials, proxy propagation");

    await render({ ...good, generation: 4n });
    expect(container.textContent).not.toContain("resolves for egress");
    expect(container.textContent).toContain("resolution unavailable for this version");
  } finally {
    await act(async () => root.unmount());
    container.remove();
  }
});
