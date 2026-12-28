import { ActionIcon, Anchor, Button, Modal, Table, TextInput, Group, Stack, Text, Title } from "@mantine/core";
import { useQuery } from "@tanstack/react-query";
import { type JSX, useMemo, useState } from "react";
import { Link } from "react-router";
import {
  KubernetesVolumeState as State,
  type StoragePool,
  type Volume,
} from "../../controlplane/environments/api/environment_service_pb";
import { useOptionalSessionsLive, useSessionInventory } from "../sessions/live";
import { VolumeLayout, VolumePurpose } from "../../proto/volume_pb";
import { sandboxInventoryFresh, useRequiredSandboxesLive, useVolumeInventory } from "./live";
import { TopbarTitle } from "../shell/topbar";
import { displayableError } from "../transport/client";
import { streamRegistry, type StreamStatus } from "../transport/stream_status";
import { IconLogs, IconX } from "../ui/icons";
import { LastSeen } from "../ui/last_seen";
import { Placeholder, SkeletonOf, SkeletonText } from "../ui/placeholder";
import { deleteVolume, listStoragePools } from "./client";
import { formatBytes } from "./resources";

export const LAYOUTS: readonly { layout: VolumeLayout; name: string }[] = [
  { layout: VolumeLayout.DIRECTORY_TREE, name: "DirectoryTree" },
  { layout: VolumeLayout.RAW_DISK_IMAGE, name: "RawDiskImage" },
  { layout: VolumeLayout.BLOCK_FILESYSTEM, name: "BlockFilesystem" },
];

function layoutName(layout: VolumeLayout): string {
  return LAYOUTS.find((item) => item.layout === layout)?.name ?? "Unknown";
}

export function purposeName(purpose: VolumePurpose): string {
  switch (purpose) {
    case VolumePurpose.WORKSPACE:
      return "Workspace";
    case VolumePurpose.HARNESS_STORE:
      return "Harness store";
    default:
      return "Unknown";
  }
}

const stateNames: Record<State, string> = {
  [State.UNSPECIFIED]: "Unknown",
  [State.UNKNOWN]: "Unknown",
  [State.PROVISIONING]: "Provisioning",
  [State.MISSING]: "Missing",
  [State.REPLACED]: "Replaced",
  [State.TERMINATING]: "Terminating",
  [State.PENDING]: "Pending",
  [State.BOUND]: "Bound",
  [State.LOST]: "Lost",
};

function kubernetes(volume: Volume) {
  return volume.backing.case === "kubernetes" ? volume.backing.value : undefined;
}

function backingState(volume: Volume): string {
  return stateNames[kubernetes(volume)?.state ?? State.UNSPECIFIED] ?? "Unknown";
}

function volumeAvailable(v: Volume): boolean {
  const claim = kubernetes(v);
  return !v.environmentUid && !v.deleting && !!claim?.claimUid && [State.PENDING, State.BOUND].includes(claim.state);
}

// A lost or absent claim can still be retired. A replacement belongs to someone else.
// DeleteVolume may need an explicit retry after Kubernetes starts removing the claim.
function canDeleteVolume(v: Volume): boolean {
  const claim = kubernetes(v);
  if (!v.uid || v.environmentUid || !claim?.claimUid) return false;
  return (
    [State.PENDING, State.BOUND, State.LOST, State.MISSING].includes(claim.state) ||
    (v.deleting && claim.state === State.TERMINATING)
  );
}

export function storageClass(volume: Volume): string {
  return kubernetes(volume)?.storageClass ?? "—";
}

export function useVolumeChoices(
  workspace: string | null,
  store: string | null
): {
  items: Volume[] | null;
  current: boolean;
  status: StreamStatus;
  selectionError: string | null;
} {
  const { items, current, status } = useVolumeInventory();
  const available = useMemo(() => items?.filter(volumeAvailable) ?? null, [items]);
  const selected = (id: string | null, purpose: VolumePurpose) =>
    id === null || available?.some((v) => v.uid === id && v.purpose === purpose);
  let selectionError: string | null = null;
  if ((workspace || store) && !current)
    selectionError = "Waiting to verify selected volumes. You can switch to template defaults.";
  else if (!selected(workspace, VolumePurpose.WORKSPACE))
    selectionError = "The selected workspace volume is unavailable. Choose another or use the template default.";
  else if (!selected(store, VolumePurpose.HARNESS_STORE))
    selectionError = "The selected harness store is unavailable. Choose another or use the template default.";
  return { items: available, current, status, selectionError };
}

