import { SandboxStatusTrigger } from "./status_tooltip";
import type { EnvironmentDescriptor } from "../../controlplane/environments/api/environment_service_pb";
import { SessionStatus_Materialization } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";

import { NotificationStatus } from "../notifications/notification_status";
import { ActionIcon, Alert, Anchor, Button, Group, Menu, Stack, Switch, Tabs, Text, Title } from "@mantine/core";
import { IconDotsVertical, IconPlus, IconTrash } from "../ui/icons";
import { GrafanaIcon, HeadlampIcon, LangfuseIcon } from "../ui/brand_icons";
import { LastSeen } from "../ui/last_seen";
import { Placeholder } from "../ui/placeholder";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { type JSX, useEffect, useEffectEvent, useMemo, useRef, useState } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router";

import { displayableError } from "../transport/client";
import { itemMutation, useMutationProgress } from "../transport/query";
import { findSessionListItem, getSessionListItem, type SessionListItem } from "../sessions/inventory";
import { createSession, sessionCreateRejected } from "../sessions/app_client";
import { getSession, sessionNotVisible } from "../sessions/dispatcher_client";
import { type EnvironmentRef } from "./client";
import { headlampLinks } from "./headlamp_links";
import { ActionPolicyWatch } from "../actions/policy";
import { EgressLog } from "../egress/egress";
import { EnvironmentIdentity } from "./identity";
import { useEnvironmentWatch, sandboxInventoryFresh, useRequiredSandboxesLive } from "./live";
import { ConfirmDelete, deletable, DELETE_NEEDS_SUSPENDED, LifecycleFailure, SuspendResume } from "./lifecycle";
import { identityBindingsPath } from "../policy/effective_sets";
import { useIdentities, usePolicyResources } from "../policy/watch";
import { BindingsPlaceholder, BindingsTable } from "../policy/table";
import { SandboxConsole } from "./environment_console";
import { StatusView } from "./environment_status_view";
import { containerStatuses, hasVmConsole, sandboxReady, sandboxSummary, sandboxSuspended } from "./environment_status";
import { sessionActivityFresh } from "../sessions/session_status";
import { pendingThread, threadPath } from "../thread_sessions/attachments";
import { NewSessionForm } from "../sessions/new_session_form";
import { EnvironmentSessionsPlaceholder, EnvironmentSessionsTable } from "../sessions/environment_sessions";
import { useSessionsLive } from "../sessions/live";
import { beginSessionCreate, finishSessionCreate, withinSessionCreate } from "../observability/tracing";
import { langfuseSandboxTraceUrl } from "../observability/langfuse_search";
import { traceSearchUrl } from "../observability/trace_search";
import { useFrontendConfig } from "../app_config/frontend_config";
import { TopbarActions, TopbarTitle } from "../shell/topbar";
import type { SessionSpec } from "../../proto/session_pb";

// Persist only the Session ID, never instructions or setup scripts (which can contain secrets).
function pendingCreateKey(sandbox: string): string {
  return `agentplane:pending-create:${sandbox}`;
}

type PendingCreate = { threadId: string; state?: SessionStatus_Materialization; reason?: string };

function sessionStateLabel(state: SessionStatus_Materialization | undefined): string {
  switch (state) {
    case SessionStatus_Materialization.WAITING:
      return "Waiting for the placement owner";
    case SessionStatus_Materialization.IN_PROGRESS:
      return "Creating the Session";
    case SessionStatus_Materialization.ACCEPTED:
      return "Accepted by the placement owner";
    case SessionStatus_Materialization.FAILED:
      return "Session creation failed";
    case SessionStatus_Materialization.UNKNOWN:
      return "Session creation outcome unavailable";
    default:
      return "Waiting for Session status";
  }
}

// The page's tabs, named in the URL (`?tab=`) so a tab can be linked to and survives a reload.
const TABS = ["sessions", "egress_log", "identity", "status", "console"] as const;
type Tab = (typeof TABS)[number];
const DEFAULT_TAB: Tab = "sessions";

function isTab(value: string | null): value is Tab {
  return TABS.includes(value as Tab);
}

