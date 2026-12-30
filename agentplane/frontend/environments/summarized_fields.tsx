import { Group, Text } from "@mantine/core";
import type { JSX, ReactNode } from "react";

import { Disclosure, DisclosureBody } from "../../../util/frontend/disclosure";

/** Launch fields an operator seldom changes: collapsed, they show their title and a summary of the values they hold. */
export function SummarizedFields({
  title,
  summary,
  children,
}: {
  title: string;
  summary: ReactNode;
  children: ReactNode;
}): JSX.Element {
  return (
    <Disclosure
      summary={
        // Where the summary wraps below its title (phones), it sits directly under it.
        <Group gap="xs" py={4} miw={0} style={{ rowGap: 0 }}>
          <Text size="sm" fw={500}>
            {title}
          </Text>
          <Text size="xs" c="dimmed">
            {summary}
          </Text>
        </Group>
      }
    >
      <DisclosureBody>{children}</DisclosureBody>
    </Disclosure>
  );
}
