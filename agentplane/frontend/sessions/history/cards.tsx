import { Alert, Badge, Box, Button, Group, Stack, Text, type MantineColor } from "@mantine/core";
import { Operation } from "../../../proto/command_pb";
import { ItemKind, RecoveryDisposition } from "../../../proto/event_pb";
import { type CSSProperties, type JSX, type ReactNode, useEffect, useLayoutEffect, useRef, useState } from "react";
import {
  SessionViewCommandOutcome,
  type SessionViewEntity,
  type SessionViewItem,
  type SessionViewPayloadReference,
} from "../../../history_service/api/history_service_pb";

import { InlineCode } from "../../../../util/frontend/code_block";
import { DisclosureBody, DisclosureCard } from "../../../../util/frontend/disclosure";
import { UserMessage, VerbatimText } from "../../../../util/frontend/transcript/message";
import { SHELL_COMMAND_MAX_HEIGHT_REM, ShellCommandView, OutputBlock } from "../../ui/shell_command_view";
import { HighlightedText } from "../../../../util/frontend/json_view";
import { Markdown } from "../../../../util/frontend/markdown";
import { RetainedDisclosure, useRetainedDisclosure } from "../../../../util/frontend/transcript/retained_disclosures";
import { TextBlock } from "../../../../util/frontend/transcript/text_block";
import { RawSwitch } from "../../ui/raw_switch";
import { oneLine, parseShellCall, type ShellCall } from "./shell_calls";
import { CommandProgress } from "../commands/command_progress";
import { lifecyclePresentation } from "./rows";
import { EvidencePanel, EvidenceToggle } from "./evidence";
import { StepLine, type StepMark } from "../../../../util/frontend/transcript/step_line";
import { useSessionHistorySync, type Payload, type PayloadExtent } from "./sync_context";
import { SuspensePlaceholder } from "../../ui/placeholder";

// Only marked, whole revisions reach this decoder. Never interpret tool output
// as a URL or accept a media type supplied by the tool.
function outputParts(body: string): ReactNode {
  let parts: unknown;
  try {
    parts = JSON.parse(body);
  } catch {
    return "Tool output unavailable";
  }
  if (!Array.isArray(parts)) return "Tool output unavailable";
  let bytes = 1 << 20;
  let pixels = 4 << 20;
  let images = 8;
  return parts.map((part: unknown, index) => {
    if (part && typeof part === "object") {
      if ("text" in part && typeof part.text === "string") return <VerbatimText key={index} text={part.text} />;
      if ("png" in part && typeof part.png === "string" && part.png.length <= bytes && images > 0) {
        const png = part.png;
        if (/^iVBORw0KGgoAAAANSUhEUg[A-Za-z0-9+/]{10,}={0,2}$/.test(png) && png.length % 4 === 0) {
          const header = new DataView(Uint8Array.from(atob(png.slice(0, 32)), (c) => c.charCodeAt(0)).buffer);
          const area = header.getUint32(16) * header.getUint32(20);
          if (area > 0 && area <= pixels) {
            pixels -= area;
            bytes -= png.length;
            images--;
            return (
              <img
                key={index}
                alt="Tool result"
                loading="lazy"
                style={{ alignSelf: "flex-start", maxWidth: "100%", maxHeight: "32rem" }}
                src={`data:image/png;base64,${png}`}
              />
            );
          }
        }
      }
    }
    return <Text key={index}>Image unavailable</Text>;
  });
}

function inputReference(entity: SessionViewEntity): SessionViewPayloadReference | null {
  switch (entity.entity.case) {
    case "confirmedInput":
    case "command":
      return entity.entity.value.inputRef ?? null;
    default:
      return null;
  }
}

/** How a body renders: the agent's prose (assistant text, reasoning) as Markdown, tool arguments and
 * output as code (highlighted when it is JSON), and the operator's own input verbatim, as typed. */
type BodyFormat = "markdown" | "code" | "text";

