import { fromJson, type JsonValue } from "@bufbuild/protobuf";
import {
  CreateIdentityResponseSchema,
  GrantIdentityPolicyBindingResponseSchema,
  type Identity,
} from "../../../policy/v1/policy_service_pb";
import { displayableError, fetchJson, fetchText, HttpError } from "../transport/client";

const PRECONDITION_FAILURE = "type.googleapis.com/google.rpc.PreconditionFailure";

/** The kinds of object whose reference to an identity blocks its delete. */
const REFERENCE_KINDS = ["PolicyBinding", "WorkloadCredential"] as const;

/** An object naming an identity: a PolicyBinding by name, a WorkloadCredential as `namespace/name`. */
export interface Reference {
  kind: (typeof REFERENCE_KINDS)[number];
  name: string;
}

/** Why the Policy Controller refused, or why the request failed. */
export type DeleteRefusal = { case: "referenced"; references: Reference[] } | { case: "failed"; error: string };

/** How a delete ended: done, refused for what still names the identity, or failed. */
export type DeleteOutcome = { case: "deleted" } | DeleteRefusal;

/** What a dry-run delete found: the Policy Controller would accept, or why not. */
export type DeleteCheck = { case: "allowed" } | DeleteRefusal;

function isReferenceKind(type: unknown): type is Reference["kind"] {
  return REFERENCE_KINDS.some((kind) => kind === type);
}

/** The references a gRPC-Gateway error body's `PreconditionFailure` names, if it carries one. */
function references(body: unknown): Reference[] | null {
  if (typeof body !== "object" || body === null || !("details" in body) || !Array.isArray(body.details)) return null;
  const failure: unknown = body.details.find(
    (detail: unknown) =>
      typeof detail === "object" && detail !== null && "@type" in detail && detail["@type"] === PRECONDITION_FAILURE
  );
  if (
    typeof failure !== "object" ||
    failure === null ||
    !("violations" in failure) ||
    !Array.isArray(failure.violations)
  )
    return null;
  return failure.violations.flatMap((violation: unknown): Reference[] =>
    typeof violation === "object" &&
    violation !== null &&
    "type" in violation &&
    isReferenceKind(violation.type) &&
    "subject" in violation &&
    typeof violation.subject === "string"
      ? [{ kind: violation.type, name: violation.subject }]
      : []
  );
}

/** Sends DeleteIdentity for exactly this incarnation; null when the Policy Controller accepted. */
async function requestIdentityDelete(identity: Identity, validateOnly: boolean): Promise<DeleteRefusal | null> {
  const { namespace, name, uid } = identity.identity ?? {};
  if (!namespace || !name || !uid) return { case: "failed", error: "Identity has no namespace, name and UID" };
  const query = new URLSearchParams({ uid });
  if (validateOnly) query.set("validateOnly", "true");
  try {
    await fetchText(
      `/upstream/policy/v1/identities/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}?${query}`,
      { method: "DELETE" }
    );
  } catch (error) {
    if (!(error instanceof HttpError)) return { case: "failed", error: displayableError(error) };
    const named = references(error.body);
    if (named?.length) return { case: "referenced", references: named };
    const body = error.body;
    const message = typeof body === "object" && body !== null && "message" in body ? body.message : null;
    return { case: "failed", error: typeof message === "string" ? message : error.message };
  }
  return null;
}

/** Deletes exactly this incarnation; the Policy Controller rechecks Flux ownership and references. */
export async function deleteIdentity(identity: Identity): Promise<DeleteOutcome> {
  return (await requestIdentityDelete(identity, false)) ?? { case: "deleted" };
}

/** Runs the Policy Controller's delete checks for this incarnation without deleting it. */
export async function checkIdentityDelete(identity: Identity): Promise<DeleteCheck> {
  return (await requestIdentityDelete(identity, true)) ?? { case: "allowed" };
}

function policyPost(body: Record<string, JsonValue>): RequestInit {
  return { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) };
}

/** Creates an Identity in the policy namespace; its creator deletes it. */
export async function createIdentity(name: string, description: string): Promise<Identity> {
  const response = fromJson(
    CreateIdentityResponseSchema,
    await fetchJson("/upstream/policy/v1/identities", policyPost({ name, description }))
  );
  if (!response.identity?.identity?.uid || response.identity.identity.name !== name)
    throw new Error("PolicyService returned an invalid created Identity");
  return response.identity;
}

/** Binds PolicySets to exactly this Identity incarnation, in a binding the Identity owns. */
export async function grantIdentityPolicyBinding(
  identity: Identity,
  policySets: string[],
  expiresAt?: string
): Promise<void> {
  const { name, uid } = identity.identity ?? {};
  if (!name || !uid) throw new Error("Identity has no name and UID");
  fromJson(
    GrantIdentityPolicyBindingResponseSchema,
    await fetchJson(
      `/upstream/policy/v1/identities/${encodeURIComponent(name)}/policy-bindings`,
      policyPost({ identityUid: uid, policySets, ...(expiresAt ? { expiresAt } : {}) })
    )
  );
}
