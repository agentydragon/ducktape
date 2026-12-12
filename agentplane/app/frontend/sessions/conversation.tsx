import type { EnvironmentDescriptor } from "../../../environments/v1/environment_service_pb";
import {
  SessionStatus_Admission,
  SessionStatus_RequiredEnvironment,
} from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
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
import type { LangfuseSearchSettings, ModelOption, TraceSearchSettings } from "../../app_service_pb";
import { setSessionAdmission, type ThreadView } from "./client";
import { Operation } from "../../../proto/command_pb";
import { HarnessAttachment_State } from "../../../harness_host/harness_host_pb";
import { Harness, SetupState } from "../../../proto/session_pb";
import { IconChevronDown, IconDotsVertical, IconHistory, SessionBox } from "../ui/icons";
import { type JSX, useCallback, useEffect, useState } from "react";
import { Link } from "react-router";

import { displayableError } from "../transport/client";
import { attachedHarness, harnessBehavior } from "./harness_behavior";
import { harnessLabel, modelsForHarness } from "./model_catalog";
import { listModels } from "../app_config/client";
import { langfuseSandboxTraceUrl, langfuseSessionTraceUrl } from "../observability/langfuse_search";
import { traceSearchUrl } from "../observability/trace_search";
import { useThreadSync, type ThreadWindow } from "./thread_sync";
import {
  ThreadCommandOutcome,
  ThreadFeedStatus,
  type ThreadEntity,
} from "../../../history_service/api/history/history_service_pb";
import { historyRows } from "./history_rows";
import { useRequiredThreadsLive } from "./live";
import { sandboxInventoryFresh, useRequiredSandboxesLive } from "../sandboxes/live";
import { useOptionalStreamStatus } from "../transport/stream_status";
import { RetainedDisclosureProvider } from "../../../../util/frontend/transcript/retained_disclosures";
import { pendingSentMessage } from "./thread_cards";
import {
  PendingInputMessages,
  LocalControlCommands,
  OutstandingDispatchCommands,
  executionFailureProgress,
  inlineDispatches,
  receiptProgress,
  selectedHistoryCommands,
  type LocalNotice,
} from "./thread_commands";
import { useThreadCommands } from "./command_delivery";
import { sameCommand } from "./local_commands";
import { useDispatchOriginals } from "./delivery_notice";
import {
  executionNotice,
  isDeliveryIssue,
  matchingLocalIssue,
  useNoticeAcknowledgements,
} from "./command_notice_attention";
import type { ThreadDeliveryState } from "./thread_delivery";
import { useOpenChronologicalDebug } from "./chronological_debug";
import { observedSession, sessionActivityFresh, threadStatusFromSnapshot } from "./thread_status";
import { timestampLabel } from "./thread_presentation";
import { isoTime, timeAgo } from "../ui/format_time";
import { TimeAgo, useNow } from "../ui/time_ago";
import { AUTOSUSPEND_BLOCKER_LABELS, autosuspendHint } from "./sandbox_autosuspend";
import { NotificationStatus } from "../notifications/notification_status";
import { DeliveryHistoryFallback } from "./command_delivery_history";
import { TopbarActions } from "../shell/topbar";

