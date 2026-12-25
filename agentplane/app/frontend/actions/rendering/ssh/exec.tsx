// The `exec` tool of the SSH MCP server (ssh_mcp_server/server.py): the call as the operator decides
// it, the target and the exact command, and what came back, the exit code and the output.
import { Badge, Code, Group, Stack, Text } from "@mantine/core";
import type { JSX } from "react";
import type * as z from "zod";

import type { ActionPresentation } from "../presentation";
import { ShellCommandView, ShellCommandSummary, OutputBlock } from "../../../ui/shell_command_view";
import { useShellCommandRedraw } from "../shell_command_preview";
import { definePreview, type ArgumentsPreview, type PreviewProps } from "../entry";
import { defineResultPreview, type ResultPreview, type ResultPreviewProps } from "../result_entry";
import { sshExecNotes, zSshExecArguments, zSshExecResult } from "../../schemas/ssh/exec";

type SshExecArguments = z.infer<typeof zSshExecArguments>;
type SshExecResult = z.infer<typeof zSshExecResult>;

function ExecArguments({ args, requestId }: PreviewProps<SshExecArguments>): JSX.Element {
  const redrawn = useShellCommandRedraw(requestId);
  return (
    <ShellCommandView
      command={args.command}
      redrawn={redrawn}
      notes={sshExecNotes(args)}
      releaseWhenFar
      surface="framed"
      stickyCollapse={false}
    />
  );
}

function ExecLabel({ args }: PreviewProps<SshExecArguments>): JSX.Element {
  const root = args.user === "root";
  return (
    <Text size="sm" fw={600}>
      Run command on{" "}
      <Code c={root ? "red" : undefined} title={root ? "Runs as root" : undefined}>
        {args.user}@{args.host}
      </Code>
    </Text>
  );
}

function ExecCollapsed({ args, requestId }: PreviewProps<SshExecArguments>): JSX.Element {
  const redrawn = useShellCommandRedraw(requestId);
  return <ShellCommandSummary text={args.command} redrawn={redrawn} />;
}

function ExecResult({ result }: ResultPreviewProps<SshExecResult>): JSX.Element {
  return (
    <Stack gap="xs">
      <Group gap="xs">
        <Badge color={result.exit_code === 0 ? "green" : "red"}>Exit {result.exit_code}</Badge>
      </Group>
      {/* The server keeps only so many bytes of each stream, and says when it dropped the rest. */}
      {result.stdout !== "" && (
        <OutputBlock
          name="stdout"
          note={result.stdout_truncated ? "truncated by the server" : undefined}
          text={result.stdout}
          releaseWhenFar
          surface="framed"
        />
      )}
      {result.stderr !== "" && (
        <OutputBlock
          name="stderr"
          note={result.stderr_truncated ? "truncated by the server" : undefined}
          text={result.stderr}
          releaseWhenFar
          surface="framed"
        />
      )}
      {result.stdout === "" && result.stderr === "" && (
        <Text size="sm" c="dimmed">
          No output.
        </Text>
      )}
    </Stack>
  );
}

export const execArgumentsPreview: ArgumentsPreview = definePreview(zSshExecArguments, ExecArguments);
export const execLabel: ArgumentsPreview = definePreview(zSshExecArguments, ExecLabel);
export const execCollapsedPreview: ArgumentsPreview = definePreview(zSshExecArguments, ExecCollapsed);
export const execResultPreview: ResultPreview = defineResultPreview(zSshExecResult, ExecResult);

export const execPresentation: ActionPresentation = {
  presentationContract: "shell.ssh_exec",
  outcome: (value) => {
    const parsed = zSshExecResult.safeParse(value);
    if (!parsed.success || parsed.data.exit_code === 0) return undefined;
    return { label: `Command exited ${parsed.data.exit_code}`, failed: true };
  },
  label: execLabel,
  pane: { collapsed: execCollapsedPreview, opened: execArgumentsPreview },
  details: { arguments: execArgumentsPreview, result: execResultPreview },
};
