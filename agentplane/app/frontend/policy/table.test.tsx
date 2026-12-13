// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { act } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import { cleanupMounted, mountWithMantine, renderWithMantine } from "../../../../util/frontend/testing/react";

import {
  EgressBindingDiagnosticsSchema,
  PolicyBindingSchema,
  PolicySetSchema,
} from "../../../policy/v1/policy_service_pb";
import { IDENTITY_UID_LABEL } from "./metadata";
import { BindingsTable } from "./table";

afterEach(cleanupMounted);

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
  spec: {
    policySetRefs: [
      { name: "missing", uid: "missing-uid" },
      { name: "invalid", uid: "bad-uid" },
      { name: "valid", uid: "good-uid" },
    ],
  },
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
  const content = (currentInvalidSet = invalidSet) => (
    <MemoryRouter>
      <BindingsTable
        bindings={[binding]}
        policySets={[validSet, currentInvalidSet]}
        onRevoke={null}
        subjectKind="identity"
      />
    </MemoryRouter>
  );
  const { container, rerender } = await mountWithMantine(content());
  expect(container.querySelector('[aria-label="Binding has issues"]')).not.toBeNull();
  expect(new Set(Array.from(container.querySelectorAll("tbody button")).map((button) => button.textContent))).toEqual(
    new Set(["missing · missing", "invalid · invalid for egress", "valid"])
  );
  expect(container.querySelector('[role="region"]')).toBeNull();

  await act(async () => policySetNameButton(container, "valid").click());
  const details = document.body.querySelector('[role="dialog"]');
  expect(details?.textContent).toContain("rules[0] · Egress · resolves for egress");
  expect(details?.textContent).toContain("allowed.example.org");
  expect(details?.textContent).not.toContain("refused.example.org");
  expect(details?.textContent).not.toContain("missing PolicySet");
  expect(policySetNameButton(container, "valid").getAttribute("aria-haspopup")).toBe("dialog");

  const closeDetails = async () => {
    const close = document.body.querySelector<HTMLButtonElement>('[aria-label="Close policy set details"]');
    if (!close) throw new Error("Missing close button");
    await act(async () => close.click());
  };
  await closeDetails();
  await act(async () => policySetNameButton(container, "invalid · invalid for egress").click());
  const invalidDetails = document.body.querySelector('[role="dialog"]');
  expect(invalidDetails?.textContent).toContain("No egress rules resolve. rules[0]: invalid host");
  expect(invalidDetails?.textContent).toContain("does not grant egress");

  await closeDetails();
  expect(document.body.querySelector('[role="dialog"]')).toBeNull();

  await rerender(content({ ...invalidSet, generation: 4n }));
  await act(async () => policySetNameButton(container, "invalid · resolution unavailable").click());
  const staleDetails = document.body.querySelector('[role="dialog"]');
  expect(staleDetails?.textContent).not.toContain("no egress rules resolve");
  expect(staleDetails?.textContent).toContain("resolution unavailable for this version");
  expect(staleDetails?.textContent).toContain("refused.example.org");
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
    spec: { policySetRefs: policySets.map((set) => ({ name: set.identity!.name, uid: set.identity!.uid })) },
    egressDiagnostics: create(EgressBindingDiagnosticsSchema, {
      resolvedSets: policySets.map((set) => ({ identity: set.identity, generation: 1n, ruleIndices: [0] })),
    }),
  });
  const container = await renderWithMantine(
    <MemoryRouter>
      <BindingsTable bindings={[manySetsBinding]} policySets={policySets} onRevoke={null} subjectKind="identity" />
    </MemoryRouter>
  );
  expect(new Set(Array.from(container.querySelectorAll("tbody button")).map((button) => button.textContent))).toEqual(
    new Set(names)
  );
  await act(async () => policySetNameButton(container, "set-17").click());
  expect(document.body.querySelector('[role="dialog"]')?.textContent).toContain("set-17.example.org");
});

it("marks a recreated PolicySet stale and refuses bindings without pinned references", async () => {
  const stale = create(PolicyBindingSchema, {
    identity: { name: "stale", uid: "stale-uid" },
    spec: { policySetRefs: [{ name: "valid", uid: "old-uid" }] },
  });
  const absent = create(PolicyBindingSchema, { identity: { name: "absent", uid: "absent-uid" }, spec: {} });
  const container = await renderWithMantine(
    <MemoryRouter>
      <BindingsTable bindings={[stale, absent]} policySets={[validSet]} onRevoke={null} subjectKind="identity" />
    </MemoryRouter>
  );
  expect(container.querySelector('[aria-label="Binding has issues"]')).not.toBeNull();
  expect(container.textContent).toContain("valid · stale");
  expect(container.textContent).toContain("No pinned PolicySet references");
  expect([...container.querySelectorAll("tbody button")].map((button) => button.textContent)).not.toContain("valid");
  await act(async () => policySetNameButton(container, "valid · stale").click());
  const details = document.body.querySelector('[role="dialog"]');
  expect(details?.textContent).toContain("the current PolicySet has UID good-uid");
  expect(details?.textContent).toContain("Explicitly rebind the current UID to restore this grant.");
});
