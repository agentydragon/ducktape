import { ActionIcon, Button, Group, Menu, Skeleton, Stack, Table, Text } from "@mantine/core";
import type { TraceSearch } from "../../app/public_config_pb";
import { useMutation } from "@tanstack/react-query";
import { archiveThread } from "./dispatcher_client";
import { type SessionListItem } from "./inventory";
import { GrafanaIcon } from "../ui/brand_icons";
import { IconArchive, IconArchiveOff, IconDotsVertical } from "../ui/icons";
import type { JSX } from "react";

import { harnessLabel } from "./model_catalog";
import { attachedHarness } from "./harness_behavior";
import { traceSearchUrl } from "../observability/trace_search";

import { TimeAgo } from "../ui/time_ago";
import { archiveBlockReason, threadArchiveChange, threadDisplayStatus } from "./session_status";
import { useMutationProgress } from "../transport/query";
import type { StreamStatus } from "../transport/stream_status";
import { ChangeFailure } from "../ui/change_failure";
import { Placeholder, SkeletonOf, SkeletonText } from "../ui/placeholder";
import { SessionStatusIndicator } from "./session_status_indicator";
import { timestampLabel } from "./session_presentation";

function SandboxThreadsHead(): JSX.Element {
  return (
    <Table.Thead>
      <Table.Tr>
        <Table.Th />
        <Table.Th>Session</Table.Th>
        <Table.Th visibleFrom="sm">Harness</Table.Th>
        <Table.Th visibleFrom="sm">Last activity</Table.Th>
        <Table.Th />
      </Table.Tr>
    </Table.Thead>
  );
}

/** A `SandboxThreadsTable` whose rows wait on `status`. */
export function SandboxThreadsPlaceholder({ status }: { status: StreamStatus }): JSX.Element {
  return (
    <Table>
      <SandboxThreadsHead />
      <Placeholder
        waitingFor={status.name}
        since={status.connection.since}
        shape="table"
        columns={5}
        count={3}
        row={(width) => (
          <>
            <Table.Td style={{ width: "1%", whiteSpace: "nowrap" }}>
              <Skeleton circle height="var(--agentplane-icon-size)" />
            </Table.Td>
            <Table.Td>
              <SkeletonOf text="sm" width={width}>
                <Button variant="subtle" px="xs" />
              </SkeletonOf>
              <Stack gap={0} px="xs" hiddenFrom="sm">
                <SkeletonText size="xs" width="60%" />
                <SkeletonText size="xs" width="30%" />
              </Stack>
            </Table.Td>
            <Table.Td visibleFrom="sm">
              <SkeletonText width="5rem" />
              <SkeletonText size="xs" width="7rem" />
            </Table.Td>
            <Table.Td visibleFrom="sm">
              <SkeletonText width="5rem" />
            </Table.Td>
            <Table.Td style={{ width: "1%", whiteSpace: "nowrap" }}>
              <Group justify="flex-end">
                <SkeletonOf>
                  <ActionIcon variant="subtle" />
                </SkeletonOf>
              </Group>
            </Table.Td>
          </>
        )}
      />
    </Table>
  );
}

/** An Environment's Threads, newest activity as History last projected it. */
export function SandboxThreadsTable({
  threads,
  traceSearch,
  fresh,
  onOpen,
}: {
  threads: SessionListItem[];
  traceSearch: TraceSearch | null;
  /** Whether the snapshot's Thread states are being kept current. */
  fresh: boolean;
  onOpen: (threadId: string) => void;
}): JSX.Element {
  return (
    <Table>
      <SandboxThreadsHead />
      <Table.Tbody>
        {threads.map((thread) => (
          <SandboxThreadRow
            key={thread.metadata.sessionId}
            thread={thread}
            traceSearch={traceSearch}
            fresh={fresh}
            onOpen={onOpen}
          />
        ))}
      </Table.Tbody>
    </Table>
  );
}

