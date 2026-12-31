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
import { formatBytes } from "../ui/format_bytes";
import { LastSeen } from "../ui/last_seen";
import { Placeholder } from "../ui/placeholder";
import { VolumeLabel } from "../references/links";
import { createVolume, listStoragePools } from "./client";
import { SummarizedFields } from "./summarized_fields";
import { LAYOUTS, useVolumeChoices, VolumePicker } from "./volumes";
import { purposeName, volumeNoun } from "./volume_purpose";

const VOLUME_CREATE = ["volume", "create"];
const purposes = [VolumePurpose.WORKSPACE, VolumePurpose.HARNESS_STORE];
const GIB = 1n << 30n;
const MAX_BYTES = (1n << 63n) - 1n;

type Draft = { poolName: string; poolUid?: string; layout: VolumeLayout; size: string; unit: "GiB" | "bytes" };
/** Whether the launch reuses a retained Volume or creates one; each choice keeps its input while the other applies. */
type Slot = { reuse: boolean; existing: string | null; draft: Draft };

function volumeDraft(defaults?: VolumeDefaults): Draft {
  const bytes = defaults?.capacityBytes ?? 10n * GIB;
  const wholeGiB = bytes % GIB === 0n;
  return {
    poolName: defaults?.poolName ?? "",
    layout: VolumeLayout.DIRECTORY_TREE,
    size: String(wholeGiB ? bytes / GIB : bytes),
    unit: wholeGiB ? "GiB" : "bytes",
  };
}

function slot(defaults?: VolumeDefaults): Slot {
  return { reuse: false, existing: null, draft: volumeDraft(defaults) };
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

function resolve(value: Slot, purpose: VolumePurpose, layout: VolumeLayout, pools: StoragePool[] | undefined) {
  if (value.reuse) return value.existing ? { uid: value.existing, create: null } : null;
  const spec = allocation(purpose, { ...value.draft, layout }, pools);
  return spec && { uid: "", create: spec };
}

/** The Volumes a launch attaches: `workspaceLayout` is the one its backend mounts, and `identityUid` the existing
 * Identity it acts as, whose Volumes it may reuse; null for a new Identity. */
export function useLaunchStorage(
  workspaceLayout: VolumeLayout,
  identityUid: string | null
): {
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
  const choices = useVolumeChoices(
    workspace.reuse ? workspace.existing : null,
    store.reuse ? store.existing : null,
    workspaceLayout,
    identityUid
  );
  const pools = useQuery({ queryKey: ["storage-pools"], queryFn: listStoragePools });
  const available = pools.isSuccess ? pools.data : undefined;
  const w = resolve(workspace, VolumePurpose.WORKSPACE, workspaceLayout, available);
  const h = resolve(store, VolumePurpose.HARNESS_STORE, VolumeLayout.DIRECTORY_TREE, available);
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
        <SummarizedFields
          title="Volumes"
          summary={
            <>
              <SlotSummary purpose={VolumePurpose.WORKSPACE} value={workspace} pools={pools} />
              {" · "}
              <SlotSummary purpose={VolumePurpose.HARNESS_STORE} value={store} pools={pools} />
            </>
          }
        >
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
            <Link to="/volumes" target="_blank" rel="noopener">
              View all volumes in a new tab
            </Link>
            <details>
              <summary>Create volume</summary>
              <ManualCreate pools={pools} identityUid={identityUid} />
            </details>
          </Stack>
        </SummarizedFields>
        {choices.selectionError && (
          <Text role="alert" c="red" size="sm">
            {choices.selectionError}
          </Text>
        )}
      </Stack>
    ),
  };
}

type Pools = ReturnType<typeof useQuery<StoragePool[]>>;

/** Why a slot's pool cannot be used, as its pool field reports it. */
function poolError(draft: Draft, pools: Pools): string | undefined {
  if (pools.error) return displayableError(pools.error);
  if (pools.data?.length === 0) return "No storage pools configured";
  if (pools.isSuccess && !selectedPool(draft, pools.data) && (draft.poolName || draft.poolUid))
    return "Pool unavailable: " + (draft.poolName || draft.poolUid);
  return undefined;
}

/** What a slot attaches, or what it still needs before a launch. */
function SlotSummary({ purpose, value, pools }: { purpose: VolumePurpose; value: Slot; pools: Pools }): JSX.Element {
  const needs = (problem: string) => (
    <Text span inherit c="red">
      {purposeName(purpose)}: {problem}
    </Text>
  );
  if (value.reuse)
    return value.existing ? (
      <>
        Reuses <VolumeLabel uid={value.existing} />
      </>
    ) : (
      needs("Choose a volume to reuse")
    );
  const { draft } = value;
  const pool = selectedPool(draft, pools.data);
  const problem = poolError(draft, pools) ?? (pools.isSuccess && !pool ? "Choose a storage pool" : undefined);
  if (problem) return needs(problem);
  const bytes = capacity(draft);
  if (bytes === null) return needs("Enter a valid capacity");
  const poolName = pool?.name ?? draft.poolName;
  return (
    <>
      New {formatBytes(bytes)} {volumeNoun(purpose)}
      {poolName && " on " + poolName}
    </>
  );
}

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
            reuse={value.reuse}
            value={value.existing}
            onReuse={(reuse) => change({ ...value, reuse })}
            onChange={(existing) => change({ ...value, existing })}
          />
        </LastSeen>
      )}
      {!value.reuse && (
        <Group align="start" gap="xs">
          <VolumeFields draft={value.draft} pools={pools} change={(draft) => change({ ...value, draft })} />
        </Group>
      )}
    </Stack>
  );
}

function VolumeFields({
  draft,
  change,
  pools,
  chooseLayout = false,
}: {
  draft: Draft;
  change: (draft: Draft) => void;
  pools: Pools;
  chooseLayout?: boolean;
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
        error={poolError(draft, pools)}
      />
      {chooseLayout && (
        <Select
          label="Layout"
          flex="1 1 10rem"
          allowDeselect={false}
          data={LAYOUTS.map(({ name }) => name)}
          value={LAYOUTS.find((item) => item.layout === draft.layout)?.name ?? null}
          onChange={(name) => {
            const item = LAYOUTS.find((candidate) => candidate.name === name);
            if (item) change({ ...draft, layout: item.layout });
          }}
        />
      )}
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

/** Creates a Volume for the existing Identity `identityUid`, so the launch can attach it. */
function ManualCreate({ pools, identityUid }: { pools: Pools; identityUid: string | null }): JSX.Element {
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
          <VolumeFields draft={draft} change={change} pools={pools} chooseLayout />
        </Group>
        <Button
          ref={allocating.shownBy}
          loading={allocating.pending}
          disabled={!allocating.pending && !spec && !retry}
          onClick={() => {
            if (retry) allocate.mutate(retry);
            else if (spec)
              allocate.mutate(
                // CLEANUP(added 2026-12-31): A new Identity does not exist yet; this creates a Volume of no Identity, which
                //   attaches anywhere. Offer creation only for an existing Identity once `identity_uid` is required.
                create(CreateVolumeRequestSchema, { ...spec, uid: crypto.randomUUID(), identityUid: identityUid ?? "" })
              );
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
