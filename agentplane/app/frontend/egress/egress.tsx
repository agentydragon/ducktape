import { egress } from "../transport/egress_client";
import { Badge, Button, SegmentedControl, Stack, Table, Text, Title, Tooltip } from "@mantine/core";
import { type JSX, useMemo, useState } from "react";
import { useSearchParams } from "react-router";

import { create } from "@bufbuild/protobuf";
import { type Decision, type DecisionRemoval, DecisionRemovalSchema } from "../../../egress/api/admin/egress_admin_pb";
import type { Identity } from "../../../proto/identity_pb";
import { TimeAgo } from "../ui/time_ago";
import { decisionAt, decisionOutcome, decisionReason, type DecisionGroup, groupDecisions } from "./decision_groups";
import {
  useWatchCollection,
  type CollectionConfig,
  type CollectionFrame,
  type CollectionWatchHandlers,
} from "../transport/watch_collection";
import { followConnect } from "../transport/connect";
import { type StreamConnection } from "../transport/stream_reader";
import { useStreamStatus } from "../transport/stream_status";

/** The groups whose requests are listed, comma-separated; a group key has no comma in it. */
const GROUPS_PARAM = "decision_groups";
/** Present while the log is shown as one row per request. */
const EVERY_REQUEST_PARAM = "every_request";
/** Requests listed under an open group before "Show all". */
const MEMBERS_SHOWN = 50;

const DECISIONS: CollectionConfig<Decision, DecisionRemoval> = {
  kind: "Egress decision",
  key: (decision) => decision.eventId,
  removal: { key: (removed) => removed.eventId },
};

const NO_SNAPSHOT_CHUNKS = (chunk: never): readonly Decision[] => chunk;

function reasonOf(decision: Decision): string {
  return decisionOutcome(decision) === "allow"
    ? [decision.policy, decision.substituted ? "credential substituted" : null].filter((part) => part).join(" · ")
    : (decisionReason(decision) ?? "");
}

function destination(decision: { host: string; port: number }): string {
  return `${decision.host}${decision.port !== 443 ? `:${decision.port}` : ""}`;
}

function DecisionRow({ decision, nested }: { decision: Decision; nested: boolean }): JSX.Element {
  const reason = reasonOf(decision);
  return (
    <Table.Tr>
      <Table.Td pl={nested ? "xl" : undefined}>
        <Text size="sm" style={{ whiteSpace: "nowrap" }}>
          <TimeAgo value={decisionAt(decision)} />
        </Text>
      </Table.Td>
      <Table.Td>
        <Text size="sm">{decision.method}</Text>
      </Table.Td>
      <Table.Td>
        <Text size="sm" style={{ overflowWrap: "anywhere" }}>
          {destination(decision)}
        </Text>
        {decision.address && (
          <Text size="xs" c="dimmed" style={{ overflowWrap: "anywhere" }}>
            {decision.address}
          </Text>
        )}
        <Text size="xs" c="dimmed" hiddenFrom="sm" style={{ overflowWrap: "anywhere" }}>
          {reason}
        </Text>
      </Table.Td>
      <Table.Td>
        <Badge
          color={
            decisionOutcome(decision) === "allow" ? "green" : decisionOutcome(decision) === "deny" ? "red" : "gray"
          }
        >
          {decisionOutcome(decision)}
        </Badge>
      </Table.Td>
      <Table.Td visibleFrom="sm">
        <Text size="sm">{reason || "—"}</Text>
      </Table.Td>
    </Table.Tr>
  );
}

function DecisionGroupRows({
  group,
  open,
  onToggle,
}: {
  group: DecisionGroup;
  open: boolean;
  onToggle: () => void;
}): JSX.Element {
  const [showAll, setShowAll] = useState(false);
  if (group.members.length === 1) return <DecisionRow decision={group.members[0]} nested={false} />;
  const reason = reasonOf({ ...group.members[0], substituted: group.substituted });
  const listed = showAll ? group.members : group.members.slice(0, MEMBERS_SHOWN);
  return (
    <>
      <Table.Tr>
        <Table.Td>
          <Tooltip
            label={
              <>
                First <TimeAgo value={group.firstAt} />
              </>
            }
            withArrow
          >
            <Text size="sm" style={{ whiteSpace: "nowrap" }}>
              <TimeAgo value={group.lastAt} />
            </Text>
          </Tooltip>
        </Table.Td>
        <Table.Td>
          <Text size="sm">{group.method}</Text>
        </Table.Td>
        <Table.Td>
          <Text size="sm" style={{ overflowWrap: "anywhere" }}>
            {destination(group)}
          </Text>
          <Button size="compact-xs" variant="subtle" onClick={onToggle} aria-expanded={open}>
            {open ? "Hide" : "Show"} {group.members.length} requests
          </Button>
          <Text size="xs" c="dimmed" hiddenFrom="sm" style={{ overflowWrap: "anywhere" }}>
            {reason}
          </Text>
        </Table.Td>
        <Table.Td>
          <Badge
            color={
              decisionOutcome(group.members[0]) === "allow"
                ? "green"
                : decisionOutcome(group.members[0]) === "deny"
                  ? "red"
                  : "gray"
            }
          >
            {decisionOutcome(group.members[0])}
          </Badge>
        </Table.Td>
        <Table.Td visibleFrom="sm">
          <Text size="sm">{reason || "—"}</Text>
        </Table.Td>
      </Table.Tr>
      {open && listed.map((member, index) => <DecisionRow key={index} decision={member} nested />)}
      {open && listed.length < group.members.length && (
        <Table.Tr>
          <Table.Td colSpan={5} pl="xl">
            <Button size="compact-xs" variant="subtle" onClick={() => setShowAll(true)}>
              Show all {group.members.length}
            </Button>
          </Table.Td>
        </Table.Tr>
      )}
    </>
  );
}

