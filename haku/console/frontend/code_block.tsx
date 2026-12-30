// Read-only CodeMirror 6 viewer for highlighted, foldable JSON, such as a bridge request's options.
// Colors read the `--haku-json-*` / `--haku-code-*` CSS variables (see styles.css), which flip with
// the Mantine color scheme, so one style adapts to light and dark.
import CodeMirror from "@uiw/react-codemirror";
import { json } from "@codemirror/lang-json";
import { HighlightStyle, syntaxHighlighting } from "@codemirror/language";
import { EditorView } from "@codemirror/view";
import { tags } from "@lezer/highlight";
import { type JSX, useCallback, useEffect, useRef, useState } from "react";

const HAKU_HIGHLIGHT = HighlightStyle.define([
  { tag: tags.propertyName, color: "var(--haku-json-key)" },
  { tag: tags.string, color: "var(--haku-json-string)" },
  { tag: tags.number, color: "var(--haku-json-number)" },
  { tag: [tags.bool, tags.keyword, tags.atom, tags.literal], color: "var(--haku-json-literal)" },
  { tag: tags.variableName, color: "var(--haku-json-key)" },
  { tag: tags.comment, color: "var(--haku-code-comment)", fontStyle: "italic" },
]);

// Neutral chrome over the `--haku-code-*` surface. `&` is `.cm-editor`; `theme="none"` on the
// wrapper leaves this as the only theme, so nothing else overrides the vars.
const HAKU_THEME = EditorView.theme({
  "&": {
    backgroundColor: "var(--haku-code-bg)",
    color: "var(--haku-code-fg)",
    border: "1px solid var(--haku-border)",
    borderRadius: "6px",
    fontSize: "0.82rem",
  },
  ".cm-content": {
    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, "Liberation Mono", monospace',
    padding: "0.55rem",
  },
  ".cm-gutters": {
    backgroundColor: "var(--haku-code-bg)",
    color: "var(--haku-code-fg)",
    border: "none",
  },
  "&.cm-focused": { outline: "none" },
});

const EXTENSIONS = [json(), EditorView.lineWrapping, syntaxHighlighting(HAKU_HIGHLIGHT), HAKU_THEME];

// How far outside the viewport a block still mounts its editor, so scrolling reveals finished
// blocks rather than placeholders resolving under the pointer.
const MOUNT_MARGIN_PX = 600;

// The placeholder's reserved height, from the mounted editor's own metrics: HAKU_THEME's 0.82rem
// font at CodeMirror's ~1.4 line-height, plus `.cm-content`'s 0.55rem padding top and bottom.
const PLACEHOLDER_LINE_REM = 1.15;
const PLACEHOLDER_PADDING_REM = 1.1;

/** Whether this block has come near the viewport yet — the gate on building its editor.
 *
 * An `EditorView` is expensive to construct (DOM and a lezer parse), so mounting
 * multiple editors at once can block the main thread. Off-screen blocks cost only a placeholder until scrolled into view.
 *
 * Latches on first intersection and stops observing: an editor that scrolls away stays mounted,
 * since tearing it down would lose the operator's own fold/scroll state within it. Where there is
 * no `IntersectionObserver` every block mounts immediately. */
function useNearViewport(): { ref: (node: HTMLDivElement | null) => void; near: boolean } {
  const [near, setNear] = useState(typeof IntersectionObserver === "undefined");
  const observerRef = useRef<IntersectionObserver | null>(null);
  useEffect(() => () => observerRef.current?.disconnect(), []);
  const ref = useCallback(
    (node: HTMLDivElement | null) => {
      observerRef.current?.disconnect();
      observerRef.current = null;
      if (!node || near) return;
      const observer = new IntersectionObserver(
        (entries) => {
          if (!entries.some((entry) => entry.isIntersecting)) return;
          observer.disconnect();
          setNear(true);
        },
        { rootMargin: `${MOUNT_MARGIN_PX}px` }
      );
      observer.observe(node);
      observerRef.current = observer;
    },
    [near]
  );
  return { ref, near };
}

/** Read-only, foldable, syntax-highlighted JSON.
 *
 * The editor itself is built only once the block nears the viewport (see `useNearViewport`); until
 * then it reserves roughly the height it will take, so arriving at it is not a layout jump. */
export function CodeBlock({ value }: { value: string }): JSX.Element {
  const { ref, near } = useNearViewport();
  if (!near) {
    // Ten lines is where `maxHeight` below caps the mounted editor, so the placeholder never needs
    // to reserve more than that.
    const lines = Math.min(value.split("\n").length, 10);
    const height = `${lines * PLACEHOLDER_LINE_REM + PLACEHOLDER_PADDING_REM}rem`;
    return <div ref={ref} className="haku-codeblock-placeholder" style={{ height }} />;
  }
  return (
    <CodeMirror
      className="haku-codeblock"
      value={value}
      theme="none"
      readOnly
      editable={false}
      extensions={EXTENSIONS}
      maxHeight="14rem"
      basicSetup={{
        lineNumbers: false,
        foldGutter: true,
        highlightActiveLine: false,
        highlightActiveLineGutter: false,
      }}
    />
  );
}