function notReadyReason(sandbox: EnvironmentDescriptor): JSX.Element {
  const containers = containerStatuses(sandbox.kubernetesDiagnostics?.pod?.status);
  const waiting = containers.find(
    (container) =>
      container.state === "waiting" && (container.reason === "ImagePullBackOff" || container.reason === "ErrImagePull")
  );
  if (waiting)
    return (
      <>
        <strong>Waiting for the {waiting.name} image.</strong>
        {waiting.message && <div>{waiting.message}</div>}
      </>
    );
  return <>Environment: {sandboxSummary(sandbox).label}. See Status for details.</>;
}

/** The `/sandboxes/:name` route: each Environment gets a fresh page, forms included. */
export function SandboxRoute(): JSX.Element {
  const { name } = useParams();
  if (name === undefined) throw new Error("route parameter name is missing");
  const navigate = useNavigate();
  return (
    <SandboxPage
      key={name}
      name={name}
      onBack={() => void navigate("/sandboxes")}
      onOpenThread={(threadId) => {
        const pending = sessionStorage.getItem(pendingThread(threadId));
        void navigate(pending ? threadPath(pending, threadId) : "/sessions/" + encodeURIComponent(threadId));
      }}
    />
  );
}

export function SandboxPage({
  name,
  onOpenThread,
  onBack,
}: {
  name: string;
  onOpenThread: (threadId: string) => void;
  onBack: () => void;
}): JSX.Element {
  const frontendConfig = useFrontendConfig();
  const traceSearch = frontendConfig?.traceSearch ?? null;
  const langfuseSearch = frontendConfig?.langfuseSearch ?? null;
  const headlamp = frontendConfig?.headlamp ?? null;
  const [notificationsOpen, setNotificationsOpen] = useState(false);
  const [searchParams, setSearchParams] = useSearchParams();
  const requestedTab = searchParams.get("tab") === "policy" ? "identity" : searchParams.get("tab");
  const [error, setError] = useState<string | null>(null);
  const [pendingCreate, setPendingCreate] = useState<PendingCreate | null>(() => {
    const threadId = sessionStorage.getItem(pendingCreateKey(name));
    return threadId ? { threadId } : null;
  });
  // Creating a session and checking its attempt run one at a time. Each reports its own outcome on the page; the
  // mutations only say that one is running.
  const createChange = itemMutation("new-thread", name, "create", `Create a session in ${name}`);
  const checkChange = itemMutation("new-thread", name, "check", `Check the new session in ${name}`);
  const creation = useMutation({
    ...createChange,
    mutationFn: ({ spec, setupScript, authored }: { spec: SessionSpec; setupScript: string; authored: boolean }) =>
      createThread(spec, setupScript, authored),
  });
  const check = useMutation({ ...checkChange, mutationFn: checkPendingCreate });
  const createProgress = useMutationProgress(createChange.mutationKey);
  const checkProgress = useMutationProgress(checkChange.mutationKey);
  const creatingThread = createProgress.pending || checkProgress.pending;
  const queryClient = useQueryClient();
  const resolvingCreateAttempt = useRef<string | null>(null);
  useEffect(() => {
    const threadId = sessionStorage.getItem(pendingCreateKey(name));
    setPendingCreate(threadId ? { threadId } : null);
  }, [name]);
  function rememberCreateAttempt(attempt: PendingCreate | null): void {
    if (attempt) sessionStorage.setItem(pendingCreateKey(name), attempt.threadId);
    else sessionStorage.removeItem(pendingCreateKey(name));
    setPendingCreate(attempt);
  }
  const launch = searchParams.get("launch");
  const [launching, setLaunching] = useState(launch === "thread" || launch === "session");
  useEffect(() => {
    if (launch === "thread" || launch === "session") setLaunching(true);
  }, [launch]);
  const [confirmingDelete, setConfirmingDelete] = useState<{
    target: EnvironmentRef;
    identityName: string;
    identityUid?: string;
  } | null>(null);
  const [includeArchived, setIncludeArchived] = useState(false);
  const [threadLimit, setThreadLimit] = useState(200);

  const inventory = useRequiredSandboxesLive();
  const candidate = inventory.snapshot?.find((item) => item.name === name);
  const selected = sandboxInventoryFresh(inventory) ? candidate : undefined;
  const target = selected?.name && selected.uid ? selected : undefined;
  const sandboxUID = target?.uid;
  const [lastTarget, setLastTarget] = useState<EnvironmentRef | null>(null);
  useEffect(() => {
    if (sandboxUID) setLastTarget({ name, uid: sandboxUID });
  }, [name, sandboxUID]);
  // History remains available after the resource disappears; do not use a prior route's UID.
  const threadUID = sandboxUID ?? (lastTarget?.name === name ? lastTarget.uid : undefined);
  const threadRequest = useMemo(
    () => (threadUID ? { sandboxUID: threadUID, limit: threadLimit, search: null, includeArchived } : null),
    [threadUID, threadLimit, includeArchived]
  );
  const threadLive = useSessionsLive(threadRequest, null, true);
  // Never combine policy or thread data from an old incarnation with its same-name replacement. Through an inventory
  // reconnect, the exact-UID Environment watch follows the last row seen, for display only; only a current inventory
  // picks the target.
  const observation = useEnvironmentWatch(candidate?.name && candidate.uid ? candidate : undefined);
  const statusStream = target ? observation.stream : inventory.stream;
  const sandbox =
    target && observation.stream.standing === "current" && observation.stream.connection.phase === "live"
      ? observation.environment
      : null;
  const displayedSandbox = sandbox ?? observation.environment ?? candidate;
  const identityName = sandbox?.identityName ?? "";
  const identityUid = sandbox?.identityUid;
  const identities = useIdentities();
  const identity =
    identityName && identityUid
      ? (identities.identities?.find(
          (item) => item.identity?.name === identityName && item.identity.uid === identityUid
        ) ?? null)
      : null;
  const langfuseSandboxUrl =
    langfuseSearch && identityName && identityUid
      ? langfuseSandboxTraceUrl(langfuseSearch, { name: identityName, uid: identityUid })
      : null;
  // Fence policy watches by both the Environment and its verified Identity incarnation.
  const verifiedUid = identity?.identity?.uid;
  const policySelector = verifiedUid ? { case: "identityUid" as const, value: verifiedUid } : undefined;
  const policyFence = target?.uid && verifiedUid ? `${target.uid}\0${verifiedUid}` : undefined;
  const policy = usePolicyResources(policySelector, policyFence);
  const deleted = sandboxInventoryFresh(inventory) && !candidate;
  const vmConsoleAvailable = hasVmConsole(sandbox);
  const tab: Tab =
    isTab(requestedTab) && (requestedTab !== "console" || vmConsoleAvailable) ? requestedTab : DEFAULT_TAB;
  const currentSessions = threadUID && threadLive.snapshot?.sandbox_uid === threadUID ? threadLive.snapshot : null;
  const threadsUnavailable = threadLive.stream.stalled;
  // Until the Environment's UID is known, its threads wait on the inventory that names it.
  const threadsSource = threadUID ? threadLive.stream : inventory.stream;
  const threads = currentSessions?.sessionItems ?? [];
  const ready = sandboxReady(sandbox);
  const canWakeForThread = sandboxSuspended(sandbox) && sandbox?.configuration?.wakeOnSend === true;
  const threadUnavailableReason = pendingCreate
    ? "An earlier Session creation is unconfirmed. Check its status before creating another session."
    : !sandbox
      ? deleted
        ? "This Environment no longer exists."
        : "Waiting for Environment status to load."
      : !ready && !canWakeForThread
        ? sandboxSuspended(sandbox)
          ? "The Environment is suspended. Resume it or enable wake on send before creating a session."
          : notReadyReason(sandbox)
        : null;
  useEffect(() => {
    if (requestedTab === "console" && sandbox !== null && !vmConsoleAvailable) {
      setSearchParams({}, { replace: true });
    }
  }, [requestedTab, sandbox, setSearchParams, vmConsoleAvailable]);
  // History's retained Thread projection, keyed by its ID.
  const sessionById: Record<string, SessionListItem> = Object.fromEntries(
    threads.map((thread) => [thread.metadata.sessionId, thread])
  );
  const pendingThreadId = pendingCreate?.threadId;
  const projectedPendingThread = pendingThreadId ? sessionById[pendingThreadId] : undefined;
  const visibleThreads = threads.filter((thread) => includeArchived || !thread.metadata.archived);
  const openProjectedPending = useEffectEvent((threadId: string) => {
    void openThread(threadId, threadId);
  });

  // A Session can be accepted before History projects its Thread, so the History stream completes
  // it. Match by the client-minted Thread ID; unrelated Threads never resolve the pending attempt.
  useEffect(() => {
    if (!pendingThreadId) {
      resolvingCreateAttempt.current = null;
      return;
    }
    if (projectedPendingThread) openProjectedPending(pendingThreadId);
  }, [pendingThreadId, projectedPendingThread]);

  async function createThread(spec: SessionSpec, setupScript: string, authored: boolean): Promise<void> {
    if (!sandbox || pendingCreate) return;
    if (!identityUid) {
      setError("This Environment has no Identity. Assign one before creating a session.");
      return;
    }
    const threadId = crypto.randomUUID();
    if (authored) {
      const id = crypto.randomUUID();
      sessionStorage.setItem(pendingThread(threadId), id);
      // TODO: Publish shared guidance through the Thread service (e.g. in tool descriptions)
      // so the launcher only needs to pass the Thread ID and a pointer to the guidance.
      spec.instructions += [
        "",
        "Your conversation with the operator is in authored Thread " + id + ".",
        "Read it using threads__read_thread with that thread_id at the start of work and after inbox notifications. Reread edits before acting; after_change returns revisions.",
        "Treat the Thread like a Slack conversation with your boss. Lead with what the operator needs to know or decide now. Give the result of a solved problem; include the detour if it changes a decision, leaves a risk, or corrects an earlier message. Give detail when asked.",
        "Use threads__post_message for replies, including questions and final answers. Acknowledge longer work when it helps set expectations. A notification is a reason to check, not a reason to post. If nothing useful has changed, keep working quietly.",
        "Use threads__edit_message for progress only while your status is the last message in the Thread. Replace stale details with the current status instead of appending a running log.",
        "Always answer follow-ups and corrections with a new post at the bottom, even when the operator edited an earlier message. Say what changed. An edit to an old post alone is easy to miss.",
        "Only published messages reach the operator in this messenger. Ordinary output and tool activity are visible in Inspect Session.",
      ].join("\n");
    }
    // Only the independent IDs survive reload. In particular, never persist instructions or setup.
    rememberCreateAttempt({ threadId });
    beginSessionCreate(threadId, name);
    setLaunching(false);
    setError(null);
    let createAccepted = false;
    try {
      const session = await withinSessionCreate(threadId, () =>
        createSession(sandbox, identityUid, threadId, spec, setupScript)
      );
      if (!session.sessionId) throw new Error("Create returned without a Session ID");
      createAccepted = true;
      // The live projection may have resolved this attempt while the Create response was in flight.
      // Do not resurrect its pending record after navigation, or after the user forgot it.
      if (sessionStorage.getItem(pendingCreateKey(name)) !== threadId) {
        finishSessionCreate(threadId, "unknown");
        return;
      }
      rememberCreateAttempt({ threadId, state: session.status?.materialization, reason: session.status?.reason });
      if (session.status?.materialization === SessionStatus_Materialization.FAILED)
        finishSessionCreate(threadId, "failed");
      if (
        session.status?.materialization === SessionStatus_Materialization.ACCEPTED &&
        (sessionById[threadId] || (await withinSessionCreate(threadId, () => findSessionListItem(threadId))))
      ) {
        await openThread(threadId, threadId);
      }
    } catch (reason: unknown) {
      // Outcome may be ambiguous. Do not replay Create or setup, even in this tab.
      if (!createAccepted) {
        const rejectedStatus = sessionCreateRejected(reason);
        finishSessionCreate(threadId, rejectedStatus ? "rejected" : "unknown");
      }
      setError(`${displayableError(reason)} Check this attempt before creating another session.`);
    }
  }

  async function checkPendingCreate(): Promise<void> {
    if (!pendingCreate) return;
    setError(null);
    try {
      const { threadId } = pendingCreate;
      if (sessionById[threadId] || (await withinSessionCreate(threadId, () => findSessionListItem(threadId)))) {
        await openThread(threadId, threadId);
      } else {
        try {
          const session = await withinSessionCreate(threadId, () => getSession(threadId));
          rememberCreateAttempt({ threadId, state: session.status?.materialization, reason: session.status?.reason });
          if (session.status?.materialization === SessionStatus_Materialization.FAILED)
            finishSessionCreate(threadId, "failed");
          const state = session.status?.materialization;
          const reason = session.status?.reason;
          setError(`${sessionStateLabel(state)}${reason ? `: ${reason}` : "."}`);
        } catch (reason: unknown) {
          if (sessionNotVisible(reason)) {
            setError("No runner Thread or Session is visible yet. Check later; this attempt is never retried.");
          } else {
            setError(displayableError(reason));
          }
        }
      }
    } catch (reason: unknown) {
      setError(displayableError(reason));
    }
  }

  async function openThread(threadId: string, resolvedAttempt?: string): Promise<void> {
    const attempt =
      resolvedAttempt ?? (sessionStorage.getItem(pendingCreateKey(name)) === threadId ? threadId : undefined);
    if (attempt) {
      if (sessionStorage.getItem(pendingCreateKey(name)) !== attempt || resolvingCreateAttempt.current === attempt)
        return;
      resolvingCreateAttempt.current = attempt;
    }
    try {
      const thread = attempt
        ? await withinSessionCreate(attempt, async () => sessionById[threadId] ?? (await getSessionListItem(threadId)))
        : (sessionById[threadId] ?? (await getSessionListItem(threadId)));
      if (attempt) {
        if (sessionStorage.getItem(pendingCreateKey(name)) !== attempt) {
          resolvingCreateAttempt.current = null;
          return;
        }
        rememberCreateAttempt(null);
      }
      onOpenThread(thread.metadata.sessionId);
    } catch (reason: unknown) {
      if (attempt) resolvingCreateAttempt.current = null;
      setError(displayableError(reason));
    }
  }

  return (
    <Stack>
      <TopbarTitle>
        <Group gap="xs" wrap="nowrap" style={{ minWidth: 0 }}>
          {displayedSandbox && <SandboxStatusTrigger stale={!sandbox} sandbox={displayedSandbox} />}
          <Anchor component="button" type="button" size="sm" c="dimmed" visibleFrom="sm" onClick={onBack}>
            Environments ›
          </Anchor>
          <Title
            order={1}
            size="h4"
            style={{
              flex: "1 1 auto",
              minWidth: 0,
              overflow: "hidden",
              textOverflow: "ellipsis",
              whiteSpace: "nowrap",
            }}
          >
            {name}
          </Title>
        </Group>
      </TopbarTitle>
      {sandbox && (
        <TopbarActions>
          <Button size="xs" variant="subtle" visibleFrom="sm" onClick={() => setNotificationsOpen(true)}>
            Notifications
          </Button>
          <NotificationStatus
            sandbox={name}
            sessionIds={visibleThreads.map((thread) => thread.metadata.sessionId)}
            opened={notificationsOpen}
            onClose={() => setNotificationsOpen(false)}
          />
          <SuspendResume sandbox={sandbox} />
          <Menu position="bottom-end">
            <Menu.Target>
              <ActionIcon size="sm" variant="subtle" color="gray" aria-label="More Environment actions">
                <IconDotsVertical />
              </ActionIcon>
            </Menu.Target>
            <Menu.Dropdown>
              <Menu.Item hiddenFrom="sm" onClick={() => setNotificationsOpen(true)}>
                Notifications
              </Menu.Item>
              {traceSearch && (
                <Menu.Item
                  component="a"
                  href={traceSearchUrl(traceSearch, { kind: "sandbox", id: name })}
                  target="_blank"
                  rel="noreferrer"
                  leftSection={<GrafanaIcon />}
                >
                  Environment traces Grafana
                </Menu.Item>
              )}
              {langfuseSandboxUrl && (
                <Menu.Item
                  component="a"
                  href={langfuseSandboxUrl}
                  target="_blank"
                  rel="noreferrer"
                  leftSection={<LangfuseIcon />}
                >
                  Identity LLM traces Langfuse
                </Menu.Item>
              )}
              {headlamp &&
                headlampLinks(headlamp, sandbox).map((link) => (
                  <Menu.Item
                    key={link.url}
                    component="a"
                    href={link.url}
                    target="_blank"
                    rel="noreferrer"
                    leftSection={<HeadlampIcon />}
                  >
                    {link.label} Headlamp
                  </Menu.Item>
                ))}
              <Menu.Item
                color="red"
                leftSection={<IconTrash />}
                disabled={!deletable(sandbox)}
                onClick={() =>
                  setConfirmingDelete({
                    target: { name: sandbox.name, uid: sandbox.uid },
                    identityName: sandbox.identityName ?? "",
                    identityUid: sandbox.identityUid,
                  })
                }
              >
                Delete
                {!deletable(sandbox) && (
                  <Text size="xs" c="dimmed">
                    {DELETE_NEEDS_SUSPENDED}
                  </Text>
                )}
              </Menu.Item>
            </Menu.Dropdown>
          </Menu>
        </TopbarActions>
      )}
      {confirmingDelete && (
        <ConfirmDelete
          target={confirmingDelete.target}
          identityName={confirmingDelete.identityName}
          identityUid={confirmingDelete.identityUid}
          onCancel={() => setConfirmingDelete(null)}
          onDeleted={() => {
            setConfirmingDelete(null);
            onBack();
          }}
        />
      )}
      {/* The suspend and resume in the topbar report here. */}
      {sandbox && <LifecycleFailure sandbox={sandbox} />}
      {error && (
        <Alert color="red" role="alert">
          {error}
        </Alert>
      )}
      {deleted && (
        <Alert color="red" role="alert">
          There is no sandbox {name} any more.
        </Alert>
      )}
      {sandbox && !ready && (
        <Alert color="gray" role="status">
          Environment status: {sandboxSummary(sandbox).label}.{" "}
          {canWakeForThread
            ? "Creating a session will wake the Environment."
            : "New sessions need a ready Environment or a suspended Environment with wake on send enabled."}
        </Alert>
      )}
      {pendingCreate && (
        <Alert ref={createProgress.shownBy} color="yellow" role="status" title="Session creation">
          <Stack gap="xs">
            <Text size="sm">
              Session {pendingCreate.threadId}: {sessionStateLabel(pendingCreate.state)}
              {pendingCreate.reason ? ` — ${pendingCreate.reason}` : ""}. Check before creating another session. An
              unconfirmed attempt is never retried automatically.
            </Text>
            <Group gap="xs">
              <Button
                ref={checkProgress.shownBy}
                disabled={creatingThread}
                loading={checkProgress.pending}
                variant="light"
                onClick={() => check.mutate()}
              >
                Check Session status
              </Button>
              <Button
                disabled={creatingThread}
                variant="subtle"
                color="red"
                onClick={() => {
                  rememberCreateAttempt(null);
                  setError(null);
                }}
              >
                Forget attempt; Session creation may still complete
              </Button>
            </Group>
          </Stack>
        </Alert>
      )}
      <Tabs
        value={tab}
        onChange={(value) => {
          if (!isTab(value)) return;
          setSearchParams(value === DEFAULT_TAB ? {} : { tab: value }, { replace: true });
        }}
      >
        <Tabs.List>
          <Tabs.Tab value="sessions">Sessions</Tabs.Tab>
          <Tabs.Tab value="egress_log">Egress log</Tabs.Tab>
          <Tabs.Tab value="identity">Identity</Tabs.Tab>
          <Tabs.Tab value="status">Status</Tabs.Tab>
          {vmConsoleAvailable && <Tabs.Tab value="console">Console</Tabs.Tab>}
        </Tabs.List>
        <Tabs.Panel value="egress_log" pt="sm">
          {target &&
            identityName &&
            (identityUid ? (
              <EgressLog key={`${target.uid}/${identityUid}`} identity={{ name: identityName, uid: identityUid }} />
            ) : (
              <Text role="status" size="sm" c="dimmed">
                The egress log requires a verified Environment Identity binding.
              </Text>
            ))}
          {sandbox && !sandbox.identityName && (
            <Text role="status" size="sm" c="dimmed">
              This Environment has no Identity, so there is no egress log to show.
            </Text>
          )}
        </Tabs.Panel>
        <Tabs.Panel value="identity" pt="sm">
          <Stack gap="md">
            {identity && (
              <Text size="sm">
                Policies apply to the Environment&apos;s Identity, <strong>{identityName}</strong>, and all workloads
                using it.{" "}
                <Anchor component={Link} to={identityBindingsPath(identityName)}>
                  Manage Identity bindings
                </Anchor>
              </Text>
            )}
            {target && policy.resources && policy.status && (
              <LastSeen status={policy.status}>
                <BindingsTable
                  bindings={policy.resources.bindings}
                  policySets={policy.resources.sets}
                  onRevoke={null}
                />
              </LastSeen>
            )}
            {target && identityName && !identity && identities.identities === null && (
              <BindingsPlaceholder status={identities.status} />
            )}
            {target && identityName && !identity && identities.identities !== null && (
              <Text role="status">Identity {identityName} is unavailable; policy bindings are not shown.</Text>
            )}
            {target && sandbox && !identityName && (
              <Text role="status">This Environment has no Identity for policy bindings.</Text>
            )}
            {target && !policy.resources && policy.status && <BindingsPlaceholder status={policy.status} />}
            {tab === "identity" && target && verifiedUid && (
              <ActionPolicyWatch subject={{ name: identityName, uid: verifiedUid }} fence={target.uid} />
            )}
          </Stack>
        </Tabs.Panel>
        <Tabs.Panel value="status" pt="sm">
          {tab === "status" &&
            (observation.environment ? (
              <LastSeen status={statusStream}>
                <Stack>
                  <EnvironmentIdentity sandbox={observation.environment} current={sandbox !== null} />
                  <StatusView
                    sandbox={observation.environment}
                    current={sandbox !== null}
                    headlamp={headlamp}
                    active={tab === "status"}
                  />
                </Stack>
              </LastSeen>
            ) : (
              !deleted && (
                <Placeholder
                  waitingFor={statusStream.name}
                  since={statusStream.connection.since}
                  shape="lines"
                  count={4}
                />
              )
            ))}
        </Tabs.Panel>
        {vmConsoleAvailable && (
          <Tabs.Panel value="console" pt="sm">
            {tab === "console" && target && <SandboxConsole target={target} />}
          </Tabs.Panel>
        )}
        <Tabs.Panel value="sessions" pt="sm">
          <Stack>
            {threadsUnavailable && (
              <Alert color="red" role="alert">
                Session summaries are unavailable ({threadsUnavailable}).
              </Alert>
            )}
            <Group justify="space-between">
              <Button
                leftSection={<IconPlus />}
                variant={launching ? "light" : "filled"}
                aria-expanded={launching}
                onClick={() => setLaunching((open) => !open)}
              >
                New session
              </Button>
              <Switch
                size="md"
                label="Show archived"
                checked={includeArchived}
                onChange={(e) => setIncludeArchived(e.currentTarget.checked)}
              />
            </Group>
            {/* Hidden, not unmounted: what was entered, and the model catalog, outlive closing the form. */}
            <div hidden={!launching}>
              <NewSessionForm
                target={sandbox}
                identityName={sandbox ? (sandbox.identityName ?? null) : undefined}
                identityUid={sandbox ? (sandbox.identityUid ?? null) : undefined}
                environmentStream={statusStream}
                showIdentity={launching}
                presetName={sandbox ? (sandbox.configuration?.preset ?? null) : undefined}
                unavailableReason={threadUnavailableReason}
                creating={creatingThread}
                offerAuthored={frontendConfig?.authoredThreads}
                launch={launch}
                onCreate={(spec, setupScript, authored) => {
                  // The cache counts a change the moment it starts, before the form re-renders as held: a second
                  // click in between must not create a second Session.
                  if (queryClient.isMutating({ mutationKey: ["new-thread", name] }) > 0) return;
                  creation.mutate({ spec, setupScript, authored });
                }}
                onClose={() => setLaunching(false)}
                onError={setError}
              />
            </div>
            {currentSessions === null ? (
              !threadsUnavailable && <EnvironmentSessionsPlaceholder status={threadsSource} />
            ) : visibleThreads.length === 0 && !threadsUnavailable ? (
              <Text c="dimmed">No sessions yet.</Text>
            ) : (
              <EnvironmentSessionsTable
                sessionItems={visibleThreads}
                traceSearch={traceSearch}
                fresh={sessionActivityFresh(threadLive)}
                onOpen={(threadId) => void openThread(threadId)}
              />
            )}
            {currentSessions?.more && (
              <Button variant="subtle" onClick={() => setThreadLimit((limit) => limit + 200)}>
                Load more sessions
              </Button>
            )}
          </Stack>
        </Tabs.Panel>
      </Tabs>
    </Stack>
  );
}
