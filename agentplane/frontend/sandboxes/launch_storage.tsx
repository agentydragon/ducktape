import { create } from "@bufbuild/protobuf";
import { Button, Group, Select, Stack, Text, TextInput } from "@mantine/core";
import { useMutation, useQuery } from "@tanstack/react-query";
import { type JSX, useCallback, useState } from "react";
import { Link } from "react-router";

import type { VolumeDefaults } from "../../app/public_config_pb";
import {
  type CreateVolumeRequest,
  CreateVolumeRequestSchema,
  type StoragePool,
} from "../../controlplane/environments/api/environment_service_pb";
import { displayableError } from "../transport/client";
import { useMutationProgress } from "../transport/query";
import { streamRegistry } from "../transport/stream_status";
import { ChangeFailure } from "../ui/change_failure";
import { LastSeen } from "../ui/last_seen";
import { Placeholder } from "../ui/placeholder";
import { createVolume, listStoragePools } from "./client";
import { useVolumeChoices, VolumePicker } from "./volumes";

const VOLUME_CREATE = ["volume", "create"];
const LAYOUTS = ["DirectoryTree", "RawDiskImage", "BlockFilesystem"];

type Draft = { poolName: string; poolUid?: string; layout: string; size: string };
type Slot = { existing: string | null; draft: Draft | null };

function slot(defaults?: VolumeDefaults): Slot {
  return {
    existing: null,
    draft: defaults
      ? { poolName: defaults.poolName, layout: defaults.layout, size: String(defaults.capacityGib) }
      : null,
  };
}

function selectedPool(draft: Draft, pools: StoragePool[] | undefined): StoragePool | undefined {
  return pools?.find((pool) => (draft.poolUid ? pool.uid === draft.poolUid : pool.name === draft.poolName));
}

function validSize(size: string): boolean {
  return /^[1-9][0-9]{0,9}$/.test(size) && BigInt(size) < 1n << 33n;
}

function allocation(purpose: string, draft: Draft, pools: StoragePool[] | undefined) {
  const pool = selectedPool(draft, pools);
  if (!pool || !validSize(draft.size)) return null;
  return { purpose, layout: draft.layout, poolUid: pool.uid, capacityBytes: BigInt(draft.size) << 30n };
}

function resolve(value: Slot, purpose: string, pools: StoragePool[] | undefined) {
  if (value.existing || !value.draft) return { uid: value.existing ?? "", create: null };
  const spec = allocation(purpose, value.draft, pools);
  return spec && { uid: "", create: spec };
}

export function useLaunchStorage(): {
  reset: (workspace?: VolumeDefaults, store?: VolumeDefaults) => void;
  selectionError: string | null;
  valid: boolean;
  prepare: () => { workspaceVolumeUid: string; harnessStoreUid: string; allocations: CreateVolumeRequest[] };
  fields: JSX.Element;
} {
  const [workspace, setWorkspace] = useState(slot);
  const [store, setStore] = useState(slot);
  const reset = useCallback((workspaceDefaults?: VolumeDefaults, storeDefaults?: VolumeDefaults) => {
    setWorkspace(slot(workspaceDefaults));
    setStore(slot(storeDefaults));
  }, []);
  const choices = useVolumeChoices(workspace.existing, store.existing);
  const [manual, setManual] = useState(false);
  const enabled = manual || !!workspace.draft || !!store.draft;
  const pools = useQuery({ queryKey: ["storage-pools"], queryFn: listStoragePools, enabled });
  const available = pools.isSuccess ? pools.data : undefined;
  const w = resolve(workspace, "Workspace", available);
  const h = resolve(store, "HarnessStore", available);
  return {
    reset,
    selectionError: choices.selectionError,
    valid: !!w && !!h && !choices.selectionError,
    prepare() {
      if (!w || !h || choices.selectionError) throw new Error("Invalid volume selection");
      const allocations: CreateVolumeRequest[] = [];
      function uid(resolved: NonNullable<ReturnType<typeof resolve>>) {
        if (!resolved.create) return resolved.uid;
        const request = create(CreateVolumeRequestSchema, { ...resolved.create, uid: crypto.randomUUID() });
        allocations.push(request);
        return request.uid;
      }
      return { workspaceVolumeUid: uid(w), harnessStoreUid: uid(h), allocations };
    },
    fields: (
      <Stack gap="xs">
        <SlotFields purpose="Workspace" value={workspace} change={setWorkspace} choices={choices} pools={pools} />
        <SlotFields purpose="HarnessStore" value={store} change={setStore} choices={choices} pools={pools} />
        {choices.selectionError && (
          <Text role="alert" c="red" size="sm">
            {choices.selectionError}
          </Text>
        )}
        <Link to="/volumes" target="_blank" rel="noopener">
          View all volumes in a new tab
        </Link>
        <details onToggle={(event) => setManual(event.currentTarget.open)}>
          <summary>Create a retained volume</summary>
          <ManualCreate pools={pools} />
        </details>
      </Stack>
    ),
  };
}

