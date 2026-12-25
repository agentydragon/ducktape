/**
 * Marks a change in flight where its own control cannot spin: a checkbox, a switch, a text field. On hover, tap and
 * focus it names the change and how long it has run. Like a placeholder, it shows nothing for `SHOW_AFTER_MS`.
 */
import { Box, Loader, Tooltip } from "@mantine/core";
import { type MutationKey, useMutationState } from "@tanstack/react-query";
import type { JSX } from "react";

import { changeOf } from "../transport/change_views";
import { timeAgo } from "./format_time";
import { SHOW_AFTER_MS, useWaitClock } from "./placeholder";

function Mark({ label, since }: { label: string; since: number }): JSX.Element | null {
  const now = useWaitClock(since);
  if (now - since < SHOW_AFTER_MS) return null;
  const detail = now - since >= 1_000 ? `${label} · ${timeAgo(since, now, { showDirection: false })}` : label;
  return (
    <Tooltip label={detail} withArrow events={{ hover: true, focus: true, touch: true }}>
      <Box component="span" role="status" aria-label={label} tabIndex={0} display="inline-flex">
        <Loader size={12} color="var(--mantine-color-dimmed)" />
      </Box>
    </Tooltip>
  );
}

/** Marks the latest change under `mutationKey` (a key prefix) while it is in flight, by its `meta.label`. */
export function PendingMark({ mutationKey }: { mutationKey: MutationKey }): JSX.Element | null {
  const latest = useMutationState({ filters: { mutationKey, status: "pending" }, select: changeOf }).at(-1);
  return latest === undefined ? null : <Mark key={latest.since} label={latest.label} since={latest.since} />;
}
