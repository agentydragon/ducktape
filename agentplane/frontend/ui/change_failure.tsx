import { Text, type TextProps } from "@mantine/core";
import type { JSX } from "react";

/** Why a change failed, shown at the control that made it; nothing until one fails. Read the failure with
 * `useMutationProgress` (`transport/query.ts`). */
export function ChangeFailure({
  error,
  ...text
}: { error: string | null } & Omit<TextProps, "c" | "style">): JSX.Element | null {
  if (error === null) return null;
  return (
    <Text size="sm" {...text} c="red" role="alert" style={{ overflowWrap: "anywhere" }}>
      {error}
    </Text>
  );
}