export function Body({
  reference,
  format,
  streaming = false,
  fallbackText,
  onBodyLoaded,
}: {
  reference: SessionViewPayloadReference | null;
  format: BodyFormat;
  streaming?: boolean;
  fallbackText?: string;
  onBodyLoaded?: () => void;
}): JSX.Element {
  if (!reference) {
    return fallbackText !== undefined ? (
      <VerbatimText text={fallbackText} />
    ) : (
      <Text c="dimmed">Body not observed</Text>
    );
  }
  return (
    <PayloadView reference={reference} fallbackText={fallbackText} onBodyLoaded={onBodyLoaded}>
      {(body) => <FormattedBody body={body} format={format} streaming={streaming} />}
    </PayloadView>
  );
}

/** A payload's body to `children` once it has arrived; until then, or if it stops arriving, what
 * says so. */
function PayloadView({
  reference,
  children,
  fallbackText,
  onBodyLoaded,
}: {
  reference: SessionViewPayloadReference;
  children: (body: string) => ReactNode;
  fallbackText?: string;
  onBodyLoaded?: () => void;
}): JSX.Element {
  const { body, error, retry } = useSessionHistorySync().usePayload(reference, "whole");
  const loadedReference = `${reference.projectionEpoch}:${reference.ownerId}:${reference.field}:${reference.generation}:${reference.revisionCursor}`;
  const reportedLoadedReference = useRef<string | null>(null);
  useEffect(() => {
    if (body !== null && reportedLoadedReference.current !== loadedReference) {
      reportedLoadedReference.current = loadedReference;
      onBodyLoaded?.();
    }
  }, [body, loadedReference, onBodyLoaded]);
  return (
    <>
      {error && (
        <p role="alert">
          Payload synchronization stopped: {error}. Retrying automatically.{" "}
          <button onClick={retry}>Retry payload synchronization now</button>
        </p>
      )}
      {body === null && fallbackText !== undefined ? (
        <VerbatimText text={fallbackText} />
      ) : body === null ? (
        <SuspensePlaceholder waitingFor="Complete revision" shape="lines" count={2} />
      ) : (
        children(body)
      )}
    </>
  );
}

/** A payload as it is loading, to `children`; `null` where there is no payload to load. Which hook
 * runs cannot depend on whether a reference exists, so the one that needs it is a component. */
function OptionalPayload({
  reference,
  extent,
  children,
}: {
  reference: SessionViewPayloadReference | null;
  extent: PayloadExtent;
  children: (payload: Payload | null) => ReactNode;
}): JSX.Element {
  return reference ? (
    <LoadedPayload reference={reference} extent={extent}>
      {children}
    </LoadedPayload>
  ) : (
    <>{children(null)}</>
  );
}

function LoadedPayload({
  reference,
  extent,
  children,
}: {
  reference: SessionViewPayloadReference;
  extent: PayloadExtent;
  children: (payload: Payload) => ReactNode;
}): JSX.Element {
  return <>{children(useSessionHistorySync().usePayload(reference, extent))}</>;
}

function FormattedBody({
  body,
  format,
  streaming,
}: {
  body: string;
  format: BodyFormat;
  streaming: boolean;
}): JSX.Element {
  switch (format) {
    case "markdown":
      return <Markdown source={body} streaming={streaming} openLinksInNewTab diagrams />;
    case "code":
      return <HighlightedText text={body} />;
    case "text":
      return <VerbatimText text={body} />;
  }
}

/** The operator's input, including provisional sends. Progress and action sit in the
 * gutter before the bubble, so the bubble reads the same when they go; local text
 * uses no event evidence until runner admission gives it an ordered Event. */
