import { useVolumeChoices, VolumePicker } from "./volumes";
import { ResourceWarningBadge, useResourceWarnings } from "./resources";
import { SandboxStatusTrigger } from "./status_tooltip";
import {
  type CreateEnvironmentRequest,
  CreateEnvironmentRequestSchema,
  type CreateVolumeRequest,
  CreateVolumeRequestSchema,
} from "../../controlplane/environments/api/environment_service_pb";
import { create as createProto } from "@bufbuild/protobuf";
import { DurationSchema } from "@bufbuild/protobuf/wkt";
import {
  ActionIcon,
  Button,
  Checkbox,
  Fieldset,
  Autocomplete,
  Group,
  Input,
  Menu,
  MultiSelect,
  Select,
  Skeleton,
  Stack,
  Table,
  TagsInput,
  Text,
  TextInput,
  Title,
} from "@mantine/core";
import { IconDotsVertical, IconTrash } from "../ui/icons";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Fragment, type JSX, useEffect, useState } from "react";
import { Link, useSearchParams } from "react-router";

import { displayableError } from "../transport/client";
import { getSandboxForm, listSandboxPresets } from "../app_config/client";
import { type NewSandboxDefaults, type SandboxPreset } from "../../app/public_config_pb";
import { IdleSuspendField, IdleSuspendInput } from "./idle_suspend";
import { ConfirmDelete, deletable, deleting, lifecycleKey, SuspendResume } from "./lifecycle";
import { sandboxInventoryFresh, useRequiredSandboxesLive } from "./live";
import { RuntimeAssignments } from "./runtime_assignments";
import { placeholderSandboxName, sandboxNameError } from "./sandbox_name";
import { podIp } from "./sandbox_status";
import { TopbarTitle } from "../shell/topbar";
import { WakeOnSendCheckbox } from "./wake_on_send";
import { useMutationProgress } from "../transport/query";
import { streamRegistry } from "../transport/stream_status";
import { ChangeFailure } from "../ui/change_failure";
import { LastSeen } from "../ui/last_seen";
import { Placeholder, SkeletonOf, SkeletonText } from "../ui/placeholder";
import { BindingExpiries } from "../identities/summary";
import { useIdentities, usePolicyResources } from "../policy/watch";
import {
  createEnvironment,
  createVolume,
  listStoragePools,
  type EnvironmentRef,
  launchEnvironment,
  listEnvironmentTemplates,
} from "./client";

// Creates have no item yet; these keys name them for other views of the change.
const SANDBOX_CREATE = ["sandbox", "create"];
const VOLUME_CREATE = ["volume", "create"];

type NewSandboxForm = {
  name: string;
  template: string;
  policy_sets: string[];
  inbox_tags: string[];
  wake_on_send: boolean;
  idle_suspend_after_seconds?: number | null;
};
const EMPTY_FORM: NewSandboxForm = {
  name: "",
  template: "",
  policy_sets: [],
  inbox_tags: [],
  wake_on_send: false,
};
/** The form fields the app's starting wake and idle suspension values fill; a preset leaves them alone. */
type DefaultFields = Pick<NewSandboxForm, "wake_on_send" | "idle_suspend_after_seconds">;
function defaultFields(defaults: NewSandboxDefaults): DefaultFields {
  return { wake_on_send: defaults.wakeOnSend, idle_suspend_after_seconds: idleSuspendAfterSeconds(defaults) };
}
/** The app's starting idle suspension, in whole seconds; null starts it at never. */
function idleSuspendAfterSeconds(defaults: NewSandboxDefaults): number | null {
  return defaults.idleSuspendAfter ? Number(defaults.idleSuspendAfter.seconds) : null;
}
// The picked preset, in the URL like the sandbox page's tab, so a launch form can be linked to.
const PRESET_PARAM = "preset";

