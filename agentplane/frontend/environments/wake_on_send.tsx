import type { EnvironmentDescriptor } from "../../controlplane/environments/api/environment_service_pb";
import { Checkbox, Group } from "@mantine/core";
import { useMutation } from "@tanstack/react-query";
import { type JSX, useEffect, useState } from "react";

import { itemMutation, useMutationProgress } from "../transport/query";
import { PendingMark } from "../ui/pending_mark";
import { setEnvironmentWakeOnSend } from "./client";

/**
 * Whether a message to a suspended Environment resumes it, saved on each change to the incarnation shown. What
 * was asked for shows until the live list brings the stored value back; a refused change shows its failure here.
 */
export function WakeOnSendCheckbox({
  sandbox,
  disabled,
  label,
}: {
  sandbox: EnvironmentDescriptor;
  disabled: boolean;
  /** Shown beside the box; the box is named for assistive technology either way. */
  label?: string;
}): JSX.Element {
  const stored = sandbox.configuration?.wakeOnSend ?? false;
  const [requested, setRequested] = useState<boolean | null>(null);
  useEffect(() => {
    if (requested === stored) setRequested(null);
  }, [requested, stored]);
  const change = itemMutation("sandbox", sandbox.uid, "wake-on-send", `Change wake on message for ${sandbox.name}`);
  const { mutate } = useMutation({
    ...change,
    mutationFn: (wakeOnSend: boolean) => setEnvironmentWakeOnSend(sandbox, wakeOnSend),
    onError: () => setRequested(null),
  });
  const { pending, error, shownBy } = useMutationProgress(change.mutationKey);

  return (
    <Group gap={6} wrap="nowrap">
      <Checkbox
        ref={shownBy}
        label={label}
        aria-label={"Wake on message for " + sandbox.name}
        checked={requested ?? stored}
        disabled={disabled || pending}
        error={error}
        onChange={(event) => {
          setRequested(event.currentTarget.checked);
          mutate(event.currentTarget.checked);
        }}
      />
      <PendingMark mutationKey={change.mutationKey} />
    </Group>
  );
}
