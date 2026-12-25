import {
  type MutationKey,
  type MutationStatus,
  QueryClient,
  useIsMutating,
  useMutationState,
} from "@tanstack/react-query";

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

/** `useMutation` key and scope for one kind of change to one item: an item's changes run in order, and changes to
 * different items run at once. Read them back with `useMutationProgress`, by the whole key or by `[resource, id]`. */
export function itemMutation(
  resource: string,
  id: string,
  operation: string
): { mutationKey: [string, string, string]; scope: { id: string } } {
  return { mutationKey: [resource, id, operation], scope: { id: `${resource}/${id}` } };
}

/** The changes under `mutationKey` (a key prefix), from the app's mutation cache: whether any is in flight, and the
 * latest one's status and failure. Every view of an item reads the same, whichever view started the change. */
export function useMutationProgress(mutationKey: MutationKey): {
  pending: boolean;
  status: MutationStatus;
  error: string | null;
} {
  const pending = useIsMutating({ mutationKey }) > 0;
  const latest = useMutationState({ filters: { mutationKey }, select: (mutation) => mutation.state }).at(-1);
  return {
    pending,
    status: latest?.status ?? "idle",
    error: latest?.status === "error" ? displayableError(latest.error) : null,
  };
}
