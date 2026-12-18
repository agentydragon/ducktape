import { ResourceWarningBadge, useResourceWarnings } from "./resources";
import { SandboxStatusTrigger } from "./status_tooltip";
import {
  CreateEnvironmentRequestSchema,
  CreateVolumeRequestSchema,
  type Volume,
} from "../../../environments/v1/environment_service_pb";
import { create as createProto, isFieldSet } from "@bufbuild/protobuf";
import { DurationSchema } from "@bufbuild/protobuf/wkt";
import {
  ActionIcon,
  Button,
  Checkbox,
  Fieldset,
  Autocomplete,
  Group,
  Menu,
  MultiSelect,
  Select,
  Stack,
  Table,
  TagsInput,
  Text,
  Textarea,
  TextInput,
  Title,
} from "@mantine/core";
import { IconDotsVertical } from "../ui/icons";
import { type JSX, useEffect, useState } from "react";
import { useSearchParams } from "react-router";

import { displayableError } from "../transport/client";
import { getSandboxForm, listSandboxPresets } from "../app_config/client";
import { NewSandboxDefaultsSchema, type NewSandboxDefaults, type SandboxPreset } from "../../public_config_pb";
import { IdleSuspendField, IdleSuspendInput } from "./idle_suspend";
import { ConfirmDelete, deletable, deleting, SuspendResume } from "./lifecycle";
import { sandboxInventoryFresh, useRequiredSandboxesLive } from "./live";
import { RuntimeAssignments } from "./runtime_assignments";
import { placeholderSandboxName, sandboxNameError } from "./sandbox_name";
import { podIp } from "./sandbox_status";
import { TopbarTitle } from "../shell/topbar";
import { WakeOnSendCheckbox } from "./wake_on_send";
import { Disclosure, DisclosureBody } from "../../../../util/frontend/disclosure";
import { useIdentities } from "../policy/watch";
import {
  createEnvironment,
  createVolume,
  type EnvironmentRef,
  listVolumes,
  launchEnvironment,
  listEnvironmentTemplates,
  resumeSandbox,
  suspendEnvironment,
} from "./client";

type NewSandboxForm = {
  name: string;
  template: string;
  policy_sets: string[];
  inbox_tags: string[];
  bootstrap: string;
  wake_on_send: boolean;
  idle_suspend_after_seconds?: number | null;
};
const EMPTY_FORM: NewSandboxForm = {
  name: "",
  template: "",
  policy_sets: [],
  inbox_tags: [],
  bootstrap: "",
  wake_on_send: false,
};
/** The form fields the app's starting wake and idle suspension values fill; a preset leaves them alone. */
type DefaultFields = Pick<NewSandboxForm, "wake_on_send" | "idle_suspend_after_seconds">;
function defaultFields(defaults: NewSandboxDefaults): DefaultFields {
  return { wake_on_send: defaults.wakeOnSend, idle_suspend_after_seconds: idleSuspendAfterSeconds(defaults) };
}
/** The app's starting idle suspension, in whole seconds; null starts it at never. */
function idleSuspendAfterSeconds(defaults: NewSandboxDefaults): number | null {
  if (defaults.idleSuspendAfter) return Number(defaults.idleSuspendAfter.seconds);
  // CLEANUP(added 2026-12-18): drop this fallback once the app stops serving idle_suspend_after_seconds.
  return isFieldSet(defaults, NewSandboxDefaultsSchema.field.idleSuspendAfterSeconds)
    ? defaults.idleSuspendAfterSeconds
    : null;
}
// The picked preset, in the URL like the sandbox page's tab, so a launch form can be linked to.
const PRESET_PARAM = "preset";