import { DraftOnlyComposer, ThreadComposer, type ThreadComposerProps } from "./composer";
import { VirtualizedHistory } from "./virtualized_history";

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
          ? `${isoTime(at)} · Inferred from model-originated Thread events, not a measured provider request or cache hit`
          : "No model-originated Thread event observed; provider requests are not measured here"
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
  threadId,
}: {
  hint: ReturnType<typeof autosuspendHint>;
  className: string;
  threadId: string;
}): JSX.Element | null {
  const live = useRequiredThreadsLive();
  if (!hint) return null;
  const title = "Autosuspend waits until all sessions on this Sandbox are idle; new work resets the timer.";
  if (hint.blockers?.length) {
    const sibling = hint.blockers.find((blocker) => blocker.sessionId && blocker.sessionId !== threadId);
    const siblingId = sibling?.sessionId;
    const sessionName = (id: string) =>
      live.snapshot?.threads.find((thread) => thread.metadata.threadId === id)?.metadata.name ||
      `Session ${id.slice(0, 8)}`;
    return (
      <Text component="div" className={className} size="xs" c="dimmed" style={{ overflowWrap: "anywhere" }}>
        {siblingId && (
          <>
            {"Sandbox in active use by "}
            <Anchor component={Link} to={`/threads/${encodeURIComponent(siblingId)}`} size="xs">
              {sessionName(siblingId)}
            </Anchor>
            {" · "}
          </>
        )}
        <Popover position="top-end" width={320} withinPortal>
          <Popover.Target>
            <UnstyledButton aria-label="Show autosuspend blockers" title="Show what keeps this Sandbox busy">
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
                      <Anchor component={Link} to={`/threads/${encodeURIComponent(blocker.sessionId)}`} size="sm">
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

interface ConversationBodyProps {
  drafts: ThreadComposerProps["drafts"];
  threadId: string;
  entities: ThreadEntity[];
  thread: ThreadView;
  history: Pick<ThreadWindow, "olderAvailable" | "loadingOlder" | "loadOlder" | "connection" | "caughtUp" | "error">;
  available: boolean;
  canQueueCommands: boolean;
  canResumeSandbox: boolean;
  composerPlaceholder: string;
  onResumeSandbox: () => void;
  onOpenDeliveryHistory: () => void;
  traceSearch: TraceSearchSettings | null;
  langfuseSearch: LangfuseSearchSettings | null;
  sandbox?: EnvironmentDescriptor;
  delivery: ThreadDeliveryState;
}

function ConversationBody({
  threadId,
  drafts,
  entities,
  thread,
  history,
  available,
  canQueueCommands,
  canResumeSandbox,
  composerPlaceholder,
  onResumeSandbox,
  onOpenDeliveryHistory,
  traceSearch,
  langfuseSearch,
  sandbox,
  delivery,
}: ConversationBodyProps): JSX.Element {
  const now = useNow();
  const summary = thread.summary;
  const attachment = summary.attached;
  const spec = attachment?.spec;
  const sandboxName = summary.sandbox?.name ?? "";
  const sandboxUID = summary.sandbox?.uid;
  const lastModelActivityAt = timestampLabel(summary.lastModelActivityAt);
  const idleSince = timestampLabel(summary.idleSince);
  const activityAge = modelActivityAge(lastModelActivityAt, now);
  const [notificationsOpen, setNotificationsOpen] = useState(false);
  const [admissionError, setAdmissionError] = useState<string | null>(null);
  const sessionClosed = thread.session?.status?.admission === SessionStatus_Admission.CLOSED;
  const sync = useThreadSync().useThread();
  const commands = useThreadCommands(thread, entities, delivery);
  const onInputEchoLoaded = useCallback(
    (commandId: string) => commands.store.acknowledgeEcho(commandId),
    [commands.store]
  );
  const openDebug = useOpenChronologicalDebug();
  const view = entities.find((row) => row.entity.case === "viewState");
  const controls = view?.entity.case === "viewState" ? view.entity.value.controls : null;
  const operational = view?.entity.case === "viewState" ? view.entity.value.operational : null;
  const syncWritable = sync.window?.caughtUp === true && sync.window.error === null;
  const threadsLive = useRequiredThreadsLive();
  const activityFresh = sessionActivityFresh(threadsLive);
  const snapshotThread = threadsLive.snapshot?.threads.find((candidate) => candidate.metadata.threadId === threadId);
  const observed = observedSession(snapshotThread, activityFresh);
  const setup = observed?.host.value?.setup;
  const threadCanAcceptInput =
    syncWritable &&
    !thread.historical &&
    !thread.metadata.archived &&
    setup !== SetupState.FAILED &&
    setup !== SetupState.INTERRUPTED &&
    operational?.status !== ThreadFeedStatus.FAILED &&
    !(observed?.host.case === "centralSamplerV1" && observed.host.value.blocked);
  const running =
    available &&
    threadCanAcceptInput &&
    observed !== undefined &&
    (observed.host.case === "centralSamplerV1" ||
      observed.host.value?.harness?.state === HarnessAttachment_State.ATTACHED);
  // Dispatcher admission does not require a running native harness or a current observation.
  const canSend = threadCanAcceptInput && (available || canQueueCommands);
  const activeTurn = observed?.activeTurnId || null;
  const sandboxesLive = useRequiredSandboxesLive();
  const inventoryFresh = sandboxInventoryFresh(sandboxesLive);
  const currentSandbox = sandboxesLive.snapshot?.find(
    (candidate) =>
      !thread.historical &&
      Boolean(sandboxUID) &&
      candidate.target?.name === sandboxName &&
      candidate.target.uid === sandboxUID
  );
  const status = threadStatusFromSnapshot(snapshotThread, activityFresh);
  const confirmedIdle = status.kind === "idle" || status.kind === "turn_error";
  const harness = attachedHarness(attachment);
  const { llmTraceScope } = harnessBehavior(harness);
  const sandboxAutosuspend = autosuspendHint(currentSandbox, inventoryFresh, now);
  const [modelOptions, setModelOptions] = useState<ModelOption[]>([]);
  const [modelError, setModelError] = useState<string | null>(null);
  const selectedModel = controls?.appliedModel ?? spec?.model;
  const effortOptions = modelOptions.find((option) => option.model === selectedModel)?.reasoningEfforts ?? [];
  const [modelSettingsOpen, setModelSettingsOpen] = useState(false);
  const appliedModel = controls?.appliedModel ?? null;
  const appliedEffort = controls?.appliedReasoningEffort ?? spec?.reasoningEffort ?? null;
  const modelPlaceholder =
    sync.window?.error || operational?.status === ThreadFeedStatus.FAILED
      ? "Model unavailable"
      : !sync.window?.caughtUp
        ? "Catching up…"
        : "Model";
  const modelData = modelOptions.map((option) => ({ value: option.model, label: option.displayName }));
  const modelLabel =
    modelData.find((option) => option.value === appliedModel)?.label ?? appliedModel ?? modelPlaceholder;
  const modelSettings = (inDialog: boolean): JSX.Element => (
    <>
      <Select
        aria-label="Model"
        label={inDialog ? "Model" : undefined}
        className={inDialog ? undefined : "agentplane-composer-model"}
        comboboxProps={inDialog ? { zIndex: 210 } : undefined}
        data={modelData}
        value={appliedModel}
        placeholder={modelPlaceholder}
        disabled={!canSend}
        onChange={(model) => model && commands.changeModel(model)}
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
          onChange={(effort) => effort && commands.changeReasoningEffort(effort)}
        />
      )}
    </>
  );

  useEffect(() => {
    // Unknown until the Thread's summary folds a runner attachment; no model fits it yet.
    if (harness === undefined || harness === Harness.UNSPECIFIED) {
      setModelOptions([]);
      return;
    }
    let active = true;
    void listModels().then(
      (catalog) => {
        if (active) setModelOptions(modelsForHarness(catalog, harness));
      },
      (reason: unknown) => {
        if (active) setModelError(displayableError(reason));
      }
    );
    return () => {
      active = false;
    };
  }, [harness]);
  const confirmedIds = new Set(
    entities.flatMap((row) => (row.entity.case === "confirmedInput" ? row.entity.value.originCommandIds : []))
  );
  const localCommands = commands.local.commands;
  const deliveryAttention = delivery.attention;
  const inline = inlineDispatches(delivery);
  // Invite History to surface the older exact IDs before showing a second representation.
  useThreadSync().useCommandRows(inline.map((item) => item.commandId));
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
      !matchingLocalIssue(command, threadId, [issue])
      ? [id]
      : [];
  });
  const localOriginals = useDispatchOriginals(delivery.readReceipts, uncertainLocalIds);
  const localNotice: LocalNotice = (command) => {
    const id = command.command.commandId;
    const exact = matchingLocalIssue(command, threadId, deliveryAttention.issues);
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
  const localSendRows = useThreadSync().useCommandRows(
    localCommands
      .filter(({ command }) => command.operation.case === "submitInput")
      .map(({ command }) => command.commandId)
  );
  const projectedCommands = new Map(
    [...localSendRows, ...entities].filter((row) => row.entity.case === "command").map((row) => [row.entityId, row])
  );
  const executionFailures = Array.from(projectedCommands.values()).flatMap((row) => executionNotice(row) ?? []);
  const executionAttention = useNoticeAcknowledgements(threadId, executionFailures);
  const dismissedExecutionIds = new Set(
    executionFailures
      .filter((notice) => executionAttention.state(notice).acknowledged)
      .map((notice) => notice.commandId)
  );
  const rows = historyRows(
    entities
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
      .sort((left, right) => (left.cursor < right.cursor ? -1 : left.cursor > right.cursor ? 1 : 0))
  );
  const projectedProgress = new Map<string, JSX.Element | null>(
    inline
      .filter((item) => {
        const entity = projectedCommands.get(item.commandId)?.entity;
        return (
          entity?.case === "command" &&
          entity.value.outcome === ThreadCommandOutcome.PENDING &&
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
      const progress = executionFailureProgress(row, executionAttention);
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
  const commandTail = (
    <Stack gap="xs">
      <PendingInputMessages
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
      <OutstandingDispatchCommands
        delivery={delivery}
        items={inline.filter((item) => !historyIds.has(item.commandId) && !localIds.has(item.commandId))}
        onOpenDeliveryHistory={onOpenDeliveryHistory}
      />
      {!history.caughtUp && !history.error && history.connection.phase !== "reconnecting" && (
        <Text role="status" size="sm" c="dimmed" data-thread-catchup="true">
          {entities.length > 0 ? "Showing saved messages. Checking for updates…" : "Catching up thread…"}
        </Text>
      )}
      <Stack className="agentplane-thread-tail-activity" gap={0}>
        <AutosuspendHint threadId={threadId} hint={sandboxAutosuspend} className="agentplane-thread-tail-autosuspend" />
        <ModelActivityHint
          at={lastModelActivityAt}
          age={activityAge}
          idleSince={confirmedIdle ? idleSince : null}
          className="agentplane-thread-tail-model-activity"
        />
      </Stack>
    </Stack>
  );

  return (
    <RetainedDisclosureProvider>
      <Stack style={{ flex: 1, minHeight: 0 }} data-projection-cursor={view?.revisionCursor.toString()}>
        <VirtualizedHistory
          threadId={threadId}
          rows={rows}
          inputEchoes={inputEchoes}
          onInputEchoLoaded={onInputEchoLoaded}
          tail={commandTail}
          projectedProgress={projectedProgress}
          running={running}
          activeTurn={activeTurn}
          history={history}
        />
        {operational?.feedError && (
          <Text role="alert" c="red">
            {operational.feedError.cursor === undefined
              ? `Projection failed: ${operational.feedError.message}. Showing verified history through event ${operational.lastVerifiedCursor}.`
              : `Rejected event ${operational.feedError.cursor}: ${operational.feedError.message}. Showing verified history through event ${operational.lastVerifiedCursor}.`}
          </Text>
        )}
        {commands.local.dispatchWatchError && (
          <Text role="alert" size="sm" c="red" style={{ overflowWrap: "anywhere" }}>
            Command delivery updates disconnected. Queued or delivering states may be out of date while reconnecting.
            <Text component="span" inherit display="block">
              {commands.local.dispatchWatchError}
            </Text>
          </Text>
        )}
        {commands.local.dispatchWatchCoverageLost && (
          <Text role="alert" c="red">
            Some earlier delivery updates or deletions may be missing because deletion records expired. Check thread
            history for command outcomes.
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
        <ThreadComposer
          drafts={drafts}
          canSend={canSend}
          running={running}
          activeTurn={activeTurn}
          canResumeSandbox={canResumeSandbox}
          composerPlaceholder={composerPlaceholder}
          onResumeSandbox={onResumeSandbox}
          onSubmit={commands.submitInput}
          onInterrupt={commands.interruptTurn}
          activity={
            <Stack className="agentplane-composer-activity" align="flex-end" gap={0}>
              <AutosuspendHint
                threadId={threadId}
                hint={sandboxAutosuspend}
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
            rightSection={
              canSend && <IconChevronDown size={14} aria-hidden="true" color="var(--mantine-color-dimmed)" />
            }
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
            {!thread.historical && (
              <>
                <Button size="xs" variant="subtle" visibleFrom="sm" onClick={() => setNotificationsOpen(true)}>
                  Notifications
                </Button>
                <NotificationStatus
                  sandbox={sandboxName}
                  sessionIds={[thread.metadata.threadId]}
                  deletedEnvironmentSessionIds={
                    thread.session?.status?.requiredEnvironment === SessionStatus_RequiredEnvironment.DELETED
                      ? [thread.metadata.threadId]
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
                  <IconDotsVertical size={16} />
                </ActionIcon>
              </Menu.Target>
              <Menu.Dropdown>
                <Menu.Label style={{ overflowWrap: "anywhere" }}>Thread ID: {threadId}</Menu.Label>
                {thread.historical ? (
                  <Menu.Label>Historical record · no live Session</Menu.Label>
                ) : (
                  <>
                    {/* Always here: the topbar drops the same label when the thread's name leaves it no room. */}
                    <Menu.Label style={{ overflowWrap: "anywhere" }}>Sandbox: {sandboxName}</Menu.Label>
                    <Menu.Label>Harness: {harnessLabel(harness)}</Menu.Label>
                  </>
                )}
                <Menu.Divider />
                {!thread.historical && (
                  <Menu.Item hiddenFrom="sm" onClick={() => setNotificationsOpen(true)}>
                    Notifications
                  </Menu.Item>
                )}
                {!thread.historical && <Menu.Item onClick={onOpenDeliveryHistory}>Delivery history</Menu.Item>}
                {!thread.historical && (
                  <Menu.Item
                    color={sessionClosed ? undefined : "red"}
                    leftSection={<SessionBox open={sessionClosed} size={15} />}
                    closeMenuOnClick={false}
                    onClick={() => {
                      setAdmissionError(null);
                      setSessionAdmission(threadId, sessionClosed ? "reopen" : "close").catch((cause: unknown) =>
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
                <Menu.Item leftSection={<IconHistory size={15} />} onClick={() => openDebug()}>
                  Debug history
                </Menu.Item>
                {traceSearch && (
                  <Menu.Item
                    component="a"
                    href={traceSearchUrl(traceSearch, { kind: "session", id: thread.metadata.threadId })}
                    target="_blank"
                    rel="noreferrer"
                  >
                    Find Thread traces in Grafana
                  </Menu.Item>
                )}
                {langfuseSearch && (sandbox || llmTraceScope === "session") && (
                  <Menu.Item
                    component="a"
                    href={
                      llmTraceScope === "session"
                        ? langfuseSessionTraceUrl(langfuseSearch, thread.metadata.threadId)
                        : langfuseSandboxTraceUrl(langfuseSearch, {
                            namespace: sandbox!.executionAccount?.account?.namespace ?? "",
                            serviceAccount: sandbox!.executionAccount?.account?.name ?? "",
                          })
                    }
                    target="_blank"
                    rel="noreferrer"
                  >
                    {llmTraceScope === "session" ? "Session" : "Sandbox"} LLM traces in Langfuse
                  </Menu.Item>
                )}
                <Menu.Divider />
              </Menu.Dropdown>
            </Menu>
          </TopbarActions>
        </ThreadComposer>
      </Stack>
    </RetainedDisclosureProvider>
  );
}

export interface ThreadConversationProps {
  drafts: ThreadComposerProps["drafts"];
  threadId: string;
  thread: ThreadView;
  available: boolean;
  canQueueCommands: boolean;
  canResumeSandbox: boolean;
  composerPlaceholder: string;
  onResumeSandbox: () => void;
  onOpenDeliveryHistory: () => void;
  traceSearch: TraceSearchSettings | null;
  langfuseSearch: LangfuseSearchSettings | null;
  sandbox?: EnvironmentDescriptor;
  delivery: ThreadDeliveryState;
}

export function ThreadConversation({
  threadId,
  drafts,
  thread,
  available,
  canQueueCommands,
  canResumeSandbox,
  composerPlaceholder,
  onResumeSandbox,
  onOpenDeliveryHistory,
  traceSearch,
  langfuseSearch,
  sandbox,
  delivery,
}: ThreadConversationProps): JSX.Element {
  const { window: shown, error } = useThreadSync().useThread();
  // A stopped window is not following the thread at all, and its alert says so.
  useOptionalStreamStatus("Thread", shown !== null && shown.error === null ? shown.connection : null);
  if (!shown) {
    return (
      <>
        <DeliveryHistoryFallback onOpen={onOpenDeliveryHistory} />
        {error ? <p role="alert">Thread sync failed: {error}</p> : <p role="status">Loading thread…</p>}
        <OutstandingDispatchCommands
          delivery={delivery}
          items={inlineDispatches(delivery)}
          onOpenDeliveryHistory={onOpenDeliveryHistory}
        />
        <DraftOnlyComposer drafts={drafts} />
      </>
    );
  }
  return (
    <>
      {error && <p role="alert">Thread sync failed: {error}; showing the current window and retrying.</p>}
      {shown.connection.phase === "reconnecting" && !shown.error && (
        <Text role="status" size="sm" c="red">
          History sync failed{shown.connection.lastError ? `: ${shown.connection.lastError}` : ""}; retrying…
        </Text>
      )}
      {shown.error && (
        <p role="alert">
          Thread synchronization stopped: {shown.error}. Retrying automatically; the rows shown may be out of date.{" "}
          <button onClick={shown.retry}>Retry now</button>
        </p>
      )}
      <ConversationBody
        threadId={threadId}
        drafts={drafts}
        entities={shown.rows}
        thread={thread}
        history={shown}
        available={available}
        canQueueCommands={canQueueCommands}
        canResumeSandbox={canResumeSandbox}
        composerPlaceholder={composerPlaceholder}
        onOpenDeliveryHistory={onOpenDeliveryHistory}
        onResumeSandbox={onResumeSandbox}
        traceSearch={traceSearch}
        langfuseSearch={langfuseSearch}
        sandbox={sandbox}
        delivery={delivery}
      />
    </>
  );
}
