import { ActionIcon, Anchor, Button, Modal, Table, TextInput, Group, Stack, Text, Title } from "@mantine/core";
import { type JSX, useMemo, useState } from "react";
import { Link } from "react-router";
import type { CreateVolumeRequest, Volume } from "../../controlplane/environments/api/environment_service_pb";
import { useSessionInventory } from "../sessions/live";
import { useVolumeInventory } from "./live";
import { TopbarTitle } from "../shell/topbar";
import { displayableError } from "../transport/client";
import type { StreamStatus } from "../transport/stream_status";
import { IconX } from "../ui/icons";
import { LastSeen } from "../ui/last_seen";
import { Placeholder, SkeletonOf, SkeletonText } from "../ui/placeholder";
import { deleteVolume } from "./client";
import { formatBytes } from "./resources";

function volumeAvailable(v: Volume): boolean {
  return !v.environmentUid && !v.deleting && !!v.claimUid && ["Pending", "Bound"].includes(v.backingState);
}

// A lost or absent claim can still be retired. A replacement belongs to someone else.
// DeleteVolume may need an explicit retry after Kubernetes starts removing the claim.
function canDeleteVolume(v: Volume): boolean {
  if (!v.request?.uid || v.environmentUid || !v.claimUid) return false;
  return (
    ["Pending", "Bound", "Lost", "Missing"].includes(v.backingState) || (v.deleting && v.backingState === "Terminating")
  );
}

export function storageClass(volume?: Volume): string {
  return volume?.backing.case === "kubernetes" ? volume.backing.value.storageClass : "—";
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
  const selected = (id: string | null, purpose: string) =>
    id === null || available?.some((v) => v.request?.uid === id && v.request.purpose === purpose);
  let selectionError: string | null = null;
  if ((workspace || store) && !current)
    selectionError = "Waiting to verify selected volumes. You can switch to template defaults.";
  else if (!selected(workspace, "Workspace"))
    selectionError = "The selected workspace volume is unavailable. Choose another or use the template default.";
  else if (!selected(store, "HarnessStore"))
    selectionError = "The selected harness store is unavailable. Choose another or use the template default.";
  return { items: available, current, status, selectionError };
}

function Attachment({ volume: v }: { volume: Volume }): JSX.Element {
  if (v.deleting)
    return (
      <Text size="sm" c="red">
        Deleting
      </Text>
    );
  if (!v.environmentUid) return <>{volumeAvailable(v) ? "Available" : "Unattached"}</>;
  return v.environmentName ? (
    <Anchor size="sm" component={Link} to={"/sandboxes/" + encodeURIComponent(v.environmentName)}>
      {v.environmentName}
    </Anchor>
  ) : (
    <>Attached</>
  );
}

type References = ReadonlyMap<string, string[]> | null;

function deletable(v: Volume, references: References): boolean {
  return (
    canDeleteVolume(v) &&
    (v.request?.purpose !== "HarnessStore" || (references !== null && !references.has(v.request.uid)))
  );
}

