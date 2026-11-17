import { Alert, Badge, Button, Group, Stack, Text, Tooltip, UnstyledButton } from "@mantine/core";
import { IconArrowRight, IconChevronDown, IconChevronRight } from "../ui/icons";
import { type JSX, type ReactNode, Suspense, useContext, useEffect, useMemo, useRef, useState } from "react";
import { Link, useLocation } from "react-router";

import { JsonBlock } from "../ui/text_block";
import { ResizeHandle, usePaneSize } from "../../../util/frontend/resize_handle";
import { ACTION_RENDERERS, MissingActionRendering, useActionRendering } from "./rendering/dispatch";
import { ActionState, type ActionRequest } from "../../action_service/api/action_service_pb";
import { actionArguments, actionIdentity, executionPrincipal } from "./presentation";
import { SelectedPrincipal, UnrecordedExecutionPrincipal } from "./selected_principal";
import { ActionRequestsContext, RequestDecisionButtons } from "./requests";
import { LastSeen } from "../ui/last_seen";
import { Placeholder, SkeletonText, SuspensePlaceholder } from "../ui/placeholder";
import "./sidebar.css";

const MANUAL_CLOSE_KEY = "agentplane-actions-sidebar-manually-closed";
const COMPACT_CARD_GAP = 6;

function readManuallyClosedRequests(): Set<string> {
  try {
    if (typeof window === "undefined") return new Set();
    const stored = window.sessionStorage.getItem(MANUAL_CLOSE_KEY);
    const parsed: unknown = stored === null ? [] : JSON.parse(stored);
    return Array.isArray(parsed) && parsed.every((item) => typeof item === "string") ? new Set(parsed) : new Set();
  } catch {
    return new Set();
  }
}

function writeManuallyClosedRequests(requestIds: readonly string[]): void {
  try {
    if (typeof window === "undefined") return;
    if (requestIds.length > 0) window.sessionStorage.setItem(MANUAL_CLOSE_KEY, JSON.stringify(requestIds));
    else window.sessionStorage.removeItem(MANUAL_CLOSE_KEY);
  } catch {
    // The choice only affects whether the sidebar expands automatically; blocked storage is harmless.
  }
}

function usePendingRequests(): ActionRequest[] {
  const actions = useContext(ActionRequestsContext);
  return useMemo(
    () => actions?.requests.filter((request) => request.state === ActionState.DECISION_PENDING) ?? [],
    [actions?.requests]
  );
}

interface PendingActionListProps {
  pending: readonly ActionRequest[];
  onNavigate?: () => void;
  /** A docked workspace opens details in a pane of its own instead of navigating the route. */
  onOpenDetails?: (request: ActionRequest) => void;
}

/** One row per pending request: expandable preview where it adds something, decision buttons where eligible,
    details link. The rows wait for the Action renderers; if they did not load, a notice above the rows offers a
    reload. */
export function PendingActionList(props: PendingActionListProps): JSX.Element {
  return (
    <Suspense
      fallback={
        <SuspensePlaceholder
          waitingFor={ACTION_RENDERERS}
          shape="items"
          count={props.pending.length}
          gap={COMPACT_CARD_GAP}
          item={(width) => (
            <div className="agentplane-actions-sidebar-request">
              <div className="agentplane-actions-sidebar-request-heading">
                <div className="agentplane-actions-sidebar-summary">
                  <div className="agentplane-actions-sidebar-request-label">
                    <SkeletonText size="xs" width={width} />
                    <SkeletonText size="xs" width="80%" />
                  </div>
                </div>
              </div>
            </div>
          )}
        />
      }
    >
      <PendingActionRows {...props} />
    </Suspense>
  );
}

/** Without its renderer, a compact card has no decision buttons; the full card keeps them. */
function RenderersMissingNotice(): JSX.Element {
  return (
    <Alert color="yellow" p="xs" title="Decision buttons did not load">
      <Stack gap={4} align="flex-start">
        <Text size="xs">Reload to bring them back. A request&apos;s details page still has them.</Text>
        <Button size="compact-xs" variant="light" onClick={() => window.location.reload()}>
          Reload
        </Button>
      </Stack>
    </Alert>
  );
}