export function UserInputBubble({
  sessionId,
  entity,
  commandId,
  text,
  fallbackText,
  onFallbackLoaded,
  progress,
  pending = false,
  phase,
  action,
}: {
  sessionId?: string;
  entity?: SessionViewEntity;
  commandId?: string;
  /** Null while the text is still being read. */
  text?: string | null;
  fallbackText?: string;
  onFallbackLoaded?: () => void;
  progress?: JSX.Element;
  pending?: boolean;
  phase?: "local" | "pending" | "failed" | "noop" | "confirmed";
  action?: { label: string; onClick: () => void };
}): JSX.Element {
  return (
    <Stack gap="xs" style={{ width: "100%" }}>
      <UserMessage
        rowAttributes={{ "data-command-id": commandId ?? entity?.entityId }}
        bubbleAttributes={{
          className: "transcript-inspection-owner",
          "data-message-phase": phase,
        }}
        pending={pending}
        aside={
          progress || action ? (
            <>
              {progress}
              {action && (
                <Button size="xs" variant="subtle" onClick={action.onClick} aria-label={action.label}>
                  {action.label}
                </Button>
              )}
            </>
          ) : undefined
        }
        overlay={entity && <EvidenceToggle entity={entity} placement={progress || action ? "overlay" : "bubble"} />}
      >
        {entity ? (
          <Body
            reference={inputReference(entity)}
            format="text"
            fallbackText={fallbackText}
            onBodyLoaded={fallbackText === undefined ? undefined : onFallbackLoaded}
          />
        ) : text === null ? (
          <SuspensePlaceholder waitingFor="Original input" shape="lines" count={1} />
        ) : text !== undefined ? (
          <VerbatimText text={text} />
        ) : null}
      </UserMessage>
      {entity && sessionId && <EvidencePanel sessionId={sessionId} entity={entity} />}
    </Stack>
  );
}

function payloadDisclosureId(reference: SessionViewPayloadReference): string {
  return `${reference.projectionEpoch}:${reference.ownerId}:${reference.field}`;
}

function LazyBody({
  label,
  ...body
}: {
  label: string;
  reference: SessionViewPayloadReference;
  format: BodyFormat;
}): JSX.Element {
  const id = payloadDisclosureId(body.reference);
  return (
    <RetainedDisclosure id={id} summary={label}>
      <DisclosureBody>
        <Body {...body} />
      </DisclosureBody>
    </RetainedDisclosure>
  );
}

