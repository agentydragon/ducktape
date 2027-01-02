import { create, fromJsonString, toJson, toJsonString, type JsonObject } from "@bufbuild/protobuf";
import { Button, Group, Stack, Text, Textarea } from "@mantine/core";
import { useMutation } from "@tanstack/react-query";
import { type JSX, useState } from "react";
import {
  SessionOptionsSchema,
  type SessionOptions,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { Disclosure, DisclosureBody } from "../../../util/frontend/disclosure";
import { displayableError } from "../transport/client";
import { itemMutation, useMutationProgress } from "../transport/query";
import { sessionDispatcherClient } from "../transport/session_dispatcher_client";

export function sessionOptionsText(options: SessionOptions = create(SessionOptionsSchema)): string {
  return toJsonString(SessionOptionsSchema, options, { prettySpaces: 2 });
}

type ParsedOptions = { value: SessionOptions; error?: never } | { value?: never; error: string };

export function parseSessionOptions(text: string): ParsedOptions {
  try {
    return { value: fromJsonString(SessionOptionsSchema, text) };
  } catch (error) {
    return { error: `Invalid Session options: ${displayableError(error)}` };
  }
}

function jsonFields(options: SessionOptions): JsonObject {
  const json = toJson(SessionOptionsSchema, options);
  if (json === null || typeof json !== "object" || Array.isArray(json)) {
    throw new Error("Session options must be a JSON object");
  }
  return json;
}

function changedPaths(previous: SessionOptions, draft: SessionOptions): string[] {
  const before = jsonFields(previous);
  const after = jsonFields(draft);
  return SessionOptionsSchema.fields
    .filter((field) => JSON.stringify(before[field.jsonName]) !== JSON.stringify(after[field.jsonName]))
    .map((field) => field.name);
}

interface SessionOptionsFieldProps {
  text: string;
  onChange: (text: string) => void;
  parsed: ParsedOptions;
  disabled?: boolean;
}

function SessionOptionsField({ text, onChange, parsed, disabled }: SessionOptionsFieldProps): JSX.Element {
  return (
    <Textarea
      label="Options (protobuf JSON)"
      spellCheck={false}
      autosize
      minRows={2}
      value={text}
      disabled={disabled}
      error={parsed.error}
      onChange={(event) => onChange(event.currentTarget.value)}
    />
  );
}

export function SessionOptionsDisclosure(props: SessionOptionsFieldProps): JSX.Element {
  const { parsed } = props;
  const names = parsed.value ? Object.keys(jsonFields(parsed.value)) : [];
  const summary = parsed.error ? "invalid options" : names.length ? names.join(", ") : "none set";
  return (
    <Disclosure
      summary="Session options"
      summaryAside={
        <Text size="sm" c="dimmed">
          {summary}
        </Text>
      }
    >
      <DisclosureBody>
        <SessionOptionsField {...props} />
      </DisclosureBody>
    </Disclosure>
  );
}

export function StoredSessionOptions({
  sessionId,
  options,
  editable,
}: {
  sessionId: string;
  options: SessionOptions;
  editable: boolean;
}): JSX.Element {
  const [draft, setDraft] = useState<string | null>(null);
  const text = draft ?? sessionOptionsText(options);
  const parsed = parseSessionOptions(text);
  const change = itemMutation("session", sessionId, "options", `Save options for Session ${sessionId}`);
  const update = useMutation({
    ...change,
    mutationFn: async (value: SessionOptions) =>
      sessionDispatcherClient.updateSessionOptions({
        sessionId,
        options: value,
        updateMask: { paths: changedPaths(options, value) },
      }),
    onSuccess: () => setDraft(null),
  });
  const progress = useMutationProgress(change.mutationKey);
  return (
    <Stack gap="sm">
      <SessionOptionsField text={text} onChange={setDraft} parsed={parsed} disabled={!editable || progress.pending} />
      <Group>
        <Button
          size="compact-sm"
          loading={progress.pending}
          disabled={!editable || draft === null || !parsed.value}
          onClick={() => {
            if (parsed.value) update.mutate(parsed.value);
          }}
        >
          Save options
        </Button>
        {update.error && (
          <Text role="alert" c="red" size="sm">
            {displayableError(update.error)}
          </Text>
        )}
      </Group>
    </Stack>
  );
}
