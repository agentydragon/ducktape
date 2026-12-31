// The shared drawing of a shell command and what it printed, for the SSH `exec` Action and for a
// harness's own shell tool calls: the command as highlighted shell, and its output as text, each
// capped in height with the rest one click away.
import { Button, Stack, Text } from "@mantine/core";
import { type JSX, useState } from "react";

import { argvText } from "./argv_text";
import { ClampedBlock, lineCount, TEXT_MAX_HEIGHT_REM } from "../../../util/frontend/clamped_block";
import { CodeBlock, type CodeBlockSurface, InlineCode } from "../../../util/frontend/code_block";
import { Disclosure, DisclosureBody } from "../../../util/frontend/disclosure";
import { HighlightedText } from "../../../util/frontend/json_view";
import { OperationSection } from "./operation_section";

export const SHELL_COMMAND_MAX_HEIGHT_REM = 10;

/** How many lines of a command a compact card's collapsed row shows before cutting it off. */
export const SHELL_COMMAND_SUMMARY_MAX_LINES = 3;

/** A display-only layout of recorded shell, with its interpreter when unwrapped from argv. */
export type ShellCommandRedraw = {
  text: string;
  program?: string;
  changed: boolean;
  positionalArguments?: readonly string[];
};

function positionalArgumentCount(args: readonly string[]): string {
  return `${args.length} positional ${args.length === 1 ? "argument" : "arguments"}`;
}

type Expansion = readonly [boolean, (expanded: boolean) => void];

type ShellCommandInput = { command: string; argv?: never } | { command?: never; argv: readonly string[] };

/** The collapsed row keeps formatted line breaks, without mounting an editor. */
export function ShellCommandSummary({ text, redrawn }: { text: string; redrawn?: ShellCommandRedraw }): JSX.Element {
  if (redrawn === undefined) {
    return (
      <Text size="xs" lineClamp={SHELL_COMMAND_SUMMARY_MAX_LINES} style={{ overflowWrap: "anywhere" }}>
        <InlineCode text={text} language="bash" lineBreaks="mark" />
      </Text>
    );
  }
  const lines = redrawn.text.replace(/\n$/, "").split("\n");
  const hidden = lines.length - SHELL_COMMAND_SUMMARY_MAX_LINES;
  return (
    <Stack gap={0}>
      {(redrawn.changed || redrawn.program !== undefined) && (
        <Text size="xs" c="dimmed">
          Formatted preview
          {redrawn.program === undefined ? null : (
            <>
              {" "}
              · <InlineCode text={redrawn.program} lineBreaks="mark" />
            </>
          )}
          {!!redrawn.positionalArguments?.length && ` · ${positionalArgumentCount(redrawn.positionalArguments)}`}
        </Text>
      )}
      <Text component="div" size="xs" style={{ whiteSpace: "pre", overflowX: "auto" }}>
        <InlineCode
          text={lines.slice(0, SHELL_COMMAND_SUMMARY_MAX_LINES).join("\n")}
          language="bash"
          lineBreaks="preserve"
        />
      </Text>
      {hidden > 0 && (
        <Text size="xs" c="dimmed">
          … {hidden} more {hidden === 1 ? "line" : "lines"}
        </Text>
      )}
    </Stack>
  );
}

/** The call as the reader judges it: what the model said it is for, the exact command, and the
 * settings that change how it runs. Where it runs belongs in the Action's label. */
