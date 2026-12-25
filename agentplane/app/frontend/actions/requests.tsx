import { Button, Group, Paper, Stack, Text, Title } from "@mantine/core";
import {
  queryOptions,
  type QueryClient,
  useIsMutating,
  useMutation,
  useMutationState,
  useQueryClient,
} from "@tanstack/react-query";
import { IconCheck, IconX } from "../ui/icons";
import {
  createContext,
  type JSX,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";

import { displayableError } from "../transport/client";
import { useOptionalStreamStatus } from "../transport/stream_status";
import {
  useWatchCollection,
  type CollectionConfig,
  type CollectionFrame,
  type CollectionWatchHandlers,
} from "../transport/watch_collection";
import { ActionCall } from "./call";
import {
  ActionState,
  Verdict,
  type ActionGroup,
  type ActionRequest,
} from "../../../action_service/api/contracts/action_service_pb";
import { timestampText } from "../transport/response_fields";
import { decideActionById, followActionRequests, getAction, listActionGroups } from "./client";
import { executionPrincipal } from "./presentation";

/** The held request unless `incoming` is newer: HTTP reads, decision answers and watch frames all write one. */
function pickNewerRequest(held: ActionRequest | undefined, incoming: ActionRequest): ActionRequest {
  return held !== undefined &&
    (held.version > incoming.version || (held.version === incoming.version && held.state === incoming.state))
    ? held
    : incoming;
}

export function actionRequestQuery(requestId: string): ReturnType<typeof queryOptions<ActionRequest>> {
  return queryOptions<ActionRequest>({
    queryKey: ["action-request", requestId],
    queryFn: () => getAction(requestId),
    structuralSharing: (held, incoming) =>
      pickNewerRequest(held as ActionRequest | undefined, incoming as ActionRequest),
  });
}

export function actionGroupsQuery(): ReturnType<typeof queryOptions<ActionGroup[]>> {
  return queryOptions<ActionGroup[]>({
    queryKey: ["action-groups"],
    queryFn: listActionGroups,
    staleTime: 0,
  });
}

export function stateLabel(state: ActionState): string {
  switch (state) {
    case ActionState.DECISION_PENDING:
      return "decision pending";
    case ActionState.ALLOWED:
      return "allowed";
    case ActionState.DENIED:
      return "denied";
    case ActionState.DISPATCHING:
      return "dispatching";
    case ActionState.RUNNING:
      return "running";
    case ActionState.SUCCEEDED:
      return "succeeded";
    case ActionState.FAILED:
      return "failed";
    case ActionState.CANCELLED:
      return "cancelled";
    case ActionState.EXECUTION_UNKNOWN:
      return "execution unknown";
    default:
      throw new Error(`Unknown Action state (${state}).`);
  }
}

/** Paired human decisions, shared by the Actions list, detail page, and compact card. */
export function ActionDecisionButtons({
  deciding,
  onDecide,
  size,
  title,
  approveDisabled = false,
}: {
  deciding: boolean;
  onDecide: (verdict: Verdict) => void;
  size: "xs" | "sm";
  title?: string;
  approveDisabled?: boolean;
}): JSX.Element {
  const iconSize = size === "sm" ? 15 : 13;
  return (
    <Group gap={6} wrap="nowrap">
      <Button
        className={size === "sm" ? "action-decision-button" : undefined}
        aria-label={title === undefined ? "Deny" : `Deny ${title}`}
        size={size}
        variant="light"
        color="red"
        leftSection={<IconX size={iconSize} aria-hidden="true" />}
        loading={deciding}
        onClick={() => onDecide(Verdict.DENY)}
      >
        Deny
      </Button>
      <Button
        className={size === "sm" ? "action-decision-button" : undefined}
        aria-label={title === undefined ? "Approve" : `Approve ${title}`}
        size={size}
        variant="filled"
        color="green"
        leftSection={<IconCheck size={iconSize} aria-hidden="true" />}
        loading={deciding}
        disabled={approveDisabled}
        onClick={() => onDecide(Verdict.ALLOW)}
      >
        Approve
      </Button>
    </Group>
  );
}

const PENDING: CollectionConfig<ActionRequest, ActionRequest> = {
  kind: "ActionRequest",
  key: (request) => request.id,
  // A request that left DECISION_PENDING arrives as an upsert of its new state, which removes what it supersedes.
  removal: { key: (request) => request.id, matches: (held, request) => request.version >= held.version },
  // A decision's HTTP answer and the watch both write a request; keep the newer.
  supersedes: (held, incoming) => incoming.version >= held.version,
};

function newestFirst(left: ActionRequest, right: ActionRequest): number {
  return Date.parse(timestampText(right.createdAt) ?? "") - Date.parse(timestampText(left.createdAt) ?? "");
}

/** Shared fetch plumbing for the pending and history views, over Action Service watches. */
export function useActionRequests(enabled = true): {
  requests: ActionRequest[];
  loading: boolean;
  /** Show a decision's answer before the watch delivers it. */
  applyDecision: (updated: ActionRequest) => void;
} {
  const queryClient: QueryClient = useQueryClient();

  const rememberRequests = useCallback(
    (rows: readonly ActionRequest[]): void => {
      for (const request of rows) {
        queryClient.setQueryData(actionRequestQuery(request.id).queryKey, (held) => pickNewerRequest(held, request));
      }
    },
    [queryClient]
  );

  const follow = useCallback(
    (handlers: CollectionWatchHandlers<CollectionFrame<ActionRequest, ActionRequest>>) =>
      followActionRequests({
        ...handlers,
        onFrame: ({ frame }) => {
          handlers.onFrame(
            frame.case === "upsert" && frame.value.state !== ActionState.DECISION_PENDING
              ? { case: "removed", value: frame.value }
              : frame
          );
          if (frame.case === "upsert") rememberRequests([frame.value]);
        },
      }),
    [rememberRequests]
  );
  const watch = useWatchCollection(PENDING, enabled ? follow : null);
  useOptionalStreamStatus("Actions", enabled ? watch.connection : null);
  const requests = useMemo(() => [...(watch.items ?? [])].sort(newestFirst), [watch.items]);

  // A pending request missing from a new snapshot was decided elsewhere: refetch its cached detail.
  const shown = useRef<readonly ActionRequest[]>([]);
  useEffect(() => {
    const ids = new Set(requests.map((request) => request.id));
    for (const previous of shown.current) {
      const queryKey = actionRequestQuery(previous.id).queryKey;
      if (
        previous.state === ActionState.DECISION_PENDING &&
        !ids.has(previous.id) &&
        queryClient.getQueryData(queryKey)?.state === ActionState.DECISION_PENDING
      ) {
        void queryClient.invalidateQueries({ queryKey, exact: true }, { cancelRefetch: false });
      }
    }
    shown.current = requests;
    rememberRequests(requests);
  }, [queryClient, rememberRequests, requests]);

  const { replace } = watch;
  const applyDecision = useCallback(
    (updated: ActionRequest): void => {
      replace(updated);
      rememberRequests([updated]);
    },
    [replace, rememberRequests]
  );

  return { requests, loading: watch.items === null, applyDecision };
}

export const ActionRequestsContext: ReturnType<typeof createContext<ReturnType<typeof useActionRequests> | null>> =
  createContext<ReturnType<typeof useActionRequests> | null>(null);

/** Own one live Action store for the whole app shell, including route transitions. */
export function ActionRequestsProvider({ children }: { children: ReactNode }): JSX.Element {
  const actions = useActionRequests();
  return <ActionRequestsContext.Provider value={actions}>{children}</ActionRequestsContext.Provider>;
}

/** One request's decision. Its progress and failure belong to that request alone and show in every view of it
 * (sidebar card, Actions list, detail page), however many other requests are being decided at the same time. */
export function useActionDecision(request: ActionRequest): {
  deciding: boolean;
  error: string | null;
  decide: (verdict: Verdict) => void;
} {
  const actions = useContext(ActionRequestsContext);
  if (actions === null) throw new Error("Action decisions require an ActionRequestsProvider.");
  const { applyDecision } = actions;
  const mutationKey = ["action-request", request.id, "decide"];
  const { mutate } = useMutation({
    mutationKey,
    // Two decisions on one request run in order; decisions on different requests run at once.
    scope: { id: `action-request/${request.id}` },
    mutationFn: ({ version, verdict }: { version: bigint; verdict: Verdict }) =>
      decideActionById(request.id, version, verdict),
    onSuccess: applyDecision,
  });
  const deciding = useIsMutating({ mutationKey }) > 0;
  const latest = useMutationState({ filters: { mutationKey }, select: (mutation) => mutation.state }).at(-1);
  return {
    deciding,
    error: latest?.status === "error" ? displayableError(latest.error) : null,
    decide: (verdict) => mutate({ version: request.version, verdict }),
  };
}

/** `ActionDecisionButtons` for `request`, with its own decision's progress, and its failure beneath them. */
export function RequestDecisionButtons({
  request,
  size,
  title,
}: {
  request: ActionRequest;
  size: "xs" | "sm";
  title?: string;
}): JSX.Element {
  const { deciding, error, decide } = useActionDecision(request);
  return (
    <Stack gap={4}>
      <ActionDecisionButtons size={size} title={title} deciding={deciding} onDecide={decide} />
      {error !== null && (
        <Text size="xs" c="red" role="alert" style={{ overflowWrap: "anywhere" }}>
          {error}
        </Text>
      )}
    </Stack>
  );
}

export function PendingActionCard({
  request,
  onDecisionStarted,
}: {
  request: ActionRequest;
  /** Called as a decision is sent, before its answer. */
  onDecisionStarted?: () => void;
}): JSX.Element {
  const [raw, setRaw] = useState(false);
  const principal = executionPrincipal(request);
  const { deciding, error, decide } = useActionDecision(request);
  return (
    <Paper withBorder p="md">
      <Stack gap="sm">
        {error !== null && (
          <Text c="red" role="alert" style={{ overflowWrap: "anywhere" }}>
            {error}
          </Text>
        )}
        <ActionCall
          request={request}
          headerActions={
            <ActionDecisionButtons
              size="sm"
              deciding={deciding}
              approveDisabled={principal?.canApprove === false}
              onDecide={(verdict) => {
                onDecisionStarted?.();
                decide(verdict);
              }}
            />
          }
          raw={raw}
          onRawChange={setRaw}
          prettyResult={false}
        />
      </Stack>
    </Paper>
  );
}

/** The primary, actionable view: ActionRequests still awaiting an operator decision. Decided and
 * terminal requests follow these in the unified Actions view. */
export function ActionRequests(): JSX.Element {
  const shared = useContext(ActionRequestsContext);
  const local = useActionRequests(shared === null);
  const actions = shared ?? local;
  const { requests, loading } = actions;
  const pending = requests.filter((request) => request.state === ActionState.DECISION_PENDING);

  return (
    <ActionRequestsContext.Provider value={actions}>
      <Stack>
        {loading && <Text role="status">Loading actions…</Text>}
        <Title order={3}>{loading ? "Pending" : `Pending (${pending.length})`}</Title>
        {!loading && pending.length === 0 && <Text c="dimmed">No requests are waiting for a decision.</Text>}
        {pending.map((request) => (
          <PendingActionCard key={request.id} request={request} />
        ))}
      </Stack>
    </ActionRequestsContext.Provider>
  );
}
