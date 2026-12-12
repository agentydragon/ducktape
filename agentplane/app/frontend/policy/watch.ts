import { fromJson } from "@bufbuild/protobuf";
import { useMemo } from "react";

import {
  WatchIdentitiesResponseSchema,
  WatchPolicyBindingsResponseSchema,
  WatchPolicySetsResponseSchema,
  type Identity,
  type IdentityChunk,
  type PolicyBinding,
  type PolicyBindingChunk,
  type PolicyResourceIdentity,
  type PolicySet,
  type PolicySetChunk,
  type WatchPolicyBindingsRequest,
} from "../../../policy/v1/policy_service_pb";
import {
  useWatchCollection,
  type CollectionConfig,
  type CollectionFrame,
  type CollectionWatchHandlers,
} from "../transport/watch_collection";
import { type StreamConnection } from "../transport/stream_reader";
import { followWatch } from "../transport/watch_stream";

/** The two independently owned resource collections shown together by the policy UI. */
export type PolicyResources = { bindings: PolicyBinding[]; sets: PolicySet[] };

/** Which bindings to watch: the generated request's selector, never its unset case. */
export type BindingSelector = Exclude<WatchPolicyBindingsRequest["selector"], { case: undefined }>;

/** The binding watch's query parameters, as gRPC-Gateway reads the request's selector. */
function selectorQuery(selector: BindingSelector): URLSearchParams {
  switch (selector.case) {
    case "subject":
      return new URLSearchParams({
        "subject.namespace": selector.value.namespace,
        "subject.name": selector.value.name,
      });
    case "identityUid":
      return new URLSearchParams({ identityUid: selector.value });
    case "everyIdentity":
      return new URLSearchParams({ everyIdentity: "true" });
    case "everyBinding":
      return new URLSearchParams({ everyBinding: "true" });
  }
}

const BASE = "/upstream/policy/v1";

function policyCollectionConfig<T extends { identity?: PolicyResourceIdentity }>(
  kind: string
): CollectionConfig<T, PolicyResourceIdentity> {
  return {
    kind,
    key: (item) => (item.identity?.uid ? item.identity.name : undefined),
    removal: {
      key: (identity) => (identity.uid ? identity.name : undefined),
      matches: (held, identity) => held.identity?.uid === identity.uid,
    },
  };
}

const POLICY_BINDINGS_CONFIG = policyCollectionConfig<PolicyBinding>("PolicyBinding");
const POLICY_SETS_CONFIG = policyCollectionConfig<PolicySet>("PolicySet");
const IDENTITIES_CONFIG = policyCollectionConfig<Identity>("Identity");

type BindingFrame = CollectionFrame<PolicyBinding, PolicyBindingChunk, PolicyResourceIdentity>;
type PolicySetFrame = CollectionFrame<PolicySet, PolicySetChunk, PolicyResourceIdentity>;
type IdentityFrame = CollectionFrame<Identity, IdentityChunk, PolicyResourceIdentity>;

const bindingItems = (chunk: PolicyBindingChunk): readonly PolicyBinding[] => chunk.bindings;
const policySetItems = (chunk: PolicySetChunk): readonly PolicySet[] => chunk.policySets;
const identityItems = (chunk: IdentityChunk): readonly Identity[] => chunk.identities;

function followPolicyBindings(query: string, handlers: CollectionWatchHandlers<BindingFrame>): () => void {
  return followWatch(`${BASE}/policy-bindings:watch?${query}&includeEgressDiagnostics=true`, {
    onOpen: handlers.onOpen,
    onConnection: handlers.onConnection,
    onFrame: (json) => handlers.onFrame(fromJson(WatchPolicyBindingsResponseSchema, json).frame),
  });
}

function followPolicySets(handlers: CollectionWatchHandlers<PolicySetFrame>): () => void {
  return followWatch(`${BASE}/policy-sets:watch`, {
    onOpen: handlers.onOpen,
    onConnection: handlers.onConnection,
    onFrame: (json) => handlers.onFrame(fromJson(WatchPolicySetsResponseSchema, json).frame),
  });
}

function followIdentities(handlers: CollectionWatchHandlers<IdentityFrame>): () => void {
  return followWatch(`${BASE}/identities:watch`, {
    onOpen: handlers.onOpen,
    onConnection: handlers.onConnection,
    onFrame: (json) => handlers.onFrame(fromJson(WatchIdentitiesResponseSchema, json).frame),
  });
}

function connectionError(kind: string, phase: StreamConnection): string | null {
  return phase.phase === "reconnecting" ? (phase.lastError ?? `${kind} watch disconnected`) : null;
}

export function usePolicyResources(
  selector: BindingSelector | undefined,
  fence: string | undefined
): { resources: PolicyResources | null; error: string | null } {
  const query = selector ? selectorQuery(selector).toString() : null;
  const key = query === null ? null : `${query}\0${fence ?? ""}`;
  const bindingFollow = useMemo(
    () =>
      query === null
        ? null
        : (handlers: CollectionWatchHandlers<BindingFrame>) => followPolicyBindings(query, handlers),
    [query]
  );
  const setsFollow = useMemo(
    () => (query === null ? null : (handlers: CollectionWatchHandlers<PolicySetFrame>) => followPolicySets(handlers)),
    [query]
  );
  const bindings = useWatchCollection(POLICY_BINDINGS_CONFIG, bindingFollow, bindingItems, true, key);
  const sets = useWatchCollection(POLICY_SETS_CONFIG, setsFollow, policySetItems, true, key);
  return {
    resources: key !== null && bindings.items && sets.items ? { bindings: bindings.items, sets: sets.items } : null,
    error: connectionError("Policy", bindings.connection) ?? connectionError("Policy", sets.connection),
  };
}

/** Every Identity in the policy namespace, once the watch's snapshot completed. */
export function useIdentities(): { identities: Identity[] | null; error: string | null } {
  const follow = useMemo(() => (handlers: CollectionWatchHandlers<IdentityFrame>) => followIdentities(handlers), []);
  const identities = useWatchCollection(IDENTITIES_CONFIG, follow, identityItems, true);
  return { identities: identities.items, error: connectionError("Identity", identities.connection) };
}
