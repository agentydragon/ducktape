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

import { importChunk } from "./chunk_load";
import type * as Editor from "./code_block_editor";
import type * as Languages from "./code_block_languages";
import type { Language } from "./code_block_languages";
import { specialCharMarker, VISIBLE_SPECIAL_CHARS } from "./special_chars";

import "./code_block.css";

export type CodeBlockSurface = "framed" | "plain";
export type CodeBlockFont = "monospace" | "prose";

// The grammars `Language` names, here so that checking a name doesn't load them.
const REGISTERED_LANGUAGES = {
  bash: true,
  diff: true,
  go: true,
  javascript: true,
  json: true,
  nix: true,
  protobuf: true,
  python: true,
  rust: true,
  typescript: true,
  yaml: true,
} satisfies Record<Language, true>;

/** Whether `language` names one of the grammars this widget can highlight. */
export function isRegisteredLanguage(language: string): language is Language {
  return Object.hasOwn(REGISTERED_LANGUAGES, language);
}

/** A module of CodeMirror code, fetched when a view first needs it and kept for every later one. */
export class CodeChunk<T> {
  #loaded: T | undefined;
  #loading: Promise<T | undefined> | undefined;

  constructor(private readonly importModule: () => Promise<T>) {}

  get loaded(): T | undefined {
    return this.#loaded;
  }

  /** The module, or `undefined` if the fetch failed. A later call fetches again: a slow connection
   * can drop one fetch. */
  load(): Promise<T | undefined> {
    this.#loading ??= importChunk(this.importModule).then(
      (module) => (this.#loaded = module),
      (error: unknown) => {
        console.warn("Code views stay plain: a CodeMirror chunk did not load", error);
        this.#loading = undefined;
        return undefined;
      }
    );
    return this.#loading;
  }
}

// CodeMirror is most of what the code views weigh, so the first load leaves it out. Until it
// arrives, CodeBlock shows its text plain and InlineCode shows it uncoloured.
export const CODE_BLOCK_EDITOR: CodeChunk<typeof Editor> = new CodeChunk(() => import("./code_block_editor"));
export const CODE_BLOCK_LANGUAGES: CodeChunk<typeof Languages> = new CodeChunk(() => import("./code_block_languages"));

/** `chunk`'s module once it has loaded; asks for it while `wanted`. */
function useCodeChunk<T>(chunk: CodeChunk<T>, wanted: boolean): T | undefined {
  const [loaded, setLoaded] = useState(() => chunk.loaded);
  useEffect(() => {
    if (!wanted || loaded !== undefined) return;
    let current = true;
    void chunk.load().then((module) => {
      if (current && module !== undefined) setLoaded(() => module);
    });
    return () => {
      current = false;
    };
  }, [chunk, wanted, loaded]);
  return loaded;
}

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

/** The text a CodeBlock shows until its editor loads, laid out as the editor lays it out. */
function PlainCodeBlock({
  text,
  streamingCursorOffset,
  className,
}: {
  text: string;
  streamingCursorOffset?: number;
  className: string;
}): JSX.Element {
  const cursorAt = streamingCursorOffset === undefined ? text.length : Math.min(streamingCursorOffset, text.length);
  return (
    <pre className={className}>
      {withMarkers(text.slice(0, cursorAt))}
      {streamingCursorOffset !== undefined && <StreamingCursor />}
      {withMarkers(text.slice(cursorAt))}
    </pre>
  );
}

function StreamingCursor(): JSX.Element {
  return <span className="ui-streaming-cursor" role="img" aria-label="Streaming" data-character="|" />;
}

/** Re-measure the CodeBlock editors inside `container` after something changed which part of them
 * is visible without scrolling or resizing them, such as an ancestor that stops clipping them. */
export function remeasureCodeBlocks(container: Element): void {
  // Editors exist only once their chunk has loaded.
  CODE_BLOCK_EDITOR.loaded?.remeasureCodeBlockEditors(container);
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
  const editor = useCodeChunk(CODE_BLOCK_EDITOR, true);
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
  const block = editor ? (
    <editor.CodeBlockEditor
      text={text}
      language={language}
      streamingCursorOffset={streamingCursorOffset}
      muted={presentation === "muted"}
      className={`ui-code-block ui-code-block-${presentation}${surfaceClass}${fontClass}`}
    />
  ) : (
    <PlainCodeBlock
      text={text}
      streamingCursorOffset={streamingCursorOffset}
      className={`ui-code-text ui-code-text-${presentation}${surfaceClass}${fontClass}`}
    />
  );
  if (!releaseWhenFar) return block;
  return (
    <div ref={ref} className={`ui-code-block-container${fontClass}`}>
      {block}
    </div>
  );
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
  const languages = useCodeChunk(CODE_BLOCK_LANGUAGES, language !== undefined);
  const runs = useMemo(
    () =>
      language && languages
        ? languages.highlightInlineCode(text, language, lineBreaks !== "space")
        : [{ text, classes: "" }],
    [text, language, languages, lineBreaks]
  );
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
      {streamingCursor && <StreamingCursor key="ui-streaming-cursor" />}
    </code>
  );
}
