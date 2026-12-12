import { Stack, Text } from "@mantine/core";
import { QueryClientProvider } from "@tanstack/react-query";
import { type JSX, useState } from "react";

import { ClampedBlock } from "../../../../util/frontend/clamped_block";
import { Disclosure, DisclosureBody } from "../../../../util/frontend/disclosure";
import { RetainedDisclosureProvider } from "../../../../util/frontend/transcript/retained_disclosures";
import { type ThreadEntity, ThreadPayloadField } from "../../../history_service/api/history/history_service_pb";
import { ItemKind } from "../../../proto/event_pb";
import { ChronologicalDebugProvider, useOpenChronologicalDebug } from "../sessions/chronological_debug";
import { HistoryRowView } from "../sessions/history_row_views";
import { historyRows } from "../sessions/history_rows";
import { revealEvidenceOnTap } from "../sessions/thread_evidence";
import { testEntity, testItem } from "../sessions/testing/entity";
import { reference, serving } from "../sessions/testing/state";
import { ThreadSyncContext } from "../sessions/thread_sync";
import { createAppQueryClient } from "../transport/query";
import { shellCallFixtureData, type ShellCallFixtureName } from "./shell_call_data";
import { IDLE_THREAD } from "./thread_ids";

function HistoryRowVisual({
  width,
  entities,
  bodies,
}: {
  width: number;
  entities: ThreadEntity[];
  bodies: ReadonlyMap<string, string>;
}): JSX.Element {
  const [client] = useState(createAppQueryClient);
  const [row] = historyRows(entities);
  return (
    <QueryClientProvider client={client}>
      <ChronologicalDebugProvider threadId={IDLE_THREAD}>
        <ThreadSyncContext.Provider value={serving(bodies)}>
          <RetainedDisclosureProvider>
            <div style={{ width, marginInline: "auto", overflowY: "auto", scrollbarGutter: "stable" }}>
              {/* Keep the shell's side gutters and leave room for the keyboard focus outline. */}
              {/* VirtualizedHistory owns this delegated handler in the app; keep it around the isolated row. */}
              <div data-testid="history-row-frame" onClick={revealEvidenceOnTap} style={{ padding: "6px 16px" }}>
                <div data-testid="history-row">
                  <HistoryRowView threadId={IDLE_THREAD} row={row} live={() => true} />
                </div>
              </div>
            </div>
          </RetainedDisclosureProvider>
        </ThreadSyncContext.Provider>
      </ChronologicalDebugProvider>
    </QueryClientProvider>
  );
}

export function MessageVisual({
  width,
  author,
  text,
  streaming = true,
}: {
  width: number;
  author: "user" | "assistant";
  text: string;
  streaming?: boolean;
}): JSX.Element {
  const message =
    author === "user"
      ? testEntity(1, {
          case: "confirmedInput",
          value: {
            harnessMessageId: "test-entity-1",
            inputRef: reference("test-entity-1", ThreadPayloadField.CONFIRMED_INPUT),
          },
        })
      : testItem(1, ItemKind.ASSISTANT_TEXT, streaming ? { completion: { case: undefined } } : {}, {
          textRef: reference("test-entity-1", ThreadPayloadField.TEXT),
        });
  const field = author === "user" ? "confirmed_input" : "text";
  return <HistoryRowVisual width={width} entities={[message]} bodies={new Map([[`test-entity-1:${field}`, text]])} />;
}

