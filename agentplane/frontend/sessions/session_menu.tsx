import { ActionIcon, Loader, Menu } from "@mantine/core";
import { useMutation } from "@tanstack/react-query";
import type { JSX, ReactNode } from "react";

import { TopbarActions } from "../shell/topbar";
import { useMutationProgress } from "../transport/query";
import { ChangeFailure } from "../ui/change_failure";
import { IconArchive, IconArchiveOff, IconDotsVertical } from "../ui/icons";
import { archiveSession } from "./dispatcher_client";
import type { SessionListItem } from "./inventory";
import { useRequiredSessionsLive, useSessionListing } from "./live";
import { archiveBlockReason, sessionActivityFresh, sessionArchiveChange } from "./session_status";

export function SessionMenu({ children }: { children: ReactNode }): JSX.Element {
  return (
    <Menu position="bottom-end" withArrow shadow="md">
      <Menu.Target>
        <ActionIcon size="sm" variant="subtle" color="gray" aria-label="More">
          <IconDotsVertical />
        </ActionIcon>
      </Menu.Target>
      <Menu.Dropdown>{children}</Menu.Dropdown>
    </Menu>
  );
}

/** A Session's Dispatcher controls do not depend on its History window. */
export function SessionArchiveFallback({ sessionItem }: { sessionItem: SessionListItem }): JSX.Element {
  return (
    <TopbarActions>
      <SessionMenu>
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