function PendingActionRows({ pending, onNavigate, onOpenDetails }: PendingActionListProps): JSX.Element | null {
  const rendering = useActionRendering();
  const actions = useContext(ActionRequestsContext);
  const location = useLocation();
  const [expandedId, setExpandedId] = useState<string | null>(null);
  if (actions === null) return null;
  return (
    <>
      {rendering instanceof MissingActionRendering && pending.length > 0 && <RenderersMissingNotice />}
      {pending.map((request) => {
        const action = actionIdentity(request);
        const args = actionArguments(request);
        const expands = rendering.actionCompactCardExpands(action, args);
        const expanded = expands && expandedId === request.id;
        // A card without an expanded version shows all it has at once.
        const unclamped = expanded || !expands;
        const principal = executionPrincipal(request);
        const canDecide =
          rendering.actionOffersCardDecisionButtons(action, args, request.executionProfile) &&
          principal?.canApprove !== false;
        const profileReviewRequired = request.executionProfile !== undefined && !canDecide;
        const actionLabel = rendering.renderActionLabel(action, args, request.id);
        const collapsedPreview = rendering.renderPaneCollapsed(action, args, request.id);
        const openedPreview = rendering.renderPaneOpened(action, args, request.id);
        const showRequestTitle = rendering.shouldRenderRequestTitle(action, args, request.title, actionLabel);
        const buttons = (
          <>
            {!principal && <UnrecordedExecutionPrincipal />}
            <RequestDecisionButtons request={request} size="xs" title={request.title} />
          </>
        );
        const decision = canDecide ? buttons : null;
        const detailsPath = `/actions/${encodeURIComponent(request.id)}`;
        const navigationState = {
          returnTo: {
            pathname: location.pathname,
            search: location.search,
            hash: location.hash,
          },
        };

        const summary = (
          <div className={`agentplane-actions-sidebar-request-label${unclamped ? " is-unclamped" : ""}`}>
            <div className="agentplane-actions-sidebar-name">
              {actionLabel === undefined ? `${action.group} / ${action.name}` : actionLabel}
            </div>
            {showRequestTitle && (
              <Text size="xs" lineClamp={unclamped ? undefined : 1} title={request.title}>
                {request.title}
              </Text>
            )}
            {request.description &&
              request.description.trim() !== request.title.trim() &&
              rendering.showPaneRequestDescription(action) && (
                <Text size="xs" c="dimmed" lineClamp={unclamped ? undefined : 1} title={request.description}>
                  {request.description}
                </Text>
              )}
            {!expanded && collapsedPreview !== null && collapsedPreview !== undefined && (
              <div className="agentplane-actions-sidebar-collapsed-preview">{collapsedPreview}</div>
            )}
            {!request.executionProfile && principal && <SelectedPrincipal principal={principal} />}
            {request.executionProfile && !profileReviewRequired && (
              <>
                <Text size="xs" style={{ overflowWrap: "anywhere" }}>
                  Execution profile · {request.executionProfile.id}
                </Text>
                {principal && <SelectedPrincipal principal={principal} showApprovalRequirement />}
              </>
            )}
            {!expanded && profileReviewRequired && (
              <Text size="xs" c="dimmed">
                Execution profile · {request.executionProfile?.id}. Review full details before deciding.
              </Text>
            )}
          </div>
        );

        const detailsLink = (className: string, content: ReactNode, label?: string): JSX.Element =>
          onOpenDetails === undefined ? (
            <Link
              className={className}
              to={detailsPath}
              state={navigationState}
              onClick={onNavigate}
              aria-label={label}
            >
              {content}
            </Link>
          ) : (
            <UnstyledButton className={className} onClick={() => onOpenDetails(request)} aria-label={label}>
              {content}
            </UnstyledButton>
          );

        return (
          <div className="agentplane-actions-sidebar-request" key={request.id}>
            <div className="agentplane-actions-sidebar-request-heading">
              <div className="agentplane-actions-sidebar-summary">
                {expands && (
                  <UnstyledButton
                    className="agentplane-actions-sidebar-expand"
                    aria-label={`${expanded ? "Collapse" : "Expand"} ${request.title}`}
                    aria-expanded={expanded}
                    onClick={() => setExpandedId(expanded ? null : request.id)}
                  >
                    {expanded ? <IconChevronDown /> : <IconChevronRight />}
                  </UnstyledButton>
                )}
                {summary}
              </div>
              <Tooltip label="View full details" withArrow>
                {detailsLink(
                  "agentplane-actions-sidebar-details",
                  <IconArrowRight aria-hidden="true" />,
                  `View details for ${request.title}`
                )}
              </Tooltip>
            </div>
            {!expanded &&
              (profileReviewRequired ? null : decision !== null ? (
                <div className="agentplane-actions-sidebar-decision">{decision}</div>
              ) : (
                rendering.renderLiveCardDecision(
                  action,
                  {
                    args,
                    requestId: request.id,
                    buttons: <div className="agentplane-actions-sidebar-decision">{buttons}</div>,
                    fallback: null,
                  },
                  false
                )
              ))}
            {expanded && (
              <Stack className="agentplane-actions-sidebar-preview" gap="xs" data-operation-density="compact">
                {openedPreview === undefined ? (
                  <>
                    <Text size="xs" c="dimmed">
                      Details shown as recorded data
                    </Text>
                    <JsonBlock value={args} clamp={false} />
                  </>
                ) : (
                  openedPreview
                )}
                {profileReviewRequired && (
                  <Text size="xs" c="dimmed">
                    Execution profile · {request.executionProfile?.id}. Review the selected profile and principal on the
                    full details page before deciding.
                  </Text>
                )}
                <Group justify="space-between" wrap="nowrap" gap="xs">
                  {profileReviewRequired ? (
                    <Text size="xs" c="dimmed">
                      Review the selected principal on the full details page.
                    </Text>
                  ) : (
                    (decision ??
                    rendering.renderLiveCardDecision(
                      action,
                      {
                        args,
                        requestId: request.id,
                        buttons,
                        fallback: (
                          <Text size="xs" c="dimmed">
                            Decisions require full review.
                          </Text>
                        ),
                      },
                      true
                    ))
                  )}
                  <Tooltip label="View full details" withArrow>
                    {detailsLink(
                      "agentplane-actions-sidebar-details",
                      <>
                        Details <IconArrowRight aria-hidden="true" />
                      </>
                    )}
                  </Tooltip>
                </Group>
              </Stack>
            )}
          </div>
        );
      })}
    </>
  );
}