type Pools = ReturnType<typeof useQuery<StoragePool[]>>;

function SlotFields({
  purpose,
  value,
  change,
  choices,
  pools,
}: {
  purpose: "Workspace" | "HarnessStore";
  value: Slot;
  change: (value: Slot) => void;
  choices: ReturnType<typeof useVolumeChoices>;
  pools: Pools;
}): JSX.Element {
  const { items, current, status } = choices;
  const fresh = !value.existing && value.draft;
  const label = purpose === "Workspace" ? "Workspace volume" : "Harness store";
  return (
    <Stack gap={4} role="group" aria-label={label}>
      {items === null ? (
        <Placeholder waitingFor={status.name} since={status.connection.since} shape="lines" count={1} />
      ) : (
        <LastSeen status={status}>
          <VolumePicker
            items={items}
            current={current}
            purpose={purpose}
            value={value.existing}
            onChange={(existing) => change({ ...value, existing })}
            fresh={!!value.draft}
            onCreate={() => change({ existing: null, draft: { poolName: "", layout: "DirectoryTree", size: "10" } })}
            onDefault={() => change(slot())}
          />
        </LastSeen>
      )}
      {fresh && (
        <Group align="start" gap="xs">
          <VolumeFields
            draft={fresh}
            pools={pools}
            change={(draft) => change({ ...value, draft })}
            harness={purpose === "HarnessStore"}
          />
        </Group>
      )}
    </Stack>
  );
}

function VolumeFields({
  draft,
  change,
  pools,
  harness = false,
}: {
  draft: Draft;
  change: (draft: Draft) => void;
  pools: Pools;
  harness?: boolean;
}): JSX.Element {
  const [since] = useState(() => streamRegistry.now());
  const pool = selectedPool(draft, pools.data);
  return (
    <>
      <Select
        label="Storage pool"
        flex="1 1 10rem"
        data={pools.data?.map((item) => ({ value: item.uid, label: item.name })) ?? []}
        value={pool?.uid ?? null}
        onChange={(uid) => change({ ...draft, poolName: "", poolUid: uid ?? undefined })}
        disabled={!pools.isSuccess || !pools.data.length}
        placeholder="Choose a pool"
        rightSection={
          pools.isPending ? <Placeholder waitingFor="Storage pools" since={since} shape="dot" /> : undefined
        }
        error={
          pools.error
            ? displayableError(pools.error)
            : pools.data?.length === 0
              ? "No storage pools configured"
              : pools.isSuccess && !pool && (draft.poolName || draft.poolUid)
                ? "Pool unavailable: " + (draft.poolName || draft.poolUid)
                : undefined
        }
      />
      <Select
        label="Layout"
        flex="1 1 10rem"
        allowDeselect={false}
        disabled={harness}
        data={LAYOUTS}
        value={draft.layout}
        onChange={(layout) => {
          if (layout) change({ ...draft, layout });
        }}
      />
      <TextInput
        label="Capacity (GiB)"
        w="8rem"
        inputMode="numeric"
        value={draft.size}
        error={!validSize(draft.size) && "Enter 1–8589934591"}
        onChange={(e) => change({ ...draft, size: e.currentTarget.value })}
      />
    </>
  );
}

function ManualCreate({ pools }: { pools: Pools }): JSX.Element {
  const [purpose, setPurpose] = useState("Workspace");
  const [draft, change] = useState<Draft>({ poolName: "", layout: "DirectoryTree", size: "10" });
  const spec = allocation(purpose, draft, pools.isSuccess ? pools.data : undefined);
  const allocate = useMutation({
    mutationKey: VOLUME_CREATE,
    meta: { label: "Create volume" },
    mutationFn: (request: CreateVolumeRequest) => createVolume(request),
  });
  const allocating = useMutationProgress(VOLUME_CREATE);
  const retry = allocate.isError ? allocate.variables : null;
  return (
    <Stack gap="xs">
      <Group align="end">
        <Group align="end" flex="1 1 34rem" inert={!!retry || allocate.isPending}>
          <Select
            label="Purpose"
            allowDeselect={false}
            data={["Workspace", "HarnessStore"]}
            value={purpose}
            onChange={(v) => {
              if (v) setPurpose(v);
            }}
          />
          <VolumeFields draft={draft} change={change} pools={pools} />
        </Group>
        <Button
          ref={allocating.shownBy}
          loading={allocating.pending}
          disabled={!allocating.pending && !spec && !retry}
          onClick={() => {
            if (retry) allocate.mutate(retry);
            else if (spec) allocate.mutate(create(CreateVolumeRequestSchema, { ...spec, uid: crypto.randomUUID() }));
          }}
        >
          {retry ? "Retry creation" : "Create volume"}
        </Button>
      </Group>
      <ChangeFailure error={allocate.isError ? allocating.error : null} />
      {retry && (
        <Group>
          <Text size="sm">Retry UID: {retry.uid}</Text>
          <Button variant="default" onClick={() => allocate.reset()}>
            Start another volume
          </Button>
        </Group>
      )}
    </Stack>
  );
}
