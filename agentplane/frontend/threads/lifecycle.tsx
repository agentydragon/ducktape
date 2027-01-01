import { ActionIcon, Button, Group, Menu, Modal, Text, Tooltip } from "@mantine/core";
import { useMutation } from "@tanstack/react-query";
import { useContext, type HTMLAttributes, type JSX, type ReactNode, useState } from "react";
import { useHref } from "react-router";
import { threadPath } from "../thread_sessions/attachments";
import { CopyLinkMenuItem, RowContextMenu, useRowContextMenu } from "../ui/row_context_menu";
import type { Thread } from "../../thread_service/api/threads_pb";
import { itemMutation, useMutationProgress } from "../transport/query";
import { ChangeFailure } from "../ui/change_failure";
import { HeaderMenuTrigger } from "../ui/header_menu/trigger";
import { IconArchive, IconArchiveOff } from "../ui/icons";
import { threads } from "./client";
import { IndexDetails } from "./index_provider";

function lifecycleChange(id: string, closed: boolean) {
  return itemMutation("authored-thread", id, "lifecycle", `${closed ? "Reopen" : "Close"} Thread ${id.slice(0, 8)}`);
}

export function LifecycleFailure({ id }: { id: string }): JSX.Element | null {
  const { error } = useMutationProgress(lifecycleChange(id, false).mutationKey);
  return <ChangeFailure size="xs" error={error} />;
}

export function ThreadActions({
  thread,
  current,
  placement,
  rowName,
  rowContent,
}: {
  thread: Thread;
  current: boolean;
  placement: "row" | "title" | "inline";
  rowName?: string;
  rowContent?: (trigger: HTMLAttributes<HTMLElement>, quickAction: ReactNode) => ReactNode;
}): JSX.Element {
  const details = useContext(IndexDetails);
  const menu = useRowContextMenu<HTMLElement>();
  const href = useHref(threadPath(thread.threadId));
  const [confirming, setConfirming] = useState(false);
  const closed = !!thread.closedAt;
  const change = lifecycleChange(thread.threadId, closed);
  const { pending, shownBy } = useMutationProgress(change.mutationKey);
  const { mutate } = useMutation({
    ...change,
    mutationFn: () =>
      threads.setThreadClosed({
        threadId: thread.threadId,
        closed: !closed,
        expectedLifecycleVersion: thread.lifecycleVersion,
      }),
  });
  const disabled = !current || pending;
  const label = closed ? "Reopen Thread" : "Close Thread";
  const activate = () => (!closed && details?.confirmClose.has(thread.threadId) ? setConfirming(true) : mutate());
  if (placement === "inline")
    return (
      <Button variant="light" size="xs" ref={shownBy} disabled={disabled} loading={pending} onClick={() => mutate()}>
        Reopen Thread
      </Button>
    );
  const actionIcon = closed ? <IconArchiveOff /> : <IconArchive />;
  const items = (
    <>
      <CopyLinkMenuItem href={href} />
      <Menu.Item disabled={disabled} leftSection={actionIcon} onClick={activate}>
        {label}
      </Menu.Item>
    </>
  );
  const quickAction = (
    <Tooltip label={label} withArrow>
      <ActionIcon
        ref={shownBy}
        className="agentplane-sidebar-list-row-action"
        size="xs"
        variant="subtle"
        aria-label={`${label}: ${rowName}`}
        disabled={disabled}
        loading={pending}
        onClick={activate}
      >
        {actionIcon}
      </ActionIcon>
    </Tooltip>
  );
  return (
    <>
      {placement === "row" ? (
        <>
          {rowContent?.(menu.row, quickAction)}
          <RowContextMenu point={menu.point} close={menu.close}>
            {items}
          </RowContextMenu>
        </>
      ) : (
        <Menu position="bottom-end">
          <HeaderMenuTrigger label="Thread actions" iconSize={16} buttonRef={shownBy} loading={pending} />
          <Menu.Dropdown>{items}</Menu.Dropdown>
        </Menu>
      )}
      <Modal opened={confirming && !closed} onClose={() => setConfirming(false)} title="Close Thread?" size="sm">
        <Text size="sm">
          This makes the conversation read-only for everyone. Any attached Session keeps running, but cannot post a
          reply until you reopen the Thread.
        </Text>
        <Group justify="flex-end" mt="md">
          <Button variant="default" onClick={() => setConfirming(false)}>
            Cancel
          </Button>
          <Button
            disabled={disabled}
            onClick={() => {
              setConfirming(false);
              mutate();
            }}
          >
            Close Thread
          </Button>
        </Group>
      </Modal>
    </>
  );
}
