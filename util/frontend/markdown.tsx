import { Text, type TextProps } from "@mantine/core";
import DOMPurify from "dompurify";
import { Marked } from "marked";
import { createElement, type JSX, type ReactNode, useMemo } from "react";

import { CodeBlock, InlineCode, isRegisteredLanguage } from "./code_block";
import { MermaidDiagram } from "./mermaid_diagram";

import "./markdown.css";

export const STREAMING_CURSOR = "|";

const HTML_ESCAPES: Record<string, string> = { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" };
const escapeHtml = (text: string): string => text.replace(/[&<>"']/g, (char) => HTML_ESCAPES[char]);
const INLINE_TAGS = new Set(["A", "CODE", "DEL", "EM", "SPAN", "STRONG"]);
const VOID_TAGS = new Set(["BR", "HR"]);

// The agent's own text, so the source is untrusted: sanitize the rendered HTML down to the tags a
// transcript needs, with no attributes that can navigate or script. The `code` renderer override
// marks fenced blocks so they can be mounted as the shared read-only CodeMirror widget after
// sanitization; unrecognized or absent languages stay plain text rather than being guessed.
const marked = new Marked({
  gfm: true,
  breaks: true,
  renderer: {
    code({ text, lang, raw }) {
      // marked's own default renderer normalizes a fence's token text to end with exactly one
      // newline before the closing tag; matched here since this override replaces that renderer.
      const code = `${text.replace(/\n$/, "")}\n`;
      const language = lang?.match(/^\S*/)?.[0];
      const opening = raw.match(/^ {0,3}(`{3,}|~{3,})/u)?.[1];
      const closing = raw
        .trimEnd()
        .split("\n")
        .at(-1)
        ?.match(/^ {0,3}(`+|~+)\s*$/u)?.[1];
      const complete = opening && closing && opening[0] === closing[0] && closing.length >= opening.length;
      const languageClass =
        language === "mermaid" && complete
          ? " language-mermaid"
          : language !== undefined && isRegisteredLanguage(language)
            ? ` language-${language}`
            : "";
      return `<pre><code class="ui-code-fence${languageClass}">${escapeHtml(code)}</code></pre>`;
    },
  },
});
const ALLOWED_TAGS = [
  // keep-sorted start
  "a",
  "blockquote",
  "br",
  "code",
  "del",
  "em",
  "h1",
  "h2",
  "h3",
  "h4",
  "h5",
  "h6",
  "hr",
  "li",
  "ol",
  "p",
  "pre",
  "span",
  "strong",
  "table",
  "tbody",
  "td",
  "th",
  "thead",
  "tr",
  "ul",
  // keep-sorted end
];

const STREAMING_CURSOR_MARKER = "data-ui-streaming-cursor";
const STREAMING_CURSOR_KEY = "ui-streaming-cursor";
const MARKDOWN_TABLE_SCROLL_CLASS = "ui-markdown-table-scroll";

function appendStreamingCursor(content: DocumentFragment): void {
  const cursor = document.createElement("span");
  cursor.className = "ui-streaming-cursor";
  cursor.setAttribute("role", "img");
  cursor.setAttribute("aria-label", "Streaming");
  cursor.setAttribute("data-character", STREAMING_CURSOR);
  cursor.setAttribute(STREAMING_CURSOR_MARKER, "");

  // Marked leaves whitespace between its top-level blocks. Skip whitespace-only nodes and descend
  // through block containers, but leave the cursor beside the final inline element. That keeps its
  // React parent stable while inline Markdown (for example, an unfinished emphasis span) changes.
  const lastContentChild = (parent: ParentNode): ChildNode | null =>
    [...parent.childNodes]
      .reverse()
      .find((node) => node.nodeType !== Node.TEXT_NODE || Boolean(node.textContent?.trim())) ?? null;
  const isFencedCode = (element: Element): boolean =>
    element.tagName === "CODE" &&
    element.parentElement?.tagName === "PRE" &&
    element.classList.contains("ui-code-fence");
  let parent: ParentNode = content;
  let last = lastContentChild(content);
  while (
    last instanceof Element &&
    (!INLINE_TAGS.has(last.tagName) || isFencedCode(last)) &&
    !VOID_TAGS.has(last.tagName)
  ) {
    parent = last;
    const child = lastContentChild(last);
    if (!child) {
      last = null;
      break;
    }
    last = child;
  }

  if (last?.nodeType === Node.TEXT_NODE) {
    const text = last.textContent ?? "";
    const trailingWhitespace = text.match(/\s+$/)?.[0] ?? "";
    if (trailingWhitespace) {
      last.textContent = text.slice(0, -trailingWhitespace.length);
      const whitespace = document.createTextNode(trailingWhitespace);
      parent.insertBefore(cursor, last.nextSibling);
      parent.insertBefore(whitespace, cursor.nextSibling);
    } else parent.insertBefore(cursor, last.nextSibling);
  } else if (last?.parentNode) parent.insertBefore(cursor, last.nextSibling);
  else parent.append(cursor);
}

const INLINE_CODE_PREVIEW_CHARACTERS = 600;

function codeFence(node: Element, key: string, singleLine: boolean, diagrams: boolean): ReactNode | null {
  if (node.tagName !== "PRE") return null;
  const code = node.firstElementChild;
  if (code?.tagName !== "CODE" || !code.classList.contains("ui-code-fence")) return null;

  const languageClass = Array.from(code.classList).find((name) => name.startsWith("language-"));
  const language = languageClass?.slice("language-".length);
  const cursor = code.querySelector(`[${STREAMING_CURSOR_MARKER}]`);
  let textBeforeCursor = "";
  const findCursor = (parent: ParentNode): boolean => {
    for (const child of parent.childNodes) {
      if (child === cursor) return true;
      if (child.nodeType === Node.TEXT_NODE) textBeforeCursor += child.textContent ?? "";
      else if (child instanceof Element && findCursor(child)) return true;
    }
    return false;
  };
  const cursorOffset = cursor && findCursor(code) ? textBeforeCursor.length : null;
  const text = code.textContent ?? "";

  if (singleLine) {
    const preview = text.replace(/\s+/gu, " ").trim();
    const previewCharacters = Array.from(preview);
    const compactText =
      previewCharacters.length > INLINE_CODE_PREVIEW_CHARACTERS
        ? `${previewCharacters.slice(0, INLINE_CODE_PREVIEW_CHARACTERS).join("").trimEnd()}…`
        : preview;
    return createElement(InlineCode, {
      key,
      text: compactText,
      ...(language !== undefined && isRegisteredLanguage(language) ? { language } : {}),
      ...(cursorOffset !== null ? { streamingCursor: true } : {}),
    });
  }

  if (diagrams && language === "mermaid" && cursorOffset === null) return createElement(MermaidDiagram, { key, text });

  return createElement(CodeBlock, {
    key,
    text,
    ...(language !== undefined && isRegisteredLanguage(language) ? { language } : {}),
    ...(cursorOffset !== null ? { streamingCursorOffset: cursorOffset } : {}),
  });
}

function toReactNode(
  node: ChildNode,
  key: string,
  singleLine: boolean,
  openLinksInNewTab: boolean,
  diagrams: boolean
): ReactNode {
  if (node.nodeType === Node.TEXT_NODE) return node.textContent;
  if (!(node instanceof Element)) return null;
  if (singleLine && (node.tagName === "BR" || node.tagName === "HR")) return " ";

  const renderedCodeFence = codeFence(node, key, singleLine, diagrams);
  if (renderedCodeFence !== null) return renderedCodeFence;

  const cursor = node.hasAttribute(STREAMING_CURSOR_MARKER);
  const props = Object.fromEntries(
    [...node.attributes]
      .filter((attribute) => attribute.name !== STREAMING_CURSOR_MARKER)
      .map((attribute) => [attribute.name === "class" ? "className" : attribute.name, attribute.value])
  );
  const children = [...node.childNodes].map((child, index) =>
    toReactNode(child, `${key}.${index}`, singleLine, openLinksInNewTab, diagrams)
  );
  if (singleLine && node.tagName === "BLOCKQUOTE") return createElement("span", { key }, "> ", ...children);
  if (singleLine && node.tagName === "LI") {
    const list = node.parentElement;
    const items = Array.from(list?.children ?? []).filter((child) => child.tagName === "LI");
    const index = items.indexOf(node);
    const marker = list instanceof HTMLOListElement ? `${list.start + index}. ` : "• ";
    return createElement("span", { key }, marker, ...children);
  }
  if (singleLine && node.tagName === "TR") {
    const rows = Array.from(node.closest("table")?.querySelectorAll("tr") ?? []);
    const rowIndex = rows.findIndex((row) => row.isSameNode(node));
    return createElement("span", { key }, ...(rowIndex > 0 ? [" ; "] : []), ...children);
  }
  if (singleLine && (node.tagName === "TD" || node.tagName === "TH")) {
    const cells = Array.from(node.parentElement?.children ?? []).filter(
      (cell) => cell.tagName === "TD" || cell.tagName === "TH"
    );
    return createElement("span", { key }, ...(cells.indexOf(node) > 0 ? [" | "] : []), ...children);
  }
  if (singleLine && node.tagName === "TABLE")
    return createElement("span", { key, className: MARKDOWN_TABLE_SCROLL_CLASS }, ...children);
  if (
    singleLine &&
    ["H1", "H2", "H3", "H4", "H5", "H6", "OL", "P", "TBODY", "TFOOT", "THEAD", "UL"].includes(node.tagName)
  )
    return createElement("span", { key }, ...children);
  // The one-line form is shown inside a disclosure button. Keep link text, but do not nest a
  // navigable anchor in that button; the expanded Markdown still renders the real link.
  if (singleLine && node.tagName === "A") return createElement("span", { key }, ...children);
  if (node.tagName === "A" && node.hasAttribute("href") && openLinksInNewTab) {
    props.target = "_blank";
    props.rel = "noopener noreferrer";
  }
  // This key stays fixed as text changes, so React reuses the cursor DOM node through streaming.
  const renderedNode = createElement(
    node.tagName.toLowerCase(),
    { ...props, key: cursor ? STREAMING_CURSOR_KEY : key },
    ...children
  );
  return node.tagName === "TABLE"
    ? createElement("div", { key, className: MARKDOWN_TABLE_SCROLL_CLASS }, renderedNode)
    : renderedNode;
}

/**
 * Markdown passes through Marked and DOMPurify before its allowlisted fragment becomes React nodes.
 * This lets React reconcile the final cursor across body updates instead of replacing its DOM node
 * with each sanitized HTML string. The local class supplies the small amount of prose styling this
 * transcript needs; Mantine 9 removed the old `TypographyStylesProvider` wrapper. Render through
 * `Text` (at its default `md` size, matching `VerbatimText`) rather than a bare `div`, so this reads
 * `theme.fontSizes`/`lineHeights` like the rest of the app; callers can choose a smaller scale for
 * dense transcript prose. Use `component="div"` because the content can contain block-level tags
 * that a `Text`'s default `<p>` can't legally contain.
 */
export function Markdown({
  source,
  streaming = false,
  singleLine = false,
  openLinksInNewTab = false,
  diagrams = false,
  size = "md",
}: {
  source: string;
  streaming?: boolean;
  singleLine?: boolean;
  openLinksInNewTab?: boolean;
  diagrams?: boolean;
  size?: TextProps["size"];
}): JSX.Element {
  const content = useMemo(() => {
    const rendered = marked.parse(source);
    if (typeof rendered !== "string") throw new Error("asynchronous Markdown rendering is not supported");
    const sanitized = DOMPurify.sanitize(rendered, {
      ALLOWED_TAGS,
      // `class` marks generated code fences and lets token CSS style permitted inline elements.
      // DOMPurify's allowlist isn't per-tag, so raw HTML in the source can also carry a `class` on
      // another allowed tag -- still just CSS, never navigation or script.
      ALLOWED_ATTR: ["align", "class", "href", "title"],
      ALLOW_DATA_ATTR: false,
    });
    const template = document.createElement("template");
    template.innerHTML = sanitized;
    if (streaming) appendStreamingCursor(template.content);
    return [...template.content.childNodes].map((node, index) =>
      toReactNode(node, String(index), singleLine, openLinksInNewTab, diagrams)
    );
  }, [source, singleLine, streaming, openLinksInNewTab, diagrams]);
  return (
    <Text component="div" size={size} className={`ui-markdown${singleLine ? " ui-markdown--single-line" : ""}`}>
      {content}
    </Text>
  );
}
