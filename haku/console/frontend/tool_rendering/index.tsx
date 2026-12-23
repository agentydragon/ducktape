import { Text } from "@mantine/core";
import type { JSX } from "react";
import * as z from "zod";

import { CodeBlock } from "../code_block";
import { Field } from "../field";
import { clampBlock, type PreviewVariant } from "./vocabulary";

// Historical FastMCP requests were closed objects. Extra fields must stay
// visible via the generic JSON fallback.
const launchRoutineArguments = z.strictObject({ text: z.string().nullish() });

export function toolPreview(
  serverId: string,
  toolName: string,
  args: Record<string, unknown>,
  variant: PreviewVariant
): JSX.Element | null {
  if (serverId !== "haku_routine" || toolName !== "launch_routine") return null;
  const parsed = launchRoutineArguments.safeParse(args);
  if (!parsed.success) return null;

  const text = parsed.data.text?.trim();
  const shown = text ? (variant === "compact" ? clampBlock(text, 3) : text) : null;
  return (
    <Field label="Instructions">
      {shown ? (
        <CodeBlock value={shown} />
      ) : (
        <Text size="sm" c="dimmed">
          (routine default)
        </Text>
      )}
    </Field>
  );
}
