import {
  ActionIcon,
  Box,
  Button,
  Checkbox,
  Group,
  Input,
  Modal,
  SegmentedControl,
  SimpleGrid,
  Stack,
  Table,
  Text,
  TextInput,
  Title,
  Tooltip,
  UnstyledButton,
} from "@mantine/core";
import { ContentRow } from "../ui/content_row/row";
import { useSearchParams } from "react-router";
import { Fragment, type JSX, type ReactNode, useMemo, useState } from "react";
import {
  KubernetesVolumeState as State,
  type StoragePool,
  type Volume,
} from "../../controlplane/environments/api/environment_service_pb";
import { SessionStatus_Admission } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { useSessionInventory } from "../sessions/live";
import { VolumeLayout, VolumePurpose } from "../../proto/volume_pb";
import { environmentInventoryFresh, useRequiredEnvironmentsLive, useVolumeInventory } from "./live";
import { PageTitleBar, TopbarTitle } from "../shell/topbar";
import { displayableError } from "../transport/client";
import { streamRegistry, type StreamStatus } from "../transport/stream_status";
import { EnvironmentLink, IdentityLink, SessionLink } from "../references/links";
import { formatBytes } from "../ui/format_bytes";
import { purposeName } from "./volume_purpose";
import { IconAlertTriangle, IconChevronDown, IconChevronRight, IconX } from "../ui/icons";
import { ResourceLinkList } from "../ui/resource_links/list";
import { LastSeen } from "../ui/last_seen";
import { Placeholder, SkeletonOf, SkeletonText } from "../ui/placeholder";
import { deleteVolume } from "./client";
import { poolLabel, useStoragePoolInventory } from "./storage_pool_inventory";

export const LAYOUTS: readonly { layout: VolumeLayout; name: string }[] = [
  { layout: VolumeLayout.DIRECTORY_TREE, name: "DirectoryTree" },
  { layout: VolumeLayout.RAW_DISK_IMAGE, name: "RawDiskImage" },
  { layout: VolumeLayout.BLOCK_FILESYSTEM, name: "BlockFilesystem" },
];