export function SandboxList({ onOpen }: { onOpen: (name: string) => void }): JSX.Element {
  // The list is pushed, and each row's changes and the creates report at their own controls: this holds the form's
  // failed reads.
  const [error, setError] = useState<string | null>(null);
  const [form, setForm] = useState<NewSandboxForm>(EMPTY_FORM);
  const { identities, current: identitiesCurrent, status: identitiesStatus } = useIdentities();
  const [identityOverride, setIdentityOverride] = useState<{ name: string; uid?: string } | null>(null);
  const [defaults, setDefaults] = useState<DefaultFields>({
    wake_on_send: false,
    idle_suspend_after_seconds: null,
  });
  const [presets, setPresets] = useState<SandboxPreset[]>([]);
  const [selectedPreset, setSelectedPreset] = useState<string | null>(null);
  const [workspace, setWorkspace] = useState<string | null>(null);
  const [store, setStore] = useState<string | null>(null);
  const choices = useVolumeChoices(workspace, store);
  // Read once, when the page opens; null until that read ends.
  const [templates, setTemplates] = useState<string[] | null>(null);
  const [templatesSince] = useState(() => streamRegistry.now());
  // The PolicySets a new Sandbox may name; a preset pre-fills the pick and the operator edits it.
  const [policySets, setPolicySets] = useState<string[]>([]);
  // Keep the exact UID selected when opening the confirmation, even if its name is reused.
  const [confirmingDelete, setConfirmingDelete] = useState<{
    target: EnvironmentRef;
    identityName: string;
    identityUid?: string;
  } | null>(null);
  const live = useRequiredSandboxesLive();
  const fresh = sandboxInventoryFresh(live);
  const rows = live.snapshot ?? [];
  const resourceWarnings = useResourceWarnings();
  const [searchParams, setSearchParams] = useSearchParams();
  const requestedPreset = searchParams.get(PRESET_PARAM);
  const identityNames = (identities ?? []).flatMap((item) => (item.identity ? [item.identity.name] : []));
  // The suggested name is also the new Identity's name. An Identity can outlive its Sandbox.
  const takenNames = new Set([...rows.map((row) => row.name), ...identityNames]);
  const placeholderName = placeholderSandboxName(selectedPreset ?? "sandbox", takenNames);
  const sandboxName = form.name || placeholderName;
  const suggestedIdentity = identityNames.includes(sandboxName)
    ? placeholderSandboxName(sandboxName, takenNames)
    : sandboxName;
  const identityInput = identityOverride?.name ?? suggestedIdentity;
  const identityName = identityInput || suggestedIdentity;
  const currentIdentity = identities?.find((item) => item.identity?.name === identityName)?.identity;
  const selectedIdentityUid = identityOverride?.uid;
  const existing = !!currentIdentity || !!selectedIdentityUid;
  const identityChanged = existing && (!selectedIdentityUid || currentIdentity?.uid !== selectedIdentityUid);
  const nameError = sandboxNameError(sandboxName);

  const previewUid = identityChanged ? undefined : selectedIdentityUid;
  const policy = usePolicyResources(previewUid ? { case: "identityUid", value: previewUid } : undefined, previewUid);
  const shared = rows.filter((row) => previewUid && row.identityUid === previewUid).map((row) => row.name);

  function pickIdentity(name: string): void {
    const uid = identities?.find((item) => item.identity?.name === name)?.identity?.uid;
    setIdentityOverride({ name, uid });
  }

  /** Fill the Sandbox creation fields from a preset; session defaults remain app configuration. */
  function pickPreset(preset: SandboxPreset | null): void {
    setSelectedPreset(preset?.name ?? null);
    if (!preset) {
      setForm((current) => ({
        ...current,
        template: "",
        policy_sets: [],
        inbox_tags: [],
      }));
      return;
    }
    setForm((current) => ({
      ...current,
      template: preset.template,
      policy_sets: preset.policySets,
      inbox_tags: preset.inboxTags,
    }));
  }

  // The URL names a preset the form has not taken yet: once the catalog is here, take it.
  useEffect(() => {
    if (requestedPreset === null || requestedPreset === selectedPreset) return;
    const preset = presets.find((candidate) => candidate.name === requestedPreset);
    if (preset) pickPreset(preset);
  }, [requestedPreset, selectedPreset, presets]);

  useEffect(() => {
    void (async () => {
      try {
        const sandboxForm = await getSandboxForm();
        const fields = defaultFields(sandboxForm.newSandboxDefaults);
        setPolicySets(sandboxForm.policySets);
        setDefaults(fields);
        setForm((current) => ({ ...current, ...fields }));
      } catch (failure) {
        setError(displayableError(failure));
      }
      try {
        setPresets((await listSandboxPresets()).presets);
      } catch (failure) {
        setError(displayableError(failure));
      }
      try {
        setTemplates(await listEnvironmentTemplates());
      } catch (failure) {
        // The page's error says why there are none to choose.
        setTemplates([]);
        setError(displayableError(failure));
      }
    })();
  }, []);

  const launch = useMutation({
    mutationKey: SANDBOX_CREATE,
    meta: { label: "Create Sandbox" },
    mutationFn: ({
      request,
      launchIdentity,
    }: {
      request: CreateEnvironmentRequest;
      /** The Identity and policy sets to create first, or `null` to run as an existing Identity. */
      launchIdentity: { name: string; policySets: string[] } | null;
    }) =>
      launchIdentity === null
        ? createEnvironment(request)
        : launchEnvironment(request, launchIdentity.name, launchIdentity.policySets),
    onSuccess: (data) => {
      setIdentityOverride(null);
      setForm({ ...EMPTY_FORM, ...defaults });
      setSelectedPreset(null);
      const params = new URLSearchParams(searchParams);
      params.delete(PRESET_PARAM);
      setSearchParams(params, { replace: true });
      setWorkspace(null);
      setStore(null);
      onOpen(data.name);
    },
  });
  const launching = useMutationProgress(SANDBOX_CREATE);

  function create(): void {
    if (identityChanged || choices.selectionError) return;
    const request = createProto(CreateEnvironmentRequestSchema, {
      name: sandboxName,
      actingIdentityUid: selectedIdentityUid,
      template: form.template,
      workspaceVolumeUid: workspace ?? "",
      harnessStoreUid: store ?? "",
      inboxTags: form.inbox_tags,
      wakeOnSend: form.wake_on_send,
      idleSuspendAfter:
        form.idle_suspend_after_seconds == null
          ? undefined
          : createProto(DurationSchema, { seconds: BigInt(form.idle_suspend_after_seconds) }),
      preset: selectedPreset ?? undefined,
    });
    launch.mutate({
      request,
      launchIdentity: existing ? null : { name: identityName, policySets: form.policy_sets },
    });
  }

  return (
    <Stack>
      <TopbarTitle>
        <Title order={1} size="h4">
          Sandboxes
        </Title>
      </TopbarTitle>
      {confirmingDelete !== null && (
        <ConfirmDelete
          target={confirmingDelete.target}
          identityName={confirmingDelete.identityName}
          identityUid={confirmingDelete.identityUid}
          onCancel={() => setConfirmingDelete(null)}
          onDeleted={() => setConfirmingDelete(null)}
        />
      )}
      {error && <Text c="red">{error}</Text>}
      <Select
        clearable
        label="Launch preset"
        description="Fills the runtime template, policy sets, and inbox tags. Session defaults stay in app configuration."
        data={presets.map((preset) => ({ value: preset.name, label: preset.title }))}
        value={selectedPreset}
        onChange={(name) => {
          const preset = presets.find((candidate) => candidate.name === name) ?? null;
          pickPreset(preset);
          const params = new URLSearchParams(searchParams);
          if (preset) params.set(PRESET_PARAM, preset.name);
          else params.delete(PRESET_PARAM);
          setSearchParams(params, { replace: true });
        }}
        maw={420}
      />
      <Fieldset legend="Sandbox">
        <Stack>
          <Group align="flex-end">
            <TextInput
              label="Name"
              value={form.name}
              placeholder={placeholderName}
              error={form.name ? nameError : null}
              onChange={(e) => setForm({ ...form, name: e.currentTarget.value })}
              style={{ flex: "1 1 10rem" }}
            />
            <Select
              label="Runtime template"
              description="The Pod or VM shape this Sandbox runs on"
              searchable
              clearable
              data={templates ?? []}
              value={form.template || null}
              onChange={(template) => setForm({ ...form, template: template ?? "" })}
              placeholder="Choose a template"
              rightSection={
                templates === null ? (
                  <Placeholder waitingFor="Runtime templates" since={templatesSince} shape="dot" />
                ) : undefined
              }
              style={{ flex: "1 1 14rem" }}
            />
          </Group>
          <Storage
            choices={choices}
            workspace={workspace}
            store={store}
            setWorkspace={setWorkspace}
            setStore={setStore}
          />
          <TagsInput
            label="Inbox tags"
            description="Groups a send grant can name this sandbox by"
            value={form.inbox_tags ?? []}
            onChange={(tags) => setForm({ ...form, inbox_tags: tags })}
            maxLength={63}
            w="100%"
          />
          <Group align="flex-end" gap="sm">
            <Checkbox
              label="Wake on message"
              checked={form.wake_on_send ?? false}
              onChange={(event) => setForm({ ...form, wake_on_send: event.currentTarget.checked })}
            />
            <IdleSuspendField
              seconds={form.idle_suspend_after_seconds}
              onChange={(seconds) => setForm({ ...form, idle_suspend_after_seconds: seconds })}
            />
          </Group>
        </Stack>
      </Fieldset>
      <Fieldset legend="Identity">
        <Stack>
          <Autocomplete
            label="Identity name"
            data={identityNames}
            value={identityInput}
            placeholder={suggestedIdentity}
            onChange={pickIdentity}
            onOptionSubmit={pickIdentity}
            error={identityChanged ? "Choose the current Identity again." : undefined}
            rightSection={
              identities === null ? (
                <Placeholder waitingFor={identitiesStatus.name} since={identitiesStatus.connection.since} shape="dot" />
              ) : undefined
            }
            // Until the Identities say whether the name is taken, a blank line keeps the field from moving.
            description={
              identities === null
                ? "\u00a0"
                : existing
                  ? "Uses this existing identity and its current grants."
                  : `Creates a new identity: ${identityName}`
            }
          />
          {previewUid && policy.status && (
            <Stack gap={4}>
              <Text size="sm" fw={500}>
                Current bindings (read-only)
              </Text>
              {policy.resources ? (
                <LastSeen status={policy.status}>
                  <BindingExpiries bindings={policy.resources.bindings} sets={policy.resources.sets} />
                </LastSeen>
              ) : (
                <Placeholder
                  waitingFor={policy.status.name}
                  since={policy.status.connection.since}
                  shape="lines"
                  count={1}
                />
              )}
              {fresh && shared.length > 0 && <Text size="sm">Also used by: {shared.join(", ")}</Text>}
            </Stack>
          )}
          {identities !== null && !existing && (
            <MultiSelect
              label="Policy sets"
              description="Grants for the new identity"
              hidePickedOptions
              data={policySets}
              value={form.policy_sets ?? []}
              onChange={(picked) => setForm({ ...form, policy_sets: picked })}
              w="100%"
            />
          )}
        </Stack>
      </Fieldset>
      <Group>
        <Button
          ref={launching.shownBy}
          onClick={create}
          loading={launching.pending}
          disabled={
            !launching.pending &&
            (nameError !== null ||
              !form.template ||
              // A new sandbox names an Identity, so the list it was checked against must be current.
              !identitiesCurrent ||
              identityChanged ||
              choices.selectionError !== null ||
              (!form.name && live.snapshot === null))
          }
        >
          New sandbox
        </Button>
        <ChangeFailure error={launching.error} />
      </Group>
      {live.snapshot === null ? (
        <Table>
          <SandboxTableHead />
          <Placeholder
            waitingFor={live.stream.name}
            since={live.stream.connection.since}
            shape="table"
            columns={6}
            count={3}
            row={(width) => <SandboxRowSkeleton width={width} />}
          />
        </Table>
      ) : (
        <LastSeen status={live.stream}>
          <Table>
            <SandboxTableHead />
            <Table.Tbody>
              {rows.map((row) => {
                const ip = podIp(row);
                const node = `${row.kubernetesDiagnostics?.pod?.nodeName ?? "—"} ${ip ? `(${ip})` : ""}`;
                return (
                  <Fragment key={row.name}>
                    <Table.Tr>
                      <Table.Td style={{ width: "1%", whiteSpace: "nowrap" }}>
                        <Stack gap={4} align="flex-start">
                          <SandboxStatusTrigger sandbox={row} />
                          {resourceWarnings.get(row.uid)?.map(({ warning, stale }) => (
                            <ResourceWarningBadge key={warning.resourceId} warning={warning} stale={stale} scoped />
                          ))}
                        </Stack>
                      </Table.Td>
                      <Table.Td>
                        <Button variant="subtle" px="xs" onClick={() => onOpen(row.name)}>
                          {row.name}
                        </Button>
                        {/* On a phone the other columns fold under the name, leaving room for the actions. */}
                        <Stack gap="xs" hiddenFrom="sm">
                          <Text size="xs" c="dimmed">
                            {node}
                          </Text>
                          <WakeOnSendCheckbox
                            sandbox={row}
                            disabled={!fresh || deleting(row)}
                            label="Wake on message"
                          />
                          <Group gap="xs" wrap="nowrap">
                            <Text size="sm">Suspend when idle (min)</Text>
                            <IdleSuspendInput sandbox={row} disabled={!fresh || deleting(row)} />
                          </Group>
                        </Stack>
                      </Table.Td>
                      <Table.Td visibleFrom="sm">{node}</Table.Td>
                      <Table.Td visibleFrom="sm">
                        <WakeOnSendCheckbox sandbox={row} disabled={!fresh || deleting(row)} />
                      </Table.Td>
                      <Table.Td visibleFrom="sm">
                        <IdleSuspendInput sandbox={row} disabled={!fresh || deleting(row)} />
                      </Table.Td>
                      <Table.Td style={{ width: "1%", whiteSpace: "nowrap" }}>
                        <Group gap="xs" wrap="nowrap" justify="flex-end">
                          <SuspendResume stale={!fresh} sandbox={row} />
                          <Menu position="bottom-end">
                            <Menu.Target>
                              <ActionIcon variant="subtle" aria-label={`More actions for ${row.name}`}>
                                <IconDotsVertical />
                              </ActionIcon>
                            </Menu.Target>
                            <Menu.Dropdown>
                              <Menu.Item
                                color="red"
                                disabled={!fresh || !deletable(row)}
                                leftSection={<IconTrash />}
                                onClick={() =>
                                  setConfirmingDelete({
                                    target: { name: row.name, uid: row.uid },
                                    identityName: row.identityName ?? "",
                                    identityUid: row.identityUid,
                                  })
                                }
                              >
                                Delete
                              </Menu.Item>
                            </Menu.Dropdown>
                          </Menu>
                        </Group>
                      </Table.Td>
                    </Table.Tr>
                    <LifecycleFailureRow sandbox={row} />
                  </Fragment>
                );
              })}
            </Table.Tbody>
          </Table>
        </LastSeen>
      )}
      <RuntimeAssignments onOpen={onOpen} />
    </Stack>
  );
}

