import { Alert, Anchor, Button, Select, Stack, Text, Title } from "@mantine/core";
import { useMutation } from "@tanstack/react-query";
import { type JSX, useEffect, useMemo, useState } from "react";
import { ConnectError } from "@connectrpc/connect";

import { followConnect } from "../transport/connect";
import { environments } from "../transport/environments_client";
import { itemMutation, useMutationProgress } from "../transport/query";
import { useOptionalStreamStatus } from "../transport/stream_status";
import { useWatchValue, type ValueWatchHandlers } from "../transport/watch_value";
import { LastSeen } from "../ui/last_seen";
import { Placeholder } from "../ui/placeholder";
import type {
  EnvironmentDescriptor,
  WatchEnvironmentIdentityRecordResponse,
} from "../../controlplane/environments/api/environment_service_pb";
import type { Identity } from "../../proto/identity_pb";
import { displayableError } from "../transport/client";
import { useIdentities } from "../policy/watch";
import { type EnvironmentRef, setEnvironmentIdentity } from "./client";

// Allows clearing a legacy binding even when there is no UID to select for it.
const UNVERIFIED_BINDING = "unverified";

function apiMessage(reason: unknown): string {
  if (reason instanceof ConnectError && reason.rawMessage) return reason.rawMessage;
  return displayableError(reason);
}

/** The Environment's Identity, and its change while stopped once `current`: the descriptor shown may be one kept through a
 * reconnect. */
export function EnvironmentIdentity({
  environment,
  current,
}: {
  environment: EnvironmentDescriptor;
  current: boolean;
}): JSX.Element {
  // Each status update carries a new descriptor; the record watch follows the target, not the object.
  const { name: environmentName, uid } = environment;
  const target = useMemo<EnvironmentRef | undefined>(
    () => (environmentName && uid ? { name: environmentName, uid } : undefined),
    [environmentName, uid]
  );
  const boundUid = environment.identityName ? environment.identityUid || UNVERIFIED_BINDING : null;
  const [selection, setSelection] = useState<string | null>(boundUid);
  const [saveError, setSaveError] = useState<string | null>(null);
  const change = itemMutation("environment", uid, "identity", `Change identity of ${environmentName}`);
  const identityChange = useMutation({
    ...change,
    mutationFn: ({ target, identity }: { target: EnvironmentRef; identity: Pick<Identity, "name" | "uid"> | null }) =>
      setEnvironmentIdentity(target, identity),
    onError: (reason) => setSaveError(apiMessage(reason)),
  });
  const progress = useMutationProgress(change.mutationKey);
  const saving = progress.pending;
  const identities = useIdentities();
  const options = (identities.identities ?? []).flatMap(({ identity }) =>
    identity?.name && identity.uid ? [{ value: identity.uid, label: identity.name, disabled: false }] : []
  );
  if (boundUid && environment.identityName && !options.some((option) => option.value === boundUid)) {
    options.push({ value: boundUid, label: `${environment.identityName} (unavailable)`, disabled: true });
  }
  const selectedIdentity = identities.identities?.find((item) => item.identity?.uid === selection)?.identity;
  const changed = selection !== boundUid;
  const unavailable = selection !== null && !selectedIdentity?.name;
  const key = target ? `${target.name}/${target.uid}/${environment.observedState?.runtimeIncarnationUid ?? ""}` : "";
  const stopped = environment.observedState?.stopStage === "Stopped";

  useEffect(() => {
    setSelection(boundUid);
  }, [boundUid, uid]);

  function save(): void {
    if (!current || !target || !stopped || saving || !changed || unavailable || !identities.current) return;
    setSaveError(null);
    identityChange.mutate({ target, identity: selectedIdentity ?? null });
  }

  const follow = useMemo(
    () =>
      target
        ? (handlers: ValueWatchHandlers<WatchEnvironmentIdentityRecordResponse>) =>
            followConnect(
              (options) => environments.watchEnvironmentIdentityRecord({ environmentUid: target.uid }, options),
              {
                onOpen: handlers.onOpen,
                onConnection: handlers.onConnection,
                onFrame: handlers.onValue,
              }
            )
        : null,
    [target]
  );
  const { value: record, connection } = useWatchValue(follow, false, key);
  const recordStatus = useOptionalStreamStatus("Retained identity", target ? connection : null);

  return (
    <Stack gap="xs" component="section" aria-label="Environment identity">
      <Title order={3} size="h5">
        Identity
      </Title>
      <Text size="sm">
        Current:{" "}
        {environment.identityName ? (
          <Anchor href={`/#/identities/${encodeURIComponent(environment.identityName)}`}>
            {environment.identityName}
          </Anchor>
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
            disabled={!current || !identities.identities || saving}
          />
          {changed && unavailable && <Text role="status">Choose the current Identity again.</Text>}
          {changed && !unavailable && (
            <Alert color="yellow" role="status">
              The next identity can read anything earlier agents left in this workspace, including files written with
              greater privileges.
            </Alert>
          )}
          <Button
            ref={progress.shownBy}
            size="sm"
            style={{ alignSelf: "flex-start" }}
            disabled={!current || !target || !identities.current || !changed || unavailable}
            loading={saving}
            onClick={save}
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
      <Title order={4} size="h6">
        Retained identity record
      </Title>
      {recordStatus && !record && (
        <Placeholder waitingFor={recordStatus.name} since={recordStatus.connection.since} shape="lines" count={1} />
      )}
      {recordStatus && record && (
        <LastSeen status={recordStatus}>
          <Text size="sm" role="status">
            {record.identity?.name
              ? "Credential at last check: " + record.identity.name
              : "At last check, no retained credential named an Identity."}
          </Text>
        </LastSeen>
      )}
      <Text size="xs" c="dimmed">
        This check reads the current WorkloadCredential. Earlier records are revoked when the environment stops, so this
        is not a complete history.
      </Text>
    </Stack>
  );
}
