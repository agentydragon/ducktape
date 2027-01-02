import { policy } from "../transport/policy_client";
import { useMemo } from "react";

import {
  type Identity,
  type PolicyBinding,
  type PolicyResourceIdentity,
  type PolicySet,
  type WatchPolicyBindingsRequest,
} from "../../policy/api/policy_service_pb";
import {
  useWatchCollection,
  type CollectionConfig,
  type CollectionFrame,
  type CollectionWatchHandlers,
} from "../transport/watch_collection";
import { followConnect } from "../transport/connect";
import { type StreamStatus, useOptionalStreamStatus, useStreamStatus } from "../transport/stream_status";

/** The two independently owned resource collections shown together by the policy UI. */
export type PolicyResources = { bindings: PolicyBinding[]; sets: PolicySet[] };

/** Which bindings to watch: the generated request's selector. */
export type BindingSelector = Exclude<WatchPolicyBindingsRequest["selector"], { case: undefined }>;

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

type BindingFrame = CollectionFrame<PolicyBinding, PolicyResourceIdentity>;
type PolicySetFrame = CollectionFrame<PolicySet, PolicyResourceIdentity>;
type IdentityFrame = CollectionFrame<Identity, PolicyResourceIdentity>;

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

/**
 * The policy resources naming `selected`, kept through a reconnect. `current` is whether both watches have caught up
 * since; `status` is the one to show waiting or stale content for, null while nothing is selected.
 * `setsOnly` follows definitions without opening a binding watch.
 */
export function usePolicyResources(
  selected: BindingSelector | "setsOnly" | undefined,
  fence: string | undefined
): { resources: PolicyResources | null; current: boolean; status: StreamStatus | null } {
  const setsOnly = selected === "setsOnly";
  const binding = setsOnly ? undefined : selected;
  const selectorCase = binding?.case;
  const selectorValue = binding?.value;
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
  const key = setsOnly
    ? `sets\0${fence ?? ""}`
    : selector === undefined
      ? null
      : `${selector.case}\0${selector.value}\0${fence ?? ""}`;
  const bindingFollow = useMemo(
    () =>
      selector === undefined
        ? null
        : (handlers: CollectionWatchHandlers<BindingFrame>) => followPolicyBindings(selector, handlers),
    [selector]
  );
  const sets = useWatchCollection(POLICY_SETS_CONFIG, key === null ? null : followPolicySets, false, key);
  const bindings = useWatchCollection(POLICY_BINDINGS_CONFIG, bindingFollow, false, key);
  const bindingStatus = useOptionalStreamStatus("Policy bindings", selector === undefined ? null : bindings.connection);
  const setStatus = useOptionalStreamStatus("Policy sets", key === null ? null : sets.connection);
  const bindingItems = setsOnly ? [] : bindings.items;
  return {
    resources: key !== null && bindingItems && sets.items ? { bindings: bindingItems, sets: sets.items } : null,
    current: key !== null && (setsOnly || bindings.current) && sets.current,
    status: setsOnly || (bindingItems && bindingStatus?.standing === "current") ? setStatus : bindingStatus,
  };
}

/** `useIdentities` only while `watching`: otherwise no watch, and no stream for the topbar to report. */
export function useIdentitiesWhile(watching: boolean): { identities: Identity[] | null; status: StreamStatus | null } {
  const follow = useMemo(
    () => (watching ? (handlers: CollectionWatchHandlers<IdentityFrame>) => followIdentities(handlers) : null),
    [watching]
  );
  const identities = useWatchCollection(IDENTITIES_CONFIG, follow);
  return {
    identities: identities.items,
    status: useOptionalStreamStatus("Identities", watching ? identities.connection : null),
  };
}

/** Every Identity in the policy namespace from the watch's last caught-up opening, kept through a reconnect. */
export function useIdentities(): { identities: Identity[] | null; current: boolean; status: StreamStatus } {
  const follow = useMemo(() => (handlers: CollectionWatchHandlers<IdentityFrame>) => followIdentities(handlers), []);
  const identities = useWatchCollection(IDENTITIES_CONFIG, follow);
  return {
    identities: identities.items,
    current: identities.current,
    status: useStreamStatus("Identities", identities.connection),
  };
}
