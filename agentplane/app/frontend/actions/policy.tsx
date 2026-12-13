import { fromJson, type JsonValue } from "@bufbuild/protobuf";
import { Alert, Box, Stack, Table, Text, Title } from "@mantine/core";
import { type JSX, useMemo } from "react";

import {
  GetActionPolicyResponseSchema,
  type CallerActionPolicy,
  type EffectivePolicy,
} from "../../../action_service/api/contracts/action_service_pb";
import { CodeBlock } from "../../../../util/frontend/code_block";
import { useWatchValue, type ValueWatchHandlers } from "../transport/watch_value";
import { useOptionalStreamStatus } from "../transport/stream_status";
import { followWatch } from "../transport/watch_stream";

/** The Action Service's own auto-approval policy, in evaluation order. */
export function ActionPolicySection({
  policy,
  error = null,
}: {
  policy: CallerActionPolicy | null;
  error?: string | null;
}): JSX.Element {
  if (error)
    return (
      <Alert color="red" role="alert" title="The Action Service could not be asked">
        {error}
      </Alert>
    );
  if (!policy) return <></>;
  const kind = policy.identity ? "Identity" : "ServiceAccount";
  return (
    <Stack gap="md">
      {!policy.synced && (
        <Alert color="orange" role="alert" title="The Action Service's watch has not synced">
          Auto-approval is unavailable until the watch syncs.
        </Alert>
      )}
      <Title order={5}>Action auto-approval</Title>
      {!policy.synced ? null : policy.autoApproveIf.length === 0 ? (
        <Text size="sm" c="dimmed">
          No auto-approval rules for this {kind}.
        </Text>
      ) : (
        <Table>
          <Table.Thead>
            <Table.Tr>
              <Table.Th>#</Table.Th>
              <Table.Th>Via</Table.Th>
              <Table.Th>Actions</Table.Th>
              <Table.Th visibleFrom="sm">Arguments</Table.Th>
            </Table.Tr>
          </Table.Thead>
          <Table.Tbody>
            {policy.autoApproveIf.map((effective, position) => (
              <PolicyRow
                key={`${effective.binding}/${effective.policySet}/${effective.source}/${effective.index}`}
                effective={effective}
                position={position}
              />
            ))}
          </Table.Tbody>
        </Table>
      )}
    </Stack>
  );
}

function PolicyRow({ effective, position }: { effective: EffectivePolicy; position: number }): JSX.Element {
  const kind = effective.policy?.kind;
  const executionProfileId = effective.policy?.executionProfileId;
  const actions = kind?.value?.actions ?? [];
  const schema = kind?.case === "argumentSchema" ? kind.value.argumentSchema : undefined;
  const kindName = kind?.case?.replace(/[A-Z]/g, (letter) => `_${letter.toLowerCase()}`) ?? "unknown";
  return (
    <Table.Tr>
      <Table.Td>
        <Text size="sm">{position + 1}</Text>
      </Table.Td>
      <Table.Td>
        <Text size="sm" style={{ overflowWrap: "anywhere" }}>
          {effective.binding} · {effective.policySet}[{effective.index}]
        </Text>
        <Text size="xs" c="dimmed">
          {kindName}
        </Text>
        <Text size="xs" c="dimmed" style={{ overflowWrap: "anywhere" }}>
          {executionProfileId === undefined ? "Unprofiled requests only" : `Execution profile · ${executionProfileId}`}
        </Text>
      </Table.Td>
      <Table.Td>
        <Text size="sm" style={{ overflowWrap: "anywhere" }}>
          {actions.map(({ group, names }) => `${group}: ${names.join(", ")}`).join(" · ")}
        </Text>
        {schema !== undefined && (
          <Box hiddenFrom="sm" mt="xs">
            <CodeBlock text={JSON.stringify(schema)} language="json" />
          </Box>
        )}
      </Table.Td>
      <Table.Td visibleFrom="sm">
        {schema !== undefined ? (
          <CodeBlock text={JSON.stringify(schema, null, 1)} language="json" />
        ) : (
          <Text size="sm" c="dimmed">
            any
          </Text>
        )}
      </Table.Td>
    </Table.Tr>
  );
}

/** Watch the subject directly through Action Service's generated HTTP facade. */
export function ActionPolicyWatch({
  subject,
  fence = "",
}: {
  subject: { namespace: string; name: string } | { name: string; uid: string } | null | undefined;
  fence?: string;
}): JSX.Element | null {
  const name = subject?.name ?? "";
  const uid = subject && "uid" in subject ? subject.uid : "";
  const namespace = subject && "namespace" in subject ? subject.namespace : "";
  const key = name && (uid || namespace) ? JSON.stringify([fence, name, uid, namespace]) : null;
  const follow = useMemo(() => {
    if (!key) return null;
    const params = new URLSearchParams(
      uid ? { "identity.name": name, "identity.uid": uid } : { "subject.namespace": namespace, "subject.name": name }
    );
    return (handlers: ValueWatchHandlers<CallerActionPolicy>) =>
      followWatch(`/upstream/actions/v1/action-policy:watch?${params}`, {
        onOpen: handlers.onOpen,
        onFrame: (result) => {
          const policy = fromJson(GetActionPolicyResponseSchema, result as JsonValue).actionPolicy;
          if (
            !policy ||
            (uid
              ? policy.subject || policy.identity?.uid !== uid || policy.identity.name !== name
              : policy.identity || policy.subject?.namespace !== namespace || policy.subject.name !== name)
          )
            throw new Error("Action Service returned a different subject");
          handlers.onValue(policy);
        },
        onConnection: handlers.onConnection,
      });
  }, [key, name, namespace, uid]);
  const { value: policy, connection } = useWatchValue(follow, false, key);
  useOptionalStreamStatus(`Action policy for ${name}`, key ? connection : null);
  if (!key) return null;
  if (!policy)
    return connection.phase === "reconnecting" ? (
      <ActionPolicySection policy={null} error={connection.lastError ?? "Action policy watch disconnected"} />
    ) : (
      <Text role="status">Waiting for Action policy…</Text>
    );
  if (connection.phase === "live") return <ActionPolicySection policy={policy} />;
  return (
    <Box opacity={0.65}>
      <Text role="status">Last seen Action policy. Waiting for an update…</Text>
      <ActionPolicySection policy={policy} />
    </Box>
  );
}