function Attachment({ volume: v, name }: { volume: Volume; name: string | undefined }): JSX.Element {
  if (v.deleting)
    return (
      <Text size="sm" c="red">
        Deleting
      </Text>
    );
  if (!v.environmentUid) return <>{volumeAvailable(v) ? "Available" : "Unattached"}</>;
  return name ? (
    <Anchor size="sm" component={Link} to={"/sandboxes/" + encodeURIComponent(name)}>
      {name}
    </Anchor>
  ) : (
    <>{v.environmentUid}</>
  );
}

type References = ReadonlyMap<string, string[]> | null;

function PoolTable({ pools }: { pools: StoragePool[] }): JSX.Element {
  if (!pools.length) return <Text size="sm">No storage pools configured.</Text>;
  return (
    <Table aria-label="Storage pools">
      <Table.Thead>
        <Table.Tr>
          <Table.Th>Pool</Table.Th>
          <Table.Th ta="right">Requested</Table.Th>
          <Table.Th ta="right">Ceiling</Table.Th>
        </Table.Tr>
      </Table.Thead>
      <Table.Tbody>
        {pools.map(({ uid, name, spec, requestedBytes }) => {
          const backend = spec?.backend;
          const ceiling = spec?.ceilingBytes;
          return (
            <Table.Tr key={uid}>
              <Table.Td style={{ overflowWrap: "anywhere" }}>
                <details>
                  <summary style={{ cursor: "pointer" }}>{name}</summary>
                  <Text size="xs" ff="monospace">
                    Pool UID: {uid}
                  </Text>
                  <Text size="xs">Requested: {requestedBytes.toString()} bytes</Text>
                  {ceiling !== undefined && <Text size="xs">Ceiling: {ceiling.toString()} bytes</Text>}
                </details>
                <Text size="xs" c="dimmed">
                  {backend?.case === "kubernetes" ? "Kubernetes · " + backend.value.storageClass : "Unknown backend"}
                </Text>
              </Table.Td>
              <Table.Td ta="right">{formatBytes(requestedBytes)}</Table.Td>
              <Table.Td ta="right">
                {!spec ? "Unknown" : ceiling === undefined ? "Unlimited" : formatBytes(ceiling)}
              </Table.Td>
            </Table.Tr>
          );
        })}
      </Table.Tbody>
    </Table>
  );
}

function deletable(v: Volume, references: References): boolean {
  return (
    canDeleteVolume(v) && (v.purpose !== VolumePurpose.HARNESS_STORE || (references !== null && !references.has(v.uid)))
  );
}

function VolumeTableHead({ picking }: { picking: boolean }): JSX.Element {
  return (
    <Table.Thead>
      <Table.Tr>
        {picking ? <Table.Th>Choose</Table.Th> : <Table.Th>Purpose</Table.Th>}
        <Table.Th>Volume ID</Table.Th>
        {!picking && <Table.Th>Pool</Table.Th>}
        {!picking && <Table.Th>Actions</Table.Th>}
        <Table.Th ta="right">Capacity</Table.Th>
        {!picking && <Table.Th>Attachment</Table.Th>}
        <Table.Th>Storage class</Table.Th>
        <Table.Th>Layout</Table.Th>
        <Table.Th>Claim state</Table.Th>
      </Table.Tr>
    </Table.Thead>
  );
}

