import { fromJson } from "@bufbuild/protobuf";
import { TimestampSchema } from "@bufbuild/protobuf/wkt";
import { ConnectError } from "@connectrpc/connect";
import { PolicyService, type Identity } from "../../../policy/v1/policy_service_pb";
import { PreconditionFailureSchema } from "../../../../google/rpc/error_details_pb";
import { binaryClient } from "../transport/connect";
import { displayableError } from "../transport/client";

/** The kinds of object whose reference to an identity blocks its delete. */
const REFERENCE_KINDS = ["PolicyBinding", "WorkloadCredential"] as const;
const policy = binaryClient(PolicyService, "/upstream/policy");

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

/** The references a Connect `PreconditionFailure` detail names, if it carries one. */
function references(error: ConnectError): Reference[] | null {
  const failure = error.findDetails(PreconditionFailureSchema)[0];
  if (failure === undefined) return null;
  return failure.violations.flatMap((violation): Reference[] =>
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
  const uid = identity.identity?.uid;
  if (!uid) return { case: "failed", error: "Identity has no UID" };
  try {
    await policy.deleteIdentity({ uid, validateOnly });
  } catch (error) {
    if (!(error instanceof ConnectError)) return { case: "failed", error: displayableError(error) };
    const named = references(error);
    if (named?.length) return { case: "referenced", references: named };
    return { case: "failed", error: error.rawMessage || error.message };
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

/** Creates an Identity in the policy namespace; its creator deletes it. */
export async function createIdentity(name: string, description: string): Promise<Identity> {
  const response = await policy.createIdentity({ name, description });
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
  const uid = identity.identity?.uid;
  if (!uid) throw new Error("Identity has no UID");
  await policy.grantIdentityPolicyBinding({
    identityUid: uid,
    policySets,
    expiresAt: expiresAt === undefined ? undefined : fromJson(TimestampSchema, expiresAt),
  });
}

/** Revokes an Identity-owned binding by exact UID. */
export async function revokeIdentityPolicyBinding(identityUid: string, bindingUid: string): Promise<void> {
  await policy.revokeIdentityPolicyBinding({ identityUid, bindingUid });
}

/** Revokes a binding owned by an exact Environment incarnation. */
export async function revokeSandboxPolicyBinding(environmentUid: string, bindingUid: string): Promise<void> {
  await policy.revokeSandboxPolicyBinding({ environmentUid, bindingUid });
}