export function SandboxList({ onOpen }: { onOpen: (name: string) => void }): JSX.Element {
  // The list is pushed; an action's own failure is what this holds.
  const [error, setError] = useState<string | null>(null);
  const [form, setForm] = useState<NewSandboxForm>(EMPTY_FORM);
  const { identities, error: identityError } = useIdentities();
  const [identityOverride, setIdentityOverride] = useState<{ name: string; uid?: string } | null>(null);
  const [defaults, setDefaults] = useState<DefaultFields>({
    wake_on_send: false,
    idle_suspend_after_seconds: null,
  });
  const [presets, setPresets] = useState<SandboxPreset[]>([]);
  const [selectedPreset, setSelectedPreset] = useState<string | null>(null);
  const [workspace, setWorkspace] = useState<string | null>(null);
  const [store, setStore] = useState<string | null>(null);
  const [templates, setTemplates] = useState<string[]>([]);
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
        bootstrap: "",
      }));
      return;
    }
    setForm((current) => ({
      ...current,
      template: preset.template,
      policy_sets: preset.policySets,
      inbox_tags: preset.inboxTags,
      bootstrap: preset.bootstrap,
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
        setError(displayableError(failure));
      }
    })();
  }, []);

  // No refresh after an action: the change reaches the API server, and the watch behind the
  // stream brings the new row back on its own.
  async function act(target: EnvironmentRef, action: "suspend" | "resume"): Promise<void> {
    const failure = await (action === "resume" ? resumeSandbox(target) : suspendEnvironment(target)).then(
      () => null,
      (reason: unknown) => reason
    );
    setError(failure ? displayableError(failure) : null);
  }

  async function create(): Promise<void> {
    if (identityChanged) return;
    const request = createProto(CreateEnvironmentRequestSchema, {
      name: sandboxName,
      actingIdentityUid: selectedIdentityUid,
      template: form.template,
      workspaceVolumeUid: workspace ?? "",
      harnessStoreUid: store ?? "",
      inboxTags: form.inbox_tags,
      bootstrap: form.bootstrap,
      wakeOnSend: form.wake_on_send,
      idleSuspendAfter:
        form.idle_suspend_after_seconds == null
          ? undefined
          : createProto(DurationSchema, { seconds: BigInt(form.idle_suspend_after_seconds) }),
      preset: selectedPreset ?? undefined,
    });
    try {
      const data = existing
        ? await createEnvironment(request)
        : await launchEnvironment(request, identityName, form.policy_sets);
      setIdentityOverride(null);
      setForm({ ...EMPTY_FORM, ...defaults });
      setSelectedPreset(null);
      const params = new URLSearchParams(searchParams);
      params.delete(PRESET_PARAM);
      setSearchParams(params, { replace: true });
      setError(null);
      setWorkspace(null);
      setStore(null);
      onOpen(data.name);
    } catch (failure) {
      setError(displayableError(failure));
    }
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
        description="Fills the runtime template, policy sets, inbox tags, and bootstrap below; session defaults stay in app configuration"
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
              data={templates}
              value={form.template || null}
              onChange={(template) => setForm({ ...form, template: template ?? "" })}
              placeholder={templates.length > 0 ? "Choose a template" : "Loading templates…"}
              style={{ flex: "1 1 14rem" }}
            />
          </Group>
          <Storage workspace={workspace} store={store} setWorkspace={setWorkspace} setStore={setStore} />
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
          <Disclosure summary="Bootstrap script" keepMounted>
            <DisclosureBody>
              {" "}
              <Textarea
                aria-label="Bootstrap script"
                description="Runs once before this Sandbox's first session"
                autosize
                minRows={2}
                value={form.bootstrap}
                onChange={(event) => setForm({ ...form, bootstrap: event.currentTarget.value })}
              />
            </DisclosureBody>
          </Disclosure>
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
            error={identityError ?? (identityChanged ? "Choose the current Identity again." : undefined)}
            description={
              identities === null
                ? "Checking identities…"
                : existing
                  ? "Uses this existing identity and its current grants."
                  : `Creates a new identity: ${identityName}`
            }
          />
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
          onClick={() => void create()}
          disabled={
            nameError !== null ||
            !form.template ||
            identities === null ||
            identityError !== null ||
            identityChanged ||
            (!form.name && live.snapshot === null)
          }
        >
          New sandbox
        </Button>
      </Group>
      <Table>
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
        <Table.Tbody>
          {rows.map((row) => {
            const ip = podIp(row);
            const node = `${row.kubernetesDiagnostics?.pod?.nodeName ?? "—"} ${ip ? `(${ip})` : ""}`;
            return (
              <Table.Tr key={row.name}>
                <Table.Td style={{ width: "1%", whiteSpace: "nowrap" }}>
                  <Stack gap={4} align="flex-start">
                    <SandboxStatusTrigger stale={!fresh} sandbox={row} />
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
                      onError={setError}
                    />
                    <Group gap="xs" wrap="nowrap">
                      <Text size="sm">Suspend when idle (min)</Text>
                      <IdleSuspendInput sandbox={row} disabled={!fresh || deleting(row)} onError={setError} />
                    </Group>
                  </Stack>
                </Table.Td>
                <Table.Td visibleFrom="sm">{node}</Table.Td>
                <Table.Td visibleFrom="sm">
                  <WakeOnSendCheckbox sandbox={row} disabled={!fresh || deleting(row)} onError={setError} />
                </Table.Td>
                <Table.Td visibleFrom="sm">
                  <IdleSuspendInput sandbox={row} disabled={!fresh || deleting(row)} onError={setError} />
                </Table.Td>
                <Table.Td style={{ width: "1%", whiteSpace: "nowrap" }}>
                  <Group gap="xs" wrap="nowrap" justify="flex-end">
                    <SuspendResume stale={!fresh} sandbox={row} onAct={(action) => void act(row, action)} />
                    <Menu position="bottom-end">
                      <Menu.Target>
                        <ActionIcon variant="subtle" aria-label={`More actions for ${row.name}`}>
                          <IconDotsVertical size={16} />
                        </ActionIcon>
                      </Menu.Target>
                      <Menu.Dropdown>
                        <Menu.Item
                          color="red"
                          disabled={!fresh || !deletable(row)}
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
            );
          })}
        </Table.Tbody>
      </Table>
      {live.snapshot === null && <Text c="dimmed">Waiting for the first update…</Text>}
      <RuntimeAssignments onOpen={onOpen} />
    </Stack>
  );
}

