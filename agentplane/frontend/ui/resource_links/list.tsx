import { Flex } from "@mantine/core";
import type { JSX, ReactNode } from "react";

/** Space lists of resource references consistently, including between wrapped lines. */
export function ResourceLinkList({ wrap = false, children }: { wrap?: boolean; children: ReactNode }): JSX.Element {
  return (
    <Flex gap={6} direction={wrap ? "row" : "column"} wrap={wrap ? "wrap" : "nowrap"} align="flex-start">
      {children}
    </Flex>
  );
}
