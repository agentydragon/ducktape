/**
 * What stands in for content that has not arrived: a skeleton shaped like it, named for what it waits for.
 *
 * Nothing shows for `SHOW_AFTER_MS`, so a quick load never flashes, but the space is kept so the page does not
 * jump when it does. From `DEGRADED_AFTER_MS`, the topbar's grace, a caption names the source and how long it has
 * waited. Ages run on `streamRegistry.now`, like the topbar's.
 */
import {
  Box,
  type MantineFontSize,
  type MantineSpacing,
  Paper,
  Skeleton,
  Stack,
  Table,
  Text,
  Tooltip,
} from "@mantine/core";
import { type JSX, useEffect, useReducer, useState } from "react";

import { DEGRADED_AFTER_MS, streamRegistry } from "../transport/stream_status";
import { timeAgo } from "./format_time";

export const SHOW_AFTER_MS = 200;

/**
 * Each shape takes the space of what it stands for, so nothing moves when that arrives. A row's or card's `height` is
 * that of the loaded row or card, in pixels.
 *
 * - `lines`: `count` lines of text at Text `size`, spaced as text is.
 * - `rows`: `count` list rows, each a status icon and a line of text.
 * - `table`: `count` rows of a table whose header stays, spanning its `columns`; a `Table.Tbody` to put under it.
 * - `cards`: `count` bordered cards, each a title and, where there is room, a line of text; `gap` apart, as a Stack's
 *   are by default.
 * - `dot`: a status mark, the size of an icon beside its text; too small for a caption, so only its tooltip names the
 *   source.
 */
type PlaceholderShape =
  | { shape: "lines"; count: number; size?: MantineFontSize }
  | { shape: "rows"; count: number; height: number }
  | { shape: "cards"; count: number; height: number; gap?: MantineSpacing }
  | { shape: "table"; count: number; height: number; columns: number }
  | { shape: "dot" };

/** Widths of successive rows' text, so a list of them does not read as one block. */
const ROW_WIDTHS = ["70%", "45%", "60%", "35%", "55%"];

/** One line of text at `size`: as tall as such a line (Mantine's font size times its line height), with a bar where
 * its words would be. */
function TextLine({ size, width }: { size: MantineFontSize; width: string }): JSX.Element {
  return (
    <Box h={`calc(var(--mantine-font-size-${size}) * var(--mantine-line-height-${size}))`} py="0.35em" fz={size}>
      <Skeleton height="100%" width={width} radius="xl" />
    </Box>
  );
}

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
  const caption = now - since >= DEGRADED_AFTER_MS && (
    <Text size="xs" c="dimmed" mb="xs" aria-hidden="true">
      {detail}
    </Text>
  );
  // Hidden, not absent, for the first moment: the space stays taken.
  const visibility = shown ? undefined : "hidden";
  const tooltip = { label: detail, events: { hover: true, focus: false, touch: true }, disabled: !shown };
  if (props.shape === "table") {
    const { count, height, columns } = props;
    return (
      <Tooltip {...tooltip}>
        <Table.Tbody role="status" aria-busy="true" aria-label={name}>
          {caption && (
            <Table.Tr>
              <Table.Td colSpan={columns}>{caption}</Table.Td>
            </Table.Tr>
          )}
          {Array.from({ length: count }, (_, index) => (
            <Table.Tr key={index} h={height} style={{ visibility }} aria-hidden="true">
              <Table.Td colSpan={columns}>
                <TextLine size="sm" width={ROW_WIDTHS[index % ROW_WIDTHS.length]} />
              </Table.Td>
            </Table.Tr>
          ))}
        </Table.Tbody>
      </Tooltip>
    );
  }
  return (
    <Tooltip {...tooltip}>
      <Box role="status" aria-busy="true" aria-label={name}>
        {caption}
        <Box style={{ visibility }} aria-hidden="true">
          <PlaceholderBody {...props} />
        </Box>
      </Box>
    </Tooltip>
  );
}

function PlaceholderBody(props: Extract<PlaceholderShape, { shape: "lines" | "rows" | "cards" }>): JSX.Element {
  switch (props.shape) {
    case "lines":
      return (
        <Box>
          {Array.from({ length: props.count }, (_, index) => (
            <TextLine
              key={index}
              size={props.size ?? "sm"}
              width={index === props.count - 1 && props.count > 1 ? "60%" : "100%"}
            />
          ))}
        </Box>
      );
    case "rows":
      // As a thread list row lays out its icon and name.
      return (
        <Box>
          {Array.from({ length: props.count }, (_, index) => (
            <Box key={index} h={props.height} px={8} display="flex" style={{ alignItems: "center", gap: 8 }}>
              <Skeleton circle height="var(--agentplane-icon-size)" style={{ flexShrink: 0 }} />
              <Box flex={1}>
                <TextLine size="sm" width={ROW_WIDTHS[index % ROW_WIDTHS.length]} />
              </Box>
            </Box>
          ))}
        </Box>
      );
    case "cards": {
      // A compact card has room for its title alone.
      const compact = props.height < 80;
      return (
        <Stack gap={props.gap ?? "md"}>
          {Array.from({ length: props.count }, (_, index) => (
            <Paper key={index} withBorder p={compact ? "xs" : "md"} h={props.height}>
              <TextLine size="sm" width={compact ? ROW_WIDTHS[index % ROW_WIDTHS.length] : "30%"} />
              {!compact && (
                <Box mt="sm">
                  <TextLine size="sm" width={ROW_WIDTHS[index % ROW_WIDTHS.length]} />
                </Box>
              )}
            </Paper>
          ))}
        </Stack>
      );
    }
  }
}

/** A `Placeholder` for a `Suspense` fallback: its wait begins when it mounts. */
export function SuspensePlaceholder(props: { waitingFor: string } & PlaceholderShape): JSX.Element {
  const [since] = useState(() => streamRegistry.now());
  return <Placeholder {...props} since={since} />;
}
