import { ActionIcon, Button, Group, Menu, Modal, Text, Tooltip } from "@mantine/core";
import { useMutation } from "@tanstack/react-query";
import { useContext, type JSX, useState } from "react";
import type { Thread } from "../../thread_service/api/threads_pb";
import { itemMutation, useMutationProgress } from "../transport/query";
import { ChangeFailure } from "../ui/change_failure";
import { IconArchive, IconArchiveOff, IconDotsVertical } from "../ui/icons";
import { threads } from "./authored_client";
import { IndexDetails } from "./thread_index_provider";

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
}: {
  thread: Thread;
  current: boolean;
  placement: "row" | "title" | "inline";
  rowName?: string;
}): JSX.Element {
  const details = useContext(IndexDetails);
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
  return (
    <>
      {placement === "row" ? (
        <Tooltip label={label} withArrow>
          <ActionIcon
            ref={shownBy}
            className="agentplane-thread-list-row-action"
            size="xs"
            variant="subtle"
            aria-label={`${label}: ${rowName}`}
            disabled={disabled}
            loading={pending}
            onClick={activate}
          >
            {closed ? <IconArchiveOff /> : <IconArchive />}
          </ActionIcon>
        </Tooltip>
      ) : (
        <Menu position="bottom-end">
          <Menu.Target>
            <ActionIcon
              ref={shownBy}
              size="sm"
              variant="subtle"
              color="gray"
              aria-label="Thread actions"
              disabled={disabled}
              loading={pending}
            >
              <IconDotsVertical size={16} />
            </ActionIcon>
          </Menu.Target>
          <Menu.Dropdown>
            <Menu.Item
              disabled={disabled}
              leftSection={closed ? <IconArchiveOff /> : <IconArchive />}
              onClick={activate}
            >
              {label}
            </Menu.Item>
          </Menu.Dropdown>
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
