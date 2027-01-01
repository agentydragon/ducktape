import { Text } from "@mantine/core";
import type { JSX, ReactNode } from "react";

import { HoverMark } from "./hover_mark";
import { IconInfoCircle } from "./icons";

/** Help text that would otherwise always show, behind an info icon. */
export function InfoHint({ label, children }: { label: string; children: ReactNode }): JSX.Element {
  return (
    <HoverMark label={label} detail={children}>
      <Text span c="dimmed" style={{ display: "inline-flex" }}>
        <IconInfoCircle aria-hidden="true" />
      </Text>
    </HoverMark>
  );
}
