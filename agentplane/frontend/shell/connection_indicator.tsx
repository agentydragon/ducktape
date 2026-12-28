import { Box, Loader, Tooltip } from "@mantine/core";
import { type JSX, useSyncExternalStore } from "react";

import { type ChangeInFlight, streamRegistry } from "../transport/stream_status";
import { timeAgo } from "../ui/format_time";
import { streamDetail } from "../ui/stream_detail";

/** Nothing while every stream is current and no change waits; otherwise a spinner, amber once a stream is stale,
 * whose tooltip names each stream that is not current, since when and why, then each change in `changes` and how long
 * it has run. Every stream retries by itself. */
export function ConnectionIndicator({ changes }: { changes: readonly ChangeInFlight[] }): JSX.Element | null {
  const statuses = useSyncExternalStore(streamRegistry.subscribe, streamRegistry.getStatuses);
  const affected = [...statuses.values()].filter((status) => status.standing !== "current");
  if (affected.length === 0 && changes.length === 0) return null;
  const standing = affected.some((status) => status.standing === "stale")
    ? "stale"
    : affected.length > 0
      ? "degraded"
      : "changing";
  const now = streamRegistry.now();
  const lines = [
    ...affected.map(streamDetail),
    ...changes.map(({ label, since }) => `${label} · ${timeAgo(since, now, { showDirection: false })}`),
  ];
  return (
    <Tooltip
      label={lines.map((line) => (
        <div key={line}>{line}</div>
      ))}
      multiline
      withArrow
      position="bottom"
      events={{ hover: true, focus: true, touch: true }}
    >
      <Box
        component="span"
        role="img"
        tabIndex={0}
        aria-label={lines.join("; ")}
        data-connection={standing}
        className="agentplane-connection-indicator"
      >
        <Loader size="xs" color={standing === "stale" ? "yellow" : "var(--mantine-color-dimmed)"} />
      </Box>
    </Tooltip>
  );
}
