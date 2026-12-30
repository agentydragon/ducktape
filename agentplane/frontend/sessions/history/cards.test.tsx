// @vitest-environment happy-dom
import {
  SessionViewPayloadField,
  SessionViewCommandOutcome,
  type SessionViewItemSchema,
  type SessionViewEntity,
} from "../../../history_service/api/history_service_pb";

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { act } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { cleanupMounted, mountWithMantine, renderWithMantine } from "../../../../util/frontend/testing/react";
import { Operation } from "../../../proto/command_pb";
import { EventSchema, ItemKind, RecoveryDisposition, TurnStatus } from "../../../proto/event_pb";
import { RetainedDisclosureProvider } from "../../../../util/frontend/transcript/retained_disclosures";
import { EntityCard } from "./cards";
import { testItem } from "../testing/entity";
import { badgeLabels, entity, reference, serving, toggle } from "../testing/state";
import { SessionHistorySyncContext } from "./sync_context";

afterEach(cleanupMounted);

function renderCard(
  card: SessionViewEntity,
  bodies: Record<string, string>,
  live = false,
  stopped: ReadonlyMap<string, () => void> = new Map()
): Promise<HTMLDivElement> {
  return renderWithMantine(
    <SessionHistorySyncContext.Provider value={serving(new Map(Object.entries(bodies)), stopped)}>
      <RetainedDisclosureProvider>
        {/* The history's row carries the anchor; a card renders inside it. */}
        <div data-session-anchor={card.cursor.toString()}>
          <EntityCard sessionId="test-session" entity={card} live={live} />
        </div>
      </RetainedDisclosureProvider>
    </SessionHistorySyncContext.Provider>
  );
}

type Observation = MessageInitShape<typeof EventSchema>["observation"];

function renderLifecycle(event: Observation): Promise<HTMLDivElement> {
  return renderCard(entity({ case: "lifecycle", value: { event: create(EventSchema, { observation: event }) } }), {});
}

async function disclose(container: HTMLElement, summary: string): Promise<void> {
  const control = [...container.querySelectorAll(".ui-disclosure-summary")].find(
    (element) => element.textContent === summary
  );
  if (!control) throw new Error(`no ${summary} disclosure`);
  await toggle(control);
}

const PROSE = "Run **every** test\n- first";

