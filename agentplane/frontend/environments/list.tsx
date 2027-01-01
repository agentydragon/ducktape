import { type BackendDraft, backendDraft, BackendFields, specBackend, workspaceLayout } from "./backend";
import { useLaunchStorage } from "./launch_storage";
import { storageClass } from "./volumes";
import { purposeName } from "./volume_purpose";
import { ResourceWarningBadge, useResourceWarnings } from "./resources";
import { EnvironmentStatusTrigger } from "./status_tooltip";
import {
  type CreateEnvironmentRequest,
  CreateEnvironmentRequestSchema,
  type CreateVolumeRequest,
  type Volume,
} from "../../controlplane/environments/api/environment_service_pb";
import { create as createProto } from "@bufbuild/protobuf";
import { DurationSchema } from "@bufbuild/protobuf/wkt";
import {
  ActionIcon,
  Badge,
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
  Text,
  TextInput,
} from "@mantine/core";
import { IconDotsVertical, IconTrash } from "../ui/icons";
import { useMutation } from "@tanstack/react-query";
import { Fragment, type JSX, useCallback, useEffect, useState } from "react";
import { Link, useSearchParams } from "react-router";

import { displayableError } from "../transport/client";
import { getEnvironmentForm, listEnvironmentPresets } from "../app_config/client";
import { type NewEnvironmentDefaults, type EnvironmentPreset } from "../../app/public_config_pb";
import { IdleSuspendField, IdleSuspendInput } from "./idle_suspend";
import { ConfirmDelete, deletable, deleting, lifecycleKey, SuspendResume } from "./lifecycle";
import { environmentInventoryFresh, useRequiredEnvironmentsLive } from "./live";
import { RuntimeAssignments } from "./runtime_assignments";
import { placeholderEnvironmentName, environmentNameError } from "./environment_name";
import { podIp } from "./environment_status";
import { PageTitleBar, TopbarTitle } from "../shell/topbar";
import { WakeOnSendCheckbox } from "./wake_on_send";
import { useMutationProgress } from "../transport/query";
import { ChangeFailure } from "../ui/change_failure";
import { ContentRow } from "../ui/content_row/row";
import { LastSeen } from "../ui/last_seen";
import { Placeholder, SkeletonOf, SkeletonText } from "../ui/placeholder";
import { EffectivePolicySets } from "../policy/effective_sets";
import { useIdentities, usePolicyResources } from "../policy/watch";
import { EnvironmentLink, IdentityLink } from "../references/links";
import { createEnvironment, createVolume, type EnvironmentRef, launchEnvironment } from "./client";

// Creates have no item yet; this key names them for other views of the change.
const ENVIRONMENT_CREATE = ["environment", "create"];

// Snapshot the whole intent on click. Even suggested names may change as inventory updates.
type Launch = {
  request: CreateEnvironmentRequest;
  launchIdentity: { name: string; policySets: string[] } | null;
  allocations: CreateVolumeRequest[];
  confirmed: Volume[];
};

/** `identityUid` is the new Identity the interrupted launch created and kept. */
class LaunchFailure extends Error {
  constructor(
    readonly confirmed: Volume[],
    readonly identityUid: string | undefined,
    cause: unknown
  ) {
    super(displayableError(cause), { cause });
  }
}

/** A new Identity is created before the Volumes, which belong to it. */
async function runLaunch({ request, launchIdentity, allocations, confirmed }: Launch) {
  const created = [...confirmed];
  let kept: string | undefined;
  async function allocate(identityUid: string) {
    for (const allocation of allocations.slice(created.length)) {
      created.push(await createVolume({ ...allocation, identityUid }));
    }
  }
  try {
    if (launchIdentity === null) {
      await allocate(request.actingIdentityUid);
      return await createEnvironment(request);
    }
    const pending = allocations.length > created.length;
    return await launchEnvironment(
      request,
      launchIdentity.name,
      launchIdentity.policySets,
      pending
        ? async (identityUid) => {
            kept = identityUid;
            await allocate(identityUid);
          }
        : null
    );
  } catch (cause) {
    throw new LaunchFailure(created, kept, cause);
  }
}

/** Retry the interrupted launch as the new Identity it kept, if it created one. */
function retryOf(attempt: Launch, failure: LaunchFailure): Launch {
  const retry = { ...attempt, confirmed: failure.confirmed };
  if (failure.identityUid === undefined) return retry;
  return { ...retry, launchIdentity: null, request: { ...attempt.request, actingIdentityUid: failure.identityUid } };
}

