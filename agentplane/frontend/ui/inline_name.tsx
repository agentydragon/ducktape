import { TextInput } from "@mantine/core";
import { type JSX, type ReactNode, useState } from "react";

import "./inline_name.css";

/**
 * A name edited where it is read: the field is the name, styled as a heading, and a hover is the
 * only hint that it takes typing. Enter commits and Escape puts the stored name back; moving away
 * commits too, so a rename is never lost by clicking elsewhere -- renaming again is one edit, where
 * losing what was typed is not recoverable at all.
 *
 * While nothing is being typed the field shows the stored `name`, so a rename that arrives from
 * elsewhere shows. `onCommit` gets a changed name, trimmed, or `null` for a blank one.
 */
export function InlineName({
  label,
  name,
  placeholder,
  maxLength,
  disabled,
  className,
  mark,
  onCommit,
}: {
  label: string;
  name: string | null;
  placeholder?: string;
  maxLength: number;
  disabled: boolean;
  /** The root element's, for the caller to place the field. */
  className?: string;
  /** At the field's right edge, such as a `PendingMark` for its rename. */
  mark?: ReactNode;
  onCommit: (name: string | null) => void;
}): JSX.Element {
  const [draft, setDraft] = useState<string | null>(null);

  function commit(): void {
    if (draft === null) return;
    const committed = draft.trim() || null;
    setDraft(null);
    if (committed !== name) onCommit(committed);
  }

  return (
    // A press anywhere on the field's frame focuses the input, so a click on the
    // padding beside a content-sized name still activates editing; a press on the
    // right-section mark keeps that mark's own focus and tooltip.
    <div
      style={{ minWidth: 0 }}
      onMouseDown={(event) => {
        if ((event.target as HTMLElement).closest(".mantine-Input-rightSection")) return;
        const input = event.currentTarget.querySelector<HTMLInputElement>("input");
        if (input && !input.disabled) input.focus();
      }}
    >
      <TextInput
        aria-label={label}
        disabled={disabled}
        variant="unstyled"
        size="sm"
        value={draft ?? name ?? ""}
        placeholder={placeholder}
        maxLength={maxLength}
        className={className}
        classNames={{ input: "agentplane-inline-name-input" }}
        rightSection={mark}
        rightSectionPointerEvents="auto"
        onChange={(event) => setDraft(event.currentTarget.value)}
        onBlur={commit}
        onKeyDown={(event) => {
          if (event.key === "Enter") event.currentTarget.blur();
          if (event.key === "Escape") setDraft(null);
        }}
      />
    </div>
  );
}
