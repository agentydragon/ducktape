import { create } from "@bufbuild/protobuf";
import { expect, it } from "vitest";

import { CredentialSchema, type Credential } from "../../egress/api/egress_rules_pb";
import { PolicyBindingSchema, PolicySetSchema, type PolicySet } from "../../policy/api/policy_service_pb";
import { policySetsByUid } from "../policy/metadata";
import { kubernetesAccounts } from "./accounts";

function set(name: string, credentials: string[]): PolicySet {
  return create(PolicySetSchema, {
    identity: { name, uid: `uid-${name}` },
    spec: {
      grants: [
        ...credentials.map((credential) => ({
          permission: {
            case: "http" as const,
            value: { hosts: ["fake.invalid"], credentialRef: { name: credential, uid: `uid-${credential}` } },
          },
        })),
        { permission: { case: "http" as const, value: { hosts: ["no-credential.invalid"] } } },
        { permission: { case: "autoApprove", value: { evaluator: { case: "exactActions", value: {} } } } },
      ],
    },
  });
}
// PolicyService serves each reference as its UID alone.
const binding = (...sets: string[]) =>
  create(PolicyBindingSchema, {
    spec: { policySetRefs: sets.map((name) => ({ uid: `uid-${name}` })) },
  });
const credentials = new Map<string, Credential>([
  [
    "impersonate-shared",
    create(CredentialSchema, {
      name: "impersonate-shared",
      uid: "uid-impersonate-shared",
      kubernetesServiceAccount: { namespace: "fake-accounts", name: "shared" },
    }),
  ],
  [
    "impersonate-temporary",
    create(CredentialSchema, {
      name: "impersonate-temporary",
      uid: "uid-impersonate-temporary",
      kubernetesServiceAccount: { namespace: "fake-accounts", name: "temporary" },
    }),
  ],
  ["secret-token", create(CredentialSchema, { name: "secret-token", uid: "uid-secret-token" })],
]);
const sets = policySetsByUid([
  set("shared-use", ["impersonate-shared", "secret-token"]),
  set("temporary-use", ["impersonate-temporary", "impersonate-shared"]),
  set("unknown-credential", ["not-in-view"]),
]);

it("collects each impersonated account once across bindings and sets", () => {
  expect(
    kubernetesAccounts([binding("shared-use"), binding("temporary-use", "shared-use")], sets, credentials)
  ).toEqual({ accounts: ["fake-accounts/shared", "fake-accounts/temporary"], complete: true });
});

it.each([
  ["a missing set", [binding("missing-set", "shared-use")], credentials],
  ["a credential out of view", [binding("unknown-credential", "shared-use")], credentials],
])("is incomplete with %s", (_case, bindings, inventory) => {
  expect(kubernetesAccounts(bindings, sets, inventory)).toEqual({
    accounts: ["fake-accounts/shared"],
    complete: false,
  });
});

it("does not infer accounts from a retired Environment owner", () => {
  const legacy = create(PolicyBindingSchema, {
    spec: binding("shared-use").spec,
    ownerReferences: [{ kind: "Sandbox", uid: "environment-uid" }],
  });
  expect(kubernetesAccounts([legacy], sets, credentials)).toEqual({ accounts: [], complete: false });
});

it("is incomplete before the credential inventory arrives", () => {
  expect(kubernetesAccounts([binding("shared-use")], sets, null)).toEqual({ accounts: [], complete: false });
});

it("does not infer accounts from the PolicySet that replaced a pinned one", () => {
  const recreated = policySetsByUid([
    create(PolicySetSchema, {
      identity: { name: "shared-use", uid: "new-uid" },
      spec: {
        grants: [
          {
            permission: {
              case: "http" as const,
              value: {
                hosts: ["fake.invalid"],
                credentialRef: { name: "impersonate-shared", uid: "uid-impersonate-shared" },
              },
            },
          },
        ],
      },
    }),
  ]);
  expect(kubernetesAccounts([binding("shared-use")], recreated, credentials)).toEqual({
    accounts: [],
    complete: false,
  });
});

it("is incomplete when a binding has no pinned references", () => {
  expect(kubernetesAccounts([create(PolicyBindingSchema, { spec: {} })], sets, credentials)).toEqual({
    accounts: [],
    complete: false,
  });
});

it("does not infer accounts from a replaced or unpinned credential", () => {
  const policySet = create(PolicySetSchema, {
    identity: { name: "credential-use", uid: "credential-use-uid" },
    spec: {
      grants: [
        {
          permission: {
            case: "http" as const,
            value: {
              hosts: ["fake.invalid"],
              credentialRef: { name: "impersonate-shared", uid: "old-credential-uid" },
            },
          },
        },
      ],
    },
  });
  const bindingForCredentialSet = create(PolicyBindingSchema, {
    spec: { policySetRefs: [{ uid: "credential-use-uid" }] },
  });
  expect(kubernetesAccounts([bindingForCredentialSet], policySetsByUid([policySet]), credentials)).toEqual({
    accounts: [],
    complete: false,
  });

  const unpinned = create(PolicySetSchema, {
    identity: { name: "credential-use", uid: "credential-use-uid" },
    spec: {
      grants: [
        {
          permission: {
            case: "http" as const,
            value: { hosts: ["fake.invalid"], credentialRef: { name: "impersonate-shared" } },
          },
        },
      ],
    },
  });
  expect(kubernetesAccounts([bindingForCredentialSet], policySetsByUid([unpinned]), credentials)).toEqual({
    accounts: [],
    complete: false,
  });
});

it("reaches nothing without bindings", () => {
  expect(kubernetesAccounts([], sets, credentials)).toEqual({ accounts: [], complete: true });
});
