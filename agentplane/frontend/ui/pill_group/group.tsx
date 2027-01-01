import { Group } from "@mantine/core";
import type { JSX, ReactNode } from "react";

const PILL_GAP = 4;

/** Keep the gaps between wrapping pills the same in a page section and a table row. */
export function PillGroup({ children, listLabel }: { children: ReactNode; listLabel?: string }): JSX.Element {
  return listLabel ? (
    <Group component="ul" role="list" aria-label={listLabel} gap={PILL_GAP} m={0} p={0} style={{ listStyle: "none" }}>
      {children}
    </Group>
  ) : (
    <Group gap={PILL_GAP}>{children}</Group>
  );
}