function VolumeTableHead({ picking }: { picking: boolean }): JSX.Element {
  return (
    <Table.Thead>
      <Table.Tr>
        {picking ? <Table.Th>Choose</Table.Th> : <Table.Th>Purpose</Table.Th>}
        <Table.Th>Volume ID</Table.Th>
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
}: { items: Volume[]; stale?: boolean } & (
  | { onPick: (uid: string) => void; onDelete?: never; references?: never; referencesStatus?: never }
  | {
      onPick?: never;
      references: References;
      /** The stream `references` comes from, which a harness store's delete waits for. */
      referencesStatus: StreamStatus | null;
      onDelete: (requests: CreateVolumeRequest[]) => void;
    }
)): JSX.Element {
  const [query, setQuery] = useState("");
  const visible = items.filter((v) =>
    [
      v.request?.uid,
      storageClass(v),
      v.request?.layout,
      v.request?.purpose,
      v.environmentName,
      v.claimName,
      v.backingState,
    ].some((value) => value?.toLowerCase().includes(query.trim().toLowerCase()))
  );
  const unused = visible.flatMap((v) =>
    !v.deleting && v.request && ["Workspace", "HarnessStore"].includes(v.request.purpose) && deletable(v, references)
      ? [v.request]
      : []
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
                const r = v.request;
                if (!r) return null;
                const linked = references?.get(r.uid) ?? [];
                const needsSessions = r.purpose === "HarnessStore";
                return (
                  <Table.Tr key={r.uid}>
                    <Table.Td>
                      {onPick ? (
                        <Button
                          size="compact-xs"
                          variant="light"
                          aria-label={"Select " + r.uid}
                          disabled={stale}
                          onClick={() => onPick(r.uid)}
                        >
                          Select
                        </Button>
                      ) : r.purpose === "HarnessStore" ? (
                        "Harness store"
                      ) : (
                        r.purpose
                      )}
                    </Table.Td>
                    <Table.Td>
                      <details>
                        <summary style={{ cursor: "pointer", fontFamily: "monospace" }}>{r.uid.slice(0, 8)}</summary>
                        <Stack gap={2} w="12rem" style={{ overflowWrap: "anywhere" }}>
                          <Text size="xs">{r.uid}</Text>
                          {v.claimName && (
                            <Text size="xs">
                              Claim: {v.namespace}/{v.claimName}
                            </Text>
                          )}
                          {v.claimUid && <Text size="xs">Claim UID: {v.claimUid}</Text>}
                          {v.environmentUid && <Text size="xs">Sandbox UID: {v.environmentUid}</Text>}
                        </Stack>
                      </details>
                    </Table.Td>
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
                          >
                            Session {id.slice(0, 8)}
                          </Anchor>
                        ))}
                        {deletable(v, references) && (
                          <ActionIcon
                            variant="subtle"
                            color="red"
                            disabled={stale}
                            title={v.deleting ? "Retry deletion" : "Delete volume"}
                            aria-label={`${v.deleting ? "Retry deleting" : "Delete"} volume ${r.uid}`}
                            onClick={() => onDelete([r])}
                          >
                            <IconX aria-hidden="true" />
                          </ActionIcon>
                        )}
                      </Table.Td>
                    )}
                    <Table.Td ta="right" style={{ whiteSpace: "nowrap" }}>
                      {formatBytes(r.capacityBytes)}
                    </Table.Td>
                    {!onPick && (
                      <Table.Td>
                        <Attachment volume={v} />
                      </Table.Td>
                    )}
                    <Table.Td>{storageClass(v)}</Table.Td>
                    <Table.Td>{r.layout}</Table.Td>
                    <Table.Td>{v.backingState || "Unknown"}</Table.Td>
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
  purpose: "Workspace" | "HarnessStore";
  fresh: boolean;
  onCreate: () => void;
  onDefault: () => void;
  value: string | null;
  onChange: (uid: string | null) => void;
}): JSX.Element {
  const [open, setOpen] = useState(false);
  const label = purpose === "Workspace" ? "Workspace volume" : "Harness store";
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
          items={items.filter((v) => v.request?.purpose === purpose)}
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
  const [targets, setTargets] = useState<CreateVolumeRequest[]>([]);
  const [progress, setProgress] = useState<number | null>(null);
  const pending = progress !== null;
  const [failures, setFailures] = useState<string[]>([]);

  const eligible = new Set(items?.filter((v) => deletable(v, references)).map((v) => v.request?.uid));
  const canConfirm = current && targets.every((t) => eligible.has(t.uid));

  async function confirmDelete(): Promise<void> {
    setFailures([]);
    const errors: string[] = [];
    // Only submit the exact IDs shown in the dialog. Each delete rechecks
    // attachment and claim ownership; one refusal need not block the others.
    for (const [index, request] of targets.entries()) {
      setProgress(index + 1);
      try {
        await deleteVolume(request.uid);
      } catch (error) {
        errors.push(`Could not confirm deletion of volume ${request.uid}. ${displayableError(error)}`);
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
      <Text size="sm">These volumes survive sandbox deletion. Storage owned by a sandbox is not listed here.</Text>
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
                    {target.purpose === "HarnessStore" ? "Harness store" : target.purpose} ·{" "}
                    {formatBytes(target.capacityBytes)} ·{" "}
                    {storageClass(items?.find((item) => item.request?.uid === target.uid))} · {target.layout}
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
