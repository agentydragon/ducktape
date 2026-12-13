import { Alert, Anchor, Button, Group, Select, Stack, Text, Title } from "@mantine/core";
import { create } from "@bufbuild/protobuf";
import { type JSX, useEffect, useMemo, useState } from "react";

import type { EnvironmentDescriptor } from "../../../environments/v1/environment_service_pb";
import { EnvironmentTargetSchema } from "../../../proto/identity_pb";
import { displayableError, HttpError } from "../transport/client";
import { useIdentities } from "../policy/watch";
import { getEnvironmentIdentityRecord, setEnvironmentIdentity } from "./client";

// Allows clearing a legacy binding even when there is no UID to select for it.
const UNVERIFIED_BINDING = "unverified";

function apiMessage(reason: unknown): string {
  if (
    reason instanceof HttpError &&
    typeof reason.body === "object" &&
    reason.body !== null &&
    "message" in reason.body &&
    typeof reason.body.message === "string"
  ) {
    return reason.body.message;
  }
  return displayableError(reason);
}

export function EnvironmentIdentity({ sandbox }: { sandbox: EnvironmentDescriptor }): JSX.Element {
  // Each status update carries a new descriptor; the record read follows the target, not the object.
  const { namespace, name: sandboxName, uid } = sandbox.target ?? {};
  const target = useMemo(
    () =>
      namespace && sandboxName && uid
        ? create(EnvironmentTargetSchema, { namespace, name: sandboxName, uid })
        : undefined,
    [namespace, sandboxName, uid]
  );
  const [record, setRecord] = useState<{ target: string; name: string | null } | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [refresh, setRefresh] = useState(0);
  const boundUid = sandbox.identityName ? sandbox.identityUid || UNVERIFIED_BINDING : null;
  const [selection, setSelection] = useState<string | null>(boundUid);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(null);
  const identities = useIdentities();
  const options = (identities.identities ?? []).flatMap(({ identity }) =>
    identity?.name && identity.uid ? [{ value: identity.uid, label: identity.name, disabled: false }] : []
  );
  if (boundUid && sandbox.identityName && !options.some((option) => option.value === boundUid)) {
    options.push({ value: boundUid, label: `${sandbox.identityName} (unavailable)`, disabled: true });
  }
  const selectedIdentity = identities.identities?.find((item) => item.identity?.uid === selection)?.identity;
  const changed = selection !== boundUid;
  const unavailable = selection !== null && !selectedIdentity?.name;
  const key = target
    ? `${target.namespace}/${target.name}/${target.uid}/${sandbox.observedState?.runtimeIncarnationUid ?? ""}`
    : "";
  const stopped = sandbox.observedState?.stopStage === "Stopped";

  useEffect(() => {
    setSelection(boundUid);
  }, [boundUid, uid]);

  async function save(): Promise<void> {
    if (!target || !stopped || saving || !changed || unavailable || identities.error) return;
    setSaving(true);
    setSaveError(null);
    try {
      await setEnvironmentIdentity(target, selectedIdentity ?? null);
    } catch (reason: unknown) {
      setSaveError(apiMessage(reason));
    } finally {
      setSaving(false);
    }
  }

  useEffect(() => {
    if (!target) return;
    let active = true;
    void getEnvironmentIdentityRecord(target).then(
      (name) => {
        if (active) {
          setRecord({ target: key, name });
          setError(null);
        }
      },
      (reason: unknown) => {
        if (active) setError(displayableError(reason));
      }
    );
    return () => {
      active = false;
    };
  }, [key, refresh, target]);

  return (
    <Stack gap="xs" component="section" aria-label="Environment identity">
      <Title order={3} size="h5">
        Identity
      </Title>
      <Text size="sm">
        Current:{" "}
        {sandbox.identityName ? (
          <Anchor href={`/#/identities/${encodeURIComponent(sandbox.identityName)}`}>{sandbox.identityName}</Anchor>
        ) : (
          "none"
        )}
      </Text>
      {stopped && (
        <Stack gap="xs">
          <Select
            label="Identity for next start"
            description="Choose none to clear the identity."
            data={options}
            value={selection}
            onChange={setSelection}
            clearable
            clearButtonProps={{ "aria-label": "Clear Identity selection" }}
            searchable
            disabled={!identities.identities || saving}
          />
          {identities.error && (
            <Alert color="red" role="alert">
              Could not load identities: {identities.error}
            </Alert>
          )}
          {changed && unavailable && <Text role="status">Choose the current Identity again.</Text>}
          {changed && !unavailable && (
            <Alert color="yellow" role="status">
              The next identity can read anything earlier agents left in this workspace, including files written with
              greater privileges.
            </Alert>
          )}
          <Button
            size="sm"
            style={{ alignSelf: "flex-start" }}
            disabled={!target || !identities.identities || !!identities.error || !changed || unavailable}
            loading={saving}
            onClick={() => void save()}
          >
            Change identity
          </Button>
        </Stack>
      )}
      {saveError && (
        <Alert color="red" role="alert">
          {saveError}
        </Alert>
      )}
      <Group justify="space-between">
        <Title order={4} size="h6">
          Retained identity record
        </Title>
        <Button size="xs" variant="subtle" onClick={() => setRefresh((value) => value + 1)}>
          Refresh record
        </Button>
      </Group>
      {error ? (
        <Alert color="red" role="alert">
          Current credential record unavailable: {error}
        </Alert>
      ) : record?.target !== key ? (
        <Text size="sm" role="status">
          Loading current credential record…
        </Text>
      ) : record.name ? (
        <Text size="sm">Credential at last check: {record.name}</Text>
      ) : (
        <Text size="sm">At last check, no retained credential named an Identity.</Text>
      )}
      <Text size="xs" c="dimmed">
        This check reads the current WorkloadCredential. Earlier records are revoked when the environment stops, so this
        is not a complete history. Refresh to see a later credential.
      </Text>
    </Stack>
  );
}
