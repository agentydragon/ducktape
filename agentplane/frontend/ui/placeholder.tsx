/**
 * What stands in for content that has not arrived: a skeleton shaped like it, named for what it waits for.
 *
 * Nothing shows for `SHOW_AFTER_MS`, so a quick load never flashes, but the space is kept so the page does not
 * jump when it does. From `DEGRADED_AFTER_MS`, the topbar's grace, a caption names the source and how long it has
 * waited. Ages run on `streamRegistry.now`, like the topbar's.
 */
import { Box, type MantineFontSize, type MantineSpacing, Skeleton, Stack, Table, Text, Tooltip } from "@mantine/core";
import { Fragment, type JSX, type ReactNode, useEffect, useReducer, useState } from "react";

import { DEGRADED_AFTER_MS, streamRegistry } from "../transport/stream_status";
import { timeAgo } from "./format_time";

export const SHOW_AFTER_MS = 200;

/**
 * Each shape takes the space of what it stands for, so nothing moves when that arrives.
 *
 * - `lines`: `count` lines of text at Text `size`, spaced as text is.
 * - `items`: `count` rows or cards, `gap` apart as the loaded ones are, each `item(width)`: the loaded item's own frame
 *   (its class, its `Paper`) holding `SkeletonText` and `SkeletonOf` where its content goes, so it is as large as a
 *   loaded item by construction. `width` is a text width that differs from item to item.
 * - `table`: `count` rows of a table whose header stays: a `Table.Tbody` to put under that header, spanning its
 *   `columns`. Each row's cells are `row(width)`, the loaded row's cells with skeletons in them.
 * - `dot`: a status mark, the size of an icon beside its text; too small for a caption, so only its tooltip names the
 *   source.
 * - `word`: a name inside a line of text, `width` wide at that text's size; like `dot`, only its tooltip names the
 *   source.
 */
type PlaceholderShape =
  | { shape: "lines"; count: number; size?: MantineFontSize }
  | { shape: "items"; count: number; item: (width: string) => ReactNode; gap?: MantineSpacing }
  | { shape: "table"; count: number; columns: number; row: (width: string) => ReactNode }
  | { shape: "dot" }
  | { shape: "word"; width: string };

/** Widths of successive items' text, so a list of them does not read as one block. */
const ITEM_WIDTHS = ["70%", "45%", "60%", "35%", "55%"];

/** One line of text at `size`: as tall as such a line (Mantine's font size times its line height), with a bar where
 * its words would be. */
export function SkeletonText({ size = "sm", width }: { size?: MantineFontSize; width: string }): JSX.Element {
  return (
    <Box h={`calc(var(--mantine-font-size-${size}) * var(--mantine-line-height-${size}))`} py="0.35em" fz={size}>
      <Skeleton height="100%" width={width} radius="xl" />
    </Box>
  );
}

/**
 * A skeleton as large as `children`, the control it stands for (a `Checkbox`, a `NumberInput`, a subtle `Button`),
 * rendered unseen and empty so that its own size sets the skeleton's. With `text`, a bar of text at that size across
 * `width` reads as the control's label; without, the skeleton fills the control. The control is laid out as a flex
 * item, as in a `Group` or `Stack`: an inline one (a `Badge`) is not raised to a line of text's height.
 */
export function SkeletonOf({
  children,
  text,
  width = "fit-content",
}: {
  children: ReactNode;
  text?: MantineFontSize;
  width?: string;
}): JSX.Element {
  return (
    <Box pos="relative" w={width} maw="100%">
      <Box style={{ display: "flex", flexDirection: "column", visibility: "hidden" }}>{children}</Box>
      {text ? (
        <Skeleton
          pos="absolute"
          inset={0}
          my="auto"
          height={`calc(var(--mantine-font-size-${text}) * 0.75)`}
          radius="xl"
        />
      ) : (
        <Skeleton pos="absolute" inset={0} />
      )}
    </Box>
  );
}

/** The time now, re-rendering when the wait that began at `since` reaches `SHOW_AFTER_MS`, then every second; only
 * once, with no wait begun (`null`). */
export function useWaitClock(since: number | null): number {
  // Each firing re-renders and sets the next timer even when the clock has not moved, as a stepped-back or frozen
  // clock leaves it: keeping the time in state would bail out of that render, and no timer would follow.
  const [firings, fire] = useReducer((count: number) => count + 1, 0);
  useEffect(() => {
    if (since === null) return;
    const waited = streamRegistry.now() - since;
    const next = waited < SHOW_AFTER_MS ? SHOW_AFTER_MS : (Math.floor(waited / 1_000) + 1) * 1_000;
    const timer = window.setTimeout(fire, Math.max(0, since + next - streamRegistry.now()));
    return () => window.clearTimeout(timer);
  }, [firings, since]);
  return streamRegistry.now();
}

