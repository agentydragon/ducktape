import { Loader, Menu } from "@mantine/core";
import { useMutation } from "@tanstack/react-query";
import { type JSX, type ReactNode, useState } from "react";
import type { EnvironmentDescriptor } from "../../controlplane/environments/api/environment_service_pb";
import { SessionStatus_Admission } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import type { Harness } from "../../proto/session_pb";
import { useFrontendConfig } from "../app_config/frontend_config";
import { langfuseEnvironmentTraceUrl, langfuseSessionTraceUrl } from "../observability/langfuse_search";
import { traceSearchUrl } from "../observability/trace_search";
import { useIdentityResolution } from "../references/directory";
import { EnvironmentLink, IdentityLink, SessionLink } from "../references/links";
import { displayableError } from "../transport/client";
import { GrafanaIcon, LangfuseIcon } from "../ui/brand_icons";
import { harnessBehavior } from "./harness_behavior";
import { harnessLabel } from "./model_catalog";

import { TopbarActions } from "../shell/topbar";
import { useMutationProgress } from "../transport/query";
import { ChangeFailure } from "../ui/change_failure";
import { HeaderMenuTrigger } from "../ui/header_menu/trigger";
import { IconArchive, IconArchiveOff, IconCircleX, IconHistory } from "../ui/icons";
import { archiveSession, setSessionAdmission } from "./dispatcher_client";
import type { SessionListItem } from "./inventory";
import { useRequiredSessionsLive, useSessionListing } from "./live";
import { archiveBlockReason, sessionActivityFresh, sessionArchiveChange } from "./session_status";

export function SessionMenu({ children }: { children: ReactNode }): JSX.Element {
  return (
    <Menu position="bottom-end" withArrow shadow="md">
      <HeaderMenuTrigger label="More" />
      <Menu.Dropdown>{children}</Menu.Dropdown>
    </Menu>
  );
}

interface SessionDetailMenuProps {
  onOptions?: () => void;
  onExecutorEnvironments?: () => void;
}

function SessionDetailMenuItems({ onOptions, onExecutorEnvironments }: SessionDetailMenuProps): JSX.Element {
  return (
    <>
      {onOptions && (
        <Menu.Item aria-haspopup="dialog" onClick={onOptions}>
          Session options
        </Menu.Item>
      )}
      {onExecutorEnvironments && (
        <Menu.Item aria-haspopup="dialog" onClick={onExecutorEnvironments}>
          Executor Environments
        </Menu.Item>
      )}
    </>
  );
}

function SessionIdentityLabel({ sessionItem }: { sessionItem: SessionListItem }): JSX.Element | null {
  const identity = sessionItem.session?.identity;
  return identity?.uid ? (
    <Menu.Label>
      Identity: <IdentityLink uid={identity.uid} recordedName={identity.name} />
    </Menu.Label>
  ) : null;
}

/** A Session's Dispatcher controls do not depend on its History window. */
export function SessionMenuFallback({
  sessionItem,
  ...details
}: { sessionItem: SessionListItem } & SessionDetailMenuProps): JSX.Element {
  return (
    <TopbarActions>
      <SessionMenu>
        <SessionIdentityLabel sessionItem={sessionItem} />
        <SessionDetailMenuItems {...details} />
        <SessionArchiveMenuItem sessionItem={sessionItem} />
      </SessionMenu>
    </TopbarActions>
  );
}

