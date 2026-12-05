# Binding renames: remaining work

Design (owner-picked): bindings carry identities. A presentation `d` maps them to display names and is consulted only where JavaScript exposes a spelling. A rename changes only `d`. Statements: [`PresentationDesign.lean`](../../../EsmSplit/Approaches/Operations/PresentationDesign.lean).

Landed: the rename operation for bindings whose spelling JavaScript does not expose ([README](../README.md#renaming-bindings)). The identity is the original spelling, and each original module's display table is `Renames` ([`Rename.lean`](../../../EsmSplit/Approaches/Operations/Rename.lean)). The printer spells through the table, rewriting identifiers inside copied callable text too. The output check maps the reparsed spellings back to identities before it compares CoreJS. The checked program never changes, so the existing `Preserves` composes unchanged. The evaluator does not consult `d` yet, so `RenameOperation.check` refuses every binding whose spelling is exposed. Landing order changed from the draft: the printer, output check and operation came first, because they are the part step 1 also needs and they yield working renames on their own.

Paths are relative to `devinfra/js/debundle/lean/`.

## Step 1: the evaluator reads exposed names from `d`

Lifts the refusal of bindings that name a function or class (`facts.named`).

Landed: the representation. A `DisplayName` (`.binding key | .fixed text`, `CoreJS/Syntax.lean`) names every function and class. Its `DisplayKey` is (declaring unit, spelling); the lowering marks only module-scope bindings (`Lowering.bindingName`, `CoreJS/FromESTree.lean`). The heap stores `Property.named key`; a read renders it through `State.display` (`getFromWith`, `CoreJS/Value.lean`).

Landed: `runProgram` and `linkState` take the display table `d` (`State.display`, not a `World` field). `Ends`, `Equivalent` and `Preserves` quantify over every `d`, so every move certificate holds under every presentation. Linking never reads `d`; the probe link transports to any `w` and `d` (`CoreJS/LinkWorld.lean`), and replay transports to any `d` (`CoreJS/ProbeReplay.lean`).

- **Opaque statements name their functions `.fixed`** (`initOpaque`, `initClosures`, `.newFunction` in `CoreJS/Eval.lean`). Their hoists carry spellings only; give them `DisplayKey`s before a rename may target one.
- **Engine error text** (`CoreJS/Value.lean:373-399`; copies `CoreJS/ClassOrigin.lean:172`, `CoreJS/Frame.lean:791`) names the identity. A message for a renamed binding would need the cell's display key (`Binding`, `CoreJS/Value.lean:149`). Until then, message text is model-internal. The model already lets no program read it (inspection ends `unknown`, `CoreJS/Value.lean:1302`), but `ThrowEquivalent` compares thrown values literally, so the guarantee's statement must say the text is not JavaScript's.

## Relaxations of the landed checks

- Inline exports (`export const a`): print `const b = …; export { b as a }`. That needs an export-list unit without a source ordinal.
- Shorthand properties and patterns: print `{ a: b }`.
- Capture: `to` may not appear as any resolved identifier in the module. Check per reference site instead (`Printable`).
- Import bindings (`import { a }` → `import { a as b }`).

## Risks

- Identifier rewriting inside copied callable text reparses the original source (`renamedIdentifiers`, `translation/print.mjs`). A wrong range is refused by the reparse check, not published.
- An opaque unit's text changes while the world's code identity does not. The delegation premise (README § opaque units) covers the renamed text only because the binding's spelling is not exposed. The model passes cells by position.