function layoutName(layout: VolumeLayout): string {
  return LAYOUTS.find((item) => item.layout === layout)?.name ?? "Unknown";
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

const nowrap = { whiteSpace: "nowrap" } as const;

/** Why a launch cannot mount this volume's claim, or null when it can. */
function reuseRefusal(v: Volume): string | null {
  const claim = kubernetes(v);
  if (!claim?.claimUid) return "A new Environment cannot use it: its Kubernetes claim is not confirmed.";
  if (![State.PENDING, State.BOUND].includes(claim.state))
    return `A new Environment cannot use it: its Kubernetes claim is ${backingState(v)}.`;
  return null;
}

function volumeAvailable(v: Volume): boolean {
  return !v.environmentUid && !v.deleting && reuseRefusal(v) === null;
}

// A lost or absent claim can still be retired. A replacement belongs to someone else.
// DeleteVolume may need an explicit retry after Kubernetes starts removing the claim.
function claimRefusal(v: Volume): string | null {
  const claim = kubernetes(v);
  if (!claim?.claimUid) return "Its Kubernetes claim is not confirmed yet.";
  switch (claim.state) {
    case State.PENDING:
    case State.BOUND:
    case State.LOST:
    case State.MISSING:
      return null;
    case State.TERMINATING:
      return v.deleting ? null : "Kubernetes is already deleting its claim. Delete it here once the claim is gone.";
    case State.REPLACED:
      return "Its Kubernetes claim was replaced, so this volume no longer owns it.";
    case State.PROVISIONING:
      return "Its Kubernetes claim is still provisioning.";
    default:
      return "Its Kubernetes claim state is unknown.";
  }
}

type SessionReference = { sessionId: string; open: boolean };
/** The Sessions that keep each harness store, by its UID; null until the Session watch is current. */
type References = ReadonlyMap<string, readonly SessionReference[]> | null;

/** Why the inventory does not delete this volume, shown on its disabled delete button; null when it may. */
function deletionRefusal(v: Volume, references: References, environmentName: string | undefined): string | null {
  if (!v.uid) return "This volume has no ID.";
  if (v.environmentUid) return `Attached to Environment ${environmentName ?? v.environmentUid}.`;
  const claim = claimRefusal(v);
  if (claim) return claim;
  if (v.purpose !== VolumePurpose.HARNESS_STORE) return null;
  // Its data is gone, so no Session can resume from it.
  if (kubernetes(v)?.state === State.MISSING) return null;
  if (references === null) return "Waiting for Sessions, to check that none uses this harness store.";
  const open = references.get(v.uid)?.filter((session) => session.open).length ?? 0;
  if (open === 0) return null;
  return open === 1
    ? "An open Session uses this harness store, so it can resume. Close or archive the Session to delete the store."
    : `${open} open Sessions use this harness store, so they can resume. Close or archive them to delete the store.`;
}

function deletable(v: Volume, references: References): boolean {
  return deletionRefusal(v, references, undefined) === null;
}

/** The groups Delete unused offers, in the order its dialog lists them. */
const UNUSED_KINDS = [
  { kind: "missing", label: "Kubernetes claim missing", detail: "Kubernetes no longer has their data.", chosen: true },
  { kind: "workspace", label: "Unattached workspaces", detail: null, chosen: true },
  { kind: "store", label: "Harness stores no Session uses", detail: null, chosen: true },
  {
    kind: "closed",
    label: "Harness stores of closed Sessions",
    detail: "Those Sessions can never reopen.",
    chosen: false,
  },
] as const;
type UnusedKind = (typeof UNUSED_KINDS)[number]["kind"];

/** Which group of Delete unused this volume falls in, or null when it offers the volume only by its own row. */
function unusedKind(v: Volume, references: References): UnusedKind | null {
  if (v.deleting || ![VolumePurpose.WORKSPACE, VolumePurpose.HARNESS_STORE].includes(v.purpose)) return null;
  if (!deletable(v, references)) return null;
  if (kubernetes(v)?.state === State.MISSING) return "missing";
  if (v.purpose === VolumePurpose.WORKSPACE) return "workspace";
  // Deletable, so every Session that keeps it is closed.
  return references?.get(v.uid)?.length ? "closed" : "store";
}

/** What the delete dialog asks about: one row's volume, or the unused volumes in view, grouped when offered. */
type DeleteRequest = { volume: Volume } | { unused: { volume: Volume; kind: UnusedKind }[] };

export function storageClass(volume: Volume): string {
  return kubernetes(volume)?.storageClass ?? "—";
}

/** The retained Volumes a launch acting as `identityUid` (null for a new Identity) may attach. */
export function useVolumeChoices(
  workspace: string | null,
  store: string | null,
  workspaceLayout: VolumeLayout,
  identityUid: string | null
): {
  items: Volume[] | null;
  current: boolean;
  status: StreamStatus;
  selectionError: string | null;
} {
  const { items, current, status } = useVolumeInventory();
  const available = useMemo(
    () =>
      items?.filter(
        (v) =>
          volumeAvailable(v) &&
          v.identityUid === identityUid &&
          v.layout === (v.purpose === VolumePurpose.WORKSPACE ? workspaceLayout : VolumeLayout.DIRECTORY_TREE)
      ) ?? null,
    [items, workspaceLayout, identityUid]
  );
  const selected = (id: string | null, purpose: VolumePurpose) =>
    id === null || available?.some((v) => v.uid === id && v.purpose === purpose);
  let selectionError: string | null = null;
  if ((workspace || store) && !current) selectionError = "Waiting to verify selected volumes.";
  else if (!selected(workspace, VolumePurpose.WORKSPACE))
    selectionError = "The selected workspace volume is unavailable. Choose another or create a new one.";
  else if (!selected(store, VolumePurpose.HARNESS_STORE))
    selectionError = "The selected harness store is unavailable. Choose another or create a new one.";
  return { items: available, current, status, selectionError };
}

/** Hover, focus and tap show `label`, also over a disabled control, which receives no pointer events itself. A tap
 * pins it open until focus leaves, since a touch has no hover to keep it. */
function Explained({ label, children }: { label: string; children: ReactNode }): JSX.Element {
  const [pinned, setPinned] = useState(false);
  return (
    <Tooltip
      label={label}
      opened={pinned || undefined}
      multiline
      maw={280}
      withArrow
      events={{ hover: true, focus: true, touch: true }}
    >
      <span
        style={{ display: "inline-flex" }}
        tabIndex={0}
        onClick={() => setPinned((value) => !value)}
        onBlur={() => setPinned(false)}
        onKeyDown={(event) => {
          if (event.key === "Escape") setPinned(false);
        }}
      >
        {children}
      </span>
    </Tooltip>
  );
}

/** The Identity whose Environments may attach the volume. */
function VolumeIdentity({ volume: v }: { volume: Volume }): JSX.Element {
  return <IdentityLink uid={v.identityUid} size="sm" />;
}

/** Where the volume is mounted. An unmounted one that a launch cannot use is marked with why. */
function Attachment({ volume: v }: { volume: Volume }): JSX.Element {
  if (v.deleting)
    return (
      <Text span size="sm" c="red">
        Deleting
      </Text>
    );
  if (v.environmentUid) return <EnvironmentLink uid={v.environmentUid} size="sm" />;
  const refusal = reuseRefusal(v);
  return (
    <Group component="span" gap={4} wrap="nowrap" display="inline-flex">
      <Text span size="sm" style={nowrap}>
        Not attached
      </Text>
      {refusal && (
        <Explained label={refusal}>
          <IconAlertTriangle role="img" aria-label={refusal} color="var(--mantine-color-yellow-filled)" />
        </Explained>
      )}
    </Group>
  );
}

function PoolTable({ pools }: { pools: StoragePool[] }): JSX.Element {
  const [expanded, toggle] = useExpanded();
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
          const open = expanded.has(uid);
          return (
            <Fragment key={uid}>
              <ExpandingRow open={open} onToggle={() => toggle(uid)}>
                <Table.Td>
                  <RowToggle open={open} onToggle={() => toggle(uid)}>
                    {name}
                  </RowToggle>
                  <Text size="xs" c="dimmed">
                    {backend?.case === "kubernetes" ? "Kubernetes · " + backend.value.storageClass : "Unknown backend"}
                  </Text>
                </Table.Td>
                <Table.Td ta="right" style={nowrap}>
                  {formatBytes(requestedBytes)}
                </Table.Td>
                <Table.Td ta="right" style={nowrap}>
                  {!spec ? (
                    "Unknown"
                  ) : ceiling === undefined ? (
                    <Explained label="Unlimited">
                      <span role="img" aria-label="Unlimited">
                        ∞
                      </span>
                    </Explained>
                  ) : (
                    formatBytes(ceiling)
                  )}
                </Table.Td>
              </ExpandingRow>
              {open && (
                <DetailsRow columns={3}>
                  <DetailFields>
                    <Field label="Pool UID" mono>
                      {uid}
                    </Field>
                    <Field label="Requested">{requestedBytes.toString()} bytes</Field>
                    {ceiling !== undefined && <Field label="Ceiling">{ceiling.toString()} bytes</Field>}
                  </DetailFields>
                </DetailsRow>
              )}
            </Fragment>
          );
        })}
      </Table.Tbody>
    </Table>
  );
}