describe("recovery presentation", () => {
  it.each<[MessageInitShape<typeof SessionViewItemSchema>["completion"], string[]]>([
    [{ case: undefined }, ["Interrupted"]],
    [{ case: "text", value: {} }, []],
  ])("badges retained text that completed as %j with %j", async (completion, badges) => {
    const container = await renderCard(
      testItem(
        1,
        ItemKind.ASSISTANT_TEXT,
        { completion, recovery: RecoveryDisposition.RETAINED },
        { textRef: reference("test-entity-1", SessionViewPayloadField.TEXT) }
      ),
      { "test-entity-1:text": "Remember the name in the margin" }
    );
    expect(container.textContent).toContain("Remember the name in the margin");
    expect(badgeLabels(container)).toEqual(badges);
  });

  it("collapses discarded text and preserves it behind a disclosure", async () => {
    const container = await renderCard(
      testItem(
        1,
        ItemKind.ASSISTANT_TEXT,
        { completion: { case: undefined }, recovery: RecoveryDisposition.ABSENT },
        { textRef: reference("test-entity-1", SessionViewPayloadField.TEXT) }
      ),
      { "test-entity-1:text": "The seam widened." }
    );
    expect(container.textContent).not.toContain("The seam widened.");
    await disclose(container, "Discarded output (not retained in model context)");
    expect(container.textContent).toContain("The seam widened.");
    expect(container.querySelector('[aria-label="Not retained in context"]')).not.toBeNull();
    expect(container.querySelector('[aria-label="Interrupted"]')).not.toBeNull();
  });

  it("shows unknown retention and its reason without hiding the observed text", async () => {
    const container = await renderCard(
      testItem(
        1,
        ItemKind.ASSISTANT_TEXT,
        {
          completion: { case: undefined },
          recovery: RecoveryDisposition.UNKNOWN,
          recoveryReason: "The harness history could not be inspected.",
        },
        { textRef: reference("test-entity-1", SessionViewPayloadField.TEXT) }
      ),
      { "test-entity-1:text": "The bells were ringing." }
    );
    expect(container.textContent).toContain("The bells were ringing.");
    expect(container.textContent).toContain("The harness history could not be inspected.");
    expect(container.querySelector('[aria-label="Retention unknown"]')).not.toBeNull();
  });

  async function renderMixedOutput(marked: boolean) {
    const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=";
    const container = await renderCard(
      testItem(
        1,
        ItemKind.TOOL_CALL,
        {
          toolName: "Read",
          outputPartsJson: marked,
          completion: { case: "tool", value: { succeeded: true } },
        },
        { outputRef: reference("test-entity-1", SessionViewPayloadField.OUTPUT) }
      ),
      {
        "test-entity-1:output": JSON.stringify([
          { text: "before" },
          { png },
          { png: "https://example.com" },
          { text: "after" },
        ]),
      }
    );
    await toggle(container.querySelector(".ui-disclosure-summary")!);
    return { container, png };
  }

  it("renders only the embedded PNG between the marked text parts", async () => {
    const { container, png } = await renderMixedOutput(true);
    const images = container.querySelectorAll("img");
    expect(images).toHaveLength(1);
    expect(images[0].getAttribute("src")).toBe("data:image/png;base64," + png);
    expect(images[0].previousElementSibling?.textContent).toContain("before");
    expect(container.textContent).toContain("after");
  });

  it("keeps unmarked JSON as literal tool output", async () => {
    const { container, png } = await renderMixedOutput(false);
    expect(container.querySelector("img")).toBeNull();
    expect(container.textContent).toContain(png);
  });

  it("labels revised content as continuation, without inventing a tool outcome", async () => {
    const container = await renderCard(
      testItem(
        1,
        ItemKind.TOOL_CALL,
        {
          toolName: "Bash",
          completion: { case: undefined },
          recovery: RecoveryDisposition.REVISED,
        },
        { outputRef: reference("test-entity-1", SessionViewPayloadField.OUTPUT) }
      ),
      { "test-entity-1:output": "aborted" }
    );
    expect(badgeLabels(container).sort()).toEqual(["Interrupted", "Revised for continuation"]);
    await toggle(container.querySelector(".ui-disclosure-summary")!);
    expect(container.textContent).toContain("Recovery content does not establish a tool execution outcome.");
    expect(container.textContent).toContain("Continuation output");
    expect(container.textContent).toContain("aborted");
    expect(badgeLabels(container).sort()).toEqual(["Interrupted", "Revised for continuation"]);
    expect(container.querySelector('[aria-label="Revised for continuation"]')?.textContent).toBe("Revised");
  });

  it("badges a revised tool call that did succeed only as revised", async () => {
    const container = await renderCard(
      testItem(
        1,
        ItemKind.TOOL_CALL,
        {
          toolName: "Bash",
          completion: { case: "tool", value: { succeeded: true } },
          recovery: RecoveryDisposition.REVISED,
        },
        { outputRef: reference("test-entity-1", SessionViewPayloadField.OUTPUT) }
      ),
      { "test-entity-1:output": "Created report.txt" }
    );
    expect(badgeLabels(container)).toEqual(["Revised for continuation"]);
    await toggle(container.querySelector(".ui-disclosure-summary")!);
    expect(badgeLabels(container)).toEqual(["Revised for continuation"]);
  });

  it("preserves a successful execution result when its context was discarded", async () => {
    const container = await renderCard(
      testItem(
        1,
        ItemKind.TOOL_CALL,
        {
          toolName: "Bash",
          completion: { case: "tool", value: { succeeded: true } },
          recovery: RecoveryDisposition.ABSENT,
        },
        { outputRef: reference("test-entity-1", SessionViewPayloadField.OUTPUT) }
      ),
      { "test-entity-1:output": "Created report.txt" }
    );
    await disclose(container, "Bash: discarded context (not retained in model context)");
    expect(container.textContent).toContain("does not undo tool side effects");
    expect(badgeLabels(container)).toEqual(["Not retained in context"]);
    expect(container.textContent).toContain("Created report.txt");
  });
});