function VolumeTable({
  items,
  onPick,
  onDelete,
  stale = false,
  references = null,
  referencesStatus = null,
  poolNames,
}: { items: Volume[]; stale?: boolean } & (
  | { onPick: (uid: string) => void; onDelete?: never; references?: never; referencesStatus?: never; poolNames?: never }
  | {
      onPick?: never;
      poolNames: ReadonlyMap<string, string> | undefined;
      references: References;
      /** The stream `references` comes from, which a harness store's delete waits for. */
      referencesStatus: StreamStatus | null;
      onDelete: (volumes: Volume[]) => void;
    }
)): JSX.Element {
  const [query, setQuery] = useState("");
  const environments = useRequiredSandboxesLive();
  const environmentNames = new Map(
    (sandboxInventoryFresh(environments) ? (environments.snapshot ?? []) : []).map(({ uid, name }) => [uid, name])
  );
  const liveThreads = useOptionalSessionsLive();
  const sessionNames = new Map(
    (liveThreads?.snapshot?.threads ?? []).map((thread) => [thread.metadata.threadId, thread.metadata.name])
  );
  const visible = items.filter((v) =>
    [
      v.uid,
      v.poolUid,
      v.poolUid && poolNames?.get(v.poolUid),
      storageClass(v),
      layoutName(v.layout),
      purposeName(v.purpose),
      v.environmentUid,
      environmentNames.get(v.environmentUid),
      kubernetes(v)?.claimName,
      backingState(v),
    ].some((value) => value?.toLowerCase().includes(query.trim().toLowerCase()))
  );
  const unused = visible.filter(
    (v) =>
      !v.deleting &&
      [VolumePurpose.WORKSPACE, VolumePurpose.HARNESS_STORE].includes(v.purpose) &&
      deletable(v, references)
  );
  if (items.length === 0)
    return <Text size="sm">{onPick ? "No available volumes for this slot." : "No retained volumes."}</Text>;
  return (
    <Stack gap="xs">
      <Group gap="xs">
        <TextInput
          flex="1 1 12rem"
          type="search"
          aria-label="Search volumes"
          placeholder="Search volumes"
          value={query}
          onChange={(e) => setQuery(e.currentTarget.value)}
        />
        {onDelete && (
          <Button
            color="red"
            variant="light"
            size="compact-sm"
            disabled={stale || !unused.length}
            onClick={() => onDelete(unused)}
          >
            {query.trim() ? "Delete matching unused" : "Delete unused"} ({unused.length})
          </Button>
        )}
      </Group>
      {visible.length === 0 ? (
        <Text size="sm">No matching volumes.</Text>
      ) : (
        <Table.ScrollContainer minWidth={onPick ? 580 : 780}>
          <Table highlightOnHover aria-label={onPick ? "Available volumes" : "Retained volumes"}>
            <VolumeTableHead picking={onPick !== undefined} />
            <Table.Tbody>
              {visible.map((v) => {
                const claim = kubernetes(v);
                const linked = references?.get(v.uid) ?? [];
                const needsSessions = v.purpose === VolumePurpose.HARNESS_STORE;
                return (
                  <Table.Tr key={v.uid}>
                    <Table.Td>
                      {onPick ? (
                        <Button
                          size="compact-xs"
                          variant="light"
                          aria-label={"Select " + v.uid}
                          disabled={stale}
                          onClick={() => onPick(v.uid)}
                        >
                          Select
                        </Button>
                      ) : (
                        purposeName(v.purpose)
                      )}
                    </Table.Td>
                    <Table.Td>
                      <details>
                        <summary style={{ cursor: "pointer", fontFamily: "monospace" }}>{v.uid.slice(0, 8)}</summary>
                        <Stack gap={2} w="12rem" style={{ overflowWrap: "anywhere" }}>
                          <Text size="xs">{v.uid}</Text>
                          {v.poolUid && <Text size="xs">Pool UID: {v.poolUid}</Text>}
                          {claim?.claimName && (
                            <Text size="xs">
                              Claim: {claim.namespace}/{claim.claimName}
                            </Text>
                          )}
                          {claim?.claimUid && <Text size="xs">Claim UID: {claim.claimUid}</Text>}
                          {v.environmentUid && <Text size="xs">Environment UID: {v.environmentUid}</Text>}
                        </Stack>
                      </details>
                    </Table.Td>
                    {onDelete && (
                      <Table.Td style={{ overflowWrap: "anywhere" }}>
                        {!v.poolUid
                          ? "Unpooled"
                          : (poolNames?.get(v.poolUid) ?? (poolNames ? "Unknown pool · " : "Pool UID · ") + v.poolUid)}
                      </Table.Td>
                    )}
                    {onDelete && (
                      <Table.Td>
                        {needsSessions && !references && referencesStatus && (
                          <Placeholder
                            waitingFor={referencesStatus.name}
                            since={referencesStatus.connection.since}
                            shape="dot"
                          />
                        )}
                        {linked.map((id) => (
                          <Anchor
                            key={id}
                            display="block"
                            size="xs"
                            component={Link}
                            to={"/sessions/" + encodeURIComponent(id)}
                            style={{ display: "inline-flex", alignItems: "center", gap: 4 }}
                          >
                            <IconLogs aria-hidden="true" />
                            {sessionNames.get(id) ?? id.slice(0, 8)}
                          </Anchor>
                        ))}
                        {deletable(v, references) && (
                          <ActionIcon
                            variant="subtle"
                            color="red"
                            disabled={stale}
                            title={v.deleting ? "Retry deletion" : "Delete volume"}
                            aria-label={`${v.deleting ? "Retry deleting" : "Delete"} volume ${v.uid}`}
                            onClick={() => onDelete([v])}
                          >
                            <IconX aria-hidden="true" />
                          </ActionIcon>
                        )}
                      </Table.Td>
                    )}
                    <Table.Td ta="right" style={{ whiteSpace: "nowrap" }}>
                      {formatBytes(v.capacityBytes)}
                    </Table.Td>
                    {!onPick && (
                      <Table.Td>
                        <Attachment volume={v} name={environmentNames.get(v.environmentUid)} />
                      </Table.Td>
                    )}
                    <Table.Td>{storageClass(v)}</Table.Td>
                    <Table.Td>{layoutName(v.layout)}</Table.Td>
                    <Table.Td>{backingState(v)}</Table.Td>
                  </Table.Tr>
                );
              })}
            </Table.Tbody>
          </Table>
        </Table.ScrollContainer>
      )}
    </Stack>
  );
}