/** The rows whose details are open, by key; they stay open while the watch updates their rows. */
function useExpanded(): [ReadonlySet<string>, (key: string) => void] {
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(new Set());
  const toggle = (key: string) =>
    setExpanded((current) => {
      const next = new Set(current);
      if (!next.delete(key)) next.add(key);
      return next;
    });
  return [expanded, toggle];
}

/** A row that opens its details when tapped anywhere outside its own links and controls. */
function ExpandingRow({
  open,
  onToggle,
  children,
}: {
  open: boolean;
  onToggle: () => void;
  children: ReactNode;
}): JSX.Element {
  return (
    <Table.Tr
      // Its details row continues it, so no border between them.
      style={{ cursor: "pointer", borderBottom: open ? "none" : undefined }}
      onClick={(event) => {
        if (!(event.target as Element).closest("a, button, input, [tabindex]")) onToggle();
      }}
    >
      {children}
    </Table.Tr>
  );
}

/** The first cell's disclosure: a chevron and the row's name. */
function RowToggle({
  open,
  onToggle,
  children,
}: {
  open: boolean;
  onToggle: () => void;
  children: ReactNode;
}): JSX.Element {
  return (
    <UnstyledButton
      aria-expanded={open}
      onClick={onToggle}
      fz="sm"
      style={{ display: "inline-flex", alignItems: "center", gap: 4, whiteSpace: "nowrap" }}
    >
      {open ? <IconChevronDown aria-hidden="true" /> : <IconChevronRight aria-hidden="true" />}
      {children}
    </UnstyledButton>
  );
}

