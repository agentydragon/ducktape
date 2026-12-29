import { Stack, Text } from "@mantine/core";
import type { ReactNode } from "react";

import {
  type Dispatch,
  DeliveryState,
  type Session,
} from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import type { SessionSpec } from "../../../proto/session_pb";
import { SessionLink } from "../../references/links";
import { materializationLabel } from "../../sessions/materialization";
import { harnessLabel } from "../../sessions/model_catalog";
import { ShellCommandView } from "../../ui/shell_command_view";
import { TextBlock } from "../../ui/text_block";

export function SessionSetup({
  spec,
  setupScript,
}: {
  spec: SessionSpec;
  setupScript?: string | undefined;
}): ReactNode {
  const placement = spec.placement?.kind;
  const harness = placement?.case === "environmentHosted" ? harnessLabel(placement.value.harness) : "Central sampler";
  return (
    <>
      <Text size="sm">
        {harness} with {spec.model}
        {spec.reasoningEffort && `, ${spec.reasoningEffort} effort`}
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
  return (
    <Stack gap={4}>
      <Text size="sm">{label}</Text>
      {session.status && <Text size="sm">{materializationLabel(session.status.materialization)}</Text>}
      {session.status?.reason && <Text size="sm">{session.status.reason}</Text>}
      <SessionLink id={session.sessionId} size="sm" />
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
      <SessionLink id={value.sessionId} size="sm" />
    </Stack>
  );
}
