import { Alert, Stack, Text } from "@mantine/core";
import { useQuery } from "@tanstack/react-query";
import { BackButton } from "../ui/back_button";
import { type JSX, useEffect, useState } from "react";
import { useLocation, useNavigate } from "react-router";

import { actionGroupsQuery, actionRequestQuery, PendingActionCard } from "./requests";
import { PageTitleBar, TopbarTitle } from "../shell/topbar";
import { displayableError } from "../transport/client";
import { streamRegistry } from "../transport/stream_status";
import { Placeholder } from "../ui/placeholder";
import { ActionHistoryCard } from "./history";
import { ActionState } from "../../action_service/api/action_service_pb";
import { ExecutorKind } from "../../action_service/api/executor_kind_pb";
import { actionIdentity } from "./presentation";

type InAppReturnTo = string | { pathname: string; search?: string; hash?: string };

function inAppReturnTo(value: unknown): InAppReturnTo | null {
  if (typeof value === "string") {
    return value.startsWith("/") && !value.startsWith("//") ? value : null;
  }
  if (typeof value !== "object" || value === null || !("pathname" in value)) return null;
  const location = value as { pathname?: unknown; search?: unknown; hash?: unknown };
  if (
    typeof location.pathname !== "string" ||
    !location.pathname.startsWith("/") ||
    location.pathname.startsWith("//")
  ) {
    return null;
  }
  return {
    pathname: location.pathname,
    ...(typeof location.search === "string" ? { search: location.search } : {}),
    ...(typeof location.hash === "string" ? { hash: location.hash } : {}),
  };
}

/** Full review page for one pending request or its durable terminal receipt. */
export function ActionRequestDetail({
  requestId,
  onDone,
}: {
  requestId: string;
  /** A docked pane closes itself, after Back and after a decision, instead of navigating the route. */
  onDone?: () => void;
}): JSX.Element {
  const navigate = useNavigate();
  const location = useLocation();
  const detail = useQuery(actionRequestQuery(requestId));
  const [returnAfterDecision, setReturnAfterDecision] = useState<{ requestId: string; version: bigint } | null>(null);
  const historyState = location.state as { returnTo?: unknown } | null;
  const returnTo = inAppReturnTo(historyState?.returnTo);
  const request = detail.data;
  const detailActionGroup = request === undefined ? undefined : actionIdentity(request).group;
  const groups = useQuery({
    ...actionGroupsQuery(),
    enabled: request !== undefined && request.state !== ActionState.DECISION_PENDING,
  });
  const executorKind = groups.data?.find((group) => group.key === detailActionGroup)?.executorKind;
  const stalePendingRequest = request?.state === ActionState.DECISION_PENDING && detail.isStale;
  // A refetch keeps a decided request on screen; only a first read, or a pending request whose decision buttons
  // could be stale, waits for it.
  const loading = detail.isFetching && (request === undefined || stalePendingRequest);
  const [waiting, setWaiting] = useState(() => ({ requestId, since: streamRegistry.now() }));
  if (waiting.requestId !== requestId) setWaiting({ requestId, since: streamRegistry.now() });
  const error = detail.error === null ? null : displayableError(detail.error);

  useEffect(() => {
    if (returnAfterDecision === null || (returnTo === null && onDone === undefined)) return;
    if (
      request === undefined ||
      request.id !== returnAfterDecision.requestId ||
      request.state === ActionState.DECISION_PENDING ||
      request.version <= returnAfterDecision.version
    ) {
      return;
    }
    if (onDone !== undefined) onDone();
    else if (returnTo !== null) void navigate(returnTo, { replace: true });
  }, [request, navigate, onDone, returnAfterDecision, returnTo]);

  function goBack(): void {
    if (onDone !== undefined) {
      onDone();
    } else if (returnTo !== null) {
      void navigate(-1);
    } else {
      void navigate("/actions", { replace: true });
    }
  }

  return (
    <Stack>
      <TopbarTitle>
        <PageTitleBar
          parent={
            <BackButton
              label={
                onDone !== undefined
                  ? "Back to the workspace"
                  : returnTo !== null
                    ? "Back to the previous page"
                    : "Back to Actions"
              }
              onClick={goBack}
            />
          }
          name="Action details"
        />
      </TopbarTitle>
      {error !== null && (
        <Alert color="red" title="Could not load this action">
          {error}
        </Alert>
      )}
      {loading && <Placeholder waitingFor="Action Service" since={waiting.since} shape="lines" count={4} />}
      {!loading && !stalePendingRequest && error === null && request === undefined && (
        <Text c="dimmed">This action is no longer available.</Text>
      )}
      {!loading && !stalePendingRequest && error === null && request?.state === ActionState.DECISION_PENDING && (
        <PendingActionCard
          request={request}
          onDecisionStarted={() => setReturnAfterDecision({ requestId: request.id, version: request.version })}
        />
      )}
      {!loading && error === null && request !== undefined && request.state !== ActionState.DECISION_PENDING && (
        <ActionHistoryCard request={request} mcp={executorKind === ExecutorKind.MCP} />
      )}
    </Stack>
  );
}