function Storage({
  workspace,
  store,
  setWorkspace,
  setStore,
}: {
  workspace: string | null;
  store: string | null;
  setWorkspace: (id: string | null) => void;
  setStore: (id: string | null) => void;
}): JSX.Element {
  const [items, setItems] = useState<Volume[]>([]);
  const [purpose, setPurpose] = useState("Workspace");
  const [layout, setLayout] = useState("DirectoryTree");
  const [storageClass, setStorageClass] = useState("");
  const [size, setSize] = useState("10");
  const [uid, setUid] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const valid = /^[1-9][0-9]{0,9}$/.test(size) && BigInt(size) < 1n << 33n && storageClass.trim() !== "";
  async function refresh(allocate: boolean): Promise<void> {
    setBusy(true);
    setError(null);
    try {
      if (allocate) {
        const id = uid || crypto.randomUUID();
        setUid(id);
        await createVolume(
          createProto(CreateVolumeRequestSchema, {
            uid: id,
            purpose,
            layout,
            storageClass: storageClass.trim(),
            capacityBytes: BigInt(size) << 30n,
          })
        );
        setUid("");
      }
      setItems(await listVolumes());
    } catch (e) {
      setError(displayableError(e));
    } finally {
      setBusy(false);
    }
  }
  function choices(slot: string) {
    return items.flatMap((v) =>
      v.request?.purpose === slot &&
      !v.environmentUid &&
      !v.deleting &&
      v.claimUid &&
      ["Pending", "Bound"].includes(v.backingState)
        ? [{ value: v.request.uid, label: [v.request.storageClass, v.request.layout, v.request.uid].join(" · ") }]
        : []
    );
  }
  return (
    <Stack gap="xs">
      <Group align="end">
        <Select
          label="Workspace volume"
          searchable
          clearable
          placeholder="Template default"
          data={choices("Workspace")}
          value={workspace}
          onChange={setWorkspace}
          style={{ flex: "1 1 14rem" }}
        />
        <Select
          label="Harness store"
          searchable
          clearable
          placeholder="Template default"
          data={choices("HarnessStore")}
          value={store}
          onChange={setStore}
          style={{ flex: "1 1 14rem" }}
        />
        <Button variant="light" loading={busy} onClick={() => void refresh(false)}>
          Load volumes
        </Button>
      </Group>
      {error && <Text c="red">{error}</Text>}
      <details>
        <summary>Inspect or create retained volumes</summary>
        <Stack gap="xs">
          {items.map((v) => (
            <Text key={v.request?.uid} size="sm" style={{ overflowWrap: "anywhere" }}>
              {v.request?.purpose} · {v.request?.uid} · {v.request?.storageClass} ·{" "}
              {v.request?.capacityBytes.toString()} bytes · {v.request?.layout} · {v.backingState} ·{" "}
              {v.deleting
                ? "Deleting"
                : v.environmentUid
                  ? v.environmentName + " (" + v.environmentUid + ")"
                  : "Unattached"}{" "}
              · {v.claimName} {v.claimUid}
            </Text>
          ))}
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
            <TextInput
              label="Storage class"
              value={storageClass}
              onChange={(e) => setStorageClass(e.currentTarget.value)}
            />
            <TextInput
              label="Capacity (GiB)"
              inputMode="numeric"
              value={size}
              onChange={(e) => setSize(e.currentTarget.value)}
            />
            <Button disabled={!valid || busy} onClick={() => void refresh(true)}>
              {uid ? "Retry creation" : "Create volume"}
            </Button>
          </Group>
          {uid && <Text size="sm">Retry UID: {uid}</Text>}
        </Stack>
      </details>
    </Stack>
  );
}