export function SessionArchiveMenuItem({ sessionItem }: { sessionItem: SessionListItem }): JSX.Element {
  const { sessionId } = sessionItem.metadata;
  const live = useRequiredSessionsLive();
  const snapshotItem = live.snapshot?.sessionItems.find((item) => item.metadata.sessionId === sessionId);
  const current = snapshotItem ?? sessionItem;
  const { archived } = current.metadata;
  const { setHistoricalArchived } = useSessionListing();
  const block = archived ? null : archiveBlockReason(current, snapshotItem !== undefined && sessionActivityFresh(live));
  const change = sessionArchiveChange(current);
  const progress = useMutationProgress(change.mutationKey);
  const archive = useMutation({
    ...change,
    mutationFn: (wanted: boolean) => archiveSession(sessionId, wanted, current.historical),
    onSuccess: (updated) => {
      if (updated) setHistoricalArchived(updated.sessionId, updated.archived);
    },
  });
  return (
    <>
      <Menu.Item
        ref={progress.shownBy}
        color={archived ? undefined : "red"}
        disabled={progress.pending || block !== null}
        leftSection={progress.pending ? <Loader size="xs" /> : archived ? <IconArchiveOff /> : <IconArchive />}
        closeMenuOnClick={false}
        onClick={() => archive.mutate(!archived)}
      >
        {archived ? "Unarchive" : "Archive"}
      </Menu.Item>
      {block && <Menu.Label>{block}</Menu.Label>}
      <ChangeFailure error={progress.error} size="xs" px="xs" />
    </>
  );
}

export function SessionMenuItems({
  sessionItem,
  environment,
  environmentUid,
  harness,
  onNotifications,
  onDeliveryHistory,
  onOptions,
  onExecutorEnvironments,
  onDebug,
  hideNotificationsOnDesktop,
}: {
  sessionItem: SessionListItem;
  environment?: EnvironmentDescriptor;
  environmentUid?: string;
  harness?: Harness;
  onNotifications: () => void;
  onDeliveryHistory: () => void;
  onDebug: () => void;
  hideNotificationsOnDesktop?: boolean;
} & SessionDetailMenuProps): JSX.Element {
  const sessionId = sessionItem.metadata.sessionId;
  const config = useFrontendConfig();
  const traceSearch = config?.traceSearch;
  const langfuseSearch = config?.langfuseSearch;
  const [admissionError, setAdmissionError] = useState<string | null>(null);
  const sessionClosed = sessionItem.session?.status?.admission === SessionStatus_Admission.CLOSED;
  const isCentralSampler = sessionItem.session?.placement?.kind.case === "centralSamplerV1";
  const { llmTraceScope } = harnessBehavior(harness);
  const environmentIdentity = useIdentityResolution(environment?.identityUid ?? "");
  const environmentTraceIdentity =
    environment?.identityUid && environmentIdentity.kind === "found" && environmentIdentity.name
      ? { name: environmentIdentity.name, uid: environment.identityUid }
      : null;
  const langfuseTraceUrl = !langfuseSearch
    ? null
    : llmTraceScope === "session"
      ? langfuseSessionTraceUrl(langfuseSearch, sessionItem.metadata.sessionId)
      : environmentTraceIdentity
        ? langfuseEnvironmentTraceUrl(langfuseSearch, environmentTraceIdentity)
        : null;

  return (
    <>
      <Menu.Label>
        Session: <SessionLink id={sessionId} />
      </Menu.Label>
      {sessionItem.historical ? (
        <Menu.Label>Historical record · no live Session</Menu.Label>
      ) : (
        <>
          {/* Always here: the topbar drops the same label when the Session's name leaves it no room. */}
          <Menu.Label>
            Environment:{" "}
            {environmentUid ? <EnvironmentLink uid={environmentUid} /> : isCentralSampler ? "None" : "Unavailable"}
          </Menu.Label>
          <SessionIdentityLabel sessionItem={sessionItem} />
          <Menu.Label>Harness: {harnessLabel(harness)}</Menu.Label>
        </>
      )}
      <Menu.Divider />
      {!sessionItem.historical && (
        <Menu.Item hiddenFrom={hideNotificationsOnDesktop ? "sm" : undefined} onClick={onNotifications}>
          Notifications
        </Menu.Item>
      )}
      {!sessionItem.historical && <Menu.Item onClick={onDeliveryHistory}>Delivery history</Menu.Item>}
      <SessionDetailMenuItems onOptions={onOptions} onExecutorEnvironments={onExecutorEnvironments} />
      {!sessionItem.historical && (
        <Menu.Item
          color={sessionClosed ? undefined : "red"}
          leftSection={sessionClosed ? undefined : <IconCircleX />}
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
      <SessionArchiveMenuItem sessionItem={sessionItem} />
      <Menu.Item leftSection={<IconHistory />} onClick={onDebug}>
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
    </>
  );
}