export function VolumePicker({
  items,
  current,
  purpose,
  fresh,
  onCreate,
  onDefault,
  value,
  onChange,
}: {
  items: Volume[];
  current: boolean;
  purpose: VolumePurpose;
  fresh: boolean;
  onCreate: () => void;
  onDefault: () => void;
  value: string | null;
  onChange: (uid: string | null) => void;
}): JSX.Element {
  const [open, setOpen] = useState(false);
  const label = purpose === VolumePurpose.WORKSPACE ? "Workspace volume" : "Harness store";
  return (
    <Stack gap="xs">
      <Group gap="xs">
        <Text size="sm" fw={500} w="9rem">
          {label}
        </Text>
        <Button
          size="compact-sm"
          variant="light"
          disabled={!current && !open}
          aria-label={"Choose " + label}
          aria-expanded={open}
          onClick={() => setOpen(!open)}
        >
          {open ? "Close" : value ? "Change" : "Use existing"}
        </Button>
        <Text size="sm" style={{ overflowWrap: "anywhere" }}>
          {value ?? (fresh ? "Create new" : "Template default")}
        </Text>
        {(value || !fresh) && (
          <Button
            variant="light"
            size="compact-sm"
            onClick={() => {
              setOpen(false);
              if (fresh) onChange(null);
              else onCreate();
            }}
          >
            Create new
          </Button>
        )}
        {(value || fresh) && (
          <Button
            variant="subtle"
            size="compact-xs"
            onClick={() => {
              setOpen(false);
              onDefault();
            }}
          >
            Use template default
          </Button>
        )}
      </Group>
      {open && (
        <VolumeTable
          stale={!current}
          items={items.filter((v) => v.purpose === purpose)}
          onPick={(uid) => {
            onChange(uid);
            setOpen(false);
          }}
        />
      )}
    </Stack>
  );
}

