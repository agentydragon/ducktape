import { ActionIcon, Anchor, Button, Modal, Table, TextInput, Group, Stack, Text, Title } from "@mantine/core";
import { type JSX, useEffect, useState } from "react";
import { Link } from "react-router";
import type { CreateVolumeRequest, Volume } from "../../../controlplane/environments/v1/environment_service_pb";
import { listIdentitySessions } from "../sessions/session_client";
import { TopbarTitle } from "../shell/topbar";
import { displayableError } from "../transport/client";
import { IconX } from "../ui/icons";
import { deleteVolume, listVolumes } from "./client";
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

export function useVolumes(): {
  items: Volume[];
  loading: boolean;
  listError: JSX.Element | null;
  refresh: () => void;
  remove: (uid: string) => void;
} {
  const [items, setItems] = useState<Volume[]>([]);
  const [revision, setRevision] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    let active = true;
    setLoading(true);
    setError(null);
    void listVolumes()
      .then((volumes) => {
        if (active) setItems(volumes);
      })
      .catch((failure) => {
        if (active) setError(displayableError(failure));
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [revision]);

  const refresh = () => setRevision((current) => current + 1);
  const listError =
    error === null ? null : (
      <Group gap="xs">
        <Text c="red" role="alert">
          Could not fetch volumes: {error}
        </Text>
        <Button variant="light" onClick={refresh}>
          Retry
        </Button>
      </Group>
    );
  const remove = (uid: string) => setItems((current) => current.filter((v) => v.request?.uid !== uid));
  return { items, loading, listError, refresh, remove };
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

function VolumeTable({
  items,
  onPick,
  onDelete,
  stale = false,
}: { items: Volume[]; stale?: boolean } & (
  | { onPick: (uid: string) => void; onDelete?: never }
  | { onPick?: never; onDelete: (requests: CreateVolumeRequest[]) => void }
)): JSX.Element {
  const [query, setQuery] = useState("");
  const [references, setReferences] = useState<Map<string, string[]> | null>(null);
  const [failure, setFailure] = useState<string | null>(null);
  // Session references cover all stores. Removing one row does not invalidate
  // the others; a fresh inventory read does.
  const needsReferences = !!onDelete && items.some((v) => v.request?.purpose === "HarnessStore");
  useEffect(() => {
    if (!needsReferences || stale) return;
    let active = true;
    setReferences(null);
    setFailure(null);
    void listIdentitySessions()
      .then((sessions) => {
        if (!active) return;
        const byStore = new Map<string, string[]>();
        for (const session of sessions) {
          const uid = session.status?.harnessStoreUid;
          if (uid) byStore.set(uid, [...(byStore.get(uid) ?? []), session.sessionId]);
        }
        setReferences(byStore);
      })
      .catch((error) => {
        if (active) setFailure(displayableError(error));
      });
    return () => {
      active = false;
    };
  }, [needsReferences, stale]);
  const visible = items.filter((v) =>
    [
      v.request?.uid,
      v.request?.storageClass,
      v.request?.layout,
      v.request?.purpose,
      v.environmentName,
      v.claimName,
      v.backingState,
    ].some((value) => value?.toLowerCase().includes(query.trim().toLowerCase()))
  );
  const deletable = (v: Volume) =>
    canDeleteVolume(v) &&
    (v.request?.purpose !== "HarnessStore" || (references !== null && !references.has(v.request.uid)));
  const unused = visible.flatMap((v) =>
    !v.deleting && v.request && ["Workspace", "HarnessStore"].includes(v.request.purpose) && deletable(v)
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
            disabled={stale || !unused.length || (needsReferences && !references && !failure)}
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
            <Table.Thead>
              <Table.Tr>
                {onPick ? <Table.Th>Choose</Table.Th> : <Table.Th>Purpose</Table.Th>}
                <Table.Th>Volume ID</Table.Th>
                {onDelete && <Table.Th>Actions</Table.Th>}
                <Table.Th ta="right">Capacity</Table.Th>
                {!onPick && <Table.Th>Attachment</Table.Th>}
                <Table.Th>Storage class</Table.Th>
                <Table.Th>Layout</Table.Th>
                <Table.Th>Claim state</Table.Th>
              </Table.Tr>
            </Table.Thead>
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
                        {needsSessions && !references && (
                          <Text size="xs">{failure ? "Session lookup failed: " + failure : "Checking Sessions…"}</Text>
                        )}
                        {linked.map((id) => (
                          <Anchor
                            key={id}
                            display="block"
                            size="xs"
                            component={Link}
                            to={"/threads/" + encodeURIComponent(id)}
                          >
                            Session {id.slice(0, 8)}
                          </Anchor>
                        ))}
                        {deletable(v) && (
                          <ActionIcon
                            variant="subtle"
                            color="red"
                            disabled={stale}
                            title={v.deleting ? "Retry deletion" : "Delete volume"}
                            aria-label={`${v.deleting ? "Retry deleting" : "Delete"} volume ${r.uid}`}
                            onClick={() => onDelete([r])}
                          >
                            <IconX size={16} aria-hidden="true" />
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
                    <Table.Td>{r.storageClass}</Table.Td>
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
  loading,
  failed,
  purpose,
  value,
  onChange,
}: {
  items: Volume[];
  loading: boolean;
  failed: boolean;
  purpose: "Workspace" | "HarnessStore";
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
          disabled={loading || failed}
          aria-label={"Choose " + label}
          aria-expanded={open}
          onClick={() => setOpen(!open)}
        >
          {open ? "Close" : loading ? "Loading volumes…" : value ? "Change" : "Choose"}
        </Button>
        <Text size="sm" style={{ overflowWrap: "anywhere" }}>
          {value ?? "Template default"}
        </Text>
        {value && (
          <Button variant="subtle" size="compact-xs" onClick={() => onChange(null)}>
            Use template default
          </Button>
        )}
      </Group>
      {open && !loading && !failed && (
        <VolumeTable
          items={items.filter((v) => v.request?.purpose === purpose && volumeAvailable(v))}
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
  const { items, loading, listError, refresh, remove } = useVolumes();
  const [targets, setTargets] = useState<CreateVolumeRequest[]>([]);
  const [progress, setProgress] = useState<number | null>(null);
  const pending = progress !== null;
  const [failures, setFailures] = useState<string[]>([]);

  async function confirmDelete(): Promise<void> {
    setFailures([]);
    const errors: string[] = [];
    // Only submit the exact IDs shown in the dialog. Each delete rechecks
    // attachment and claim ownership; one refusal need not block the others.
    for (const [index, request] of targets.entries()) {
      setProgress(index + 1);
      try {
        await deleteVolume(request.uid);
        remove(request.uid);
      } catch (error) {
        errors.push(`Could not confirm deletion of volume ${request.uid}. ${displayableError(error)}`);
      }
    }
    setProgress(null);
    setTargets([]);
    if (errors.length) {
      setFailures(errors);
      refresh();
    }
  }

  return (
    <Stack>
      <TopbarTitle>
        <Title order={1} size="h4">
          Volumes
        </Title>
      </TopbarTitle>
      <Group justify="space-between">
        <Text size="sm">These volumes survive sandbox deletion. Storage owned by a sandbox is not listed here.</Text>
        <Button size="compact-sm" variant="default" onClick={refresh} disabled={loading || pending}>
          Refresh
        </Button>
      </Group>
      {failures.map((failure) => (
        <Text key={failure} role="alert" c="red" style={{ overflowWrap: "anywhere" }}>
          {failure}
        </Text>
      ))}
      {listError}
      {loading && !items.length && <Text role="status">Loading volumes…</Text>}
      {items.length > 0 && (loading || listError) && (
        <Text size="sm" c="dimmed" role="status">
          {loading ? "Refreshing volumes…" : "Last seen volumes"}
        </Text>
      )}
      {(items.length > 0 || (!loading && !listError)) && (
        <VolumeTable items={items} onDelete={setTargets} stale={loading || !!listError} />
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
                    {formatBytes(target.capacityBytes)} · {target.storageClass} · {target.layout}
                  </Text>
                </Stack>
              ))}
            </Stack>
            {pending && targets.length > 1 && (
              <Text role="status">
                Deleting {progress} of {targets.length}…
              </Text>
            )}
            <Group justify="flex-end">
              <Button variant="default" disabled={pending} onClick={() => setTargets([])} data-autofocus>
                Cancel
              </Button>
              <Button color="red" loading={pending} onClick={() => void confirmDelete()}>
                {targets.length === 1 ? "Delete volume" : `Delete ${targets.length} volumes`}
              </Button>
            </Group>
          </Stack>
        </Modal>
      )}
    </Stack>
  );
}
