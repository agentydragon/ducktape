// CodeBlock's CodeMirror editor view. code_block.tsx loads this module on demand.
import CodeMirror from "@uiw/react-codemirror";
import { syntaxHighlighting } from "@codemirror/language";
import type { Extension } from "@codemirror/state";
import { Decoration, EditorView, highlightSpecialChars, WidgetType } from "@codemirror/view";
import { type JSX, useMemo } from "react";

import { CODE_HIGHLIGHT, LANGUAGE_EXTENSIONS, type Language } from "./code_block_languages";
import { renderSpecialChar, VISIBLE_SPECIAL_CHARS } from "./special_chars";

class StreamingCursor extends WidgetType {
  eq(other: WidgetType): boolean {
    return other === this;
  }
  toDOM(): HTMLElement {
    const cursor = document.createElement("span");
    cursor.className = "ui-streaming-cursor";
    cursor.setAttribute("role", "img");
    cursor.setAttribute("aria-label", "Streaming");
    cursor.setAttribute("data-character", "|");
    return cursor;
  }
}

const STREAMING_CURSOR_WIDGET = new StreamingCursor();

function streamingCursorDecoration(offset: number): Extension {
  return EditorView.decorations.compute(["doc"], (state) =>
    Decoration.set([
      Decoration.widget({ widget: STREAMING_CURSOR_WIDGET, side: 1 }).range(Math.min(offset, state.doc.length)),
    ])
  );
}

const CODE_BLOCK_THEME = EditorView.theme({
  "&": {
    backgroundColor: "var(--ui-code-surface-background)",
    border: "var(--ui-code-surface-border)",
    borderRadius: "var(--ui-code-surface-radius)",
    color: "var(--mantine-color-text)",
    fontSize: "var(--mantine-font-size-sm)",
  },
  ".cm-content": {
    fontFamily: "var(--ui-code-font-family, var(--mantine-font-family-monospace))",
    padding: "var(--ui-code-surface-padding)",
  },
  ".cm-scroller": { fontFamily: "inherit" },
  "&.cm-focused": { outline: "none" },
});

const MUTED_CODE_THEME = EditorView.theme({
  "&": {
    backgroundColor: "transparent",
    border: "none",
    borderRadius: "0",
    color: "var(--mantine-color-dimmed)",
    fontSize: "var(--mantine-font-size-xs)",
  },
  ".cm-content": {
    fontFamily: "var(--mantine-font-family-monospace)",
    padding: 0,
  },
  ".cm-scroller": { fontFamily: "inherit" },
  "&.cm-focused": { outline: "none" },
});

export function CodeBlockEditor({
  text,
  language,
  streamingCursorOffset,
  muted,
  className,
}: {
  text: string;
  language?: Language;
  streamingCursorOffset?: number;
  muted: boolean;
  className: string;
}): JSX.Element {
  const extensions = useMemo(() => {
    const result: Extension[] = [
      EditorView.lineWrapping,
      highlightSpecialChars({ specialChars: VISIBLE_SPECIAL_CHARS, render: renderSpecialChar }),
      syntaxHighlighting(CODE_HIGHLIGHT),
      muted ? MUTED_CODE_THEME : CODE_BLOCK_THEME,
    ];
    if (language) result.unshift(LANGUAGE_EXTENSIONS[language]());
    if (streamingCursorOffset !== undefined) result.push(streamingCursorDecoration(streamingCursorOffset));
    return result;
  }, [language, streamingCursorOffset, muted]);

  return (
    <CodeMirror
      className={className}
      value={text}
      theme="none"
      readOnly
      editable={false}
      extensions={extensions}
      basicSetup={false}
    />
  );
}

/** Re-measure the CodeBlock editors inside `container` after something changed which part of them
 * is visible without scrolling or resizing them, such as an ancestor that stops clipping them.
 * CodeMirror draws only the lines near its visible part and re-measures that on scroll and resize,
 * and then only once it has seen the editor intersect the viewport, so lines past a stale visible
 * part would stay undrawn. */
export function remeasureCodeBlockEditors(container: Element): void {
  for (const editor of container.querySelectorAll<HTMLElement>(".cm-editor")) {
    EditorView.findFromDOM(editor)?.requestMeasure();
  }
}
