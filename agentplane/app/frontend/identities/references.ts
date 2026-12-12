import type { Identity, PolicyBinding } from "../../../policy/v1/policy_service_pb";
import type { EnvironmentDescriptor } from "../../../environments/v1/environment_service_pb";
import type { EnvironmentTarget } from "../../../proto/identity_pb";
import type { Session } from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { IDENTITY_UID_LABEL } from "../policy/metadata";

/**
 * The bindings naming an identity, split by what a delete does to them. An identity's own bindings
 * (identity-uid label matching its UID) are deleted with it. Any other binding names its subject
 * by name only, so it would grant a later identity of the same name: it references the identity,
 * and the Policy Controller refuses the delete while one does.
 */
export interface IdentityBindings {
  own: PolicyBinding[];
  referencing: PolicyBinding[];
}

export function identityBindings(identity: Identity, bindings: readonly PolicyBinding[]): IdentityBindings {
  const name = identity.identity?.name;
  const uid = identity.identity?.uid;
  const naming = bindings.filter((binding) => binding.spec?.subject?.identity?.name === name);
  const owned = (binding: PolicyBinding): boolean => !!uid && binding.labels[IDENTITY_UID_LABEL] === uid;
  return {
    own: naming.filter(owned),
    referencing: naming.filter((binding) => !owned(binding)),
  };
}

/** References the Sandbox delete will leave behind. The selected Sandbox itself is going away. */
export function remainingIdentityReferences(
  identity: Identity,
  bindings: readonly PolicyBinding[],
  sandboxes: readonly EnvironmentDescriptor[],
  sessions: readonly Session[],
  deleting: EnvironmentTarget | null
): string[] {
  const { name, uid } = identity.identity ?? {};
  if (!name || !uid) return ["an incomplete Identity reference"];
  const references = identityBindings(identity, bindings).referencing.map(
    (binding) => `PolicyBinding ${binding.identity?.name ?? "(unnamed)"}`
  );
  for (const sandbox of sandboxes) {
    if (sandbox.identityUid ? sandbox.identityUid !== uid : sandbox.identityName !== name) continue;
    const target = sandbox.target;
    if (!target?.namespace || !target.name || !target.uid) {
      references.push("A Sandbox with an incomplete identity");
    } else if (
      !deleting ||
      target.namespace !== deleting.namespace ||
      target.name !== deleting.name ||
      target.uid !== deleting.uid
    ) {
      references.push(
        `Sandbox ${target.namespace}/${target.name}${sandbox.identityUid ? "" : " (unknown Identity UID)"}`
      );
    }
  }
  // Dispatcher retains Sessions independently of Sandbox deletion. Even a Session placed on the
  // selected Sandbox remains a reference, so a cleanup choice is withheld until it is retired.
  for (const session of sessions) {
    if (session.identity?.uid === uid) {
      references.push(`Session ${session.sessionId}`);
    } else if (!session.identity?.uid && session.identity?.name === name) {
      references.push(`Session ${session.sessionId} (unknown Identity UID)`);
    }
  }
  return references;
}