// A recovery marks everything in the last turn, so most of what it marks is retained and finished:
// that is the ordinary case, and says nothing.
describe("an item the recovery left as it was", () => {
  // The containers a card puts status badges in, which take their margin or gap even when empty.
  const blankStatusWrappers = (container: HTMLElement): Element[] =>
    [...container.querySelectorAll(".mantine-Group-root, .transcript-step-trailing")].filter(
      (wrapper) => wrapper.childElementCount === 0
    );
  const bodies = {
    "test-entity-1:text": "Kept in context",
    "test-entity-1:arguments": JSON.stringify({ command: "ls" }),
    "test-entity-1:output": "test-output",
  };

  it.each([
    ["assistant text", ItemKind.ASSISTANT_TEXT],
    ["reasoning step", ItemKind.REASONING],
  ])("gives retained, finished %s no badge and no row for one", async (_, kind) => {
    const container = await renderCard(
      testItem(
        1,
        kind,
        { recovery: RecoveryDisposition.RETAINED },
        { textRef: reference("test-entity-1", SessionViewPayloadField.TEXT) }
      ),
      bodies
    );
    expect(container.textContent).toContain("Kept in context");
    expect(badgeLabels(container)).toEqual([]);
    expect(blankStatusWrappers(container)).toEqual([]);
  });

  it("gives a retained tool call that succeeded no badge, folded or open, and no slot for one", async () => {
    const container = await renderCard(
      testItem(
        1,
        ItemKind.TOOL_CALL,
        {
          toolName: "Bash",
          completion: { case: "tool", value: { succeeded: true } },
          recovery: RecoveryDisposition.RETAINED,
        },
        {
          argumentsRef: reference("test-entity-1", SessionViewPayloadField.ARGUMENTS),
          outputRef: reference("test-entity-1", SessionViewPayloadField.OUTPUT),
        }
      ),
      bodies
    );
    expect(badgeLabels(container)).toEqual([]);
    expect(blankStatusWrappers(container)).toEqual([]);

    await toggle(container.querySelector(".ui-disclosure-summary")!);
    expect(container.textContent).toContain("test-output");
    expect(badgeLabels(container)).toEqual([]);
    expect(blankStatusWrappers(container)).toEqual([]);
  });

  it("still badges a retained tool call that failed", async () => {
    const container = await renderCard(
      testItem(
        1,
        ItemKind.TOOL_CALL,
        {
          toolName: "Bash",
          completion: { case: "tool", value: { succeeded: false } },
          recovery: RecoveryDisposition.RETAINED,
        },
        {
          argumentsRef: reference("test-entity-1", SessionViewPayloadField.ARGUMENTS),
          outputRef: reference("test-entity-1", SessionViewPayloadField.OUTPUT),
        }
      ),
      bodies
    );
    await toggle(container.querySelector(".ui-disclosure-summary")!);
    expect(badgeLabels(container)).toEqual(["Failed"]);
  });
});

function toolEntity(toolName: string): SessionViewEntity {
  return entity({
    case: "item",
    value: {
      kind: ItemKind.TOOL_CALL,
      toolName: toolName,
      completion: { case: "tool", value: { succeeded: true } },
      recovery: undefined,
      recoveryReason: undefined,
      argumentsRef: reference("test-tool", SessionViewPayloadField.ARGUMENTS),
      outputRef: reference("test-tool", SessionViewPayloadField.OUTPUT),
    },
  });
}