export function VolumesPage(): JSX.Element {
  const { items, current, status } = useVolumeInventory();
  // Pools have a list but no watch. Re-read their totals when reservations
  // change. A response for an older set of volumes must not replace this one.
  const reservations = useMemo(() => items?.flatMap((v) => (v.poolUid ? [[v.poolUid, v.uid]] : [])) ?? [], [items]);
  const pools = useQuery({
    queryKey: ["storage-pool-inventory", reservations],
    queryFn: listStoragePools,
    gcTime: 0,
    staleTime: 0,
  });
  const [since] = useState(() => streamRegistry.now());
  const poolNames = useMemo(
    () => (pools.isSuccess ? new Map(pools.data.map((pool) => [pool.uid, pool.name])) : undefined),
    [pools.data, pools.isSuccess]
  );
  const inventory = useSessionInventory();
  const sessions = inventory?.sessions;
  const references = useMemo(() => {
    if (!sessions) return null;
    const byStore = new Map<string, string[]>();
    for (const session of sessions) {
      const uid = session.status?.harnessStoreUid;
      if (uid) byStore.set(uid, [...(byStore.get(uid) ?? []), session.sessionId]);
    }
    return byStore;
  }, [sessions]);
  const [targets, setTargets] = useState<Volume[]>([]);
  const [progress, setProgress] = useState<number | null>(null);
  const pending = progress !== null;
  const [failures, setFailures] = useState<string[]>([]);

  const eligible = new Set(items?.filter((v) => deletable(v, references)).map((v) => v.uid));
  const canConfirm = current && targets.every((t) => eligible.has(t.uid));

  async function confirmDelete(): Promise<void> {
    setFailures([]);
    const errors: string[] = [];
    // Only submit the exact IDs shown in the dialog. Each delete rechecks
    // attachment and claim ownership; one refusal need not block the others.
    for (const [index, volume] of targets.entries()) {
      setProgress(index + 1);
      try {
        await deleteVolume(volume.uid);
      } catch (error) {
        errors.push(`Could not confirm deletion of volume ${volume.uid}. ${displayableError(error)}`);
      }
    }
    setProgress(null);
    setTargets([]);
    setFailures(errors);
  }

  return (
    <Stack>
      <TopbarTitle>
        <Title order={1} size="h4">
          Volumes
        </Title>
      </TopbarTitle>
      <Stack gap="xs">
        <Group gap="sm">
          <Title order={2} size="h5">
            Storage pools
          </Title>
          {/* TODO: Remove Refresh pools when storage pools support a watch. */}
          <Button size="compact-sm" variant="subtle" loading={pools.isFetching} onClick={() => void pools.refetch()}>
            Refresh pools
          </Button>
        </Group>
        <Text size="sm" c="dimmed">
          Snapshot of requested capacity, including volumes pending deletion.
        </Text>
        {pools.isFetching || pools.isPending ? (
          <Placeholder waitingFor="Storage pools" since={since} shape="lines" count={2} />
        ) : pools.isError ? (
          <Text size="sm" role="alert" c="red">
            Could not list storage pools. {displayableError(pools.error)}
          </Text>
        ) : (
          <PoolTable pools={pools.data} />
        )}
      </Stack>
      <Title order={2} size="h5">
        Retained volumes
      </Title>
      <Text size="sm">
        These volumes survive Environment deletion. Storage owned by an Environment is not listed here.
      </Text>
      {failures.map((failure) => (
        <Text key={failure} role="alert" c="red" style={{ overflowWrap: "anywhere" }}>
          {failure}
        </Text>
      ))}
      {items === null ? (
        <Stack gap="xs">
          {/* Where the list's search goes, so the table does not move when the list arrives. */}
          <TextInput type="search" aria-label="Search volumes" placeholder="Search volumes" disabled />
          <Table.ScrollContainer minWidth={780}>
            <Table aria-label="Retained volumes">
              <VolumeTableHead picking={false} />
              <Placeholder
                waitingFor={status.name}
                since={status.connection.since}
                shape="table"
                columns={8}
                count={3}
                row={(width) => (
                  <>
                    <Table.Td>
                      <SkeletonText width="80%" />
                    </Table.Td>
                    <Table.Td>
                      <SkeletonText width="5rem" />
                    </Table.Td>
                    <Table.Td>
                      <SkeletonOf>
                        <ActionIcon variant="subtle" />
                      </SkeletonOf>
                    </Table.Td>
                    {Array.from({ length: 5 }, (_, index) => (
                      <Table.Td key={index}>
                        <SkeletonText width={width} />
                      </Table.Td>
                    ))}
                  </>
                )}
              />
            </Table>
          </Table.ScrollContainer>
        </Stack>
      ) : (
        <LastSeen status={status}>
          <VolumeTable
            items={items}
            poolNames={poolNames}
            references={references}
            referencesStatus={inventory?.stream ?? null}
            onDelete={setTargets}
            stale={!current || pending}
          />
        </LastSeen>
      )}
      {targets.length > 0 && (
        <Modal
          opened
          title={targets.length === 1 ? "Delete retained volume?" : `Delete ${targets.length} unused volumes?`}
          onClose={() => {
            if (!pending) setTargets([]);
          }}
          withCloseButton={!pending}
        >
          <Stack>
            <Text>
              {targets.length === 1
                ? "This permanently deletes the volume and its data."
                : `This permanently deletes the listed volumes and their data (${formatBytes(targets.reduce((sum, v) => sum + v.capacityBytes, 0n))} total).`}{" "}
              This cannot be undone.
            </Text>
            <Stack gap="sm" mah="45dvh" style={{ overflowY: "auto" }}>
              {targets.map((target) => (
                <Stack key={target.uid} gap={4}>
                  <Text ff="monospace" size="sm" style={{ overflowWrap: "anywhere" }}>
                    {target.uid}
                  </Text>
                  <Text size="sm" c="dimmed">
                    {purposeName(target.purpose)} · {formatBytes(target.capacityBytes)} · {storageClass(target)} ·{" "}
                    {layoutName(target.layout)}
                  </Text>
                </Stack>
              ))}
            </Stack>
            {pending && targets.length > 1 && (
              <Text role="status">
                Deleting {progress} of {targets.length}…
              </Text>
            )}
            {!pending && !canConfirm && (
              <Text role="alert">Cannot confirm these volumes are still unused. Cancel and review the table.</Text>
            )}
            <Group justify="flex-end">
              <Button variant="default" disabled={pending} onClick={() => setTargets([])} data-autofocus>
                Cancel
              </Button>
              <Button color="red" disabled={!canConfirm} loading={pending} onClick={() => void confirmDelete()}>
                {targets.length === 1 ? "Delete volume" : `Delete ${targets.length} volumes`}
              </Button>
            </Group>
          </Stack>
        </Modal>
      )}
    </Stack>
  );
}
