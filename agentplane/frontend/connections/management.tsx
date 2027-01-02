import { connections } from "../transport/connections_client";
import { Alert, Button, Group, Select, Stack, Table, Text, TextInput } from "@mantine/core";
import "./management.css";
import { Fragment, type JSX, useCallback, useEffect, useState } from "react";

import { Code as ConnectCode, ConnectError } from "@connectrpc/connect";
import { useMutation } from "@tanstack/react-query";
import { displayableError } from "../transport/client";
import {
  connectionIdentities,
  listConnections,
  validateConnectionWatchFrame,
  rebindConnection,
  renameConnection,
  unbindConnection,
} from "./connection_service_client";

import {
  useWatchCollection,
  type CollectionConfig,
  type CollectionFrame,
  type CollectionWatchHandlers,
} from "../transport/watch_collection";

import { CallerGrants } from "./caller_grants";
import { InlineName } from "../ui/inline_name";
import { ContentRow } from "../ui/content_row/row";
import { ChangeFailure } from "../ui/change_failure";
import { GrantStatus, type Connection } from "../../mcp_edge/api/connection_service_pb";
import type { Identity } from "../../proto/identity_pb";
import { followConnect } from "../transport/connect";
import { itemMutation, useMutationProgress } from "../transport/query";
import { useStreamStatus } from "../transport/stream_status";
import { LastSeen } from "../ui/last_seen";
import { PendingMark } from "../ui/pending_mark";
import { Placeholder, SkeletonOf, SkeletonText } from "../ui/placeholder";

type Grant = Connection["grants"][number];

function identityKey(identity: Identity): string {
  return `${identity.name}/${identity.uid}`;
}

/** The grant described by a row: the connection's latest revision. */
function currentGrant(connection: Connection): Grant | undefined {
  return connection.grants.reduce<Grant | undefined>(
    (latest, grant) => (latest === undefined || grant.revision > latest.revision ? grant : latest),
    undefined
  );
}

const CONNECTIONS: CollectionConfig<Connection, never> = { kind: "Connection", key: (row) => row.id };

function followConnections(handlers: CollectionWatchHandlers<CollectionFrame<Connection, never>>): () => void {
  return followConnect((options) => connections.watchConnections({}, options), {
    ...handlers,
    onFrame: (value) => handlers.onFrame(validateConnectionWatchFrame(value).frame),
  });
}

type Rebinding = { row: Connection; target: string; confirm: boolean };