/** One Thread's row; its archive or unarchive holds and reports only this row. No refresh after one: the live
 * stream carries the Thread's new state back. */
function SandboxThreadRow({
  thread,
  traceSearch,
  fresh,
  onOpen,
}: {
  thread: SessionListItem;
  traceSearch: TraceSearch | null;
  fresh: boolean;
  onOpen: (threadId: string) => void;
}): JSX.Element {
  const threadId = thread.metadata.sessionId;
  const change = threadArchiveChange(thread);
  const archive = useMutation({ ...change, mutationFn: (archived: boolean) => archiveThread(threadId, archived) });
  const archiving = useMutationProgress(change.mutationKey);
  const metadata = thread.metadata;
  const summary = thread.summary;
  const spec = summary.attached?.spec;
  const status = threadDisplayStatus(thread, fresh);
  const archiveBlock = archiveBlockReason(thread, fresh);
  const lastEventAt = timestampLabel(summary.lastEventAt);
  const activity = lastEventAt ? <TimeAgo value={lastEventAt} /> : "No events yet";
  return (
    <Table.Tr>
      <Table.Td style={{ width: "1%", whiteSpace: "nowrap" }}>
        <SessionStatusIndicator
          sessionId={threadId}
          kind={status.kind}
          label={status.label}
          stale={status.stale}
          closed={status.closed}
        />
      </Table.Td>
      <Table.Td>
        {/* The id is only useful once you're in the Thread's own detail view (which
          shows it beside the name); the list links by name where one exists. */}
        <Button variant="subtle" px="xs" onClick={() => onOpen(threadId)}>
          {metadata.name ?? threadId}
        </Button>
        {/* On a phone the other columns fold under the name, leaving room for the actions. */}
        <Stack gap={0} px="xs" hiddenFrom="sm">
          <Text size="xs" c="dimmed">
            {harnessLabel(attachedHarness(summary.attached))}
            {spec?.model ? ` · ${spec.model}` : ""}
          </Text>
          <Text size="xs" c="dimmed">
            {activity}
          </Text>
        </Stack>
        <ChangeFailure error={archiving.error} size="xs" px="xs" />
      </Table.Td>
      <Table.Td visibleFrom="sm">
        <Text size="sm">{harnessLabel(attachedHarness(summary.attached))}</Text>
        {spec?.model && (
          <Text size="xs" c="dimmed">
            {spec.model}
          </Text>
        )}
      </Table.Td>
      <Table.Td visibleFrom="sm">{activity}</Table.Td>
      <Table.Td style={{ width: "1%", whiteSpace: "nowrap" }}>
        <Group justify="flex-end">
          <Menu position="bottom-end">
            <Menu.Target>
              {/* The archive runs from the menu, so its progress shows on the menu's button. */}
              <ActionIcon
                ref={archiving.shownBy}
                variant="subtle"
                aria-label={`More actions for ${threadId}`}
                loading={archiving.pending}
              >
                <IconDotsVertical />
              </ActionIcon>
            </Menu.Target>
            <Menu.Dropdown>
              {traceSearch && (
                <Menu.Item
                  component="a"
                  href={traceSearchUrl(traceSearch, { kind: "session", id: threadId })}
                  target="_blank"
                  rel="noreferrer"
                  leftSection={<GrafanaIcon />}
                >
                  Session traces Grafana
                </Menu.Item>
              )}
              {metadata.archived ? (
                <Menu.Item leftSection={<IconArchiveOff />} onClick={() => archive.mutate(false)}>
                  Unarchive
                </Menu.Item>
              ) : (
                <Menu.Item
                  disabled={archiveBlock !== null}
                  title={archiveBlock ?? undefined}
                  leftSection={<IconArchive />}
                  onClick={() => archive.mutate(true)}
                >
                  {archiveBlock ?? "Archive"}
                </Menu.Item>
              )}
            </Menu.Dropdown>
          </Menu>
        </Group>
      </Table.Td>
    </Table.Tr>
  );
}
