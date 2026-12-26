// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { act } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import { cleanupMounted, mountWithMantine } from "../../../../util/frontend/testing/react";

import {
  EgressBindingDiagnosticsSchema,
  PolicyBindingSchema,
  PolicySetSchema,
  type EgressBindingDiagnostics,
} from "../../../policy/api/policy_service_pb";
import { EffectivePolicySets } from "./effective_sets";

afterEach(cleanupMounted);

vi.mock("../egress/credential_watch", () => ({ useCredentialMetadata: () => null }));

const policySet = create(PolicySetSchema, {
  identity: { name: "shared-policy", uid: "shared-uid" },
  generation: 4n,
  spec: { rules: [{ type: "egress", hosts: ["shared.example.org"] }] },
});

function binding(
  name: string,
  egressDiagnostics: EgressBindingDiagnostics,
  policySetName = "shared-policy",
  policySetUID = policySet.identity?.uid ?? ""
) {
  return create(PolicyBindingSchema, {
    identity: { name, uid: `uid-${name}` },
    spec: { policySetRefs: [{ name: policySetName, uid: policySetUID }] },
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
  const content = (first: EgressBindingDiagnostics, second: EgressBindingDiagnostics) => (
    <MemoryRouter>
      <EffectivePolicySets
        identityName="tester"
        bindings={[binding("grant-one", first), binding("grant-two", second)]}
        sets={[policySet]}
      />
    </MemoryRouter>
  );
  const { container, rerender } = await mountWithMantine(content(resolved, refused));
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

  await rerender(content(resolved, resolved));
  expect(document.body.querySelector('[role="dialog"]')?.textContent).toContain("resolves for egress");
});

it("does not display a same-named PolicySet from a different UID or an unpinned reference", async () => {
  const stale = create(PolicyBindingSchema, {
    identity: { name: "stale-grant", uid: "uid-stale-grant" },
    spec: { policySetRefs: [{ name: "shared-policy", uid: "deleted-uid" }] },
  });
  const unpinned = create(PolicyBindingSchema, {
    identity: { name: "unpinned-grant", uid: "uid-unpinned-grant" },
    spec: { policySetRefs: [{ name: "shared-policy", uid: "" }] },
  });
  const { container } = await mountWithMantine(
    <MemoryRouter>
      <EffectivePolicySets identityName="tester" bindings={[stale, unpinned]} sets={[policySet]} />
    </MemoryRouter>
  );
  expect(container.querySelector('[aria-label="Effective policy sets"]')).toBeNull();
  expect(container.textContent).toContain("No policy sets are currently bound to this identity.");
});

it("shows resolved and refused diagnostics for a PostgreSQL-only set", async () => {
  const postgresPolicySet = create(PolicySetSchema, {
    identity: { name: "postgres-only", uid: "postgres-uid" },
    generation: 7n,
    spec: {
      rules: [
        {
          type: "postgres",
          credentialRef: { name: "db-reader" },
          postgres: { host: "db.example.org", port: 5432, username: "app_reader", databases: ["app"] },
        },
      ],
    },
  });
  const resolved = create(EgressBindingDiagnosticsSchema, {
    resolvedSets: [{ identity: postgresPolicySet.identity, generation: 7n, ruleIndices: [0] }],
  });
  const refused = create(EgressBindingDiagnosticsSchema, {
    invalidSets: [{ identity: postgresPolicySet.identity, generation: 7n, reason: "rules[0]: invalid postgres rule" }],
  });
  const content = (diagnostics: EgressBindingDiagnostics) => (
    <MemoryRouter>
      <EffectivePolicySets
        identityName="tester"
        bindings={[binding("db-grant", diagnostics, "postgres-only", postgresPolicySet.identity?.uid ?? "")]}
        sets={[postgresPolicySet]}
      />
    </MemoryRouter>
  );
  const { container, rerender } = await mountWithMantine(content(resolved));
  const policySetButton = container.querySelector("li button");
  if (!(policySetButton instanceof HTMLButtonElement)) throw new Error("Missing PostgreSQL PolicySet details button");
  await act(async () => policySetButton.click());
  let details = document.body.querySelector('[role="dialog"]');
  expect(details?.textContent).toContain("1 egress rule resolve");
  expect(details?.textContent).toContain("rules[0] · PostgreSQL · resolves for egress");
  expect(details?.textContent).toContain("db.example.org");

  await rerender(content(refused));
  details = document.body.querySelector('[role="dialog"]');
  expect(details?.textContent).toContain("Egress rules are invalid for the active bindings that reference this set.");
  expect(details?.textContent).toContain("rules[0]: invalid postgres rule");
  expect(details?.textContent).toContain("rules[0] · PostgreSQL · does not grant egress");
});
