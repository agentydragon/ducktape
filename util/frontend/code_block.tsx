import CodeMirror from "@uiw/react-codemirror";
import { json } from "@codemirror/lang-json";
import { yaml } from "@codemirror/lang-yaml";
import { ensureSyntaxTree, HighlightStyle, StreamLanguage, syntaxHighlighting } from "@codemirror/language";
import { diff } from "@codemirror/legacy-modes/mode/diff";
import { go } from "@codemirror/legacy-modes/mode/go";
import { javascript, typescript } from "@codemirror/legacy-modes/mode/javascript";
import { protobuf } from "@codemirror/legacy-modes/mode/protobuf";
import { python } from "@codemirror/legacy-modes/mode/python";
import { rust } from "@codemirror/legacy-modes/mode/rust";
import { shell } from "@codemirror/legacy-modes/mode/shell";
import { nix } from "@replit/codemirror-lang-nix";
import { EditorState, type Extension } from "@codemirror/state";
import { Decoration, EditorView, highlightSpecialChars, WidgetType } from "@codemirror/view";
import { highlightCode, type Tag, tagHighlighter, tags } from "@lezer/highlight";
import {
  Fragment,
  type JSX,
  type ReactNode,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";

import "./code_block.css";

export type Language =
  "bash" | "diff" | "go" | "javascript" | "json" | "nix" | "protobuf" | "python" | "rust" | "typescript" | "yaml";

export type CodeBlockSurface = "framed" | "plain";
export type CodeBlockFont = "monospace" | "prose";

// Reuse CodeMirror language support instead of translating another highlighter's HTML into
// decorations. JSON/YAML/Nix use language packages; the remaining curated grammars are the
// CodeMirror legacy stream modes, as in Haku's shared read-only code viewer.
const LEGACY_LANGUAGES = {
  bash: StreamLanguage.define(shell),
  diff: StreamLanguage.define(diff),
  go: StreamLanguage.define(go),
  javascript: StreamLanguage.define(javascript),
  protobuf: StreamLanguage.define(protobuf),
  python: StreamLanguage.define(python),
  rust: StreamLanguage.define(rust),
  typescript: StreamLanguage.define(typescript),
};

const LANGUAGE_EXTENSIONS: Record<Language, () => Extension> = {
  bash: () => LEGACY_LANGUAGES.bash,
  diff: () => LEGACY_LANGUAGES.diff,
  go: () => LEGACY_LANGUAGES.go,
  javascript: () => LEGACY_LANGUAGES.javascript,
  json: () => json(),
  nix: () => nix(),
  protobuf: () => LEGACY_LANGUAGES.protobuf,
  python: () => LEGACY_LANGUAGES.python,
  rust: () => LEGACY_LANGUAGES.rust,
  typescript: () => LEGACY_LANGUAGES.typescript,
  yaml: () => yaml(),
};

const REGISTERED_LANGUAGES: ReadonlySet<string> = new Set(Object.keys(LANGUAGE_EXTENSIONS));

// Which colour each kind of token takes, `--ui-code-<token>` in code_block.css. One table
// serves the editor view (as CSS-variable colours) and the inline rendering (as classes).
const CODE_TOKENS: ReadonlyArray<{ tag: Tag | readonly Tag[]; token: string }> = [
  { tag: tags.propertyName, token: "key" },
  { tag: tags.string, token: "string" },
  { tag: tags.inserted, token: "string" },
  { tag: tags.deleted, token: "keyword" },
  { tag: tags.number, token: "number" },
  { tag: [tags.bool, tags.atom, tags.literal], token: "literal" },
  { tag: [tags.keyword, tags.controlKeyword], token: "keyword" },
  { tag: tags.comment, token: "comment" },
  { tag: tags.meta, token: "meta" },
  { tag: tags.variableName, token: "variable" },
  { tag: [tags.function(tags.variableName), tags.className], token: "title" },
];

const CODE_HIGHLIGHT = HighlightStyle.define(
  CODE_TOKENS.map(({ tag, token }) => ({
    tag,
    color: `var(--ui-code-${token})`,
    ...(token === "comment" && { fontStyle: "italic" }),
  }))
);

const INLINE_HIGHLIGHT = tagHighlighter(CODE_TOKENS.map(({ tag, token }) => ({ tag, class: `ui-tok-${token}` })));

/** Whether `language` names one of the grammars this widget can highlight. */
export function isRegisteredLanguage(language: string): language is Language {
  return REGISTERED_LANGUAGES.has(language);
}

// Render Unicode bidi controls, default-ignorable code points (including zero-width characters),
// and C0/C1 controls as widgets. Newlines and tabs remain normal layout characters. The document
// itself is never rewritten, so copying from the read-only editor retains the original value.
// The controls are `\p{Cc}` less tab, LF and CR: a class of escapes such as `\u0000-\u001F` is what
// `no-control-regex` rejects.
export const VISIBLE_SPECIAL_CHARS: RegExp =
  /(?![\t\n\r])\p{Cc}|[\p{Bidi_Control}\p{Default_Ignorable_Code_Point}\u2028\u2029\uFFF9-\uFFFC]/gu;
const BIDI_CONTROLS = /\p{Bidi_Control}/u;
const CONTROL_NAMES: ReadonlyMap<number, string> = new Map([
  [0x0000, "NUL"],
  [0x0001, "SOH"],
  [0x0002, "STX"],
  [0x0003, "ETX"],
  [0x0004, "EOT"],
  [0x0005, "ENQ"],
  [0x0006, "ACK"],
  [0x0007, "BEL"],
  [0x0008, "BS"],
  [0x000b, "VT"],
  [0x000c, "FF"],
  [0x000e, "SO"],
  [0x000f, "SI"],
  [0x0010, "DLE"],
  [0x0011, "DC1"],
  [0x0012, "DC2"],
  [0x0013, "DC3"],
  [0x0014, "DC4"],
  [0x0015, "NAK"],
  [0x0016, "SYN"],
  [0x0017, "ETB"],
  [0x0018, "CAN"],
  [0x0019, "EM"],
  [0x001a, "SUB"],
  [0x001b, "ESC"],
  [0x001c, "FS"],
  [0x001d, "GS"],
  [0x001e, "RS"],
  [0x001f, "US"],
  [0x007f, "DEL"],
  [0x00ad, "SHY"],
  [0x061c, "ALM"],
  [0x200b, "ZWSP"],
  [0x200c, "ZWNJ"],
  [0x200d, "ZWJ"],
  [0x200e, "LRM"],
  [0x200f, "RLM"],
  [0x202a, "LRE"],
  [0x202b, "RLE"],
  [0x202c, "PDF"],
  [0x202d, "LRO"],
  [0x202e, "RLO"],
  [0x2060, "WJ"],
  [0x2066, "LRI"],
  [0x2067, "RLI"],
  [0x2068, "FSI"],
  [0x2069, "PDI"],
  [0xfeff, "BOM"],
]);

function codePointLabel(code: number): string {
  return CONTROL_NAMES.get(code) ?? `U+${code.toString(16).toUpperCase().padStart(4, "0")}`;
}

interface SpecialCharMarker {
  className: string;
  ariaLabel: string;
  title: string;
  text: string;
}

function specialCharMarker(code: number, description: string | null): SpecialCharMarker {
  const codePoint = `U+${code.toString(16).toUpperCase().padStart(4, "0")}`;
  const isBidi = BIDI_CONTROLS.test(String.fromCodePoint(code));
  const isControl = code <= 0x001f || (code >= 0x007f && code <= 0x009f);
  const kind = isBidi
    ? "bidirectional control"
    : isControl
      ? "control character"
      : code === 0x2028
        ? "line separator"
        : code === 0x2029
          ? "paragraph separator"
          : "default-ignorable character";
  const label = codePointLabel(code);
  return {
    className: `cm-ui-special-char ${isBidi ? "cm-ui-special-char-bidi" : isControl ? "cm-ui-special-char-control" : "cm-ui-special-char-ignorable"}`,
    ariaLabel: `${kind}: ${description ?? label}, ${codePoint}`,
    title: `${kind}: ${label} (${codePoint})`,
    text: `⟦${label}⟧`,
  };
}

export function renderSpecialChar(code: number, description: string | null, _placeholder: string): HTMLElement {
  const { className, ariaLabel, title, text } = specialCharMarker(code, description);
  const marker = document.createElement("span");
  marker.className = className;
  marker.setAttribute("aria-label", ariaLabel);
  marker.title = title;
  marker.textContent = text;
  return marker;
}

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

const MOUNT_MARGIN_PX = 600;
const UNMOUNT_MARGIN_PX = 1600;
const PLACEHOLDER_LINE_REM = 1.25;

function useNearViewport(releaseWhenFar: boolean): {
  ref: (node: HTMLDivElement | null) => void;
  near: boolean;
  measuredHeight: number | undefined;
} {
  const [near, setNear] = useState(typeof IntersectionObserver === "undefined");
  const [element, setElement] = useState<HTMLDivElement | null>(null);
  const [measuredHeight, setMeasuredHeight] = useState<number>();
  const observerRef = useRef<IntersectionObserver | null>(null);
  useEffect(() => () => observerRef.current?.disconnect(), []);
  const ref = useCallback((node: HTMLDivElement | null) => setElement(node), []);

  useEffect(() => {
    if (!element || typeof IntersectionObserver === "undefined") return;
    const observer = new IntersectionObserver(
      (entries) => {
        const entry = entries.at(-1);
        if (entry === undefined) return;
        if (entry.isIntersecting) {
          setNear(true);
          if (!releaseWhenFar) {
            observer.disconnect();
            if (observerRef.current === observer) observerRef.current = null;
          }
        } else if (releaseWhenFar) {
          setNear(false);
        }
      },
      { rootMargin: `${releaseWhenFar ? UNMOUNT_MARGIN_PX : MOUNT_MARGIN_PX}px` }
    );
    observer.observe(element);
    observerRef.current = observer;
    return () => {
      observer.disconnect();
      if (observerRef.current === observer) observerRef.current = null;
    };
  }, [element, releaseWhenFar]);

  useLayoutEffect(() => {
    if (!releaseWhenFar || !element || !near) return;
    const measure = () => setMeasuredHeight(element.getBoundingClientRect().height);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, [element, near, releaseWhenFar]);

  return { ref, near, measuredHeight };
}

function MountedCodeBlock({
  text,
  language,
  streamingCursorOffset,
  presentation,
  surface,
  font,
}: {
  text: string;
  language?: Language;
  streamingCursorOffset?: number;
  presentation: "block" | "muted";
  surface: CodeBlockSurface;
  font: CodeBlockFont;
}): JSX.Element {
  const extensions = useMemo(() => {
    const result: Extension[] = [
      EditorView.lineWrapping,
      highlightSpecialChars({ specialChars: VISIBLE_SPECIAL_CHARS, render: renderSpecialChar }),
      syntaxHighlighting(CODE_HIGHLIGHT),
    ];
    if (presentation === "muted") {
      result.push(MUTED_CODE_THEME);
    } else {
      result.push(CODE_BLOCK_THEME);
    }
    if (language) result.unshift(LANGUAGE_EXTENSIONS[language]());
    if (streamingCursorOffset !== undefined) result.push(streamingCursorDecoration(streamingCursorOffset));
    return result;
  }, [language, streamingCursorOffset, presentation]);

  return (
    <CodeMirror
      className={`ui-code-block ui-code-block-${presentation}${presentation === "block" ? ` ui-code-surface-${surface}${font === "prose" ? " ui-code-font-prose" : ""}` : ""}`}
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
export function remeasureCodeBlocks(container: Element): void {
  for (const editor of container.querySelectorAll<HTMLElement>(".cm-editor")) {
    EditorView.findFromDOM(editor)?.requestMeasure();
  }
}

/** Read-only code and text viewer for application payloads. Syntax tokens, hidden Unicode markers,
 * and copy all share the same original document. Editor views mount near the viewport because
 * transcript history can contain many code-bearing rows. */
export function CodeBlock({
  text,
  language,
  streamingCursorOffset,
  presentation = "block",
  surface = "framed",
  font = "monospace",
  releaseWhenFar = false,
}: {
  text: string;
  language?: Language;
  streamingCursorOffset?: number;
  presentation?: "block" | "muted";
  /** Framed code owns its border and gutter; plain code uses spacing from its surrounding surface. */
  surface?: CodeBlockSurface;
  /** Use proportional text for prose while retaining exact CodeMirror selection and Unicode markers. */
  font?: CodeBlockFont;
  /** Unmount the editor after it is far outside the viewport; used for paged Action history. */
  releaseWhenFar?: boolean;
}): JSX.Element {
  const { ref, near, measuredHeight } = useNearViewport(releaseWhenFar);
  const surfaceClass = presentation === "block" ? ` ui-code-surface-${surface}` : "";
  const fontClass = presentation === "block" && font === "prose" ? " ui-code-font-prose" : "";
  if (!near) {
    const lineCount = Math.max(1, text.split("\n").length);
    return (
      <div
        ref={ref}
        className={`ui-code-block-placeholder${presentation !== "block" ? ` ui-code-block-placeholder-${presentation}` : ""}${surfaceClass}${fontClass}`}
        style={{ height: measuredHeight ?? `${lineCount * PLACEHOLDER_LINE_REM}rem` }}
      />
    );
  }
  if (!releaseWhenFar) {
    return (
      <MountedCodeBlock
        text={text}
        language={language}
        streamingCursorOffset={streamingCursorOffset}
        presentation={presentation}
        surface={surface}
        font={font}
      />
    );
  }
  return (
    <div ref={ref} className={`ui-code-block-container${fontClass}`}>
      <MountedCodeBlock
        text={text}
        language={language}
        streamingCursorOffset={streamingCursorOffset}
        presentation={presentation}
        surface={surface}
        font={font}
      />
    </div>
  );
}

/** `text` as the runs its registered CodeMirror grammar colours, in the classes `INLINE_HIGHLIGHT` gives them. */
function highlightInlineCode(
  text: string,
  language: Language | undefined,
  preserveLineBreaks: boolean
): Array<{ text: string; classes: string }> {
  const runs: Array<{ text: string; classes: string }> = [];
  if (!language) return [{ text, classes: "" }];

  try {
    const state = EditorState.create({ doc: text, extensions: LANGUAGE_EXTENSIONS[language]() });
    const tree = ensureSyntaxTree(state, text.length, 50);
    if (!tree) return [{ text, classes: "" }];
    highlightCode(
      text,
      tree,
      INLINE_HIGHLIGHT,
      (code, classes) => runs.push({ text: code, classes }),
      () => runs.push({ text: preserveLineBreaks ? "\n" : " ", classes: "" })
    );
  } catch {
    // A short preview should stay readable if a grammar cannot parse this particular input.
    return [{ text, classes: "" }];
  }
  return runs;
}

/** `text` with each hidden character as the viewer's marker for it. */
function withMarkers(text: string): ReactNode[] {
  const parts: ReactNode[] = [];
  let from = 0;
  for (const match of text.matchAll(VISIBLE_SPECIAL_CHARS)) {
    parts.push(text.slice(from, match.index));
    const marker = specialCharMarker(match[0].codePointAt(0)!, null);
    parts.push(
      <span key={match.index} className={marker.className} aria-label={marker.ariaLabel} title={marker.title}>
        {marker.text}
      </span>
    );
    from = match.index + match[0].length;
  }
  parts.push(text.slice(from));
  return parts;
}

/** Code as a run of text, highlighted by its CodeMirror grammar without mounting an editor. */
export function InlineCode({
  text,
  language,
  streamingCursor = false,
  lineBreaks = "space",
}: {
  text: string;
  language?: Language;
  streamingCursor?: boolean;
  lineBreaks?: "space" | "preserve" | "mark";
}): JSX.Element {
  const runs = useMemo(() => highlightInlineCode(text, language, lineBreaks !== "space"), [text, language, lineBreaks]);
  return (
    <code className="ui-code-inline">
      {runs.map((run, index) => (
        <span key={index} className={run.classes}>
          {lineBreaks === "mark"
            ? run.text.split(/\r\n|\r|\n/).map((line, index) => (
                <Fragment key={index}>
                  {index > 0 && (
                    <span title="Line break" aria-label="Line break">
                      {" "}
                      ↵{" "}
                    </span>
                  )}
                  {withMarkers(line)}
                </Fragment>
              ))
            : withMarkers(run.text)}
        </span>
      ))}
      {streamingCursor && (
        <span
          key="ui-streaming-cursor"
          className="ui-streaming-cursor"
          role="img"
          aria-label="Streaming"
          data-character="|"
        />
      )}
    </code>
  );
}
