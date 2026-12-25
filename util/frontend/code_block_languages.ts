// The grammars and highlighting behind CodeBlock and InlineCode. Import values from here only in modules
// that code_block.tsx loads on demand (it and code_block_editor.tsx), or CodeMirror joins the first load.
import { json } from "@codemirror/lang-json";
import { yaml } from "@codemirror/lang-yaml";
import { ensureSyntaxTree, HighlightStyle, StreamLanguage } from "@codemirror/language";
import { diff } from "@codemirror/legacy-modes/mode/diff";
import { go } from "@codemirror/legacy-modes/mode/go";
import { javascript, typescript } from "@codemirror/legacy-modes/mode/javascript";
import { protobuf } from "@codemirror/legacy-modes/mode/protobuf";
import { python } from "@codemirror/legacy-modes/mode/python";
import { rust } from "@codemirror/legacy-modes/mode/rust";
import { shell } from "@codemirror/legacy-modes/mode/shell";
import { EditorState, type Extension } from "@codemirror/state";
import { highlightCode, type Tag, tagHighlighter, tags } from "@lezer/highlight";
import { nix } from "@replit/codemirror-lang-nix";

export type Language =
  "bash" | "diff" | "go" | "javascript" | "json" | "nix" | "protobuf" | "python" | "rust" | "typescript" | "yaml";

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

export const LANGUAGE_EXTENSIONS: Record<Language, () => Extension> = {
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

export const CODE_HIGHLIGHT: HighlightStyle = HighlightStyle.define(
  CODE_TOKENS.map(({ tag, token }) => ({
    tag,
    color: `var(--ui-code-${token})`,
    ...(token === "comment" && { fontStyle: "italic" }),
  }))
);

const INLINE_HIGHLIGHT = tagHighlighter(CODE_TOKENS.map(({ tag, token }) => ({ tag, class: `ui-tok-${token}` })));

/** `text` as the runs its registered CodeMirror grammar colours, in the classes `INLINE_HIGHLIGHT` gives them. */
export function highlightInlineCode(
  text: string,
  language: Language,
  preserveLineBreaks: boolean
): Array<{ text: string; classes: string }> {
  const runs: Array<{ text: string; classes: string }> = [];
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