function DecisionsTable({ decisions }: { decisions: Decision[] }): JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  const everyRequest = searchParams.has(EVERY_REQUEST_PARAM);
  const open = new Set((searchParams.get(GROUPS_PARAM) ?? "").split(",").filter((key) => key));
  function update(change: (params: URLSearchParams) => void): void {
    const params = new URLSearchParams(searchParams);
    change(params);
    setSearchParams(params, { replace: true });
  }
  function toggle(key: string): void {
    const next = new Set(open);
    if (!next.delete(key)) next.add(key);
    update((params) => (next.size === 0 ? params.delete(GROUPS_PARAM) : params.set(GROUPS_PARAM, [...next].join(","))));
  }
  const groups = groupDecisions(decisions);
  return (
    <Stack gap="xs">
      <SegmentedControl
        size="xs"
        value={everyRequest ? "every" : "grouped"}
        onChange={(value) =>
          update((params) =>
            value === "every" ? params.set(EVERY_REQUEST_PARAM, "") : params.delete(EVERY_REQUEST_PARAM)
          )
        }
        data={[
          { value: "grouped", label: "Grouped" },
          { value: "every", label: "Every request" },
        ]}
      />
      <Table>
        <Table.Thead>
          <Table.Tr>
            <Table.Th>{everyRequest ? "Time" : "Last"}</Table.Th>
            <Table.Th>Method</Table.Th>
            <Table.Th>Host</Table.Th>
            <Table.Th>Decision</Table.Th>
            <Table.Th visibleFrom="sm">Reason</Table.Th>
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {decisions.length === 0 && (
            <Table.Tr>
              <Table.Td colSpan={5}>
                <Text size="sm" c="dimmed">
                  No decisions yet.
                </Text>
              </Table.Td>
            </Table.Tr>
          )}
          {everyRequest
            ? // Newest first: the log is served oldest first.
              [...decisions]
                .reverse()
                .map((decision, index) => <DecisionRow key={index} decision={decision} nested={false} />)
            : groups.map((group) => (
                <DecisionGroupRows
                  key={group.key}
                  group={group}
                  open={open.has(group.key)}
                  onToggle={() => toggle(group.key)}
                />
              ))}
        </Table.Tbody>
      </Table>
    </Stack>
  );
}

/** Complete recent windows for one Identity incarnation across its Sandboxes. */
function useEgressDecisions({ name, uid }: Pick<Identity, "name" | "uid">): {
  decisions: Decision[] | null;
  connection: StreamConnection;
} {
  const follow = useMemo(
    () => (handlers: CollectionWatchHandlers<CollectionFrame<Decision, never, DecisionRemoval>>) =>
      followConnect(
        (options) => egress.watchDecisions({ filter: { scope: { case: "identityUid", value: uid } } }, options),
        {
          initialFrameTimeoutMs: 5000,
          idleTimeoutMs: 45_000,
          onOpen: handlers.onOpen,
          onFrame: ({ frame }) => {
            switch (frame.case) {
              case "upsert":
              case "removed":
                handlers.onFrame(frame);
                break;
              case "caughtUp":
                handlers.onFrame({ case: "caughtUp" });
                break;
              case "reconnectRequired":
                handlers.onFrame({ case: "reconnectRequired" });
                break;
              // CLEANUP(added 2026-12-24): Remove these cases once Egress sends only the frames above.
              case "snapshot":
                for (const decision of frame.value.decisions) handlers.onFrame({ case: "upsert", value: decision });
                handlers.onFrame({ case: "caughtUp" });
                break;
              case "delta":
                for (const eventId of frame.value.removedEventIds)
                  handlers.onFrame({ case: "removed", value: create(DecisionRemovalSchema, { eventId }) });
                for (const decision of frame.value.added) handlers.onFrame({ case: "upsert", value: decision });
                break;
              case "heartbeat":
                handlers.onFrame({ case: "caughtUp" });
                break;
              default:
                throw new Error("Egress returned an empty decision watch frame.");
            }
          },
          onConnection: handlers.onConnection,
        }
      ),
    [uid]
  );
  const { items, connection } = useWatchCollection(DECISIONS, follow, NO_SNAPSHOT_CHUNKS, true);
  const decisions = useMemo(
    () =>
      items === null
        ? null
        : [...items].sort((a, b) => {
            const as = a.at?.seconds ?? 0n;
            const bs = b.at?.seconds ?? 0n;
            if (as !== bs) return as < bs ? -1 : 1;
            const nanos = (a.at?.nanos ?? 0) - (b.at?.nanos ?? 0);
            return nanos || a.eventId.localeCompare(b.eventId);
          }),
    [items]
  );
  useStreamStatus(`Egress decisions of Identity ${name}`, connection);
  return { decisions, connection };
}

/** The Identity incarnation's recent Egress decisions across all its Sandboxes. */
export function EgressLog({ identity }: { identity: Pick<Identity, "name" | "uid"> }): JSX.Element {
  const { decisions, connection } = useEgressDecisions(identity);
  return (
    <Stack gap="xs">
      <Title order={5}>Recent decisions</Title>
      <Text size="xs" c="dimmed">
        Requests made as Identity {identity.name}, across all Sandboxes using this incarnation.
      </Text>
      {connection.phase === "reconnecting" && (
        <Text size="sm" c="dimmed">
          Egress decisions for Identity {identity.name} are unavailable. Reconnecting…
        </Text>
      )}
      {decisions !== null && <DecisionsTable decisions={decisions} />}
    </Stack>
  );
}
