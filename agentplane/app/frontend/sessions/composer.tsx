import { ActionIcon, Button, Group, Indicator, Menu, Notification, Text, Textarea } from "@mantine/core";
import { type JSX, type KeyboardEvent, type ReactNode, useEffect, useRef } from "react";

import { IconPencil, IconPlayerStop, IconSend } from "../ui/icons";

import { countUnsentDrafts, type ComposerDraftState } from "./composer_drafts";

export const DEFAULT_COMPOSER_PLACEHOLDER = "Enter sends, Shift+Enter or Ctrl+Enter for a new line";

export interface ThreadComposerProps {
  showInput: boolean;
  drafts: ComposerDraftState;
  canSend: boolean;
  running: boolean;
  activeTurn: string | null;
  canResumeSandbox: boolean;
  composerPlaceholder: string;
  onResumeSandbox: () => void;
  onSubmit: (text: string, commandId?: string) => boolean | Promise<boolean>;
  onInterrupt: (turnId: string) => void;
  children?: ReactNode;
  activity?: ReactNode;
}

export function ThreadComposer({
  showInput,
  drafts,
  canSend,
  running,
  activeTurn,
  canResumeSandbox,
  composerPlaceholder,
  onResumeSandbox,
  onSubmit,
  onInterrupt,
  children,
  activity,
}: ThreadComposerProps): JSX.Element {
  const draft = drafts.editor?.text ?? "";
  const setDraft = drafts.change;
  // Prevent a second Enter before the cleared composer renders.
  const submitting = useRef(false);
  useEffect(() => {
    submitting.current = false;
  }, [draft]);

  function submit(): void {
    if (!draft.trim() || !canSend || submitting.current) return;
    submitting.current = true;
    const revision = drafts.editor?.revisionId;
    void Promise.resolve(onSubmit(draft, revision)).then((saved) => {
      if (saved) drafts.sent(revision);
      else submitting.current = false;
    });
  }

  function composerKey(event: KeyboardEvent<HTMLTextAreaElement>): void {
    if (event.key !== "Enter" || event.nativeEvent.isComposing) return;
    event.preventDefault();
    if (!(event.ctrlKey || event.metaKey || event.shiftKey)) {
      submit();
      return;
    }
    // Insert the newline by hand: the preventDefault above already swallowed whatever the browser
    // would otherwise have done for Ctrl/Cmd/Shift+Enter, and setting a controlled value leaves the
    // caret at the end, so put it back where the newline went.
    const field = event.currentTarget;
    const at = field.selectionStart;
    setDraft(`${draft.slice(0, at)}\n${draft.slice(field.selectionEnd)}`);
    requestAnimationFrame(() => field.setSelectionRange(at + 1, at + 1));
  }

  return (
    <>
      {showInput && (
        <Textarea
          value={draft}
          onChange={(event) => setDraft(event.currentTarget.value)}
          aria-label="Message"
          placeholder={
            !canSend && composerPlaceholder === DEFAULT_COMPOSER_PLACEHOLDER ? "Write a draft…" : composerPlaceholder
          }
          autosize
          minRows={
            composerPlaceholder === DEFAULT_COMPOSER_PLACEHOLDER
              ? 2
              : composerPlaceholder.endsWith(DEFAULT_COMPOSER_PLACEHOLDER)
                ? 4
                : 3
          }
          maxRows={12}
          onKeyDown={composerKey}
        />
      )}
      <Group className="agentplane-composer-controls" justify="space-between" gap="xs" wrap="nowrap" pb="xs">
        {children}
        {showInput && <DraftPicker drafts={drafts} />}
        {activity}
        <Group className="agentplane-composer-send" gap="xs" wrap="nowrap">
          {canResumeSandbox ? (
            <Button size="xs" variant="light" onClick={onResumeSandbox}>
              Resume Sandbox
            </Button>
          ) : (
            <ComposerActions
              activeTurn={running ? activeTurn : null}
              onInterrupt={onInterrupt}
              canSend={canSend && !!draft.trim()}
              showSend={showInput}
              onSend={submit}
            />
          )}
        </Group>
      </Group>
    </>
  );
}