/** A completed tool call whose arguments and output are the given values. */
function renderTool(toolName: string, args: unknown, output = "test-output"): Promise<HTMLDivElement> {
  return renderCard(toolEntity(toolName), {
    "test-tool:arguments": JSON.stringify(args),
    "test-tool:output": output,
  });
}

const lineOf = (container: HTMLElement): string | undefined =>
  container.querySelector(".transcript-step-preview")?.textContent ?? undefined;

describe("reasoning step marks", () => {
  const reasoningStep = (state: MessageInitShape<typeof SessionViewItemSchema>): SessionViewEntity =>
    entity({
      case: "item",
      value: {
        kind: ItemKind.REASONING,
        toolName: "",
        completion: { case: undefined },
        recovery: undefined,
        recoveryReason: undefined,
        ...state,
        textRef: reference("test-reasoning", SessionViewPayloadField.TEXT),
      },
    });
  const bodies = { "test-reasoning:text": "Weighing the next step." };

  it.each([
    [true, "Streaming", true],
    [false, "Incomplete", false],
  ])(
    "marks an unfinished step (live: %s) by its title, with no badge row above the line",
    async (live, label, breathes) => {
      const container = await renderCard(reasoningStep({}), bodies, live);
      const title = container.querySelector(".transcript-step-title")!;
      expect(title.textContent).toBe("Reasoning");
      expect(title.getAttribute("style")).toContain("blue");
      expect(title.getAttribute("title")).toBe(label);
      expect(title.classList.contains("transcript-step-title--streaming")).toBe(breathes);
      expect(container.querySelector(`[aria-label="${label}"]`)).toBeNull();
    }
  );

  it("leaves a finished step in the dimmed title", async () => {
    const container = await renderCard(reasoningStep({ completion: { case: "text", value: {} } }), bodies);
    expect(container.querySelector(".transcript-step-title")?.getAttribute("style")).not.toContain("blue");
  });

  it("leaves an interrupted step to its own badges, which the title has no mark for", async () => {
    const container = await renderCard(reasoningStep({ recovery: RecoveryDisposition.RETAINED }), bodies);
    expect(container.querySelector('[aria-label="Interrupted"]')).not.toBeNull();
    expect(container.querySelector(".transcript-step-title")?.getAttribute("style")).not.toContain("blue");
  });
});

