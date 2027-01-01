import { Box, Group, Stack } from "@mantine/core";
import type { JSX, ReactNode } from "react";

/** Keep short controls next to the title so the row's details have the whole cell below them. */
export function ContentRow({
  leading,
  title,
  actions,
  wrapActions = false,
  children,
}: {
  leading?: ReactNode;
  title: ReactNode;
  actions?: ReactNode;
  /** Let the title take the full line when the trailing actions do not fit beside it. */
  wrapActions?: boolean;
  children?: ReactNode;
}): JSX.Element {
  return (
    <Stack gap={4}>
      <Group wrap={wrapActions ? "wrap" : "nowrap"} align="flex-start" gap="xs" justify="space-between">
        <Group
          wrap="nowrap"
          gap={4}
          miw={0}
          maw={wrapActions ? "100%" : undefined}
          style={{ flex: wrapActions ? "1 1 max-content" : 1 }}
        >
          {leading && <Box style={{ flexShrink: 0 }}>{leading}</Box>}
          <Box miw={0} style={{ flex: 1, overflowWrap: "anywhere" }}>
            {title}
          </Box>
        </Group>
        {actions && (
          <Box ms={wrapActions ? "auto" : undefined} style={{ flexShrink: 0 }}>
            {actions}
          </Box>
        )}
      </Group>
      {children}
    </Stack>
  );
}