/** Consecutive reasoning bodies group through the same historyRows logic as a full thread. */
export function ReasoningVisual({
  width,
  steps,
}: {
  width: number;
  steps: (
    | string
    | {
        tool: string;
        arguments: string | Record<string, string>;
        output?: string;
        failed?: boolean;
        complete?: boolean;
      }
  )[];
}): JSX.Element {
  const bodies = new Map<string, string>();
  const entities = steps.map((step, index) => {
    const cursor = index + 1;
    const id = `test-entity-${cursor}`;
    if (typeof step === "string") {
      bodies.set(`${id}:text`, step);
      return testItem(cursor, ItemKind.REASONING, {}, { textRef: reference(id, ThreadPayloadField.TEXT) });
    }
    bodies.set(`${id}:arguments`, typeof step.arguments === "string" ? step.arguments : JSON.stringify(step.arguments));
    if (step.output !== undefined) bodies.set(`${id}:output`, step.output);
    return testItem(
      cursor,
      ItemKind.TOOL_CALL,
      {
        toolName: step.tool,
        completion:
          step.complete === false ? { case: undefined } : { case: "tool", value: { succeeded: step.failed !== true } },
      },
      {
        argumentsRef: reference(id, ThreadPayloadField.ARGUMENTS),
        outputRef: step.output === undefined ? undefined : reference(id, ThreadPayloadField.OUTPUT),
      }
    );
  });
  return <HistoryRowVisual width={width} entities={entities} bodies={bodies} />;
}

/** One mixed run with a streaming badge and a nested tool control, without a virtualized thread. */
export function ToolRunVisual({ width }: { width: number }): JSX.Element {
  const entities = [
    testItem(
      1,
      ItemKind.TOOL_CALL,
      { toolName: "Bash", completion: { case: "tool", value: { succeeded: true } } },
      {
        argumentsRef: reference("test-entity-1", ThreadPayloadField.ARGUMENTS),
        outputRef: reference("test-entity-1", ThreadPayloadField.OUTPUT),
      }
    ),
    testItem(2, ItemKind.REASONING, {}, { textRef: reference("test-entity-2", ThreadPayloadField.TEXT) }),
    testItem(
      3,
      ItemKind.TOOL_CALL,
      { toolName: "Bash", completion: { case: undefined } },
      { argumentsRef: reference("test-entity-3", ThreadPayloadField.ARGUMENTS) }
    ),
  ];
  const bodies = new Map([
    ["test-entity-1:arguments", JSON.stringify({ command: "git status --short", description: "Check local changes" })],
    ["test-entity-1:output", " M README.md"],
    ["test-entity-2:text", "The changes are ready to review."],
    ["test-entity-3:arguments", JSON.stringify({ command: "git diff --stat" })],
  ]);
  return <HistoryRowVisual width={width} entities={entities} bodies={bodies} />;
}

export type ShellCallVisualStep = ShellCallFixtureName | "reasoning";

export function ShellCallVisual({ width, steps }: { width: number; steps: ShellCallVisualStep[] }): JSX.Element {
  const calls = shellCallFixtureData();
  const visualSteps = steps.map((step) => {
    if (step === "reasoning") {
      return "The containers are up, so the holdings query is next.";
    }

    const call = calls[step];
    return {
      tool: call.tool,
      arguments: call.arguments,
      output: call.output,
      failed: call.failed,
      complete: call.complete,
    };
  });
  return <ReasoningVisual width={width} steps={visualSteps} />;
}

const ABOVE_COPY = Array.from(
  { length: 4 },
  (_, index) =>
    `This content comes before the disclosure block. It provides enough page context to see the header approach the top. Paragraph ${index + 1}.`
);

const LONG_COPY = Array.from(
  { length: 20 },
  (_, index) =>
    `This is sample content inside a reusable disclosure. It is long enough to scroll through while keeping the section heading available. Paragraph ${index + 1}.`
);

const FOLLOWING_COPY = Array.from(
  { length: 24 },
  (_, index) =>
    `This content follows the disclosure block. It shows where the sticky heading stops and normal page content continues. Paragraph ${index + 1}.`
);

const NESTED_COPY = Array.from(
  { length: 16 },
  (_, index) =>
    `This is sample content inside the nested disclosure. Scroll through it to see the nested heading stack below its parent. Paragraph ${index + 1}.`
);

const NESTED_FOLLOWING_COPY = Array.from(
  { length: 16 },
  (_, index) =>
    `This content follows the nested disclosure while remaining inside its parent section. Paragraph ${index + 1}.`
);

const OUTSIDE_COPY = Array.from(
  { length: 32 },
  (_, index) => `This content follows the disclosure block in normal page flow. Paragraph ${index + 1}.`
);