/** One Connection's row. Its renames, rebinds and unlinks hold and report this row alone. */
function ConnectionRow({
  row,
  identities,
  held,
  rebinding,
  onRebinding,
  unlinking,
  onUnlinking,
  grantsExpanded,
  onToggleGrants,
  answered,
  reload,
}: {
  row: Connection;
  identities: readonly Identity[];
  /** The page is reading Connections and Identities again, or its list is not current: the row's controls wait. */
  held: boolean;
  /** This row's Identity change in progress, if any. */
  rebinding: Rebinding | null;
  onRebinding: (rebinding: Rebinding | null) => void;
  /** This row's unlink awaiting confirmation, as read when it was asked for. */
  unlinking: Connection | null;
  onUnlinking: (connection: Connection | null) => void;
  grantsExpanded: boolean;
  onToggleGrants: () => void;
  answered: (updated: Connection) => void;
  reload: () => Promise<void>;
}): JSX.Element {
  const changes = useMutationProgress(["connection", row.id]);
  const busy = held || changes.pending;

  /** `change`, turning a version conflict into a reload and a message: nothing is retried. */
  async function unlessChanged(
    change: () => Promise<Connection>,
    conflictAdvice: string,
    dismissConfirmation?: () => void
  ): Promise<Connection> {
    try {
      return await change();
    } catch (failure) {
      if (!(failure instanceof ConnectError && failure.code === ConnectCode.Aborted)) throw failure;
      dismissConfirmation?.();
      try {
        await reload();
      } catch (refreshFailure) {
        throw new Error(
          `Connection changed elsewhere. Refresh failed: ${displayableError(refreshFailure)}. Nothing was retried.`,
          { cause: refreshFailure }
        );
      }
      throw new Error(`Connection changed elsewhere. ${conflictAdvice} Nothing was retried.`, { cause: failure });
    }
  }

  const renameChange = itemMutation("connection", row.id, "rename", `Rename OAuth client ${row.displayName}`);
  const rename = useMutation({
    ...renameChange,
    mutationFn: (name: string) =>
      unlessChanged(() => renameConnection(row, name), "Latest state loaded; review it before renaming again."),
    onSuccess: answered,
  });
  const rebindChange = itemMutation(
    "connection",
    row.id,
    "rebind",
    `Change the Identity of OAuth client ${row.displayName}`
  );
  const rebind = useMutation({
    ...rebindChange,
    mutationFn: (requested: Rebinding) => {
      const target = identities.find((identity) => identityKey(identity) === requested.target);
      if (!target) throw new Error("Selected Identity is no longer live. Refresh before retrying.");
      return unlessChanged(
        () => rebindConnection(requested.row, target),
        "Review its new binding before trying again.",
        () => onRebinding(null)
      );
    },
    onSuccess: (updated) => {
      answered(updated);
      onRebinding(null);
    },
  });
  const rebindProgress = useMutationProgress(rebindChange.mutationKey);
  const unbindChange = itemMutation("connection", row.id, "unbind", `Unlink OAuth client ${row.displayName}`);
  const unbind = useMutation({
    ...unbindChange,
    mutationFn: (connection: Connection) =>
      unlessChanged(
        () => unbindConnection(connection),
        "Latest state loaded; review it before trying again.",
        () => onUnlinking(null)
      ),
    onSuccess: (updated) => {
      answered(updated);
      onUnlinking(null);
    },
  });
  const unbindProgress = useMutationProgress(unbindChange.mutationKey);

  const grant = currentGrant(row);
  const currentKey = row.boundIdentity ? identityKey(row.boundIdentity) : null;
  const selected = rebinding !== null ? rebinding.target : currentKey;
  const currentIdentityIsLive =
    row.boundIdentity !== undefined &&
    identities.some((identity) => identity.name === row.boundIdentity?.name && identity.uid === row.boundIdentity?.uid);
  return (
    <Fragment>
      <Table.Tr ref={changes.shownBy} data-connection-id={row.id}>
        <Table.Td>
          <ContentRow
            title={
              <InlineName
                label="Client name"
                name={row.displayName}
                maxLength={200}
                disabled={busy}
                className="agentplane-connection-name"
                mark={<PendingMark mutationKey={renameChange.mutationKey} />}
                onCommit={(name) => {
                  // A Connection always has a name: a blank one leaves the stored name standing.
                  if (name !== null) rename.mutate(name);
                }}
              />
            }
            actions={
              unlinking === null && (
                <Button
                  color="red"
                  variant="light"
                  size="xs"
                  disabled={busy || row.grants.every((candidate) => candidate.status === GrantStatus.REVOKED)}
                  onClick={() => onUnlinking(row)}
                >
                  Unlink
                </Button>
              )
            }
          >
            <Text size="xs" c="dimmed" style={{ overflowWrap: "anywhere" }}>
              Client ID · {grant?.clientId ?? "—"}
            </Text>
            <Text size="xs" c="dimmed" style={{ overflowWrap: "anywhere" }}>
              Connection ID · {row.id}
            </Text>
          </ContentRow>
        </Table.Td>
        <Table.Td>
          {row.boundIdentity ? (
            <Stack gap={2}>
              <Text className="agentplane-connection-mobile-label" size="xs" fw={600}>
                Identity
              </Text>
              <Select
                aria-label={`Identity for ${row.displayName}`}
                value={selected}
                onChange={(value) => {
                  if (value) onRebinding({ row, target: value, confirm: false });
                }}
                data={[
                  ...identities.map((identity) => ({
                    value: identityKey(identity),
                    label: identity.name,
                  })),
                  ...(row.boundIdentity && !currentIdentityIsLive
                    ? [
                        {
                          value: currentKey!,
                          label: `${row.boundIdentity.name} (not live)`,
                          disabled: true,
                        },
                      ]
                    : []),
                ]}
                disabled={busy}
                size="xs"
                className="agentplane-connection-identity-select"
              />
              {row.boundIdentity && !currentIdentityIsLive && (
                <Text size="xs" c="orange">
                  Bound Identity is missing, deleting, or has been replaced
                </Text>
              )}
              {currentIdentityIsLive && (
                <Button
                  size="xs"
                  variant="subtle"
                  aria-expanded={grantsExpanded}
                  aria-controls={`caller-grants-${row.id}`}
                  onClick={onToggleGrants}
                >
                  {grantsExpanded ? "Hide grants" : "View grants"}
                </Button>
              )}
              {rebinding !== null && rebinding.target !== currentKey && !rebinding.confirm && (
                <Group gap="xs">
                  <Button size="xs" variant="subtle" onClick={() => onRebinding(null)}>
                    Cancel
                  </Button>
                  <Button size="xs" disabled={busy} onClick={() => onRebinding({ ...rebinding, confirm: true })}>
                    Apply
                  </Button>
                </Group>
              )}
              {rebinding?.confirm && (
                <Alert color="orange" title={`Change ${row.displayName}'s Identity?`}>
                  <Text size="sm">
                    Existing client tokens will act as Identity {rebinding.target} on future requests. Historical grant
                    and consent records stay unchanged. Pending Actions are not rewritten; already claimed executions
                    continue.
                  </Text>
                  <Group mt="xs">
                    <Button size="xs" variant="subtle" disabled={busy} onClick={() => onRebinding(null)}>
                      Cancel
                    </Button>
                    <Button
                      size="xs"
                      loading={rebindProgress.pending}
                      disabled={held}
                      onClick={() => rebind.mutate(rebinding)}
                    >
                      Confirm change
                    </Button>
                  </Group>
                </Alert>
              )}
            </Stack>
          ) : (
            <Text c="dimmed">Unbound</Text>
          )}
        </Table.Td>
      </Table.Tr>
      {unlinking !== null && (
        <Table.Tr data-unlink-connection-id={row.id}>
          <Table.Td colSpan={2}>
            <Alert color="orange" title={`Unlink ${row.displayName}?`}>
              <Text size="sm">
                Revokes access until the client is authorized again. Work already claimed will continue.
              </Text>
              <Group mt="xs" justify="flex-end">
                <Button variant="subtle" size="xs" disabled={busy} onClick={() => onUnlinking(null)}>
                  Cancel
                </Button>
                <Button
                  color="red"
                  size="xs"
                  loading={unbindProgress.pending}
                  disabled={held}
                  onClick={() => unbind.mutate(unlinking)}
                >
                  Confirm unlink
                </Button>
              </Group>
            </Alert>
          </Table.Td>
        </Table.Tr>
      )}

      {changes.error !== null && (
        <Table.Tr>
          <Table.Td colSpan={2}>
            <ChangeFailure error={changes.error} />
          </Table.Td>
        </Table.Tr>
      )}
      {grantsExpanded && row.boundIdentity && currentIdentityIsLive && (
        <Table.Tr>
          <Table.Td colSpan={2}>
            <div id={`caller-grants-${row.id}`}>
              <CallerGrants key={`${row.boundIdentity.name}/${row.boundIdentity.uid}`} identity={row.boundIdentity} />
            </div>
          </Table.Td>
        </Table.Tr>
      )}
    </Fragment>
  );
}

