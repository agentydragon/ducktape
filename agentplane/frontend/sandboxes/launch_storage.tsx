import { create } from "@bufbuild/protobuf";
import { Button, Group, Select, Stack, Text, TextInput } from "@mantine/core";
import { useMutation, useQuery } from "@tanstack/react-query";
import { type JSX, useCallback, useState } from "react";
import { Link } from "react-router";

import { VolumeLayout, VolumePurpose } from "../../proto/volume_pb";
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
import { LAYOUTS, purposeName, useVolumeChoices, VolumePicker } from "./volumes";

const VOLUME_CREATE = ["volume", "create"];
const purposes = [VolumePurpose.WORKSPACE, VolumePurpose.HARNESS_STORE];
const GIB = 1n << 30n;
const MAX_BYTES = (1n << 63n) - 1n;

type Draft = { poolName: string; poolUid?: string; layout: VolumeLayout; size: string; unit: "GiB" | "bytes" };
type Slot = { existing: string | null; draft: Draft | null; required: boolean };

function volumeDraft(defaults?: VolumeDefaults): Draft {
  const bytes = defaults?.capacityBytes ?? 10n * GIB;
  const wholeGiB = bytes % GIB === 0n;
  return {
    poolName: defaults?.poolName ?? "",
    layout: defaults?.layout ?? VolumeLayout.DIRECTORY_TREE,
    size: String(wholeGiB ? bytes / GIB : bytes),
    unit: wholeGiB ? "GiB" : "bytes",
  };
}

function slot(defaults?: VolumeDefaults): Slot {
  return { existing: null, draft: defaults ? volumeDraft(defaults) : null, required: !!defaults };
}

function selectedPool(draft: Draft, pools: StoragePool[] | undefined): StoragePool | undefined {
  return pools?.find((pool) => (draft.poolUid ? pool.uid === draft.poolUid : pool.name === draft.poolName));
}

function capacity({ size, unit }: Draft): bigint | null {
  if (!/^[1-9][0-9]{0,18}$/.test(size)) return null;
  const bytes = BigInt(size) * (unit === "GiB" ? GIB : 1n);
  return bytes <= MAX_BYTES ? bytes : null;
}

function allocation(purpose: VolumePurpose, draft: Draft, pools: StoragePool[] | undefined) {
  const pool = selectedPool(draft, pools);
  const { layout } = draft;
  const capacityBytes = capacity(draft);
  if (!pool?.uid || !LAYOUTS.some((item) => item.layout === layout) || capacityBytes === null) return null;
  return { purpose, layout, poolUid: pool.uid, capacityBytes };
}

function resolve(value: Slot, purpose: VolumePurpose, pools: StoragePool[] | undefined) {
  if (value.existing) return { uid: value.existing, create: null };
  if (!value.draft) return value.required ? null : { uid: "", create: null };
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
  const w = resolve(workspace, VolumePurpose.WORKSPACE, available);
  const h = resolve(store, VolumePurpose.HARNESS_STORE, available);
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
        <SlotFields
          purpose={VolumePurpose.WORKSPACE}
          value={workspace}
          change={setWorkspace}
          choices={choices}
          pools={pools}
        />
        <SlotFields
          purpose={VolumePurpose.HARNESS_STORE}
          value={store}
          change={setStore}
          choices={choices}
          pools={pools}
        />
        {choices.selectionError && (
          <Text role="alert" c="red" size="sm">
            {choices.selectionError}
          </Text>
        )}
        <Link to="/volumes" target="_blank" rel="noopener">
          View all volumes in a new tab
        </Link>
        <details onToggle={(event) => setManual(event.currentTarget.open)}>
          <summary>Create volume</summary>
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
  purpose: VolumePurpose;
  value: Slot;
  change: (value: Slot) => void;
  choices: ReturnType<typeof useVolumeChoices>;
  pools: Pools;
}): JSX.Element {
  const { items, current, status } = choices;
  const fresh = !value.existing && value.draft;
  const label = purpose === VolumePurpose.WORKSPACE ? "Workspace volume" : "Harness store";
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
            onCreate={() => change({ ...value, existing: null, draft: volumeDraft() })}
            onDefault={value.required ? undefined : () => change(slot())}
          />
        </LastSeen>
      )}
      {fresh && (
        <Group align="start" gap="xs">
          <VolumeFields
            draft={fresh}
            pools={pools}
            change={(draft) => change({ ...value, draft })}
            harness={purpose === VolumePurpose.HARNESS_STORE}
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
        data={LAYOUTS.map(({ name }) => name)}
        value={LAYOUTS.find((item) => item.layout === draft.layout)?.name ?? null}
        onChange={(name) => {
          const item = LAYOUTS.find((candidate) => candidate.name === name);
          if (item) change({ ...draft, layout: item.layout });
        }}
      />
      <TextInput
        label={`Capacity (${draft.unit})`}
        w={draft.unit === "GiB" ? "8rem" : "14rem"}
        inputMode="numeric"
        value={draft.size}
        error={capacity(draft) === null && `Enter 1–${draft.unit === "GiB" ? MAX_BYTES / GIB : MAX_BYTES}`}
        onChange={(e) => change({ ...draft, size: e.currentTarget.value })}
      />
    </>
  );
}

function ManualCreate({ pools }: { pools: Pools }): JSX.Element {
  const [purpose, setPurpose] = useState(VolumePurpose.WORKSPACE);
  const [draft, change] = useState<Draft>(volumeDraft);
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
            data={purposes.map(purposeName)}
            value={purposeName(purpose)}
            onChange={(v) => {
              const selected = purposes.find((p) => purposeName(p) === v);
              if (selected !== undefined) setPurpose(selected);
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