const TOOL_OUTPUT = Array.from(
  { length: 20 },
  (_, index) => `Result row ${index + 1}: matching files and relevant source locations returned by the tool call.`
);

const TOOL_OUTPUT_BEFORE_COPY = Array.from(
  { length: 4 },
  (_, index) =>
    `The tool call is preparing to show its output. This copy lets the reader reach the nested heading. Paragraph ${index + 1}.`
);

const TOOL_OUTPUT_FOLLOWING_COPY = Array.from(
  { length: 10 },
  (_, index) =>
    `The tool call continues after its output disclosure. This text shows where the output heading releases. Paragraph ${index + 1}.`
);

const WRAPPED_OUTER_TITLE = "Assistant turn: planning, reasoning, and coordinating several tool calls";
const WRAPPED_INNER_TITLE = "Tool call: searching the workspace and reviewing the matching source files";

function Summary({ title }: { title: string }): JSX.Element {
  return (
    <Stack gap={2}>
      <Text size="sm">{title}</Text>
      <Text size="xs" c="dimmed">
        Optional supporting text
      </Text>
    </Stack>
  );
}

/** An app-free phone specimen for the shared Disclosure's Control, Panel, and nested stack behavior. */
export interface DisclosureVisualProps {
  nested?: boolean;
  short?: boolean;
  open?: boolean;
  wrappedHeadings?: boolean;
  toolOutput?: boolean;
  outputOpen?: boolean;
  beforeOutput?: boolean;
  afterOutput?: boolean;
  followingSection?: boolean;
}

