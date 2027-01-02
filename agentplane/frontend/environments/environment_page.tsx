import { EnvironmentStatusTrigger } from "./status_tooltip";
import type { EnvironmentDescriptor } from "../../controlplane/environments/api/environment_service_pb";
import { NotificationStatus } from "../notifications/notification_status";
import { Alert, Anchor, Button, Group, Menu, Stack, Switch, Tabs, Text } from "@mantine/core";
import { IconPlus } from "../ui/icons";
import { GrafanaIcon, HeadlampIcon, LangfuseIcon } from "../ui/brand_icons";
import { EnvironmentLink, IdentityLink } from "../references/links";
import { newSessionPath, sessionPath } from "../references/paths";
import { BackButton } from "../ui/back_button";
import { ContentTabPanel } from "../ui/content_tabs/panel";
import { LastSeen } from "../ui/last_seen";
import { Placeholder } from "../ui/placeholder";
import { skipToken, useInfiniteQuery } from "@tanstack/react-query";
import { type JSX, useEffect, useMemo, useState } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router";

import { displayableError } from "../transport/client";
import { getSessionListItem } from "../sessions/inventory";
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
import { hasVmConsole, environmentReady, environmentSummary, environmentSuspended } from "./environment_status";
import { sessionActivityFresh } from "../sessions/session_status";
import { EnvironmentSessionsPlaceholder, EnvironmentSessionsTable } from "../sessions/environment_sessions";
import { useSessionsLive } from "../sessions/live";
import { findEnvironmentSessions } from "../sessions/history_client";
import { langfuseEnvironmentTraceUrl } from "../observability/langfuse_search";
import { traceSearchUrl } from "../observability/trace_search";
import { useFrontendConfig } from "../app_config/frontend_config";
import { PageTitleBar, TopbarActions, TopbarTitle } from "../shell/topbar";

// The page's tabs, named in the URL (`?tab=`) so a tab can be linked to and survives a reload.
const TABS = ["sessions", "egress_log", "identity", "status", "console"] as const;
type Tab = (typeof TABS)[number];
const DEFAULT_TAB: Tab = "sessions";
const SESSION_PAGE_SIZE = 200;

function isTab(value: string | null): value is Tab {
  return TABS.includes(value as Tab);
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
      onOpenSession={(sessionId) => void navigate(sessionPath(sessionId))}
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
  useEffect(() => {
    if (requestedTab === "console" && environment !== null && !vmConsoleAvailable) {
      setSearchParams({}, { replace: true });
    }
  }, [requestedTab, environment, setSearchParams, vmConsoleAvailable]);
  const visibleSessions = sessions.filter((session) => includeArchived || !session.metadata.archived);

  async function openSession(sessionId: string): Promise<void> {
    try {
      const session =
        sessions.find(({ metadata }) => metadata.sessionId === sessionId) ?? (await getSessionListItem(sessionId));
      onOpenSession(session.metadata.sessionId);
    } catch (failure: unknown) {
      setError(displayableError(failure));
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
              {environmentUID && (
                <Button
                  component={Link}
                  to={newSessionPath({ environment: environmentUID })}
                  leftSection={<IconPlus />}
                >
                  New session
                </Button>
              )}
              <Switch
                size="md"
                label="Show archived"
                checked={includeArchived}
                onChange={(e) => setIncludeArchived(e.currentTarget.checked)}
              />
            </Group>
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
