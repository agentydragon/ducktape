// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { act } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import { cleanupMounted, mountWithMantine, renderWithMantine } from "../../../util/frontend/testing/react";

import {
  EgressBindingDiagnosticsSchema,
  PolicyBindingSchema,
  PolicySetSchema,
} from "../../policy/api/policy_service_pb";
import { IDENTITY_UID_LABEL } from "./metadata";
import { BindingsTable } from "./table";

afterEach(cleanupMounted);

function marks(details: Element | null): (string | null)[] {
  return Array.from(details?.querySelectorAll('[role="img"]') ?? [], (mark) => mark.getAttribute("aria-label"));
}

vi.mock("../egress/credential_watch", () => ({ useCredentialMetadata: () => null }));

const validSet = create(PolicySetSchema, {
  identity: { name: "valid", uid: "good-uid" },
  generation: 3n,
  spec: { grants: [{ permission: { case: "http", value: { hosts: ["allowed.example.org"] } } }] },
});
const invalidSet = create(PolicySetSchema, {
  identity: { name: "invalid", uid: "bad-uid" },
  generation: 2n,
  spec: { grants: [{ permission: { case: "http", value: { hosts: ["refused.example.org"] } } }] },
});
const binding = create(PolicyBindingSchema, {
  identity: { name: "mixed", uid: "binding-uid" },
  labels: { [IDENTITY_UID_LABEL]: "identity-uid" },
  // PolicyService serves each reference as its UID alone; the table shows the set's own name.
  spec: { policySetRefs: [{ uid: "missing-uid" }, { uid: "bad-uid" }, { uid: "good-uid" }] },
  egressDiagnostics: create(EgressBindingDiagnosticsSchema, {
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
      <BindingsTable bindings={[binding]} policySets={[validSet, currentInvalidSet]} onRevoke={null} />
    </MemoryRouter>
  );
  const { container, rerender } = await mountWithMantine(content());
  expect(container.querySelector('[aria-label="Binding has issues"]')).not.toBeNull();
  expect(new Set(Array.from(container.querySelectorAll("tbody button")).map((button) => button.textContent))).toEqual(
    new Set(["missing-uid · missing", "invalid · invalid for egress", "valid"])
  );
  expect(container.querySelector('[role="region"]')).toBeNull();

  await act(async () => policySetNameButton(container, "valid").click());
  const details = document.body.querySelector('[role="dialog"]');
  expect(marks(details)).toContain("The egress rule resolves");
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
  expect(marks(invalidDetails)).toContain("The egress rule does not grant egress");

  await closeDetails();
  expect(document.body.querySelector('[role="dialog"]')).toBeNull();

  await rerender(content({ ...invalidSet, generation: 4n }));
  await act(async () => policySetNameButton(container, "invalid · resolution unavailable").click());
  const staleDetails = document.body.querySelector('[role="dialog"]');
  expect(staleDetails?.textContent).not.toContain("no egress rules resolve");
  expect(marks(staleDetails)).toContain("Egress resolution unavailable for this PolicySet version or binding");
  expect(staleDetails?.textContent).toContain("refused.example.org");
});

it("keeps every PolicySet available when one binding names many sets", async () => {
  const names = Array.from({ length: 17 }, (_, index) => `set-${index + 1}`);
  const policySets = names.map((name) =>
    create(PolicySetSchema, {
      identity: { name, uid: `uid-${name}` },
      generation: 1n,
      spec: { grants: [{ permission: { case: "http", value: { hosts: [`${name}.example.org`] } } }] },
    })
  );
  const manySetsBinding = create(PolicyBindingSchema, {
    identity: { name: "many-sets", uid: "many-sets-uid" },
    spec: { policySetRefs: policySets.map((set) => ({ uid: set.identity!.uid })) },
    egressDiagnostics: create(EgressBindingDiagnosticsSchema, {
      resolvedSets: policySets.map((set) => ({ identity: set.identity, generation: 1n, ruleIndices: [0] })),
    }),
  });
  const container = await renderWithMantine(
    <MemoryRouter>
      <BindingsTable bindings={[manySetsBinding]} policySets={policySets} onRevoke={null} />
    </MemoryRouter>
  );
  expect(new Set(Array.from(container.querySelectorAll("tbody button")).map((button) => button.textContent))).toEqual(
    new Set(names)
  );
  await act(async () => policySetNameButton(container, "set-17").click());
  expect(document.body.querySelector('[role="dialog"]')?.textContent).toContain("set-17.example.org");
});

it("does not let a recreated PolicySet inherit a binding, and refuses bindings without pinned references", async () => {
  // The current "valid" set has UID good-uid; the binding pinned the set it replaced.
  const replaced = create(PolicyBindingSchema, {
    identity: { name: "replaced", uid: "replaced-uid" },
    spec: { policySetRefs: [{ uid: "old-uid" }] },
  });
  const absent = create(PolicyBindingSchema, { identity: { name: "absent", uid: "absent-uid" }, spec: {} });
  const container = await renderWithMantine(
    <MemoryRouter>
      <BindingsTable bindings={[replaced, absent]} policySets={[validSet]} onRevoke={null} />
    </MemoryRouter>
  );
  expect(container.querySelector('[aria-label="Binding has issues"]')).not.toBeNull();
  expect(container.textContent).toContain("No pinned PolicySet references");
  expect(new Set([...container.querySelectorAll("tbody button")].map((button) => button.textContent))).toEqual(
    new Set(["old-uid · missing"])
  );
  await act(async () => policySetNameButton(container, "old-uid · missing").click());
  expect(document.body.querySelector('[role="dialog"]')?.textContent).not.toContain("allowed.example.org");
});