export function DraftPicker({ drafts }: { drafts: ComposerDraftState }): JSX.Element {
  const otherDraftCount = countUnsentDrafts(drafts.drafts, drafts.editor);
  const draftLabel = otherDraftCount > 0 ? `Drafts (${otherDraftCount})` : "Drafts";
  const syncHint =
    drafts.pendingSync === "local"
      ? "Saved on this device · waiting to sync"
      : drafts.pendingSync === "unconfirmed-local"
        ? "Waiting to sync · local save may be incomplete"
        : undefined;
  const syncStatus = [drafts.problem, drafts.pendingSync === "unconfirmed-local" && drafts.problem ? null : syncHint]
    .filter(Boolean)
    .join(" · ");
  return (
    <div className="agentplane-drafts-control">
      <Menu
        opened={drafts.pickerOpen}
        onChange={drafts.setPickerOpen}
        position="top-start"
        shadow="md"
        width={320}
        middlewares={{ flip: true, shift: true }}
      >
        <Menu.Target>
          <Button
            className="agentplane-composer-drafts"
            size="sm"
            fw={400}
            variant="default"
            aria-label={syncStatus ? `${draftLabel}: ${syncStatus}` : draftLabel}
            title={syncStatus || draftLabel}
          >
            <span aria-hidden="true">
              <Indicator
                inline
                disabled={!syncStatus}
                position="top-end"
                size={7}
                offset={1}
                withBorder
                styles={{
                  indicator: {
                    backgroundColor: drafts.problem
                      ? "var(--mantine-color-red-light-color)"
                      : "var(--mantine-color-orange-light-color)",
                    borderColor: "var(--mantine-color-body)",
                  },
                }}
              >
                <Indicator
                  inline
                  disabled={otherDraftCount === 0}
                  label={otherDraftCount || undefined}
                  position="bottom-end"
                  size={14}
                  offset={1}
                  withBorder
                  styles={{
                    indicator: {
                      minWidth: "14px",
                      height: "14px",
                      paddingInline: "3px",
                      borderColor: "var(--mantine-color-body)",
                      backgroundColor: "var(--mantine-primary-color-filled)",
                      color: "var(--mantine-color-white)",
                      fontSize: "9px",
                      fontWeight: 700,
                      lineHeight: 1,
                      pointerEvents: "none",
                    },
                  }}
                >
                  <IconPencil className="agentplane-drafts-icon" size={18} />
                </Indicator>
              </Indicator>
            </span>
          </Button>
        </Menu.Target>
        <Menu.Dropdown className="agentplane-drafts-dropdown">
          <Menu.Label>Drafts in this conversation</Menu.Label>
          {syncStatus && <Menu.Label>{syncStatus}</Menu.Label>}
          {drafts.drafts.map((item) => {
            const current = item.revisionId === drafts.editor?.revisionId;
            return (
              <Menu.Item
                key={item.revisionId}
                onClick={() => drafts.open(item)}
                rightSection={
                  <Text size="xs" c="dimmed" className="agentplane-draft-item-state">
                    {current
                      ? "Open here"
                      : new Date(item.updatedAt).toLocaleDateString(undefined, { month: "short", day: "numeric" })}
                  </Text>
                }
              >
                <Text size="sm" truncate>
                  {item.text.trim().replace(/\s+/g, " ") || "Whitespace"}
                </Text>
              </Menu.Item>
            );
          })}
          <Menu.Divider />
          <Menu.Item onClick={() => drafts.open(null)}>+ New draft</Menu.Item>
        </Menu.Dropdown>
      </Menu>
      {drafts.notice && (
        <Notification
          className="agentplane-composer-draft-feedback"
          role="status"
          color="gray"
          withCloseButton={false}
          styles={{ root: { padding: "var(--mantine-spacing-xs)", boxShadow: "var(--mantine-shadow-sm)" } }}
        >
          <Text size="xs" c="dimmed">
            {drafts.notice}
          </Text>
        </Notification>
      )}
    </div>
  );
}

/** Keep the draft editor available when thread metadata or the History window cannot open. */
export function DraftOnlyComposer({ drafts }: Pick<ThreadComposerProps, "drafts">): JSX.Element {
  return (
    <ThreadComposer
      showInput
      drafts={drafts}
      canSend={false}
      running={false}
      activeTurn={null}
      canResumeSandbox={false}
      composerPlaceholder={DEFAULT_COMPOSER_PLACEHOLDER}
      onResumeSandbox={() => {}}
      onSubmit={() => false}
      onInterrupt={() => {}}
    />
  );
}

export function ComposerActions({
  activeTurn,
  onInterrupt,
  canSend,
  onSend,
  sending,
  label = "Send",
  showSend = true,
}: {
  activeTurn: string | null;
  onInterrupt: (turn: string) => void;
  canSend: boolean;
  onSend: () => void;
  sending?: boolean;
  label?: string;
  showSend?: boolean;
}): JSX.Element {
  return (
    <>
      <ActionIcon
        size="lg"
        variant="light"
        color="red"
        aria-label="Interrupt"
        title="Interrupt"
        disabled={!activeTurn}
        onClick={() => activeTurn && onInterrupt(activeTurn)}
      >
        <IconPlayerStop size={16} />
      </ActionIcon>
      {showSend && (
        <ActionIcon size="lg" aria-label={label} title={label} loading={sending} disabled={!canSend} onClick={onSend}>
          <IconSend size={16} />
        </ActionIcon>
      )}
    </>
  );
}
