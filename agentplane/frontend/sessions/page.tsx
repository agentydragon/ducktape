import { readDraftReceipts, submittedDrafts } from "./commands/draft_receipts";
import { Button, Checkbox, Select, Group, Modal, Stack, Text } from "@mantine/core";
import { useMutation } from "@tanstack/react-query";
import { type JSX, useEffect, useState } from "react";
import { useSearchParams } from "react-router";

import type { EnvironmentDescriptor } from "../../controlplane/environments/api/environment_service_pb";
import { displayableError } from "../transport/client";
import { itemMutation, useMutationProgress } from "../transport/query";
import { ChangeFailure } from "../ui/change_failure";
import { LastSeen } from "../ui/last_seen";
import { type SessionListItem, getSessionListItem } from "./inventory";
import { attachSession } from "./dispatcher_client";
import { StoredSessionOptions } from "./session_options";
import { sessionEnvironmentUid } from "./placement";
import { Harness } from "../../proto/session_pb";
import {
  SessionHandoff_Phase,
  SessionStatus_Materialization,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { attachedHarness, harnessBehavior } from "./harness_behavior";
import { harnessLabel } from "./model_catalog";
import { LifecycleFailure, ResumeEnvironmentButton } from "../environments/lifecycle";
import { environmentInventoryFresh, useRequiredEnvironmentsLive } from "../environments/live";
import { useRequiredSessionsLive } from "./live";
import { ChronologicalDebugProvider } from "./history/chronological_debug";
import { BackToThread, useThreadAttachment } from "../thread_sessions/links";
import { SessionRenameFailure, SessionTitle } from "./session_title";
import { SessionStatusIndicator } from "./session_status_indicator";
import { installSessionFavicon } from "./session_favicon";
import { sessionActivityFresh, sessionMaterializationLabel, sessionDisplayStatus } from "./session_status";
import {
  environmentReady,
  environmentStarting,
  environmentSummary,
  environmentSuspended,
  suspensionReason,
} from "../environments/environment_status";
import { useSessionNotices } from "../notifications/session_notices";
import { EnvironmentLink } from "../references/links";
import { PageTitleBar, TopbarTitle } from "../shell/topbar";
import { finishSessionCreate, withinSessionCreate } from "../observability/tracing";
import { appDocumentTitle, sessionDocumentTitle } from "../shell/tab_metadata";
import { useSessionHistorySync } from "./history/sync_context";
import { ProjectionEpochContext } from "./history/evidence";
import { CommandDeliveryHistory, DeliveryHistoryFallback } from "./commands/command_delivery_history";
import { SessionConversation } from "./conversation";
import { SessionMenuFallback } from "./session_menu";
import { OutstandingDispatchCommands, inlineDispatches } from "./commands/outcomes";
import { useSessionDelivery } from "./commands/session_delivery";
import { DEFAULT_COMPOSER_PLACEHOLDER, DraftOnlyComposer } from "../composer/composer";
import { useComposerDrafts } from "../composer/drafts";
import "./conversation.css";

/** The Environment inventory supplies command availability and wake policy independently of Session activity. */
function suspendedEnvironmentLabel(environment: EnvironmentDescriptor): string {
  const reason = suspensionReason(environment);
  return reason === null ? "Environment is suspended." : `Environment is suspended (${reason}).`;
}

function environmentComposerPlaceholder(
  environment: EnvironmentDescriptor | undefined,
  inventoryFresh: boolean
): string {
  if (!environment || !inventoryFresh || !environmentSuspended(environment)) return DEFAULT_COMPOSER_PLACEHOLDER;
  return environment.configuration?.wakeOnSend
    ? `${suspendedEnvironmentLabel(environment)} Wake on message is on; submitted commands will queue while it wakes. ${DEFAULT_COMPOSER_PLACEHOLDER}`
    : `${suspendedEnvironmentLabel(environment)} Wake on message is off; submitted commands stay queued until you resume it manually.`;
}

function environmentNotice(environment: EnvironmentDescriptor | undefined, inventoryFresh: boolean): string | null {
  if (environment === undefined) {
    return inventoryFresh
      ? "Environment no longer exists. Showing retained Session history; sending and runtime controls are unavailable."
      : "Environment absent from last inventory snapshot. Current availability unknown; sending and runtime controls are unavailable.";
  }
  if (environmentReady(environment)) return null;
  if (environmentSuspended(environment) && inventoryFresh) return null;
  const summary = environmentSummary(environment);
  if (inventoryFresh && environmentStarting(environment)) {
    return "Environment is starting. Submitted commands will queue until it is ready.";
  }
  return `Last observed Environment and Pod: ${summary.label}. Showing retained Session history; sending and runtime controls are unavailable.`;
}

function ExecutorEnvironments({
  uids,
  environments,
  fresh,
}: {
  uids: readonly string[];
  environments: readonly EnvironmentDescriptor[] | null;
  fresh: boolean;
}): JSX.Element {
  const byUid = new Map(environments?.map((environment) => [environment.uid, environment]));
  return (
    <Stack component="ul" gap={4} m={0} p={0}>
      {uids.map((uid) => {
        const environment = byUid.get(uid);
        const label = environment
          ? (fresh ? "" : "Last seen: ") + environmentSummary(environment).label
          : fresh
            ? "Not in inventory"
            : "Status unknown";
        return (
          <Group key={uid} component="li" gap="xs" justify="space-between">
            <EnvironmentLink uid={uid} recordedName={environment?.name} size="sm" />
            <Text c="dimmed" size="xs">
              {label}
            </Text>
          </Group>
        );
      })}
    </Stack>
  );
}

export interface SessionPageProps {
  sessionId: string;
  settingsOpen?: boolean;
  /** Several Sessions share the page in a docked workspace, which owns the document title and favicon. */
  embedded?: boolean;
}

export function SessionPage(props: SessionPageProps): JSX.Element {
  return <SelectedSessionPage key={props.sessionId} {...props} />;
}

function SelectedSessionPage({ sessionId, settingsOpen = false, embedded = false }: SessionPageProps): JSX.Element {
  const sync = useSessionHistorySync();
  const [historySession, setHistorySession] = useState<string | null>(null);
  const [optionsOpen, setOptionsOpen] = useState(false);
  const [executorsOpen, setExecutorsOpen] = useState(false);
  const [searchParams, setSearchParams] = useSearchParams();
  const panel = searchParams.get("sessionPanel");
  const closePanel = () => {
    if (panel === null) return;
    const next = new URLSearchParams(searchParams);
    next.delete("sessionPanel");
    void setSearchParams(next, { replace: true });
  };
  const attachment = useThreadAttachment(sessionId);
  const [direct, setDirect] = useState(false);
  const showInput = attachment?.guarded === false || direct;
  const threadLink = attachment?.id && <BackToThread id={attachment.id} />;
  const openDeliveryHistory = () => setHistorySession(sessionId);
  const sessionsLive = useRequiredSessionsLive();
  const snapshotItem = sessionsLive.snapshot?.sessionItems.find(
    (candidate) => candidate.metadata.sessionId === sessionId
  );
  const sessionWindowReady = sessionsLive.snapshot !== null;
  const [sessionItem, setSessionItem] = useState<SessionListItem | null>(snapshotItem ?? null);
  const delivery = useSessionDelivery(
    sessionId,
    !sessionItem?.historical && sessionItem?.metadata.sessionId === sessionId
  );
  const drafts = useComposerDrafts(
    { kind: "session", id: sessionId, receipts: readDraftReceipts },
    submittedDrafts(delivery.local)
  );
  const notices = useSessionNotices(sessionItem === null || sessionItem.historical ? [] : [sessionId]);
  const inventory = useRequiredEnvironmentsLive();
  const inventoryFresh = environmentInventoryFresh(inventory);
  const target =
    sessionItem === null || sessionItem.historical
      ? undefined
      : sessionItem.session
        ? sessionEnvironmentUid(sessionItem.session)
        : sessionItem.summary.environmentUid;
  // The top bar and the composer read the one Environment row, so they cannot disagree about it.
  const environment = inventory.snapshot?.find(
    (candidate) => sessionItem !== null && Boolean(target) && candidate.uid === target
  );
  // History records only the Environment's UID, so a Session whose Environment is gone shows its short UID.
  const recordedUid = sessionItem?.session && !sessionItem.historical ? target : sessionItem?.summary.environmentUid;
  const environmentLabel = environment?.name ?? recordedUid?.slice(0, 8) ?? "Unavailable";
  const topbarStatus = sessionDisplayStatus(snapshotItem, sessionActivityFresh(sessionsLive));
  // A failed read of the Session; changes report at their own controls.
  const [error, setError] = useState<string | null>(null);
  const placement = sessionItem?.session?.placement?.kind;
  const harness =
    attachedHarness(sessionItem?.summary.attached) ??
    (placement?.case === "centralSamplerV1"
      ? Harness.CENTRAL_SAMPLER
      : placement?.case === "environmentHosted"
        ? placement.value.harness
        : undefined);
  const { commandsRequireReadyEnvironment } = harnessBehavior(harness);
  const materialization = sessionItem?.session?.status?.materialization;
  const materializationUnconfirmed =
    materialization === SessionStatus_Materialization.FAILED ||
    materialization === SessionStatus_Materialization.UNKNOWN;
  const showConversation = !materializationUnconfirmed || Boolean(sessionItem?.summary.projectionEpoch);
  const harnessName = harnessLabel(harness);
  const environmentRef = environment ? (
    <EnvironmentLink uid={environment.uid} recordedName={environmentLabel} />
  ) : (
    environmentLabel
  );
  const detailChoices = sessionItem?.historical
    ? ["Historical transcript · read only"]
    : !commandsRequireReadyEnvironment && !recordedUid
      ? [harnessName]
      : [
          <>
            {environmentRef} · {harnessName}
          </>,
          environmentRef,
          harnessName,
        ];
  const detached =
    sessionItem?.metadata.sessionId === sessionId &&
    !sessionItem.historical &&
    sessionItem.session?.status?.acceptsDetachedInput === true;
  const [destination, setDestination] = useState<string | null>(null);
  const handoff = sessionItem?.session?.handoff;
  const pendingHandoff = handoff?.phase === SessionHandoff_Phase.RESERVED ? handoff : undefined;
  const attachChange = itemMutation("session", sessionId, "attach", `Attach Session ${sessionId} to an Environment`);
  const attach = useMutation({
    ...attachChange,
    mutationFn: ({ generation, environment }: { generation: bigint; environment: EnvironmentDescriptor }) =>
      attachSession(sessionId, generation, environment.uid),
  });
  const attaching = useMutationProgress(attachChange.mutationKey);
  const session = sessionItem?.session;
  const openOptions = session?.options ? () => setOptionsOpen(true) : undefined;
  const executorUids = sessionItem?.summary.executorEnvironmentUids;
  const openExecutorEnvironments = executorUids?.length ? () => setExecutorsOpen(true) : undefined;
  const storeUid = session?.status?.harnessStoreUid;
  const candidates =
    detached && session?.status?.hasNativeContinuation && inventoryFresh && session.identity?.uid
      ? (inventory.snapshot?.filter(
          (candidate) =>
            environmentReady(candidate) &&
            (pendingHandoff ? candidate.uid === pendingHandoff.destinationEnvironmentUid : candidate.uid !== target) &&
            (!storeUid || candidate.configuration?.harnessStoreUid === storeUid) &&
            candidate.identityUid === session.identity?.uid
        ) ?? [])
      : [];
  const selected = candidates.find(
    (candidate) => candidate.uid === (pendingHandoff?.destinationEnvironmentUid ?? destination)
  );
  const notice = detached
    ? "Session detached. Messages queue until you attach an Environment with the retained storage."
    : sessionItem?.historical
      ? null
      : session?.status?.detached
        ? "Session detached. The previous Environment was deleted. You can still read the conversation."
        : !commandsRequireReadyEnvironment
          ? !materializationUnconfirmed && target && inventoryFresh && !environmentReady(environment)
            ? "Execution Environment is unavailable. Central sampling controls remain available."
            : null
          : sessionItem &&
            inventory.snapshot &&
            (target
              ? environmentNotice(environment, inventoryFresh)
              : "Environment identity unavailable. Current availability unknown; sending and runtime controls are unavailable.");
  const suspended = environmentSuspended(environment);
  const composerPlaceholder = !commandsRequireReadyEnvironment
    ? DEFAULT_COMPOSER_PLACEHOLDER
    : environmentComposerPlaceholder(environment, inventoryFresh);
  const canQueueCommands =
    detached ||
    (!sessionItem?.historical &&
      !materializationUnconfirmed &&
      commandsRequireReadyEnvironment &&
      inventoryFresh &&
      environment !== undefined &&
      ((suspended && environment.configuration?.wakeOnSend) || environmentStarting(environment)));
  const canResumeEnvironment =
    !sessionItem?.historical &&
    !materializationUnconfirmed &&
    commandsRequireReadyEnvironment &&
    inventoryFresh &&
    suspended &&
    environment?.configuration?.wakeOnSend === false;
  useEffect(() => {
    let current = true;
    setError(null);
    if (snapshotItem) {
      setSessionItem(snapshotItem);
    } else if (!sessionWindowReady) {
      setSessionItem(null);
    } else {
      setSessionItem(null);
      void withinSessionCreate(sessionId, () => getSessionListItem(sessionId)).then(
        (view) => {
          if (current) setSessionItem(view);
        },
        (reason: unknown) => {
          if (current) setError(displayableError(reason));
        }
      );
    }
    return () => {
      current = false;
    };
  }, [snapshotItem, sessionWindowReady, sessionId]);
  useEffect(() => {
    if (sessionItem !== null) finishSessionCreate(sessionId);
  }, [sessionItem, sessionId]);
  const documentTitle = settingsOpen
    ? appDocumentTitle("/", true)
    : sessionDocumentTitle(sessionItem?.metadata.name, sessionId, topbarStatus);
  useEffect(() => {
    if (embedded) return;
    document.title = documentTitle;
  }, [documentTitle, embedded]);
  useEffect(
    () => (embedded ? undefined : installSessionFavicon(topbarStatus.kind, topbarStatus.closed, topbarStatus.stale)),
    [topbarStatus.kind, topbarStatus.closed, topbarStatus.stale, embedded]
  );
  return (
    <ChronologicalDebugProvider
      key={sessionId}
      sessionId={sessionId}
      openedFromMenu={panel === "debug"}
      onCloseMenu={closePanel}
    >
      <TopbarTitle>
        <PageTitleBar
          status={
            sessionItem && (
              <SessionStatusIndicator
                sessionId={sessionId}
                kind={topbarStatus.kind}
                label={topbarStatus.label}
                stale={topbarStatus.stale}
                closed={topbarStatus.closed}
                status={notices.bySession.get(sessionItem.metadata.sessionId)}
                live={notices.live.has(sessionItem.metadata.sessionId)}
              />
            )
          }
          name={
            <SessionTitle
              sessionId={sessionId}
              sessionItem={sessionItem}
              onRenamed={(metadata) =>
                setSessionItem((current) =>
                  current && current.metadata.sessionId === metadata.sessionId
                    ? { ...current, metadata: { ...metadata, archived: current.metadata.archived } }
                    : current
                )
              }
            />
          }
          details={sessionItem && !showConversation ? detailChoices[0] : undefined}
          detailChoices={sessionItem && showConversation ? detailChoices : undefined}
          related={
            threadLink && attachment?.status ? <LastSeen status={attachment.status}>{threadLink}</LastSeen> : threadLink
          }
        />
      </TopbarTitle>
      <CommandDeliveryHistory
        delivery={delivery}
        opened={historySession === sessionId || panel === "delivery"}
        onClose={() => {
          setHistorySession(null);
          if (panel === "delivery") closePanel();
        }}
      />
      {(!sessionItem || !showConversation) && <DeliveryHistoryFallback onOpen={openDeliveryHistory} />}
      {sessionItem && !showConversation && (
        <SessionMenuFallback
          sessionItem={sessionItem}
          onOptions={openOptions}
          onExecutorEnvironments={openExecutorEnvironments}
        />
      )}
      {executorUids && executorUids.length > 0 && (
        <Modal
          opened={executorsOpen}
          onClose={() => setExecutorsOpen(false)}
          title="Executor Environments"
          closeButtonProps={{ "aria-label": "Close Executor Environments" }}
        >
          <ExecutorEnvironments uids={executorUids} environments={inventory.snapshot} fresh={inventoryFresh} />
        </Modal>
      )}
      {session?.options && (
        <Modal
          opened={optionsOpen}
          onClose={() => setOptionsOpen(false)}
          title="Session options"
          closeButtonProps={{ "aria-label": "Close Session options" }}
          keepMounted
        >
          <LastSeen status={sessionsLive.stream}>
            <StoredSessionOptions
              sessionId={sessionId}
              options={session.options}
              editable={sessionActivityFresh(sessionsLive)}
            />
          </LastSeen>
        </Modal>
      )}
      <Stack style={{ flex: 1, minHeight: 0 }}>
        {error && (
          <Text role="alert" c="red">
            {error}
          </Text>
        )}
        {/* The rename in the header and the composer's Resume Environment report here. */}
        <SessionRenameFailure sessionId={sessionId} />
        {environment && <LifecycleFailure environment={environment} />}
        {sessionItem && materializationUnconfirmed && (
          <Text role="alert" c="red">
            {sessionMaterializationLabel(sessionItem)}
          </Text>
        )}
        {sessionItem?.historical ? (
          <Text role="status" c="dimmed">
            Historical transcript. Showing retained history in read-only mode.
          </Text>
        ) : (
          sessionItem?.metadata.archived && (
            <Text role="status" c="dimmed">
              Session archived. Showing retained Session history; sending and runtime controls are unavailable.
            </Text>
          )
        )}
        {pendingHandoff && (
          <Text size="sm" role="status" style={{ overflowWrap: "anywhere" }}>
            Handoff recovery is pinned to Environment{" "}
            {inventory.snapshot?.find((candidate) => candidate.uid === pendingHandoff.destinationEnvironmentUid) ? (
              <EnvironmentLink
                uid={pendingHandoff.destinationEnvironmentUid}
                recordedName={
                  inventory.snapshot.find((candidate) => candidate.uid === pendingHandoff.destinationEnvironmentUid)
                    ?.name
                }
              />
            ) : (
              pendingHandoff.destinationEnvironmentUid
            )}{" "}
            (generation {pendingHandoff.sourceGeneration.toString()}). Restore that Environment to retry safely.
          </Text>
        )}
        {!pendingHandoff && detached && storeUid && inventoryFresh && candidates.length === 0 && (
          <Text size="sm" role="status" style={{ overflowWrap: "anywhere" }}>
            No ready Environment with this Identity has harness store {storeUid}. Mount it on a compatible Environment
            before attaching.
          </Text>
        )}
        {detached && session && candidates.length > 0 && (
          <Group gap="xs">
            {!pendingHandoff && (
              <Select
                aria-label="Destination Environment"
                placeholder="Choose Environment"
                value={selected?.uid ?? null}
                onChange={setDestination}
                disabled={attaching.pending}
                data={candidates.map((candidate) => ({ value: candidate.uid, label: candidate.name }))}
              />
            )}
            <Button
              ref={attaching.shownBy}
              loading={attaching.pending}
              disabled={!attaching.pending && !selected}
              onClick={() => {
                if (selected) attach.mutate({ generation: session.placementGeneration, environment: selected });
              }}
            >
              {pendingHandoff ? "Retry handoff" : "Attach and resume"}
            </Button>
            <ChangeFailure error={attaching.error} />
          </Group>
        )}
        {notice && (
          <Text role="status" c="dimmed">
            {notice}
          </Text>
        )}
        {(!sessionItem || !showConversation) && showInput && (
          <Stack mt="auto" pb="xs">
            <DraftOnlyComposer drafts={drafts} />
          </Stack>
        )}
        {sessionItem && showConversation && (
          <sync.HistoryProvider key={sessionId} sessionId={sessionId}>
            <ProjectionEpochContext.Provider value={sessionItem.summary.projectionEpoch ?? ""}>
              <SessionConversation
                showInput={showInput}
                sessionId={sessionId}
                drafts={drafts}
                sessionItem={sessionItem}
                available={
                  !sessionItem.historical &&
                  !materializationUnconfirmed &&
                  (!commandsRequireReadyEnvironment || (inventoryFresh && environmentReady(environment)))
                }
                canQueueCommands={canQueueCommands}
                resumeControl={
                  canResumeEnvironment && environment ? <ResumeEnvironmentButton environment={environment} /> : null
                }
                composerPlaceholder={composerPlaceholder}
                onOpenDeliveryHistory={openDeliveryHistory}
                onOptions={openOptions}
                onExecutorEnvironments={openExecutorEnvironments}
                openNotificationsFromMenu={panel === "notifications"}
                onCloseMenu={closePanel}
                environment={environment}
                environmentUid={recordedUid}
                environmentLabel={environmentLabel}
                inventoryFresh={inventoryFresh}
                delivery={delivery}
              />
            </ProjectionEpochContext.Provider>
          </sync.HistoryProvider>
        )}
        {attachment?.guarded && !sessionItem?.historical && (
          <Checkbox
            mb="sm"
            label="Send directly to Session"
            description={
              attachment.failed
                ? "Could not check for an attached Thread."
                : "Direct messages bypass the attached Thread."
            }
            checked={direct}
            onChange={(event) => setDirect(event.currentTarget.checked)}
          />
        )}
        {sessionItem && materializationUnconfirmed && !sessionItem.summary.projectionEpoch && (
          <OutstandingDispatchCommands
            delivery={delivery}
            items={inlineDispatches(delivery)}
            onOpenDeliveryHistory={openDeliveryHistory}
          />
        )}
      </Stack>
    </ChronologicalDebugProvider>
  );
}