describe("tool call rows", () => {
  const COMMAND = "docker ps --all\n  --format '{{.Names}}'";

  it("folds a Claude Bash call to the line the model wrote for it, and draws nothing else", async () => {
    const container = await renderTool("Bash", { command: COMMAND, description: "List every container" });
    expect(container.querySelector(".transcript-step-title")?.textContent).toBe("Bash");
    expect(lineOf(container)).toBe("List every container");
    expect(container.querySelector(".ui-code-block")).toBeNull();
    expect(container.querySelector(".ui-code-inline")).toBeNull();
    expect(container.textContent).not.toContain("test-output");
  });

  it("folds a Bash call with no description to its command on one line, as highlighted shell", async () => {
    const container = await renderTool("Bash", { command: `set -e\n${COMMAND}` });
    expect(lineOf(container)).toBe("set -e docker ps --all --format '{{.Names}}'");
    expect(container.querySelector(".transcript-step-preview .ui-code-inline .ui-tok-keyword")?.textContent).toBe(
      "set"
    );
  });

  it("folds Codex's command to the script it ran, without the shell that ran it", async () => {
    const container = await renderTool("commandExecution", {
      command: String.raw`/bin/bash -lc "echo \"test-script\""`,
      cwd: "/test-workspace",
    });
    expect(container.querySelector(".transcript-step-title")?.textContent).toBe("Shell");
    expect(lineOf(container)).toBe('echo "test-script"');
  });

  it("shows Codex's invocation and working directory in monospace above the command", async () => {
    const container = await renderTool("commandExecution", {
      command: String.raw`/bin/bash -lc "echo test"`,
      cwd: "/test-workspace",
    });
    await toggle(container.querySelector(".ui-disclosure-summary")!);

    const controls = container.querySelector(".transcript-step-controls")!;
    expect(controls.textContent).toContain("Run with");
    expect(controls.textContent).toContain("cwd");
    expect([...controls.querySelectorAll(".ui-code-inline")].map((code) => code.textContent)).toEqual([
      "/bin/bash -lc",
      "/test-workspace",
    ]);
    expect(controls.querySelector('input[aria-label="Show raw arguments and output"]')).not.toBeNull();
  });

  it("opens to the command as shell and the output, with the model's reason and how it ran", async () => {
    const container = await renderTool(
      "Bash",
      { command: COMMAND, description: "List every container", timeout: 5000 },
      "test-container\n"
    );
    await toggle(container.querySelector(".ui-disclosure-summary")!);
    expect(container.textContent).toContain("List every container");
    expect(container.textContent).toContain("Timeout 5000 ms");
    const [command, output] = [...container.querySelectorAll(".ui-code-block")].map((block) =>
      [...block.querySelectorAll(".cm-line")].map((line) => line.textContent ?? "").join("\n")
    );
    expect(command).toBe(COMMAND);
    expect(output).toBe("test-container");
    expect(container.textContent).not.toContain('"command"');
  });

  it("shows pretty shell arguments and output, then preserves both recorded payloads in Raw", async () => {
    const recordedArguments = '{ "description": "List files", "command": "ls" }';
    const recordedOutput = '{\n  "ok": true\n}\n';
    const container = await renderCard(toolEntity("Bash"), {
      "test-tool:arguments": recordedArguments,
      "test-tool:output": recordedOutput,
    });
    expect(container.querySelector('input[type="checkbox"]')).toBeNull();
    await toggle(container.querySelector(".ui-disclosure-summary")!);
    // In the disclosed content, outside the sticky summary and above the details.
    const raw = container.querySelector<HTMLInputElement>(
      '.transcript-step-details .transcript-step-controls input[aria-label="Show raw arguments and output"]'
    )!;
    expect(raw.type).toBe("checkbox");
    const codeBlocks = () => [...container.querySelectorAll(".ui-code-block")];
    const codeText = (block: Element) =>
      [...block.querySelectorAll(".cm-line")].map((line) => line.textContent ?? "").join("\n");
    expect(codeText(codeBlocks()[0]!)).toBe("ls");
    expect(codeText(codeBlocks()[1]!)).toBe('{\n  "ok": true\n}');

    await act(async () => raw.click());
    expect(codeText(codeBlocks()[0]!)).toBe(recordedArguments);
    expect(codeText(codeBlocks()[1]!)).toBe(recordedOutput);

    await act(async () => raw.click());
    expect(codeText(codeBlocks()[0]!)).toBe("ls");
    expect(codeText(codeBlocks()[1]!)).toBe('{\n  "ok": true\n}');
  });

  it("folds any other tool to its arguments' JSON, which is all it can open to", async () => {
    const container = await renderTool("Read", { file_path: "test-file" });
    expect(container.querySelector(".transcript-step-title")?.textContent).toBe("Read");
    expect(lineOf(container)).toBe('{"file_path":"test-file"}');
    await toggle(container.querySelector(".ui-disclosure-summary")!);
    expect(container.querySelector('input[type="checkbox"]')).toBeNull();
  });

  it("draws a Bash call it could not show whole as its JSON, with nothing to switch", async () => {
    const container = await renderTool("Bash", { command: "ls", test_extra: true });
    await toggle(container.querySelector(".ui-disclosure-summary")!);
    expect(container.querySelector(".ui-code-block")?.textContent).toContain('"test_extra":true');
    expect(container.querySelector('input[type="checkbox"]')).toBeNull();
  });

  it("marks a failed call by its title in red while folded, and by a badge once opened", async () => {
    const container = await renderCard(
      entity({
        case: "item",
        value: {
          kind: ItemKind.TOOL_CALL,
          toolName: "Bash",
          completion: { case: "tool", value: { succeeded: false } },
          recovery: undefined,
          recoveryReason: undefined,
          outputRef: reference("test-tool", SessionViewPayloadField.OUTPUT),
        },
      }),
      { "test-tool:output": "test-failure" }
    );
    const title = container.querySelector(".transcript-step-title")!;
    expect(title.getAttribute("style")).toContain("red");
    expect(title.getAttribute("title")).toBe("Failed");
    expect(container.querySelector('[aria-label="Failed"]')).toBeNull();

    await toggle(container.querySelector(".ui-disclosure-summary")!);
    expect(container.querySelector(".transcript-step-title")?.getAttribute("style")).not.toContain("red");
    expect(container.querySelector('[aria-label="Failed"]')).not.toBeNull();
  });

  it.each([
    [true, "Streaming", true],
    [false, "Incomplete", false],
  ])(
    "marks a call still unfinished (live: %s) by a blue title while folded, and by a badge once opened",
    async (live, label, breathes) => {
      const container = await renderCard(
        entity({
          case: "item",
          value: {
            kind: ItemKind.TOOL_CALL,
            toolName: "Bash",
            completion: { case: undefined },
            recovery: undefined,
            recoveryReason: undefined,
            outputRef: reference("test-tool", SessionViewPayloadField.OUTPUT),
          },
        }),
        { "test-tool:output": "test-partial" },
        live
      );
      const title = () => container.querySelector(".transcript-step-title")!;
      expect(title().getAttribute("style")).toContain("blue");
      expect(title().getAttribute("title")).toBe(label);
      // Only a call something is working on breathes.
      expect(title().classList.contains("transcript-step-title--streaming")).toBe(breathes);
      expect(container.querySelector(`[aria-label="${label}"]`)).toBeNull();

      await toggle(container.querySelector(".ui-disclosure-summary")!);
      expect(title().getAttribute("style")).not.toContain("blue");
      expect(title().classList.contains("transcript-step-title--streaming")).toBe(false);
      expect(container.querySelector(`[aria-label="${label}"]`)).not.toBeNull();
    }
  );

  it("leaves a call that went well in the dimmed title every line has", async () => {
    const container = await renderTool("Bash", { command: "ls" });
    expect(container.querySelector(".transcript-step-title")?.getAttribute("style")).not.toContain("red");
    expect(container.querySelector(".transcript-step-title")?.getAttribute("title")).toBeNull();
  });

  it("keeps a call's open state and Raw where the reader left them when its row leaves the DOM", async () => {
    const bodies = new Map([
      ["test-tool:arguments", JSON.stringify({ command: "ls" })],
      ["test-tool:output", "test-output"],
    ]);
    // One provider throughout, as the Session has: only the row mounts and unmounts.
    const show = (visible: boolean) => (
      <SessionHistorySyncContext.Provider value={serving(bodies)}>
        <RetainedDisclosureProvider>
          {visible && <EntityCard sessionId="test-session" entity={toolEntity("Bash")} live={false} />}
        </RetainedDisclosureProvider>
      </SessionHistorySyncContext.Provider>
    );
    const { container, rerender } = await mountWithMantine(show(true));
    await toggle(container.querySelector(".ui-disclosure-summary")!);
    await act(async () => container.querySelector<HTMLInputElement>('input[type="checkbox"]')!.click());

    await rerender(show(false));
    expect(container.querySelector(".ui-disclosure")).toBeNull();
    await rerender(show(true));
    expect(container.querySelector(".ui-disclosure-summary")?.getAttribute("aria-expanded")).toBe("true");
    expect(container.querySelector<HTMLInputElement>('input[type="checkbox"]')?.checked).toBe(true);
  });
});

