import { Box, Tooltip } from "@mantine/core";
import type { JSX, ReactNode } from "react";

/**
 * An icon that says what it means on hover, focus or tap: a minor state, or help text that would otherwise always
 * show. `label` names it for assistive technology; `detail`, when given, is the longer text the tooltip shows.
 */
export function HoverMark({
  label,
  detail,
  children,
}: {
  label: string;
  detail?: ReactNode;
  children: ReactNode;
}): JSX.Element {
  return (
    <Tooltip
      label={detail ?? label}
      multiline
      maw="min(22rem, calc(100vw - 2rem))"
      withArrow
      events={{ hover: true, focus: true, touch: true }}
    >
      <Box
        component="span"
        role="img"
        aria-label={label}
        tabIndex={0}
        style={{ display: "inline-flex", verticalAlign: "middle" }}
      >
        {children}
      </Box>
    </Tooltip>
  );
}
