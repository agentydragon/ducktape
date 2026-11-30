import { createContext, useContext, useState, type CSSProperties, type JSX, type ReactNode } from "react";
import { Accordion, Badge, Code, Group, Image, Paper, ScrollArea, Stack, Text, UnstyledButton } from "@mantine/core";
import { StepLine } from "../../../../util/frontend/transcript/step_line";
import { TextBlock } from "../../../../util/frontend/transcript/text_block";
import { transcriptEventTime } from "./transcript";
import type { TranscriptToolCall, TranscriptToolRun } from "./transcript-items";

export function inputRecord(input: unknown): Record<string, unknown> | null {
  return typeof input === "object" && input !== null && !Array.isArray(input)
    ? (input as Record<string, unknown>)
    : null;
}

function toolAction(tool: TranscriptToolCall): { label: string; value: string; code: boolean } | null {
  const input = inputRecord(tool.input);
  if (typeof tool.input === "string") return { label: "Input", value: tool.input, code: true };
  if (input === null) return null;

  const field = (key: string): string | null => (typeof input[key] === "string" ? (input[key] as string) : null);
  if (tool.name === "Bash" || tool.name === "bash") {
    const command = field("command");
    if (command !== null) return { label: "Command", value: command, code: true };
  }
  if (["Read", "Write", "Edit", "MultiEdit", "NotebookEdit"].includes(tool.name)) {
    const path = field("file_path") ?? field("path");
    if (path !== null) return { label: "File", value: path, code: true };
  }
  if (tool.name === "Grep" || tool.name === "Glob") {
    const pattern = field("pattern");
    const path = field("path") ?? field("glob");
    if (pattern !== null || path !== null) {
      return {
        label: tool.name === "Grep" ? "Search" : "Match",
        value: [pattern, path].filter(Boolean).join(" · "),
        code: true,
      };
    }
  }
  if (tool.name === "WebSearch") {
    const query = field("query");
    if (query !== null) return { label: "Search", value: query, code: false };
  }
  if (tool.name === "WebFetch") {
    const url = field("url");
    if (url !== null) return { label: "URL", value: url, code: true };
  }
  if (tool.name === "Task" || tool.name === "Agent") {
    const description = field("description") ?? field("name") ?? field("prompt");
    if (description !== null) return { label: "Task", value: description, code: false };
  }
  for (const [key, label] of [
    ["command", "Command"],
    ["file_path", "File"],
    ["path", "Path"],
    ["query", "Query"],
    ["pattern", "Pattern"],
    ["url", "URL"],
    ["description", "Description"],
  ]) {
    const value = field(key);
    if (value !== null)
      return { label, value, code: label === "Command" || label === "File" || label === "Path" || label === "URL" };
  }
  return null;
}

function toolRunPreview(item: TranscriptToolRun): string {
  const previews = item.tools.slice(0, 3).map((tool) => {
    const action = toolAction(tool);
    const firstLine = action?.value.split("\n")[0]?.trim();
    const summary = firstLine === undefined || firstLine === "" ? tool.name : firstLine;
    const shortSummary = summary.length > 120 ? `${summary.slice(0, 117)}…` : summary;
    return item.tools.length === 1 || firstLine === undefined || firstLine === ""
      ? shortSummary
      : `${tool.name}: ${shortSummary}`;
  });
  if (item.tools.length > 3) previews.push(`+${item.tools.length - 3} more`);
  return previews.join(" · ");
}

function toolArguments(tool: TranscriptToolCall): string | null {
  if (tool.input === null || tool.input === undefined) return null;
  return typeof tool.input === "string" ? tool.input : JSON.stringify(tool.input, null, 2);
}

export function toolStatusColor(status: string): "green" | "yellow" | "red" | "gray" {
  if (status === "complete" || status === "completed") return "green";
  if (status === "running") return "yellow";
  if (status === "error" || status === "denied" || status === "failed") return "red";
  return "gray";
}

function toolOutputLabel(tool: TranscriptToolCall): string {
  if (tool.filePreview !== undefined) return "File contents";
  if (tool.failed) return "Error output";
  if (tool.name === "Bash") return "Command output";
  return "Output";
}