describe("a row whose body stopped loading", () => {
  const reasoning = entity({
    case: "item",
    value: {
      kind: ItemKind.REASONING,
      toolName: "",
      completion: { case: "text", value: {} },
      recovery: undefined,
      recoveryReason: undefined,
      textRef: reference("test-reasoning", SessionViewPayloadField.TEXT),
    },
  });

  it.each([
    ["reasoning step", reasoning, {}, "test-reasoning:text"],
    ["tool call", toolEntity("Bash"), { "test-tool:output": "test-output" }, "test-tool:arguments"],
  ])("offers a %s a Retry of its own, which reads the body again", async (_, card, bodies, stopped) => {
    const retry = vi.fn();
    const container = await renderCard(card, bodies, false, new Map([[stopped, retry]]));

    expect(lineOf(container)).toBe("Preview unavailable");
    const [button, ...others] = [...container.querySelectorAll("button")].filter((b) => b.textContent === "Retry");
    expect(others).toEqual([]);
    await act(async () => button.click());
    expect(retry).toHaveBeenCalledOnce();
  });
});

describe("EntityCard", () => {
  it("renders a tool call's JSON arguments highlighted and its plain output verbatim, both as code", async () => {
    const container = await renderTool("Read", { file_path: "test-file", limit: 30 }, PROSE);
    await toggle(container.querySelector(".ui-disclosure-summary")!);

    const [args, output] = container.querySelectorAll(".ui-code-block");
    expect(args.querySelector(".cm-editor")).not.toBeNull();
    expect(args.textContent).toContain('"file_path":"test-file"');
    expect(args.textContent).toContain('"limit":30');
    expect([...output.querySelectorAll(".cm-line")].map((line) => line.textContent ?? "").join("\n")).toBe(PROSE);
    expect(output.querySelector("strong, li")).toBeNull();
  });

  it("renders the assistant's text as Markdown", async () => {
    const container = await renderCard(
      entity({
        case: "item",
        value: {
          kind: ItemKind.ASSISTANT_TEXT,
          toolName: "",
          completion: { case: "text", value: {} },
          recovery: undefined,
          recoveryReason: undefined,
          textRef: reference("test-reply", SessionViewPayloadField.TEXT),
        },
      }),
      { "test-reply:text": `${PROSE}\n\n[Source](https://example.test/source)` }
    );
    expect(container.querySelector(".ui-markdown strong")?.textContent).toBe("every");
    expect(container.querySelector(".ui-markdown li")?.textContent).toBe("first");
    const link = container.querySelector(".ui-markdown a");
    expect(link?.getAttribute("href")).toBe("https://example.test/source");
    expect(link?.getAttribute("target")).toBe("_blank");
    expect(link?.getAttribute("rel")).toBe("noopener noreferrer");
  });

  it("renders the operator's input as typed, not as Markdown", async () => {
    const container = await renderCard(
      entity({
        case: "confirmedInput",
        value: {
          harnessMessageId: "test-message",
          originCommandIds: [],
          inputRef: reference("test-message", SessionViewPayloadField.CONFIRMED_INPUT),
        },
      }),
      { "test-message:confirmed_input": PROSE }
    );
    expect(container.querySelector(".transcript-user-bubble .transcript-verbatim")?.textContent).toBe(PROSE);
    expect(container.querySelector(".ui-markdown, strong, li")).toBeNull();
  });

  it("renders a still-pending sent message as the same bubble, with its status beside it, not inside", async () => {
    const container = await renderCard(
      entity({
        case: "command",
        value: {
          operation: Operation.SUBMIT_INPUT,
          outcome: SessionViewCommandOutcome.PENDING,
          outcomeCursor: undefined,
          outcomeReason: undefined,
          requestedValue: undefined,
          inputRef: reference("test-message", SessionViewPayloadField.COMMAND_INPUT),
        },
      }),
      { "test-message:command_input": PROSE }
    );
    const bubble = container.querySelector<HTMLElement>(".transcript-user-bubble");
    expect(bubble?.querySelector(".transcript-verbatim")?.textContent).toBe(PROSE);
    // The bubble holds only the message, so it is the same once the status goes and nothing moves.
    expect(bubble?.textContent).toBe(PROSE);
    expect(bubble?.parentElement?.querySelector('[role="status"] button')?.getAttribute("aria-label")).toBe(
      "Runner accepted · waiting for agent confirmation"
    );
  });

  it.each<[string, Observation, string]>([
    [
      "turn_completed",
      { case: "turnCompleted", value: { turnId: "test-turn", status: TurnStatus.COMPLETED } },
      "Turn completed",
    ],
    [
      "turn_completed",
      { case: "turnCompleted", value: { turnId: "test-turn", status: TurnStatus.INTERRUPTED } },
      "Turn interrupted",
    ],
    ["turn_started", { case: "turnStarted", value: { turnId: "test-turn", model: "test-model" } }, "Turn started"],
    [
      "model_changed",
      { case: "modelChanged", value: { previousModel: "test-model", model: "test-model-next" } },
      "Model changed to test-model-next",
    ],
    [
      "reasoning_effort_changed",
      { case: "reasoningEffortChanged", value: { previousEffort: "low", effort: "high" } },
      "Reasoning effort changed to high",
    ],
    ["harness_exited", { case: "harnessExited", value: { exitCode: 3 } }, "Harness exited with code 3"],
  ])("shows an ordinary %s as one line, its raw event behind the row's Evidence", async (_observation, event, line) => {
    const container = await renderLifecycle(event);
    const row = container.querySelector('[data-session-anchor="1"]')!;
    expect(row.querySelector('button[aria-label="Evidence"]')).not.toBeNull();
    expect(row.textContent).toBe(line);
    expect(container.querySelector('[role="alert"]')).toBeNull();
  });

  it.each(['Test API failure: HTTP 429\n<img src="x" onerror="throw new Error()">', ""])(
    "shows a failed turn's error as a plain-text alert: %j",
    async (error) => {
      const container = await renderLifecycle({
        case: "turnCompleted",
        value: { turnId: "test-failed-turn", status: TurnStatus.FAILED, error },
      });
      const alert = container.querySelector('[data-session-anchor="1"] [role="alert"]')!;
      expect(alert.textContent).toBe(`Turn failed ${error || "The harness reported no error details."}`);
      expect(alert.querySelector("img")).toBeNull();
    }
  );

  it("shows an interrupted turn's error dimmed beneath its line, not as an alert", async () => {
    const container = await renderLifecycle({
      case: "turnCompleted",
      value: { turnId: "test-turn", status: TurnStatus.INTERRUPTED, error: "test interrupt detail" },
    });
    expect(container.querySelector('[data-session-anchor="1"]')?.textContent).toBe(
      "Turn interruptedtest interrupt detail"
    );
    expect(container.querySelector('[role="alert"]')).toBeNull();
  });

  it.each<[string, Observation]>([
    [
      "Turn lost test harness exited during the turn",
      {
        case: "turnCompleted",
        value: { turnId: "test-turn", status: TurnStatus.PROCESS_LOST, error: "test harness exited during the turn" },
      },
    ],
    [
      "Turn ended without a status",
      { case: "turnCompleted", value: { turnId: "test-turn", status: TurnStatus.UNSPECIFIED } },
    ],
    ["Harness lost", { case: "harnessLost", value: {} }],
  ])("keeps an abnormal ending prominent: %s", async (text, event) => {
    const container = await renderLifecycle(event);
    expect(container.querySelector('[data-session-anchor="1"] [role="alert"]')?.textContent).toBe(text);
  });
});
