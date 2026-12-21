import { useMemo } from "react";

import {
  PolicyService,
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
import { binaryClient, followConnect } from "../transport/connect";

/** The two independently owned resource collections shown together by the policy UI. */
export type PolicyResources = { bindings: PolicyBinding[]; sets: PolicySet[] };

/** Which bindings to watch: the generated request's selector, only Identity or catalog queries. */
export type BindingSelector = Exclude<WatchPolicyBindingsRequest["selector"], { case: undefined | "subject" }>;

const policy = binaryClient(PolicyService, "/upstream/policy");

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

function followPolicyBindings(selector: BindingSelector, handlers: CollectionWatchHandlers<BindingFrame>): () => void {
  return followConnect((options) => policy.watchPolicyBindings({ selector, includeEgressDiagnostics: true }, options), {
    onOpen: handlers.onOpen,
    onConnection: handlers.onConnection,
    onFrame: (response) => handlers.onFrame(response.frame),
  });
}

function followPolicySets(handlers: CollectionWatchHandlers<PolicySetFrame>): () => void {
  return followConnect((options) => policy.watchPolicySets({}, options), {
    onOpen: handlers.onOpen,
    onConnection: handlers.onConnection,
    onFrame: (response) => handlers.onFrame(response.frame),
  });
}

function followIdentities(handlers: CollectionWatchHandlers<IdentityFrame>): () => void {
  return followConnect((options) => policy.watchIdentities({}, options), {
    onOpen: handlers.onOpen,
    onConnection: handlers.onConnection,
    onFrame: (response) => handlers.onFrame(response.frame),
  });
}

function connectionError(kind: string, phase: StreamConnection): string | null {
  return phase.phase === "reconnecting" ? (phase.lastError ?? `${kind} watch disconnected`) : null;
}

export function usePolicyResources(
  selected: BindingSelector | undefined,
  fence: string | undefined
): { resources: PolicyResources | null; error: string | null } {
  const selectorCase = selected?.case;
  const selectorValue = selected?.value;
  const selector = useMemo((): BindingSelector | undefined => {
    switch (selectorCase) {
      case "identityUid":
        return { case: selectorCase, value: String(selectorValue) };
      case "everyIdentity":
        return { case: selectorCase, value: Boolean(selectorValue) };
      case "everyBinding":
        return { case: selectorCase, value: Boolean(selectorValue) };
      default:
        return undefined;
    }
  }, [selectorCase, selectorValue]);
  const key = selector === undefined ? null : `${selector.case}\0${selector.value}\0${fence ?? ""}`;
  const bindingFollow = useMemo(
    () =>
      selector === undefined
        ? null
        : (handlers: CollectionWatchHandlers<BindingFrame>) => followPolicyBindings(selector, handlers),
    [selector]
  );
  const setsFollow = useMemo(
    () =>
      selector === undefined ? null : (handlers: CollectionWatchHandlers<PolicySetFrame>) => followPolicySets(handlers),
    [selector]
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
