import { Anchor, Stack, Text } from "@mantine/core";
import type { ReactNode } from "react";
import { Link } from "react-router";
import type * as z from "zod";

import {
  type dispatch,
  materializationLabel,
  type sessionRecord,
  type sessionSpec,
  type target,
} from "./session_action_presentation";
import { ShellCommandView } from "../../ui/shell_command_view";
import { TextBlock } from "../../ui/text_block";

export function sentence(value: string): string {
  const words = value.toLowerCase().replaceAll("_", " ");
  return words.charAt(0).toUpperCase() + words.slice(1);
}

export function SessionLink({ id, label = "Open Session" }: { id: string; label?: string }): ReactNode {
  return (
    <Anchor component={Link} to={`/sessions/${encodeURIComponent(id)}`} size="sm" style={{ overflowWrap: "anywhere" }}>
      {label}
    </Anchor>
  );
}

export function EnvironmentName({ value }: { value: z.infer<typeof target> }): ReactNode {
  return (
    <Text size="sm" fw={600}>
      {value.name ?? `UID ${value.uid}`}
    </Text>
  );
}

export function SessionSetup({
  spec,
  setupScript,
  instructions,
}: {
  spec: z.infer<typeof sessionSpec>;
  setupScript?: string | null | undefined;
  instructions?: string | undefined;
}): ReactNode {
  return (
    <>
      <Text size="sm">
        {sentence(spec.harness.replace(/^HARNESS_/, ""))} · {spec.model}
        {spec.reasoning_effort && ` · ${spec.reasoning_effort} effort`}
      </Text>
      <Text size="sm" style={{ overflowWrap: "anywhere" }}>
        Working directory {spec.cwd}
      </Text>
      {setupScript && (
        <ShellCommandView command={setupScript} notes={["Runs before the Session starts"]} surface="framed" />
      )}
      {instructions && <TextBlock heading="Standing instructions" text={instructions} format="prose" />}
      <Text size="sm" c="dimmed">
        Creates a Session without starting a turn.
      </Text>
    </>
  );
}

export function SessionRecord({
  session,
  label,
}: {
  session: z.infer<typeof sessionRecord>;
  label: string;
}): ReactNode {
  return (
    <Stack gap={4}>
      <Text size="sm">
        {label}
        {session.status?.materialization && ` · ${sentence(materializationLabel(session.status.materialization))}`}
      </Text>
      {session.status?.reason && <Text size="sm">{session.status.reason}</Text>}
      <SessionLink id={session.session_id} />
    </Stack>
  );
}

const deliveryLabels: Readonly<Record<string, string>> = {
  DELIVERY_STATE_QUEUED_IN_DISPATCHER: "Queued for delivery",
  DELIVERY_STATE_DELIVERING_TO_RUNNER: "Delivering to the runner",
  DELIVERY_STATE_RUNNER_ADMITTED: "Recorded by the runner",
  DELIVERY_STATE_FAILED: "Delivery failed",
  DELIVERY_STATE_CANCELLED_IN_DISPATCHER: "Cancelled before delivery",
  DELIVERY_STATE_UNKNOWN: "Delivery outcome unknown",
};

export function DispatchDetails({ value }: { value: z.infer<typeof dispatch> }): ReactNode {
  return (
    <Stack gap={4}>
      <Text size="sm">{deliveryLabels[value.state ?? ""] ?? "Delivery state unavailable"}</Text>
      {value.reason && <Text size="sm">{value.reason}</Text>}
      <SessionLink id={value.session_id} />
    </Stack>
  );
}