export function ShellCommandView(
  props: {
    description?: string;
    notes: readonly string[];
    expansion?: Expansion;
    /** Release CodeMirror's editor when this Action call is far outside the viewport. */
    releaseWhenFar?: boolean;
    /** Use the shared operation frame in Action hosts. Thread tool cards retain their own frame. */
    surface?: CodeBlockSurface;
    /** Keep the Command heading pinned as the collapse control while scrolling expanded content. */
    stickyCollapse?: boolean;
    /** The display-only layout, when the service can format this command. */
    redrawn?: ShellCommandRedraw;
  } & ShellCommandInput
): JSX.Element {
  const { description, notes, expansion, releaseWhenFar = false, surface, stickyCollapse = true, redrawn } = props;
  const command = "command" in props ? props.command : undefined;
  const argv = "argv" in props ? props.argv : undefined;
  const hasFormatting = redrawn !== undefined && (redrawn.changed || redrawn.program !== undefined);
  const commandText = redrawn?.text ?? command ?? (argv === undefined ? "" : argvText(argv));
  const commandLabel = command === undefined && redrawn === undefined ? "Arguments" : "Command";
  const positionalArguments = redrawn?.positionalArguments ?? [];
  const content = (
    <Stack className="agentplane-command-call" gap={0}>
      {description && (
        <DisclosureBody>
          <Text size="sm">{description}</Text>
        </DisclosureBody>
      )}
      {hasFormatting && (
        <DisclosureBody>
          <Text size="xs" c="dimmed">
            Formatted preview
            {redrawn.program === undefined ? null : (
              <>
                {" "}
                · <InlineCode text={redrawn.program} lineBreaks="mark" />
              </>
            )}
          </Text>
        </DisclosureBody>
      )}
      <ClampedBlock
        maxHeightRem={SHELL_COMMAND_MAX_HEIGHT_REM}
        lines={lineCount(commandText)}
        label={commandLabel}
        header={
          stickyCollapse ? undefined : (
            <Text className="agentplane-command-heading" size="sm" c="dimmed">
              {commandLabel}
            </Text>
          )
        }
        expansion={expansion}
        stickyCollapse={stickyCollapse}
      >
        <CodeBlock text={commandText} language="bash" surface="plain" releaseWhenFar={releaseWhenFar} />
      </ClampedBlock>
      {positionalArguments.length > 0 && (
        <Disclosure
          summary={
            <Text size="sm" c="dimmed">
              {positionalArgumentCount(positionalArguments)}
            </Text>
          }
        >
          <ClampedBlock
            maxHeightRem={SHELL_COMMAND_MAX_HEIGHT_REM}
            lines={positionalArguments.length + 2}
            label="Positional arguments"
          >
            <HighlightedText
              text={JSON.stringify(Object.fromEntries(positionalArguments.map((arg, i) => [`$${i}`, arg])), null, 2)}
              surface="plain"
              releaseWhenFar={releaseWhenFar}
            />
          </ClampedBlock>
        </Disclosure>
      )}
      {notes.length > 0 && (
        <DisclosureBody>
          <Text size="xs" c="dimmed">
            {notes.join(" · ")}
          </Text>
        </DisclosureBody>
      )}
    </Stack>
  );
  return surface === undefined ? content : <OperationSection surface={surface}>{content}</OperationSection>;
}

/** What a command printed, as text, or as JSON when that is what it printed. `name` says which
 * stream it is, and `note` what is wrong with it. */
export function OutputBlock({
  name,
  note,
  text,
  raw = false,
  expansion,
  disclosure,
  releaseWhenFar = false,
  surface,
}: {
  name: string;
  note?: string;
  text: string;
  /** Preserve the recorded output text, including its final newline. */
  raw?: boolean;
  expansion?: Expansion;
  /** Retain the nested output disclosure while a tool row leaves the DOM. */
  disclosure?: Expansion;
  /** Release CodeMirror's editor when this Action result is far outside the viewport. */
  releaseWhenFar?: boolean;
  /** Use the shared operation frame in Action hosts. Thread tool cards retain their own frame. */
  surface?: CodeBlockSurface;
}): JSX.Element {
  const localDisclosure = useState(true);
  const localExpansion = useState(false);
  const previewExpansion = expansion ?? localExpansion;
  const [expanded, setExpanded] = previewExpansion;
  const [open, setOpen] = disclosure ?? localDisclosure;
  const lines = lineCount(text);

  const content = (
    <Disclosure
      className="agentplane-output-disclosure"
      summary={
        <Text className="agentplane-output-label" size="sm" c="dimmed">
          {name}
          <Text span size="sm" c="dimmed">
            {` · ${lines} ${lines === 1 ? "line" : "lines"}`}
          </Text>
          {note && (
            <Text span size="xs" c="orange">
              {" "}
              · {note}
            </Text>
          )}
        </Text>
      }
      summaryAside={
        expanded && (
          <Button
            size="compact-xs"
            variant="subtle"
            color="gray"
            aria-label={`Show less ${name}`}
            onClick={() => setExpanded(false)}
          >
            Show less
          </Button>
        )
      }
      open={open}
      onOpenChange={setOpen}
      keepMounted
    >
      <ClampedBlock
        maxHeightRem={TEXT_MAX_HEIGHT_REM}
        lines={lines}
        label={name}
        expansion={previewExpansion}
        stickyCollapse={false}
      >
        {/* Pretty output ends its last line with a final newline; Raw keeps that recorded newline. */}
        <HighlightedText text={raw ? text : text.replace(/\n$/, "")} surface="plain" releaseWhenFar={releaseWhenFar} />
      </ClampedBlock>
    </Disclosure>
  );
  return surface === undefined ? content : <OperationSection surface={surface}>{content}</OperationSection>;
}
