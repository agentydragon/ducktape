import { ActionIcon, Button, Group, Indicator, Menu, Notification, Text, Textarea } from "@mantine/core";
import { type JSX, type KeyboardEvent, type ReactNode, useEffect, useRef } from "react";

import { IconFiles, IconPlayerStop, IconSend } from "../ui/icons";

import type { useComposerDrafts } from "./composer_drafts";

export const DEFAULT_COMPOSER_PLACEHOLDER = "Enter sends, Shift+Enter or Ctrl+Enter for a new line";

export interface ThreadComposerProps {
  drafts: ReturnType<typeof useComposerDrafts>;
  canSend: boolean;
  running: boolean;
  activeTurn: string | null;
  canResumeSandbox: boolean;
  composerPlaceholder: string;
  onResumeSandbox: () => void;
  onSubmit: (text: string, commandId?: string) => boolean;
  onInterrupt: (turnId: string) => void;
  children?: ReactNode;
  activity?: ReactNode;
}

export function ThreadComposer({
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
    if (onSubmit(draft, drafts.editor?.revisionId)) drafts.sent();
    else submitting.current = false;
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

  const otherDraftCount = drafts.drafts.filter((item) => item.revisionId !== drafts.editor?.revisionId).length;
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
  const draftPicker = (
    <div className="agentplane-drafts-control">
      <Menu position="top-start" shadow="md" width={320} middlewares={{ flip: true, shift: true }}>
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
                  <IconFiles className="agentplane-drafts-icon" size={18} />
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
      {(drafts.undo || drafts.notice) && (
        <Notification
          className="agentplane-composer-draft-feedback"
          role="status"
          color="gray"
          withCloseButton={false}
          styles={{ root: { padding: "var(--mantine-spacing-xs)", boxShadow: "var(--mantine-shadow-sm)" } }}
        >
          <Group gap="xs" wrap="nowrap">
            {drafts.undo && (
              <>
                <Text size="xs" c="dimmed">
                  Draft discarded
                </Text>
                <Button size="compact-xs" variant="subtle" onClick={drafts.undoDiscard}>
                  Undo
                </Button>
              </>
            )}
            {drafts.notice && (
              <Text size="xs" c="dimmed">
                {drafts.notice}
              </Text>
            )}
          </Group>
        </Notification>
      )}
    </div>
  );

  return (
    <>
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
      <Group className="agentplane-composer-controls" justify="space-between" gap="xs" wrap="nowrap" pb="xs">
        {children}
        {draftPicker}
        {activity}
        <Group className="agentplane-composer-send" gap="xs" wrap="nowrap">
          {canResumeSandbox ? (
            <Button size="xs" variant="light" onClick={onResumeSandbox}>
              Resume Sandbox
            </Button>
          ) : (
            <>
              {/* TODO: Add explanatory hover titles to the icon-only Drafts, Interrupt, and Send controls. */}
              <ActionIcon
                size="lg"
                variant="light"
                color="red"
                aria-label="Interrupt"
                disabled={!running || !activeTurn}
                onClick={() => activeTurn && onInterrupt(activeTurn)}
              >
                <IconPlayerStop size={16} />
              </ActionIcon>
              <ActionIcon size="lg" aria-label="Send" disabled={!canSend || !draft.trim()} onClick={submit}>
                <IconSend size={16} />
              </ActionIcon>
            </>
          )}
        </Group>
      </Group>
    </>
  );
}

/** Keep the draft editor available when thread metadata or the History window cannot open. */
export function DraftOnlyComposer({ drafts }: Pick<ThreadComposerProps, "drafts">): JSX.Element {
  return (
    <ThreadComposer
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