function ToolRun({ item }: { item: TranscriptToolRun }): JSX.Element {
  return (
    <Stack gap="sm">
      {item.tools.map((tool, index) => {
        const action = toolAction(tool);
        const args = toolArguments(tool);
        return (
          <Paper
            key={tool.toolUseId}
            withBorder
            radius="sm"
            p="sm"
            data-tool-name={tool.name}
            data-parent-tool-use-id={tool.parentToolUseId}
          >
            <Stack gap="xs">
              <Group justify="space-between" align="center" gap="xs">
                <Group gap="xs">
                  <Text size="sm" fw={600}>
                    {tool.name}
                  </Text>
                  <Badge variant="dot" color={toolStatusColor(tool.status)}>
                    {tool.status}
                  </Badge>
                  {tool.policyDenied && (
                    <Badge color="red" variant="light">
                      Permission denied
                    </Badge>
                  )}
                </Group>
                <Text size="xs" c="dimmed">
                  {index + 1} of {item.tools.length}
                </Text>
              </Group>
              {action !== null && (
                <Stack gap={4}>
                  <Text size="xs" c="dimmed">
                    {action.label}
                  </Text>
                  {action.code ? (
                    <Code block>{action.value}</Code>
                  ) : (
                    <Text size="sm" style={{ whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}>
                      {action.value}
                    </Text>
                  )}
                </Stack>
              )}
              {tool.progress !== undefined && (
                <Text size="sm" c="dimmed">
                  {tool.progress}
                </Text>
              )}
              {tool.summary !== undefined && <Text size="sm">{tool.summary}</Text>}
              {(tool.name === "Task" || tool.name === "Agent") &&
                tool.status === "running" &&
                tool.subagentActivity !== undefined && (
                  <Paper
                    withBorder
                    radius="xs"
                    p="xs"
                    data-subagent-activity
                    data-subagent-tool-count={tool.subagentActivity.toolCallCount}
                  >
                    <Group gap="xs">
                      <Text size="xs" fw={500}>
                        Agent activity
                      </Text>
                      <Badge
                        size="xs"
                        variant="light"
                        color="blue"
                        data-subagent-latest-tool={tool.subagentActivity.latestToolName}
                      >
                        {tool.subagentActivity.latestToolName}
                      </Badge>
                      <Badge size="xs" variant="light" color="gray">
                        {tool.subagentActivity.toolCallCount} calls
                      </Badge>
                    </Group>
                    {tool.subagentActivity.model !== undefined && (
                      <Text size="xs" c="dimmed" mt={4}>
                        {tool.subagentActivity.model}
                      </Text>
                    )}
                  </Paper>
                )}
              {(tool.result !== undefined || (tool.outputImages?.length ?? 0) > 0) && (
                <Stack gap={4}>
                  {tool.filePreview !== undefined ? (
                    <Stack gap={4} data-tool-file-preview>
                      <Text size="xs" ff="monospace" c="dimmed" data-tool-file-path={tool.filePreview.path}>
                        {tool.filePreview.path}
                      </Text>
                      <div data-tool-file-content>
                        <TextBlock label={toolOutputLabel(tool)} text={tool.filePreview.contents || "(empty file)"} />
                      </div>
                    </Stack>
                  ) : tool.result !== undefined ? (
                    <TextBlock label={toolOutputLabel(tool)} text={tool.result} />
                  ) : null}
                  {tool.result === undefined && (tool.outputImages?.length ?? 0) > 0 && (
                    <Text size="xs" c="dimmed">
                      {toolOutputLabel(tool)}
                    </Text>
                  )}
                  {tool.outputImages?.map((outputImage, imageIndex) => (
                    <Image
                      key={`${outputImage.mimeType}-${imageIndex}`}
                      src={`data:${outputImage.mimeType};base64,${outputImage.data}`}
                      alt={`Tool output ${imageIndex + 1}`}
                      w={240}
                      h={180}
                      fit="contain"
                      radius="sm"
                      data-tool-output-image
                    />
                  ))}
                </Stack>
              )}
              {tool.tasks.map((task) => (
                <Paper key={task.taskId} withBorder radius="xs" p="xs" bg="var(--mantine-color-default-hover)">
                  <Group justify="space-between" align="center" gap="xs">
                    <Text size="sm" fw={500}>
                      {task.title}
                    </Text>
                    <Badge size="xs" variant="light" color={toolStatusColor(task.status)}>
                      {task.status}
                    </Badge>
                  </Group>
                  {task.detail !== undefined && (
                    <Text size="xs" c="dimmed" mt={4}>
                      {task.detail}
                    </Text>
                  )}
                </Paper>
              ))}
              {args !== null && (
                <Accordion variant="default" radius="sm">
                  <Accordion.Item value="arguments">
                    <Accordion.Control>Tool input</Accordion.Control>
                    <Accordion.Panel>
                      <ScrollArea type="auto" mah={240}>
                        <Code block>{args}</Code>
                      </ScrollArea>
                    </Accordion.Panel>
                  </Accordion.Item>
                </Accordion>
              )}
            </Stack>
          </Paper>
        );
      })}
    </Stack>
  );
}

export function FoldableDetail({ label, detail }: { label: string; detail: string }): JSX.Element {
  const [expanded, setExpanded] = useState(false);
  return (
    <Stack gap={4}>
      <UnstyledButton
        w="100%"
        mih={22}
        px={4}
        aria-label={expanded ? `Hide ${label.toLowerCase()}` : `Show ${label.toLowerCase()}`}
        aria-expanded={expanded}
        data-detail-toggle
        onClick={() => setExpanded((value) => !value)}
        style={{ display: "flex", alignItems: "center", gap: 4, minWidth: 0 }}
      >
        <Text component="span" size="xs" fw={600} aria-hidden="true">
          {expanded ? "−" : "+"}
        </Text>
        <Text component="span" size="xs" c="dimmed">
          {label}
        </Text>
      </UnstyledButton>
      {expanded && (
        <Text size="sm" style={{ whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}>
          {detail}
        </Text>
      )}
    </Stack>
  );
}

type ToolDisclosures = {
  tools: Set<string>;
  groups: Set<string>;
  setTool: (id: string, expanded: boolean) => void;
  setGroup: (ids: string[], expanded: boolean) => void;
};
const ToolDisclosureContext = createContext<ToolDisclosures | null>(null);

export function ToolDisclosureProvider({ children }: { children: ReactNode }): JSX.Element {
  const [tools, setTools] = useState(new Set<string>());
  const [groups, setGroups] = useState(new Set<string>());
  return (
    <ToolDisclosureContext.Provider
      value={{
        tools,
        groups,
        setTool: (id, expanded) =>
          setTools((previous) => {
            const next = new Set(previous);
            if (expanded) next.add(id);
            else next.delete(id);
            return next;
          }),
        setGroup: (ids, expanded) => {
          setGroups((previous) => {
            const next = new Set(previous);
            for (const id of ids) {
              if (expanded) next.add(id);
              else next.delete(id);
            }
            return next;
          });
          if (!expanded) setTools((previous) => new Set([...previous].filter((id) => !ids.includes(id))));
        },
      }}
    >
      {children}
    </ToolDisclosureContext.Provider>
  );
}

export function useToolDisclosures(): ToolDisclosures {
  const state = useContext(ToolDisclosureContext);
  if (state === null) throw new Error("Tool disclosures require a provider");
  return state;
}

export function CompactToolRun({ item }: { item: TranscriptToolRun }): JSX.Element {
  const disclosures = useToolDisclosures();
  const expanded = disclosures.tools.has(item.id);
  return (
    <Paper
      component="article"
      title={transcriptEventTime(item) ?? undefined}
      aria-label={item.tools.length === 1 ? `${item.tools[0]?.name ?? "Tool"} activity` : "Tool activity"}
      data-fold-kind="tool-run"
      data-history-sequences={item.events.map((event) => event.sequence_num).join(" ")}
      data-tool-count={item.tools.length}
      data-parent-tool-use-id={item.parentToolUseId}
      radius="sm"
      py={2}
      style={{ "--ui-disclosure-collapsed-height": "1.5rem" } as CSSProperties}
    >
      <StepLine
        title={item.tools.length === 1 ? (item.tools[0]?.name ?? "Tool") : `${item.tools.length} tools`}
        preview={toolRunPreview(item)}
        trailing={
          <>
            <Badge size="xs" variant="light" color="cyan">
              {item.tools.length}
            </Badge>
            {item.status !== "complete" && (
              <Badge size="xs" variant="dot" color={toolStatusColor(item.status)}>
                {item.status}
              </Badge>
            )}
          </>
        }
        expandable
        open={expanded}
        onOpenChange={(open) => disclosures.setTool(item.id, open)}
      >
        <Stack gap="sm">
          <ToolRun item={item} />
        </Stack>
      </StepLine>
    </Paper>
  );
}
