/**
 * What stands in for content that has not arrived: a skeleton shaped like it, named for what it waits for.
 *
 * Nothing shows for `SHOW_AFTER_MS`, so a quick load never flashes, but the space is kept so the page does not
 * jump when it does. From `DEGRADED_AFTER_MS`, the topbar's grace, a caption names the source and how long it has
 * waited. Ages run on `streamRegistry.now`, like the topbar's.
 */
import { Box, Skeleton, Stack, Text, Tooltip } from "@mantine/core";
import { type JSX, useEffect, useReducer, useState } from "react";

import { DEGRADED_AFTER_MS, streamRegistry } from "../transport/stream_status";
import { timeAgo } from "./format_time";

export const SHOW_AFTER_MS = 200;

/** `lines`: lines of text; `rows`: table rows or list items, `count` of them. `dot`: a status mark, the size of an
 * icon beside its text; too small for a caption, so only its tooltip names the source. */
type PlaceholderShape = { shape: "lines" | "rows"; count: number } | { shape: "dot" };

/** The time now, re-rendering when the wait that began at `since` reaches `SHOW_AFTER_MS`, then every second. */
export function useWaitClock(since: number): number {
  // Each firing re-renders and sets the next timer even when the clock has not moved, as a stepped-back or frozen
  // clock leaves it: keeping the time in state would bail out of that render, and no timer would follow.
  const [firings, fire] = useReducer((count: number) => count + 1, 0);
  useEffect(() => {
    const waited = streamRegistry.now() - since;
    const next = waited < SHOW_AFTER_MS ? SHOW_AFTER_MS : (Math.floor(waited / 1_000) + 1) * 1_000;
    const timer = window.setTimeout(fire, Math.max(0, since + next - streamRegistry.now()));
    return () => window.clearTimeout(timer);
  }, [firings, since]);
  return streamRegistry.now();
}

/** Stands in for content from `waitingFor` (as the topbar names it), awaited since `since` (epoch milliseconds). */
export function Placeholder(
  props: {
    waitingFor: string;
    since: number;
  } & PlaceholderShape
): JSX.Element {
  const { waitingFor, since } = props;
  const now = useWaitClock(since);
  const shown = now - since >= SHOW_AFTER_MS;
  const name = `Waiting for ${waitingFor}`;
  const detail = now - since >= 1_000 ? `${name} · ${timeAgo(since, now, { showDirection: false })}` : name;
  // The accessible name leaves out the age: a live region re-announces what changes in it, every second here.
  if (props.shape === "dot") {
    return (
      <Tooltip label={detail} events={{ hover: true, focus: true, touch: true }} disabled={!shown}>
        <Box component="span" role="status" aria-busy="true" aria-label={name} tabIndex={0} display="inline-flex">
          <Skeleton visible={shown} circle height="var(--agentplane-icon-size)" />
        </Box>
      </Tooltip>
    );
  }
  const { shape, count } = props;
  return (
    <Tooltip label={detail} events={{ hover: true, focus: false, touch: true }} disabled={!shown}>
      <Box role="status" aria-busy="true" aria-label={name}>
        {now - since >= DEGRADED_AFTER_MS && (
          <Text size="xs" c="dimmed" mb="xs" aria-hidden="true">
            {detail}
          </Text>
        )}
        <Stack gap={shape === "rows" ? "xs" : 10}>
          {Array.from({ length: count }, (_, index) =>
            shape === "rows" ? (
              <Skeleton key={index} visible={shown} height={36} radius="sm" />
            ) : (
              <Skeleton
                key={index}
                visible={shown}
                height={10}
                my={5}
                radius="xl"
                width={index === count - 1 && count > 1 ? "60%" : "100%"}
              />
            )
          )}
        </Stack>
      </Box>
    </Tooltip>
  );
}

/** A `Placeholder` for a `Suspense` fallback: its wait begins when it mounts. */
export function SuspensePlaceholder(props: { waitingFor: string } & PlaceholderShape): JSX.Element {
  const [since] = useState(() => streamRegistry.now());
  return <Placeholder {...props} since={since} />;
}
