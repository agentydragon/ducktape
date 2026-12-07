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
} from "../../../policy/v1/policy_service_pb";
import { IDENTITY_UID_LABEL } from "./metadata";
import { BindingsTable } from "./table";

vi.mock("../egress/credential_watch", () => ({ useCredentialMetadata: () => null }));

const validSet = create(PolicySetSchema, {
  identity: { name: "valid", uid: "good-uid" },
  generation: 3n,
  spec: { rules: [{ type: "egress", hosts: ["allowed.example.org"] }] },
});
const invalidSet = create(PolicySetSchema, {
  identity: { name: "invalid", uid: "bad-uid" },
  generation: 2n,
  spec: { rules: [{ type: "egress", hosts: ["refused.example.org"] }] },
});
const binding = create(PolicyBindingSchema, {
  identity: { name: "mixed", uid: "binding-uid" },
  labels: { [IDENTITY_UID_LABEL]: "identity-uid" },
  spec: { policySets: ["missing", "invalid", "valid"] },
  egressDiagnostics: create(EgressBindingDiagnosticsSchema, {
    missingSets: ["missing"],
    invalidSets: [{ identity: invalidSet.identity, generation: 2n, reason: "rules[0]: invalid host" }],
    resolvedSets: [{ identity: validSet.identity, generation: 3n, ruleIndices: [0] }],
  }),
});

function policySetNameButton(container: HTMLElement, name: string): HTMLButtonElement {
  const button = Array.from(container.querySelectorAll("button")).find((candidate) => candidate.textContent === name);
  if (!(button instanceof HTMLButtonElement)) throw new Error(`Missing ${name} PolicySet button`);
  return button;
}

it("opens one selected PolicySet and keeps diagnostics tied to its UID and generation", async () => {
  const container = document.createElement("div");
  document.body.append(container);
  const root = createRoot(container);
  async function render(currentValidSet = validSet, currentInvalidSet = invalidSet): Promise<void> {
    await act(async () => {
      root.render(
        <MantineProvider>
          <BindingsTable
            bindings={[binding]}
            policySets={[currentValidSet, currentInvalidSet]}
            onRevoke={null}
            subjectKind="identity"
          />
        </MantineProvider>
      );
    });
  }
  try {
    await render();
    expect(container.querySelector('[aria-label="Binding has issues"]')).not.toBeNull();
    expect(new Set(Array.from(container.querySelectorAll("tbody button")).map((button) => button.textContent))).toEqual(
      new Set(["missing · missing", "invalid · invalid for egress", "valid"])
    );
    expect(container.querySelector('[role="region"]')).toBeNull();

    await act(async () => policySetNameButton(container, "valid").click());
    const details = container.querySelector('[role="region"][aria-label="Rules for valid"]');
    expect(details?.textContent).toContain("rules[0] · egress · resolves for egress");
    expect(details?.textContent).toContain("allowed.example.org");
    expect(details?.textContent).not.toContain("refused.example.org");
    expect(details?.textContent).not.toContain("missing PolicySet");
    expect(policySetNameButton(container, "valid").getAttribute("aria-expanded")).toBe("true");

    const outside = document.createElement("button");
    container.append(outside);
    const outsideEscape = new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true });
    await act(async () => outside.dispatchEvent(outsideEscape));
    expect(outsideEscape.defaultPrevented).toBe(false);
    expect(container.querySelector('[aria-label="Rules for valid"]')).not.toBeNull();
    outside.remove();

    await act(async () => policySetNameButton(container, "invalid · invalid for egress").click());
    const invalidDetails = container.querySelector('[role="region"][aria-label="Rules for invalid"]');
    expect(container.querySelector('[aria-label="Rules for valid"]')).toBeNull();
    expect(invalidDetails?.textContent).toContain("no egress rules resolve. rules[0]: invalid host");
    expect(invalidDetails?.textContent).toContain("does not grant egress");

    await act(async () => policySetNameButton(container, "invalid · invalid for egress").click());
    expect(container.querySelector('[role="region"]')).toBeNull();

    await render(validSet, { ...invalidSet, generation: 4n });
    await act(async () => policySetNameButton(container, "invalid · resolution unavailable").click());
    const staleDetails = container.querySelector('[role="region"][aria-label="Rules for invalid"]');
    expect(staleDetails?.textContent).not.toContain("no egress rules resolve");
    expect(staleDetails?.textContent).toContain("resolution unavailable for this version");
    expect(staleDetails?.textContent).toContain("refused.example.org");
  } finally {
    await act(async () => root.unmount());
    container.remove();
  }
});

it("keeps every PolicySet available when one binding names many sets", async () => {
  const names = Array.from({ length: 17 }, (_, index) => `set-${index + 1}`);
  const policySets = names.map((name) =>
    create(PolicySetSchema, {
      identity: { name, uid: `uid-${name}` },
      generation: 1n,
      spec: { rules: [{ type: "egress", hosts: [`${name}.example.org`] }] },
    })
  );
  const manySetsBinding = create(PolicyBindingSchema, {
    identity: { name: "many-sets", uid: "many-sets-uid" },
    spec: { policySets: names },
    egressDiagnostics: create(EgressBindingDiagnosticsSchema, {
      resolvedSets: policySets.map((set) => ({ identity: set.identity, generation: 1n, ruleIndices: [0] })),
    }),
  });
  const container = document.createElement("div");
  document.body.append(container);
  const root = createRoot(container);
  try {
    await act(async () => {
      root.render(
        <MantineProvider>
          <BindingsTable bindings={[manySetsBinding]} policySets={policySets} onRevoke={null} subjectKind="identity" />
        </MantineProvider>
      );
    });
    expect(new Set(Array.from(container.querySelectorAll("tbody button")).map((button) => button.textContent))).toEqual(
      new Set(names)
    );
    await act(async () => policySetNameButton(container, "set-17").click());
    expect(container.querySelector('[aria-label="Rules for set-17"]')?.textContent).toContain("set-17.example.org");
  } finally {
    await act(async () => root.unmount());
    container.remove();
  }
});