type NewEnvironmentForm = {
  name: string;
  backend: BackendDraft;
  policy_sets: string[];
  wake_on_send: boolean;
  idle_suspend_after_seconds?: number | null;
};
const EMPTY_FORM: NewEnvironmentForm = {
  name: "",
  backend: backendDraft(),
  policy_sets: [],
  wake_on_send: false,
};
/** The form fields the app's starting wake and idle suspension values fill; a preset leaves them alone. */
type DefaultFields = Pick<NewEnvironmentForm, "wake_on_send" | "idle_suspend_after_seconds">;
function defaultFields(defaults: NewEnvironmentDefaults): DefaultFields {
  return { wake_on_send: defaults.wakeOnSend, idle_suspend_after_seconds: idleSuspendAfterSeconds(defaults) };
}
/** The app's starting idle suspension, in whole seconds; null starts it at never. */
function idleSuspendAfterSeconds(defaults: NewEnvironmentDefaults): number | null {
  return defaults.idleSuspendAfter ? Number(defaults.idleSuspendAfter.seconds) : null;
}
// The picked preset, in the URL like the environment page's tab, so a launch form can be linked to.
const PRESET_PARAM = "preset";

export function EnvironmentList({ onOpen }: { onOpen: (name: string) => void }): JSX.Element {
  // The list is pushed, and each row's changes and the creates report at their own controls: this holds the form's
  // failed reads.
  const [error, setError] = useState<string | null>(null);
  const [form, setForm] = useState<NewEnvironmentForm>(EMPTY_FORM);
  const { identities, current: identitiesCurrent, status: identitiesStatus } = useIdentities();
  const [identityOverride, setIdentityOverride] = useState<{ name: string; uid?: string } | null>(null);
  const [defaults, setDefaults] = useState<DefaultFields>({
    wake_on_send: false,
    idle_suspend_after_seconds: null,
  });
  const [presets, setPresets] = useState<EnvironmentPreset[]>([]);
  const [selectedPreset, setSelectedPreset] = useState<string | null>(null);
  // The PolicySets a new Environment may name; a preset pre-fills the pick and the operator edits it.
  const [policySets, setPolicySets] = useState<string[]>([]);
  // Keep the exact UID selected when opening the confirmation, even if its name is reused.
  const [confirmingDelete, setConfirmingDelete] = useState<{
    target: EnvironmentRef;
    identityUid?: string;
  } | null>(null);
  const live = useRequiredEnvironmentsLive();
  const fresh = environmentInventoryFresh(live);
  const rows = live.snapshot ?? [];
  const resourceWarnings = useResourceWarnings();
  const [searchParams, setSearchParams] = useSearchParams();
  const requestedPreset = searchParams.get(PRESET_PARAM);
  const identityNames = (identities ?? []).flatMap((item) => (item.identity ? [item.identity.name] : []));
  // The suggested name is also the new Identity's name. An Identity can outlive its Environment.
  const takenNames = new Set([...rows.map((row) => row.name), ...identityNames]);
  const placeholderName = placeholderEnvironmentName(selectedPreset ?? "environment", takenNames);
  const environmentName = form.name || placeholderName;
  const suggestedIdentity = identityNames.includes(environmentName)
    ? placeholderEnvironmentName(environmentName, takenNames)
    : environmentName;
  // A preset that names an Identity launches into whichever Identity has that name, until the operator picks another.
  const presetIdentityChoice = presets.find((candidate) => candidate.name === selectedPreset)?.identity;
  const presetIdentity =
    identityOverride === null && presetIdentityChoice?.case === "existingIdentity"
      ? presetIdentityChoice.value
      : undefined;
  const identityInput = identityOverride?.name ?? presetIdentity ?? suggestedIdentity;
  const identityName = identityInput || suggestedIdentity;
  const currentIdentity = identities?.find((item) => item.identity?.name === identityName)?.identity;
  const selectedIdentityUid =
    identityOverride?.uid ?? (presetIdentity === undefined ? undefined : currentIdentity?.uid);
  const existing = !!currentIdentity || !!selectedIdentityUid;
  // A new Identity has no Volumes yet.
  const storage = useLaunchStorage(workspaceLayout(form.backend), existing ? (selectedIdentityUid ?? null) : null);
  const { reset: resetStorage } = storage;
  const identityChanged = existing && (!selectedIdentityUid || currentIdentity?.uid !== selectedIdentityUid);
  // Never create a same-name Identity in place of the one the preset names.
  const presetIdentityMissing = presetIdentity !== undefined && identities !== null && !currentIdentity;
  const nameError = environmentNameError(environmentName);

  const previewUid = identityChanged ? undefined : selectedIdentityUid;
  const policy = usePolicyResources(previewUid ? { case: "identityUid", value: previewUid } : undefined, previewUid);
  const shared = rows.filter((row) => previewUid && row.identityUid === previewUid).map((row) => row.name);

  function pickIdentity(name: string): void {
    const uid = identities?.find((item) => item.identity?.name === name)?.identity?.uid;
    setIdentityOverride({ name, uid });
  }

  /** Fill the Environment creation fields from a preset; session defaults remain app configuration. */
  const pickPreset = useCallback(
    (preset: EnvironmentPreset | null) => {
      setSelectedPreset(preset?.name ?? null);
      if (preset?.identity.case === "existingIdentity") setIdentityOverride(null);
      resetStorage(preset?.workspace, preset?.harnessStore);
      setForm((current) => ({
        ...current,
        backend: backendDraft(preset?.backend),
        policy_sets: preset?.identity.case === "newIdentity" ? preset.identity.value.policySets : [],
      }));
    },
    [resetStorage]
  );

  // The URL names a preset the form has not taken yet: once the catalog is here, take it.
  useEffect(() => {
    if (requestedPreset === null || requestedPreset === selectedPreset) return;
    const preset = presets.find((candidate) => candidate.name === requestedPreset);
    if (preset) pickPreset(preset);
  }, [requestedPreset, selectedPreset, presets, pickPreset]);

  useEffect(() => {
    void (async () => {
      try {
        const environmentForm = await getEnvironmentForm();
        const fields = defaultFields(environmentForm.newEnvironmentDefaults);
        setPolicySets(environmentForm.policySets);
        setDefaults(fields);
        setForm((current) => ({ ...current, ...fields }));
      } catch (failure) {
        setError(displayableError(failure));
      }
      try {
        setPresets((await listEnvironmentPresets()).presets);
      } catch (failure) {
        setError(displayableError(failure));
      }
    })();
  }, []);

  const launch = useMutation({
    mutationKey: ENVIRONMENT_CREATE,
    meta: { label: "Create Environment" },
    mutationFn: runLaunch,
    onSuccess: (data) => {
      setIdentityOverride(null);
      setForm({ ...EMPTY_FORM, ...defaults });
      setSelectedPreset(null);
      const params = new URLSearchParams(searchParams);
      params.delete(PRESET_PARAM);
      setSearchParams(params, { replace: true });
      resetStorage();
      onOpen(data.name);
    },
  });
  const launching = useMutationProgress(ENVIRONMENT_CREATE);

  const attempt = launch.variables;
  const failure = launch.error instanceof LaunchFailure ? launch.error : null;
  const recovering = attempt && attempt.allocations.length > 0 && failure;
  const retryIdentityUid = failure?.identityUid ?? attempt?.request.actingIdentityUid;
  const retryIdentityChanged =
    retryIdentityUid && identitiesCurrent && !identities?.some((item) => item.identity?.uid === retryIdentityUid);
  const retryError = retryIdentityChanged
    ? "The selected Identity is unavailable. Edit launch to choose another."
    : storage.selectionError;

  const backend = specBackend(form.backend);

  function create(): void {
    if (identityChanged || presetIdentityMissing || !storage.valid || !backend) return;
    const { allocations, workspaceVolumeUid, harnessStoreUid } = storage.prepare();
    const request = createProto(CreateEnvironmentRequestSchema, {
      name: environmentName,
      actingIdentityUid: selectedIdentityUid,
      spec: {
        workspace: { source: { case: "volumeUid", value: workspaceVolumeUid } },
        harnessStoreUid,
        backend,
      },
      wakeOnSend: form.wake_on_send,
      idleSuspendAfter:
        form.idle_suspend_after_seconds == null
          ? undefined
          : createProto(DurationSchema, { seconds: BigInt(form.idle_suspend_after_seconds) }),
      preset: selectedPreset ?? undefined,
    });
    launch.mutate({
      request,
      allocations,
      confirmed: [],
      launchIdentity: existing ? null : { name: identityName, policySets: form.policy_sets },
    });
  }

  return (
    <Stack>
      <TopbarTitle>
        <PageTitleBar name="Environments" />
      </TopbarTitle>
      {confirmingDelete !== null && (
        <ConfirmDelete
          target={confirmingDelete.target}
          identityUid={confirmingDelete.identityUid}
          onCancel={() => setConfirmingDelete(null)}
          onDeleted={() => setConfirmingDelete(null)}
        />
      )}
      {error && <Text c="red">{error}</Text>}
      {recovering && attempt ? (
        <Fieldset legend={"Launch interrupted: " + attempt.request.name}>
          <Stack gap="xs">
            <ChangeFailure error={recovering.message} />
            <ChangeFailure error={retryError} />
            {retryIdentityUid && (
              <Text size="sm">
                Identity: <IdentityLink uid={retryIdentityUid} size="sm" />
              </Text>
            )}
            {attempt.allocations.map((request, index) => {
              const volume = recovering.confirmed[index];
              return (
                <Text key={request.uid} size="sm" style={{ overflowWrap: "anywhere" }}>
                  {purposeName(request.purpose)}: {request.uid} ·{" "}
                  {volume
                    ? "Created · " + storageClass(volume)
                    : index === recovering.confirmed.length
                      ? "Unconfirmed"
                      : "Not started"}
                </Text>
              );
            })}
            <Text size="sm">
              Retry keeps the original settings, Identity and volume IDs. Editing starts a new attempt
              {retryIdentityUid ? " as the same Identity" : ""} and leaves any allocated volumes in the{" "}
              <Link to="/volumes" target="_blank" rel="noopener">
                volume inventory
              </Link>
              .
            </Text>
            <Group>
              <Button
                ref={launching.shownBy}
                loading={launching.pending}
                disabled={!identitiesCurrent || !!retryError}
                onClick={() => launch.mutate(retryOf(attempt, recovering))}
              >
                Retry launch
              </Button>
              <Button
                variant="default"
                onClick={() => {
                  // The Volumes it created belong to the new Identity, so the edited launch acts as it too.
                  if (recovering.identityUid !== undefined && attempt.launchIdentity !== null)
                    setIdentityOverride({ name: attempt.launchIdentity.name, uid: recovering.identityUid });
                  launch.reset();
                }}
              >
                Edit launch
              </Button>
            </Group>
          </Stack>
        </Fieldset>
      ) : (
        <Stack inert={launching.pending}>
          <Select
            clearable
            label="Launch preset"
            description="Fills the Pod or VM, storage, and the Identity or its policy sets. Session defaults stay in app configuration."
            data={presets.map((preset) => preset.name)}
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
          <Fieldset legend="Environment">
            <Stack>
              <TextInput
                label="Name"
                value={form.name}
                placeholder={placeholderName}
                error={form.name ? nameError : null}
                onChange={(e) => setForm({ ...form, name: e.currentTarget.value })}
              />
              <BackendFields value={form.backend} onChange={(backend) => setForm({ ...form, backend })} />
              {storage.fields}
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
                error={
                  identityChanged
                    ? "Choose the current Identity again."
                    : presetIdentityMissing
                      ? `The preset's Identity ${presetIdentity} does not exist.`
                      : undefined
                }
                rightSection={
                  identities === null ? (
                    <Placeholder
                      waitingFor={identitiesStatus.name}
                      since={identitiesStatus.connection.since}
                      shape="dot"
                    />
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
                    Current policy sets (read-only)
                  </Text>
                  {policy.resources ? (
                    <LastSeen status={policy.status}>
                      <EffectivePolicySets
                        identityName={identityName}
                        bindings={policy.resources.bindings}
                        sets={policy.resources.sets}
                      />
                    </LastSeen>
                  ) : (
                    <Placeholder
                      waitingFor={policy.status.name}
                      since={policy.status.connection.since}
                      shape="items"
                      count={1}
                      item={() => (
                        <Group gap="xs">
                          {["6rem", "8rem", "5rem"].map((width) => (
                            <SkeletonOf key={width} width={width}>
                              <Badge />
                            </SkeletonOf>
                          ))}
                        </Group>
                      )}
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
                  !backend ||
                  // A new environment names an Identity, so the list it was checked against must be current.
                  !identitiesCurrent ||
                  identityChanged ||
                  presetIdentityMissing ||
                  !storage.valid ||
                  (!form.name && live.snapshot === null))
              }
            >
              New environment
            </Button>
            <ChangeFailure error={launch.isError ? launching.error : null} />
          </Group>
        </Stack>
      )}
      {live.snapshot === null ? (
        <Table>
          <EnvironmentTableHead />
          <Placeholder
            waitingFor={live.stream.name}
            since={live.stream.connection.since}
            shape="table"
            columns={4}
            count={3}
            row={(width) => <EnvironmentRowSkeleton width={width} />}
          />
        </Table>
      ) : (
        <LastSeen status={live.stream}>
          <Table>
            <EnvironmentTableHead />
            <Table.Tbody>
              {rows.map((row) => {
                const ip = podIp(row);
                const node = `${row.kubernetesDiagnostics?.pod?.nodeName ?? "—"} ${ip ? `(${ip})` : ""}`;
                return (
                  <Fragment key={row.name}>
                    <Table.Tr>
                      <Table.Td>
                        <ContentRow
                          leading={<EnvironmentStatusTrigger environment={row} />}
                          title={
                            <EnvironmentLink
                              uid={row.uid}
                              recordedName={row.name}
                              size="sm"
                              style={{ display: "block", lineHeight: "var(--mantine-line-height-sm)" }}
                            />
                          }
                          actions={
                            <Group gap="xs" wrap="nowrap" justify="flex-end">
                              <SuspendResume stale={!fresh} environment={row} />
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
                                        identityUid: row.identityUid,
                                      })
                                    }
                                  >
                                    Delete
                                  </Menu.Item>
                                </Menu.Dropdown>
                              </Menu>
                            </Group>
                          }
                        >
                          {!!resourceWarnings.get(row.uid)?.length && (
                            <Group gap={4}>
                              {resourceWarnings.get(row.uid)?.map(({ warning, stale }) => (
                                <ResourceWarningBadge key={warning.resourceId} warning={warning} stale={stale} scoped />
                              ))}
                            </Group>
                          )}
                          <Stack gap="xs" hiddenFrom="sm">
                            <Text size="xs" c="dimmed">
                              {node}
                            </Text>
                            <WakeOnSendCheckbox
                              environment={row}
                              disabled={!fresh || deleting(row)}
                              label="Wake on message"
                            />
                            <Group gap="xs" wrap="nowrap">
                              <Text size="sm">Suspend when idle (min)</Text>
                              <IdleSuspendInput environment={row} disabled={!fresh || deleting(row)} />
                            </Group>
                          </Stack>
                        </ContentRow>
                      </Table.Td>
                      <Table.Td visibleFrom="sm">{node}</Table.Td>
                      <Table.Td visibleFrom="sm">
                        <WakeOnSendCheckbox environment={row} disabled={!fresh || deleting(row)} />
                      </Table.Td>
                      <Table.Td visibleFrom="sm">
                        <IdleSuspendInput environment={row} disabled={!fresh || deleting(row)} />
                      </Table.Td>
                    </Table.Tr>
                    <LifecycleFailureRow environment={row} />
                  </Fragment>
                );
              })}
            </Table.Tbody>
          </Table>
        </LastSeen>
      )}
      <RuntimeAssignments />
    </Stack>
  );
}

