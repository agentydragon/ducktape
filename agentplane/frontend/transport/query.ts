import {
  hashKey,
  type MutationKey,
  type MutationStatus,
  QueryClient,
  useIsMutating,
  useMutationState,
} from "@tanstack/react-query";
import { useCallback, useMemo } from "react";

import { changeViews } from "./change_views";
import { displayableError } from "./client";

export function createAppQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: Infinity,
        gcTime: Infinity,
        retry: false,
        refetchOnWindowFocus: false,
        refetchOnReconnect: false,
        networkMode: "always",
        structuralSharing: false,
      },
      // The default ("online") holds a change while the browser reports itself offline; send it and show its failure.
      mutations: { networkMode: "always" },
    },
  });
}

/** `useMutation` key, scope and label for one kind of change to one item: an item's changes run in order, and changes
 * to different items run at once. Read them back with `useMutationProgress`, by the whole key or by `[resource, id]`.
 * `label` names the operation and the item as the reader knows them ("Suspend environment-a"). */
export function itemMutation(
  resource: string,
  id: string,
  operation: string,
  label: string
): { mutationKey: [string, string, string]; scope: { id: string }; meta: { label: string } } {
  return { mutationKey: [resource, id, operation], scope: { id: `${resource}/${id}` }, meta: { label } };
}

/** The changes under `mutationKey` (a key prefix), from the app's mutation cache: whether any is in flight, and the
 * latest one's status and failure. Every view of an item reads the same, whichever view started the change.
 * `shownBy` is a ref for the element that shows them: while it is on screen, the topbar leaves them out. */
export function useMutationProgress(mutationKey: MutationKey): {
  pending: boolean;
  status: MutationStatus;
  error: string | null;
  shownBy: (element: Element | null) => (() => void) | undefined;
} {
  const pending = useIsMutating({ mutationKey }) > 0;
  const latest = useMutationState({ filters: { mutationKey }, select: (mutation) => mutation.state }).at(-1);
  // `mutationKey` is a new array each render; one per key keeps the ref from registering again on every render.
  const hash = hashKey(mutationKey);
  const key = useMemo(() => JSON.parse(hash) as MutationKey, [hash]);
  const shownBy = useCallback(
    (element: Element | null) => (element ? changeViews.show(element, key) : undefined),
    [key]
  );
  return {
    pending,
    status: latest?.status ?? "idle",
    error: latest?.status === "error" ? displayableError(latest.error) : null,
    shownBy,
  };
}
