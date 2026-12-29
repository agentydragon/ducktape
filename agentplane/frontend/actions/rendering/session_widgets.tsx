import type { DescEnum } from "@bufbuild/protobuf";
import { Anchor, Stack, Text } from "@mantine/core";
import type { ReactNode } from "react";
import { Link } from "react-router";

import {
  type Dispatch,
  DeliveryState,
  type Session,
  SessionStatus_MaterializationSchema,
} from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { HarnessSchema, type SessionSpec } from "../../../proto/session_pb";
import { enumValueName } from "../rpc";
import { ShellCommandView } from "../../ui/shell_command_view";
import { TextBlock } from "../../ui/text_block";

export function sentence(value: string): string {
  const words = value.toLowerCase().replaceAll("_", " ");
  return words.charAt(0).toUpperCase() + words.slice(1);
}

/** An enum value as a sentence ("Running"); `undefined` when unset or unknown to this build. */
export function enumLabel(schema: DescEnum, value: number): string | undefined {
  const name = enumValueName(schema, value);
  return name === undefined ? undefined : sentence(name);
}

export function SessionLink({ id, label = "Open Session" }: { id: string; label?: string }): ReactNode {
  return (
    <Anchor component={Link} to={`/sessions/${encodeURIComponent(id)}`} size="sm" style={{ overflowWrap: "anywhere" }}>
      {label}
    </Anchor>
  );
}

export function EnvironmentName({ value }: { value: { name?: string | undefined; uid: string } }): ReactNode {
  return (
    <Text size="sm" fw={600}>
      {value.name || `UID ${value.uid}`}
    </Text>
  );
}

export function SessionSetup({
  spec,
  setupScript,
}: {
  spec: SessionSpec;
  setupScript?: string | undefined;
}): ReactNode {
  const placement = spec.placement?.kind;
  const harness =
    placement?.case === "environmentHosted" ? enumLabel(HarnessSchema, placement.value.harness) : "Central sampler";
  return (
    <>
      <Text size="sm">
        {harness ?? "Unknown harness"} · {spec.model}
        {spec.reasoningEffort && ` · ${spec.reasoningEffort} effort`}
      </Text>
      <Text size="sm" style={{ overflowWrap: "anywhere" }}>
        Working directory {spec.cwd}
      </Text>
      {setupScript && (
        <ShellCommandView command={setupScript} notes={["Runs before the Session starts"]} surface="framed" />
      )}
      {spec.instructions && <TextBlock heading="Standing instructions" text={spec.instructions} format="prose" />}
      <Text size="sm" c="dimmed">
        Creates a Session without starting a turn.
      </Text>
    </>
  );
}

export function SessionRecord({ session, label }: { session: Session; label: string }): ReactNode {
  const materialization =
    session.status && enumLabel(SessionStatus_MaterializationSchema, session.status.materialization);
  return (
    <Stack gap={4}>
      <Text size="sm">
        {label}
        {materialization && ` · ${materialization}`}
      </Text>
      {session.status?.reason && <Text size="sm">{session.status.reason}</Text>}
      <SessionLink id={session.sessionId} />
    </Stack>
  );
}

const deliveryLabels: ReadonlyMap<DeliveryState, string> = new Map([
  [DeliveryState.QUEUED_IN_DISPATCHER, "Queued for delivery"],
  [DeliveryState.DELIVERING_TO_RUNNER, "Delivering to the runner"],
  [DeliveryState.RUNNER_ADMITTED, "Recorded by the runner"],
  [DeliveryState.FAILED, "Delivery failed"],
  [DeliveryState.CANCELLED_IN_DISPATCHER, "Cancelled before delivery"],
  [DeliveryState.UNKNOWN, "Delivery outcome unknown"],
]);

export function DispatchDetails({ value }: { value: Dispatch }): ReactNode {
  return (
    <Stack gap={4}>
      <Text size="sm">{deliveryLabels.get(value.state) ?? "Delivery state unavailable"}</Text>
      {value.reason && <Text size="sm">{value.reason}</Text>}
      <SessionLink id={value.sessionId} />
    </Stack>
  );
}