function ClientTableHead(): JSX.Element {
  return (
    <Table.Thead>
      <Table.Tr>
        <Table.Th>Client</Table.Th>
        <Table.Th>Identity</Table.Th>
      </Table.Tr>
    </Table.Thead>
  );
}

export function Connections(): JSX.Element {
  const { items, connection, current, replace, reset } = useWatchCollection(CONNECTIONS, followConnections);
  const stream = useStreamStatus("OAuth clients", connection);
  const rows = items ?? [];
  const [identities, setIdentities] = useState<Identity[]>([]);
  const [refreshing, setRefreshing] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [unlinking, setUnlinking] = useState<Connection | null>(null);
  const [expandedGrants, setExpandedGrants] = useState<string | null>(null);
  const [rebinding, setRebinding] = useState<Rebinding | null>(null);

  const load = useCallback(async (): Promise<void> => {
    const [connections, liveIdentities] = await Promise.all([listConnections(), connectionIdentities()]);
    reset(connections);
    setIdentities(liveIdentities);
  }, [reset]);

  const refresh = useCallback(async (): Promise<void> => {
    setRefreshing(true);
    setUnlinking(null);
    setRebinding(null);
    try {
      await load();
      setLoadError(null);
    } catch (failure) {
      setLoadError(displayableError(failure));
    } finally {
      setRefreshing(false);
    }
  }, [load]);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  return (
    <Stack>
      {loadError && (
        <Alert color="red" role="alert">
          {loadError}
        </Alert>
      )}
      {items === null && !loadError && (
        <Table className="agentplane-connections">
          <ClientTableHead />
          <Placeholder
            waitingFor={stream.name}
            since={stream.connection.since}
            shape="table"
            columns={2}
            count={2}
            row={(width) => (
              <>
                <Table.Td>
                  <ContentRow
                    title={
                      <SkeletonOf text="sm" width={width}>
                        <TextInput variant="unstyled" size="sm" />
                      </SkeletonOf>
                    }
                    actions={
                      <SkeletonOf width="4rem">
                        <Button size="xs" variant="light" />
                      </SkeletonOf>
                    }
                  >
                    <SkeletonText size="xs" width="70%" />
                    <SkeletonText size="xs" width="80%" />
                  </ContentRow>
                </Table.Td>
                <Table.Td>
                  <Stack gap={2}>
                    <SkeletonOf width="var(--agentplane-connection-picker-width)">
                      <Select size="xs" data={[]} />
                    </SkeletonOf>
                    <SkeletonOf text="xs" width="6rem">
                      <Button size="xs" variant="subtle" />
                    </SkeletonOf>
                  </Stack>
                </Table.Td>
              </>
            )}
          />
        </Table>
      )}
      {items !== null && (
        <LastSeen status={stream}>
          {rows.length === 0 && <Text c="dimmed">No OAuth clients yet. Authorize a client to create one.</Text>}
          {rows.length > 0 && (
            <Table className="agentplane-connections">
              <ClientTableHead />
              <Table.Tbody>
                {rows.map((row) => (
                  <ConnectionRow
                    key={row.id}
                    row={row}
                    identities={identities}
                    held={refreshing || !current}
                    rebinding={rebinding?.row.id === row.id ? rebinding : null}
                    onRebinding={setRebinding}
                    unlinking={unlinking?.id === row.id ? unlinking : null}
                    onUnlinking={setUnlinking}
                    grantsExpanded={expandedGrants === row.id}
                    onToggleGrants={() => setExpandedGrants(expandedGrants === row.id ? null : row.id)}
                    answered={replace}
                    reload={load}
                  />
                ))}
              </Table.Tbody>
            </Table>
          )}
        </LastSeen>
      )}
    </Stack>
  );
}
