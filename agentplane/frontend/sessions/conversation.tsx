import type { EnvironmentDescriptor } from "../../controlplane/environments/api/environment_service_pb";
import {
  SessionStatus_Admission,
  SessionStatus_RequiredEnvironment,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import {
  ActionIcon,
  Anchor,
  Button,
  Group,
  Menu,
  Modal,
  Popover,
  Select,
  Stack,
  Text,
  UnstyledButton,
} from "@mantine/core";
import type { LangfuseSearch, TraceSearch } from "../../app/public_config_pb";
import { setSessionAdmission } from "./dispatcher_client";
import { type SessionListItem } from "./inventory";
import { Operation } from "../../proto/command_pb";
import { HarnessAttachment_State } from "../../harness_host/harness_host_pb";
import { Harness, SetupState } from "../../proto/session_pb";
import { GrafanaIcon, LangfuseIcon } from "../ui/brand_icons";
import { IconChevronDown, IconDotsVertical, IconHistory, SessionBox } from "../ui/icons";
import { type JSX, useCallback, useEffect, useState } from "react";
import { Link } from "react-router";

import { displayableError } from "../transport/client";
import { attachedHarness, harnessBehavior } from "./harness_behavior";
import { harnessLabel, modelPicker } from "./model_catalog";
import { listModels } from "../app_config/client";
import { langfuseEnvironmentTraceUrl, langfuseSessionTraceUrl } from "../observability/langfuse_search";
import { traceSearchUrl } from "../observability/trace_search";
import { useSessionHistorySync, type HistoryWindow } from "./history/sync_context";
import { SessionViewCommandOutcome, SessionViewFeedStatus } from "../../history_service/api/history_service_pb";
import { historyRows } from "./history/rows";
import { useRequiredSessionsLive } from "./live";
import { streamRegistry, type StreamStatus, useOptionalStreamStatus } from "../transport/stream_status";
import { RetainedDisclosureProvider } from "../../../util/frontend/transcript/retained_disclosures";
import { pendingSentMessage } from "./history/cards";
import {
  PendingInputMessages,
  LocalControlCommands,
  OutstandingDispatchCommands,
  executionNoticeProgress,
  inlineDispatches,
  receiptProgress,
  selectedHistoryCommands,
  type LocalNotice,
} from "./commands/outcomes";
import { useSessionCommands } from "./commands/command_delivery";
import { sameCommand } from "./commands/local_commands";
import { useDispatchOriginals } from "./commands/delivery_notice";
import {
  executionNotice,
  isDeliveryIssue,
  matchingLocalIssue,
  useNoticeAcknowledgements,
} from "./commands/command_notice_attention";
import type { SessionDeliveryState } from "./commands/session_delivery";
import { useOpenChronologicalDebug } from "./history/chronological_debug";
import { observedSession, sessionActivityFresh, sessionStatusFromSnapshot } from "./session_status";
import { timestampLabel } from "./session_presentation";
import { isoTime, timeAgo } from "../ui/format_time";
import { LastSeen } from "../ui/last_seen";
import { Placeholder } from "../ui/placeholder";
import { TimeAgo, useNow } from "../ui/time_ago";
import { AUTOSUSPEND_BLOCKER_LABELS, autosuspendHint } from "./environment_autosuspend";
import { NotificationStatus } from "../notifications/notification_status";
import { DeliveryHistoryFallback } from "./commands/command_delivery_history";
import { TopbarActions } from "../shell/topbar";

import { DraftOnlyComposer, SessionComposer, type SessionComposerProps } from "../composer/composer";
import { VirtualizedHistory } from "./history/virtualized_history";

/** The app's event-derived hint, not a measured provider send or cache hit. */
function modelActivityAge(at: string | null | undefined, now: number): string {
  if (!at) return "unknown";
  const time = Date.parse(at);
  if (!Number.isFinite(time) || time > now + 60_000) return "unknown";
  if (now - time < 60_000) return "just now";
  return timeAgo(time, now);
}

function canCollapseIdleHint(
  activityAt: string | null | undefined,
  idleSince: string | null | undefined,
  activityAge: string,
  now: number
): boolean {
  if (!activityAt || !idleSince || activityAge === "unknown") return false;
  const activityTime = Date.parse(activityAt);
  const idleTime = Date.parse(idleSince);
  return (
    Number.isFinite(activityTime) &&
    Number.isFinite(idleTime) &&
    Math.abs(activityTime - idleTime) < 60_000 &&
    modelActivityAge(idleSince, now) === activityAge
  );
}

function ModelActivityHint({
  at,
  age,
  idleSince,
  className,
}: {
  at: string | null | undefined;
  age: string;
  idleSince: string | null | undefined;
  className: string;
}): JSX.Element {
  const collapsedIdle = canCollapseIdleHint(at, idleSince, age, Date.now());
  return (
    <Text
      className={className}
      size="xs"
      c="dimmed"
      ta="right"
      aria-label={`Last inferred model activity: ${age}${collapsedIdle ? " · idle" : ""}`}
      title={
        at && age !== "unknown"
          ? `${isoTime(at)} · Inferred from model-originated Session events, not a measured provider request or cache hit`
          : "No model-originated Session event observed; provider requests are not measured here"
      }
    >
      Model activity: {age}
      {idleSince &&
        (collapsedIdle ? (
          <time
            dateTime={isoTime(idleSince)}
            title={isoTime(idleSince)}
            aria-label={`Idle since ${isoTime(idleSince)}`}
          >
            {" · Idle"}
          </time>
        ) : (
          <>
            {" · Idle since "}
            <TimeAgo value={idleSince} />
          </>
        ))}
    </Text>
  );
}

function AutosuspendHint({
  hint,
  className,
  sessionId,
}: {
  hint: ReturnType<typeof autosuspendHint>;
  className: string;
  sessionId: string;
}): JSX.Element | null {
  const live = useRequiredSessionsLive();
  if (!hint) return null;
  const title = "Autosuspend waits until all sessions on this Environment are idle; new work resets the timer.";
  if (hint.blockers?.length) {
    const sibling = hint.blockers.find((blocker) => blocker.sessionId && blocker.sessionId !== sessionId);
    const siblingId = sibling?.sessionId;
    const sessionName = (id: string) =>
      live.snapshot?.sessionItems.find((sessionItem) => sessionItem.metadata.sessionId === id)?.metadata.name ||
      `Session ${id.slice(0, 8)}`;
    return (
      <Text component="div" className={className} size="xs" c="dimmed" style={{ overflowWrap: "anywhere" }}>
        {siblingId && (
          <>
            {"Environment in active use by "}
            <Anchor component={Link} to={`/sessions/${encodeURIComponent(siblingId)}`} size="xs">
              {sessionName(siblingId)}
            </Anchor>
            {" · "}
          </>
        )}
        <Popover position="top-end" width={320} withinPortal>
          <Popover.Target>
            <UnstyledButton aria-label="Show autosuspend blockers" title="Show what keeps this Environment busy">
              <Text component="span" size="xs" c="dimmed" td="underline">
                {siblingId ? "Details" : hint.text}
              </Text>
            </UnstyledButton>
          </Popover.Target>
          <Popover.Dropdown style={{ overflowWrap: "anywhere" }}>
            <Stack gap="xs">
              <Text size="sm">{title}</Text>
              {hint.blockers.map((blocker) => (
                <Text key={`${blocker.reason}:${blocker.sessionId ?? ""}`} size="sm">
                  {AUTOSUSPEND_BLOCKER_LABELS[blocker.reason] ?? blocker.reason}
                  {blocker.sessionId && (
                    <>
                      {" · "}
                      <Anchor component={Link} to={`/sessions/${encodeURIComponent(blocker.sessionId)}`} size="sm">
                        {sessionName(blocker.sessionId)}
                      </Anchor>
                    </>
                  )}
                </Text>
              ))}
            </Stack>
          </Popover.Dropdown>
        </Popover>
      </Text>
    );
  }
  return (
    <Text
      className={className}
      size="xs"
      c="dimmed"
      ta="right"
      aria-label={hint.text}
      title={hint.deadline ? `${title} Next suspension attempt: ${isoTime(hint.deadline)}` : title}
    >
      {hint.text}
    </Text>
  );
}

interface SessionConversationProps {
  showInput: boolean;
  drafts: SessionComposerProps["drafts"];
  sessionId: string;
  sessionItem: SessionListItem;
  available: boolean;
  canQueueCommands: boolean;
  resumeControl: SessionComposerProps["resumeControl"];
  composerPlaceholder: string;
  onOpenDeliveryHistory: () => void;
  traceSearch: TraceSearch | null;
  langfuseSearch: LangfuseSearch | null;
  environment?: EnvironmentDescriptor;
  environmentLabel: string;
  inventoryFresh: boolean;
  delivery: SessionDeliveryState;
}

function ConversationBody({
  showInput,
  sessionId,
  drafts,
  sessionItem,
  history,
  available,
  canQueueCommands,
  resumeControl,
  composerPlaceholder,
  onOpenDeliveryHistory,
  traceSearch,
  langfuseSearch,
  environment,
  environmentLabel,
  inventoryFresh,
  delivery,
  stream,
}: SessionConversationProps & {
  history: HistoryWindow;
  /** The Session stream as the topbar reports it; null once the window has stopped following. */
  stream: StreamStatus | null;
}): JSX.Element {
  const entities = history.rows;
  const now = useNow();
  const summary = sessionItem.summary;
  const attachment = summary.attached;
  const spec = attachment?.spec;
  const lastModelActivityAt = timestampLabel(summary.lastModelActivityAt);
  const idleSince = timestampLabel(summary.idleSince);
  const activityAge = modelActivityAge(lastModelActivityAt, now);
  const [notificationsOpen, setNotificationsOpen] = useState(false);
  const [admissionError, setAdmissionError] = useState<string | null>(null);
  const sessionClosed = sessionItem.session?.status?.admission === SessionStatus_Admission.CLOSED;
  const { confirmedIds } = history;
  const commands = useSessionCommands(sessionItem, confirmedIds, delivery);
  const onInputEchoLoaded = useCallback(
    (commandId: string) => void commands.store.acknowledgeEcho(commandId),
    [commands.store]
  );
  const openDebug = useOpenChronologicalDebug();
  const view = entities.find((row) => row.entity.case === "viewState");
  const controls = view?.entity.case === "viewState" ? view.entity.value.controls : null;
  const operational = view?.entity.case === "viewState" ? view.entity.value.operational : null;
  const syncWritable = history.caughtUp && history.error === null;
  const sessionsLive = useRequiredSessionsLive();
  const activityFresh = sessionActivityFresh(sessionsLive);
  const snapshotItem = sessionsLive.snapshot?.sessionItems.find(
    (candidate) => candidate.metadata.sessionId === sessionId
  );
  const observed = observedSession(snapshotItem, activityFresh);
  const setup = observed?.host.value?.setup;
  const sessionCanAcceptInput =
    syncWritable &&
    !sessionItem.historical &&
    !sessionItem.metadata.archived &&
    setup !== SetupState.FAILED &&
    setup !== SetupState.INTERRUPTED &&
    operational?.status !== SessionViewFeedStatus.FAILED &&
    !(observed?.host.case === "centralSamplerV1" && observed.host.value.blocked);
  const running =
    available &&
    sessionCanAcceptInput &&
    observed !== undefined &&
    (observed.host.case === "centralSamplerV1" ||
      observed.host.value?.harness?.state === HarnessAttachment_State.ATTACHED);
  // Dispatcher admission does not require a running native harness or a current observation.
  const canSend = sessionCanAcceptInput && (available || canQueueCommands);
  const activeTurn = observed?.activeTurnId || null;
  const status = sessionStatusFromSnapshot(snapshotItem, activityFresh);
  const confirmedIdle = status.kind === "idle" || status.kind === "turn_error";
  const harness = attachedHarness(attachment);
  const { llmTraceScope } = harnessBehavior(harness);
  const environmentTraceIdentity =
    environment?.identityName && environment.identityUid
      ? { name: environment.identityName, uid: environment.identityUid }
      : null;
  const langfuseTraceUrl = !langfuseSearch
    ? null
    : llmTraceScope === "session"
      ? langfuseSessionTraceUrl(langfuseSearch, sessionItem.metadata.sessionId)
      : environmentTraceIdentity
        ? langfuseEnvironmentTraceUrl(langfuseSearch, environmentTraceIdentity)
        : null;
  const environmentAutosuspend = autosuspendHint(environment, inventoryFresh, now);
  const [picker, setPicker] = useState(() => modelPicker(null, Harness.UNSPECIFIED));
  const [modelError, setModelError] = useState<string | null>(null);
  const selectedModel = controls?.appliedModel ?? spec?.model;
  const effortOptions = picker.models.find((option) => option.model === selectedModel)?.reasoningEfforts ?? [];
  const [modelSettingsOpen, setModelSettingsOpen] = useState(false);
  const appliedModel = controls?.appliedModel ?? null;
  const appliedEffort = controls?.appliedReasoningEffort ?? spec?.reasoningEffort ?? null;
  const modelUnavailable = history.error || operational?.status === SessionViewFeedStatus.FAILED;
  const modelPlaceholder = modelUnavailable ? "Model unavailable" : "Model";
  const modelLabel = appliedModel ? (picker.labels.get(appliedModel) ?? appliedModel) : modelPlaceholder;
  const modelSettings = (inDialog: boolean): JSX.Element => (
    <>
      <Select
        aria-label="Model"
        label={inDialog ? "Model" : undefined}
        className={inDialog ? undefined : "agentplane-composer-model"}
        comboboxProps={inDialog ? { zIndex: 210 } : undefined}
        w={picker.renderOption && !inDialog ? 280 : undefined}
        title={modelLabel}
        data={picker.data}
        renderOption={picker.renderOption}
        value={appliedModel}
        placeholder={modelPlaceholder}
        // Until the Session has caught up, its model is not known yet.
        rightSection={
          !modelUnavailable && !history.caughtUp && stream !== null ? (
            <Placeholder waitingFor={stream.name} since={stream.connection.since} shape="dot" />
          ) : undefined
        }
        disabled={!canSend}
        onChange={(model) => model && void commands.changeModel(model)}
      />
      {effortOptions.length > 0 && (
        <Select
          aria-label="Reasoning effort"
          label={inDialog ? "Reasoning effort" : undefined}
          className={inDialog ? undefined : "agentplane-composer-effort"}
          comboboxProps={inDialog ? { zIndex: 210 } : undefined}
          data={effortOptions}
          value={appliedEffort}
          placeholder="Effort"
          disabled={!canSend}
          onChange={(effort) => effort && void commands.changeReasoningEffort(effort)}
        />
      )}
    </>
  );

  useEffect(() => {
    // Unknown until the Session's summary folds a runner attachment; no model fits it yet.
    if (harness === undefined || harness === Harness.UNSPECIFIED) {
      setPicker(modelPicker(null, Harness.UNSPECIFIED));
      return;
    }
    let active = true;
    void listModels().then(
      (catalog) => {
        if (active) setPicker(modelPicker(catalog, harness));
      },
      (reason: unknown) => {
        if (active) setModelError(displayableError(reason));
      }
    );
    return () => {
      active = false;
    };
  }, [harness]);
  const localCommands = commands.local.commands;
  const commandDelivery = useOptionalStreamStatus("Command delivery", commands.local.dispatchWatch?.connection ?? null);
  const deliveryAttention = delivery.attention;
  const inline = inlineDispatches(delivery);
  // Invite History to surface the older exact IDs before showing a second representation.
  useSessionHistorySync().useCommandRows(inline.map((item) => item.commandId));
  const historyIds = selectedHistoryCommands(entities);
  const localIds = new Set(localCommands.map(({ command }) => command.commandId));
  // An older browser record may have a receipt without the current attempt flag.
  const attemptedLocalIds = new Set(
    localCommands.filter((value) => value.attempted || value.dispatch !== null).map(({ command }) => command.commandId)
  );
  const byCommand = new Map([...inline, ...deliveryAttention.issues].map((item) => [item.commandId, item]));
  const uncertainLocalIds = localCommands.flatMap((command) => {
    const id = command.command.commandId;
    const issue = byCommand.get(id);
    return attemptedLocalIds.has(id) &&
      issue &&
      isDeliveryIssue(issue.state) &&
      !matchingLocalIssue(command, sessionId, [issue])
      ? [id]
      : [];
  });
  const localOriginals = useDispatchOriginals(delivery.readReceipts, uncertainLocalIds);
  const localNotice: LocalNotice = (command) => {
    const id = command.command.commandId;
    const exact = matchingLocalIssue(command, sessionId, deliveryAttention.issues);
    const item = exact ?? (delivery.workset.stale || !attemptedLocalIds.has(id) ? undefined : byCommand.get(id));
    if (!item) return;
    const original = localOriginals.commands?.get(id);
    const verified =
      exact !== undefined ||
      (original?.command !== undefined &&
        original.receiptVersion === item.receiptVersion &&
        original.operation === item.operation &&
        sameCommand(command.command, original.command));
    if (deliveryAttention.acknowledged(item)) {
      return { acknowledged: verified, hasDispatcherReceipt: true };
    }
    return {
      acknowledged: false,
      hasDispatcherReceipt: true,
      failed: isDeliveryIssue(item.state),
      progress: receiptProgress(delivery, item),
    };
  };
  const localSendRows = useSessionHistorySync().useCommandRows(
    localCommands
      .filter(({ command }) => command.operation.case === "submitInput")
      .map(({ command }) => command.commandId)
  );
  const projectedCommands = new Map(
    [...localSendRows, ...entities].filter((row) => row.entity.case === "command").map((row) => [row.entityId, row])
  );
  const executionNotices = Array.from(projectedCommands.values()).flatMap((row) => executionNotice(row) ?? []);
  const executionAttention = useNoticeAcknowledgements(sessionId, executionNotices);
  const dismissedExecutionIds = new Set(
    executionNotices.filter((notice) => executionAttention.acknowledged(notice)).map((notice) => notice.commandId)
  );
  const previous = history.previous;
  const browsing = previous?.rows != null;
  const visibleEntities = (previous?.rows ?? entities)
    .filter(
      (row) =>
        row.entity.case === "item" ||
        row.entity.case === "confirmedInput" ||
        row.entity.case === "lifecycle" ||
        (row.entity.case === "command" &&
          !dismissedExecutionIds.has(row.entityId) &&
          ((pendingSentMessage(row) && !confirmedIds.has(row.entityId)) ||
            row.entity.value.operation !== Operation.SUBMIT_INPUT))
    )
    .sort((left, right) => (left.cursor < right.cursor ? -1 : left.cursor > right.cursor ? 1 : 0));
  const boundary = history.leftAt;
  const split = boundary === undefined ? -1 : visibleEntities.findIndex((row) => row.cursor > boundary);
  const rows =
    split < 0
      ? historyRows(visibleEntities)
      : [...historyRows(visibleEntities.slice(0, split)), ...historyRows(visibleEntities.slice(split))];
  const projectedProgress = new Map<string, JSX.Element | null>(
    inline
      .filter((item) => {
        const entity = projectedCommands.get(item.commandId)?.entity;
        return (
          entity?.case === "command" &&
          entity.value.outcome === SessionViewCommandOutcome.PENDING &&
          isDeliveryIssue(item.state)
        );
      })
      .map(
        (item) =>
          [item.commandId, deliveryAttention.acknowledged(item) ? null : receiptProgress(delivery, item)] as const
      )
  );
  const executionProgress = new Map(
    Array.from(projectedCommands.values()).flatMap((row) => {
      const progress = executionNoticeProgress(row, executionAttention);
      return progress ? [[row.entityId, progress] as const] : [];
    })
  );
  for (const [id, progress] of executionProgress) projectedProgress.set(id, progress);
  const inputEchoes = new Map(commands.local.inputEchoes.map(({ commandId, text }) => [commandId, text]));
  for (const local of localCommands) {
    if (local.command.operation.case === "submitInput") {
      inputEchoes.set(local.command.commandId, local.command.operation.value.text);
    }
  }
  // The Dispatcher watch keeps the queued and delivering states of these commands current; it runs while any is.
  const localTail = (
    <>
      <PendingInputMessages
        confirmedCommandIds={confirmedIds}
        commands={localCommands}
        entities={entities}
        localSendRows={localSendRows}
        inputEchoes={inputEchoes}
        onInputEchoLoaded={onInputEchoLoaded}
        errors={commands.errors}
        store={commands.store}
        deliver={commands.deliver}
        localNotice={localNotice}
        executionProgress={executionProgress}
        dismissedExecutionIds={dismissedExecutionIds}
      />
      {localCommands.length > 0 && (
        <LocalControlCommands
          commands={localCommands}
          entities={entities}
          store={commands.store}
          errors={commands.errors}
          deliver={commands.deliver}
          localNotice={localNotice}
        />
      )}
    </>
  );
  const commandTail = (
    <Stack gap="xs">
      {commandDelivery === null ? (
        localTail
      ) : (
        <LastSeen status={commandDelivery} undated={!commands.local.dispatchWatch?.confirmed}>
          <Stack gap="xs">{localTail}</Stack>
        </LastSeen>
      )}
      <OutstandingDispatchCommands
        delivery={delivery}
        items={inline.filter((item) => !historyIds.has(item.commandId) && !localIds.has(item.commandId))}
        onOpenDeliveryHistory={onOpenDeliveryHistory}
      />
      {/* A window catching up with nothing saved waits under its skeleton; saved rows show under Last seen. */}
      {!history.caughtUp && !history.error && history.connection.phase !== "reconnecting" && entities.length === 0 && (
        <Placeholder waitingFor="Session" since={history.connection.since} shape="lines" count={6} />
      )}
      <Stack className="agentplane-session-tail-activity" gap={0}>
        <AutosuspendHint
          sessionId={sessionId}
          hint={environmentAutosuspend}
          className="agentplane-session-tail-autosuspend"
        />
        <ModelActivityHint
          at={lastModelActivityAt}
          age={activityAge}
          idleSince={confirmedIdle ? idleSince : null}
          className="agentplane-session-tail-model-activity"
        />
      </Stack>
    </Stack>
  );

  const historyView = (
    <VirtualizedHistory
      sessionId={sessionId}
      rows={rows}
      inputEchoes={inputEchoes}
      onInputEchoLoaded={onInputEchoLoaded}
      key={history.leftAt?.toString() ?? "current"}
      tail={
        browsing ? (
          <Placeholder waitingFor="Newer messages" since={previous.newerSince} shape="lines" count={2} />
        ) : (
          commandTail
        )
      }
      projectedProgress={projectedProgress}
      running={running}
      activeTurn={activeTurn}
      history={history}
    />
  );

  return (
    <RetainedDisclosureProvider>
      <Stack
        style={{ flex: 1, minHeight: 0 }}
        data-projection-cursor={view?.revisionCursor.toString()}
        data-session-catchup={history.caughtUp || history.error ? undefined : "true"}
      >
        {previous && (
          <Group justify="center" gap="xs">
            <Button size="compact-xs" variant="subtle" onClick={previous.toggle}>
              {browsing ? "Jump to latest" : "Jump to where I left off"}
            </Button>
          </Group>
        )}
        {/* With no rows yet, the history is its placeholder, and nothing in it was seen. */}
        {stream === null || entities.length === 0 ? (
          historyView
        ) : (
          // Rows shown before the window caught up were read from the cache or before it was suspended.
          <LastSeen status={stream} fill undated={!history.caughtUp}>
            {historyView}
          </LastSeen>
        )}
        {operational?.feedError && (
          <Text role="alert" c="red">
            {operational.feedError.cursor === undefined
              ? `Projection failed: ${operational.feedError.message}. Showing verified history through event ${operational.lastVerifiedCursor}.`
              : `Rejected event ${operational.feedError.cursor}: ${operational.feedError.message}. Showing verified history through event ${operational.lastVerifiedCursor}.`}
          </Text>
        )}
        {commands.local.dispatchWatchCoverageLost && (
          <Text role="alert" c="red">
            Some earlier delivery updates or deletions may be missing because deletion records expired. Check
            sessionItem history for command outcomes.
          </Text>
        )}
        {modelError && (
          <Text role="alert" c="red">
            {modelError}
          </Text>
        )}
        {commands.submissionError && (
          <Text role="alert" c="red">
            {commands.submissionError}
          </Text>
        )}
        {executionAttention.error && (
          <Text role="alert" size="sm" c="red">
            {executionAttention.error}
          </Text>
        )}
        <SessionComposer
          showInput={showInput}
          drafts={drafts}
          canSend={canSend}
          running={running}
          activeTurn={activeTurn}
          resumeControl={resumeControl}
          composerPlaceholder={composerPlaceholder}
          onSubmit={commands.submitInput}
          onInterrupt={(id) => void commands.interruptTurn(id)}
          activity={
            <Stack className="agentplane-composer-activity" align="flex-end" gap={0}>
              <AutosuspendHint
                sessionId={sessionId}
                hint={environmentAutosuspend}
                className="agentplane-composer-autosuspend"
              />
              <ModelActivityHint
                at={lastModelActivityAt}
                age={activityAge}
                idleSince={confirmedIdle ? idleSince : null}
                className="agentplane-composer-model-activity"
              />
            </Stack>
          }
        >
          <Group className="agentplane-composer-settings" gap="xs" wrap="nowrap">
            {modelSettings(false)}
          </Group>
          <Button
            className="agentplane-composer-settings-mobile"
            variant="default"
            fw={400}
            px="sm"
            disabled={!canSend}
            aria-haspopup="dialog"
            aria-label={`Model and effort: ${modelLabel}${appliedEffort ? ` · ${appliedEffort}` : ""}`}
            rightSection={canSend && <IconChevronDown aria-hidden="true" color="var(--mantine-color-dimmed)" />}
            onClick={() => setModelSettingsOpen(true)}
          >
            <span className="agentplane-composer-model-label">{modelLabel}</span>
            {effortOptions.length > 0 && appliedEffort && (
              <span className="agentplane-composer-effort-label"> · {appliedEffort}</span>
            )}
          </Button>
          <Modal
            opened={modelSettingsOpen}
            onClose={() => setModelSettingsOpen(false)}
            title="Model and effort"
            closeButtonProps={{ "aria-label": "Close model settings" }}
            centered
            size="sm"
          >
            <Stack gap="sm">{modelSettings(true)}</Stack>
          </Modal>
          <TopbarActions>
            {!sessionItem.historical && (
              <>
                <Button size="xs" variant="subtle" visibleFrom="sm" onClick={() => setNotificationsOpen(true)}>
                  Notifications
                </Button>
                <NotificationStatus
                  environment={environmentLabel}
                  sessionIds={[sessionItem.metadata.sessionId]}
                  deletedEnvironmentSessionIds={
                    sessionItem.session?.status?.requiredEnvironment === SessionStatus_RequiredEnvironment.DELETED
                      ? [sessionItem.metadata.sessionId]
                      : []
                  }
                  opened={notificationsOpen}
                  onClose={() => setNotificationsOpen(false)}
                />
              </>
            )}
            <Menu position="bottom-end" withArrow shadow="md">
              <Menu.Target>
                <ActionIcon size="sm" variant="subtle" color="gray" aria-label="More">
                  <IconDotsVertical />
                </ActionIcon>
              </Menu.Target>
              <Menu.Dropdown>
                <Menu.Label style={{ overflowWrap: "anywhere" }}>Session ID: {sessionId}</Menu.Label>
                {sessionItem.historical ? (
                  <Menu.Label>Historical record · no live Session</Menu.Label>
                ) : (
                  <>
                    {/* Always here: the topbar drops the same label when the Session's name leaves it no room. */}
                    <Menu.Label style={{ overflowWrap: "anywhere" }}>Environment: {environmentLabel}</Menu.Label>
                    <Menu.Label>Harness: {harnessLabel(harness)}</Menu.Label>
                  </>
                )}
                <Menu.Divider />
                {!sessionItem.historical && (
                  <Menu.Item hiddenFrom="sm" onClick={() => setNotificationsOpen(true)}>
                    Notifications
                  </Menu.Item>
                )}
                {!sessionItem.historical && <Menu.Item onClick={onOpenDeliveryHistory}>Delivery history</Menu.Item>}
                {!sessionItem.historical && (
                  <Menu.Item
                    color={sessionClosed ? undefined : "red"}
                    leftSection={<SessionBox open={sessionClosed} />}
                    closeMenuOnClick={false}
                    onClick={() => {
                      setAdmissionError(null);
                      setSessionAdmission(sessionId, sessionClosed ? "reopen" : "close").catch((cause: unknown) =>
                        setAdmissionError(displayableError(cause))
                      );
                    }}
                  >
                    {sessionClosed ? "Reopen Session" : "Close Session"}
                  </Menu.Item>
                )}
                {admissionError && (
                  <Menu.Label c="red" style={{ overflowWrap: "anywhere" }}>
                    {admissionError}
                  </Menu.Label>
                )}
                <Menu.Item leftSection={<IconHistory />} onClick={() => openDebug()}>
                  Debug history
                </Menu.Item>
                {traceSearch && (
                  <Menu.Item
                    component="a"
                    href={traceSearchUrl(traceSearch, { kind: "session", id: sessionItem.metadata.sessionId })}
                    target="_blank"
                    rel="noreferrer"
                    leftSection={<GrafanaIcon />}
                  >
                    Session traces Grafana
                  </Menu.Item>
                )}
                {langfuseTraceUrl && (
                  <Menu.Item
                    component="a"
                    href={langfuseTraceUrl}
                    target="_blank"
                    rel="noreferrer"
                    leftSection={<LangfuseIcon />}
                  >
                    {llmTraceScope === "session" ? "Session" : "Identity"} LLM traces Langfuse
                  </Menu.Item>
                )}
                <Menu.Divider />
              </Menu.Dropdown>
            </Menu>
          </TopbarActions>
        </SessionComposer>
      </Stack>
    </RetainedDisclosureProvider>
  );
}

export function SessionConversation(props: SessionConversationProps): JSX.Element {
  const { drafts, delivery, onOpenDeliveryHistory } = props;
  const { window: shown, error } = useSessionHistorySync().useHistory();
  // A stopped window is not following the Session at all, and its alert says so.
  const stream = useOptionalStreamStatus("Session", shown !== null && shown.error === null ? shown.connection : null);
  const [waiting, setWaiting] = useState(() => ({ sessionId: props.sessionId, since: streamRegistry.now() }));
  if (waiting.sessionId !== props.sessionId) setWaiting({ sessionId: props.sessionId, since: streamRegistry.now() });
  if (!shown) {
    return (
      <>
        <DeliveryHistoryFallback onOpen={onOpenDeliveryHistory} />
        {error ? (
          <p role="alert">Session sync failed: {error}</p>
        ) : (
          <Placeholder waitingFor="Session" since={waiting.since} shape="lines" count={6} />
        )}
        <OutstandingDispatchCommands
          delivery={delivery}
          items={inlineDispatches(delivery)}
          onOpenDeliveryHistory={onOpenDeliveryHistory}
        />
        {props.showInput && <DraftOnlyComposer drafts={drafts} />}
      </>
    );
  }
  return (
    <>
      {error && <p role="alert">Session sync failed: {error}; showing the current window and retrying.</p>}
      {shown.error && (
        <p role="alert">
          Session synchronization stopped: {shown.error}. Retrying automatically; the rows shown may be out of date.{" "}
          <button onClick={shown.retry}>Retry now</button>
        </p>
      )}
      <ConversationBody {...props} history={shown} stream={stream} />
    </>
  );
}