/** Stands in for content from `waitingFor` (as the topbar names it), awaited since `since` (epoch milliseconds). Before
 * its wait begins (`since` null), it only keeps the content's space, as during the first `SHOW_AFTER_MS`, and names
 * nothing: for a stand-in that stays in place until the content is asked for. */
export function Placeholder(
  props: {
    waitingFor: string;
    since: number | null;
  } & PlaceholderShape
): JSX.Element {
  const { waitingFor, since } = props;
  const now = useWaitClock(since);
  const waited = since === null ? null : now - since;
  const shown = waited !== null && waited >= SHOW_AFTER_MS;
  const name = `Waiting for ${waitingFor}`;
  const detail =
    since !== null && now - since >= 1_000 ? `${name} · ${timeAgo(since, now, { showDirection: false })}` : name;
  // The accessible name leaves out the age: a live region re-announces what changes in it, every second here.
  const status = since === null ? { "aria-hidden": true } : { role: "status", "aria-busy": true, "aria-label": name };
  if (props.shape === "dot") {
    return (
      <Tooltip label={detail} events={{ hover: true, focus: true, touch: true }} disabled={!shown}>
        <Box component="span" {...status} tabIndex={since === null ? undefined : 0} display="inline-flex">
          <Skeleton visible={shown} circle height="var(--agentplane-icon-size)" />
        </Box>
      </Tooltip>
    );
  }
  if (props.shape === "word") {
    return (
      <Tooltip label={detail} events={{ hover: true, focus: true, touch: true }} disabled={!shown}>
        <Box
          component="span"
          {...status}
          tabIndex={since === null ? undefined : 0}
          display="inline-flex"
          w={props.width}
          style={{ verticalAlign: "middle" }}
        >
          <Skeleton visible={shown} height="1em" radius="xl" />
        </Box>
      </Tooltip>
    );
  }
  const caption = waited !== null && waited >= DEGRADED_AFTER_MS && (
    <Text size="xs" c="dimmed" mb="xs" aria-hidden="true">
      {detail}
    </Text>
  );
  // Hidden, not absent, for the first moment: the space stays taken. Inert, the controls a skeleton is built from
  // take no focus or pointer: hovering them reaches the status and its tooltip, and no hover style lights them.
  const visibility = shown ? undefined : "hidden";
  const tooltip = { label: detail, events: { hover: true, focus: false, touch: true }, disabled: !shown };
  if (props.shape === "table") {
    const { count, columns, row } = props;
    return (
      <Tooltip {...tooltip}>
        <Table.Tbody {...status}>
          {caption && (
            <Table.Tr>
              <Table.Td colSpan={columns}>{caption}</Table.Td>
            </Table.Tr>
          )}
          {Array.from({ length: count }, (_, index) => (
            <Table.Tr key={index} style={{ visibility }} aria-hidden="true" inert>
              {row(ITEM_WIDTHS[index % ITEM_WIDTHS.length])}
            </Table.Tr>
          ))}
        </Table.Tbody>
      </Tooltip>
    );
  }
  return (
    <Tooltip {...tooltip}>
      <Box {...status}>
        {caption}
        <Box style={{ visibility }} aria-hidden="true" inert>
          <PlaceholderBody {...props} />
        </Box>
      </Box>
    </Tooltip>
  );
}

function PlaceholderBody(props: Extract<PlaceholderShape, { shape: "lines" | "items" }>): JSX.Element {
  switch (props.shape) {
    case "lines":
      return (
        <Box>
          {Array.from({ length: props.count }, (_, index) => (
            <SkeletonText
              key={index}
              size={props.size ?? "sm"}
              width={index === props.count - 1 && props.count > 1 ? "60%" : "100%"}
            />
          ))}
        </Box>
      );
    case "items":
      return (
        <Stack gap={props.gap ?? 0}>
          {Array.from({ length: props.count }, (_, index) => (
            <Fragment key={index}>{props.item(ITEM_WIDTHS[index % ITEM_WIDTHS.length])}</Fragment>
          ))}
        </Stack>
      );
  }
}

/** A `Placeholder` whose wait begins when it mounts: a `Suspense` fallback, or a read that the view showing it starts. */
export function SuspensePlaceholder(props: { waitingFor: string } & PlaceholderShape): JSX.Element {
  const [since] = useState(() => streamRegistry.now());
  return <Placeholder {...props} since={since} />;
}