/** A Sandbox row's cells, with skeletons of its controls in place of them. */
function SandboxRowSkeleton({ width }: { width: string }): JSX.Element {
  const idle = (
    <SkeletonOf width="6rem">
      <Input />
    </SkeletonOf>
  );
  return (
    <>
      <Table.Td style={{ width: "1%", whiteSpace: "nowrap" }}>
        <Skeleton circle height="var(--agentplane-icon-size)" />
      </Table.Td>
      <Table.Td>
        <SkeletonOf text="sm" width={width}>
          <Button variant="subtle" px="xs" />
        </SkeletonOf>
        <Stack gap="xs" hiddenFrom="sm">
          <SkeletonText size="xs" width="50%" />
          <Group gap="xs" wrap="nowrap">
            <SkeletonOf>
              <Checkbox />
            </SkeletonOf>
            <SkeletonText width="7rem" />
          </Group>
          <Group gap="xs" wrap="nowrap">
            <SkeletonText width="9rem" />
            {idle}
          </Group>
        </Stack>
      </Table.Td>
      <Table.Td visibleFrom="sm">
        <SkeletonText width={width} />
      </Table.Td>
      <Table.Td visibleFrom="sm">
        <SkeletonOf>
          <Checkbox />
        </SkeletonOf>
      </Table.Td>
      <Table.Td visibleFrom="sm">{idle}</Table.Td>
      <Table.Td style={{ width: "1%", whiteSpace: "nowrap" }}>
        <Group gap="xs" wrap="nowrap" justify="flex-end">
          <SkeletonOf>
            <ActionIcon variant="light" />
          </SkeletonOf>
          <SkeletonOf>
            <ActionIcon variant="subtle" />
          </SkeletonOf>
        </Group>
      </Table.Td>
    </>
  );
}