export function DisclosureVisual({
  nested = false,
  short = false,
  open = true,
  wrappedHeadings = false,
  toolOutput = false,
  outputOpen = true,
  beforeOutput = true,
  afterOutput = true,
  followingSection = false,
}: DisclosureVisualProps): JSX.Element {
  const aboveCopy = short ? ABOVE_COPY.slice(0, 1) : ABOVE_COPY;
  const outsideCopy = short ? OUTSIDE_COPY.slice(0, 1) : OUTSIDE_COPY;
  const outerTitle = wrappedHeadings ? WRAPPED_OUTER_TITLE : "Outer section";
  const innerTitle = wrappedHeadings ? WRAPPED_INNER_TITLE : "Nested section";

  return (
    <main
      id="shot"
      style={{
        position: "fixed",
        top: 0,
        left: "50%",
        transform: "translateX(-50%)",
        width: "100%",
        maxWidth: "26rem",
        height: "100dvh",
        marginInline: "auto",
        overflow: "hidden",
        background: "var(--mantine-color-body)",
      }}
    >
      <div
        data-disclosure-demo-scroll
        style={{
          boxSizing: "border-box",
          position: "absolute",
          inset: 0,
          overflowY: "auto",
          padding: "0 var(--mantine-spacing-md) var(--mantine-spacing-md)",
        }}
      >
        <Stack gap="md">
          {aboveCopy.map((paragraph, index) => (
            <Text key={index} component="p" size="sm" m={0} pt={index === 0 ? "md" : undefined}>
              {paragraph}
            </Text>
          ))}

          {nested ? (
            <>
              <Disclosure
                className="demo-outer"
                summary={<Summary title={outerTitle} />}
                summaryAside={
                  <Text component="span" size="xs" c="dimmed">
                    3 steps
                  </Text>
                }
                defaultOpen
              >
                <DisclosureBody>
                  <Stack gap="md">
                    <Text component="p" data-demo-target="outer-paragraph" size="sm" m={0}>
                      This outer panel contains nested reasoning and tool-call disclosures.
                    </Text>
                  </Stack>
                </DisclosureBody>
                <Disclosure
                  className="demo-inner"
                  summary={<Summary title={innerTitle} />}
                  summaryAside={
                    <Text component="span" size="xs" c="dimmed">
                      Complete
                    </Text>
                  }
                  defaultOpen
                >
                  {toolOutput ? (
                    <>
                      {beforeOutput && (
                        <DisclosureBody>
                          <Stack gap="md">
                            {TOOL_OUTPUT_BEFORE_COPY.map((paragraph, index) => (
                              <Text
                                key={index}
                                component="p"
                                data-demo-target={index === 3 ? "before-output" : undefined}
                                size="sm"
                                m={0}
                              >
                                {paragraph}
                              </Text>
                            ))}
                          </Stack>
                        </DisclosureBody>
                      )}
                      <Disclosure
                        className="demo-output"
                        summary={<Summary title="Tool output" />}
                        summaryAside={
                          <Text component="span" size="xs" c="dimmed">
                            20 results
                          </Text>
                        }
                        defaultOpen={outputOpen}
                      >
                        <ClampedBlock maxHeightRem={8} expansion={[true, () => undefined]} stickyCollapse={false}>
                          <Stack gap="md">
                            {TOOL_OUTPUT.map((paragraph, index) => (
                              <Text
                                key={index}
                                component="p"
                                data-demo-target={index === 6 ? "output-paragraph" : undefined}
                                size="sm"
                                m={0}
                              >
                                {paragraph}
                              </Text>
                            ))}
                          </Stack>
                        </ClampedBlock>
                      </Disclosure>
                      {afterOutput && (
                        <DisclosureBody>
                          <Stack gap="md">
                            {TOOL_OUTPUT_FOLLOWING_COPY.map((paragraph, index) => (
                              <Text
                                key={index}
                                component="p"
                                data-demo-target={index === 4 ? "following-output" : undefined}
                                size="sm"
                                m={0}
                              >
                                {paragraph}
                              </Text>
                            ))}
                          </Stack>
                        </DisclosureBody>
                      )}
                    </>
                  ) : (
                    <DisclosureBody>
                      <Stack gap="md">
                        {NESTED_COPY.map((paragraph, index) => (
                          <Text
                            key={index}
                            component="p"
                            data-demo-target={index === 6 ? "nested-paragraph" : undefined}
                            size="sm"
                            m={0}
                          >
                            {paragraph}
                          </Text>
                        ))}
                      </Stack>
                    </DisclosureBody>
                  )}
                </Disclosure>
                <DisclosureBody>
                  <Stack gap="md">
                    {NESTED_FOLLOWING_COPY.map((paragraph, index) => (
                      <Text
                        key={index}
                        component="p"
                        data-demo-target={index === 5 ? "following-nested" : undefined}
                        size="sm"
                        m={0}
                      >
                        {paragraph}
                      </Text>
                    ))}
                  </Stack>
                </DisclosureBody>
              </Disclosure>
              <Stack gap="md">
                {outsideCopy.map((paragraph, index) => (
                  <Text
                    key={index}
                    component="p"
                    data-demo-target={index === 5 ? "following-outer" : undefined}
                    size="sm"
                    m={0}
                  >
                    {paragraph}
                  </Text>
                ))}
              </Stack>
            </>
          ) : (
            <>
              <Disclosure className="demo-main" summary={<Summary title="Section details" />} defaultOpen={open}>
                {short ? (
                  <DisclosureBody>
                    <Text size="sm">
                      This short panel fits in the viewport, so its Control stays in normal document flow.
                    </Text>
                  </DisclosureBody>
                ) : (
                  <DisclosureBody>
                    <Stack gap="md">
                      {LONG_COPY.map((paragraph, index) => (
                        <Text
                          key={index}
                          component="p"
                          data-demo-target={index === 6 ? "long-paragraph" : undefined}
                          size="sm"
                          m={0}
                        >
                          {paragraph}
                        </Text>
                      ))}
                    </Stack>
                  </DisclosureBody>
                )}
              </Disclosure>
              <Stack gap="md">
                {(followingSection ? FOLLOWING_COPY : outsideCopy).map((paragraph, index) => (
                  <Text
                    key={index}
                    component="p"
                    data-demo-target={followingSection && index === 5 ? "following-disclosure" : undefined}
                    size="sm"
                    m={0}
                  >
                    {paragraph}
                  </Text>
                ))}
              </Stack>
            </>
          )}
        </Stack>
      </div>
    </main>
  );
}

export function DebugHistoryTrigger(): JSX.Element {
  const open = useOpenChronologicalDebug();
  return <button onClick={() => open()}>Debug history</button>;
}
