import type { EnvironmentDescriptor } from "../../controlplane/environments/api/environment_service_pb";
import { NumberInput } from "@mantine/core";
import { useMutation } from "@tanstack/react-query";
import { type JSX, useEffect, useState } from "react";

import { environmentIdleSuspendAfterSeconds } from "./environment_status";
import { itemMutation, useMutationProgress } from "../transport/query";
import { PendingMark } from "../ui/pending_mark";
import { setEnvironmentIdleSuspend } from "./client";

const SECONDS_PER_MINUTE = 60;

/** What the minutes input holds for a stored time: empty means never. */
export function idleMinutes(seconds: number | null | undefined): number | string {
  return seconds === null || seconds === undefined ? "" : seconds / SECONDS_PER_MINUTE;
}

/** The seconds an edited minutes input stands for; null for empty. */
export function idleSeconds(minutes: number | string): number | null {
  return typeof minutes === "number" ? Math.round(minutes * SECONDS_PER_MINUTE) : null;
}

/** The minutes input of the Environment creation form; the API refuses under one minute, so the input does too. */
export function IdleSuspendField({
  seconds,
  onChange,
}: {
  seconds: number | null | undefined;
  onChange: (seconds: number | null) => void;
}): JSX.Element {
  return (
    <NumberInput
      label="Suspend when idle (min)"
      placeholder="Never"
      min={1}
      allowNegative={false}
      w="12rem"
      value={idleMinutes(seconds)}
      onChange={(minutes) => onChange(idleSeconds(minutes))}
    />
  );
}

/** A row's idle suspension time, saved on blur or Enter to the incarnation shown; the live list brings the stored value
 * back, and a refused edit puts it back and shows its failure here. */
export function IdleSuspendInput({
  environment,
  disabled,
}: {
  environment: EnvironmentDescriptor;
  disabled: boolean;
}): JSX.Element {
  const stored = environmentIdleSuspendAfterSeconds(environment);
  const [draft, setDraft] = useState<number | string>(idleMinutes(stored));
  useEffect(() => setDraft(idleMinutes(stored)), [stored]);
  const change = itemMutation(
    "environment",
    environment.uid,
    "idle-suspend",
    `Change idle suspend for ${environment.name}`
  );
  const { mutate } = useMutation({
    ...change,
    mutationFn: (seconds: number | null) => setEnvironmentIdleSuspend(environment, seconds),
    onError: () => setDraft(idleMinutes(stored)),
  });
  const { pending, error, shownBy } = useMutationProgress(change.mutationKey);

  function save(): void {
    if (draft !== idleMinutes(stored)) mutate(idleSeconds(draft));
  }

  return (
    <NumberInput
      ref={shownBy}
      aria-label={"Idle suspend minutes for " + environment.name}
      placeholder="Never"
      min={1}
      allowNegative={false}
      hideControls
      rightSection={<PendingMark mutationKey={change.mutationKey} />}
      rightSectionPointerEvents="auto"
      // The input keeps its width; a failure below it may be wider.
      styles={{ wrapper: { width: "6rem" } }}
      value={draft}
      disabled={disabled || pending}
      error={error}
      onChange={setDraft}
      onBlur={save}
      onKeyDown={(event) => {
        if (event.key === "Enter") save();
      }}
    />
  );
}