/** A row's details, across the whole table under it. */
function DetailsRow({ columns, children }: { columns: number; children: ReactNode }): JSX.Element {
  return (
    <Table.Tr>
      <Table.Td colSpan={columns} pt={0}>
        <Stack gap={2} pl="lg">
          {children}
        </Stack>
      </Table.Td>
    </Table.Tr>
  );
}

/** Align the labels at their natural width, leaving the rest of the row to the values. */
function DetailFields({ children }: { children: ReactNode }): JSX.Element {
  return (
    <Box
      component="dl"
      m={0}
      style={{
        display: "grid",
        gridTemplateColumns: "max-content minmax(0, 1fr)",
        alignItems: "baseline",
        gap: "calc(var(--mantine-spacing-xs) / 4) var(--mantine-spacing-xs)",
      }}
    >
      {children}
    </Box>
  );
}

function Field({ label, mono = false, children }: { label: string; mono?: boolean; children: ReactNode }): JSX.Element {
  return (
    <>
      <Text component="dt" size="xs" c="dimmed">
        {label}
      </Text>
      <Text component="dd" m={0} size="xs" ff={mono ? "monospace" : undefined} style={{ overflowWrap: "anywhere" }}>
        {children}
      </Text>
    </>
  );
}

/** The volume's identifiers, Agentplane's apart from its Kubernetes backing. */
function VolumeDetails({ volume: v }: { volume: Volume }): JSX.Element {
  const claim = kubernetes(v);
  return (
    <SimpleGrid cols={{ base: 1, sm: 2 }} spacing="lg" verticalSpacing="xs">
      <Stack gap={2}>
        <Text size="xs" fw={600}>
          Agentplane
        </Text>
        <DetailFields>
          <Field label="Volume UID" mono>
            {v.uid}
          </Field>
          <Field label="Pool UID" mono>
            {v.poolUid}
          </Field>
          {v.environmentUid && (
            <Field label="Environment">
              <EnvironmentLink uid={v.environmentUid} />
            </Field>
          )}
          <Field label="Identity">
            <IdentityLink uid={v.identityUid} />
          </Field>
        </DetailFields>
      </Stack>
      <Stack gap={2}>
        <Text size="xs" fw={600}>
          Kubernetes
        </Text>
        <DetailFields>
          {claim?.claimName && (
            <Field label="Claim" mono>
              {claim.namespace}/{claim.claimName}
            </Field>
          )}
          {claim?.claimUid && (
            <Field label="Claim UID" mono>
              {claim.claimUid}
            </Field>
          )}
          <Field label="Claim state">{backingState(v)}</Field>
          <Field label="Storage class">{storageClass(v)}</Field>
        </DetailFields>
      </Stack>
    </SimpleGrid>
  );
}

function KubernetesSummary({ volume }: { volume: Volume }): JSX.Element {
  return (
    <>
      {backingState(volume)}
      <Text span inherit c="dimmed">
        {" · " + storageClass(volume)}
      </Text>
    </>
  );
}

/** Agentplane's own columns first, then the Kubernetes backing. On a phone every column but the first and the
 * delete button folds under the volume's ID. */
function VolumeTableHead({ picking }: { picking: boolean }): JSX.Element {
  return (
    <Table.Thead>
      <Table.Tr>
        <Table.Th>Volume</Table.Th>
        {!picking && <Table.Th visibleFrom="sm">Purpose</Table.Th>}
        <Table.Th visibleFrom="sm" ta="right">
          Capacity
        </Table.Th>
        {!picking && <Table.Th visibleFrom="sm">Attachment</Table.Th>}
        {!picking && <Table.Th visibleFrom="sm">Identity</Table.Th>}
        {!picking && <Table.Th visibleFrom="sm">Sessions</Table.Th>}
        {!picking && <Table.Th visibleFrom="sm">Pool</Table.Th>}
        <Table.Th visibleFrom="sm">Layout</Table.Th>
        <Table.Th visibleFrom="sm">Kubernetes</Table.Th>
      </Table.Tr>
    </Table.Thead>
  );
}

