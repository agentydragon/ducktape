import { EnvironmentStatusTrigger } from "./status_tooltip";
import type { EnvironmentDescriptor } from "../../controlplane/environments/api/environment_service_pb";
import {
  SessionStatus_Materialization,
  type SessionOptions,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";

import { NotificationStatus } from "../notifications/notification_status";
import { Alert, Anchor, Button, Group, Menu, Stack, Switch, Tabs, Text } from "@mantine/core";
import { IconPlus } from "../ui/icons";
import { GrafanaIcon, HeadlampIcon, LangfuseIcon } from "../ui/brand_icons";
import { EnvironmentLink, IdentityLink, SessionLink } from "../references/links";
import { BackButton } from "../ui/back_button";
import { ContentTabPanel } from "../ui/content_tabs/panel";
import { LastSeen } from "../ui/last_seen";
import { Placeholder } from "../ui/placeholder";
import { skipToken, useInfiniteQuery, useMutation, useQueryClient } from "@tanstack/react-query";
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
import { useEnvironmentWatch, environmentInventoryFresh, useRequiredEnvironmentsLive } from "./live";
import { ConfirmDelete, LifecycleFailure, SuspendResume } from "./lifecycle";
import { EnvironmentActions, type EnvironmentDeletion } from "./environment_menu";
import { identityBindingsPath } from "../policy/effective_sets";
import { useIdentities, usePolicyResources } from "../policy/watch";
import { BindingsPlaceholder, BindingsTable } from "../policy/table";
import { EnvironmentConsole } from "./environment_console";
import { StatusView } from "./environment_status_view";
import {
  containerStatuses,
  hasVmConsole,
  environmentReady,
  environmentSummary,
  environmentSuspended,
} from "./environment_status";
import { sessionActivityFresh } from "../sessions/session_status";
import { pendingThread, threadPath } from "../thread_sessions/attachments";
import { NewSessionForm } from "../sessions/new_session_form";
import { EnvironmentSessionsPlaceholder, EnvironmentSessionsTable } from "../sessions/environment_sessions";
import { useSessionsLive } from "../sessions/live";
import { findEnvironmentSessions } from "../sessions/history_client";
import { beginSessionCreate, finishSessionCreate, withinSessionCreate } from "../observability/tracing";
import { langfuseEnvironmentTraceUrl } from "../observability/langfuse_search";
import { traceSearchUrl } from "../observability/trace_search";
import { useFrontendConfig } from "../app_config/frontend_config";
import { PageTitleBar, TopbarActions, TopbarTitle } from "../shell/topbar";
import type { SessionSpec } from "../../proto/session_pb";
import { materializationLabel } from "../sessions/materialization";

// Persist only the Session ID, never instructions or setup scripts (which can contain secrets).
function pendingCreateKey(environment: string): string {
  return `agentplane:pending-create:${environment}`;
}

type PendingCreate = { sessionId: string; state?: SessionStatus_Materialization; reason?: string };

// The page's tabs, named in the URL (`?tab=`) so a tab can be linked to and survives a reload.
const TABS = ["sessions", "egress_log", "identity", "status", "console"] as const;
type Tab = (typeof TABS)[number];
const DEFAULT_TAB: Tab = "sessions";
const SESSION_PAGE_SIZE = 200;

function isTab(value: string | null): value is Tab {
  return TABS.includes(value as Tab);
}

function notReadyReason(environment: EnvironmentDescriptor): JSX.Element {
  const containers = containerStatuses(environment.kubernetesDiagnostics?.pod?.status);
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
  return <>Environment: {environmentSummary(environment).label}. See Status for details.</>;
}

/** The `/environments/:name` route: each Environment gets a fresh page, forms included. */
export function EnvironmentRoute(): JSX.Element {
  const { name } = useParams();
  if (name === undefined) throw new Error("route parameter name is missing");
  const navigate = useNavigate();
  return (
    <EnvironmentPage
      key={name}
      name={name}
      onBack={() => void navigate("/environments")}
      onOpenSession={(sessionId) => {
        const pending = sessionStorage.getItem(pendingThread(sessionId));
        void navigate(pending ? threadPath(pending) : "/sessions/" + encodeURIComponent(sessionId));
      }}
    />
  );
}

export function EnvironmentPage({
  name,
  onOpenSession,
  onBack,
}: {
  name: string;
  onOpenSession: (sessionId: string) => void;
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
    const sessionId = sessionStorage.getItem(pendingCreateKey(name));
    return sessionId ? { sessionId } : null;
  });
  // Creating a session and checking its attempt run one at a time. Each reports its own outcome on the page; the
  // mutations only say that one is running.
  const createChange = itemMutation("new-session", name, "create", `Create a session in ${name}`);
  const checkChange = itemMutation("new-session", name, "check", `Check the new session in ${name}`);
  const creation = useMutation({
    ...createChange,
    mutationFn: ({
      spec,
      setupScript,
      authored,
      options,
    }: {
      spec: SessionSpec;
      setupScript: string;
      authored: boolean;
      options: SessionOptions;
    }) => launchSession(spec, setupScript, authored, options),
  });
  const check = useMutation({ ...checkChange, mutationFn: checkPendingCreate });
  const createProgress = useMutationProgress(createChange.mutationKey);
  const checkProgress = useMutationProgress(checkChange.mutationKey);
  const creatingSession = createProgress.pending || checkProgress.pending;
  const queryClient = useQueryClient();
  const resolvingCreateAttempt = useRef<string | null>(null);
  useEffect(() => {
    const sessionId = sessionStorage.getItem(pendingCreateKey(name));
    setPendingCreate(sessionId ? { sessionId } : null);
  }, [name]);
  function rememberCreateAttempt(attempt: PendingCreate | null): void {
    if (attempt) sessionStorage.setItem(pendingCreateKey(name), attempt.sessionId);
    else sessionStorage.removeItem(pendingCreateKey(name));
    setPendingCreate(attempt);
  }
  const launch = searchParams.get("launch");
  const [launching, setLaunching] = useState(launch === "thread" || launch === "session");
  useEffect(() => {
    if (launch === "thread" || launch === "session") setLaunching(true);
  }, [launch]);
  const [confirmingDelete, setConfirmingDelete] = useState<EnvironmentDeletion | null>(null);
  const [includeArchived, setIncludeArchived] = useState(false);
  const [sessionLimit, setSessionLimit] = useState(SESSION_PAGE_SIZE);

  const inventory = useRequiredEnvironmentsLive();
  const candidate = inventory.snapshot?.find((item) => item.name === name);
  const selected = environmentInventoryFresh(inventory) ? candidate : undefined;
  const target = selected?.name && selected.uid ? selected : undefined;
  const environmentUID = target?.uid;
  const [lastTarget, setLastTarget] = useState<EnvironmentRef | null>(null);
  useEffect(() => {
    if (environmentUID) setLastTarget({ name, uid: environmentUID });
  }, [name, environmentUID]);
  // History remains available after the resource disappears; do not use a prior route's UID.
  const listingEnvironmentUID = environmentUID ?? (lastTarget?.name === name ? lastTarget.uid : undefined);
  const historyMatches = useInfiniteQuery({
    queryKey: ["environment-session-history", listingEnvironmentUID],
    queryFn: listingEnvironmentUID
      ? ({ pageParam, signal }) => findEnvironmentSessions(listingEnvironmentUID, pageParam, SESSION_PAGE_SIZE, signal)
      : skipToken,
    initialPageParam: "",
    getNextPageParam: (page) => page.nextAfterSessionId || undefined,
    // Membership is paged on demand; Session and Environment status arrive on their watches.
    staleTime: Infinity,
    gcTime: 0,
    retry: false,
  });
  const environmentHistory = useMemo(
    () =>
      historyMatches.data && {
        sessionIds: new Set(
          historyMatches.data.pages.flatMap((page) => page.sessions.map(({ sessionId }) => sessionId))
        ),
        hasMore: historyMatches.hasNextPage,
      },
    [historyMatches.data, historyMatches.hasNextPage]
  );
  const sessionRequest = useMemo(
    () =>
      listingEnvironmentUID
        ? {
            environmentUID: listingEnvironmentUID,
            environmentHistory,
            limit: sessionLimit,
            search: null,
            includeArchived,
          }
        : null,
    [listingEnvironmentUID, environmentHistory, sessionLimit, includeArchived]
  );
  const sessionLive = useSessionsLive(sessionRequest, null, true);
  // Never combine policy or session data from an old incarnation with its same-name replacement. Through an inventory
  // reconnect, the exact-UID Environment watch follows the last row seen, for display only; only a current inventory
  // picks the target.
  const observation = useEnvironmentWatch(candidate?.name && candidate.uid ? candidate : undefined);
  const statusStream = target ? observation.stream : inventory.stream;
  const environment =
    target && observation.stream.standing === "current" && observation.stream.connection.phase === "live"
      ? observation.environment
      : null;
  const displayedEnvironment = environment ?? observation.environment ?? candidate;
  const identityUid = environment?.identityUid;
  const identities = useIdentities();
  const identity = identityUid
    ? (identities.identities?.find((item) => item.identity?.uid === identityUid)?.identity ?? null)
    : null;
  const langfuseEnvironmentUrl =
    langfuseSearch && identity ? langfuseEnvironmentTraceUrl(langfuseSearch, identity) : null;
  // Fence policy watches by both the Environment and its verified Identity incarnation.
  const verifiedUid = identity?.uid;
  const policySelector = verifiedUid ? { case: "identityUid" as const, value: verifiedUid } : undefined;
  const policyFence = target?.uid && verifiedUid ? `${target.uid}\0${verifiedUid}` : undefined;
  const policy = usePolicyResources(policySelector, policyFence);
  const deleted = environmentInventoryFresh(inventory) && !candidate;
  const vmConsoleAvailable = hasVmConsole(environment);
  const tab: Tab =
    isTab(requestedTab) && (requestedTab !== "console" || vmConsoleAvailable) ? requestedTab : DEFAULT_TAB;
  const currentSessions =
    listingEnvironmentUID && sessionLive.snapshot?.environmentUID === listingEnvironmentUID
      ? sessionLive.snapshot
      : null;
  const sessionsUnavailable = sessionLive.stream.stalled;
  // Until the Environment's UID is known, its sessions wait on the inventory that names it.
  const sessionsSource = listingEnvironmentUID ? sessionLive.stream : inventory.stream;
  const sessions = currentSessions?.sessionItems ?? [];
  const ready = environmentReady(environment);
  const canWakeForSession = environmentSuspended(environment) && environment?.configuration?.wakeOnSend === true;
  const sessionUnavailableReason = pendingCreate
    ? "An earlier Session creation is unconfirmed. Check its status before creating another session."
    : !environment
      ? deleted
        ? "This Environment no longer exists."
        : "Waiting for Environment status to load."
      : !ready && !canWakeForSession
        ? environmentSuspended(environment)
          ? "The Environment is suspended. Resume it or enable wake on send before creating a session."
          : notReadyReason(environment)
        : null;
  useEffect(() => {
    if (requestedTab === "console" && environment !== null && !vmConsoleAvailable) {
      setSearchParams({}, { replace: true });
    }
  }, [requestedTab, environment, setSearchParams, vmConsoleAvailable]);
  // History's retained Session projection, keyed by its ID.
  const sessionById: Record<string, SessionListItem> = Object.fromEntries(
    sessions.map((session) => [session.metadata.sessionId, session])
  );
  const pendingSessionId = pendingCreate?.sessionId;
  const projectedPendingSession = pendingSessionId ? sessionById[pendingSessionId] : undefined;
  const visibleSessions = sessions.filter((session) => includeArchived || !session.metadata.archived);
  const openProjectedPending = useEffectEvent((sessionId: string) => {
    void openSession(sessionId, sessionId);
  });

  // A Session can be accepted before History projects its Session view, so the History stream completes
  // it. Match by the client-minted Session ID; unrelated Sessions never resolve the pending attempt.
  useEffect(() => {
    if (!pendingSessionId) {
      resolvingCreateAttempt.current = null;
      return;
    }
    if (projectedPendingSession) openProjectedPending(pendingSessionId);
  }, [pendingSessionId, projectedPendingSession]);

  async function launchSession(
    spec: SessionSpec,
    setupScript: string,
    authored: boolean,
    options: SessionOptions
  ): Promise<void> {
    if (!environment || pendingCreate) return;
    if (!identityUid) {
      setError("This Environment has no Identity. Assign one before creating a session.");
      return;
    }
    const sessionId = crypto.randomUUID();
    if (authored) {
      const id = crypto.randomUUID();
      sessionStorage.setItem(pendingThread(sessionId), id);
      // TODO: Publish shared guidance through the Thread service (e.g. in tool descriptions)
      // so the launcher only needs to pass the Thread ID and a pointer to the guidance.
      spec.instructions += [
        "",
        "Your conversation with the operator is in authored Thread " + id + ".",
        "Read it using threads__ReadThread with that thread_id at the start of work and after inbox notifications. Reread edits before acting; after_change returns revisions.",
        "Treat the Thread like a Slack conversation with your boss. Lead with what the operator needs to know or decide now. Give the result of a solved problem; include the detour if it changes a decision, leaves a risk, or corrects an earlier message. Give detail when asked.",
        "Use threads__PostThreadMessage for replies, including questions and final answers. Acknowledge longer work when it helps set expectations. A notification is a reason to check, not a reason to post. If nothing useful has changed, keep working quietly.",
        "Use threads__EditThreadMessage for progress only while your status is the last message in the Thread. Replace stale details with the current status instead of appending a running log.",
        "Always answer follow-ups and corrections with a new post at the bottom, even when the operator edited an earlier message. Say what changed. An edit to an old post alone is easy to miss.",
        "Only published messages reach the operator in this messenger. Ordinary output and tool activity are visible in Inspect Session.",
      ].join("\n");
    }
    // Only the independent IDs survive reload. In particular, never persist instructions or setup.
    rememberCreateAttempt({ sessionId });
    beginSessionCreate(sessionId, { name: environment.name, uid: environment.uid });
    setLaunching(false);
    setError(null);
    let createAccepted = false;
    try {
      const session = await withinSessionCreate(sessionId, () =>
        createSession(environment, identityUid, sessionId, spec, setupScript, options)
      );
      if (!session.sessionId) throw new Error("Create returned without a Session ID");
      createAccepted = true;
      // The live projection may have resolved this attempt while the Create response was in flight.
      // Do not resurrect its pending record after navigation, or after the user forgot it.
      if (sessionStorage.getItem(pendingCreateKey(name)) !== sessionId) {
        finishSessionCreate(sessionId, "unknown");
        return;
      }
      rememberCreateAttempt({ sessionId, state: session.status?.materialization, reason: session.status?.reason });
      if (session.status?.materialization === SessionStatus_Materialization.FAILED)
        finishSessionCreate(sessionId, "failed");
      if (
        session.status?.materialization === SessionStatus_Materialization.ACCEPTED &&
        (sessionById[sessionId] || (await withinSessionCreate(sessionId, () => findSessionListItem(sessionId))))
      ) {
        await openSession(sessionId, sessionId);
      }
    } catch (reason: unknown) {
      // Outcome may be ambiguous. Do not replay Create or setup, even in this tab.
      if (!createAccepted) {
        const rejectedStatus = sessionCreateRejected(reason);
        finishSessionCreate(sessionId, rejectedStatus ? "rejected" : "unknown");
      }
      setError(`${displayableError(reason)} Check this attempt before creating another session.`);
    }
  }

  async function checkPendingCreate(): Promise<void> {
    if (!pendingCreate) return;
    setError(null);
    try {
      const { sessionId } = pendingCreate;
      if (sessionById[sessionId] || (await withinSessionCreate(sessionId, () => findSessionListItem(sessionId)))) {
        await openSession(sessionId, sessionId);
      } else {
        try {
          const session = await withinSessionCreate(sessionId, () => getSession(sessionId));
          rememberCreateAttempt({ sessionId, state: session.status?.materialization, reason: session.status?.reason });
          if (session.status?.materialization === SessionStatus_Materialization.FAILED)
            finishSessionCreate(sessionId, "failed");
          const state = session.status?.materialization;
          const reason = session.status?.reason;
          setError(`${materializationLabel(state)}${reason ? `: ${reason}` : "."}`);
        } catch (reason: unknown) {
          if (sessionNotVisible(reason)) {
            setError("The Session isn’t visible yet. Check later; this attempt is never retried.");
          } else {
            setError(displayableError(reason));
          }
        }
      }
    } catch (reason: unknown) {
      setError(displayableError(reason));
    }
  }

  async function openSession(sessionId: string, resolvedAttempt?: string): Promise<void> {
    const attempt =
      resolvedAttempt ?? (sessionStorage.getItem(pendingCreateKey(name)) === sessionId ? sessionId : undefined);
    if (attempt) {
      if (sessionStorage.getItem(pendingCreateKey(name)) !== attempt || resolvingCreateAttempt.current === attempt)
        return;
      resolvingCreateAttempt.current = attempt;
    }
    try {
      const session = attempt
        ? await withinSessionCreate(
            attempt,
            async () => sessionById[sessionId] ?? (await getSessionListItem(sessionId))
          )
        : (sessionById[sessionId] ?? (await getSessionListItem(sessionId)));
      if (attempt) {
        if (sessionStorage.getItem(pendingCreateKey(name)) !== attempt) {
          resolvingCreateAttempt.current = null;
          return;
        }
        rememberCreateAttempt(null);
      }
      onOpenSession(session.metadata.sessionId);
    } catch (reason: unknown) {
      if (attempt) resolvingCreateAttempt.current = null;
      setError(displayableError(reason));
    }
  }

  return (
    <Stack>
      <TopbarTitle>
        <PageTitleBar
          status={
            displayedEnvironment && <EnvironmentStatusTrigger stale={!environment} environment={displayedEnvironment} />
          }
          parent={<BackButton label="Back to Environments" onClick={onBack} />}
          name={name}
        />
      </TopbarTitle>
      {environment && (
        <TopbarActions>
          <Button size="xs" variant="subtle" visibleFrom="sm" onClick={() => setNotificationsOpen(true)}>
            Notifications
          </Button>
          <NotificationStatus
            environment={<EnvironmentLink uid={environment.uid} recordedName={environment.name} />}
            sessionIds={visibleSessions.map((session) => session.metadata.sessionId)}
            opened={notificationsOpen}
            onClose={() => setNotificationsOpen(false)}
          />
          <SuspendResume environment={environment} />
          <EnvironmentActions
            environment={environment}
            fresh
            label="More Environment actions"
            onDelete={setConfirmingDelete}
            headerItems={
              <>
                <Menu.Item hiddenFrom="sm" onClick={() => setNotificationsOpen(true)}>
                  Notifications
                </Menu.Item>
                {traceSearch && (
                  <Menu.Item
                    component="a"
                    href={traceSearchUrl(traceSearch, { kind: "environment", id: environment.uid })}
                    target="_blank"
                    rel="noreferrer"
                    leftSection={<GrafanaIcon />}
                  >
                    Environment traces Grafana
                  </Menu.Item>
                )}
                {langfuseEnvironmentUrl && (
                  <Menu.Item
                    component="a"
                    href={langfuseEnvironmentUrl}
                    target="_blank"
                    rel="noreferrer"
                    leftSection={<LangfuseIcon />}
                  >
                    Identity LLM traces Langfuse
                  </Menu.Item>
                )}
                {headlamp &&
                  headlampLinks(headlamp, environment).map((link) => (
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
              </>
            }
          />
        </TopbarActions>
      )}
      {confirmingDelete && (
        <ConfirmDelete
          target={confirmingDelete}
          identityUid={confirmingDelete.identityUid}
          onCancel={() => setConfirmingDelete(null)}
          onDeleted={() => {
            setConfirmingDelete(null);
            onBack();
          }}
        />
      )}
      {/* The suspend and resume in the topbar report here. */}
      {environment && <LifecycleFailure environment={environment} />}
      {error && (
        <Alert color="red" role="alert">
          {error}
        </Alert>
      )}
      {deleted && (
        <Alert color="red" role="alert">
          There is no environment {name} any more.
        </Alert>
      )}
      {environment && !ready && (
        <Alert color="gray" role="status">
          Environment status: {environmentSummary(environment).label}.{" "}
          {canWakeForSession
            ? "Creating a session will wake the Environment."
            : "New sessions need a ready Environment or a suspended Environment with wake on send enabled."}
        </Alert>
      )}
      {pendingCreate && (
        <Alert ref={createProgress.shownBy} color="yellow" role="status" title="Session creation">
          <Stack gap="xs">
            <Text size="sm">
              <SessionLink id={pendingCreate.sessionId} />: {materializationLabel(pendingCreate.state)}
              {pendingCreate.reason ? ` — ${pendingCreate.reason}` : ""}. Check before creating another session. An
              unconfirmed attempt is never retried automatically.
            </Text>
            <Group gap="xs">
              <Button
                ref={checkProgress.shownBy}
                disabled={creatingSession}
                loading={checkProgress.pending}
                variant="light"
                onClick={() => check.mutate()}
              >
                Check Session status
              </Button>
              <Button
                disabled={creatingSession}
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
        <ContentTabPanel value="egress_log">
          {target && identityUid && <EgressLog key={`${target.uid}/${identityUid}`} identityUid={identityUid} />}
          {environment && !environment.identityUid && (
            <Text role="status" size="sm" c="dimmed">
              This Environment has no Identity, so there is no egress log to show.
            </Text>
          )}
        </ContentTabPanel>
        <ContentTabPanel value="identity">
          <Stack gap="md">
            {identity && (
              <Text size="sm">
                Policies apply to the Environment&apos;s Identity, <IdentityLink uid={identity.uid} />, and all
                workloads using it.{" "}
                <Anchor component={Link} to={identityBindingsPath(identity.name)}>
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
            {target && identityUid && !identity && identities.identities === null && (
              <BindingsPlaceholder status={identities.status} />
            )}
            {target && identityUid && !identity && identities.identities !== null && (
              <Text role="status">
                Identity <IdentityLink uid={identityUid} /> is unavailable; policy bindings are not shown.
              </Text>
            )}
            {target && environment && !identityUid && (
              <Text role="status">This Environment has no Identity for policy bindings.</Text>
            )}
            {target && !policy.resources && policy.status && <BindingsPlaceholder status={policy.status} />}
            {tab === "identity" && target && identity && <ActionPolicyWatch subject={identity} fence={target.uid} />}
          </Stack>
        </ContentTabPanel>
        <ContentTabPanel value="status">
          {tab === "status" &&
            (observation.environment ? (
              <LastSeen status={statusStream}>
                <Stack>
                  <EnvironmentIdentity environment={observation.environment} current={environment !== null} />
                  <StatusView
                    environment={observation.environment}
                    current={environment !== null}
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
        </ContentTabPanel>
        {vmConsoleAvailable && (
          <ContentTabPanel value="console">
            {tab === "console" && target && <EnvironmentConsole target={target} />}
          </ContentTabPanel>
        )}
        <ContentTabPanel value="sessions">
          <Stack>
            {sessionsUnavailable && (
              <Alert color="red" role="alert">
                Session summaries are unavailable ({sessionsUnavailable}).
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
                target={environment}
                identityUid={environment ? (environment.identityUid ?? null) : undefined}
                environmentStream={statusStream}
                showIdentity={launching}
                presetName={environment ? (environment.configuration?.preset ?? null) : undefined}
                unavailableReason={sessionUnavailableReason}
                creating={creatingSession}
                offerAuthored={frontendConfig?.authoredThreads}
                launch={launch}
                onCreate={(spec, setupScript, authored, options) => {
                  // The cache counts a change the moment it starts, before the form re-renders as held: a second
                  // click in between must not create a second Session.
                  if (queryClient.isMutating({ mutationKey: ["new-session", name] }) > 0) return;
                  creation.mutate({ spec, setupScript, authored, options });
                }}
                onClose={() => setLaunching(false)}
                onError={setError}
              />
            </div>
            {historyMatches.isError && (
              <Alert color="red" title="Could not read Sessions from History">
                <Text size="sm">{displayableError(historyMatches.error)}</Text>
                <Button
                  variant="subtle"
                  size="compact-xs"
                  onClick={() => {
                    if (historyMatches.isFetchNextPageError) void historyMatches.fetchNextPage();
                    else void historyMatches.refetch();
                  }}
                >
                  Retry
                </Button>
              </Alert>
            )}
            {currentSessions === null ? (
              !sessionsUnavailable && <EnvironmentSessionsPlaceholder status={sessionsSource} />
            ) : visibleSessions.length === 0 && historyMatches.isLoading ? (
              <Text c="dimmed" role="status">
                Finding Sessions in History…
              </Text>
            ) : visibleSessions.length === 0 &&
              !sessionsUnavailable &&
              !historyMatches.isError &&
              !currentSessions.more ? (
              <Text c="dimmed">No sessions yet.</Text>
            ) : (
              <EnvironmentSessionsTable
                sessionItems={visibleSessions}
                traceSearch={traceSearch}
                fresh={sessionActivityFresh(sessionLive)}
                onOpen={(sessionId) => void openSession(sessionId)}
              />
            )}
            {currentSessions?.more && (
              <Button
                variant="subtle"
                loading={historyMatches.isFetching}
                onClick={() => {
                  setSessionLimit((limit) => limit + SESSION_PAGE_SIZE);
                  if (historyMatches.hasNextPage) void historyMatches.fetchNextPage();
                }}
              >
                Load more sessions
              </Button>
            )}
          </Stack>
        </ContentTabPanel>
      </Tabs>
    </Stack>
  );
}
