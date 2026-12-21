import { useMemo } from "react";

import { EgressAdmin, type CredentialSnapshot } from "../../../egress/api/admin/egress_admin_pb";
import type { Credential } from "../../../egress/api/rules/egress_rules_pb";
import {
  useWatchCollection,
  type CollectionConfig,
  type CollectionFrame,
  type CollectionWatchHandlers,
} from "../transport/watch_collection";
import { binaryClient, followConnect } from "../transport/connect";

const egress = binaryClient(EgressAdmin, "/upstream/egress");

type CredentialIdentity = Pick<Credential, "name" | "uid">;
type CredentialFrame = CollectionFrame<Credential, CredentialSnapshot, CredentialIdentity>;

const CREDENTIALS: CollectionConfig<Credential, CredentialIdentity> = {
  kind: "Credential",
  key: (identity) => (identity.uid ? identity.name : undefined),
  removal: {
    key: (identity) => (identity.uid ? identity.name : undefined),
    matches: (held, identity) => held.uid === identity.uid,
  },
};

function followCredentials(handlers: CollectionWatchHandlers<CredentialFrame>): () => void {
  return followConnect((options) => egress.watchCredentials({}, options), {
    ...handlers,
    onFrame: ({ frame }) => handlers.onFrame(frame),
  });
}

const credentialItems = (chunk: CredentialSnapshot): readonly Credential[] => chunk.credentials;

/** Public metadata is independent of the policy resources and may be unavailable. */
export function useCredentialMetadata(): ReadonlyMap<string, Credential> | null {
  const { items } = useWatchCollection(CREDENTIALS, followCredentials, credentialItems, true);
  return useMemo(
    () => (items === null ? null : new Map(items.map((credential) => [credential.name, credential] as const))),
    [items]
  );
}
