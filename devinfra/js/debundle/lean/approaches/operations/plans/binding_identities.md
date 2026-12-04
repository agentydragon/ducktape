# Binding renames: remaining work

Design (owner-picked): bindings carry identities. A presentation `d` maps them to display names and is consulted only where JavaScript exposes a spelling. A rename changes only `d`. Statements: [`PresentationDesign.lean`](../../../EsmSplit/Approaches/Operations/PresentationDesign.lean).

Landed: the rename operation for bindings whose spelling JavaScript does not expose ([README](../README.md#renaming-bindings)). The identity is the original spelling, and each original module's display table is `Renames` ([`Rename.lean`](../../../EsmSplit/Approaches/Operations/Rename.lean)). The printer spells through the table, rewriting identifiers inside copied callable text too. The output check maps the reparsed spellings back to identities before it compares CoreJS. The checked program never changes, so the existing `Preserves` composes unchanged. The evaluator does not consult `d` yet, so `RenameOperation.check` refuses every binding whose spelling is exposed. Landing order changed from the draft: the printer, output check and operation came first, because they are the part step 1 also needs and they yield working renames on their own.

Paths are relative to `devinfra/js/debundle/lean/`.

## Step 1: the evaluator reads exposed names from `d`

Lifts the refusal of bindings that name a function or class (`facts.named`).

- **Display keys must be unique, so spellings are not enough.** Minified code reuses `a` across nested scopes, so a table keyed by spelling would also respell nested functions' `.name`. Key a binding-derived name by (declaring unit, spelling). That is unique for module scope, the only scope renames target. Every other name stays `fixed`.
- **The syntax must say which names come from a binding.** `Func.name`/`cls name` (`CoreJS/Syntax.lean:223-320`) holds both binder and display. Named evaluation from a binding (`CoreJS/FromESTree.lean:299` `isAnonymousDefinition`, `:1017-1021` `targetName`) is indistinguishable from a property-key name (`linkedObject`, `:309`). Add a `DisplayName` (`.binding unit x | .fixed s`) where the lowering knows it.
- **The heap stores the `DisplayName` (a new `Property` constructor), rendered at read time** (`findProp`/`lookupProp`, `CoreJS/Value.lean:946-961`; `applyDesc` `:986`). Then linking and every linked-state check stay presentation-free. Exhaustive `Property` matches: 33 sites in 9 files.
- **`d` lives in `State`, instantiated by `linkState` beside the world's initial state** (`CoreJS/LinkWorld.lean:11`). This follows the owner's choice of a field of the linked state over a `World` field. `M W` keeps its signature. Existing `∀ w` proofs that transport a probe link (`WorldIndependent`) extend to `∀ w d` because linking never reads `d`. A proof that replays a concrete run (`CoreJS/ProbeReplay.lean`) must treat a display read as presentation-dependent and fall back. Use a decidable table (`List`), not a function, because states are compared. `DisplayIndependent` is then stated up to that field.
- **Engine error text** (`CoreJS/Value.lean:373-399`; copies `CoreJS/ClassOrigin.lean:172`, `CoreJS/Frame.lean:791`) names the identity. A message for a renamed binding would need the cell's display key (`Binding`, `CoreJS/Value.lean:149`). Until then, message text is model-internal. The model already lets no program read it (inspection ends `unknown`, `CoreJS/Value.lean:1302`), but `ThrowEquivalent` compares thrown values literally, so the guarantee's statement must say the text is not JavaScript's.
- Size: up to 95 Lean files / 1,146 theorems touched, ~15 with real proof edits (`ProbeReplay`, `ObjectFrame`, `WrapperMove`, `TwoJobAwait`, `LinkWorld`, `Fuel`, `CellFootprint`). 1.5–2.5k changed lines.

## Relaxations of the landed checks

- Inline exports (`export const a`): print `const b = …; export { b as a }`. That needs an export-list unit without a source ordinal.
- Shorthand properties and patterns: print `{ a: b }`.
- Capture: `to` may not appear as any resolved identifier in the module. Check per reference site instead (`Printable`).
- Import bindings (`import { a }` → `import { a as b }`).

## Risks

- Identifier rewriting inside copied callable text reparses the original source (`renamedIdentifiers`, `translation/print.mjs`). A wrong range is refused by the reparse check, not published.
- An opaque unit's text changes while the world's code identity does not. The delegation premise (README § opaque units) covers the renamed text only because the binding's spelling is not exposed. The model passes cells by position.