/** Deletes one volume, or says why it cannot. */
function DeleteButton({
  volume: v,
  refusal,
  onDelete,
}: {
  volume: Volume;
  refusal: string | null;
  onDelete: () => void;
}): JSX.Element {
  const label = `${v.deleting ? "Retry deleting" : "Delete"} volume ${v.uid}`;
  if (refusal === null)
    return (
      <Tooltip label={v.deleting ? "Retry deletion" : "Delete volume"} withArrow>
        <ActionIcon variant="subtle" color="red" aria-label={label} onClick={onDelete}>
          <IconX aria-hidden="true" />
        </ActionIcon>
      </Tooltip>
    );
  return (
    <Explained label={refusal}>
      {/* Subtle rather than Mantine's filled gray, and leaving hover and taps to the explanation around it. */}
      <ActionIcon
        variant="subtle"
        color="red"
        disabled
        aria-label={label}
        bg="transparent"
        style={{ pointerEvents: "none" }}
      >
        <IconX aria-hidden="true" />
      </ActionIcon>
    </Explained>
  );
}

const PICKER_COLUMNS = 4;
const INVENTORY_COLUMNS = 9;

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
      onDelete: (request: DeleteRequest) => void;
    }
)): JSX.Element {
  const [query, setQuery] = useState("");
  const [expanded, toggle] = useExpanded();
  const environments = useRequiredEnvironmentsLive();
  const environmentNames = new Map(
    (environmentInventoryFresh(environments) ? (environments.snapshot ?? []) : []).map(({ uid, name }) => [uid, name])
  );
  const visible = items.filter((v) =>
    [
      v.uid,
      v.poolUid,
      poolNames?.get(v.poolUid),
      storageClass(v),
      layoutName(v.layout),
      purposeName(v.purpose),
      v.environmentUid,
      environmentNames.get(v.environmentUid),
      kubernetes(v)?.claimName,
      backingState(v),
    ].some((value) => value?.toLowerCase().includes(query.trim().toLowerCase()))
  );
  const unused = visible.flatMap((volume) => {
    const kind = unusedKind(volume, references);
    return kind ? [{ volume, kind }] : [];
  });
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
            onClick={() => onDelete({ unused })}
          >
            {query.trim() ? "Delete matching unused" : "Delete unused"} ({unused.length})
          </Button>
        )}
      </Group>
      {visible.length === 0 ? (
        <Text size="sm">No matching volumes.</Text>
      ) : (
        <Table.ScrollContainer minWidth="auto">
          {/* No fixed width: phones fold columns away, and the cells decide when the table scrolls. */}
          <Table highlightOnHover aria-label={onPick ? "Available volumes" : "Retained volumes"}>
            <VolumeTableHead picking={onPick !== undefined} />
            <Table.Tbody>
              {visible.map((v) => {
                const linked = references?.get(v.uid) ?? [];
                const environmentName = environmentNames.get(v.environmentUid);
                const sessions =
                  v.purpose !== VolumePurpose.HARNESS_STORE ? null : !references && referencesStatus ? (
                    <Placeholder
                      waitingFor={referencesStatus.name}
                      since={referencesStatus.connection.since}
                      shape="dot"
                    />
                  ) : (
                    linked.map(({ sessionId: id }) => <SessionLink key={id} id={id} size="sm" />)
                  );
                const refusal = onDelete ? deletionRefusal(v, references, environmentName) : null;
                const open = expanded.has(v.uid);
                return (
                  <Fragment key={v.uid}>
                    <ExpandingRow open={open} onToggle={() => toggle(v.uid)}>
                      <Table.Td>
                        <ContentRow
                          title={
                            <RowToggle open={open} onToggle={() => toggle(v.uid)}>
                              <Text span inherit ff="monospace">
                                {v.uid.slice(0, 8)}
                              </Text>
                            </RowToggle>
                          }
                          actions={
                            onPick ? (
                              <Button
                                size="compact-xs"
                                variant="light"
                                aria-label={"Select " + v.uid}
                                disabled={stale}
                                onClick={() => onPick(v.uid)}
                              >
                                Select
                              </Button>
                            ) : onDelete ? (
                              <DeleteButton
                                volume={v}
                                refusal={refusal ?? (stale ? "Deletion waits for a current volume list." : null)}
                                onDelete={() => onDelete({ volume: v })}
                              />
                            ) : null
                          }
                        >
                          <Stack gap={2} hiddenFrom="sm" mt={2}>
                            <Text size="sm">
                              {[
                                ...(onPick ? [] : [purposeName(v.purpose)]),
                                formatBytes(v.capacityBytes),
                                ...(onPick ? [] : [poolLabel(v.poolUid, poolNames)]),
                                layoutName(v.layout),
                              ].join(" · ")}
                            </Text>
                            {!onPick && (
                              <Text size="sm" component="div">
                                {v.environmentUid && !v.deleting && "Attached to "}
                                <Attachment volume={v} />
                              </Text>
                            )}
                            {!onPick && (
                              <Text size="sm" component="div">
                                Identity <VolumeIdentity volume={v} />
                              </Text>
                            )}
                            {sessions && (!Array.isArray(sessions) || sessions.length > 0) && (
                              <ResourceLinkList wrap>{sessions}</ResourceLinkList>
                            )}
                            <Text size="xs" c="dimmed">
                              Kubernetes · <KubernetesSummary volume={v} />
                            </Text>
                          </Stack>
                        </ContentRow>
                      </Table.Td>

                      {!onPick && (
                        <Table.Td visibleFrom="sm" style={nowrap}>
                          {purposeName(v.purpose)}
                        </Table.Td>
                      )}
                      <Table.Td visibleFrom="sm" ta="right" style={nowrap}>
                        {formatBytes(v.capacityBytes)}
                      </Table.Td>
                      {!onPick && (
                        <Table.Td visibleFrom="sm">
                          <Attachment volume={v} />
                        </Table.Td>
                      )}
                      {!onPick && (
                        <Table.Td visibleFrom="sm">
                          <VolumeIdentity volume={v} />
                        </Table.Td>
                      )}
                      {!onPick && (
                        <Table.Td visibleFrom="sm">
                          <ResourceLinkList>{sessions}</ResourceLinkList>
                        </Table.Td>
                      )}
                      {!onPick && (
                        <Table.Td visibleFrom="sm" style={nowrap}>
                          {poolLabel(v.poolUid, poolNames)}
                        </Table.Td>
                      )}
                      <Table.Td visibleFrom="sm" style={nowrap}>
                        {layoutName(v.layout)}
                      </Table.Td>
                      <Table.Td visibleFrom="sm" style={nowrap}>
                        <KubernetesSummary volume={v} />
                      </Table.Td>
                    </ExpandingRow>
                    {open && (
                      <DetailsRow columns={onPick ? PICKER_COLUMNS : INVENTORY_COLUMNS}>
                        <VolumeDetails volume={v} />
                      </DetailsRow>
                    )}
                  </Fragment>
                );
              })}
            </Table.Tbody>
          </Table>
        </Table.ScrollContainer>
      )}
    </Stack>
  );
}