/** The pending queue with its loading and empty states: the body of the sidebar section and
 * of a docked Actions pane. */
export function PendingActionsQueue({
  onNavigate,
  onOpenDetails,
}: {
  onNavigate?: () => void;
  onOpenDetails?: (request: ActionRequest) => void;
}): JSX.Element | null {
  const actions = useContext(ActionRequestsContext);
  const pending = usePendingRequests();
  if (actions === null) return null;
  return (
    <>
      {actions.stream &&
        (actions.loading ? (
          // The size of "No pending actions.": how many cards there are is unknown until the list arrives.
          <Placeholder
            waitingFor={actions.stream.name}
            since={actions.stream.connection.since}
            shape="lines"
            count={1}
            size="xs"
          />
        ) : (
          <LastSeen status={actions.stream}>
            <Stack gap={COMPACT_CARD_GAP}>
              {pending.length === 0 && (
                <Text size="xs" c="dimmed">
                  No pending actions.
                </Text>
              )}
              <PendingActionList pending={pending} onNavigate={onNavigate} onOpenDetails={onOpenDetails} />
            </Stack>
          </LastSeen>
        ))}
    </>
  );
}

/** Pending-only queue embedded below the thread list in the persistent navigation sidebar. */
export function ActionsSidebarSection({ onNavigate }: { onNavigate?: () => void }): JSX.Element | null {
  const actions = useContext(ActionRequestsContext);
  const [open, setOpen] = useState(false);
  const manuallyClosedRequests = useRef(readManuallyClosedRequests());
  const previousIds = useRef<ReadonlySet<string>>(new Set());
  const pending = usePendingRequests();
  const pendingIds = useMemo(() => pending.map((request) => request.id), [pending]);
  const actionLoading = actions?.loading ?? true;
  const pane = usePaneSize(
    "agentplane-actions-sidebar-height",
    336,
    144,
    Math.min(640, Math.max(144, Math.floor(window.innerHeight * 0.75)))
  );

  useEffect(() => {
    if (actionLoading) return;
    const currentIds = new Set(pendingIds);
    if (currentIds.size === 0) {
      // A new queue is a fresh reason to expand the panel. Clearing the queue also clears a prior
      // manual-close suppression, including across reloads in this tab.
      manuallyClosedRequests.current = new Set();
      writeManuallyClosedRequests([]);
      previousIds.current = currentIds;
      setOpen(false);
      return;
    }

    let autoOpenAllowed = manuallyClosedRequests.current.size === 0;
    if (!autoOpenAllowed) {
      const oldQueueStillPending = [...currentIds].some((id) => manuallyClosedRequests.current.has(id));
      if (oldQueueStillPending) {
        // Requests arriving while the old queue is still pending belong to the same queue batch.
        manuallyClosedRequests.current = new Set([...manuallyClosedRequests.current, ...currentIds]);
        writeManuallyClosedRequests([...manuallyClosedRequests.current]);
      } else {
        // The previous queue cleared while the app was closed; this is a fresh batch.
        manuallyClosedRequests.current = new Set();
        writeManuallyClosedRequests([]);
        autoOpenAllowed = true;
      }
    }
    const hasNewRequest = [...currentIds].some((id) => !previousIds.current.has(id));
    if (hasNewRequest && autoOpenAllowed) setOpen(true);
    previousIds.current = currentIds;
  }, [actionLoading, pendingIds]);

  if (actions === null) return null;

  function toggleOpen(): void {
    setOpen((wasOpen) => {
      const nextOpen = !wasOpen;
      if (!nextOpen && pending.length > 0) {
        manuallyClosedRequests.current = new Set(pendingIds);
        writeManuallyClosedRequests(pendingIds);
      } else if (nextOpen) {
        manuallyClosedRequests.current = new Set();
        writeManuallyClosedRequests([]);
      }
      return nextOpen;
    });
  }

  return (
    <section
      className={`agentplane-actions-sidebar${open ? " is-open" : ""}`}
      aria-label="Actions awaiting review"
      style={{ height: open ? `${pane.size}px` : undefined }}
    >
      {open && (
        <ResizeHandle
          pane={pane}
          axis="y"
          className="agentplane-actions-sidebar-resize-handle"
          aria-label="Resize Actions area"
          aria-controls="agentplane-actions-sidebar-content"
        />
      )}
      <UnstyledButton
        className="agentplane-actions-sidebar-toggle"
        onClick={toggleOpen}
        aria-expanded={open}
        aria-controls={open ? "agentplane-actions-sidebar-content" : undefined}
      >
        <Group gap="xs" wrap="nowrap">
          {open ? <IconChevronDown /> : <IconChevronRight />}
          <Text size="xs" fw={700} tt="uppercase">
            Actions
          </Text>
          {pending.length > 0 && (
            <Badge color="yellow" size="sm" circle aria-label={`${pending.length} pending actions`}>
              {pending.length}
            </Badge>
          )}
        </Group>
      </UnstyledButton>
      {open && (
        <div id="agentplane-actions-sidebar-content" className="agentplane-actions-sidebar-content">
          <PendingActionsQueue onNavigate={onNavigate} />
        </div>
      )}
    </section>
  );
}

