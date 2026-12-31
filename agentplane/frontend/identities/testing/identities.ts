import { Code, ConnectError } from "@connectrpc/connect";
import { PreconditionFailureSchema } from "../../../../google/rpc/error_details_pb";
import {
  IdentitySchema,
  PolicyBindingSchema,
  type Identity,
  type PolicyBinding,
} from "../../../policy/api/policy_service_pb";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { clone, create } from "@bufbuild/protobuf";
import { PERSONAL_IDENTITY_UID } from "../../connections/testing/fixture";
import { HOUR, ago } from "../../testing/clock";
import { BINDINGS, POLICY_SETS } from "../../policy/testing/policies";
import { bindingSubjectIdentityUid, IDENTITY_UID_LABEL } from "../../policy/metadata";

function identityFixture(name: string, description: string, gitOrigin = false): Identity {
  return create(IdentitySchema, {
    identity: { namespace: "agentplane-visual", name, uid: `identity-${name}` },
    generation: 1n,
    labels: gitOrigin ? { "kustomize.toolkit.fluxcd.io/name": "harness" } : {},
    spec: { description },
  });
}

/** Each identity is named after the state the identities screens show it in. */
export let identities: Identity[] = [
  identityFixture("unreferenced-identity", "Unreferenced identity: no binding names it"),
  identityFixture("git-origin-identity", "Git-origin identity, applied by Flux", true),
  identityFixture("identity-with-an-expiring-binding", "Identity with an expiring binding it owns"),
  identityFixture("referenced-identity", "Referenced identity: an operator binding names it"),
  identityFixture("credential-referenced-identity", "Credential-referenced identity: a workload credential acts as it"),
  identityFixture("environment-policy-identity", "Identity used by the Environment policy view"),
];

export let identityBindings: PolicyBinding[] = [
  { name: "personal-kube-reader", identity: "personal", source: "operator", sets: ["kube-reader"] },
  {
    name: "git-origin-identity-github-public",
    identity: "git-origin-identity",
    source: "git",
    sets: ["github-public"],
  },
  {
    name: "identity-with-an-expiring-binding-kube-reader",
    identity: "identity-with-an-expiring-binding",
    source: "identity",
    sets: ["kube-reader"],
    expires: ago(-2 * HOUR),
  },
  { name: "referenced-identity-operator-grant", identity: "referenced-identity", source: "operator", sets: ["pypi"] },
]
  .map((binding) => ({
    ...binding,
    subjectUid: binding.identity === "personal" ? PERSONAL_IDENTITY_UID : `identity-${binding.identity}`,
    refs: binding.sets.map((name) => ({
      uid: POLICY_SETS.find((policySet) => policySet.identity?.name === name)?.identity?.uid ?? `set-${name}`,
    })),
  }))
  .map(({ name, identity, subjectUid, source, refs, expires }) =>
    create(PolicyBindingSchema, {
      identity: { namespace: "agentplane-visual", name, uid: `binding-${name}` },
      generation: 1n,
      labels:
        source === "git"
          ? { "kustomize.toolkit.fluxcd.io/name": "harness" }
          : source === "identity"
            ? { [IDENTITY_UID_LABEL]: `identity-${identity}` }
            : {},
      spec: {
        subject: { selector: { case: "identity", value: { uid: subjectUid } } },
        policySetRefs: refs,
        ...(expires ? { expiresAt: timestampFromDate(new Date(expires)) } : {}),
      },
      status: {
        conditions: [
          {
            type: "KubernetesReady",
            status: "True",
            reason: "Valid",
            message: "spec accepted",
            observedGeneration: 1n,
          },
        ],
      },
    })
  )
  .concat(BINDINGS.map((binding) => clone(PolicyBindingSchema, binding)));

/** The WorkloadCredentials acting as an identity, which the page cannot see but the Policy Service refuses on. */
const identityCredentials = [
  { credential: "agentplane-visual/standing-agent", identity: "credential-referenced-identity" },
];

/** Adds an Identity that no binding names, so a screen can show its name. */
export function addIdentity(name: string): Identity {
  const identity = identityFixture(name, `Identity ${name}`);
  identities = [...identities, identity];
  return identity;
}

/**
 * The Policy Service's DeleteIdentity: its Flux, unowned-binding and credential refusals, then garbage collection.
 * `validateOnly` runs the same refusals and deletes nothing.
 */
export function deleteIdentity(uid: string, validateOnly: boolean): Record<string, never> {
  const identity = identities.find((item) => item.identity?.uid === uid);
  if (!identity?.identity) throw new ConnectError("Identity not found", Code.NotFound);
  const name = identity.identity.name;
  if ("kustomize.toolkit.fluxcd.io/name" in identity.labels)
    throw new ConnectError("Identity is managed by Flux", Code.FailedPrecondition);
  const owned = (binding: PolicyBinding): boolean => !!uid && binding.labels[IDENTITY_UID_LABEL] === uid;
  const referencing = identityBindings.filter(
    (binding) => bindingSubjectIdentityUid(binding) === uid && !owned(binding)
  );
  const credentials = identityCredentials.filter((item) => item.identity === name);
  if (referencing.length || credentials.length)
    throw new ConnectError(
      "Identity is named by PolicyBindings it does not own or WorkloadCredentials",
      Code.FailedPrecondition,
      undefined,
      [
        {
          desc: PreconditionFailureSchema,
          value: {
            violations: [
              ...referencing.map((binding) => ({
                type: "PolicyBinding",
                subject: binding.identity?.name,
                description: "names this Identity and is not owned by it",
              })),
              ...credentials.map(({ credential }) => ({
                type: "WorkloadCredential",
                subject: credential,
                description: "acts as this Identity",
              })),
            ],
          },
        },
      ]
    );
  if (validateOnly) return {};
  identities = identities.filter((item) => item !== identity);
  identityBindings = identityBindings.filter((binding) => !owned(binding));
  return {};
}
