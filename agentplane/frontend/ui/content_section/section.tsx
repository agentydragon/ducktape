import { Group, Stack, Title } from "@mantine/core";
import { type JSX, type ReactNode, useId } from "react";

/** A compact section immediately below a page title, including inside a tab. */
export function ContentSection({
  title,
  label,
  headingHelp,
  children,
}: {
  title: string;
  label?: string;
  headingHelp?: ReactNode;
  children: ReactNode;
}): JSX.Element {
  const headingId = useId();
  const heading = (
    <Title id={headingId} order={2} size="h5">
      {title}
    </Title>
  );
  return (
    <Stack
      component="section"
      aria-label={label}
      aria-labelledby={label === undefined ? headingId : undefined}
      gap="xs"
    >
      {headingHelp === undefined ? (
        heading
      ) : (
        <Group gap="xs">
          {heading}
          {headingHelp}
        </Group>
      )}
      {children}
    </Stack>
  );
}