/** A launch slot's choice between a new volume, whose fields the caller shows, and a retained one picked here. */
export function VolumePicker({
  items,
  current,
  purpose,
  reuse,
  value,
  onReuse,
  onChange,
}: {
  items: Volume[];
  current: boolean;
  purpose: VolumePurpose;
  reuse: boolean;
  value: string | null;
  onReuse: (reuse: boolean) => void;
  onChange: (uid: string) => void;
}): JSX.Element {
  const [open, setOpen] = useState(false);
  const label = purpose === VolumePurpose.WORKSPACE ? "Workspace volume" : "Harness store";
  return (
    <Stack gap="xs">
      <Input.Wrapper label={label} labelElement="div">
        <div>
          <SegmentedControl
            aria-label={label + " source"}
            data={[
              { value: "new", label: "Create new" },
              // Switching to reuse needs a current list to pick from.
              { value: "existing", label: "Use existing", disabled: !current && !reuse },
            ]}
            value={reuse ? "existing" : "new"}
            onChange={(source) => {
              setOpen(false);
              onReuse(source === "existing");
            }}
          />
        </div>
      </Input.Wrapper>
      {reuse && value && (
        <Group gap="xs">
          <Text size="sm" ff="monospace" style={{ overflowWrap: "anywhere" }}>
            {value}
          </Text>
          <Button
            size="compact-sm"
            variant="default"
            disabled={!current && !open}
            aria-label={"Change " + label}
            aria-expanded={open}
            onClick={() => setOpen(!open)}
          >
            {open ? "Close" : "Change"}
          </Button>
        </Group>
      )}
      {reuse && (open || !value) && (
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
  const [searchParams, setSearchParams] = useSearchParams();
  const selectedVolume = searchParams.get("volume");
  const selectedPool = searchParams.get("pool");
  // Pools have a list but no watch. Re-read their totals when reservations
  // change. A response for an older set of volumes must not replace this one.
  const reservations = useMemo(() => items?.map((v) => [v.poolUid, v.uid] as const) ?? [], [items]);
  const { pools, poolNames } = useStoragePoolInventory(reservations);
  const [since] = useState(() => streamRegistry.now());
  const inventory = useSessionInventory();
  const sessions = inventory?.sessions;
  const references = useMemo(() => {
    if (!sessions) return null;
    const byStore = new Map<string, SessionReference[]>();
    for (const session of sessions) {
      const uid = session.status?.harnessStoreUid;
      const reference = {
        sessionId: session.sessionId,
        open: session.status?.admission !== SessionStatus_Admission.CLOSED,
      };
      if (uid) byStore.set(uid, [...(byStore.get(uid) ?? []), reference]);
    }
    return byStore;
  }, [sessions]);
  const [request, setRequest] = useState<DeleteRequest | null>(null);
  const [kinds, setKinds] = useState<ReadonlySet<UnusedKind>>(new Set());
  const offered =
    request && "unused" in request
      ? UNUSED_KINDS.map((group) => ({
          ...group,
          volumes: request.unused.flatMap(({ volume, kind }) => (kind === group.kind ? [volume] : [])),
        })).filter((group) => group.volumes.length > 0)
      : [];
  const targets = !request
    ? []
    : "volume" in request
      ? [request.volume]
      : offered.flatMap((group) => (kinds.has(group.kind) ? group.volumes : []));
  const [progress, setProgress] = useState<number | null>(null);
  const pending = progress !== null;
  const [failures, setFailures] = useState<string[]>([]);

  const eligible = new Set(items?.filter((v) => deletable(v, references)).map((v) => v.uid));
  const canConfirm = current && targets.length > 0 && targets.every((t) => eligible.has(t.uid));

  function openDeletion(next: DeleteRequest): void {
    setKinds(new Set(UNUSED_KINDS.filter((group) => group.chosen).map((group) => group.kind)));
    setRequest(next);
  }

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
    setRequest(null);
    setFailures(errors);
  }

  return (
    <Stack>
      <TopbarTitle>
        <PageTitleBar name="Volumes" />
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
        {pools.isPending || (pools.isFetching && pools.data === undefined) ? (
          <Placeholder waitingFor="Storage pools" since={since} shape="lines" count={2} />
        ) : pools.isError ? (
          <Text size="sm" role="alert" c="red">
            Could not list storage pools. {displayableError(pools.error)}
          </Text>
        ) : selectedPool ? (
          <>
            <Button
              size="compact-sm"
              variant="subtle"
              onClick={() =>
                setSearchParams((params) => {
                  const next = new URLSearchParams(params);
                  next.delete("pool");
                  return next;
                })
              }
            >
              Show all storage pools
            </Button>
            {pools.data.some(({ uid }) => uid === selectedPool) ? (
              <PoolTable pools={pools.data.filter(({ uid }) => uid === selectedPool)} />
            ) : (
              <Text size="sm">This storage pool is unavailable.</Text>
            )}
          </>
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
      {selectedVolume && (
        <Group gap="xs">
          <Text size="sm">Volume: {selectedVolume}</Text>
          <Button
            size="compact-sm"
            variant="subtle"
            onClick={() =>
              setSearchParams((params) => {
                const next = new URLSearchParams(params);
                next.delete("volume");
                return next;
              })
            }
          >
            Show all volumes
          </Button>
        </Group>
      )}
      {failures.map((failure) => (
        <Text key={failure} role="alert" c="red" style={{ overflowWrap: "anywhere" }}>
          {failure}
        </Text>
      ))}
      {items === null ? (
        <Stack gap="xs">
          {/* Where the list's search goes, so the table does not move when the list arrives. */}
          <TextInput type="search" aria-label="Search volumes" placeholder="Search volumes" disabled />
          <Table.ScrollContainer minWidth="auto">
            <Table aria-label="Retained volumes">
              <VolumeTableHead picking={false} />
              <Placeholder
                waitingFor={status.name}
                since={status.connection.since}
                shape="table"
                columns={INVENTORY_COLUMNS}
                count={3}
                row={(width) => (
                  <>
                    <Table.Td>
                      <ContentRow
                        title={<SkeletonText width="5rem" />}
                        actions={
                          <SkeletonOf>
                            <ActionIcon variant="subtle" />
                          </SkeletonOf>
                        }
                      >
                        <Stack gap={2} hiddenFrom="sm" mt={2}>
                          <SkeletonText width={width} />
                          <SkeletonText width="40%" />
                          <SkeletonText size="xs" width="60%" />
                        </Stack>
                      </ContentRow>
                    </Table.Td>
                    {Array.from({ length: INVENTORY_COLUMNS - 1 }, (_, index) => (
                      <Table.Td key={index} visibleFrom="sm">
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
          {selectedVolume && !items.some(({ uid }) => uid === selectedVolume) ? (
            <Text size="sm">This retained Volume is not in the inventory.</Text>
          ) : (
            <VolumeTable
              key={selectedVolume}
              items={selectedVolume ? items.filter(({ uid }) => uid === selectedVolume) : items}
              poolNames={poolNames}
              references={references}
              referencesStatus={inventory?.stream ?? null}
              onDelete={openDeletion}
              stale={!current || pending}
            />
          )}
        </LastSeen>
      )}
      {request && (
        <Modal
          opened
          title={"volume" in request ? "Delete retained volume?" : "Delete unused volumes?"}
          onClose={() => {
            if (!pending) setRequest(null);
          }}
          withCloseButton={!pending}
        >
          <Stack>
            {offered.length > 0 && (
              <Stack gap="xs">
                <Text size="sm">Choose which unused volumes to delete.</Text>
                {offered.map((group) => (
                  <Checkbox
                    key={group.kind}
                    label={group.label}
                    description={[
                      `${group.volumes.length} ${group.volumes.length === 1 ? "volume" : "volumes"}, ${formatBytes(group.volumes.reduce((sum, v) => sum + v.capacityBytes, 0n))}.`,
                      group.detail,
                    ]
                      .filter(Boolean)
                      .join(" ")}
                    checked={kinds.has(group.kind)}
                    disabled={pending}
                    onChange={(e) => {
                      const next = new Set(kinds);
                      if (e.currentTarget.checked) next.add(group.kind);
                      else next.delete(group.kind);
                      setKinds(next);
                    }}
                  />
                ))}
              </Stack>
            )}
            <Text>
              {"volume" in request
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
            {!pending && targets.length > 0 && !canConfirm && (
              <Text role="alert">Cannot confirm these volumes are still unused. Cancel and review the table.</Text>
            )}
            <Group justify="flex-end">
              <Button variant="default" disabled={pending} onClick={() => setRequest(null)} data-autofocus>
                Cancel
              </Button>
              <Button color="red" disabled={!canConfirm} loading={pending} onClick={() => void confirmDelete()}>
                {"volume" in request
                  ? "Delete volume"
                  : `Delete ${targets.length} ${targets.length === 1 ? "volume" : "volumes"}`}
              </Button>
            </Group>
          </Stack>
        </Modal>
      )}
    </Stack>
  );
}
