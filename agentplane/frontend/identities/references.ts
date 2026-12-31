import type { Identity, PolicyBinding } from "../../policy/api/policy_service_pb";
import type { EnvironmentDescriptor } from "../../controlplane/environments/api/environment_service_pb";
import type { Session } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { bindingSubjectIdentityUid, IDENTITY_UID_LABEL } from "../policy/metadata";

/**
 * The bindings naming an identity, split by what a delete does to them. An identity's own bindings
 * (identity-uid label matching its UID) are deleted with it. Their typed subject UID keeps a later
 * Identity with the same name from inheriting the reference.
 */
export interface IdentityBindings {
  own: PolicyBinding[];
  referencing: PolicyBinding[];
}

export function identityBindings(identity: Identity, bindings: readonly PolicyBinding[]): IdentityBindings {
  const uid = identity.identity?.uid;
  const naming = bindings.filter((binding) => !!uid && bindingSubjectIdentityUid(binding) === uid);
  const owned = (binding: PolicyBinding): boolean => !!uid && binding.labels[IDENTITY_UID_LABEL] === uid;
  return {
    own: naming.filter(owned),
    referencing: naming.filter((binding) => !owned(binding)),
  };
}

export type IdentityReference =
  | { kind: "binding"; name: string }
  | { kind: "environment"; uid: string; name: string }
  | { kind: "session"; id: string; unknownIdentity: boolean }
  | { kind: "incomplete"; description: string };

/** References the Environment delete will leave behind. The selected Environment itself is going away. */
export function remainingIdentityReferences(
  identity: Identity,
  bindings: readonly PolicyBinding[],
  environments: readonly EnvironmentDescriptor[],
  sessions: readonly Session[],
  deleting: Pick<EnvironmentDescriptor, "uid"> | null
): IdentityReference[] {
  const { name, uid } = identity.identity ?? {};
  if (!name || !uid) return [{ kind: "incomplete", description: "an incomplete Identity reference" }];
  const references = identityBindings(identity, bindings).referencing.map<IdentityReference>((binding) => ({
    kind: "binding",
    name: binding.identity?.name ?? "(unnamed)",
  }));
  for (const environment of environments) {
    if (environment.identityUid !== uid) continue;
    if (!environment.name || !environment.uid) {
      references.push({ kind: "incomplete", description: "an Environment with an incomplete identity" });
    } else if (!deleting || environment.uid !== deleting.uid) {
      references.push({ kind: "environment", uid: environment.uid, name: environment.name });
    }
  }
  // Dispatcher retains Sessions independently of Environment deletion. Even a Session placed on the
  // selected Environment remains a reference, so a cleanup choice is withheld until it is retired.
  for (const session of sessions) {
    if (session.identity?.uid === uid) {
      references.push({ kind: "session", id: session.sessionId, unknownIdentity: false });
    } else if (!session.identity?.uid && session.identity?.name === name) {
      references.push({ kind: "session", id: session.sessionId, unknownIdentity: true });
    }
  }
  return references;
}