function ReasoningPreview({
  reference,
  mark,
  status,
  open,
  overflows,
  setOpen,
  onOverflowChange,
  summaryAside,
}: {
  reference: SessionViewPayloadReference;
  /** How the step stands, shown on its title while it is folded. */
  mark: StepMark | undefined;
  /** The same, as badges, once it is open. */
  status: ReactNode;
  open: boolean;
  overflows: boolean;
  setOpen: (open: boolean) => void;
  onOverflowChange: (overflows: boolean) => void;
  summaryAside?: ReactNode;
}): JSX.Element {
  const { body, error, retry } = useSessionHistorySync().usePayload(reference, open ? "whole" : "preview");
  const preview = useRef<HTMLDivElement>(null);

  useLayoutEffect(() => {
    const element = preview.current;
    const content = element?.querySelector<HTMLElement>(".ui-markdown--single-line");
    if (body === null || !element || !content) {
      onOverflowChange(false);
      return;
    }
    const measure = () => {
      // The visible wrappers clip the line, which makes their scroll and Range bounds report only
      // the visible portion. Measure a hidden copy outside that layout at its intrinsic width.
      const measurement = content.cloneNode(true) as HTMLElement;
      const style = getComputedStyle(content);
      Object.assign(measurement.style, {
        position: "fixed",
        left: "-100000px",
        top: "0",
        width: "max-content",
        maxWidth: "none",
        overflow: "visible",
        textOverflow: "clip",
        whiteSpace: "nowrap",
        visibility: "hidden",
        pointerEvents: "none",
        font: style.font,
        lineHeight: style.lineHeight,
        letterSpacing: style.letterSpacing,
        wordSpacing: style.wordSpacing,
      });
      document.body.append(measurement);
      let contentWidth: number;
      try {
        contentWidth = measurement.getBoundingClientRect().width;
      } finally {
        measurement.remove();
      }
      onOverflowChange(contentWidth > element.clientWidth + 1);
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    observer.observe(content);
    return () => observer.disconnect();
  }, [body, onOverflowChange]);

  const expandable = overflows && body !== null && body.trim().length > 0;
  return (
    <StepLine
      title="Reasoning"
      mark={open && expandable ? undefined : mark}
      trailing={open && expandable ? status : undefined}
      preview={
        body === null ? (
          error ? (
            <Text component="span" size="sm" c="dimmed">
              Preview unavailable
            </Text>
          ) : (
            <SuspensePlaceholder waitingFor="Preview" shape="lines" count={1} />
          )
        ) : (
          <Markdown source={body} singleLine size="sm" />
        )
      }
      previewRef={preview}
      summaryAside={summaryAside}
      aside={
        error && (
          <button className="agentplane-tool-retry" onClick={retry} type="button">
            Retry
          </button>
        )
      }
      expandable={expandable}
      open={open}
      onOpenChange={setOpen}
    >
      {body !== null && (
        <DisclosureBody>
          <Markdown source={body} openLinksInNewTab diagrams />
        </DisclosureBody>
      )}
    </StepLine>
  );
}

/** A sent message once the server has accepted it and is working on it, but before the harness's
 * own confirmed_input entity lands -- the moment the message is fully ordered in history (it has a
 * cursor) and no longer needs the composer's delivery affordances, so it can read as the
 * eventual bubble rather than as a command awaiting an outcome. */
export function pendingSentMessage(entity: SessionViewEntity): boolean {
  return (
    entity.entity.case === "command" &&
    entity.entity.value.operation === Operation.SUBMIT_INPUT &&
    entity.entity.value.outcome === SessionViewCommandOutcome.PENDING
  );
}

/** What a recovery leaves unsaid about whether an item's content is in the model's context. */
function RecoveryNotes({ state, tool }: { state: SessionViewItem; tool: boolean }): JSX.Element {
  return (
    <>
      {state.recovery === RecoveryDisposition.UNKNOWN && (
        <Text size="sm" c="dimmed" mb="xs" style={{ overflowWrap: "anywhere" }}>
          Whether this content remains in the model&apos;s context could not be determined.
          {state.recoveryReason && ` ${state.recoveryReason}`}
        </Text>
      )}
      {state.recovery === RecoveryDisposition.REVISED && (
        <Text size="sm" c="dimmed" mb="xs">
          Showing the content retained for continuation. Earlier observations are available in Evidence.
          {tool && " Recovery content does not establish a tool execution outcome."}
        </Text>
      )}
    </>
  );
}

/** Content the model no longer holds, folded behind a disclosure that says so. */
function DiscardedCard({ id, summary, children }: { id: string; summary: string; children: ReactNode }): JSX.Element {
  const [open] = useRetainedDisclosure(id);
  return (
    <DisclosureCard open={open}>
      <RetainedDisclosure
        id={id}
        summary={
          <Text component="span" size="sm" c="dimmed">
            {summary}
            {" (not retained in model context)"}
          </Text>
        }
      >
        <Stack gap={0} className="transcript-inspection-owner">
          {children}
        </Stack>
      </RetainedDisclosure>
    </DisclosureCard>
  );
}

function ShellCallExecutionMetadata({ call }: { call: ShellCall }): JSX.Element | null {
  if (!call.invocation && !call.cwd) return null;
  return (
    <Text size="xs" c="dimmed" style={{ flex: "1 1 12rem", minWidth: 0, overflowWrap: "anywhere" }}>
      {call.invocation && (
        <>
          Run with <InlineCode text={call.invocation} />
        </>
      )}
      {call.cwd && (
        <>
          {call.invocation ? " · " : ""}cwd <InlineCode text={call.cwd} />
        </>
      )}
    </Text>
  );
}

function ShellCallControls({
  call,
  raw,
  onRawChange,
  hasOutput,
  fullWidth = true,
  children,
}: {
  call: ShellCall;
  raw: boolean;
  onRawChange: (raw: boolean) => void;
  hasOutput: boolean;
  fullWidth?: boolean;
  children?: ReactNode;
}): JSX.Element {
  return (
    <Group
      gap="xs"
      justify="space-between"
      align="center"
      wrap="wrap"
      style={fullWidth ? { width: "100%" } : undefined}
    >
      <ShellCallExecutionMetadata call={call} />
      <Group gap="xs" wrap="nowrap" style={{ marginInlineStart: "auto" }}>
        <RawSwitch
          raw={raw}
          onChange={onRawChange}
          ariaLabel={hasOutput ? "Show raw arguments and output" : "Show raw arguments"}
        />
        {children}
      </Group>
    </Group>
  );
}

/** A tool call as one line, like a reasoning step, opening to its arguments and output: a shell
 * command as highlighted shell, and anything else as the JSON it holds. Each is capped in height,
 * and a command's Raw switch shows the recorded arguments and output. All of it is kept where it is
 * left, since rows leave the DOM as the history scrolls. */
function ToolCard({
  sessionId,
  entity,
  item,
  live,
  discardedId,
}: {
  sessionId: string;
  entity: SessionViewEntity;
  item: SessionViewItem;
  live: boolean;
  discardedId: string | null;
}): JSX.Element {
  const textRef = item.textRef ?? null;
  const argumentsRef = item.argumentsRef ?? null;
  const outputRef = item.outputRef ?? null;
  const unfinished = item.completion.case === undefined;
  const toolSucceeded = item.completion.case === "tool" ? item.completion.value.succeeded : undefined;
  const recovery = item.recovery;
  const id = `${entity.projectionEpoch}:${entity.entity.case}:${entity.entityId}:tool`;
  const [open, setOpen] = useRetainedDisclosure(id);
  const [raw, setRaw] = useRetainedDisclosure(`${id}:raw`);
  const input = useRetainedDisclosure(`${id}:input`);
  const output = useRetainedDisclosure(`${id}:output`);
  const outputDisclosure = useRetainedDisclosure(`${id}:output:disclosure`, true);
  const disclosable = argumentsRef !== null || outputRef !== null || textRef !== null || recovery !== undefined;
  const opened = open && disclosable;
  // How a folded line shows what the badges below show once it is open.
  const mark: StepMark | undefined =
    toolSucceeded === false
      ? "failed"
      : unfinished && recovery === undefined
        ? live
          ? "streaming"
          : "incomplete"
        : undefined;
  // A folded line draws its summary from the arguments' budgeted prefix.
  return (
    <OptionalPayload reference={argumentsRef} extent={opened ? "whole" : "preview"}>
      {(args) => {
        const argumentsBody = args?.body ?? null;
        const call = argumentsBody === null ? null : parseShellCall(item.toolName, argumentsBody);
        const detail = (
          <Stack gap={0}>
            {(recovery === RecoveryDisposition.UNKNOWN ||
              recovery === RecoveryDisposition.REVISED ||
              textRef ||
              (args && argumentsBody === null)) && (
              <DisclosureBody>
                <RecoveryNotes state={item} tool />
                {textRef && <Body reference={textRef} format="markdown" />}
                {args && argumentsBody === null && (
                  <SuspensePlaceholder waitingFor="Complete revision" shape="lines" count={2} />
                )}
              </DisclosureBody>
            )}
            {argumentsBody !== null &&
              (call && !raw ? (
                <ShellCommandView command={call.command} notes={call.notes} expansion={input} />
              ) : (
                <TextBlock
                  label="Arguments"
                  text={argumentsBody}
                  expansion={input}
                  maxHeightRem={SHELL_COMMAND_MAX_HEIGHT_REM}
                />
              ))}
            {outputRef && (
              <PayloadView reference={outputRef}>
                {(text) =>
                  item.outputPartsJson && !raw ? (
                    <Stack gap="xs" px="md" pb="sm">
                      <Text size="sm" c="dimmed">
                        {recovery === RecoveryDisposition.REVISED ? "Continuation output" : "Output"}
                      </Text>
                      {outputParts(text)}
                    </Stack>
                  ) : (
                    <OutputBlock
                      name={recovery === RecoveryDisposition.REVISED ? "Continuation output" : "Output"}
                      text={text}
                      raw={raw}
                      expansion={output}
                      disclosure={outputDisclosure}
                    />
                  )
                }
              </PayloadView>
            )}
          </Stack>
        );
        if (discardedId !== null) {
          return (
            <DiscardedCard id={discardedId} summary={`${item.toolName || "Tool"}: discarded context`}>
              <DisclosureBody>
                <Text size="sm" c="dimmed">
                  Discarded context does not undo tool side effects or change its recorded execution outcome.
                </Text>
                <Group justify="space-between" wrap="wrap">
                  <Group gap="xs">{itemStatus([entity], live)}</Group>
                  {call ? (
                    <ShellCallControls
                      call={call}
                      raw={raw}
                      onRawChange={setRaw}
                      hasOutput={outputRef !== null}
                      fullWidth={false}
                    >
                      <EvidenceToggle entity={entity} placement="inline" />
                    </ShellCallControls>
                  ) : (
                    <Group gap="xs" wrap="nowrap">
                      <EvidenceToggle entity={entity} placement="inline" />
                    </Group>
                  )}
                </Group>
              </DisclosureBody>
              {detail}
              <EvidencePanel sessionId={sessionId} entity={entity} />
            </DiscardedCard>
          );
        }
        return (
          <DisclosureCard open={opened} className="transcript-inspection-owner">
            <StepLine
              title={call?.label ?? (item.toolName || "tool")}
              mark={opened ? undefined : mark}
              preview={
                args &&
                (argumentsBody === null ? (
                  args.error ? (
                    <Text component="span" size="sm" c="dimmed">
                      Preview unavailable
                    </Text>
                  ) : (
                    <SuspensePlaceholder waitingFor="Preview" shape="lines" count={1} />
                  )
                ) : call && !call.description ? (
                  <InlineCode text={call.summary} language="bash" />
                ) : (
                  <Text component="span" size="sm" ff={call ? undefined : "monospace"}>
                    {call?.summary ?? oneLine(argumentsBody)}
                  </Text>
                ))
              }
              trailing={itemStatus([entity], live, !opened, opened)}
              aside={
                args?.error && (
                  <button className="agentplane-tool-retry" onClick={args.retry} type="button">
                    Retry
                  </button>
                )
              }
              controls={
                call && <ShellCallControls call={call} raw={raw} onRawChange={setRaw} hasOutput={outputRef !== null} />
              }
              summaryAside={<EvidenceToggle entity={entity} placement="inline" />}
              expandable={disclosable}
              open={open}
              onOpenChange={setOpen}
            >
              {detail}
            </StepLine>
            <EvidencePanel sessionId={sessionId} entity={entity} />
          </DisclosureCard>
        );
      }}
    </OptionalPayload>
  );
}

export function EntityCard({
  sessionId,
  entity,
  live,
  fallbackText,
  onFallbackLoaded,
  deliveryProgress,
}: {
  sessionId: string;
  entity: SessionViewEntity;
  live: boolean;
  fallbackText?: string;
  onFallbackLoaded?: () => void;
  deliveryProgress?: JSX.Element | null;
}): JSX.Element {
  const item = entity.entity.case === "item" ? entity.entity.value : undefined;
  // Computed unconditionally (hooks can't follow the entity-kind branches below): null, and so
  // always closed, for anything but a reasoning step with a body to disclose.
  const reasoningTextRef = item?.kind === ItemKind.REASONING ? (item.textRef ?? null) : null;
  const [reasoningOpen, setReasoningOpen] = useRetainedDisclosure(
    reasoningTextRef && payloadDisclosureId(reasoningTextRef)
  );
  const [reasoningOverflows, setReasoningOverflows] = useState(false);
  const discardedId =
    item?.recovery === RecoveryDisposition.ABSENT ? `${entity.projectionEpoch}:${entity.entityId}:discarded` : null;
  if (entity.entity.case === "confirmedInput") {
    return (
      <UserInputBubble
        sessionId={sessionId}
        entity={entity}
        fallbackText={fallbackText}
        onFallbackLoaded={onFallbackLoaded}
        phase="confirmed"
      />
    );
  }
  if (pendingSentMessage(entity)) {
    return (
      <UserInputBubble
        sessionId={sessionId}
        entity={entity}
        fallbackText={fallbackText}
        onFallbackLoaded={onFallbackLoaded}
        phase={deliveryProgress ? "failed" : "pending"}
        pending={!deliveryProgress}
        progress={
          deliveryProgress === undefined ? (
            <CommandProgress stage="admitted" subject="input" />
          ) : (
            (deliveryProgress ?? undefined)
          )
        }
      />
    );
  }
  if (entity.entity.case === "lifecycle") {
    const event = entity.entity.value.event;
    const { label, prominent, diagnostic } = event
      ? lifecyclePresentation(event)
      : { label: "Unknown lifecycle event", prominent: false, diagnostic: null };
    const wrapped = { whiteSpace: "pre-wrap", overflowWrap: "anywhere" } as const;
    if (!prominent) {
      return (
        <Stack gap={0} className="transcript-inspection-owner">
          <Text c="dimmed">{label}</Text>
          <EvidenceToggle
            entity={entity}
            placement="overlay"
            style={{ "--transcript-inspection-overlay-inset": "0px" } as CSSProperties}
          />
          {diagnostic && (
            <Text c="dimmed" style={wrapped}>
              {diagnostic}
            </Text>
          )}
          <EvidencePanel sessionId={sessionId} entity={entity} />
        </Stack>
      );
    }
    return (
      <Alert color="red" role="alert" className="transcript-inspection-owner">
        <EvidenceToggle
          entity={entity}
          placement="overlay"
          style={{ "--transcript-inspection-overlay-inset": "var(--mantine-spacing-xs)" } as CSSProperties}
        />
        <Text size="sm" style={wrapped}>
          <Text span fw={700} c="var(--alert-color)">
            {label}
          </Text>
          {diagnostic && ` ${diagnostic}`}
        </Text>
        <EvidencePanel sessionId={sessionId} entity={entity} />
      </Alert>
    );
  }
  if (entity.entity.case === "command" || entity.entity.case === "viewState" || !item) return <></>;
  if (item.kind === ItemKind.TOOL_CALL) {
    return <ToolCard sessionId={sessionId} entity={entity} item={item} live={live} discardedId={discardedId} />;
  }
  const reasoning = item.kind === ItemKind.REASONING;
  const textRef = item.textRef ?? null;
  const unfinished = item.completion.case === undefined;
  const recovery = item.recovery;
  // A reasoning step that is still unfinished shows it on its title, as a tool call does; only a
  // recovery, which the title has no mark for, still takes a row of badges above it.
  const reasoningMark: StepMark | undefined =
    reasoning && unfinished && recovery === undefined ? (live ? "streaming" : "incomplete") : undefined;
  const streamingText = item.kind === ItemKind.ASSISTANT_TEXT && unfinished && recovery === undefined && live;
  const status = itemStatus([entity], live);
  const evidenceToggleInReasoningStep = reasoningTextRef !== null && discardedId === null;
  const recoveryDetails = (
    <>
      {status && ((!reasoning && unfinished && !streamingText) || recovery !== undefined) && (
        <Group gap="xs" mb="xs">
          {status}
        </Group>
      )}
      <RecoveryNotes state={item} tool={false} />
    </>
  );
  const body = (
    <>
      {!evidenceToggleInReasoningStep && <EvidenceToggle entity={entity} placement="overlay" />}
      {discardedId !== null ? <DisclosureBody>{recoveryDetails}</DisclosureBody> : recoveryDetails}
      {reasoning ? (
        textRef ? (
          discardedId === null ? (
            <ReasoningPreview
              reference={textRef}
              mark={reasoningMark}
              status={itemStatus([entity], live, false, true)}
              open={reasoningOpen}
              overflows={reasoningOverflows}
              setOpen={setReasoningOpen}
              onOverflowChange={setReasoningOverflows}
              summaryAside={
                evidenceToggleInReasoningStep ? <EvidenceToggle entity={entity} placement="inline" /> : undefined
              }
            />
          ) : (
            <LazyBody label="Reasoning" reference={textRef} format="markdown" />
          )
        ) : (
          <Text size="sm" c="dimmed">
            Reasoning
          </Text>
        )
      ) : (
        textRef &&
        (discardedId !== null ? (
          <DisclosureBody>
            <Body reference={textRef} format="markdown" streaming={streamingText} />
          </DisclosureBody>
        ) : (
          <Body reference={textRef} format="markdown" streaming={streamingText} />
        ))
      )}
      <EvidencePanel sessionId={sessionId} entity={entity} />
    </>
  );
  if (discardedId !== null) {
    return (
      <DiscardedCard id={discardedId} summary="Discarded output">
        {body}
      </DiscardedCard>
    );
  }
  // Assistant text carries no role label and no card: it reads as the reply by position, across
  // from the user's right-aligned bubble. A standalone reasoning step is boxed only once its own
  // disclosure opens, like a collapsed run -- collapsed, it is already just the one "Reasoning"
  // line.
  if (reasoning)
    return (
      <DisclosureCard open={reasoningOpen && reasoningOverflows} className="transcript-inspection-owner">
        {body}
      </DisclosureCard>
    );
  return <Box className="transcript-inspection-owner">{body}</Box>;
}

interface StatusBadge {
  label: string;
  color?: MantineColor;
}

function isShellCall(toolName: string): boolean {
  // Claude and Codex name the same kind of call differently in their native protocols.
  return toolName === "Bash" || toolName === "commandExecution";
}

/** A badge says how items differ from the ordinary case -- ran to completion, still in the model's
 * context, no failure -- which wears none. */
function statusBadges(items: SessionViewEntity[], live: boolean, titleMarked: boolean): StatusBadge[] {
  const states = items.flatMap((entity) => (entity.entity.case === "item" ? [entity.entity.value] : []));
  const badges: StatusBadge[] = [
    ...(!titleMarked && states.some((state) => state.completion.case === undefined && state.recovery === undefined)
      ? [{ label: live ? "Streaming" : "Incomplete" }]
      : []),
    ...(states.some((state) => state.completion.case === undefined && state.recovery !== undefined)
      ? [{ label: "Interrupted" }]
      : []),
    ...states.flatMap((state) => (state.recovery === undefined ? [] : (recoveryBadge(state.recovery) ?? []))),
    ...(!titleMarked &&
    states.some(
      (state) =>
        state.completion.case === "tool" &&
        !state.completion.value.succeeded &&
        !(items.length > 1 && isShellCall(state.toolName))
    )
      ? [{ label: "Failed", color: "red" }]
      : []),
  ];
  return [...new Map(badges.map((badge) => [badge.label, badge])).values()];
}

/** The badges for `items`, or `null` when none is out of the ordinary, so the caller can leave out
 * the row or gap it would hold them in. Unfinished items are streaming while `live`, otherwise
 * never completed in the retained history.
 *
 * `titleMarked` leaves out the Failed and Streaming/Incomplete badges, for a line whose title shows them. */
function compactStatusLabel(label: string): string {
  switch (label) {
    case "Revised for continuation":
      return "Revised";
    case "Retention unknown":
      return "Unknown";
    default:
      return label;
  }
}

export function itemStatus(
  items: SessionViewEntity[],
  live: boolean,
  titleMarked = false,
  compactLabels = false
): JSX.Element | null {
  const badges = statusBadges(items, live, titleMarked);
  return badges.length === 0 ? null : (
    <>
      {badges.map(({ label, color }) => (
        <Badge key={label} color={color} role="img" aria-label={label} title={label}>
          {compactLabels ? compactStatusLabel(label) : label}
        </Badge>
      ))}
    </>
  );
}

/** `RETAINED` is what a recovery ordinarily leaves, so it has no badge. */
function recoveryBadge(recovery: number): StatusBadge | null {
  switch (recovery) {
    case RecoveryDisposition.RETAINED:
      return null;
    case RecoveryDisposition.ABSENT:
      return { label: "Not retained in context", color: "gray" };
    case RecoveryDisposition.REVISED:
      return { label: "Revised for continuation", color: "blue" };
    default:
      return { label: "Retention unknown", color: "yellow" };
  }
}