/** Pending requests the attention strip shows before "Show N more". */
const ATTENTION_STRIP_REQUESTS = 2;

/** The pending queue for when the navigation sidebar is closed, as at phone width: the first
    requests' compact cards above the routed page and the rest behind "Show N more", in a bounded
    scroll area, so the open thread and its composer stay usable beneath it. The shell keeps it
    mounted while `visible` is false, so the expansion survives a decision on a details page. */
export function ActionsAttentionBar({ visible }: { visible: boolean }): JSX.Element | null {
  const actions = useContext(ActionRequestsContext);
  const pending = usePendingRequests();
  const [showAll, setShowAll] = useState(false);
  const hidden = pending.length - ATTENTION_STRIP_REQUESTS;

  useEffect(() => {
    if (hidden <= 0) setShowAll(false);
  }, [hidden]);

  if (!visible || actions === null || pending.length === 0) return null;

  return (
    <section className="agentplane-actions-attention" aria-label="Actions awaiting review">
      <div id="agentplane-actions-attention-content" className="agentplane-actions-attention-content">
        <div className="agentplane-actions-attention-cards">
          <PendingActionList pending={showAll ? pending : pending.slice(0, ATTENTION_STRIP_REQUESTS)} />
        </div>
        {hidden > 0 && (
          <Button
            className="agentplane-actions-attention-expand"
            variant="subtle"
            size="compact-xs"
            onClick={() => setShowAll((wasShown) => !wasShown)}
            aria-expanded={showAll}
            aria-controls="agentplane-actions-attention-content"
            leftSection={showAll ? <IconChevronDown /> : <IconChevronRight />}
          >
            {showAll ? "Show fewer" : `Show ${hidden} more`}
          </Button>
        )}
      </div>
    </section>
  );
}