function SandboxTableHead(): JSX.Element {
  return (
    <Table.Thead>
      <Table.Tr>
        <Table.Th>Status</Table.Th>
        <Table.Th>Name</Table.Th>
        <Table.Th visibleFrom="sm">Node</Table.Th>
        <Table.Th visibleFrom="sm">Wake on message</Table.Th>
        <Table.Th visibleFrom="sm">Suspend when idle (min)</Table.Th>
        <Table.Th />
      </Table.Tr>
    </Table.Thead>
  );
}

/** A row's suspend or resume failure, across the table under it, until the row's next one. */
function LifecycleFailureRow({ sandbox }: { sandbox: EnvironmentRef }): JSX.Element | null {
  const { error } = useMutationProgress(lifecycleKey(sandbox));
  if (error === null) return null;
  return (
    <Table.Tr>
      <Table.Td colSpan={6}>
        <ChangeFailure error={error} />
      </Table.Td>
    </Table.Tr>
  );
}

function Storage({
  choices,
  workspace,
  store,
  setWorkspace,
  setStore,
}: {
  choices: ReturnType<typeof useVolumeChoices>;
  workspace: string | null;
  store: string | null;
  setWorkspace: (id: string | null) => void;
  setStore: (id: string | null) => void;
}): JSX.Element {
  const { items, current, status, selectionError } = choices;
  const [purpose, setPurpose] = useState("Workspace");
  const [layout, setLayout] = useState("DirectoryTree");
  const [poolsSince, setPoolsSince] = useState<number | null>(null);
  const [poolUid, setPoolUid] = useState<string | null>(null);
  const pools = useQuery({ queryKey: ["storage-pools"], queryFn: listStoragePools, enabled: poolsSince !== null });
  const [size, setSize] = useState("10");
  // Kept after a failure, so a retry creates the same volume rather than a second one.
  const [uid, setUid] = useState("");
  const valid =
    /^[1-9][0-9]{0,9}$/.test(size) &&
    BigInt(size) < 1n << 33n &&
    pools.isSuccess &&
    pools.data.some((pool) => pool.uid === poolUid);
  const allocate = useMutation({
    mutationKey: VOLUME_CREATE,
    meta: { label: "Create volume" },
    mutationFn: (request: CreateVolumeRequest) => createVolume(request),
    onSuccess: () => setUid(""),
  });
  const allocating = useMutationProgress(VOLUME_CREATE);
  function create(): void {
    const id = uid || crypto.randomUUID();
    setUid(id);
    allocate.mutate(
      createProto(CreateVolumeRequestSchema, {
        uid: id,
        purpose,
        layout,
        poolUid: poolUid ?? "",
        capacityBytes: BigInt(size) << 30n,
      })
    );
  }
  return (
    <Stack gap="xs">
      {items === null ? (
        <Placeholder waitingFor={status.name} since={status.connection.since} shape="lines" count={2} />
      ) : (
        <LastSeen status={status}>
          <Stack gap="xs">
            <VolumePicker
              items={items}
              current={current}
              purpose="Workspace"
              value={workspace}
              onChange={setWorkspace}
            />
            <VolumePicker items={items} current={current} purpose="HarnessStore" value={store} onChange={setStore} />
          </Stack>
        </LastSeen>
      )}
      {selectionError && (
        <Text role="alert" c="red" size="sm">
          {selectionError}
        </Text>
      )}
      <Link to="/volumes" target="_blank" rel="noopener">
        View all volumes in a new tab
      </Link>
      <details onToggle={(event) => setPoolsSince(event.currentTarget.open ? streamRegistry.now() : null)}>
        <summary>Create a retained volume</summary>
        <Stack gap="xs">
          <Group align="end">
            <Select
              label="Purpose"
              allowDeselect={false}
              data={["Workspace", "HarnessStore"]}
              value={purpose}
              onChange={(v) => {
                if (v) setPurpose(v);
              }}
            />
            <Select
              label="Layout"
              allowDeselect={false}
              data={["DirectoryTree", "RawDiskImage", "BlockFilesystem"]}
              value={layout}
              onChange={(v) => {
                if (v) setLayout(v);
              }}
            />
            <Select
              label="Storage pool"
              data={pools.data?.map((pool) => ({ value: pool.uid, label: pool.name })) ?? []}
              value={poolUid}
              onChange={setPoolUid}
              disabled={!pools.isSuccess || !pools.data.length}
              placeholder="Choose a pool"
              rightSection={
                pools.isPending ? <Placeholder waitingFor="Storage pools" since={poolsSince} shape="dot" /> : undefined
              }
              error={
                pools.error
                  ? displayableError(pools.error)
                  : pools.data?.length === 0
                    ? "No storage pools configured"
                    : undefined
              }
            />
            <TextInput
              label="Capacity (GiB)"
              inputMode="numeric"
              value={size}
              onChange={(e) => setSize(e.currentTarget.value)}
            />
            <Button
              ref={allocating.shownBy}
              loading={allocating.pending}
              disabled={!allocating.pending && !valid}
              onClick={create}
            >
              {uid ? "Retry creation" : "Create volume"}
            </Button>
          </Group>
          <ChangeFailure error={allocating.error} />
          {uid && <Text size="sm">Retry UID: {uid}</Text>}
        </Stack>
      </details>
    </Stack>
  );
}
