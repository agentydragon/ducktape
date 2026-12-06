# Binding renames: remaining work

Design (owner-picked): bindings carry identities. A presentation `d` maps them to display names and is consulted only where JavaScript exposes a spelling. A rename changes only `d`. Statements: [`PresentationDesign.lean`](../../../x/corejs_research/CoreJSResearch/PresentationDesign.lean).

Landed (#21926, #21980, #22022): the rename operation, functions and classes included ([README](../README.md#renaming-bindings), [`Rename.lean`](../../../EsmSplit/Approaches/Operations/Rename.lean)). Below: what it still refuses.

Paths are relative to `devinfra/js/debundle/lean/`.

## Opaque code

`RenameOperation.check` refuses (`opaque-name`) a binding that names a function or class when opaque code may give that name: an opaque statement can mean the binding (`opaqueMeans`), or a function or class body assigns an anonymous definition to it (`RenameFacts.namedInBody`; the body may lower opaque).

- Opaque statements name their functions `.fixed` (`initOpaque`, `initClosures` in `CoreJS/Eval.lean`). Their hoists carry spellings only; give them `DisplayKey`s to lift the first case.
- The second case needs the lowering to say which bodies are opaque, or the world protocol to carry display keys for definitions it names.

## Relaxations of the landed checks

- Inline exports (`export const a`): print `const b = …; export { b as a }`. That needs an export-list unit without a source ordinal.
- Shorthand properties and patterns: print `{ a: b }`.
- Capture: `to` may not appear as any resolved identifier in the module. Check per reference site instead (`Printable`).
- Import bindings (`import { a }` → `import { a as b }`).

## Risks

- Identifier rewriting inside copied callable text reparses the original source (`renamedIdentifiers`, `translation/print.mjs`). A wrong range is refused by the reparse check, not published.
- An opaque unit's text changes while the world's code identity does not. The delegation premise (README § opaque units) covers the renamed text only because the binding's spelling is not exposed. The model passes cells by position.