/** An Environment row's cells, with skeletons of its controls in place of them. */
function EnvironmentRowSkeleton({ width }: { width: string }): JSX.Element {
  const idle = (
    <SkeletonOf width="6rem">
      <Input />
    </SkeletonOf>
  );
  return (
    <>
      <Table.Td>
        <ContentRow
          leading={<Skeleton circle height="var(--agentplane-icon-size)" />}
          title={<SkeletonText size="sm" width={width} />}
          actions={
            <Group gap="xs" wrap="nowrap" justify="flex-end">
              <SkeletonOf>
                <ActionIcon variant="light" />
              </SkeletonOf>
              <SkeletonOf>
                <ActionIcon variant="subtle" />
              </SkeletonOf>
            </Group>
          }
        >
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
        </ContentRow>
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
    </>
  );
}

function EnvironmentTableHead(): JSX.Element {
  return (
    <Table.Thead>
      <Table.Tr>
        <Table.Th>Name</Table.Th>
        <Table.Th visibleFrom="sm">Node</Table.Th>
        <Table.Th visibleFrom="sm">Wake on message</Table.Th>
        <Table.Th visibleFrom="sm">Suspend when idle (min)</Table.Th>
      </Table.Tr>
    </Table.Thead>
  );
}

/** A row's suspend or resume failure, across the table under it, until the row's next one. */
function LifecycleFailureRow({ environment }: { environment: EnvironmentRef }): JSX.Element | null {
  const { error } = useMutationProgress(lifecycleKey(environment));
  if (error === null) return null;
  return (
    <Table.Tr>
      <Table.Td colSpan={4}>
        <ChangeFailure error={error} />
      </Table.Td>
    </Table.Tr>
  );
}
