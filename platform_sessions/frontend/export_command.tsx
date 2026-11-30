import { Button, Code, Group, Stack, Text } from "@mantine/core";
import { useEffect, useState, type JSX } from "react";

export function ExportCommand({ command }: { command: string }): JSX.Element {
  const [copyState, setCopyState] = useState<"idle" | "copied" | "failed">("idle");
  useEffect(() => {
    if (copyState !== "copied") return;
    const timer = window.setTimeout(() => setCopyState("idle"), 2000);
    return () => window.clearTimeout(timer);
  }, [copyState]);

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(command);
      setCopyState("copied");
    } catch {
      setCopyState("failed");
    }
  };
  return (
    <Stack gap="xs">
      <Group align="flex-start" wrap="nowrap">
        <Code block flex={1} miw={0}>
          {command}
        </Code>
        <Button size="xs" variant="default" aria-label="Copy export command" onClick={() => void copy()}>
          {copyState === "copied" ? "Copied" : "Copy"}
        </Button>
      </Group>
      {copyState === "copied" ? (
        <Text role="status" size="sm">
          Command copied.
        </Text>
      ) : null}
      {copyState === "failed" ? (
        <Text role="alert" c="red" size="sm">
          Could not copy the command. Select and copy it manually.
        </Text>
      ) : null}
    </Stack>
  );
}
