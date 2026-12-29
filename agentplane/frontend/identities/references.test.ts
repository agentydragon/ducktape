import { create } from "@bufbuild/protobuf";
import { expect, it } from "vitest";

import { EnvironmentDescriptorSchema } from "../../controlplane/environments/api/environment_service_pb";
import { IdentitySchema, PolicyBindingSchema } from "../../policy/api/policy_service_pb";
import { SessionSchema } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { IDENTITY_UID_LABEL } from "../policy/metadata";
import { identityBindings, remainingIdentityReferences } from "./references";

const identity = create(IdentitySchema, { identity: { namespace: "policies", name: "fake-agent", uid: "current" } });

function binding(name: string, subject: string, ownerUid: string | null, legacyOwnerReference = false) {
  return create(PolicyBindingSchema, {
    identity: { namespace: "policies", name, uid: `uid-${name}` },
    labels: ownerUid && !legacyOwnerReference ? { [IDENTITY_UID_LABEL]: ownerUid } : {},
    ownerReferences: ownerUid && legacyOwnerReference ? [{ kind: "Identity", name: subject, uid: ownerUid }] : [],
    spec: {
      subject: {
        selector: {
          case: "identity",
          value: { name: subject, ...(subject === "fake-agent" ? { uid: ownerUid ?? "current" } : {}) },
        },
      },
      policySetRefs: [{ uid: "base-uid" }],
    },
  });
}

it("splits the bindings naming an identity into its own and those referencing it", () => {
  const split = identityBindings(identity, [
    binding("launch", "fake-agent", "current"),
    binding("standing-grant", "fake-agent", null),
    // Owned by an earlier incarnation of the same name, so it outlives this one's delete.
    binding("stale-owner", "fake-agent", "previous"),
    // The retired ownerReference form no longer establishes ownership.
    binding("legacy-owner-reference", "fake-agent", "current", true),
    binding("other-agent", "other-agent", null),
    create(PolicyBindingSchema, {
      identity: { namespace: "policies", name: "account", uid: "uid-account" },
      spec: {
        subject: { namespace: "policies", name: "fake-agent" },
        policySetRefs: [{ uid: "base-uid" }],
      },
    }),
  ]);
  expect(split.own.map((item) => item.identity?.name)).toEqual(["launch"]);
  expect(split.referencing.map((item) => item.identity?.name)).toEqual(["standing-grant", "legacy-owner-reference"]);
});

it("keeps retired Environment owners from qualifying for Identity cleanup", () => {
  const legacy = create(PolicyBindingSchema, {
    identity: { name: "legacy", uid: "binding-uid" },
    labels: { [IDENTITY_UID_LABEL]: "current" },
    ownerReferences: [{ kind: "Sandbox", uid: "environment-uid" }],
    spec: {
      subject: { selector: { case: "identity", value: { uid: "current" } } },
      policySetRefs: [{ uid: "base-uid" }],
    },
  });
  expect(identityBindings(identity, [legacy])).toEqual({ own: [], referencing: [legacy] });
});

it("does not match bindings without a resolved subject UID to an incomplete Identity", () => {
  const incomplete = create(IdentitySchema, { identity: { namespace: "policies", name: "fake-agent", uid: "" } });
  const unresolved = create(PolicyBindingSchema, {
    identity: { namespace: "policies", name: "unresolved", uid: "uid-unresolved" },
    spec: {
      subject: { selector: { case: "identity", value: { name: "fake-agent" } } },
      policySetRefs: [{ uid: "base-uid" }],
    },
  });
  expect(identityBindings(incomplete, [unresolved])).toEqual({ own: [], referencing: [] });
});

it("blocks cleanup for other Environments, retained Sessions and unowned bindings", () => {
  const deleting = { uid: "one-uid" };
  const environment = (name: string, uid: string, identityName: string, identityUid?: string) =>
    create(EnvironmentDescriptorSchema, {
      name,
      uid,
      identityName,
      identityUid,
    });
  const sessions = [
    create(SessionSchema, { sessionId: "same-environment-session", identity: { name: "fake-agent", uid: "current" } }),
    create(SessionSchema, { sessionId: "earlier-incarnation", identity: { name: "fake-agent", uid: "previous" } }),
    create(SessionSchema, { sessionId: "other-agent-session", identity: { name: "other-agent", uid: "other" } }),
    create(SessionSchema, { sessionId: "unverified-incarnation", identity: { name: "fake-agent" } }),
  ];
  expect(
    remainingIdentityReferences(
      identity,
      [binding("external", "fake-agent", null)],
      [
        environment("one", "one-uid", "fake-agent", "current"),
        environment("two", "two-uid", "fake-agent", "current"),
        environment("earlier-environment", "earlier-environment-uid", "fake-agent", "previous"),
        environment("unverified-environment", "unverified-environment-uid", "fake-agent"),
      ],
      sessions,
      deleting
    )
  ).toEqual([
    "PolicyBinding external",
    "Environment two",
    "Environment unverified-environment (unknown Identity UID)",
    "Session same-environment-session",
    "Session unverified-incarnation (unknown Identity UID)",
  ]);
  expect(
    remainingIdentityReferences(identity, [], [environment("one", "one-uid", "fake-agent")], [], deleting)
  ).toEqual([]);
});

it("blocks cleanup when the Identity to delete has no UID", () => {
  const incomplete = create(IdentitySchema, { identity: { namespace: "policies", name: "fake-agent" } });
  expect(remainingIdentityReferences(incomplete, [], [], [], null)).toEqual(["an incomplete Identity reference"]);
});
