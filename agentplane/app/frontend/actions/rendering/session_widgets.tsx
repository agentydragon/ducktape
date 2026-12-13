import { Anchor, Stack, Text } from "@mantine/core";
import type { ReactNode } from "react";
import { Link } from "react-router";
import { z } from "zod";

import { type dispatch, name, type target } from "./session_action_presentation";
import { TextBlock } from "../../ui/text_block";

export function sentence(value: string): string {
  const words = value.toLowerCase().replaceAll("_", " ");
  return words.charAt(0).toUpperCase() + words.slice(1);
}

export function SessionLink({ id, label = "Open Session" }: { id: string; label?: string }): ReactNode {
  return (
    <Anchor component={Link} to={`/threads/${encodeURIComponent(id)}`} size="sm" style={{ overflowWrap: "anywhere" }}>
      {label}
    </Anchor>
  );
}

export function EnvironmentName({ value }: { value: z.infer<typeof target> }): ReactNode {
  return (
    <Text size="sm">
      <Text span fw={600}>
        {value.name}
      </Text>{" "}
      in {value.namespace}
    </Text>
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
const turn = z.object({
  turn_id: name,
  status: name.optional(),
  error: z.string().optional(),
  input: z.array(z.object({ text: z.string() })).nullish(),
  tool_calls: z.array(z.object({ name })).nullish(),
  final_assistant_message: z.string().optional(),
});
type SessionTurn = {
  turn_id: string;
  input?: { text: string }[] | null;
  tool_calls?: { name: string }[] | null;
  status?: string;
  error?: string;
  final_assistant_message?: string;
};

export const sessionTurn: z.ZodType<SessionTurn> = turn;

export function TurnList({ turns }: { turns: SessionTurn[] | null }): ReactNode {
  return turns?.length ? (
    turns.map((item) => <TurnDetails key={item.turn_id} item={item} />)
  ) : (
    <Text size="sm">No turns returned.</Text>
  );
}

function TurnDetails({ item }: { item: SessionTurn }): ReactNode {
  return (
    <Stack gap={4}>
      <Text size="sm" fw={600}>
        {item.status ? sentence(item.status.replace(/^TURN_STATUS_/, "")) : "Unfinished turn"}
      </Text>
      {item.input?.map((input, index) => (
        <TextBlock key={index} heading="User" format="prose" text={input.text} />
      ))}
      {Boolean(item.tool_calls?.length) && (
        <Text size="sm">Tools · {item.tool_calls?.map((call) => call.name).join(", ")}</Text>
      )}
      {item.final_assistant_message && (
        <TextBlock heading="Assistant" format="prose" text={item.final_assistant_message} />
      )}
      {item.error && <Text size="sm">{item.error}</Text>}
    </Stack>
  );
}
