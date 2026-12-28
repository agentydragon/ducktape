import type { Identity, PolicyBinding } from "../../policy/api/policy_service_pb";
import type { EnvironmentDescriptor } from "../../controlplane/environments/api/environment_service_pb";
import type { Session } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { IDENTITY_UID_LABEL, unsupportedEnvironmentOwner } from "../policy/metadata";

/**
 * The bindings naming an identity, split by what a delete does to them. An identity's own bindings
 * (identity-uid label matching its UID) are deleted with it. The PolicyBinding response carries
 * its resolved subject Identity UID separately from the writable spec, so a later Identity with
 * the same name does not inherit its references.
 */
export interface IdentityBindings {
  own: PolicyBinding[];
  referencing: PolicyBinding[];
}

export function identityBindings(identity: Identity, bindings: readonly PolicyBinding[]): IdentityBindings {
  const uid = identity.identity?.uid;
  const naming = bindings.filter((binding) => !!uid && binding.subjectIdentityUid === uid);
  const owned = (binding: PolicyBinding): boolean =>
    !!uid && !unsupportedEnvironmentOwner(binding) && binding.labels[IDENTITY_UID_LABEL] === uid;
  return {
    own: naming.filter(owned),
    referencing: naming.filter((binding) => !owned(binding)),
  };
}

/** References the Environment delete will leave behind. The selected Environment itself is going away. */
export function remainingIdentityReferences(
  identity: Identity,
  bindings: readonly PolicyBinding[],
  sandboxes: readonly EnvironmentDescriptor[],
  sessions: readonly Session[],
  deleting: Pick<EnvironmentDescriptor, "uid"> | null
): string[] {
  const { name, uid } = identity.identity ?? {};
  if (!name || !uid) return ["an incomplete Identity reference"];
  const references = identityBindings(identity, bindings).referencing.map(
    (binding) => `PolicyBinding ${binding.identity?.name ?? "(unnamed)"}`
  );
  for (const sandbox of sandboxes) {
    if (sandbox.identityUid ? sandbox.identityUid !== uid : sandbox.identityName !== name) continue;
    if (!sandbox.name || !sandbox.uid) {
      references.push("An Environment with an incomplete identity");
    } else if (!deleting || sandbox.uid !== deleting.uid) {
      references.push(`Environment ${sandbox.name}${sandbox.identityUid ? "" : " (unknown Identity UID)"}`);
    }
  }
  // Dispatcher retains Sessions independently of Environment deletion. Even a Session placed on the
  // selected Environment remains a reference, so a cleanup choice is withheld until it is retired.
  for (const session of sessions) {
    if (session.identity?.uid === uid) {
      references.push(`Session ${session.sessionId}`);
    } else if (!session.identity?.uid && session.identity?.name === name) {
      references.push(`Session ${session.sessionId} (unknown Identity UID)`);
    }
  }
  return references;
}
